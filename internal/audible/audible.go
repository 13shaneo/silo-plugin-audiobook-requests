// Package audible searches Audible's public catalog. It needs no account.
package audible

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/13shaneo/silo-plugin-audiobook-requests/internal"
)

// Regions maps a store to its domain.
var Regions = map[string]string{
	"us": "com", "uk": "co.uk", "ca": "ca", "au": "com.au", "de": "de", "fr": "fr",
	"it": "it", "es": "es", "in": "in", "jp": "co.jp", "br": "com.br",
}

// Book is one audiobook in the catalog.
type Book struct {
	ASIN      string   `json:"asin"`
	Title     string   `json:"title"`
	Subtitle  string   `json:"subtitle,omitempty"`
	Authors   []string `json:"authors,omitempty"`
	Narrators []string `json:"narrators,omitempty"`
	Series    string   `json:"series,omitempty"`
	Cover     string   `json:"cover,omitempty"`
	Released  string   `json:"released,omitempty"`
	Language  string   `json:"language,omitempty"`
	Minutes   int      `json:"minutes,omitempty"`
}

var asinPattern = regexp.MustCompile(`^[A-Z0-9]{10}$`)

// ValidASIN reports whether s has the form of an Audible ID.
func ValidASIN(s string) bool { return asinPattern.MatchString(s) }

// Client searches one store.
type Client struct{ http *internal.Client }

// New returns a client for a region, or for the US store if it isn't known.
func New(region string) *Client {
	domain, ok := Regions[strings.ToLower(strings.TrimSpace(region))]
	if !ok {
		domain = "com"
	}
	return NewWithURL("https://api.audible." + domain)
}

// NewWithURL returns a client for another address.
func NewWithURL(base string) *Client {
	return &Client{http: internal.NewClient("Audible", base, http.Header{})}
}

type product struct {
	ASIN        string            `json:"asin"`
	Title       string            `json:"title"`
	Subtitle    string            `json:"subtitle"`
	Authors     []named           `json:"authors"`
	Narrators   []named           `json:"narrators"`
	ReleaseDate string            `json:"release_date"`
	Language    string            `json:"language"`
	Minutes     int               `json:"runtime_length_min"`
	Images      map[string]string `json:"product_images"`
	Series      []struct {
		Title    string `json:"title"`
		Sequence string `json:"sequence"`
	} `json:"series"`
}

type named struct {
	Name string `json:"name"`
}

func options() url.Values {
	return url.Values{
		"response_groups": {"contributors,product_desc,product_attrs,media,series"},
		"image_sizes":     {"500"},
	}
}

// Search finds audiobooks by title, author or narrator.
func (c *Client) Search(ctx context.Context, text string, limit int) ([]Book, error) {
	query := options()
	query.Set("keywords", text)
	query.Set("num_results", strconv.Itoa(limit))
	query.Set("products_sort_by", "Relevance")
	var answer struct {
		Products []product `json:"products"`
	}
	if _, err := c.http.Do(ctx, http.MethodGet, "/1.0/catalog/products", query, nil, &answer); err != nil {
		return nil, err
	}
	books := make([]Book, 0, len(answer.Products))
	for _, p := range answer.Products {
		if book, ok := p.book(); ok {
			books = append(books, book)
		}
	}
	return books, nil
}

// Get looks one audiobook up by its ID. It returns nil if there is none.
func (c *Client) Get(ctx context.Context, asin string) (*Book, error) {
	var answer struct {
		Product product `json:"product"`
	}
	_, err := c.http.Do(ctx, http.MethodGet, "/1.0/catalog/products/"+url.PathEscape(asin), options(), nil, &answer)
	if internal.Refused(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	book, ok := answer.Product.book()
	if !ok {
		return nil, nil
	}
	return &book, nil
}

func (p product) book() (Book, bool) {
	if !ValidASIN(p.ASIN) || strings.TrimSpace(p.Title) == "" {
		return Book{}, false
	}
	book := Book{
		ASIN: p.ASIN, Title: p.Title, Subtitle: p.Subtitle, Authors: names(p.Authors), Narrators: names(p.Narrators),
		Released: p.ReleaseDate, Language: p.Language, Minutes: p.Minutes,
	}
	if cover := p.Images["500"]; strings.HasPrefix(cover, "https://") {
		book.Cover = cover
	}
	if len(p.Series) > 0 && p.Series[0].Title != "" {
		book.Series = p.Series[0].Title
		if n := p.Series[0].Sequence; n != "" {
			book.Series += ", book " + n
		}
	}
	return book, true
}

func names(list []named) []string {
	var out []string
	for _, n := range list {
		if s := strings.TrimSpace(n.Name); s != "" {
			out = append(out, s)
		}
	}
	return out
}
