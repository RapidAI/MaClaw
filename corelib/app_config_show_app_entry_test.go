package corelib

import (
	"encoding/json"
	"testing"
)

func TestIsShowAppEntryEnabled_DefaultOff(t *testing.T) {
	// Empty config: the mini-app rail entry is opt-in, so nil means off.
	var cfg AppConfig
	if err := json.Unmarshal([]byte(`{}`), &cfg); err != nil {
		t.Fatalf("Unmarshal empty: %v", err)
	}
	if cfg.IsShowAppEntryEnabled() {
		t.Fatal("empty JSON must keep the MaClaw app entry disabled by default")
	}

	// Explicit true is the settings-switch opt-in.
	var on AppConfig
	if err := json.Unmarshal([]byte(`{"show_app_entry":true}`), &on); err != nil {
		t.Fatalf("Unmarshal true: %v", err)
	}
	if !on.IsShowAppEntryEnabled() {
		t.Fatal("explicit show_app_entry:true must keep the entry enabled")
	}

	// Explicit false stays off.
	var off AppConfig
	if err := json.Unmarshal([]byte(`{"show_app_entry":false}`), &off); err != nil {
		t.Fatalf("Unmarshal false: %v", err)
	}
	if off.IsShowAppEntryEnabled() {
		t.Fatal("explicit show_app_entry:false must keep the entry disabled")
	}
}

func TestShowUtilitiesEntry_DefaultOnAndConfigurable(t *testing.T) {
	var cfg AppConfig
	if err := json.Unmarshal([]byte(`{}`), &cfg); err != nil {
		t.Fatalf("Unmarshal empty config: %v", err)
	}
	if cfg.ShowUtilitiesEntry != nil {
		t.Fatal("empty config should keep utilities visibility unset for default-on behavior")
	}

	var off AppConfig
	if err := json.Unmarshal([]byte(`{"show_utilities_entry":false}`), &off); err != nil {
		t.Fatalf("Unmarshal utilities disabled config: %v", err)
	}
	if off.ShowUtilitiesEntry == nil || *off.ShowUtilitiesEntry {
		t.Fatal("explicit show_utilities_entry:false must keep the entry disabled")
	}
}
