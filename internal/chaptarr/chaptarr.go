// Package chaptarr adds audiobooks to Chaptarr and reads how their downloads
// are going, through Chaptarr's own /api/v1.
package chaptarr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/13shaneo/silo-plugin-audiobook-requests/internal"
	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/audible"
	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/match"
)

var (
	// ErrNoMatch means Chaptarr's catalog has no book that is surely the
	// requested one.
	ErrNoMatch = errors.New("Chaptarr didn't find a book with this title and author. Add it in Chaptarr by hand, then retry")
	// ErrNoRootFolder means Chaptarr isn't set up for audiobooks yet.
	ErrNoRootFolder = errors.New("Chaptarr has no default audiobook folder. In Chaptarr, add a root folder for audiobooks with a quality and a metadata profile")
	// ErrPreparing means Chaptarr accepted the book but is still fetching its
	// author. Adding the book again later returns it.
	ErrPreparing = errors.New("Chaptarr is still loading this author's books")
	// ErrGone means the book was removed from Chaptarr.
	ErrGone = errors.New("This book was removed from Chaptarr")
)

// Client talks to one Chaptarr server.
type Client struct{ http *internal.Client }

// New returns a client, or nil when the address or key is missing.
func New(baseURL, apiKey string) *Client {
	baseURL, apiKey = strings.TrimSpace(baseURL), strings.TrimSpace(apiKey)
	if baseURL == "" || apiKey == "" {
		return nil
	}
	return &Client{http: internal.NewClient("Chaptarr", baseURL, http.Header{"X-Api-Key": {apiKey}})}
}

type rootFolder struct {
	Path      string `json:"path"`
	Default   bool   `json:"isEffectiveDefaultAudiobook"`
	Audiobook *struct {
		QualityProfileID  int `json:"qualityProfileId"`
		MetadataProfileID int `json:"metadataProfileId"`
	} `json:"audiobook"`
}

func (c *Client) audiobookFolder(ctx context.Context) (rootFolder, error) {
	var folders []rootFolder
	if _, err := c.http.Do(ctx, http.MethodGet, "/api/v1/rootfolder", nil, nil, &folders); err != nil {
		return rootFolder{}, err
	}
	for _, f := range folders {
		if f.Default && f.Audiobook != nil && f.Audiobook.QualityProfileID > 0 && f.Audiobook.MetadataProfileID > 0 {
			return f, nil
		}
	}
	return rootFolder{}, ErrNoRootFolder
}

// Check reports whether Chaptarr answers, takes the key and has a folder for
// audiobooks.
func (c *Client) Check(ctx context.Context) error {
	_, err := c.audiobookFolder(ctx)
	var se *internal.StatusError
	if errors.As(err, &se) && se.Status == http.StatusUnauthorized {
		return errors.New("Chaptarr refused the API key. Copy it from Settings > General in Chaptarr")
	}
	return err
}

// found is a lookup result. It stays a map because Chaptarr expects the whole
// result back when the book is added.
type found map[string]any

func (f found) str(name string) string { s, _ := f[name].(string); return s }

func (f found) author() string {
	author, _ := f["author"].(map[string]any)
	if name := found(author).str("authorName"); name != "" {
		return name
	}
	return f.str("authorTitle")
}

func (c *Client) lookup(ctx context.Context, term string) ([]found, error) {
	var results []found
	_, err := c.http.Do(ctx, http.MethodGet, "/api/v1/book/lookup", url.Values{"term": {term}, "mediaType": {"audiobook"}}, nil, &results)
	return results, err
}

// find looks the book up by its Audible ID, then by title and author. The
// second search accepts only an exact title and author.
func (c *Client) find(ctx context.Context, book audible.Book) (found, error) {
	byID, idErr := c.lookup(ctx, "az:"+book.ASIN)
	for _, result := range byID {
		if author, ok := result["author"].(map[string]any); ok && len(author) > 0 {
			return result, nil
		}
	}
	term := book.Title
	if len(book.Authors) > 0 {
		term += " " + book.Authors[0]
	}
	byName, err := c.lookup(ctx, term)
	if err != nil {
		return nil, err
	}
	for _, result := range byName {
		if match.Same(book.Title, book.Subtitle, book.Authors, result.str("title"), []string{result.author()}) {
			return result, nil
		}
	}
	// An ID lookup that failed outright may work later; one that found
	// nothing will not.
	if idErr != nil && !internal.Refused(idErr) {
		return nil, idErr
	}
	return nil, ErrNoMatch
}

