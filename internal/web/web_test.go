package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/audible"
	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/requests"
)

const dune = `{"asin":"B002V1OF70","reason":"No"}`

type state map[string][]byte

func (s state) Read(_ context.Context, key string) ([]byte, bool, error) {
	v, ok := s[key]
	return v, ok, nil
}

func (s state) Update(_ context.Context, key string, change func([]byte, bool) ([]byte, error)) error {
	next, err := change(s[key], s[key] != nil)
	if err == nil {
		s[key] = next
	}
	return err
}

type catalog struct{}

var book = audible.Book{ASIN: "B002V1OF70", Title: "Dune", Authors: []string{"Frank Herbert"}}

func (catalog) Search(context.Context, string, int) ([]audible.Book, error) {
	return []audible.Book{book}, nil
}
func (catalog) Get(context.Context, string) (*audible.Book, error) { return &book, nil }

type caller struct {
	t      *testing.T
	server *Server
}

// call sends a request as a user, who is an administrator when named admin.
func (c caller) call(user, name, method, path, body string) (int, string) {
	c.t.Helper()
	role := "user"
	if name == "admin" {
		role = "admin"
	}
	headers := map[string]string{"Content-Type": "application/json"}
	if user != "" {
		headers["X-Silo-User-Id"], headers["X-Silo-User-Role"] = user, role
		headers["X-Silo-Profile-Id"], headers["X-Silo-Profile-Name"] = "1", name
	}
	query, _ := structpb.NewStruct(map[string]any{"q": "dune"})
	res, err := c.server.Handle(c.t.Context(), &pluginv1.HandleHTTPRequest{Method: method, Path: path, Headers: headers, Query: query, Body: []byte(body)})
	if err != nil {
		c.t.Fatal(err)
	}
	return int(res.GetStatusCode()), string(res.GetBody())
}

func newCaller(t *testing.T) caller {
	service := requests.New(state{}, func() requests.Services { return requests.Services{Catalog: catalog{}} })
	return caller{t, &Server{Requests: func() *requests.Service { return service }}}
}

func TestAccess(t *testing.T) {
	c := newCaller(t)
	if code, _ := c.call("", "", "GET", "/audiobooks", ""); code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", code)
	}
	if code, body := c.call("2", "Anna", "GET", "/audiobooks", ""); code != 200 || !strings.Contains(body, "<title>Audiobook Requests") {
		t.Fatalf("page: %d", code)
	}
	if code, body := c.call("2", "Anna", "POST", "/audiobooks/api/request", dune); code != 200 {
		t.Fatalf("request: %d %s", code, body)
	}
	for _, action := range []string{"approve", "decline", "retry", "ready", "remove"} {
		if code, _ := c.call("2", "Anna", "POST", "/audiobooks/api/admin/"+action, dune); code != http.StatusForbidden {
			t.Fatalf("%s by a user: %d", action, code)
		}
	}
	if code, _ := c.call("1", "admin", "POST", "/audiobooks/api/admin/decline", dune); code != 200 {
		t.Fatalf("decline by an administrator: %d", code)
	}
	if code, body := c.call("3", "Ben", "POST", "/audiobooks/api/request", dune); code != http.StatusConflict || !strings.Contains(body, "declined") {
		t.Fatalf("declined book: %d %s", code, body)
	}
	if code, _ := c.call("1", "admin", "POST", "/audiobooks/api/admin/approve", `{"asin":"../x"}`); code != http.StatusBadRequest {
		t.Fatalf("bad ID: %d", code)
	}
}

func TestOthersSeeNoNames(t *testing.T) {
	c := newCaller(t)
	c.call("2", "Anna", "POST", "/audiobooks/api/request", dune)
	c.call("1", "admin", "POST", "/audiobooks/api/admin/decline", dune)

	for _, path := range []string{"/audiobooks/api/requests", "/audiobooks/api/search"} {
		code, body := c.call("3", "Ben", "GET", path, "")
		if code != 200 || strings.Contains(body, "Anna") || strings.Contains(body, `"reason"`) {
			t.Fatalf("%s for someone else: %d %s", path, code, body)
		}
	}
	_, body := c.call("3", "Ben", "GET", "/audiobooks/api/search", "")
	var found struct{ Books []entry }
	if err := json.Unmarshal([]byte(body), &found); err != nil || len(found.Books) != 1 || found.Books[0].Status != requests.Declined || found.Books[0].Mine {
		t.Fatalf("search = %s", body)
	}
	if _, body := c.call("2", "Anna", "GET", "/audiobooks/api/requests", ""); !strings.Contains(body, `"reason":"No"`) || strings.Contains(body, `"all"`) {
		t.Fatalf("Anna sees %s", body)
	}
	if _, body := c.call("1", "admin", "GET", "/audiobooks/api/requests", ""); !strings.Contains(body, `"requesters":["Anna"]`) || !strings.Contains(body, `"setup"`) {
		t.Fatalf("the administrator sees %s", body)
	}
}

func TestOnlyJSONChangesThings(t *testing.T) {
	c := newCaller(t)
	res, _ := c.server.Handle(t.Context(), &pluginv1.HandleHTTPRequest{Method: "POST", Path: "/audiobooks/api/request", Body: []byte(dune),
		Headers: map[string]string{"X-Silo-User-Id": "2", "X-Silo-User-Role": "user", "Content-Type": "text/plain"}})
	if res.GetStatusCode() != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d", res.GetStatusCode())
	}
}
