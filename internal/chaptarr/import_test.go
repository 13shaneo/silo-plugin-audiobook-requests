package chaptarr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fake is a Chaptarr that grabbed Dune as book 3. Its download is stuck,
// because it recognized the file as book 10.
type fake struct {
	download, library string // the manual import lists
	command           string // the answer about command 1
	hasFiles          bool
	imported          map[string]any
	removed           string
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	answer := ""
	switch q := r.URL.Query(); r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v1/") {
	case "GET queue/details":
		answer = `[{"id":77,"downloadId":"AB","trackedDownloadState":"importBlocked","trackedDownloadStatus":"warning"},
			{"id":78,"downloadId":"CD","trackedDownloadState":"downloading"}]`
	case "GET book/3":
		answer = `{"title":"Dune","authorId":1,"author":{"authorName":"Frank Herbert"},"hasFiles":false}`
		if f.hasFiles {
			answer = `{"hasFiles":true}`
		}
	case "GET edition":
		answer = `[{"id":30,"isEbook":true,"narrator":"Scott Brick"},{"id":31,"monitored":true},{"id":32,"narrator":"Scott Brick"}]`
	case "GET manualimport":
		if q.Get("downloadId") == "AB" {
			answer = f.download
		} else if q.Get("folder") == "/books/Frank Herbert/Dune" {
			answer = f.library
		}
	case "POST command":
		_ = json.NewDecoder(r.Body).Decode(&f.imported)
		answer = `{"id":1}`
	case "GET command/1":
		answer = f.command
	case "DELETE queue/77":
		f.removed = r.URL.RawQuery
		answer = `{}`
	}
	if answer == "" {
		w.WriteHeader(http.StatusNotFound)
	}
	_, _ = w.Write([]byte(answer))
}

func (f *fake) file(t *testing.T) map[string]any {
	t.Helper()
	files, _ := f.imported["files"].([]any)
	if len(files) != 1 {
		t.Fatalf("imported %v", f.imported)
	}
	return files[0].(map[string]any)
}

const (
	otherEntry = `[{"path":"/downloads/dune.m4b","size":100,"author":{"authorName":"Frank Herbert"},"book":{"id":10,"title":"Dune","mediaType":"audiobook"},"edition":{"id":90,"narrator":"Scott Brick"},"quality":{"quality":{"id":12}}}]`
	inTheWay   = `{"status":"failed","message":"Imported 0 files; 1 failed or skipped. /downloads/dune.m4b: Import failed: Destination /books/Frank Herbert/Dune/dune.m4b already exists."}`
	libraryOne = `[{"path":"/books/Frank Herbert/Dune/dune.m4b","size":100,"author":{"authorName":"Frank Herbert"},"book":{"id":3,"title":"Dune","mediaType":"audiobook"},"edition":{"id":31}}]`
)

func (f *fake) client(t *testing.T) *Client {
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return New(srv.URL, "key")
}

func TestFinishImport(t *testing.T) {
	f := &fake{download: otherEntry, library: libraryOne, command: inTheWay}
	client := f.client(t)
	step := func(running, want Import) {
		t.Helper()
		got, err := client.FinishImport(t.Context(), 3, dune, running)
		if err != nil || got != want {
			t.Fatalf("FinishImport(%+v) = %+v, %v; want %+v", running, got, err, want)
		}
	}

	step(Import{}, Import{Command: 1})
	if file := f.file(t); file["path"] != "/downloads/dune.m4b" || file["bookId"] != 3.0 || file["editionId"] != 32.0 ||
		file["authorId"] != 1.0 || file["downloadId"] != "AB" || f.imported["replaceExistingFiles"] != false {
		t.Fatalf("imported %v", f.imported)
	}

	// The file is in the audiobook folder already, so it gets linked.
	step(Import{Command: 1}, Import{Command: 1, Link: true})
	if file := f.file(t); file["path"] != "/books/Frank Herbert/Dune/dune.m4b" || file["bookId"] != 3.0 || file["downloadId"] != nil {
		t.Fatalf("linked %v", f.imported)
	}

	f.command = `{"status":"started"}`
	step(Import{Command: 1, Link: true}, Import{Command: 1, Link: true})
	f.command = `{"status":"completed"}`
	step(Import{Command: 1, Link: true}, Import{})
	if f.removed != "" {
		t.Fatal("removed a download from the queue before the book had files")
	}
	f.hasFiles = true
	step(Import{Command: 1, Link: true}, Import{})
	if !strings.Contains(f.removed, "removeFromClient=false") {
		t.Fatalf("removed from the queue with %q", f.removed)
	}
}

func TestFinishImportRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		change  func(*fake)
		running Import
		want    string
	}{
		"another book":        {func(f *fake) { f.download = strings.ReplaceAll(otherEntry, `"Dune"`, `"Dune Messiah"`) }, Import{}, "another book"},
		"another author":      {func(f *fake) { f.download = strings.ReplaceAll(otherEntry, "Frank", "Brian") }, Import{}, "another book"},
		"an ebook":            {func(f *fake) { f.download = strings.ReplaceAll(otherEntry, "audiobook", "ebook") }, Import{}, "another book"},
		"unknown file":        {func(f *fake) { f.download = `[{"path":"/x.m4b"}]` }, Import{}, "doesn't recognize"},
		"no files":            {func(f *fake) { f.download = `[]` }, Import{}, "no audiobook files"},
		"rejected":            {func(f *fake) { f.download = `[{"path":"/x.m4b","rejections":[{"reason":"Too small"}]}]` }, Import{}, "Too small"},
		"other file in place": {func(f *fake) { f.library = strings.ReplaceAll(libraryOne, "100", "99") }, Import{Command: 1}, "different file"},
		"file of other entry": {func(f *fake) { f.library = `[]` }, Import{Command: 1}, "different file"},
		"second problem":      {func(f *fake) { f.command = strings.ReplaceAll(inTheWay, "1 failed", "2 failed") }, Import{Command: 1}, "2 failed"},
		"link failed":         {func(*fake) {}, Import{Command: 1, Link: true}, "already exists"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fake{download: otherEntry, library: libraryOne, command: inTheWay}
			tc.change(f)
			got, err := f.client(t).FinishImport(t.Context(), 3, dune, tc.running)
			if err == nil || !strings.Contains(err.Error(), tc.want) || got.Command != 0 || f.imported != nil {
				t.Fatalf("FinishImport() = %+v, %v; imported %v", got, err, f.imported)
			}
		})
	}
}
