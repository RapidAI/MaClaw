package main

import "testing"

// A takeover flag belongs to the run that asked for it. A later turn must not
// answer for that ask, and the flag stays where it is until its own run
// drains it.
func TestDesktopHandoffFlagBelongsToItsRun(t *testing.T) {
	const tenant, user, instance = "t-run", "u-run", "inst-run"
	key := desktopHandoffKey(tenant, user, instance)
	t.Cleanup(func() {
		desktopHandoff.Delete(key)
		desktopHandoffAt.Delete(key)
		desktopHandoffRun.Delete(key)
		desktopAttention.Delete(key)
		desktopAttentionRun.Delete(key)
	})

	noteDesktopHandoff(tenant, user, instance, "run-a")
	noteDesktopAttention(tenant, user, instance, "payment_confirm", "run-a")

	if takeDesktopHandoff(tenant, user, instance, "run-b") {
		t.Fatal("another run took the handoff flag")
	}
	if reason := takeDesktopAttention(tenant, user, instance, "run-b"); reason != "" {
		t.Fatalf("another run took the attention reason: %q", reason)
	}
	// A drain without a run id is a wildcard: it takes the flag as before.
	if !takeDesktopHandoff(tenant, user, instance) {
		t.Fatal("a wildcard drain lost the handoff flag")
	}
	noteDesktopHandoff(tenant, user, instance, "run-a")
	noteDesktopAttention(tenant, user, instance, "payment_confirm", "run-a")
	if !takeDesktopHandoff(tenant, user, instance, "run-a") {
		t.Fatal("the owning run did not get the handoff flag")
	}
	if reason := takeDesktopAttention(tenant, user, instance, "run-a"); reason != "payment_confirm" {
		t.Fatalf("owning run got attention %q", reason)
	}
}

// A flag set without a run id stays a wildcard: whoever drains it next gets
// it. Callers that cannot name their run keep working.
func TestDesktopHandoffFlagWithoutRunIsWildcard(t *testing.T) {
	const tenant, user, instance = "t-wild", "u-wild", "inst-wild"
	key := desktopHandoffKey(tenant, user, instance)
	t.Cleanup(func() {
		desktopHandoff.Delete(key)
		desktopHandoffAt.Delete(key)
		desktopHandoffRun.Delete(key)
		desktopAttention.Delete(key)
		desktopAttentionRun.Delete(key)
	})

	noteDesktopHandoff(tenant, user, instance)
	noteDesktopAttention(tenant, user, instance, "login_wall")
	if !takeDesktopHandoff(tenant, user, instance, "run-any") {
		t.Fatal("a flag without a run id was not delivered")
	}
	if reason := takeDesktopAttention(tenant, user, instance, "run-any"); reason != "login_wall" {
		t.Fatalf("wildcard drain got attention %q", reason)
	}
}

// A flag of another run must not silence this turn's own reply handoff.
func TestDesktopReplyHandoffIgnoresAnotherRunsFlag(t *testing.T) {
	const tenant, user, instance = "t-reply", "u-reply", "inst-reply"
	key := desktopHandoffKey(tenant, user, instance)
	t.Cleanup(func() {
		desktopHandoff.Delete(key)
		desktopHandoffAt.Delete(key)
		desktopHandoffRun.Delete(key)
		desktopAttention.Delete(key)
		desktopAttentionRun.Delete(key)
	})

	noteDesktopHandoff(tenant, user, instance, "run-old")
	noteDesktopReplyHandoff(tenant, user, instance, "缺少用户扫描二维码登录小红书，笔记尚未发布。", "run-new")
	if !desktopHandoffBelongsTo(tenant, user, instance, "run-new") {
		t.Fatal("the reply handoff did not set its own flag")
	}
}
