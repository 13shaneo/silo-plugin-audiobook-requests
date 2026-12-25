package chaptarr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/audible"
	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/match"
)

// Import is an import that runs in Chaptarr. The zero value means none.
type Import struct {
	Command int `json:"command"`
	// Link is set when Chaptarr links files that were in the audiobook folder
	// already, after it couldn't import the downloaded ones.
	Link bool `json:"link,omitempty"`
}

// importItem is a file on Chaptarr's manual import list, with the book that
// Chaptarr thinks it is.
type importItem struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Author struct {
		Name string `json:"authorName"`
	} `json:"author"`
	Book *struct {
		ID        int    `json:"id"`
		Title     string `json:"title"`
		MediaType string `json:"mediaType"`
	} `json:"book"`
	Edition struct {
		ID       int    `json:"id"`
		Narrator string `json:"narrator"`
	} `json:"edition"`
	Quality      json.RawMessage `json:"quality"`
	ReleaseGroup string          `json:"releaseGroup"`
	IndexerFlags int             `json:"indexerFlags"`
	Rejections   []struct {
		Reason string `json:"reason"`
	} `json:"rejections"`
}

// importFile is a file and the book it gets imported as.
type importFile struct {
	Path         string          `json:"path"`
	AuthorID     int             `json:"authorId"`
	BookID       int             `json:"bookId"`
	EditionID    int             `json:"editionId"`
	Quality      json.RawMessage `json:"quality"`
	ReleaseGroup string          `json:"releaseGroup,omitempty"`
	IndexerFlags int             `json:"indexerFlags"`
	DownloadID   string          `json:"downloadId,omitempty"`
}

// FinishImport imports a download that Chaptarr stopped at, usually because
// it lists the book twice, grabbed it for one entry and recognized the files
// as the other. Every file must be this book by title and author.
//
// It doesn't wait for Chaptarr. While the result has a Command, call it again
// later with that result.
func (c *Client) FinishImport(ctx context.Context, bookID int, book audible.Book, running Import) (Import, error) {
	if running.Command == 0 {
		return c.importDownload(ctx, bookID, book)
	}
	var command struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	}
	if _, err := c.http.Do(ctx, http.MethodGet, "/api/v1/command/"+strconv.Itoa(running.Command), nil, nil, &command); err != nil {
		return Import{}, err
	}
	switch strings.ToLower(command.Status) {
	case "queued", "started":
		return running, nil
	case "completed":
		if running.Link {
			return Import{}, c.dismiss(ctx, bookID)
		}
		return Import{}, nil
	}
	if paths := existing(command.Message); len(paths) > 0 && !running.Link {
		return c.linkExisting(ctx, bookID, book, paths)
	}
	if command.Message == "" {
		return Import{}, errors.New("the import failed in Chaptarr")
	}
	return Import{}, errors.New(command.Message)
}

// stuck returns the book's downloads that wait for a manual import.
func (c *Client) stuck(ctx context.Context, bookID int) ([]queueItem, error) {
	queue, err := c.queue(ctx, bookID)
	return slices.DeleteFunc(queue, func(q queueItem) bool {
		p, _ := q.progress()
		return !p.Importable || q.DownloadID == ""
	}), err
}

// importDownload starts the import of the book's stuck download.
func (c *Client) importDownload(ctx context.Context, bookID int, book audible.Book) (Import, error) {
	_, files, err := c.download(ctx, bookID, book)
	if err != nil {
		return Import{}, err
	}
	return c.runImport(ctx, files, false)
}

// download reads the files of the book's stuck download.
func (c *Client) download(ctx context.Context, bookID int, book audible.Book) ([]importItem, []importFile, error) {
	queue, err := c.stuck(ctx, bookID)
	if err != nil {
		return nil, nil, err
	}
	if len(queue) == 0 {
		return nil, nil, errors.New("the download is no longer waiting for an import")
	}
	id := queue[0].DownloadID
	items, err := c.importList(ctx, url.Values{"downloadId": {id}, "filterExistingFiles": {"false"}})
	if err != nil {
		return nil, nil, err
	}
	files, err := c.assign(ctx, bookID, book, items)
	for i := range files {
		files[i].DownloadID = id
	}
	return items, files, err
}

func (c *Client) importList(ctx context.Context, query url.Values) ([]importItem, error) {
	query.Set("mediaType", "audiobook")
	query.Set("replaceExistingFiles", "false")
	var items []importItem
	_, err := c.http.Do(ctx, http.MethodGet, "/api/v1/manualimport", query, nil, &items)
	return items, err
}

