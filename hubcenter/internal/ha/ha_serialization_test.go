package ha

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

func TestMarshalPayloadMatchesJSONMarshalBytes(t *testing.T) {
	payloads := []any{
		map[string]any{
			"html":    "<b>&</b>",
			"quote":   "a\"b",
			"newline": "line1\nline2",
			"unicode": "中文",
			"nested":  map[string]any{"k": []int{1, 2, 3}},
		},
		map[string]string{"id": "x"},
		[]string{"a", "b"},
	}
	for _, payload := range payloads {
		want, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		got, gotHash, err := marshalPayload(payload)
		if err != nil {
			t.Fatalf("marshalPayload: %v", err)
		}
		if got != string(want) {
			t.Fatalf("marshalPayload bytes = %q, want %q", got, string(want))
		}
		sum := sha256.Sum256(want)
		if wantHash := hex.EncodeToString(sum[:]); gotHash != wantHash {
			t.Fatalf("marshalPayload hash = %q, want %q", gotHash, wantHash)
		}
	}
}

func TestTakePeerPushBatchBySizeCountsEscapedPayloadJSON(t *testing.T) {
	svc := NewService("hc-1", "hc-1", "", "secret", []StaticPeer{{NodeID: "hc-2", NodeName: "hc-2", BaseURL: "http://hc-2"}})
	// PayloadJSON holds nested JSON full of quotes and newlines. When the op
	// itself is marshalled those characters are escaped again, so the wire
	// size is much larger than len(PayloadJSON)+framing.
	payloadJSON := strings.Repeat("{\"key\":\"value\"}\n", 100)
	now := time.Now().UTC()
	svc.pushMu.Lock()
	for i := 0; i < 3; i++ {
		svc.pushPending["hc-2"] = append(svc.pushPending["hc-2"], &store.HASyncOp{
			OpID:        "op-" + string(rune('a'+i)),
			EntityType:  "news_article",
			EntityID:    "n-" + string(rune('a'+i)),
			OccurredAt:  now,
			PayloadJSON: payloadJSON,
		})
	}
	svc.pushRunning["hc-2"] = true
	svc.pushMu.Unlock()

	firstOp := svc.pushPending["hc-2"][0]
	single, err := json.Marshal(firstOp)
	if err != nil {
		t.Fatalf("marshal op: %v", err)
	}
	if exact := jsonEncodedSizePooled(firstOp); exact != len(single) {
		t.Fatalf("jsonEncodedSizePooled = %d, want json.Marshal length %d", exact, len(single))
	}
	budget := len(single)*2 - 1
	first, ok := svc.takePeerPushBatchBySize("hc-2", budget)
	if !ok || len(first) != 1 {
		t.Fatalf("first batch len = %d ok=%v, want 1 (escaped size must keep the batch under budget)", len(first), ok)
	}
	second, ok := svc.takePeerPushBatchBySize("hc-2", budget)
	if !ok || len(second) != 1 {
		t.Fatalf("second batch len = %d ok=%v, want 1", len(second), ok)
	}
	third, ok := svc.takePeerPushBatchBySize("hc-2", budget)
	if !ok || len(third) != 1 {
		t.Fatalf("third batch len = %d ok=%v, want 1", len(third), ok)
	}
	if rest, ok := svc.takePeerPushBatchBySize("hc-2", budget); ok || len(rest) != 0 {
		t.Fatalf("queue not drained: len=%d ok=%v", len(rest), ok)
	}
}

func TestPushOpsToPeerSerializesPooledBodyLikeJSONMarshal(t *testing.T) {
	ops := []*store.HASyncOp{
		{OpID: "op-1", EntityType: "news_article", EntityID: "n-1", EntityVersion: 2, OccurredAt: time.Now().UTC(), PayloadJSON: `{"title":"a\"b","n":1}`},
		{OpID: "op-2", EntityType: "news_article", EntityID: "n-2", EntityVersion: 1, OccurredAt: time.Now().UTC(), PayloadJSON: `{"title":"中文"}`},
	}
	want, err := json.Marshal(map[string]any{"ops": ops})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var gotBody []byte
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/internal/ha/ops/apply" {
			t.Errorf("path = %q, want /api/internal/ha/ops/apply", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	svc := NewService("hc-1", "hc-1", "", "secret", []StaticPeer{{NodeID: "hc-2", NodeName: "hc-2", BaseURL: srv.URL}})
	svc.client = srv.Client()
	peer := &PeerRuntimeState{NodeID: "hc-2", BaseURL: srv.URL}
	if !svc.pushOpsToPeer(peer, ops) {
		t.Fatal("pushOpsToPeer() = false, want true")
	}
	if string(gotBody) != string(want) {
		t.Fatalf("push body = %s, want %s", string(gotBody), string(want))
	}
	if gotAuth != "Bearer secret" {
		t.Fatalf("Authorization = %q, want Bearer secret", gotAuth)
	}
}
