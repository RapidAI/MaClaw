package guiapp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLocalRDPDBridgePrefersServiceAndFallsBack(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/healthz":
			w.WriteHeader(http.StatusOK)
		case "/v1/mrdp/frame":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"width":   1280,
				"height":  720,
				"png_b64": "cG5n",
				"mime":    "image/png",
			})
		case "/v1/mrdp/audio":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"seq":         7,
				"sample_rate": 48000,
				"channels":    2,
				"wav_b64":     "d2F2",
				"mime":        "audio/wav",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	bridge := &localRDPDBridge{
		client:       &http.Client{Timeout: time.Second},
		overrideMode: true,
		overrideURL:  srv.URL,
		overrideTok:  "test-tok",
	}

	frame, ok := bridge.tryFrame(1280, 62)
	if !ok || frame.JPEGBase64 != "cG5n" || frame.MIME != "image/png" {
		t.Fatalf("expected frame from local maclaw-rdpd, got ok=%v frame=%+v", ok, frame)
	}
	audio, ok := bridge.tryAudio()
	if !ok || audio.WAVBase64 != "d2F2" || audio.Seq != 7 {
		t.Fatalf("expected audio from local maclaw-rdpd, got ok=%v audio=%+v", ok, audio)
	}

	// Simulate service down -> bridge marks unhealthy and falls back cleanly.
	srv.Close()
	if _, ok := bridge.tryFrame(1280, 62); ok {
		t.Fatalf("expected fallback when service is down")
	}
}
