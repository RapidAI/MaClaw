package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

type recordingRawBroadcaster struct {
	sender         *recordingMachineSender
	allRawCalls    [][]byte
	targetRawCalls []struct {
		machineIDs []string
		raw        []byte
	}
}

func (r *recordingRawBroadcaster) SendToMachine(machineID string, msg any) error {
	return r.sender.SendToMachine(machineID, msg)
}

func (r *recordingRawBroadcaster) BroadcastOnlineRaw(machineIDs []string, rawJSON []byte) int {
	r.targetRawCalls = append(r.targetRawCalls, struct {
		machineIDs []string
		raw        []byte
	}{
		machineIDs: append([]string{}, machineIDs...),
		raw:        append([]byte{}, rawJSON...),
	})
	return len(machineIDs)
}

func (r *recordingRawBroadcaster) BroadcastAllOnlineRaw(rawJSON []byte) int {
	r.allRawCalls = append(r.allRawCalls, append([]byte{}, rawJSON...))
	return 1
}

func newActionTestEnv(t *testing.T) (*Service, *Store, *recordingMachineSender, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	store := NewStore(db)
	if err := store.InitSchema(context.Background()); err != nil {
		t.Fatalf("InitSchema: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS machines (
		id TEXT PRIMARY KEY,
		user_id TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'online'
	)`); err != nil {
		t.Fatalf("create machines table: %v", err)
	}
	for _, row := range []struct {
		id     string
		userID string
	}{
		{"m-alice-1", "u-alice"},
		{"m-alice-2", "u-alice"},
		{"m-bob-1", "u-bob"},
	} {
		if _, err := db.Exec(`INSERT INTO machines (id, user_id, status) VALUES (?, ?, 'online')`, row.id, row.userID); err != nil {
			t.Fatalf("insert machine %s: %v", row.id, err)
		}
	}

	sender := &recordingMachineSender{}
	pusher := NewPusher(sender, staticOnlineMachines{ids: []string{"m-alice-1", "m-alice-2", "m-bob-1"}})
	svc := NewService(store, pusher, nil)
	return svc, store, sender, db
}

func decodeSentPushPayload(t *testing.T, msg map[string]any) NotificationPushPayload {
	t.Helper()
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal sent msg: %v", err)
	}
	var env struct {
		Type    string                  `json:"type"`
		Payload NotificationPushPayload `json:"payload"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if env.Type != NotificationEnvelopeType {
		t.Fatalf("envelope type = %q, want %q", env.Type, NotificationEnvelopeType)
	}
	return env.Payload
}

func TestRelationalActionsExecuteIdempotencyAndCrossClientSync(t *testing.T) {
	svc, store, sender, _ := newActionTestEnv(t)
	ctx := context.Background()

	var handlerCalls int
	svc.RegisterActionHandler("approval_flow", func(_ context.Context, req ActionExecutionRequest) (ActionOutcome, error) {
		handlerCalls++
		if req.Action.ID == "approve" {
			return ActionOutcome{
				ResultMessage: "已批准部署",
			}, nil
		}
		return ActionOutcome{
			ResultMessage: "已撤回",
			Revoke:        true,
		}, nil
	})

	created, err := svc.CreateNotification(ctx, CreateRequest{
		Title:        "发布审批",
		Content:      "是否批准发布版本 2.0？",
		Category:     CategoryCustom,
		Priority:     PriorityImportant,
		AudienceType: AudienceUser,
		AudienceIDs:  []string{"u-alice"},
		Source:       "approval_flow",
		SourceID:     "deploy-200",
		Actions: []NotificationAction{
			{ID: "approve", Label: "批准", Style: ActionStylePrimary, Kind: ActionKindCallback},
			{ID: "reject", Label: "拒绝", Style: ActionStyleDanger, Kind: ActionKindCallback, ConfirmText: "确认拒绝本次发布？"},
		},
	})
	if err != nil {
		t.Fatalf("CreateNotification: %v", err)
	}
	if err := svc.PublishNotification(ctx, created.ID); err != nil {
		t.Fatalf("PublishNotification: %v", err)
	}

	// Verify relational actions load on GetUnreadForMachine.
	unread, err := svc.GetUnreadForMachine(ctx, "m-alice-1", 10)
	if err != nil {
		t.Fatalf("GetUnreadForMachine: %v", err)
	}
	if len(unread) != 1 || len(unread[0].Actions) != 2 {
		t.Fatalf("unread actions = %+v, want 2 actions", unread)
	}
	if unread[0].Actions[1].ConfirmText != "确认拒绝本次发布？" {
		t.Fatalf("confirm text lost: %+v", unread[0].Actions[1])
	}

	// Execute action from m-alice-1.
	res, err := svc.ExecuteAction(ctx, "m-alice-1", created.ID, "approve", map[string]any{"note": "lgtm"})
	if err != nil {
		t.Fatalf("ExecuteAction: %v", err)
	}
	if handlerCalls != 1 {
		t.Fatalf("handlerCalls = %d, want 1", handlerCalls)
	}
	if res == nil || res.ActionState.ActionID != "approve" || res.ActionState.ResultMessage != "已批准部署" || res.ActionState.Status != "completed" {
		t.Fatalf("unexpected result: %+v", res)
	}

	// Peer machine m-alice-2 must receive a cross-client "update" push; Bob must not.
	if len(sender.sent["m-bob-1"]) != 0 {
		t.Fatalf("m-bob-1 should not receive alice's targeted notification or update, got %d", len(sender.sent["m-bob-1"]))
	}
	alice2Msgs := sender.sent["m-alice-2"]
	if len(alice2Msgs) < 2 {
		t.Fatalf("m-alice-2 expected publish + update messages, got %d", len(alice2Msgs))
	}
	lastPush := decodeSentPushPayload(t, alice2Msgs[len(alice2Msgs)-1])
	if lastPush.Action != "update" || lastPush.NotifID != created.ID || lastPush.ActionState == nil || lastPush.ActionState.ActionID != "approve" {
		t.Fatalf("m-alice-2 last push = %+v, want action=update with approve state", lastPush)
	}

	// Second execution is idempotent and does not invoke handler again.
	again, err := svc.ExecuteAction(ctx, "m-alice-2", created.ID, "approve", nil)
	if err != nil {
		t.Fatalf("ExecuteAction replay: %v", err)
	}
	if handlerCalls != 1 {
		t.Fatalf("handlerCalls after replay = %d, want 1", handlerCalls)
	}
	if again.ActionState.Status != "completed" || again.ActionState.ResultMessage != "已批准部署" {
		t.Fatalf("expected idempotent replay state, got %+v", again)
	}

	// Persisted action state is readable from SQLite relational table.
	persisted, err := store.GetActionState(ctx, created.ID, "u-alice")
	if err != nil || persisted == nil || persisted.ActionID != "approve" {
		t.Fatalf("GetActionState = %+v, err=%v", persisted, err)
	}
}

func TestMarkReadAndMarkAllReadSyncToUserPeers(t *testing.T) {
	svc, _, sender, _ := newActionTestEnv(t)
	ctx := context.Background()

	n1, err := svc.CreateNotification(ctx, CreateRequest{
		Title:        "Peer sync notice",
		Content:      "body",
		Category:     CategorySystemAnnouncement,
		AudienceType: AudienceUser,
		AudienceIDs:  []string{"u-alice"},
	})
	if err != nil {
		t.Fatalf("CreateNotification: %v", err)
	}
	if err := svc.PublishNotification(ctx, n1.ID); err != nil {
		t.Fatalf("PublishNotification: %v", err)
	}
	sender.sent = nil

	if err := svc.MarkRead(ctx, "m-alice-1", n1.ID); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}
	if len(sender.sent["m-alice-1"]) != 0 {
		t.Fatalf("origin machine m-alice-1 should not receive echoed read push")
	}
	if len(sender.sent["m-alice-2"]) != 1 {
		t.Fatalf("peer m-alice-2 expected 1 read sync push, got %d", len(sender.sent["m-alice-2"]))
	}
	readPush := decodeSentPushPayload(t, sender.sent["m-alice-2"][0])
	if readPush.Action != "read" || readPush.NotifID != n1.ID {
		t.Fatalf("read sync payload = %+v", readPush)
	}

	sender.sent = nil
	if err := svc.MarkAllRead(ctx, "m-alice-1"); err != nil {
		t.Fatalf("MarkAllRead: %v", err)
	}
	if len(sender.sent["m-alice-2"]) != 1 {
		t.Fatalf("peer m-alice-2 expected 1 read_all sync push, got %d", len(sender.sent["m-alice-2"]))
	}
	readAllPush := decodeSentPushPayload(t, sender.sent["m-alice-2"][0])
	if readAllPush.Action != "read_all" {
		t.Fatalf("read_all sync payload = %+v", readAllPush)
	}
}

