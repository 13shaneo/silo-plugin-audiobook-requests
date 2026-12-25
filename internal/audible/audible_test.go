package audible

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

const product1 = `{"asin":"B002V1OF70","title":"Dune","authors":[{"name":"Frank Herbert"}],"narrators":[{"name":"Scott Brick"}],"runtime_length_min":1262,
	"release_date":"2007-07-02","language":"english","product_images":{"500":"https://m.media-amazon.com/dune.jpg"},"series":[{"title":"Dune","sequence":"1"}]}`

var want = Book{ASIN: "B002V1OF70", Title: "Dune", Authors: []string{"Frank Herbert"}, Narrators: []string{"Scott Brick"}, Minutes: 1262,
	Released: "2007-07-02", Language: "english", Cover: "https://m.media-amazon.com/dune.jpg", Series: "Dune, book 1"}

func TestClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/1.0/catalog/products":
			if r.URL.Query().Get("keywords") != "dune" {
				t.Errorf("query = %v", r.URL.Query())
			}
			_, _ = w.Write([]byte(`{"products":[` + product1 + `,{"asin":"B000000000"}]}`))
		case "/1.0/catalog/products/B002V1OF70":
			_, _ = w.Write([]byte(`{"product":` + product1 + `}`))
		default: // Audible answers with only the ID when it has no such book
			_, _ = w.Write([]byte(`{"product":{"asin":"B000000000"}}`))
		}
	}))
	defer srv.Close()
	client := NewWithURL(srv.URL)

	found, err := client.Search(t.Context(), "dune", 20)
	if err != nil || !reflect.DeepEqual(found, []Book{want}) {
		t.Fatalf("Search() = %+v, %v", found, err)
	}
	if got, err := client.Get(t.Context(), "B002V1OF70"); err != nil || !reflect.DeepEqual(got, &want) {
		t.Fatalf("Get() = %+v, %v", got, err)
	}
	if got, err := client.Get(t.Context(), "B000000000"); err != nil || got != nil {
		t.Fatalf("unknown book: %+v, %v", got, err)
	}
}
