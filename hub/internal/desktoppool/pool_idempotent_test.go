package desktoppool

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/upstream"
)

func newRetryPool(t *testing.T, rawURL string) *Pool {
	t.Helper()
	pool := New(&memSettings{}, memDir{})
	view, err := pool.CreateServer(context.Background(), "tenant-a", Server{
		Name: "blink", BaseURL: rawURL, AccessToken: "blink-token", Memory: "3g", CPUs: "1.5", ShmSize: "1g",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.CreateAssignment(context.Background(), "tenant-a", Assignment{Scope: ScopeUser, TargetID: "alice", ServerID: view.ID}); err != nil {
		t.Fatal(err)
	}
	return pool
}

// A service that answers 5xx, or does not answer at all, is asked again for
// a session. The session call is create-or-get for one (tenant, user), so a
// second try cannot double a desktop — and an overloaded service no longer
// fails a command that has not opened one yet.
func TestOpenDesktopRetriesAServiceThatNeverAnswered(t *testing.T) {
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/desktops/ensure" {
			_, _ = w.Write([]byte(`{"status":"running"}`))
			return
		}
		if r.URL.Path != "/v1/desktops/session" {
			http.NotFound(w, r)
			return
		}
		if atomic.AddInt32(&calls, 1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"upstream gone"}`))
			return
		}
		_, _ = w.Write([]byte(`{"cdp_url":"http://desktop.example:19020","display":":20","novnc_url":"http://desktop.example:6080/vnc.html"}`))
	}))
	defer server.Close()
	pool := newRetryPool(t, server.URL)

	session, err := pool.OpenDesktop(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if session.CDP != "http://desktop.example:19020" {
		t.Fatalf("cdp = %q", session.CDP)
	}
	if got := atomic.LoadInt32(&calls); got != 3 {
		t.Fatalf("session calls = %d, want 3", got)
	}
}

// A status the service chose is returned at once. Retrying a rejection is
// how a misconfigured service turns into a slow one.
func TestOpenDesktopDoesNotRetryARejection(t *testing.T) {
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"image unknown"}`))
	}))
	defer server.Close()
	pool := newRetryPool(t, server.URL)

	if _, err := pool.OpenDesktop(context.Background(), "tenant-a", "alice"); err == nil {
		t.Fatal("a 400 must fail the open")
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("session calls = %d, want 1", got)
	}
}

// A service that never answers at all is tried the bounded number of times,
// then the failure stands.
func TestOpenDesktopStopsAfterTheLastTry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := server.URL
	server.Close()
	pool := newRetryPool(t, url)

	_, err := pool.OpenDesktop(context.Background(), "tenant-a", "alice")
	if err == nil || !strings.Contains(err.Error(), "docker service") && !strings.Contains(err.Error(), "desktop service") {
		t.Fatalf("err = %v", err)
	}
}

// The retry rule itself: nothing the service decided is retried, and a
// status it did choose is not.
func TestDesktopPoolCallWorthRetry(t *testing.T) {
	if desktopPoolCallWorthRetry(nil) {
		t.Fatal("no error is not worth a retry")
	}
	if !desktopPoolCallWorthRetry(errServiceProbe("connection refused")) {
		t.Fatal("a transport error never reached a server that could reject it")
	}
	if !desktopPoolCallWorthRetry(upstream.NewStatusError(ErrService, http.StatusBadGateway, []byte(`{"error":"upstream gone"}`))) {
		t.Fatal("a 5xx is the proxy failing, not the service deciding")
	}
	if desktopPoolCallWorthRetry(upstream.NewStatusError(ErrService, http.StatusBadRequest, []byte(`{"error":"image unknown"}`))) {
		t.Fatal("a 4xx is an answer the service meant")
	}
	if desktopPoolCallWorthRetry(upstream.NewStatusError(ErrService, http.StatusNotFound, []byte(`{}`))) {
		t.Fatal("a 404 is an answer the service meant")
	}
	if desktopPoolCallWorthRetry(errServiceProbe("node is offline")) || desktopPoolCallWorthRetry(errServiceProbe("edge node is offline")) {
		t.Fatal("a dead tunnel will not answer a second time")
	}
}