func TestRevokeIsAudienceScopedAndCarriesPinnedHint(t *testing.T) {
	svc, _, sender, _ := newActionTestEnv(t)
	ctx := context.Background()

	n, err := svc.CreateNotification(ctx, CreateRequest{
		Title:        "Targeted pinned notice",
		Content:      "body",
		Category:     CategoryFeatureUpdate,
		AudienceType: AudienceUser,
		AudienceIDs:  []string{"u-alice"},
		Pinned:       true,
	})
	if err != nil {
		t.Fatalf("CreateNotification: %v", err)
	}
	if err := svc.PublishNotification(ctx, n.ID); err != nil {
		t.Fatalf("PublishNotification: %v", err)
	}
	sender.sent = nil

	if err := svc.RevokeNotification(ctx, n.ID); err != nil {
		t.Fatalf("RevokeNotification: %v", err)
	}
	if len(sender.sent["m-bob-1"]) != 0 {
		t.Fatalf("m-bob-1 should not receive revoke for alice's targeted notice")
	}
	if len(sender.sent["m-alice-1"]) != 1 || len(sender.sent["m-alice-2"]) != 1 {
		t.Fatalf("alice machines expected revoke push, got m1=%d m2=%d", len(sender.sent["m-alice-1"]), len(sender.sent["m-alice-2"]))
	}
	revokePush := decodeSentPushPayload(t, sender.sent["m-alice-1"][0])
	if revokePush.Action != "revoke" || revokePush.NotifID != n.ID || !revokePush.Pinned {
		t.Fatalf("revoke push = %+v, want pinned=true", revokePush)
	}
}

