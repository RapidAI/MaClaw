package main

import (
	"os"
	"testing"
)

// TestMain keeps automatic skill evolution out of this test binary.
//
// Skill evolution is default-on since 2026-12-19, and a finished skill run
// notifies the evolution pipeline (skill_evolution.go). Nearly every test
// here builds its app with a hand-written zero-value AppConfig, which the
// default now reads as "enabled": each run then started a real pipeline in
// the background, which recorded usage and audit rows into whatever config
// store the process resolved — on a developer machine the real ~/.maclaw —
// and leaked state into later tests (five ManageSkill run tests failed only
// in a full batch). These tests are about runs, stats and parameters, not
// about automatic evolution, so the binary starts with the environment kill
// switch on. A test that exercises evolution clears it itself with
// t.Setenv("MACLAW_DISABLE_SKILL_EVOLUTION", "").
func TestMain(m *testing.M) {
	if os.Getenv("MACLAW_DISABLE_SKILL_EVOLUTION") == "" {
		os.Setenv("MACLAW_DISABLE_SKILL_EVOLUTION", "1")
	}
	os.Exit(m.Run())
}