func TestOfflineNodeSessionIsNotRetried(t *testing.T) {
	hits := 0
	pool := &Pool{Nodes: func(context.Context, string, string, string) *http.Client {
		hits++
		return nil
	}}
	err := pool.callIdempotent(context.Background(), Server{
		NodeID: "dn_lab", TenantID: "tenant-a", BaseURL: "http://desktopd.dn_lab.node.invalid",
	}, http.MethodPost, "/v1/desktops/session", map[string]string{}, nil)
	if err == nil || !strings.Contains(err.Error(), "node is offline") || hits != 1 {
		t.Fatalf("err=%v hits=%d", err, hits)
	}
}

func TestSlowFailureSessionIsNotRetried(t *testing.T) {
	prev := desktopIdempotentSlowFailureCap
	desktopIdempotentSlowFailureCap = 20 * time.Millisecond
	t.Cleanup(func() { desktopIdempotentSlowFailureCap = prev })

	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		time.Sleep(35 * time.Millisecond)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":"redroid 127.0.0.1:25555 did not finish booting"}`))
	}))
	defer server.Close()

	pool := &Pool{}
	err := pool.callIdempotent(context.Background(), Server{BaseURL: server.URL, AccessToken: "tok"}, http.MethodPost, "/v1/desktops/session", map[string]string{}, nil)
	if err == nil || hits != 1 {
		t.Fatalf("expected single attempt surfacing slow error, got err=%v hits=%d", err, hits)
	}
	if !strings.Contains(err.Error(), "did not finish booting") {
		t.Fatalf("expected upstream error message to surface, got %v", err)
	}
}

func TestDesktopPoolCallReadsAScreenFramePastOneMiB(t *testing.T) {
	picture := strings.Repeat("A", 1<<20+100)
	var saw int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		saw++
		_, _ = w.Write([]byte(`{"ok":true,"mime":"image/jpeg","image_base64":"` + picture + `"}`))
	}))
	defer server.Close()
	pool := &Pool{}
	var out map[string]any
	err := pool.call(context.Background(), Server{BaseURL: server.URL, AccessToken: "frame-token"}, http.MethodPost, "/v1/desktops/ctl", map[string]any{
		"request": map[string]any{"op": "screen", "capture": true},
	}, &out)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := out["image_base64"].(string)
	if got != picture || saw != 1 {
		t.Fatalf("frame bytes %d calls %d", len(got), saw)
	}
	if desktopPoolResponseLimit("/api/v1/bots/bot_1/desktop/frame", nil) != desktopPoolFrameResponseLimit {
		t.Fatal("frame path limit")
	}
	if desktopPoolResponseLimit("/v1/desktops/session", []byte(`{"request":{"op":"screen"}}`)) != 1<<20 {
		t.Fatal("non-ctl path must stay at 1 MiB")
	}
	if desktopPoolResponseLimit("/v1/desktops/ctl", []byte(`{"request":{"op":"click"}}`)) != 1<<20 {
		t.Fatal("non-screen ctl must stay at 1 MiB")
	}
}

func TestDesktopPoolCallKeepsNonFrameAtOneMiB(t *testing.T) {
	body := strings.Repeat("B", 1<<20+80)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"output":"` + body + `"}`))
	}))
	defer server.Close()
	pool := &Pool{}
	var out map[string]any
	err := pool.call(context.Background(), Server{BaseURL: server.URL}, http.MethodPost, "/v1/desktops/bash", map[string]any{"cmd": "echo"}, &out)
	if err == nil {
		t.Fatal("a non-frame body past 1 MiB must not decode")
	}
	got, _ := out["output"].(string)
	if len(got) >= len(body) {
		t.Fatalf("non-frame read %d of %d", len(got), len(body))
	}
	if desktopPoolResponseLimit("/v1/desktops/bash", nil) != 1<<20 {
		t.Fatal("bash path limit")
	}
}

func errServiceProbe(message string) error {
	return &serviceErrProbe{message: message}
}

type serviceErrProbe struct{ message string }

func (e *serviceErrProbe) Error() string { return e.message }
