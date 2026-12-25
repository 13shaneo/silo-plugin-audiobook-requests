package requests

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/13shaneo/silo-plugin-audiobook-requests/internal"
	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/audible"
	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/chaptarr"
)

const dune = "B002V1OF70"

var (
	anna = Person{UserID: 2, ProfileID: "1", Name: "Anna"}
	ben  = Person{UserID: 3, ProfileID: "1", Name: "Ben"} // same profile ID, other account
)

type memory struct {
	mu     sync.Mutex
	values map[string][]byte
}

func (m *memory) Read(_ context.Context, key string) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.values[key]
	return v, ok, nil
}

func (m *memory) Update(_ context.Context, key string, change func([]byte, bool) ([]byte, error)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.values[key]
	// Silo runs the change again after a conflict, so it must be repeatable.
	if _, err := change(v, ok); err != nil {
		return err
	}
	next, err := change(v, ok)
	if err == nil {
		m.values[key] = next
	}
	return err
}

type catalog struct{}

func (catalog) Search(context.Context, string, int) ([]audible.Book, error) { return nil, nil }
func (catalog) Get(_ context.Context, asin string) (*audible.Book, error) {
	if asin != dune {
		return nil, nil
	}
	return &audible.Book{ASIN: dune, Title: "Dune", Authors: []string{"Frank Herbert"}}, nil
}

type library struct {
	id  string
	err error
}

func (l *library) Find(context.Context, audible.Book) (string, error) { return l.id, l.err }

type downloader struct {
	adds     int
	addErr   error
	progress chaptarr.Progress
	err      error
	during   func() // runs while a call is under way
}

func (d *downloader) Add(context.Context, audible.Book) (int, error) {
	d.adds++
	if d.during != nil {
		d.during()
	}
	if d.addErr != nil {
		return 0, d.addErr
	}
	return 7, nil
}

func (d *downloader) Progress(context.Context, int) (chaptarr.Progress, error) {
	return d.progress, d.err
}

type rig struct {
	*Service
	t   *testing.T
	lib *library
	dl  *downloader
	at  time.Time
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, lib: &library{}, dl: &downloader{}, at: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)}
	r.Service = New(&memory{values: map[string][]byte{}}, func() Services { return Services{catalog{}, r.lib, r.dl} })
	r.now = func() time.Time { return r.at }
	return r
}

func (r *rig) create(p Person) {
	r.t.Helper()
	if _, err := r.Create(r.t.Context(), dune, p); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) approve() *Request {
	r.t.Helper()
	got, err := r.Approve(r.t.Context(), dune)
	if err != nil {
		r.t.Fatal(err)
	}
	return got
}

func (r *rig) tick() {
	r.t.Helper()
	r.at = r.at.Add(time.Minute)
	if err := r.Tick(r.t.Context()); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) only() *Request {
	r.t.Helper()
	all, err := r.All(r.t.Context())
	if err != nil || len(all) != 1 {
		r.t.Fatalf("requests = %v, %v; want one", all, err)
	}
	return all[0]
}

func (r *rig) want(s Status) *Request {
	r.t.Helper()
	got := r.only()
	if got.Status != s {
		r.t.Fatalf("status = %s (%s), want %s", got.Status, got.Note, s)
	}
	return got
}

func TestFromRequestToReady(t *testing.T) {
	r := newRig(t)
	r.create(anna)
	r.create(ben)
	r.create(ben)
	if got := r.want(Waiting); len(got.Requesters) != 2 {
		t.Fatalf("requesters = %v, want Anna and Ben once each", got.Requesters)
	}
	r.tick()
	if r.want(Waiting); r.dl.adds != 0 {
		t.Fatal("a book was ordered without approval")
	}
	r.approve()
	r.want(Searching)
	r.dl.progress = chaptarr.Progress{Stage: chaptarr.Downloading, Percent: 40}
	r.tick()
	if got := r.want(Downloading); got.Percent != 40 {
		t.Fatalf("percent = %d", got.Percent)
	}
	r.dl.progress = chaptarr.Progress{Stage: chaptarr.Imported}
	r.tick()
	r.want(Downloaded) // on disk isn't ready: Silo hasn't scanned it
	r.lib.id = "book"
	r.tick()
	r.want(Ready)
	if r.dl.adds != 1 {
		t.Fatalf("ordered %d times", r.dl.adds)
	}
}

func TestCreateRefuses(t *testing.T) {
	r := newRig(t)
	r.lib.id = "book"
	if _, err := r.Create(t.Context(), dune, anna); !errors.Is(err, errInLibrary) {
		t.Fatalf("in the library: %v", err)
	}
	r.lib.id = ""
	if _, err := r.Create(t.Context(), "B000000000", anna); !errors.Is(err, errNoBook) {
		t.Fatalf("unknown book: %v", err)
	}
	r.create(anna)
	if _, err := r.Decline(t.Context(), dune, "Too long"); err != nil {
		t.Fatal(err)
	}
	if got := r.want(Declined); got.Reason != "Too long" {
		t.Fatalf("reason = %q", got.Reason)
	}
	if _, err := r.Create(t.Context(), dune, ben); !errors.Is(err, errDeclined) {
		t.Fatalf("declined book: %v", err)
	}
	if got := r.approve(); got.Status != Searching || got.Reason != "" {
		t.Fatalf("approved after all: %+v", got)
	}
}

