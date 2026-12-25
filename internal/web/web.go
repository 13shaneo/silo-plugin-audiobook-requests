// Package web serves the Audiobooks page and the calls it makes.
package web

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"log"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/httproute"

	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/audible"
	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/requests"
)

//go:embed page.html
var page []byte

// Server handles the plugin's http_routes.v1 calls. Silo has signed the
// viewer in and says who they are in headers that a browser can't set.
type Server struct {
	pluginv1.UnimplementedHttpRoutesServer
	Requests func() *requests.Service // nil until Silo has connected
}

const (
	pagePath  = "/audiobooks"
	apiPath   = pagePath + "/api/"
	adminPath = apiPath + "admin/"
)

type viewer struct {
	requests.Person
	admin bool
}

// Handle answers one request.
func (s *Server) Handle(ctx context.Context, req *pluginv1.HandleHTTPRequest) (*pluginv1.HandleHTTPResponse, error) {
	who, ok := httproute.ViewerOf(req)
	if !ok {
		return failure(http.StatusUnauthorized, "Sign in to Silo to request audiobooks."), nil
	}
	path := req.GetPath()
	if path == pagePath && req.GetMethod() == http.MethodGet {
		return &pluginv1.HandleHTTPResponse{
			StatusCode: http.StatusOK,
			Headers:    map[string]string{"Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-cache"},
			Body:       page,
		}, nil
	}
	v := viewer{Person: requests.Person{UserID: who.UserID, ProfileID: who.ProfileID, Name: who.ProfileName}, admin: who.Admin}
	if v.Name == "" {
		v.Name = who.UserName
	}
	// The manifest limits these routes to administrators too.
	if strings.HasPrefix(path, adminPath) && !v.admin {
		return failure(http.StatusForbidden, "Only an administrator can do this."), nil
	}
	service := s.Requests()
	if service == nil {
		return failure(http.StatusServiceUnavailable, "The plugin is still starting. Try again in a moment."), nil
	}

	var (
		answer any
		err    error
	)
	switch req.GetMethod() {
	case http.MethodGet:
		switch path {
		case apiPath + "search":
			answer, err = search(ctx, service, v, req.GetQuery().GetFields()["q"].GetStringValue())
		case apiPath + "requests":
			answer, err = list(ctx, service, v)
		default:
			return failure(http.StatusNotFound, "Not found."), nil
		}
	case http.MethodPost:
		// Another site's form can't send JSON, so this keeps it from acting
		// with the viewer's cookie.
		if media, _, _ := mime.ParseMediaType(httproute.Header(req, "Content-Type")); media != "application/json" {
			return failure(http.StatusUnsupportedMediaType, "Send JSON."), nil
		}
		var body struct {
			ASIN   string `json:"asin"`
			Reason string `json:"reason"`
		}
		if json.Unmarshal(req.GetBody(), &body) != nil || !audible.ValidASIN(body.ASIN) {
			return failure(http.StatusBadRequest, "That isn't a valid audiobook."), nil
		}
		if err = act(ctx, service, v, path, body.ASIN, clean(body.Reason)); errors.Is(err, errNoRoute) {
			return failure(http.StatusNotFound, "Not found."), nil
		}
		answer = struct{}{}
	default:
		return failure(http.StatusMethodNotAllowed, "Not allowed."), nil
	}

	var refusal requests.Refusal
	switch {
	case errors.As(err, &refusal):
		return failure(http.StatusConflict, refusal.Error()), nil
	case err != nil:
		log.Printf("audiobook requests: %s %s: %v", req.GetMethod(), path, err)
		return failure(http.StatusBadGateway, "Something didn't answer. Try again in a moment."), nil
	}
	return reply(http.StatusOK, answer), nil
}

var errNoRoute = errors.New("no such route")

func act(ctx context.Context, service *requests.Service, v viewer, path, asin, reason string) error {
	var err error
	switch path {
	case apiPath + "request":
		_, err = service.Create(ctx, asin, v.Person)
	case apiPath + "withdraw":
		err = service.Withdraw(ctx, asin, v.Person)
	case adminPath + "approve":
		_, err = service.Approve(ctx, asin)
	case adminPath + "decline":
		_, err = service.Decline(ctx, asin, reason)
	case adminPath + "retry":
		_, err = service.Retry(ctx, asin)
	case adminPath + "ready":
		_, err = service.MarkReady(ctx, asin)
	case adminPath + "remove":
		err = service.Remove(ctx, asin)
	default:
		err = errNoRoute
	}
	return err
}