func TestPusherUsesOnlineRawBroadcasterFastPath(t *testing.T) {
	rawBroadcaster := &recordingRawBroadcaster{sender: &recordingMachineSender{}}
	pusher := NewPusher(rawBroadcaster, staticOnlineMachines{ids: []string{"m1", "m2"}})

	env, err := BuildNotificationEnvelope(NotificationPushPayload{
		Action:  "revoke",
		NotifID: "n-fast",
	})
	if err != nil {
		t.Fatalf("BuildNotificationEnvelope: %v", err)
	}
	if err := pusher.BroadcastToAll(env); err != nil {
		t.Fatalf("BroadcastToAll: %v", err)
	}
	if len(rawBroadcaster.allRawCalls) != 1 {
		t.Fatalf("allRawCalls = %d, want 1", len(rawBroadcaster.allRawCalls))
	}
	if len(rawBroadcaster.sender.sent) != 0 {
		t.Fatalf("fallback SendToMachine should not be used when OnlineRawBroadcaster is available")
	}

	if err := pusher.BroadcastToMachines([]string{"m1", "m2"}, env); err != nil {
		t.Fatalf("BroadcastToMachines: %v", err)
	}
	if len(rawBroadcaster.targetRawCalls) != 1 || len(rawBroadcaster.targetRawCalls[0].machineIDs) != 2 {
		t.Fatalf("targetRawCalls = %+v, want 1 call with 2 machines", rawBroadcaster.targetRawCalls)
	}
}

func TestGetReadStatsBatch(t *testing.T) {
	svc, store, _, _ := newActionTestEnv(t)
	ctx := context.Background()

	n1, err := svc.CreateNotification(ctx, CreateRequest{Title: "A", Content: "a", Category: CategoryCustom, AudienceType: AudienceAll})
	if err != nil {
		t.Fatal(err)
	}
	n2, err := svc.CreateNotification(ctx, CreateRequest{Title: "B", Content: "b", Category: CategoryCustom, AudienceType: AudienceAll})
	if err != nil {
		t.Fatal(err)
	}
	_ = svc.PublishNotification(ctx, n1.ID)
	_ = svc.PublishNotification(ctx, n2.ID)
	_ = svc.MarkRead(ctx, "m-alice-1", n1.ID)
	_ = svc.MarkRead(ctx, "m-bob-1", n1.ID)

	stats, err := store.GetReadStatsBatch(ctx, []*Notification{n1, n2})
	if err != nil {
		t.Fatalf("GetReadStatsBatch: %v", err)
	}
	if stats[n1.ID].ReadCount != 2 || stats[n2.ID].ReadCount != 0 {
		t.Fatalf("stats = %+v, want n1=2 n2=0", stats)
	}
}

