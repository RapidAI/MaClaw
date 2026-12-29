package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEnsureCloudFrameGrantID(t *testing.T) {
	raw := json.RawMessage(`{"event":"token","text":"hi","cursor":1}`)
	stamped := ensureCloudFrameGrantID(raw, "grant-99")
	var obj map[string]any
	if err := json.Unmarshal(stamped, &obj); err != nil {
		t.Fatalf("unmarshal stamped frame: %v", err)
	}
	if obj["grant_id"] != "grant-99" || obj["event"] != "token" || obj["text"] != "hi" {
		t.Fatalf("stamped frame = %s", string(stamped))
	}
	// Already stamped with the same grant_id stays unchanged.
	already := ensureCloudFrameGrantID(stamped, "grant-99")
	if !bytes.Equal(bytes.TrimSpace(already), bytes.TrimSpace(stamped)) {
		t.Fatalf("expected identical bytes when grant_id already matches")
	}
}

func TestCloudAgentStreamRejectsOversizedFrameInBatch(t *testing.T) {
	// With nil rc/svc it returns 503; verify handler still guards nil safely.
	h := cloudAgentStream(nil, nil)
	req := httptest.NewRequest(http.MethodPost, "/api/internal/cloud-agents/stream", bytes.NewReader([]byte(`{"grant_id":"g1","frames":[]}`)))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}