// entry is a book as the page shows it.
type entry struct {
	audible.Book
	Status    requests.Status `json:"status,omitempty"`
	Mine      bool            `json:"mine,omitempty"`
	InLibrary bool            `json:"in_library,omitempty"`
	Percent   int             `json:"percent,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	Requested time.Time       `json:"requested,omitzero"`
	// For administrators only.
	Note       string   `json:"note,omitempty"`
	Requesters []string `json:"requesters,omitempty"`
}

func describe(r *requests.Request, v viewer, withNames bool) entry {
	e := entry{Book: r.Book, Status: r.Status, Mine: r.RequestedBy(v.Person), Percent: r.Percent, Requested: r.CreatedAt}
	if e.Mine || withNames {
		e.Reason = r.Reason
	}
	if withNames {
		e.Note = r.Note
		for _, p := range r.Requesters {
			e.Requesters = append(e.Requesters, p.Name)
		}
	}
	return e
}

func list(ctx context.Context, service *requests.Service, v viewer) (any, error) {
	all, err := service.All(ctx)
	if err != nil {
		return nil, err
	}
	answer := struct {
		Admin bool     `json:"admin"`
		Setup []string `json:"setup,omitempty"`
		Mine  []entry  `json:"mine"`
		All   []entry  `json:"all,omitempty"`
	}{Admin: v.admin, Mine: []entry{}}
	for _, r := range all {
		if r.RequestedBy(v.Person) {
			answer.Mine = append(answer.Mine, describe(r, v, false))
		}
		if v.admin {
			answer.All = append(answer.All, describe(r, v, true))
		}
	}
	if v.admin {
		services := service.Services()
		if services.Downloader == nil {
			answer.Setup = append(answer.Setup, "Add Chaptarr's address and API key, so approved books can be downloaded.")
		}
		if services.Library == nil {
			answer.Setup = append(answer.Setup, "Add a Silo API key, so the plugin can see which books are in the library.")
		}
	}
	return answer, nil
}

func search(ctx context.Context, service *requests.Service, v viewer, text string) (any, error) {
	text = clean(text)
	if text == "" {
		return map[string]any{"books": []entry{}}, nil
	}
	services := service.Services()
	books, err := services.Catalog.Search(ctx, text, 20)
	if err != nil {
		return nil, err
	}
	all, err := service.All(ctx)
	if err != nil {
		return nil, err
	}
	byASIN := make(map[string]*requests.Request, len(all))
	for _, r := range all {
		byASIN[r.Book.ASIN] = r
	}
	entries := make([]entry, len(books))
	for i, book := range books {
		if r := byASIN[book.ASIN]; r != nil {
			entries[i] = describe(r, v, false)
		} else {
			entries[i] = entry{Book: book}
		}
	}
	if services.Library != nil {
		inLibrary(ctx, services.Library, entries)
	}
	return map[string]any{"books": entries}, nil
}

// inLibrary marks the books Silo already has. It only saves people a click,
// since a request checks again, so a slow or failed answer is left out.
func inLibrary(ctx context.Context, library requests.Library, entries []entry) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	slots := make(chan struct{}, 5)
	var wg sync.WaitGroup
	for i := range entries {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			id, _ := library.Find(ctx, entries[i].Book)
			entries[i].InLibrary = id != ""
		})
	}
	wg.Wait()
}

func clean(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200])
	}
	return s
}

func reply(status int, body any) *pluginv1.HandleHTTPResponse {
	encoded, err := json.Marshal(body)
	if err != nil {
		status, encoded = http.StatusInternalServerError, []byte(`{"error":"Something went wrong."}`)
	}
	return &pluginv1.HandleHTTPResponse{
		StatusCode: int32(status),
		Headers:    map[string]string{"Content-Type": "application/json", "Cache-Control": "no-store"},
		Body:       encoded,
	}
}

func failure(status int, text string) *pluginv1.HandleHTTPResponse {
	return reply(status, map[string]string{"error": text})
}
