package chaptarr

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/audible"
)

const (
	folder = `[{"path":"/ebooks","audiobook":null},{"path":"/audiobooks","isEffectiveDefaultAudiobook":true,"audiobook":{"qualityProfileId":2,"metadataProfileId":1}}]`
	duneBy = `{"title":"Dune","foreignBookId":"gr:1","monitored":false,"ebookMonitored":true,"editions":[{"title":"Dune"}],"author":{"authorName":"Frank Herbert","audiobookMonitorFuture":true,"monitored":false}}`
)

var dune = audible.Book{ASIN: "B002V1OF70", Title: "Dune", Authors: []string{"Frank Herbert"}}

func serve(t *testing.T, answers map[string]string, status int) (*Client, *map[string]any) {
	t.Helper()
	sent := map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		key := r.Method + " " + r.URL.Path
		if term := r.URL.Query().Get("term"); term != "" {
			key += " " + term
		}
		answer, ok := answers[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&sent)
			w.WriteHeader(status)
		}
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "key"), &sent
}

func TestAdd(t *testing.T) {
	const byID, byName = "GET /api/v1/book/lookup az:B002V1OF70", "GET /api/v1/book/lookup Dune Frank Herbert"
	for _, tc := range []struct {
		name    string
		answers map[string]string
		status  int
		id      int
		err     error
	}{
		{"by its ID", map[string]string{byID: "[" + duneBy + "]"}, 201, 9, nil},
		{"by title and author", map[string]string{byID: "[]", byName: `[{"title":"Dune Messiah","author":{"authorName":"Frank Herbert"}},` + duneBy + `]`}, 201, 9, nil},
		{"no sure match", map[string]string{byID: "[]", byName: `[{"title":"Dune Messiah","author":{"authorName":"Frank Herbert"}}]`}, 201, 0, ErrNoMatch},
		{"author still loading", map[string]string{byID: "[" + duneBy + "]"}, 202, 0, ErrPreparing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.answers["GET /api/v1/rootfolder"] = folder
			tc.answers["POST /api/v1/book"] = `{"id":9}`
			client, sent := serve(t, tc.answers, tc.status)
			id, err := client.Add(t.Context(), dune)
			if id != tc.id || !errors.Is(err, tc.err) {
				t.Fatalf("Add() = %d, %v; want %d, %v", id, err, tc.id, tc.err)
			}
			if tc.id == 0 {
				return
			}
			author := (*sent)["author"].(map[string]any)
			options := (*sent)["addOptions"].(map[string]any)
			if (*sent)["foreignBookId"] != "gr:1" || (*sent)["monitored"] != true || (*sent)["ebookMonitored"] != nil ||
				options["searchForNewBook"] != true || author["audiobookRootFolderPath"] != "/audiobooks" ||
				author["audiobookQualityProfileId"] != 2.0 || author["monitored"] != nil || author["audiobookMonitorFuture"] != nil {
				t.Fatalf("sent %v", *sent)
			}
		})
	}
	t.Run("already downloaded", func(t *testing.T) {
		client, sent := serve(t, map[string]string{"GET /api/v1/rootfolder": folder,
			byID: `[{"title":"Dune","author":{"authorName":"Frank Herbert"},"localAudiobookBooks":[{"id":4,"hasFiles":true}]}]`}, 201)
		if id, err := client.Add(t.Context(), dune); id != 4 || err != nil || len(*sent) != 0 {
			t.Fatalf("Add() = %d, %v, sent %v", id, err, *sent)
		}
	})
}

func TestProgress(t *testing.T) {
	for _, tc := range []struct {
		name, queue string
		want        Stage
		percent     int
	}{
		{"nothing yet", `[]`, Searching, 0},
		{"half", `[{"size":100,"sizeleft":50,"trackedDownloadState":"downloading","trackedDownloadStatus":"ok"}]`, Downloading, 50},
		{"a second try", `[{"trackedDownloadState":"downloadFailed"},{"size":100,"sizeleft":75,"trackedDownloadState":"downloading"}]`, Downloading, 25},
		{"failed", `[{"trackedDownloadState":"downloadFailed","trackedDownloadStatus":"error"}]`, Searching, 0},
		{"importing", `[{"size":100,"sizeleft":0,"trackedDownloadState":"importPending","trackedDownloadStatus":"ok"}]`, Importing, 0},
		{"stuck", `[{"trackedDownloadState":"importBlocked","trackedDownloadStatus":"warning","statusMessages":[{"messages":["No files found"]}]}]`, Blocked, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := serve(t, map[string]string{"GET /api/v1/book/9": `{"hasFiles":false}`, "GET /api/v1/queue/details": tc.queue}, 0)
			got, err := client.Progress(t.Context(), 9)
			if err != nil || got.Stage != tc.want || got.Percent != tc.percent {
				t.Fatalf("Progress() = %+v, %v", got, err)
			}
		})
	}
	client, _ := serve(t, map[string]string{"GET /api/v1/book/9": `{"hasFiles":true}`}, 0)
	if got, err := client.Progress(t.Context(), 9); err != nil || got.Stage != Imported {
		t.Fatalf("with files: %+v, %v", got, err)
	}
	if _, err := client.Progress(t.Context(), 8); !errors.Is(err, ErrGone) {
		t.Fatalf("removed book: %v", err)
	}
}

func TestCheck(t *testing.T) {
	client, _ := serve(t, map[string]string{"GET /api/v1/rootfolder": `[]`}, 0)
	if err := client.Check(t.Context()); !errors.Is(err, ErrNoRootFolder) {
		t.Fatalf("no folder: %v", err)
	}
	client.http.Header.Set("X-Api-Key", "wrong")
	if err := client.Check(t.Context()); err == nil || errors.Is(err, ErrNoRootFolder) {
		t.Fatalf("wrong key: %v", err)
	}
	if New("http://chaptarr", " ") != nil {
		t.Fatal("a client without a key")
	}
}
