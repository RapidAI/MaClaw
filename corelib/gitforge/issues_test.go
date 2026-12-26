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

func TestGitHubFullIssueLifecycle(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/o/r/issues") && !strings.Contains(r.URL.Path, "/issues/"):
			_, _ = w.Write([]byte(`[{"number":7,"state":"open","title":"Crash on launch","html_url":"https://github.com/o/r/issues/7","updated_at":"2026-12-26T06:00:00Z","comments":2,"user":{"login":"alice"},"labels":[{"name":"bug"}],"assignees":[{"login":"bob"}]}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/issues/7":
			_, _ = w.Write([]byte(`{"number":7,"state":"open","title":"Crash on launch","body":"Stack trace here","html_url":"https://github.com/o/r/issues/7","created_at":"2026-12-26T05:00:00Z","updated_at":"2026-12-26T06:00:00Z","user":{"login":"alice"},"labels":[{"name":"bug"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/issues/7/comments":
			// API returns newest-first (direction=desc); Issue() should render oldest-first with id & timestamp.
			_, _ = w.Write([]byte(`[{"id":202,"body":"Second reply","created_at":"2026-12-26T06:00:00Z","user":{"login":"bot"}},{"id":101,"body":"First reply","created_at":"2026-12-26T05:30:00Z","user":{"login":"alice"}}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/search/issues":
			_, _ = w.Write([]byte(`{"items":[{"number":7,"state":"open","title":"Crash on launch","html_url":"https://github.com/o/r/issues/7","updated_at":"2026-12-26T06:00:00Z"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/o/r/issues":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"number":8,"title":"New feature","html_url":"https://github.com/o/r/issues/8"}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/o/r/issues/7":
			_, _ = w.Write([]byte(`{"number":7,"state":"closed","title":"Crash on launch","html_url":"https://github.com/o/r/issues/7","labels":[{"name":"fixed"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/o/r/issues/7/labels":
			_, _ = w.Write([]byte(`[{"name":"fixed"}]`))
		case r.Method == http.MethodDelete && r.URL.Path == "/repos/o/r/issues/7/labels/triage":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/o/r/issues/comments/202":
			_, _ = w.Write([]byte(`{"id":202,"body":"Updated reply"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/o/r/issues/7/reactions":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":1,"content":"eyes"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/o/r/issues/comments/202/reactions":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":2,"content":"rocket"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{HTTP: srv.Client(), Token: "gho_tok"}
	repo := Repo{Service: GitHub, Path: "o/r", API: srv.URL, Web: "https://github.com/o/r"}
	ctx := context.Background()

	list, err := c.ListIssues(ctx, repo, IssueListOptions{State: "open", Labels: "bug", Assignee: "bob", Since: "2026-12-26T00:00:00Z", Limit: 10})
	if err != nil {
		t.Fatalf("ListIssues err=%v", err)
	}
	if !strings.Contains(list, "#7 Crash on launch") || !strings.Contains(list, "state=open") || !strings.Contains(list, "labels=bug") || !strings.Contains(list, "assignees=bob") {
		t.Fatalf("unexpected ListIssues output:\n%s", list)
	}
	if !strings.Contains(seen[0], "sort=updated") || !strings.Contains(seen[0], "since=2026-12-26T00%3A00%3A00Z") {
		t.Fatalf("missing incremental query params: %s", seen[0])
	}

	detail, err := c.Issue(ctx, repo, "7")
	if err != nil {
		t.Fatalf("Issue err=%v", err)
	}
	idxFirst := strings.Index(detail, "[id=101] alice (2026-12-26T05:30:00Z): First reply")
	idxSecond := strings.Index(detail, "[id=202] bot (2026-12-26T06:00:00Z): Second reply")
	if idxFirst < 0 || idxSecond < 0 || idxFirst > idxSecond {
		t.Fatalf("comments should be chronological with id and timestamp:\n%s", detail)
	}

	found, err := c.SearchIssues(ctx, repo, "crash", "open", "bug", 10)
	if err != nil || !strings.Contains(found, "#7 Crash on launch") {
		t.Fatalf("SearchIssues err=%v out=%s", err, found)
	}

	created, err := c.CreateIssue(ctx, repo, "New feature", "Details", []string{"enhancement"}, []string{"bob"})
	if err != nil || !strings.Contains(created, "#8 New feature") {
		t.Fatalf("CreateIssue err=%v out=%s", err, created)
	}

	updated, err := c.UpdateIssue(ctx, repo, "7", IssueUpdateOptions{State: "closed", AddLabels: []string{"fixed"}, RemoveLabels: []string{"triage"}})
	if err != nil || !strings.Contains(updated, "issue #7") {
		t.Fatalf("UpdateIssue err=%v out=%s", err, updated)
	}

	edited, err := c.EditComment(ctx, repo, "7", "202", "Updated reply")
	if err != nil || !strings.Contains(edited, "updated comment 202") {
		t.Fatalf("EditComment err=%v out=%s", err, edited)
	}

	r1, err := c.ReactIssue(ctx, repo, "7", "", "eyes")
	if err != nil || !strings.Contains(r1, "eyes") {
		t.Fatalf("ReactIssue(issue) err=%v out=%s", err, r1)
	}
	r2, err := c.ReactIssue(ctx, repo, "7", "202", "rocket")
	if err != nil || !strings.Contains(r2, "rocket") {
		t.Fatalf("ReactIssue(comment) err=%v out=%s", err, r2)
	}
}

func TestGitLabFullIssueLifecycle(t *testing.T) {
	var lastPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			raw, _ := io.ReadAll(r.Body)
			if len(raw) > 0 {
				_ = json.Unmarshal(raw, &lastPayload)
			}
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/users":
			_, _ = w.Write([]byte(`[{"id":42,"username":"bob"}]`))
		case r.Method == http.MethodPost && r.URL.RawPath == "/projects/g%2Fr/issues":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"iid":3,"title":"GL issue","web_url":"https://gitlab.com/g/r/-/issues/3"}`))
		case r.Method == http.MethodPut && r.URL.RawPath == "/projects/g%2Fr/issues/3":
			_, _ = w.Write([]byte(`{"iid":3,"state":"closed","title":"GL issue","web_url":"https://gitlab.com/g/r/-/issues/3","labels":["fixed"]}`))
		case r.Method == http.MethodPut && r.URL.RawPath == "/projects/g%2Fr/issues/3/notes/99":
			_, _ = w.Write([]byte(`{"id":99,"body":"Edited"}`))
		case r.Method == http.MethodPost && r.URL.RawPath == "/projects/g%2Fr/issues/3/award_emoji":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"name":"thumbsup"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{HTTP: srv.Client(), Token: "glpat_tok"}
	repo := Repo{Service: GitLab, Path: "g/r", API: srv.URL, Web: "https://gitlab.com/g/r"}
	ctx := context.Background()

	out, err := c.CreateIssue(ctx, repo, "GL issue", "body", []string{"bug"}, []string{"bob"})
	if err != nil || !strings.Contains(out, "#3 GL issue") {
		t.Fatalf("GitLab CreateIssue err=%v out=%s", err, out)
	}
	if _, err := c.UpdateIssue(ctx, repo, "3", IssueUpdateOptions{State: "closed", AddLabels: []string{"fixed"}}); err != nil {
		t.Fatalf("GitLab UpdateIssue err=%v", err)
	}
	if lastPayload["state_event"] != "close" || lastPayload["add_labels"] != "fixed" {
		t.Fatalf("unexpected GitLab update payload: %#v", lastPayload)
	}
	if _, err := c.EditComment(ctx, repo, "3", "99", "Edited"); err != nil {
		t.Fatalf("GitLab EditComment err=%v", err)
	}
	if _, err := c.ReactIssue(ctx, repo, "3", "", "+1"); err != nil {
		t.Fatalf("GitLab ReactIssue err=%v", err)
	}
	if lastPayload["name"] != "thumbsup" {
		t.Fatalf("expected GitLab emoji name=thumbsup, got %#v", lastPayload)
	}
}

func TestIssueEdgeCasesIdempotencyAndClearing(t *testing.T) {
	var patchBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/o/r/issues/9":
			raw, _ := io.ReadAll(r.Body)
			patchBody = string(raw)
			_, _ = w.Write([]byte(`{"number":9,"state":"open","title":"Clear test","html_url":"https://github.com/o/r/issues/9"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/repos/o/r/issues/9/labels/already-gone":
			http.Error(w, `{"message":"Label does not exist"}`, http.StatusNotFound)
		case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/issues/9":
			_, _ = w.Write([]byte(`{"number":9,"state":"open","title":"Clear test","html_url":"https://github.com/o/r/issues/9"}`))
		case r.Method == http.MethodPost && r.URL.RawPath == "/projects/g%2Fr/issues/9/award_emoji":
			http.Error(w, `{"message":"Award emoji Name has already been taken"}`, http.StatusNotFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{HTTP: srv.Client(), Token: "tok"}
	gh := Repo{Service: GitHub, Path: "o/r", API: srv.URL, Web: "https://github.com/o/r"}
	gl := Repo{Service: GitLab, Path: "g/r", API: srv.URL, Web: "https://gitlab.com/g/r"}

	// Clearing labels/assignees must serialize as [] (not null), and removing an absent label (404) is idempotent.
	if _, err := c.UpdateIssue(context.Background(), gh, "9", IssueUpdateOptions{
		HasLabels:    true,
		Labels:       nil,
		HasAssignees: true,
		Assignees:    nil,
		RemoveLabels: []string{"already-gone"},
	}); err != nil {
		t.Fatalf("UpdateIssue clear+404 err=%v", err)
	}
	if strings.Contains(patchBody, "null") || !strings.Contains(patchBody, `"labels":[]`) || !strings.Contains(patchBody, `"assignees":[]`) {
		t.Fatalf("expected empty JSON arrays, got %s", patchBody)
	}

	// GitLab duplicate award_emoji is idempotent.
	if _, err := c.ReactIssue(context.Background(), gl, "9", "", "eyes"); err != nil {
		t.Fatalf("GitLab idempotent react err=%v", err)
	}

	// stripAtPrefixes normalizes "@bob" -> "bob" and returns non-nil empty slice for clearing.
	if got := stripAtPrefixes([]string{" @bob ", "@alice", "  "}); len(got) != 2 || got[0] != "bob" || got[1] != "alice" {
		t.Fatalf("unexpected stripAtPrefixes: %#v", got)
	}
	if got := stripAtPrefixes(nil); got == nil || len(got) != 0 {
		t.Fatalf("expected non-nil empty slice from stripAtPrefixes(nil), got %#v", got)
	}
}
