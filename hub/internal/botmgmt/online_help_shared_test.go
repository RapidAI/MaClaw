package botmgmt

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestPutHelpScheduleLeavesAMatchingSharedMirror(t *testing.T) {
	var puts atomic.Int32
	var deletes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/help-source/shared":
			_, _ = io.WriteString(w, `{"armed":true,"ok":true,"mirror_ready":true,"git_url":"https://example.com/maclaw.git","git_branch":"main","doc_git_url":"https://example.com/docs.git","doc_git_branch":"docs","git_token_set":true,"doc_git_token_set":true}`)
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/admin/help-source/shared":
			puts.Add(1)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/admin/help-source/shared":
			deletes.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	settings := &memSettings{}
	raw, err := json.Marshal(record{BaseURL: srv.URL, AdminSecret: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-b"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	in := HelpScheduleInput{
		GitURL: "https://example.com/maclaw.git", GitBranch: "main", GitToken: "tok",
		DocGitURL: "https://example.com/docs.git", DocGitBranch: "docs", DocGitToken: "dtok",
	}
	if _, err := svc.PutHelpSchedule(context.Background(), "tenant-a", in); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PutHelpSchedule(context.Background(), "tenant-b", in); err != nil {
		t.Fatal(err)
	}
	if puts.Load() != 0 {
		t.Fatalf("shared puts = %d, want the published mirror left in place", puts.Load())
	}
	if err := svc.DeleteHelpSchedule(context.Background(), "tenant-a"); err != nil {
		t.Fatal(err)
	}
	if deletes.Load() != 0 {
		t.Fatalf("tenant disable deleted the shared mirror %d times", deletes.Load())
	}
}

func TestPutHelpSchedulePublishesAChangedSharedMirror(t *testing.T) {
	var puts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/help-source/shared":
			_, _ = io.WriteString(w, `{"armed":true,"git_url":"https://example.com/old.git","git_branch":"main","doc_git_url":"https://example.com/docs.git","doc_git_branch":"docs","git_token_set":true,"doc_git_token_set":true,"ok":true}`)
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/admin/help-source/shared":
			puts.Add(1)
			_, _ = io.WriteString(w, `{"ok":true,"mirror_ready":false,"sync_pending":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{BaseURL: srv.URL, AdminSecret: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	_, err = svc.PutHelpSchedule(context.Background(), "tenant-a", HelpScheduleInput{
		GitURL: "https://example.com/new.git", GitBranch: "main",
		DocGitURL: "https://example.com/docs.git", DocGitBranch: "docs",
	})
	if err != nil {
		t.Fatal(err)
	}
	if puts.Load() != 1 {
		t.Fatalf("shared puts = %d, want the changed remote published once", puts.Load())
	}
}