// Add makes Chaptarr monitor this one book and search for it. Adding a book
// that Chaptarr already has returns the same ID. It leaves the author's other
// books alone.
func (c *Client) Add(ctx context.Context, book audible.Book) (int, error) {
	folder, err := c.audiobookFolder(ctx)
	if err != nil {
		return 0, err
	}
	result, err := c.find(ctx, book)
	if err != nil {
		return 0, err
	}
	if id := localCopy(result); id > 0 {
		return id, nil
	}

	author, ok := result["author"].(map[string]any)
	if !ok {
		return 0, ErrNoMatch
	}
	// A lookup result says that nothing is monitored. Sent back, that would
	// add the book without searching for it, or pause its author.
	for name := range author {
		if strings.Contains(strings.ToLower(name), "monitor") {
			delete(author, name)
		}
	}
	author["audiobookRootFolderPath"] = folder.Path
	author["audiobookQualityProfileId"] = folder.Audiobook.QualityProfileID
	author["audiobookMetadataProfileId"] = folder.Audiobook.MetadataProfileID
	result["mediaType"] = "audiobook"
	result["monitored"] = true
	result["audiobookMonitored"] = true
	delete(result, "ebookMonitored")
	result["addOptions"] = map[string]any{"searchForNewBook": true}

	var added struct {
		ID int `json:"id"`
	}
	status, err := c.http.Do(ctx, http.MethodPost, "/api/v1/book", url.Values{"mediaType": {"audiobook"}}, result, &added)
	if err != nil {
		return 0, err
	}
	if status == http.StatusAccepted || added.ID <= 0 {
		return 0, ErrPreparing
	}
	return added.ID, nil
}

// localCopy returns the ID of a copy that already has files, or 0.
func localCopy(result found) int {
	copies, _ := result["localAudiobookBooks"].([]any)
	for _, entry := range copies {
		local, _ := entry.(map[string]any)
		id, _ := local["id"].(float64)
		if files, _ := local["hasFiles"].(bool); files && id > 0 {
			return int(id)
		}
	}
	return 0
}

// Stage is how far Chaptarr is with a book.
type Stage int

const (
	Searching Stage = iota
	Downloading
	Importing
	Imported
	Blocked // needs someone to look at it in Chaptarr
)

// Progress is one book's stage. Percent is 0 to 100 while downloading.
type Progress struct {
	Stage   Stage
	Percent int
	Message string
	// Importable is set when the files are there and FinishImport may help.
	Importable bool
}

type queueItem struct {
	ID             int     `json:"id"`
	DownloadID     string  `json:"downloadId"`
	Size           float64 `json:"size"`
	SizeLeft       float64 `json:"sizeleft"`
	State          string  `json:"trackedDownloadState"`
	Status         string  `json:"trackedDownloadStatus"`
	ErrorMessage   string  `json:"errorMessage"`
	StatusMessages []struct {
		Title    string   `json:"title"`
		Messages []string `json:"messages"`
	} `json:"statusMessages"`
}

// Progress reads a book's files and downloads.
func (c *Client) Progress(ctx context.Context, bookID int) (Progress, error) {
	has, err := c.hasFiles(ctx, bookID)
	if err != nil {
		return Progress{}, err
	}
	if has {
		return Progress{Stage: Imported}, nil
	}
	queue, err := c.queue(ctx, bookID)
	if err != nil {
		return Progress{}, err
	}
	return summarize(queue), nil
}

func (c *Client) hasFiles(ctx context.Context, bookID int) (bool, error) {
	var book struct {
		HasFiles bool `json:"hasFiles"`
	}
	_, err := c.http.Do(ctx, http.MethodGet, "/api/v1/book/"+strconv.Itoa(bookID), nil, nil, &book)
	var se *internal.StatusError
	if errors.As(err, &se) && se.Status == http.StatusNotFound {
		return false, ErrGone
	}
	return book.HasFiles, err
}

func (c *Client) queue(ctx context.Context, bookID int) ([]queueItem, error) {
	var queue []queueItem
	_, err := c.http.Do(ctx, http.MethodGet, "/api/v1/queue/details", url.Values{"bookIds": {strconv.Itoa(bookID)}, "includeBook": {"false"}}, nil, &queue)
	return queue, err
}

// summarize reports the download that is furthest along. Failed ones don't
// count while another is running.
func summarize(queue []queueItem) Progress {
	best, rank := Progress{Stage: Searching}, 0
	for _, item := range queue {
		p, r := item.progress()
		if r > rank || r == rank && p.Percent > best.Percent {
			best, rank = p, r
		}
	}
	return best
}

func (q queueItem) progress() (Progress, int) {
	switch strings.ToLower(q.State) {
	case "importing", "imported":
		return Progress{Stage: Importing}, 5
	case "importpending":
		if !strings.EqualFold(q.Status, "ok") && q.Status != "" {
			return Progress{Stage: Blocked, Message: q.message("Chaptarr couldn't import the download"), Importable: true}, 3
		}
		return Progress{Stage: Importing}, 5
	case "importblocked":
		return Progress{Stage: Blocked, Message: q.message("Chaptarr couldn't import the download"), Importable: true}, 3
	case "downloadfailed", "downloadfailedpending", "ignored":
		return Progress{Stage: Searching, Message: "A download failed. Chaptarr decides whether to try another one."}, 1
	}
	if strings.EqualFold(q.Status, "error") {
		return Progress{Stage: Blocked, Message: q.message("The download has a problem")}, 2
	}
	p := Progress{Stage: Downloading}
	if q.Size > 0 && q.SizeLeft >= 0 && q.SizeLeft <= q.Size {
		p.Percent = int((q.Size - q.SizeLeft) / q.Size * 100)
	}
	return p, 4
}

func (q queueItem) message(fallback string) string {
	if q.ErrorMessage != "" {
		return fmt.Sprintf("%s: %s", fallback, q.ErrorMessage)
	}
	for _, m := range q.StatusMessages {
		if len(m.Messages) > 0 {
			return fmt.Sprintf("%s: %s", fallback, m.Messages[0])
		}
	}
	return fallback + "."
}