func TestExecuteActionEnforcesAudienceAuthorization(t *testing.T) {
	svc, _, _, _ := newActionTestEnv(t)
	ctx := context.Background()

	var handlerCalls int
	svc.RegisterActionHandler("private_approval", func(_ context.Context, _ ActionExecutionRequest) (ActionOutcome, error) {
		handlerCalls++
		return ActionOutcome{ResultMessage: "approved"}, nil
	})

	n, err := svc.CreateNotification(ctx, CreateRequest{
		Title:        "Alice only",
		Content:      "Private decision",
		Category:     CategoryCustom,
		AudienceType: AudienceUser,
		AudienceIDs:  []string{"u-alice"},
		Source:       "private_approval",
		SourceID:     "priv-1",
		Actions:      []NotificationAction{{ID: "approve", Label: "Approve", Style: ActionStylePrimary}},
	})
	if err != nil {
		t.Fatalf("CreateNotification: %v", err)
	}
	if err := svc.PublishNotification(ctx, n.ID); err != nil {
		t.Fatalf("PublishNotification: %v", err)
	}

	// Bob's machine must be rejected with ErrNotificationForbidden.
	if _, err := svc.ExecuteAction(ctx, "m-bob-1", n.ID, "approve", nil); err != ErrNotificationForbidden {
		t.Fatalf("bob ExecuteAction err = %v, want ErrNotificationForbidden", err)
	}
	if handlerCalls != 0 {
		t.Fatalf("handlerCalls = %d, want 0 after unauthorized attempt", handlerCalls)
	}
}

func TestExecuteActionConcurrentCallsInvokeHandlerOnce(t *testing.T) {
	svc, _, _, _ := newActionTestEnv(t)
	ctx := context.Background()

	var (
		mu           sync.Mutex
		handlerCalls int
	)
	svc.RegisterActionHandler("race_flow", func(_ context.Context, _ ActionExecutionRequest) (ActionOutcome, error) {
		time.Sleep(15 * time.Millisecond)
		mu.Lock()
		handlerCalls++
		mu.Unlock()
		return ActionOutcome{ResultMessage: "done-once"}, nil
	})

	n, err := svc.CreateNotification(ctx, CreateRequest{
		Title:        "Concurrent approval",
		Content:      "Double click guard",
		Category:     CategoryCustom,
		AudienceType: AudienceUser,
		AudienceIDs:  []string{"u-alice"},
		Source:       "race_flow",
		SourceID:     "race-1",
		Actions:      []NotificationAction{{ID: "approve", Label: "Approve", Style: ActionStylePrimary}},
	})
	if err != nil {
		t.Fatalf("CreateNotification: %v", err)
	}
	if err := svc.PublishNotification(ctx, n.ID); err != nil {
		t.Fatalf("PublishNotification: %v", err)
	}

	const workers = 6
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		machineID := "m-alice-1"
		if i%2 == 1 {
			machineID = "m-alice-2"
		}
		go func(mid string) {
			defer wg.Done()
			res, err := svc.ExecuteAction(ctx, mid, n.ID, "approve", nil)
			if err != nil {
				errs <- err
				return
			}
			if res.ActionState.ResultMessage != "done-once" {
				errs <- fmt.Errorf("unexpected result message %q", res.ActionState.ResultMessage)
			}
		}(machineID)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent ExecuteAction error: %v", err)
	}
	if handlerCalls != 1 {
		t.Fatalf("handlerCalls = %d, want 1", handlerCalls)
	}
}

func TestExecuteActionRespectsHandlerRevokeWithoutOrphanedState(t *testing.T) {
	svc, store, sender, _ := newActionTestEnv(t)
	ctx := context.Background()

	svc.RegisterActionHandler("self_revoking_flow", func(ctx context.Context, req ActionExecutionRequest) (ActionOutcome, error) {
		_ = svc.RevokeNotification(ctx, req.Notification.ID)
		_ = svc.DeleteNotification(ctx, req.Notification.ID)
		return ActionOutcome{Status: "completed", ResultMessage: "已处理"}, nil
	})

	n, err := svc.CreateNotification(ctx, CreateRequest{
		Title:        "Self revoking invite",
		Content:      "body",
		Category:     CategoryCustom,
		AudienceType: AudienceUser,
		AudienceIDs:  []string{"u-alice"},
		Source:       "self_revoking_flow",
		SourceID:     "sr-1",
		Actions:      []NotificationAction{{ID: "accept", Label: "接受", Style: ActionStylePrimary}},
	})
	if err != nil {
		t.Fatalf("CreateNotification: %v", err)
	}
	if err := svc.PublishNotification(ctx, n.ID); err != nil {
		t.Fatalf("PublishNotification: %v", err)
	}
	sender.sent = nil

	res, err := svc.ExecuteAction(ctx, "m-alice-1", n.ID, "accept", nil)
	if err != nil {
		t.Fatalf("ExecuteAction: %v", err)
	}
	if !res.Revoked {
		t.Fatalf("expected Revoked=true when handler revokes/deletes notice, got %+v", res)
	}
	// No orphaned action_state row left behind after deletion.
	st, err := store.GetActionState(ctx, n.ID, "u-alice")
	if err != nil {
		t.Fatalf("GetActionState: %v", err)
	}
	if st != nil {
		t.Fatalf("expected no orphaned action_state row, got %+v", st)
	}
	// Peer received only the revoke push, not a trailing update push.
	for _, msg := range sender.sent["m-alice-2"] {
		p := decodeSentPushPayload(t, msg)
		if p.Action == "update" {
			t.Fatalf("unexpected trailing update push after handler revoke: %+v", p)
		}
	}
}

