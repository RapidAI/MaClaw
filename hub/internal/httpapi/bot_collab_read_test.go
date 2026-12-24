package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/notification"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func TestBotCollabNotificationsReadThreadScoped(t *testing.T) {
	mem := &botSettingsMem{}
	mem.value = `{"bots":[` +
		`{"id":"bot_a1","name":"AliceBot","owner_user_id":"alice","instance_id":"inst_a1","created_at":"2026-01-01T00:00:00Z"},` +
		`{"id":"bot_b1","name":"BobBot","owner_user_id":"bob","instance_id":"inst_b1","created_at":"2026-01-02T00:00:00Z"},` +
		`{"id":"bot_b2","name":"OtherBot","owner_user_id":"bob","instance_id":"inst_b2","created_at":"2026-01-03T00:00:00Z"}]` + `}`
	svc := botmgmt.NewService(mem)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1", "bot_b2"}); err != nil {
		t.Fatal(err)
	}
	first, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "给一号", "c-1")
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b2", "给二号", "c-2")
	if err != nil {
		t.Fatal(err)
	}
	notifSvc := newCompanionGroupNotificationService(t)
	notifier := &botCollabNotifier{svc: notifSvc}
	if notifier.notifyMessage(ctx, first) == "" || notifier.notifyMessage(ctx, second) == "" {
		t.Fatal("collaboration message notifications were not raised")
	}
	botCollabNotifierState.Lock()
	prevNotifier := botCollabNotifierState.value
	botCollabNotifierState.value = notifier
	botCollabNotifierState.Unlock()
	defer func() {
		botCollabNotifierState.Lock()
		botCollabNotifierState.value = prevNotifier
		botCollabNotifierState.Unlock()
	}()
	authn := fakeVEMachineAuth{token: "machine-token", principals: map[string]*auth.MachinePrincipal{
		"machine-bob": {TenantID: "tenant-a", UserID: "bob", MachineID: "machine-bob"},
	}}
	handler := BotCollabHandler(svc, authn, nil)
	do := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bot-collab/notifications/read", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer machine-token")
		req.Header.Set("X-Machine-ID", "machine-bob")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	if rec := do(`{"invite_id":"` + inv.ID + `","bot_id":"bot_b1"}`); rec.Code != http.StatusOK {
		t.Fatalf("read one thread status=%d body=%s", rec.Code, rec.Body.String())
	}
	ov, err := svc.ListCollabs(ctx, "tenant-a", "bob")
	if err != nil || ov.UnseenMessages != 1 {
		t.Fatalf("unseen after one thread = %d %v", ov.UnseenMessages, err)
	}
	// Reading one thread settles only that message's Hub bell row.
	settled, err := notifSvc.FindBySource(ctx, notification.SourceBotCollabMessage, first.ID+":bob")
	if err != nil || settled == nil || settled.Status != notification.StatusRevoked {
		t.Fatalf("thread one notification = %+v %v", settled, err)
	}
	other, err := notifSvc.FindBySource(ctx, notification.SourceBotCollabMessage, second.ID+":bob")
	if err != nil || other == nil || other.Status != notification.StatusPublished {
		t.Fatalf("other thread notification = %+v %v", other, err)
	}
	if rec := do(`{"invite_id":"` + inv.ID + `"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("partial thread read status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := do(`{"invite_id":"` + inv.ID + `","bot_id":"bot_a1"}`); rec.Code == http.StatusOK {
		t.Fatalf("unshared bot read accepted: %s", rec.Body.String())
	}
	if rec := do(`{}`); rec.Code != http.StatusOK {
		t.Fatalf("global read status=%d body=%s", rec.Code, rec.Body.String())
	}
	after, _ := svc.ListCollabs(ctx, "tenant-a", "bob")
	if after.UnseenMessages != 0 {
		t.Fatalf("unseen after global read = %d", after.UnseenMessages)
	}
	other, err = notifSvc.FindBySource(ctx, notification.SourceBotCollabMessage, second.ID+":bob")
	if err != nil || other == nil || other.Status != notification.StatusRevoked {
		t.Fatalf("remaining notification after global read = %+v %v", other, err)
	}
}

func TestBotCollabDeleteSettlesMessageNotifications(t *testing.T) {
	mem := &botSettingsMem{}
	mem.value = `{"bots":[` +
		`{"id":"bot_a1","name":"AliceBot","owner_user_id":"alice","instance_id":"inst_a1","created_at":"2026-01-01T00:00:00Z"},` +
		`{"id":"bot_b1","name":"BobBot","owner_user_id":"bob","instance_id":"inst_b1","created_at":"2026-01-02T00:00:00Z"}]}`
	svc := botmgmt.NewService(mem)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"})
	if err != nil {
		t.Fatal(err)
	}
	labels := botCollabResultLabels(ctx, svc, "tenant-a", accepted)
	if len(labels) != 1 || labels[0] != "BobBot#bob@example.com" {
		t.Fatalf("result labels = %+v", labels)
	}
	first, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "删除前消息", "c-1")
	if err != nil {
		t.Fatal(err)
	}
	notifSvc := newCompanionGroupNotificationService(t)
	notifier := &botCollabNotifier{svc: notifSvc}
	notifier.notifyResult(ctx, accepted, labels...)
	if row, err := notifSvc.FindBySource(ctx, notification.SourceBotCollabResult, inv.ID+":alice:accepted"); err != nil || row == nil || row.Status != notification.StatusPublished {
		t.Fatalf("result notification was not raised: %+v %v", row, err)
	}
	if id := notifier.notifyMessage(ctx, first); id == "" {
		t.Fatal("message notification was not raised")
	}
	botCollabNotifierState.Lock()
	prevNotifier := botCollabNotifierState.value
	botCollabNotifierState.value = notifier
	botCollabNotifierState.Unlock()
	defer func() {
		botCollabNotifierState.Lock()
		botCollabNotifierState.value = prevNotifier
		botCollabNotifierState.Unlock()
	}()
	authn := fakeVEMachineAuth{token: "machine-token", principals: map[string]*auth.MachinePrincipal{
		"machine-bob": {TenantID: "tenant-a", UserID: "bob", MachineID: "machine-bob"},
	}}
	handler := BotCollabHandler(svc, authn, nil)
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/bot-collab/invites/"+inv.ID, nil)
	req.Header.Set("Authorization", "Bearer machine-token")
	req.Header.Set("X-Machine-ID", "machine-bob")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", rec.Code, rec.Body.String())
	}
	settled, err := notifSvc.FindBySource(ctx, notification.SourceBotCollabMessage, first.ID+":bob")
	if err != nil || settled == nil || settled.Status != notification.StatusRevoked {
		t.Fatalf("deleted collaboration notification = %+v %v", settled, err)
	}
	if gone, err := notifSvc.FindBySource(ctx, notification.SourceBotCollabResult, inv.ID+":alice:accepted"); err != nil || gone != nil {
		t.Fatalf("deleted collaboration result notification = %+v %v", gone, err)
	}
}

func TestBotCollabReacceptSettlesRemovedThreadNotifications(t *testing.T) {
	mem := &botSettingsMem{}
	mem.value = `{"bots":[` +
		`{"id":"bot_a1","name":"AliceBot","owner_user_id":"alice","instance_id":"inst_a1","created_at":"2026-01-01T00:00:00Z"},` +
		`{"id":"bot_b1","name":"BobBot","owner_user_id":"bob","instance_id":"inst_b1","created_at":"2026-01-02T00:00:00Z"},` +
		`{"id":"bot_b2","name":"OtherBot","owner_user_id":"bob","instance_id":"inst_b2","created_at":"2026-01-03T00:00:00Z"}]}`
	svc := botmgmt.NewService(mem)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1", "bot_b2"}); err != nil {
		t.Fatal(err)
	}
	first, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "给一号", "c-1")
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b2", "给二号", "c-2")
	if err != nil {
		t.Fatal(err)
	}
	notifSvc := newCompanionGroupNotificationService(t)
	notifier := &botCollabNotifier{svc: notifSvc}
	if notifier.notifyMessage(ctx, first) == "" || notifier.notifyMessage(ctx, second) == "" {
		t.Fatal("message notifications were not raised")
	}
	botCollabNotifierState.Lock()
	prevNotifier := botCollabNotifierState.value
	botCollabNotifierState.value = notifier
	botCollabNotifierState.Unlock()
	defer func() {
		botCollabNotifierState.Lock()
		botCollabNotifierState.value = prevNotifier
		botCollabNotifierState.Unlock()
	}()
	authn := fakeVEMachineAuth{token: "machine-token", principals: map[string]*auth.MachinePrincipal{
		"machine-bob": {TenantID: "tenant-a", UserID: "bob", MachineID: "machine-bob"},
	}}
	handler := BotCollabHandler(svc, authn, nil)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bot-collab/invites/"+inv.ID+"/respond", strings.NewReader(`{"action":"accept","bot_ids":["bot_b2"]}`))
	req.Header.Set("Authorization", "Bearer machine-token")
	req.Header.Set("X-Machine-ID", "machine-bob")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("re-accept status=%d body=%s", rec.Code, rec.Body.String())
	}
	removed, err := notifSvc.FindBySource(ctx, notification.SourceBotCollabMessage, first.ID+":bob")
	if err != nil || removed == nil || removed.Status != notification.StatusRevoked {
		t.Fatalf("removed thread notification = %+v %v", removed, err)
	}
	kept, err := notifSvc.FindBySource(ctx, notification.SourceBotCollabMessage, second.ID+":bob")
	if err != nil || kept == nil || kept.Status != notification.StatusPublished {
		t.Fatalf("kept thread notification = %+v %v", kept, err)
	}
	result, err := notifSvc.FindBySource(ctx, notification.SourceBotCollabResult, inv.ID+":alice:accepted")
	if err != nil || result == nil {
		t.Fatalf("result notice missing: %+v %v", result, err)
	}
	if !strings.Contains(result.Content, "OtherBot#bob@example.com") || strings.Contains(result.Content, "bot_b2") {
		t.Fatalf("result notice labels = %q", result.Content)
	}
}

func TestBotCollabReinviteClearsReplacedResultNotification(t *testing.T) {
	mem := &botSettingsMem{}
	mem.value = `{"bots":[` +
		`{"id":"bot_a1","name":"AliceBot","owner_user_id":"alice","instance_id":"inst_a1","created_at":"2026-01-01T00:00:00Z"},` +
		`{"id":"bot_b1","name":"BobBot","owner_user_id":"bob","instance_id":"inst_b1","created_at":"2026-01-02T00:00:00Z"}]}`
	svc := botmgmt.NewService(mem)
	ctx := context.Background()
	identity, cleanup := newBindHandlerIdentity(t)
	defer cleanup()
	now := time.Now().UTC()
	if err := identity.UsersRepo().Create(ctx, &store.User{
		ID: "bob", TenantID: "tenant-a", Email: "bob@example.com", SN: "SN-bob",
		Status: "active", EnrollmentStatus: "approved", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed bob: %v", err)
	}
	notifSvc := newCompanionGroupNotificationService(t)
	notifier := &botCollabNotifier{svc: notifSvc}
	botCollabNotifierState.Lock()
	prevNotifier := botCollabNotifierState.value
	botCollabNotifierState.value = notifier
	botCollabNotifierState.Unlock()
	defer func() {
		botCollabNotifierState.Lock()
		botCollabNotifierState.value = prevNotifier
		botCollabNotifierState.Unlock()
	}()
	authn := fakeVEMachineAuth{token: "machine-token", principals: map[string]*auth.MachinePrincipal{
		"machine-alice": {TenantID: "tenant-a", UserID: "alice", MachineID: "machine-alice"},
		"machine-bob":   {TenantID: "tenant-a", UserID: "bob", MachineID: "machine-bob"},
	}}
	handler := BotCollabHandler(svc, authn, identity)
	do := func(method, path, machineID, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer machine-token")
		req.Header.Set("X-Machine-ID", machineID)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	createInvite := func() botmgmt.CollabInvite {
		rec := do(http.MethodPost, "/api/v1/bot-collab/invites", "machine-alice", `{"contact":"bob@example.com"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("create invite status=%d body=%s", rec.Code, rec.Body.String())
		}
		var payload struct {
			Invite botmgmt.CollabInvite `json:"invite"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode invite: %v", err)
		}
		return payload.Invite
	}
	first := createInvite()
	if rec := do(http.MethodPost, "/api/v1/bot-collab/invites/"+first.ID+"/respond", "machine-bob", `{"action":"reject"}`); rec.Code != http.StatusOK {
		t.Fatalf("reject status=%d body=%s", rec.Code, rec.Body.String())
	}
	result, err := notifSvc.FindBySource(ctx, notification.SourceBotCollabResult, first.ID+":alice:rejected")
	if err != nil || result == nil || result.Status != notification.StatusPublished {
		t.Fatalf("rejected result notice = %+v %v", result, err)
	}
	second := createInvite()
	if second.ID == "" || second.ID == first.ID || second.Status != botmgmt.CollabPending {
		t.Fatalf("reinvite = %+v", second)
	}
	if gone, err := notifSvc.FindBySource(ctx, notification.SourceBotCollabResult, first.ID+":alice:rejected"); err != nil || gone != nil {
		t.Fatalf("replaced result notice = %+v %v", gone, err)
	}
	inviteNotice, err := notifSvc.FindBySource(ctx, notification.SourceBotCollabInvite, second.ID+":bob")
	if err != nil || inviteNotice == nil || inviteNotice.Status != notification.StatusPublished {
		t.Fatalf("new invite notice = %+v %v", inviteNotice, err)
	}
}