// assign makes the files part of the book, or fails when one of them isn't
// surely the same book.
func (c *Client) assign(ctx context.Context, bookID int, book audible.Book, items []importItem) ([]importFile, error) {
	if len(items) == 0 {
		return nil, errors.New("Chaptarr finds no audiobook files in the download")
	}
	var target struct {
		Title    string `json:"title"`
		AuthorID int    `json:"authorId"`
		Author   struct {
			Name string `json:"authorName"`
		} `json:"author"`
	}
	id := strconv.Itoa(bookID)
	if _, err := c.http.Do(ctx, http.MethodGet, "/api/v1/book/"+id, nil, nil, &target); err != nil {
		return nil, err
	}
	var editions []edition
	if _, err := c.http.Do(ctx, http.MethodGet, "/api/v1/edition", url.Values{"bookId": {id}}, nil, &editions); err != nil {
		return nil, err
	}
	var files []importFile
	for _, item := range items {
		if len(item.Rejections) > 0 {
			return nil, fmt.Errorf("Chaptarr rejects a file: %s", item.Rejections[0].Reason)
		}
		editionID := item.Edition.ID
		if item.Book == nil {
			return nil, errors.New("Chaptarr doesn't recognize a file in the download")
		}
		if item.Book.ID != bookID {
			found, by := item.Book.Title, []string{item.Author.Name}
			if item.Book.MediaType != "audiobook" ||
				!match.Same(book.Title, book.Subtitle, book.Authors, found, by) &&
					!match.Same(target.Title, "", []string{target.Author.Name}, found, by) {
				return nil, fmt.Errorf("Chaptarr takes a file for another book, %q", found)
			}
			editionID = pickEdition(editions, item.Edition.Narrator)
		}
		if editionID == 0 {
			return nil, errors.New("Chaptarr has no audiobook edition of this book")
		}
		files = append(files, importFile{
			Path: item.Path, AuthorID: target.AuthorID, BookID: bookID, EditionID: editionID,
			Quality: item.Quality, ReleaseGroup: item.ReleaseGroup, IndexerFlags: item.IndexerFlags,
		})
	}
	return files, nil
}

type edition struct {
	ID        int    `json:"id"`
	Monitored bool   `json:"monitored"`
	Ebook     bool   `json:"isEbook"`
	Narrator  string `json:"narrator"`
}

// pickEdition returns the audiobook edition with this narrator, or else the
// one that Chaptarr monitors, or else any.
func pickEdition(editions []edition, narrator string) int {
	best, rank := 0, 0
	for _, e := range editions {
		r := 1
		switch {
		case e.Ebook:
			continue
		case narrator != "" && strings.EqualFold(e.Narrator, narrator):
			r = 3
		case e.Monitored:
			r = 2
		}
		if r > rank {
			best, rank = e.ID, r
		}
	}
	return best
}

func (c *Client) runImport(ctx context.Context, files []importFile, link bool) (Import, error) {
	var command struct {
		ID int `json:"id"`
	}
	_, err := c.http.Do(ctx, http.MethodPost, "/api/v1/command", nil, map[string]any{
		"name": "ManualImport", "importMode": "auto", "replaceExistingFiles": false, "files": files,
	}, &command)
	if err == nil && command.ID <= 0 {
		err = errors.New("Chaptarr didn't start the import")
	}
	return Import{Command: command.ID, Link: link}, err
}

var (
	failedImports = regexp.MustCompile(`(\d+) failed or skipped`)
	destination   = regexp.MustCompile(`Destination (.+?) already exists\.`)
)

// existing returns the files that were in the way of an import, if nothing
// else was wrong with it. Chaptarr says so only in the text of the message.
func existing(message string) []string {
	var paths []string
	for _, m := range destination.FindAllStringSubmatch(message, -1) {
		paths = append(paths, m[1])
	}
	count := failedImports.FindStringSubmatch(message)
	if count == nil || count[1] != strconv.Itoa(len(paths)) {
		return nil
	}
	return paths
}

// linkExisting links files that an earlier try left in the audiobook folder.
// They must be as large as the downloaded ones and belong to no other book.
func (c *Client) linkExisting(ctx context.Context, bookID int, book audible.Book, paths []string) (Import, error) {
	downloaded, _, err := c.download(ctx, bookID, book)
	if err != nil {
		return Import{}, err
	}
	var found []importItem
	listed := map[string]bool{}
	for _, path := range paths {
		folder := path[:max(strings.LastIndexAny(path, `/\`), 0)]
		if folder == "" || listed[folder] {
			continue
		}
		listed[folder] = true
		items, err := c.importList(ctx, url.Values{"folder": {folder}, "filterExistingFiles": {"true"}})
		if err != nil {
			return Import{}, err
		}
		for _, item := range items {
			sameSize := func(d importItem) bool { return d.Size == item.Size }
			if slices.Contains(paths, item.Path) && slices.ContainsFunc(downloaded, sameSize) {
				found = append(found, item)
			}
		}
	}
	if len(found) != len(paths) {
		return Import{}, errors.New("a different file with the same name is in the audiobook folder, or it belongs to another entry in Chaptarr")
	}
	files, err := c.assign(ctx, bookID, book, found)
	if err != nil {
		return Import{}, err
	}
	return c.runImport(ctx, files, true)
}

// dismiss takes the book's stuck downloads off Chaptarr's queue once the book
// has its files. The download client keeps them, so torrents go on seeding.
func (c *Client) dismiss(ctx context.Context, bookID int) error {
	if has, err := c.hasFiles(ctx, bookID); err != nil || !has {
		return err
	}
	queue, err := c.stuck(ctx, bookID)
	if err != nil {
		return err
	}
	for _, item := range queue {
		_, err := c.http.Do(ctx, http.MethodDelete, "/api/v1/queue/"+strconv.Itoa(item.ID), url.Values{
			"removeFromClient": {"false"}, "blocklist": {"false"}, "skipRedownload": {"true"},
		}, nil, nil)
		if err != nil {
			return err
		}
	}
	return nil
}