func TestNormalizeActionsValidatesKindTargets(t *testing.T) {
	bad := []NotificationAction{
		{ID: "a1", Label: "Open", Kind: ActionKindOpenURL},
		{ID: "a2", Label: "Open", Kind: ActionKindOpenURL, Target: "maclaw://nav/settings"},
		{ID: "a3", Label: "Nav", Kind: ActionKindNav},
		{ID: "a4", Label: "Nav", Kind: ActionKindNav, Target: "https://example.com"},
		{ID: "a5", Label: "Evt", Kind: ActionKindClientEvent},
	}
	for _, a := range bad {
		if _, err := NormalizeActions([]NotificationAction{a}); err == nil {
			t.Fatalf("expected validation error for action %+v", a)
		}
	}
	good := []NotificationAction{
		{ID: "g1", Label: "Open", Kind: ActionKindOpenURL, Target: "https://example.com/docs"},
		{ID: "g2", Label: "Evt", Kind: ActionKindClientEvent, Target: "companion:open_library"},
		{ID: "g3", Label: "OK", Kind: ActionKindCallback},
	}
	if _, err := NormalizeActions(good); err != nil {
		t.Fatalf("unexpected error for valid actions: %v", err)
	}
}

func TestUnlinkedMachineActionDoesNotPolluteOtherUsersOnBroadcast(t *testing.T) {
	svc, _, _, _ := newActionTestEnv(t)
	ctx := context.Background()

	var calls int
	svc.RegisterActionHandler("ack_broadcast", func(_ context.Context, _ ActionExecutionRequest) (ActionOutcome, error) {
		calls++
		return ActionOutcome{ResultMessage: "已收到"}, nil
	})

	n, err := svc.CreateNotification(ctx, CreateRequest{
		Title:        "All hands",
		Content:      "Please acknowledge.",
		Category:     CategorySystemAnnouncement,
		AudienceType: AudienceAll,
		Source:       "ack_broadcast",
		SourceID:     "ack-1",
		Actions:      []NotificationAction{{ID: "ack", Label: "收到", Style: ActionStylePrimary}},
	})
	if err != nil {
		t.Fatalf("CreateNotification: %v", err)
	}
	if err := svc.PublishNotification(ctx, n.ID); err != nil {
		t.Fatalf("PublishNotification: %v", err)
	}

	// Unlinked machine (no row in machines table -> userID == "") acknowledges.
	if _, err := svc.ExecuteAction(ctx, "m-unlinked-1", n.ID, "ack", nil); err != nil {
		t.Fatalf("unlinked ExecuteAction: %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}

	// Alice must NOT inherit the unlinked machine's action_state.
	aliceUnread, err := svc.GetUnreadForMachine(ctx, "m-alice-1", 10)
	if err != nil {
		t.Fatalf("GetUnreadForMachine alice: %v", err)
	}
	if len(aliceUnread) != 1 || aliceUnread[0].ActionState != nil {
		t.Fatalf("alice action_state leaked from unlinked machine: %+v", aliceUnread)
	}

	// Alice's own execution must invoke the handler (not short-circuit as already done).
	if _, err := svc.ExecuteAction(ctx, "m-alice-1", n.ID, "ack", nil); err != nil {
		t.Fatalf("alice ExecuteAction: %v", err)
	}
	if calls != 2 {
		t.Fatalf("calls after alice ack = %d, want 2", calls)
	}
}
