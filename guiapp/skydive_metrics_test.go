package guiapp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSkydiveReportVoiceMetricEntersRing(t *testing.T) {
	skydiveV6Arm(t)
	app := &App{}
	app.SkydiveReportVoiceMetric("rms", 3, 120, 2.5, 1000, 180)
	entries, _ := app.SkydiveDiagnostics()["entries"].([]map[string]any)
	if len(entries) != 1 {
		t.Fatalf("entries=%d want 1", len(entries))
	}
	e := entries[0]
	if e["phase"] != "metric" || e["reason"] != "voice_metric" || e["endpoint_source"] != "rms" || e["decode_count"] != 3 || e["decode_ms"] != int64(120) || e["first_caption_ms"] != int64(180) {
		t.Fatalf("metric entry = %v", e)
	}
}

func TestSkydiveReportVoiceMetricOffAndEmptyDropped(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_METRICS", "off")
	skydiveV6Arm(t)
	(&App{}).SkydiveReportVoiceMetric("rms", 3, 120, 2.5, 1000, 180)
	if entries, _ := (&App{}).SkydiveDiagnostics()["entries"].([]map[string]any); len(entries) != 0 {
		t.Fatalf("metrics leaked with METRICS=off: %v", entries)
	}
	skydiveV6Arm(t)
	(&App{}).SkydiveReportVoiceMetric("rms", 0, 0, 0, 0, 0)
	if entries, _ := (&App{}).SkydiveDiagnostics()["entries"].([]map[string]any); len(entries) != 0 {
		t.Fatalf("empty metric recorded: %v", entries)
	}
}

func TestSkydiveDiagRingCarriesNoRawText(t *testing.T) {
	skydiveV6Arm(t)
	app := &App{}
	app.SkydiveReportVoiceMetric("vad", 1, 10, 0.5, 1, 2)
	raw, _ := json.Marshal(app.SkydiveDiagnostics())
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "hunter") {
		t.Fatalf("diagnostics carried raw text: %s", raw)
	}
}
