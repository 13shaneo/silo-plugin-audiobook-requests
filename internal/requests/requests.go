// Package requests keeps the audiobook requests: who asked for what, what the
// administrator decided, and how the download is going.
package requests

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"time"

	"github.com/13shaneo/silo-plugin-audiobook-requests/internal"
	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/audible"
	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/chaptarr"
)

// Status is where a request stands.
type Status string

const (
	Waiting     Status = "waiting"     // for the administrator
	Declined    Status = "declined"    //
	Approved    Status = "approved"    // not in Chaptarr yet
	Searching   Status = "searching"   // Chaptarr has no download yet
	Downloading Status = "downloading" //
	Importing   Status = "importing"   // Chaptarr is filing the download
	Downloaded  Status = "downloaded"  // on disk, not in Silo's library yet
	Ready       Status = "ready"       // in Silo's library
	Problem     Status = "problem"     // needs the administrator
)

// Person is one profile of one account. Profile IDs repeat across accounts.
type Person struct {
	UserID    int    `json:"user_id"`
	ProfileID string `json:"profile_id,omitempty"`
	Name      string `json:"name,omitempty"`
}

func (p Person) same(o Person) bool { return p.UserID == o.UserID && p.ProfileID == o.ProfileID }

// Request is one requested book. There is at most one per book, and everyone
// who asked for it is on it.
type Request struct {
	Book       audible.Book `json:"book"`
	Status     Status       `json:"status"`
	Requesters []Person     `json:"requesters"`
	Reason     string       `json:"reason,omitempty"` // why it was declined, for the requesters
	Note       string       `json:"note,omitempty"`   // what is going on, for the administrator
	Percent    int          `json:"percent,omitempty"`
	ChaptarrID int          `json:"chaptarr_id,omitempty"`
	CreatedAt  time.Time    `json:"created_at"`
	UpdatedAt  time.Time    `json:"updated_at"`

	// Import is an import that the plugin runs in Chaptarr. ImportError says
	// why the last one failed, and stops it from trying the download again.
	Import      *chaptarr.Import `json:"import,omitempty"`
	ImportError string           `json:"import_error,omitempty"`

	Attempts   int       `json:"attempts,omitempty"`
	NextTry    time.Time `json:"next_try,omitzero"`
	Lease      string    `json:"lease,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
}

// RequestedBy reports whether p asked for the book.
func (r *Request) RequestedBy(p Person) bool { return slices.ContainsFunc(r.Requesters, p.same) }

// tracked reports whether there is something to do or check in the background.
func (r *Request) tracked() bool {
	switch r.Status {
	case Approved, Searching, Downloading, Importing, Downloaded:
		return true
	case Problem:
		return r.ChaptarrID > 0 // it may get fixed in Chaptarr
	}
	return false
}

// Refusal is an error whose text is meant for the person who asked.
type Refusal string

func (r Refusal) Error() string { return string(r) }

const (
	errNotFound  Refusal = "This request no longer exists."
	errDecided   Refusal = "This request has already been decided."
	errInLibrary Refusal = "This audiobook is already in the library."
	errDeclined  Refusal = "This audiobook was requested before and declined."
	errNoBook    Refusal = "Audible doesn't have this audiobook anymore."
)

// Catalog finds books people can ask for.
type Catalog interface {
	Search(ctx context.Context, text string, limit int) ([]audible.Book, error)
	Get(ctx context.Context, asin string) (*audible.Book, error)
}

// Library is Silo's own library.
type Library interface {
	Find(ctx context.Context, book audible.Book) (contentID string, err error)
}

// Downloader gets approved books.
type Downloader interface {
	Add(ctx context.Context, book audible.Book) (id int, err error)
	Progress(ctx context.Context, id int) (chaptarr.Progress, error)
	FinishImport(ctx context.Context, id int, book audible.Book, running chaptarr.Import) (chaptarr.Import, error)
}

// Services are the outside services, as currently configured. Library and
// Downloader are nil until an administrator has set them up.
type Services struct {
	Catalog    Catalog
	Library    Library
	Downloader Downloader
}

// Service is the request system.
type Service struct {
	store    store
	services func() Services
	now      func() time.Time
}

// New returns a service that reads its outside services on every use, so new
// settings apply at once.
func New(state State, services func() Services) *Service {
	return &Service{store: store{state}, services: services, now: time.Now}
}

// Services returns the services as currently configured.
func (s *Service) Services() Services { return s.services() }

// All returns every request, newest first.
func (s *Service) All(ctx context.Context) ([]*Request, error) { return s.store.all(ctx) }

// Create asks for a book, or joins the request someone else made for it.
func (s *Service) Create(ctx context.Context, asin string, person Person) (*Request, error) {
	services := s.services()
	book, err := services.Catalog.Get(ctx, asin)
	if err != nil {
		return nil, err
	}
	if book == nil || book.ASIN != asin {
		return nil, errNoBook
	}
	known := services.Library != nil
	if known {
		id, err := services.Library.Find(ctx, *book)
		if id != "" {
			return nil, errInLibrary
		}
		// The administrator still decides, so a failed check only means that
		// the library can't be ruled out.
		known = err == nil
	}
	now := s.now()
	return s.store.update(ctx, asin, func(r *Request) (*Request, error) {
		switch {
		case r == nil, r.Status == Ready && known: // removed from the library since
			return &Request{Book: *book, Status: Waiting, Requesters: []Person{person}, CreatedAt: now, UpdatedAt: now}, nil
		case r.Status == Declined:
			return nil, errDeclined
		case r.Status == Ready:
			return nil, errInLibrary
		case !r.RequestedBy(person):
			r.Requesters = append(r.Requesters, person)
		}
		return r, nil
	})
}

// Withdraw takes a person off a request that waits for a decision. The
// request goes when nobody is left on it.
func (s *Service) Withdraw(ctx context.Context, asin string, person Person) error {
	_, err := s.store.update(ctx, asin, func(r *Request) (*Request, error) {
		if r == nil || !r.RequestedBy(person) {
			return nil, errNotFound
		}
		if r.Status != Waiting {
			return nil, errDecided
		}
		r.Requesters = slices.DeleteFunc(r.Requesters, person.same)
		if len(r.Requesters) == 0 {
			return nil, nil
		}
		return r, nil
	})
	return err
}

// Approve accepts a waiting or declined request and starts it.
func (s *Service) Approve(ctx context.Context, asin string) (*Request, error) {
	return s.start(ctx, asin, Waiting, Declined)
}

// Retry starts a request again that had a problem.
func (s *Service) Retry(ctx context.Context, asin string) (*Request, error) {
	return s.start(ctx, asin, Problem, Approved)
}

func (s *Service) start(ctx context.Context, asin string, from ...Status) (*Request, error) {
	_, err := s.change(ctx, asin, func(r *Request) { r.Status = Approved }, from...)
	if err != nil {
		return nil, err
	}
	// The decision is stored. If this first try fails, the background task
	// goes on with it.
	return s.advance(ctx, asin)
}

// Decline turns a waiting request down.
func (s *Service) Decline(ctx context.Context, asin, reason string) (*Request, error) {
	return s.change(ctx, asin, func(r *Request) { r.Status, r.Reason = Declined, reason }, Waiting)
}

// MarkReady finishes a request by hand, for a book that Silo lists under
// another title.
func (s *Service) MarkReady(ctx context.Context, asin string) (*Request, error) {
	return s.change(ctx, asin, func(r *Request) { r.Status = Ready }, Approved, Searching, Downloading, Importing, Downloaded, Problem)
}

// Remove forgets a request. It changes nothing in Chaptarr.
func (s *Service) Remove(ctx context.Context, asin string) error {
	_, err := s.store.update(ctx, asin, func(r *Request) (*Request, error) {
		if r == nil {
			return nil, errNotFound
		}
		return nil, nil
	})
	return err
}

// change applies an administrator's decision to a request in one of the from
// statuses. It clears the lease, so that a background step that is running
// can't overwrite the decision.
func (s *Service) change(ctx context.Context, asin string, apply func(*Request), from ...Status) (*Request, error) {
	return s.store.update(ctx, asin, func(r *Request) (*Request, error) {
		if r == nil {
			return nil, errNotFound
		}
		if !slices.Contains(from, r.Status) {
			return nil, errDecided
		}
		r.Reason, r.Note, r.Percent, r.Attempts = "", "", 0, 0
		r.NextTry, r.Lease, r.LeaseUntil = time.Time{}, "", time.Time{}
		r.Import, r.ImportError = nil, ""
		apply(r)
		r.UpdatedAt = s.now()
		return r, nil
	})
}

const (
	leaseTime   = 4 * time.Minute // longer than one step's calls can take
	maxAttempts = 12              // about six hours
)

// Tick moves every open request on. Silo calls it once a minute.
func (s *Service) Tick(ctx context.Context) error {
	all, err := s.store.all(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, r := range all {
		if !r.tracked() {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := s.advance(ctx, r.Book.ASIN); err != nil {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

// advance takes a request one step further. A lease keeps two servers, or a
// click and the background task, from working on one request at once.
func (s *Service) advance(ctx context.Context, asin string) (*Request, error) {
	lease := rand.Text()
	var current *Request
	claimed, err := s.store.update(ctx, asin, func(r *Request) (*Request, error) {
		current = r
		now := s.now()
		if r == nil || !r.tracked() || now.Before(r.NextTry) || now.Before(r.LeaseUntil) {
			return nil, errUnchanged
		}
		r.Lease, r.LeaseUntil = lease, now.Add(leaseTime)
		return r, nil
	})
	if errors.Is(err, errUnchanged) {
		return current, nil
	}
	if err != nil {
		return nil, err
	}

	before := *claimed
	next := before
	stepCtx, cancel := context.WithTimeout(ctx, leaseTime-30*time.Second)
	s.step(stepCtx, &next)
	cancel()

	// Keep the outcome even if the browser that approved the book has gone.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	saved, err := s.store.update(saveCtx, asin, func(r *Request) (*Request, error) {
		current = r
		if r == nil || r.Lease != lease {
			return nil, errUnchanged // decided or removed meanwhile
		}
		next.Requesters = r.Requesters // someone may have joined
		next.Lease, next.LeaseUntil = "", time.Time{}
		if next.Status != before.Status {
			next.UpdatedAt = s.now()
		}
		stored := next
		return &stored, nil
	})
	if errors.Is(err, errUnchanged) {
		return current, nil
	}
	return saved, err
}

// step asks the outside services about r and changes it to match.
func (s *Service) step(ctx context.Context, r *Request) {
	services := s.services()
	if r.ChaptarrID == 0 && r.Status != Downloaded {
		s.order(ctx, services, r)
		return
	}
	if r.Status != Downloaded {
		if services.Downloader == nil {
			r.Note = "Chaptarr isn't set up. Add it in the plugin's settings."
			return
		}
		track(ctx, services.Downloader, r)
		// Chaptarr can file a download under another entry for the same book.
		// It then never finishes this one, though Silo has the book. An import
		// that runs still has to clear Chaptarr's queue.
		if r.Status != Downloaded {
			if r.Import == nil && inLibrary(ctx, services.Library, r.Book) {
				r.Status, r.Note, r.Percent = Ready, "", 0
			}
			return
		}
	}
	if services.Library == nil {
		r.Note = "Add a Silo API key in the plugin's settings so it can see when the book is in the library."
		return
	}
	switch id, err := services.Library.Find(ctx, r.Book); {
	case err != nil:
		r.Note = internal.Sentence(err)
	case id == "":
		r.Note = "Waiting for Silo to scan the book. If Silo lists it under another title, mark it as ready."
	default:
		r.Status, r.Note = Ready, ""
	}
}

// track asks Chaptarr how r's download is going, and finishes the import when
// Chaptarr stopped at it.
func track(ctx context.Context, downloader Downloader, r *Request) {
	finished := false
	if r.Import != nil {
		if finished = finishImport(ctx, downloader, r); !finished {
			return
		}
	}
	progress, err := downloader.Progress(ctx, r.ChaptarrID)
	if errors.Is(err, chaptarr.ErrGone) {
		r.Status, r.ChaptarrID, r.Percent, r.Note = Problem, 0, 0, internal.Sentence(err)
		return
	}
	if err != nil {
		r.Note = internal.Sentence(err) // keep the last known status
		return
	}
	r.Percent, r.Note = progress.Percent, progress.Message
	if progress.Importable {
		if finished {
			r.ImportError = "Chaptarr finished the import, but the book still has no files."
		}
		if r.ImportError == "" {
			r.Import = &chaptarr.Import{}
			finishImport(ctx, downloader, r)
			return
		}
		r.Note = r.ImportError
	}
	switch progress.Stage {
	case chaptarr.Searching:
		r.Status = Searching
	case chaptarr.Downloading:
		r.Status, r.ImportError = Downloading, ""
	case chaptarr.Importing:
		r.Status = Importing
	case chaptarr.Blocked:
		r.Status = Problem
	case chaptarr.Imported:
		r.Status = Downloaded
	}
}

// finishImport starts or follows an import in Chaptarr. It reports whether the
// import is done.
func finishImport(ctx context.Context, downloader Downloader, r *Request) bool {
	running, err := downloader.FinishImport(ctx, r.ChaptarrID, r.Book, *r.Import)
	r.Percent = 0
	switch {
	case err != nil:
		r.ImportError = "Chaptarr stopped at the import, and the plugin couldn't finish it. " + internal.Sentence(err)
		r.Status, r.Import, r.Note = Problem, nil, r.ImportError
		return false
	case running.Command > 0:
		r.Status, r.Import, r.Note = Importing, &running, "Chaptarr stopped at the import, so the plugin is finishing it."
		return false
	}
	r.Import, r.Note = nil, ""
	return true
}

// inLibrary reports whether Silo surely has the book.
func inLibrary(ctx context.Context, library Library, book audible.Book) bool {
	if library == nil {
		return false
	}
	id, err := library.Find(ctx, book)
	return err == nil && id != ""
}

// order sends an approved book to Chaptarr, unless Silo has it by now.
func (s *Service) order(ctx context.Context, services Services, r *Request) {
	if inLibrary(ctx, services.Library, r.Book) {
		r.Status, r.Note = Ready, ""
		return
	}
	if services.Downloader == nil {
		r.Note = "Chaptarr isn't set up. Add it in the plugin's settings."
		return
	}
	id, err := services.Downloader.Add(ctx, r.Book)
	switch {
	case err == nil:
		r.Status, r.ChaptarrID, r.Note, r.Attempts, r.NextTry = Searching, id, "", 0, time.Time{}
	case errors.Is(err, chaptarr.ErrPreparing):
		r.Note, r.NextTry = internal.Sentence(err), s.now().Add(10*time.Minute)
	case errors.Is(err, chaptarr.ErrNoMatch), internal.Refused(err):
		r.Status, r.Note = Problem, internal.Sentence(err)
	default:
		r.Attempts++
		r.Note = internal.Sentence(err)
		if r.Attempts >= maxAttempts {
			r.Status = Problem
			return
		}
		r.NextTry = s.now().Add(min(time.Minute<<(r.Attempts-1), time.Hour))
	}
}
