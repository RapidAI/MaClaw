package commands

import (
	"os"
	"testing"
)

// TestMain keeps automatic skill evolution out of this test binary. Skill
// evolution is default-on since 2026-12-19, and the commands here start a
// real evolution pipeline after a skill run; its usage and audit records
// landed in whatever config store the process resolved, which on a
// developer machine is the real ~/.maclaw. A test that exercises evolution
// clears the kill switch itself with
// t.Setenv("MACLAW_DISABLE_SKILL_EVOLUTION", "").
func TestMain(m *testing.M) {
	if os.Getenv("MACLAW_DISABLE_SKILL_EVOLUTION") == "" {
		os.Setenv("MACLAW_DISABLE_SKILL_EVOLUTION", "1")
	}
	os.Exit(m.Run())
}
