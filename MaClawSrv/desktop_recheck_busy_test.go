package main

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

func TestDesktopBusyConditionClearedFollowsTheDesktopState(t *testing.T) {
	const tenant, owner, instance = "tenant_busy_test", "user_busy_test", "inst_busy_test"
	meta := map[string]string{
		"hub_user_id":         owner,
		"hub_tenant_id":       tenant,
		desktopBotMetadataKey: "bot_1",
	}
	desktopUser, desktopTenant := rememberDesktopOwner(instance, meta, "service-account", "service-tenant")
	if desktopUser == "" || desktopTenant != tenant {
		t.Fatalf("rememberDesktopOwner = (%q,%q), want the bot's bound desktop account", desktopUser, desktopTenant)
	}
	botKey := desktopRunKey(desktopTenant, desktopUser)
	oldCtl := desktopRemoteCtl
	t.Cleanup(func() {
		desktopRemoteCtl = oldCtl
		desktopUserByInstance.Delete(instance)
		desktopPrincipalByInstance.Delete(instance)
		desktopNoDesktopByInstance.Delete(instance)
		desktopDeviceByInstance.Delete(instance)
		desktopOrientationByInstance.Delete(instance)
		desktopPersonInstance.Delete(botKey)
		desktopRunsMu.Lock()
		delete(desktopHolds, botKey)
		desktopRunsMu.Unlock()
	})
	desktopPersonInstance.Delete(botKey)
	desktopRunsMu.Lock()
	delete(desktopHolds, botKey)
	desktopRunsMu.Unlock()

	c := agentservice.Commitment{
		TenantID:  "service-tenant",
		UserID:    "service-account",
		SessionID: "sess_busy",
	}
	payload := desktopRecheckPayload{TenantID: c.TenantID, UserID: c.UserID, InstanceID: instance}
	var ctlResult map[string]any
	var gotTenant, gotUser string
	desktopRemoteCtl = func(_ context.Context, tenantID, userID, _ string, _ map[string]any) (map[string]any, error) {
		gotTenant, gotUser = tenantID, userID
		return ctlResult, nil
	}

	cases := []struct {
		name  string
		state map[string]any
		hold  bool
		want  bool
	}{
		{name: "lease bot is free", state: map[string]any{"lease": "bot"}, want: true},
		{name: "lease human is busy", state: map[string]any{"lease": "human"}, want: false},
		{name: "yield is busy", state: map[string]any{"yield": true}, want: false},
		{name: "takeover is busy", state: map[string]any{"takeover": true}, want: false},
		{name: "ownership pin is busy", state: map[string]any{"lease": "bot"}, hold: true, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctlResult = tc.state
			gotTenant, gotUser = "", ""
			desktopPersonInstance.Delete(botKey)
			desktopRunsMu.Lock()
			delete(desktopHolds, botKey)
			desktopRunsMu.Unlock()
			if tc.hold {
				noteDesktopHold(desktopTenant, desktopUser, instance)
			}
			got := desktopBusyConditionCleared(context.Background(), c, payload)
			if got != tc.want {
				t.Fatalf("desktopBusyConditionCleared = %v, want %v", got, tc.want)
			}
			// A held ownership pin short-circuits before the supervisor
			// call; every state read must still use the bound bot account.
			if !tc.hold && (gotTenant != tenant || gotUser != desktopUser) {
				t.Fatalf("desktop ctl scope = (%q,%q), want (%q,%q)", gotTenant, gotUser, tenant, desktopUser)
			}
		})
	}
}

func TestDesktopBusyConditionClearedFallsBackToTheCommitmentScope(t *testing.T) {
	const tenant, user, instance = "tenant_busy_fallback", "user_busy_fallback", "inst_busy_fallback"
	key := desktopRunKey(tenant, user)
	oldCtl := desktopRemoteCtl
	t.Cleanup(func() {
		desktopRemoteCtl = oldCtl
		desktopUserByInstance.Delete(instance)
		desktopPersonInstance.Delete(key)
		desktopRunsMu.Lock()
		delete(desktopHolds, key)
		desktopRunsMu.Unlock()
	})
	desktopUserByInstance.Delete(instance)
	desktopPersonInstance.Delete(key)
	desktopRemoteCtl = func(_ context.Context, _, _ string, _ string, _ map[string]any) (map[string]any, error) {
		return map[string]any{"lease": "bot"}, nil
	}
	c := agentservice.Commitment{
		TenantID:  tenant,
		UserID:    user,
		SessionID: "sess_busy_fallback",
	}
	payload := desktopRecheckPayload{InstanceID: instance}
	if !desktopBusyConditionCleared(context.Background(), c, payload) {
		t.Fatal("without a binding or a hold the desktop must count as free")
	}
	noteDesktopHold(tenant, user, instance)
	if desktopBusyConditionCleared(context.Background(), c, payload) {
		t.Fatal("an ownership pin must keep the condition busy even when the supervisor reports the bot lease")
	}
}