func TestWithdraw(t *testing.T) {
	r := newRig(t)
	r.create(anna)
	r.create(ben)
	if err := r.Withdraw(t.Context(), dune, Person{UserID: 9, ProfileID: "1"}); !errors.Is(err, errNotFound) {
		t.Fatalf("someone else's request: %v", err)
	}
	if err := r.Withdraw(t.Context(), dune, anna); err != nil {
		t.Fatal(err)
	}
	if got := r.only(); got.RequestedBy(anna) || !got.RequestedBy(ben) {
		t.Fatalf("requesters = %v", got.Requesters)
	}
	r.approve()
	if err := r.Withdraw(t.Context(), dune, ben); !errors.Is(err, errDecided) {
		t.Fatalf("after approval: %v", err)
	}
}

func TestOrderFailures(t *testing.T) {
	t.Run("an outage is retried, less and less often", func(t *testing.T) {
		r := newRig(t)
		r.create(anna)
		r.dl.addErr = errors.New("couldn't reach Chaptarr")
		if got := r.approve(); got.Status != Approved || got.Note == "" {
			t.Fatalf("after an outage: %+v", got)
		}
		for range 20 {
			r.tick()
		}
		if r.dl.adds < 4 || r.dl.adds > 6 {
			t.Fatalf("tried %d times in 20 minutes", r.dl.adds)
		}
		r.dl.addErr = nil
		r.at = r.at.Add(time.Hour)
		r.tick()
		r.want(Searching)
	})
	t.Run("an endless outage ends as a problem", func(t *testing.T) {
		r := newRig(t)
		r.create(anna)
		r.dl.addErr = errors.New("down")
		r.approve()
		for range maxAttempts {
			r.at = r.at.Add(time.Hour)
			r.tick()
		}
		r.want(Problem)
	})
	t.Run("a refusal waits for the administrator", func(t *testing.T) {
		for _, err := range []error{chaptarr.ErrNoMatch, &internal.StatusError{Service: "Chaptarr", Status: 409}} {
			r := newRig(t)
			r.create(anna)
			r.dl.addErr = err
			r.approve()
			r.tick()
			if r.want(Problem); r.dl.adds != 1 {
				t.Fatalf("%v: tried %d times", err, r.dl.adds)
			}
			r.dl.addErr = nil
			if _, err := r.Retry(t.Context(), dune); err != nil {
				t.Fatal(err)
			}
			r.want(Searching)
		}
	})
	t.Run("a book that is being prepared is added later", func(t *testing.T) {
		r := newRig(t)
		r.create(anna)
		r.dl.addErr = chaptarr.ErrPreparing
		r.approve()
		r.dl.addErr = nil
		r.tick()
		r.want(Approved)
		r.at = r.at.Add(10 * time.Minute)
		r.tick()
		r.want(Searching)
	})
}

func TestTrackingFailures(t *testing.T) {
	r := newRig(t)
	r.create(anna)
	r.approve()
	r.dl.err = errors.New("couldn't reach Chaptarr")
	r.tick()
	r.want(Searching)
	r.dl.err = nil
	r.dl.progress = chaptarr.Progress{Stage: chaptarr.Blocked, Message: "Unpack failed"}
	r.tick()
	r.want(Problem)
	r.dl.progress = chaptarr.Progress{Stage: chaptarr.Downloading} // fixed in Chaptarr
	r.tick()
	r.want(Downloading)
	r.dl.err = chaptarr.ErrGone
	r.tick()
	if got := r.want(Problem); got.ChaptarrID != 0 {
		t.Fatal("a retry must add the book again")
	}
}

func TestDecisionsDuringAStep(t *testing.T) {
	t.Run("removed", func(t *testing.T) {
		r := newRig(t)
		r.create(anna)
		r.dl.during = func() {
			if err := r.Remove(t.Context(), dune); err != nil {
				t.Error(err)
			}
		}
		if got := r.approve(); got != nil {
			t.Fatalf("a removed request came back: %+v", got)
		}
		if all, _ := r.All(t.Context()); len(all) != 0 {
			t.Fatalf("a removed request came back: %+v", all)
		}
	})
	t.Run("joined and approved twice", func(t *testing.T) {
		r := newRig(t)
		r.create(anna)
		r.dl.during = func() {
			r.create(ben)
			if err := r.Tick(t.Context()); err != nil {
				t.Error(err)
			}
			if _, err := r.Approve(t.Context(), dune); !errors.Is(err, errDecided) {
				t.Errorf("second approval: %v", err)
			}
		}
		r.approve()
		if got := r.want(Searching); !got.RequestedBy(ben) || r.dl.adds != 1 {
			t.Fatalf("requesters %v, ordered %d times", got.Requesters, r.dl.adds)
		}
	})
}

func TestWithoutSettings(t *testing.T) {
	r := New(&memory{values: map[string][]byte{}}, func() Services { return Services{Catalog: catalog{}} })
	if _, err := r.Create(t.Context(), dune, anna); err != nil {
		t.Fatal(err)
	}
	got, err := r.Approve(t.Context(), dune)
	if err != nil || got.Status != Approved || got.Note == "" {
		t.Fatalf("Approve() = %+v, %v", got, err)
	}
}

// Chaptarr can import a download under another entry for the same book. The
// requested entry then stays blocked and never gets a file.
func TestReadyWhenChaptarrFiledItElsewhere(t *testing.T) {
	r := newRig(t)
	r.create(anna)
	r.approve()
	r.dl.progress = chaptarr.Progress{Stage: chaptarr.Blocked, Message: "Imported files do not match the grabbed book rows"}
	r.tick()
	r.want(Problem)
	r.lib.id = "book"
	r.tick()
	if got := r.want(Ready); got.Note != "" {
		t.Fatalf("note = %q", got.Note)
	}
}
