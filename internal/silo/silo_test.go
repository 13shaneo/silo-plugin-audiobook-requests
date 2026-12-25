package silo

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/audible"
)

func TestFind(t *testing.T) {
	profiles := `{"items":[{"id":"kid"},{"id":"main","is_primary":true}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "Bearer key":
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/api/v2/profiles":
			_, _ = w.Write([]byte(profiles))
		case r.URL.Path != "/api/v2/catalog", r.Header.Get("X-Profile-Id") != "main":
			w.WriteHeader(http.StatusUnprocessableEntity)
		default:
			_, _ = w.Write([]byte(`{"items":[{"content_id":"1","title":"Dune Messiah","authors":["Frank Herbert"]},{"content_id":"2","title":"Dune","authors":["Frank Herbert"]}]}`))
		}
	}))
	defer srv.Close()

	client := New(srv.URL, "key")
	for title, want := range map[string]string{"Dune": "2", "Children of Dune": ""} {
		if id, err := client.Find(t.Context(), audible.Book{Title: title, Authors: []string{"Frank Herbert"}}); err != nil || id != want {
			t.Errorf("Find(%q) = %q, %v; want %q", title, id, err, want)
		}
	}
	if err := New(srv.URL, "wrong").Check(t.Context()); err == nil || !strings.Contains(err.Error(), "refused the API key") {
		t.Errorf("wrong key: %v", err)
	}
	profiles = `{"items":[{"id":"main","is_primary":true,"has_pin":true}]}`
	if err := New(srv.URL, "key").Check(t.Context()); err == nil || !strings.Contains(err.Error(), "PIN") {
		t.Errorf("locked profile: %v", err)
	}
}
