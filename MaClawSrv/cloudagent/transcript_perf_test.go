package cloudagent

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOpenBookWALAndClientMessagesIndex(t *testing.T) {
	b, err := openBook(t.TempDir())
	if err != nil {
		t.Fatalf("openBook: %v", err)
	}
	defer func() { _ = b.Close() }()

	var mode string
	if err := b.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatalf("pragma journal_mode: %v", err)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}

	rows, err := b.db.Query(`EXPLAIN QUERY PLAN SELECT client_message_id FROM client_messages WHERE request_id = ?`, "req-1")
	if err != nil {
		t.Fatalf("explain query plan: %v", err)
	}
	defer rows.Close()
	var plans []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plans = append(plans, detail)
	}
	joined := strings.Join(plans, "\n")
	if !strings.Contains(joined, "idx_client_messages_request_id") {
		t.Fatalf("expected idx_client_messages_request_id in plan, got:\n%s", joined)
	}
}

func TestPostStreamReusesKeepAliveConnection(t *testing.T) {
	var newConns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			newConns.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	rt := &Runtime{adminSecret: "secret"}
	inst := &instance{meta: Spec{ID: "inst-1", HubLoopback: srv.URL}}
	frame := []byte(`{"event":"token","text":"hi"}`)
	for i := 0; i < 5; i++ {
		rt.postStream(inst, []string{"g-1"}, frame)
	}
	if got := newConns.Load(); got != 1 {
		t.Fatalf("expected 1 keep-alive connection reused across 5 stream posts, got %d new connections", got)
	}
}
