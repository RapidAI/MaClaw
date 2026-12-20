package guiapp

import "testing"

func TestSkydivePartialConfigDefaults(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_PARTIAL_FULL", "")
	t.Setenv("MACLAW_SKYDIVE_PARTIAL_WINDOW", "")
	t.Setenv("MACLAW_SKYDIVE_EARLY_ASR", "")
	t.Setenv("MACLAW_SKYDIVE_MERGE", "")
	cfg := (&App{}).SkydivePartialConfig()
	if cfg["window_seconds"] != 2 {
		t.Fatalf("window_seconds=%v want 2 (A3 default)", cfg["window_seconds"])
	}
	if cfg["early_asr"] != true {
		t.Fatalf("early_asr=%v want true", cfg["early_asr"])
	}
	if cfg["merge_ms"] != 150 {
		t.Fatalf("merge_ms=%v want 150", cfg["merge_ms"])
	}
}

func TestSkydivePartialConfigRollbackSwitches(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_PARTIAL_WINDOW", "6")
	t.Setenv("MACLAW_SKYDIVE_EARLY_ASR", "off")
	t.Setenv("MACLAW_SKYDIVE_MERGE", "0")
	cfg := (&App{}).SkydivePartialConfig()
	if cfg["window_seconds"] != 6 || cfg["early_asr"] != false || cfg["merge_ms"] != 0 {
		t.Fatalf("rollback config=%v want window 6, early off, merge 0", cfg)
	}
}

func TestSkydivePartialConfigFullPathKeepsMerge(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_PARTIAL_FULL", "1")
	t.Setenv("MACLAW_SKYDIVE_MERGE", "250")
	cfg := (&App{}).SkydivePartialConfig()
	if cfg["window_seconds"] != 0 || cfg["use_pcm"] != false || cfg["early_asr"] != false || cfg["merge_ms"] != 250 {
		t.Fatalf("full-path config=%v", cfg)
	}
}
