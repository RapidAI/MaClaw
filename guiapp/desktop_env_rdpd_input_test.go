package guiapp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type stubBaseInput struct {
	mu     sync.Mutex
	events []string
}

func (s *stubBaseInput) record(ev string) error {
	s.mu.Lock()
	s.events = append(s.events, ev)
	s.mu.Unlock()
	return nil
}
func (s *stubBaseInput) Click(x, y int) error                  { return s.record("click") }
func (s *stubBaseInput) RightClick(x, y int) error             { return s.record("right_click") }
func (s *stubBaseInput) DoubleClick(x, y int) error            { return s.record("double_click") }
func (s *stubBaseInput) Type(text string) error                { return s.record("type") }
func (s *stubBaseInput) KeyCombo(keys ...string) error         { return s.record("key") }
func (s *stubBaseInput) Scroll(x, y, dx, dy int) error         { return s.record("scroll") }
func (s *stubBaseInput) DragDrop(fx, fy, tx, ty int) error     { return s.record("drag") }
func (s *stubBaseInput) Move(x, y int) error                   { return s.record("move") }
func (s *stubBaseInput) DragPath(points [][2]int) error        { return s.record("drag_path") }

func TestRDPDFallbackInputPrefersMaClawRDPDAndFallsBackWhenOffline(t *testing.T) {
	var mu sync.Mutex
	var got []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/v1/mrdp/input":
			var body struct {
				Action map[string]any `json:"action"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			got = append(got, body.Action)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	bridge := &localRDPDBridge{
		overrideMode: true,
		overrideURL:  srv.URL,
		overrideTok:  "test-tok",
		client:       &http.Client{Timeout: 2 * time.Second},
	}
	base := &stubBaseInput{}
	sim := &rdpdFallbackInputSimulator{base: base, bridge: bridge}

	if err := sim.Click(400, 300); err != nil {
		t.Fatalf("Click: %v", err)
	}
	if err := sim.RightClick(500, 200); err != nil {
		t.Fatalf("RightClick: %v", err)
	}
	if err := sim.DoubleClick(120, 80); err != nil {
		t.Fatalf("DoubleClick: %v", err)
	}
	if err := sim.KeyCombo("ctrl", "c"); err != nil {
		t.Fatalf("KeyCombo: %v", err)
	}
	if err := sim.Type("hello"); err != nil {
		t.Fatalf("Type: %v", err)
	}
	if err := sim.Scroll(100, 100, 0, 2); err != nil {
		t.Fatalf("Scroll: %v", err)
	}
	if err := sim.DragDrop(10, 20, 30, 40); err != nil {
		t.Fatalf("DragDrop: %v", err)
	}

	if len(base.events) != 0 {
		t.Fatalf("expected base simulator not to be called while MaClawRDPD is healthy, got %v", base.events)
	}
	mu.Lock()
	if len(got) != 10 { // 6 actions + 4 drag events (down/mid-move/move/up)
		t.Fatalf("expected 10 rdpd input actions, got %d: %#v", len(got), got)
	}
	if got[0]["kind"] != "click" || got[0]["x"].(float64) != 400 || got[0]["y"].(float64) != 300 {
		t.Fatalf("unexpected click payload: %#v", got[0])
	}
	if got[1]["kind"] != "click" || got[1]["button"].(float64) != 2 {
		t.Fatalf("unexpected right_click payload: %#v", got[1])
	}
	if got[3]["kind"] != "key" || got[3]["code"] != "ctrl+c" {
		t.Fatalf("unexpected key combo payload: %#v", got[3])
	}
	if got[4]["kind"] != "text_commit" || got[4]["text"] != "hello" {
		t.Fatalf("unexpected text payload: %#v", got[4])
	}
	mu.Unlock()

	// Shut down MaClawRDPD and verify graceful fallback to base simulator.
	srv.Close()
	bridge.mu.Lock()
	bridge.lastProbeAt = time.Time{}
	bridge.mu.Unlock()

	if err := sim.Click(10, 10); err != nil {
		t.Fatalf("fallback Click: %v", err)
	}
	if len(base.events) != 1 || base.events[0] != "click" {
		t.Fatalf("expected fallback click on base simulator, got %v", base.events)
	}
}
