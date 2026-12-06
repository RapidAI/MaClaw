package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDocsIndexListsThePublicRunbooks(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	registerPublicDocs(mux)

	var index string
	for _, path := range []string{"/docs/", "/docs"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status %d", path, rec.Code)
		}
		if !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("%s content-type %s", path, rec.Header().Get("Content-Type"))
		}
		if index == "" {
			index = rec.Body.String()
			continue
		}
		if rec.Body.String() != index {
			t.Fatal("/docs and /docs/ differ")
		}
	}
	docs := publicDocs
	if strings.Count(index, `class="card"`) != len(docs) {
		t.Fatalf("index has %d cards, catalog has %d", strings.Count(index, `class="card"`), len(docs))
	}
	for _, doc := range docs {
		if doc.Title() == "" {
			t.Fatalf("%s has no heading", doc.Path)
		}
		if !strings.Contains(index, `<a href="`+doc.Path+`">`+doc.Title()+`</a>`) || !strings.Contains(index, `<code>`+doc.Path+`</code>`) || !strings.Contains(index, doc.Summary) {
			t.Fatalf("index missing %s %q", doc.Path, doc.Title())
		}
		page := httptest.NewRecorder()
		mux.ServeHTTP(page, httptest.NewRequest(http.MethodGet, doc.Path, nil))
		if page.Code != http.StatusOK || !strings.Contains(page.Header().Get("Content-Type"), "text/plain") {
			t.Fatalf("%s status %d type %s", doc.Path, page.Code, page.Header().Get("Content-Type"))
		}
		heading, _, _ := strings.Cut(page.Body.String(), "\n")
		heading = strings.TrimRight(heading, "\r")
		if heading != "# "+doc.Title() {
			t.Fatalf("%s heading %q, title %q", doc.Path, heading, doc.Title())
		}
		withMD := httptest.NewRecorder()
		mux.ServeHTTP(withMD, httptest.NewRequest(http.MethodGet, doc.Path+".md", nil))
		if withMD.Body.String() != page.Body.String() {
			t.Fatalf("%s.md is not the same runbook", doc.Path)
		}
	}

	missing := httptest.NewRecorder()
	mux.ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/docs/missing", nil))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("unknown doc status %d", missing.Code)
	}
}

func TestPublicDocCatalogRejectsBadEntries(t *testing.T) {
	body := []byte("# 标题\n正文")
	ok := hubPublicDoc{Path: "/docs/a", Summary: "说明", Body: body}
	cases := []struct {
		name string
		docs []hubPublicDoc
	}{
		{"duplicate", []hubPublicDoc{ok, ok}},
		{"wildcard", []hubPublicDoc{{Path: "/docs/{name}", Summary: "说明", Body: body}}},
		{"bare docs", []hubPublicDoc{{Path: "/docs", Summary: "说明", Body: body}}},
		{"nested", []hubPublicDoc{{Path: "/docs/a/b", Summary: "说明", Body: body}}},
		{"md path", []hubPublicDoc{{Path: "/docs/a.md", Summary: "说明", Body: body}}},
		{"blank summary", []hubPublicDoc{{Path: "/docs/a", Summary: "  ", Body: body}}},
		{"no heading", []hubPublicDoc{{Path: "/docs/a", Summary: "说明", Body: []byte("没有标题")}}},
	}
	for _, tc := range cases {
		if err := validatePublicDocs(tc.docs); err == nil {
			t.Fatalf("%s was accepted", tc.name)
		}
	}
	if err := validatePublicDocs(publicDocs); err != nil {
		t.Fatal(err)
	}
	bom := append([]byte{0xEF, 0xBB, 0xBF}, []byte("# 标题\r\n正文")...)
	if plainDocTitle(bom) != "标题" {
		t.Fatalf("BOM heading %q", plainDocTitle(bom))
	}
}
