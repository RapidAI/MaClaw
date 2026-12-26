package gitforge

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCreateRepoGitHubPersonalVsOrg(t *testing.T) {
	var paths []string
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/user":
			_, _ = w.Write([]byte(`{"login":"znsoftm"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/user/repos":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &lastBody)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"full_name":"znsoftm/angrybird","html_url":"https://github.com/znsoftm/angrybird","clone_url":"https://github.com/znsoftm/angrybird.git"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/orgs/myorg/repos":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &lastBody)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"full_name":"myorg/game","html_url":"https://github.com/myorg/game","clone_url":"https://github.com/myorg/game.git"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &Client{HTTP: srv.Client(), Token: "gho_test_secret"}
	repo := Repo{Service: GitHub, API: srv.URL}

	// Passing owner matching authenticated login must POST /user/repos, not /orgs/znsoftm/repos.
	fullName, htmlURL, cloneURL, err := client.CreateRepo(context.Background(), repo, "znsoftm", "angrybird", "Flutter game", false, false)
	if err != nil {
		t.Fatalf("personal create err=%v", err)
	}
	if fullName != "znsoftm/angrybird" || htmlURL != "https://github.com/znsoftm/angrybird" || cloneURL != "https://github.com/znsoftm/angrybird.git" {
		t.Fatalf("unexpected created repo: %q %q %q", fullName, htmlURL, cloneURL)
	}
	if !strings.Contains(strings.Join(paths, ","), "POST /user/repos") {
		t.Fatalf("expected POST /user/repos, got %v", paths)
	}
	if lastBody["private"] != false || lastBody["auto_init"] != false || lastBody["name"] != "angrybird" {
		t.Fatalf("unexpected payload: %#v", lastBody)
	}

	// Passing an org owner different from login must POST /orgs/{org}/repos.
	paths = nil
	fullName, _, _, err = client.CreateRepo(context.Background(), repo, "myorg", "game", "", true, true)
	if err != nil {
		t.Fatalf("org create err=%v", err)
	}
	if fullName != "myorg/game" || !strings.Contains(strings.Join(paths, ","), "POST /orgs/myorg/repos") {
		t.Fatalf("expected org create, got fullName=%q paths=%v", fullName, paths)
	}
	if lastBody["private"] != true || lastBody["auto_init"] != true {
		t.Fatalf("unexpected org payload: %#v", lastBody)
	}

	if _, _, _, err := client.CreateRepo(context.Background(), repo, "", "../bad", "", false, false); err == nil {
		t.Fatal("expected invalid repo name to fail")
	}
	if _, _, _, err := client.CreateRepo(context.Background(), repo, "a/b", "game", "", false, false); err == nil {
		t.Fatal("expected nested owner on github to fail")
	}
}

func TestCreateRepoGitLabMissingNamespaceFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/user":
			_, _ = w.Write([]byte(`{"username":"alice"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/namespaces":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodPost && r.URL.Path == "/projects":
			t.Fatal("must not fall back to personal namespace when requested group is missing")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &Client{HTTP: srv.Client(), Token: "glpat_test"}
	repo := Repo{Service: GitLab, API: srv.URL}
	if _, _, _, err := client.CreateRepo(context.Background(), repo, "missing-group", "app", "", false, false); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected missing namespace error, got %v", err)
	}
}
