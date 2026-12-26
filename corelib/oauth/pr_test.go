package oauth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGitHubPRLifecycle(t *testing.T) {
	var gqlCalled bool
	var deleteRefCalled bool
	mergeable := true

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/pulls":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["draft"] != true {
				t.Errorf("expected draft=true, got %v", body["draft"])
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number":   12,
				"node_id":  "PR_node_12",
				"title":    body["title"],
				"html_url": "https://github.com/acme/app/pull/12",
				"state":    "open",
				"draft":    true,
				"head":     map[string]any{"ref": "task/abc"},
				"base":     map[string]any{"ref": "main"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/pulls":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"number":   12,
					"node_id":  "PR_node_12",
					"title":    "feat: test",
					"html_url": "https://github.com/acme/app/pull/12",
					"state":    "open",
					"draft":    true,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/pulls/12":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number":    12,
				"node_id":   "PR_node_12",
				"title":     "feat: test",
				"html_url":  "https://github.com/acme/app/pull/12",
				"state":     "open",
				"draft":     true,
				"mergeable": mergeable,
				"head":      map[string]any{"ref": "task/abc"},
				"base":      map[string]any{"ref": "main"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			gqlCalled = true
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{}})
		case r.Method == http.MethodPut && r.URL.Path == "/repos/acme/app/pulls/12/merge":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["merge_method"] != "squash" {
				t.Errorf("expected squash merge, got %v", body["merge_method"])
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"merged": true,
				"sha":    "deadbeef",
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/repos/acme/app/git/refs/heads/"):
			deleteRefCalled = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	created, err := CreateGitHubPR(ctx, srv.URL, "tok", "acme/app", ForgePRCreateRequest{
		Title: "feat: test",
		Head:  "task/abc",
		Base:  "main",
		Draft: true,
	})
	if err != nil {
		t.Fatalf("CreateGitHubPR: %v", err)
	}
	if created.Number != 12 || !created.Draft || created.State != "open" {
		t.Fatalf("unexpected created PR: %+v", created)
	}

	found, err := FindGitHubPRByHead(ctx, srv.URL, "tok", "acme/app", "task/abc")
	if err != nil {
		t.Fatalf("FindGitHubPRByHead: %v", err)
	}
	if found == nil || found.Mergeable != "mergeable" {
		t.Fatalf("unexpected found PR: %+v", found)
	}

	ready, err := MarkGitHubPRReady(ctx, srv.URL, "tok", "acme/app", 12)
	if err != nil {
		t.Fatalf("MarkGitHubPRReady: %v", err)
	}
	if !gqlCalled || ready.Draft {
		t.Fatalf("expected gql ready transition, got gqlCalled=%v pr=%+v", gqlCalled, ready)
	}

	merged, err := MergeGitHubPR(ctx, srv.URL, "tok", "acme/app", ForgePRMergeRequest{
		Number:       12,
		Method:       "squash",
		DeleteBranch: true,
		HeadBranch:   "task/abc",
	})
	if err != nil {
		t.Fatalf("MergeGitHubPR: %v", err)
	}
	if !merged.Merged || merged.SHA != "deadbeef" || !deleteRefCalled {
		t.Fatalf("unexpected merge result: %+v deleteRefCalled=%v", merged, deleteRefCalled)
	}
}

func TestGitLabMRLifecycle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/merge_requests"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			title, _ := body["title"].(string)
			if !strings.HasPrefix(title, "Draft: ") {
				t.Errorf("expected Draft: prefix, got %q", title)
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"iid":           7,
				"title":         title,
				"web_url":       "https://gitlab.example/grp/app/-/merge_requests/7",
				"state":         "opened",
				"draft":         true,
				"source_branch": "task/xyz",
				"target_branch": "main",
			})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/merge_requests/7"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"iid":           7,
				"title":         "Draft: feat: gl",
				"web_url":       "https://gitlab.example/grp/app/-/merge_requests/7",
				"state":         "opened",
				"draft":         true,
				"source_branch": "task/xyz",
				"target_branch": "main",
			})
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/merge_requests/7"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"iid":           7,
				"title":         body["title"],
				"web_url":       "https://gitlab.example/grp/app/-/merge_requests/7",
				"state":         "opened",
				"draft":         false,
				"source_branch": "task/xyz",
				"target_branch": "main",
			})
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/merge_requests/7/merge"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"state":            "merged",
				"merge_commit_sha": "cafebabe",
			})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	created, err := CreateGitLabMR(ctx, srv.URL, "glpat", "grp/app", ForgePRCreateRequest{
		Title: "feat: gl",
		Head:  "task/xyz",
		Base:  "main",
		Draft: true,
	})
	if err != nil {
		t.Fatalf("CreateGitLabMR: %v", err)
	}
	if created.Number != 7 || !created.Draft {
		t.Fatalf("unexpected MR: %+v", created)
	}

	ready, err := MarkGitLabMRReady(ctx, srv.URL, "glpat", "grp/app", 7)
	if err != nil {
		t.Fatalf("MarkGitLabMRReady: %v", err)
	}
	if ready.Draft || ready.Title != "feat: gl" {
		t.Fatalf("expected ready MR with stripped prefix, got %+v", ready)
	}

	merged, err := MergeGitLabMR(ctx, srv.URL, "glpat", "grp/app", ForgePRMergeRequest{
		Number:       7,
		Method:       "squash",
		DeleteBranch: true,
	})
	if err != nil {
		t.Fatalf("MergeGitLabMR: %v", err)
	}
	if !merged.Merged || merged.SHA != "cafebabe" {
		t.Fatalf("unexpected merge result: %+v", merged)
	}
}

func TestGitLabAPIErrorMessageHandlesArray(t *testing.T) {
	msg := gitlabAPIErrorMessage(http.StatusConflict, []byte(`{"message":["Another open merge request already exists"]}`))
	if msg != "Another open merge request already exists" {
		t.Fatalf("unexpected error message: %q", msg)
	}
}
