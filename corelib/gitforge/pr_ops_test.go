package gitforge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAuthorizeScopesParityGitHubAndGitLab(t *testing.T) {
	gh, err := AuthorizeScopes(GitHub, "")
	if err != nil {
		t.Fatalf("github default scopes: %v", err)
	}
	for _, want := range []string{"read:user", "user:email", "repo", "workflow", "admin:org", "admin:repo_hook", "delete_repo"} {
		if !strings.Contains(gh, want) {
			t.Fatalf("github default scopes %q missing %q", gh, want)
		}
	}
	gl, err := AuthorizeScopes(GitLab, "")
	if err != nil {
		t.Fatalf("gitlab default scopes: %v", err)
	}
	for _, want := range []string{"read_user", "api", "read_repository", "write_repository"} {
		if !strings.Contains(gl, want) {
			t.Fatalf("gitlab default scopes %q missing %q", gl, want)
		}
	}
}

func TestPROpsAndDeleteGitHub(t *testing.T) {
	var methods []string
	var paths []string
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		paths = append(paths, r.URL.Path)
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, b)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/acme/app/pulls/12":
			_, _ = w.Write([]byte(`{"title":"New PR title","state":"open","html_url":"https://github.com/acme/app/pull/12"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/pulls/12/reviews":
			_, _ = w.Write([]byte(`{"html_url":"https://github.com/acme/app/pull/12#pullrequestreview-1"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/repos/acme/app/git/refs/heads/feat/old":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/repos/acme/app":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := &Client{HTTP: srv.Client(), Token: "gho_test"}
	repo := Repo{Service: GitHub, Path: "acme/app", API: srv.URL}

	out, err := client.UpdatePR(context.Background(), repo, "12", PRUpdateOptions{
		Title: "New PR title", Body: "Updated body", HasBody: true, Base: "main",
	})
	if err != nil || !strings.Contains(out, "#12") {
		t.Fatalf("UpdatePR: out=%q err=%v", out, err)
	}

	out, err = client.ReviewPR(context.Background(), repo, "12", PRReviewOptions{
		Event: "COMMENT", Body: "Please check nil guard", FilePath: "main.go", Line: 42,
	})
	if err != nil || !strings.Contains(out, "COMMENT") {
		t.Fatalf("ReviewPR: out=%q err=%v", out, err)
	}
	if _, ok := bodies[1]["comments"]; !ok {
		t.Fatalf("expected inline comments array in GitHub review payload: %+v", bodies[1])
	}

	out, err = client.DeleteBranch(context.Background(), repo, "feat/old")
	if err != nil || !strings.Contains(out, "feat/old") {
		t.Fatalf("DeleteBranch: out=%q err=%v", out, err)
	}

	out, err = client.DeleteRepo(context.Background(), repo)
	if err != nil || !strings.Contains(out, "acme/app") {
		t.Fatalf("DeleteRepo: out=%q err=%v", out, err)
	}
}

func TestPROpsAndDeleteGitLab(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPut && r.URL.RawPath == "/projects/acme%2Fapp/merge_requests/9":
			_, _ = w.Write([]byte(`{"title":"Updated MR","state":"opened","web_url":"https://gitlab.example.com/acme/app/-/merge_requests/9"}`))
		case r.Method == http.MethodPost && r.URL.RawPath == "/projects/acme%2Fapp/merge_requests/9/approve":
			_, _ = w.Write([]byte(`{"approved":true}`))
		case r.Method == http.MethodPost && r.URL.RawPath == "/projects/acme%2Fapp/merge_requests/9/notes":
			_, _ = w.Write([]byte(`{"id":77}`))
		case r.Method == http.MethodDelete && r.URL.RawPath == "/projects/acme%2Fapp/repository/branches/feat%2Fold":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.RawPath == "/projects/acme%2Fapp":
			w.WriteHeader(http.StatusAccepted)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.EscapedPath(), http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := &Client{HTTP: srv.Client(), Token: "glpat_test"}
	repo := Repo{Service: GitLab, Path: "acme/app", API: srv.URL}

	if _, err := client.UpdatePR(context.Background(), repo, "9", PRUpdateOptions{Title: "Updated MR", State: "open"}); err != nil {
		t.Fatalf("GitLab UpdatePR: %v", err)
	}
	if _, err := client.ReviewPR(context.Background(), repo, "9", PRReviewOptions{Event: "APPROVE", Body: "LGTM", FilePath: "app.go", Line: 10}); err != nil {
		t.Fatalf("GitLab ReviewPR: %v", err)
	}
	if _, err := client.DeleteBranch(context.Background(), repo, "feat/old"); err != nil {
		t.Fatalf("GitLab DeleteBranch: %v", err)
	}
	if _, err := client.DeleteRepo(context.Background(), repo); err != nil {
		t.Fatalf("GitLab DeleteRepo: %v", err)
	}
}

func TestPROpsValidationGuards(t *testing.T) {
	client := &Client{Token: "gho_test"}
	repo := Repo{Service: GitHub, Path: "acme/app", API: "https://api.github.com"}

	for _, bad := range []string{"", "HEAD", "/main", "main/", "-bad", "a//b", "a..b", "a b"} {
		if _, err := client.DeleteBranch(context.Background(), repo, bad); err == nil {
			t.Fatalf("DeleteBranch(%q) expected error, got nil", bad)
		}
	}
	if _, err := client.ReviewPR(context.Background(), repo, "1", PRReviewOptions{Event: "REQUEST_CHANGES", FilePath: "a.go", Line: 1}); err == nil {
		t.Fatalf("REQUEST_CHANGES without body must fail")
	}
	if _, err := client.ReviewPR(context.Background(), repo, "1", PRReviewOptions{Event: "APPROVE", FilePath: "a.go", Line: 1}); err == nil {
		t.Fatalf("inline annotation without body must fail")
	}
}
