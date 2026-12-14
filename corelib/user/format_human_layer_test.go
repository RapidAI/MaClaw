package user

import (
	"strings"
	"testing"
)

func TestFormatHumanLayerFromProfileUsesChineseClauses(t *testing.T) {
	profile := Profile{
		CommunicationStyle: Dimension{Value: "简短", Confidence: 0.9},
		Taboos:             Dimension{Values: []string{"竞品分析"}, Value: "竞品分析", Confidence: 0.9},
	}

	got := FormatHumanLayerFromProfile(profile)
	if got == "" {
		t.Fatal("expected human-layer text")
	}
	for _, want := range []string{"沟通方式", "简短", "雷区", "竞品分析"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "User Profile") || strings.Contains(got, "Communication Style") {
		t.Fatalf("should not use English prompt format: %q", got)
	}
}
