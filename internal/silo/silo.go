// Package silo asks the Silo server which audiobooks are in its library. The
// plugin protocol has no call for this, so it goes through Silo's web API
// with an administrator's key.
package silo

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/13shaneo/silo-plugin-audiobook-requests/internal"
	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/audible"
	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/match"
)

// DefaultURL reaches Silo from a plugin, which runs inside Silo's container.
const DefaultURL = "http://127.0.0.1:8080"

var errPIN = errors.New("the Silo API key belongs to an account whose main profile has a PIN. Use a key from an administrator account without one")

// Client talks to one Silo server.
type Client struct {
	http *internal.Client

	mu      sync.Mutex
	profile string // the key's main profile, once known
}

// New returns a client, or nil without a key.
func New(baseURL, apiKey string) *Client {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultURL
	}
	return &Client{http: internal.NewClient("Silo", baseURL, http.Header{"Authorization": {"Bearer " + apiKey}})}
}

type item struct {
	ContentID string   `json:"content_id"`
	Title     string   `json:"title"`
	Authors   []string `json:"authors"`
}

// mainProfile returns the profile the key acts as. Silo wants it named on
// every library call.
func (c *Client) mainProfile(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.profile != "" {
		return c.profile, nil
	}
	var page struct {
		Items []struct {
			ID      string `json:"id"`
			Primary bool   `json:"is_primary"`
			HasPIN  bool   `json:"has_pin"`
		} `json:"items"`
	}
	if _, err := c.http.Do(ctx, http.MethodGet, "/api/v2/profiles", nil, nil, &page); err != nil {
		return "", err
	}
	for _, p := range page.Items {
		if p.Primary {
			if p.HasPIN {
				return "", errPIN
			}
			c.profile = p.ID
			return p.ID, nil
		}
	}
	return "", errors.New("the Silo API key belongs to an account without a main profile")
}

func (c *Client) search(ctx context.Context, title string) ([]item, error) {
	profile, err := c.mainProfile(ctx)
	if err != nil {
		return nil, err
	}
	var page struct {
		Items []item `json:"items"`
	}
	_, err = c.http.With("X-Profile-Id", profile).Do(ctx, http.MethodGet, "/api/v2/catalog", url.Values{
		"q": {title}, "type": {"audiobook"}, "limit": {"50"}, "skip_total": {"true"},
	}, nil, &page)
	if err != nil {
		// The profile may have been replaced or locked, so look it up again.
		c.mu.Lock()
		c.profile = ""
		c.mu.Unlock()
	}
	return page.Items, err
}

// Find returns the ID of an audiobook in the library, or "".
func (c *Client) Find(ctx context.Context, book audible.Book) (string, error) {
	items, err := c.search(ctx, book.Title)
	if err != nil {
		return "", err
	}
	for _, it := range items {
		if match.Same(book.Title, book.Subtitle, book.Authors, it.Title, it.Authors) {
			return it.ContentID, nil
		}
	}
	return "", nil
}

// Check reports whether Silo answers and takes the key.
func (c *Client) Check(ctx context.Context) error {
	_, err := c.search(ctx, "a")
	var se *internal.StatusError
	if errors.As(err, &se) && (se.Status == http.StatusUnauthorized || se.Status == http.StatusForbidden) {
		return errors.New("Silo refused the API key. Use a key without scopes from an administrator account")
	}
	return err
}
