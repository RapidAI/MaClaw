package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/notification"
	_ "modernc.org/sqlite"
)

func newNotificationHandlerTestService(t *testing.T) (*NotificationHandler, *notification.Service, *notification.Store) {
	t.Helper()

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store := notification.NewStore(db)
	if err := store.InitSchema(context.Background()); err != nil {
		t.Fatalf("init notification schema: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS machines (
		id TEXT PRIMARY KEY,
		user_id TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'online'
	)`); err != nil {
		t.Fatalf("create machines table: %v", err)
	}

	svc := notification.NewService(store, nil, nil)
	return NewNotificationHandler(svc), svc, store
}

func TestHandleDeleteNotificationRejectsPublishedAndDeletesRevoked(t *testing.T) {
	handler, svc, store := newNotificationHandlerTestService(t)
	ctx := context.Background()

	item, err := svc.CreateNotification(ctx, notification.CreateRequest{
		Title:        "HTTP delete notification",
		Content:      "Published notifications must be revoked before physical delete.",
		Category:     notification.CategorySystemAnnouncement,
		Priority:     notification.PriorityNormal,
		AudienceType: notification.AudienceAll,
		CreatedBy:    "admin-http-delete-test",
	})
	if err != nil {
		t.Fatalf("CreateNotification: %v", err)
	}
	if err := svc.PublishNotification(ctx, item.ID); err != nil {
		t.Fatalf("PublishNotification: %v", err)
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/admin/notifications/"+item.ID, nil)
	req.SetPathValue("id", item.ID)
	rec := httptest.NewRecorder()
	handler.HandleDeleteNotification(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected published delete HTTP 400, got %d body=%s", rec.Code, rec.Body.String())
	}

	if err := svc.RevokeNotification(ctx, item.ID); err != nil {
		t.Fatalf("RevokeNotification: %v", err)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/admin/notifications/"+item.ID, nil)
	req.SetPathValue("id", item.ID)
	rec = httptest.NewRecorder()
	handler.HandleDeleteNotification(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected revoked delete HTTP 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	deleted, err := store.GetByID(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetByID after delete: %v", err)
	}
	if deleted != nil {
		t.Fatalf("expected notification to be deleted, got status=%s", deleted.Status)
	}
}

// HandlePinned is the endpoint the GUI banner polls. Its payload shape
// {"ok","items"} is parsed by guiapp's pinnedHubResponse — the contract test
// pins the shape, the permanent-first order, and the card fields.
func TestHandlePinnedReturnsPermanentFirstThenLatestPins(t *testing.T) {
	handler, svc, _ := newNotificationHandlerTestService(t)
	ctx := context.Background()

	seed := []notification.CreateRequest{
		{Title: "plain notice", Content: "c", Category: notification.CategoryCustom, AudienceType: notification.AudienceAll},
		{Title: "pin-old", Content: "c", Category: notification.CategorySystemAnnouncement, AudienceType: notification.AudienceAll, Pinned: true, LinkURL: "https://example.com/old"},
		{Title: "pin-new", Content: "c", Category: notification.CategorySystemAnnouncement, AudienceType: notification.AudienceAll, Pinned: true, ButtonText: "立即使用"},
		{Title: "permanent", Content: "c", Category: notification.CategoryFeatureUpdate, AudienceType: notification.AudienceAll, PinnedForever: true, LinkURL: "https://example.com/launch"},
	}
	created := make([]*notification.Notification, 0, len(seed))
	for _, req := range seed {
		n, err := svc.CreateNotification(ctx, req)
		if err != nil {
			t.Fatalf("CreateNotification %q: %v", req.Title, err)
		}
		if err := svc.PublishNotification(ctx, n.ID); err != nil {
			t.Fatalf("PublishNotification %q: %v", req.Title, err)
		}
		created = append(created, n)
	}

	// Machine auth missing → the handler must refuse.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/notifications/pinned", nil)
	rec := httptest.NewRecorder()
	handler.HandlePinned(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing machine auth: expected 401, got %d", rec.Code)
	}

	// Inject the machine identity the middleware would set.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/notifications/pinned", nil)
	req = req.WithContext(context.WithValue(req.Context(), machineIDContextKey{}, "machine-001"))
	rec = httptest.NewRecorder()
	handler.HandlePinned(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Ok    bool                              `json:"ok"`
		Items []notification.ClientNotification `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v body=%s", err, rec.Body.String())
	}
	if !resp.Ok {
		t.Fatal("response ok=false")
	}
	if len(resp.Items) != 3 {
		t.Fatalf("expected 3 pinned rows (plain excluded), got %d: %+v", len(resp.Items), resp.Items)
	}
	if resp.Items[0].Title != "permanent" || !resp.Items[0].PinnedForever {
		t.Fatalf("permanent pin must be first, got %+v", resp.Items[0])
	}
	if resp.Items[1].Title != "pin-new" {
		t.Fatalf("newest regular pin second, got %+v", resp.Items[1])
	}
	if resp.Items[1].ButtonText != "立即使用" {
		t.Fatalf("button text lost: %+v", resp.Items[1])
	}
	if resp.Items[2].Title != "pin-old" || resp.Items[2].LinkURL != "https://example.com/old" {
		t.Fatalf("oldest pin last with its link, got %+v", resp.Items[2])
	}
}

// The admin form posts display_repeat and display_cycle on the create body.
// The HTTP DTO is not notification.CreateRequest, so a field missing here is
// dropped before the service can store it and every pin becomes once/forever.
func TestHandleCreateNotificationKeepsBannerSchedule(t *testing.T) {
	handler, _, store := newNotificationHandlerTestService(t)
	ctx := context.Background()

	post := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/notifications", strings.NewReader(body))
		rec := httptest.NewRecorder()
		handler.HandleCreateNotification(rec, req)
		return rec
	}

	rec := post(`{
		"title": "weekly many",
		"content": "c",
		"category": "system_announcement",
		"audience_type": "all",
		"pinned": true,
		"display_repeat": "MANY",
		"display_cycle": "WEEK",
		"display_limit": 4
	}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create many/week: expected 201, got %d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		Notification notification.Notification `json:"notification"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create: %v body=%s", err, rec.Body.String())
	}
	if created.Notification.DisplayRepeat != notification.DisplayMany || created.Notification.DisplayCycle != notification.DisplayWeek || created.Notification.DisplayLimit != 4 {
		t.Fatalf("response schedule = %q/%q/%d", created.Notification.DisplayRepeat, created.Notification.DisplayCycle, created.Notification.DisplayLimit)
	}
	stored, err := store.GetByID(ctx, created.Notification.ID)
	if err != nil || stored == nil {
		t.Fatalf("stored notification: %v %+v", err, stored)
	}
	if stored.DisplayRepeat != notification.DisplayMany || stored.DisplayCycle != notification.DisplayWeek || stored.DisplayLimit != 4 {
		t.Fatalf("stored schedule = %q/%q/%d", stored.DisplayRepeat, stored.DisplayCycle, stored.DisplayLimit)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/notifications/pinned", nil)
	req = req.WithContext(context.WithValue(req.Context(), machineIDContextKey{}, "machine-001"))
	pinned := httptest.NewRecorder()
	handler.HandlePinned(pinned, req)
	if pinned.Code != http.StatusOK {
		t.Fatalf("pinned: expected 200, got %d body=%s", pinned.Code, pinned.Body.String())
	}
	var listed struct {
		Items []notification.ClientNotification `json:"items"`
	}
	if err := json.Unmarshal(pinned.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode pinned: %v", err)
	}
	if len(listed.Items) != 1 || listed.Items[0].DisplayRepeat != notification.DisplayMany || listed.Items[0].DisplayCycle != notification.DisplayWeek || listed.Items[0].DisplayLimit != 4 {
		t.Fatalf("client schedule = %+v", listed.Items)
	}

	rec = post(`{
		"title": "default once",
		"content": "c",
		"category": "system_announcement",
		"audience_type": "all",
		"pinned": true
	}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create default: expected 201, got %d body=%s", rec.Code, rec.Body.String())
	}
	created = struct {
		Notification notification.Notification `json:"notification"`
	}{}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode default: %v", err)
	}
	if created.Notification.DisplayRepeat != notification.DisplayOnce || created.Notification.DisplayCycle != "" || created.Notification.DisplayLimit != 1 {
		t.Fatalf("default schedule = %q/%q/%d, want once and forever", created.Notification.DisplayRepeat, created.Notification.DisplayCycle, created.Notification.DisplayLimit)
	}

	rec = post(`{
		"title": "bad repeat",
		"content": "c",
		"category": "system_announcement",
		"audience_type": "all",
		"pinned": true,
		"display_repeat": "hourly"
	}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid repeat: expected 400, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleExecuteActionEndToEnd(t *testing.T) {
	handler, svc, _ := newNotificationHandlerTestService(t)
	ctx := context.Background()

	var invoked int
	svc.RegisterActionHandler("http_action_test", func(_ context.Context, req notification.ActionExecutionRequest) (notification.ActionOutcome, error) {
		invoked++
		return notification.ActionOutcome{
			ResultMessage: "已处理-" + req.Action.ID,
		}, nil
	})

	n, err := svc.CreateNotification(ctx, notification.CreateRequest{
		Title:        "HTTP Action Notice",
		Content:      "Please confirm.",
		Category:     notification.CategoryCustom,
		Priority:     notification.PriorityImportant,
		AudienceType: notification.AudienceAll,
		Source:       "http_action_test",
		SourceID:     "src-1",
		Actions: []notification.NotificationAction{
			{ID: "confirm", Label: "确认", Style: notification.ActionStylePrimary},
			{ID: "cancel", Label: "取消", Style: notification.ActionStyleSecondary},
		},
	})
	if err != nil {
		t.Fatalf("CreateNotification: %v", err)
	}
	if err := svc.PublishNotification(ctx, n.ID); err != nil {
		t.Fatalf("PublishNotification: %v", err)
	}

	// Execute valid action.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/"+n.ID+"/actions/confirm", strings.NewReader(`{"params":{"reason":"ok"}}`))
	req.SetPathValue("id", n.ID)
	req.SetPathValue("action_id", "confirm")
	req = req.WithContext(context.WithValue(req.Context(), machineIDContextKey{}, "machine-001"))
	req = req.WithContext(context.WithValue(req.Context(), machineUserIDContextKey{}, "user-001"))
	rec := httptest.NewRecorder()
	handler.HandleExecuteAction(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("HandleExecuteAction: expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Ok          bool                                  `json:"ok"`
		ActionState *notification.NotificationActionState `json:"action_state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode action response: %v", err)
	}
	if !resp.Ok || resp.ActionState == nil || resp.ActionState.ActionID != "confirm" || resp.ActionState.ResultMessage != "已处理-confirm" {
		t.Fatalf("unexpected action response: %+v", resp)
	}
	if invoked != 1 {
		t.Fatalf("invoked = %d, want 1", invoked)
	}

	// Unknown action returns 400.
	reqBad := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/"+n.ID+"/actions/unknown", nil)
	reqBad.SetPathValue("id", n.ID)
	reqBad.SetPathValue("action_id", "unknown")
	reqBad = reqBad.WithContext(context.WithValue(reqBad.Context(), machineIDContextKey{}, "machine-001"))
	reqBad = reqBad.WithContext(context.WithValue(reqBad.Context(), machineUserIDContextKey{}, "user-001"))
	recBad := httptest.NewRecorder()
	handler.HandleExecuteAction(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("unknown action: expected 400, got %d body=%s", recBad.Code, recBad.Body.String())
	}
}

func TestHandleUnreadAndPinnedETagNotModified(t *testing.T) {
	handler, svc, _ := newNotificationHandlerTestService(t)
	ctx := context.Background()

	n, err := svc.CreateNotification(ctx, notification.CreateRequest{
		Title:        "ETag test notice",
		Content:      "body",
		Category:     notification.CategorySystemAnnouncement,
		AudienceType: notification.AudienceAll,
		Pinned:       true,
	})
	if err != nil {
		t.Fatalf("CreateNotification: %v", err)
	}
	if err := svc.PublishNotification(ctx, n.ID); err != nil {
		t.Fatalf("PublishNotification: %v", err)
	}

	// Unread first fetch -> 200 with ETag.
	req1 := httptest.NewRequest(http.MethodGet, "/api/v1/notifications/unread", nil)
	req1 = req1.WithContext(context.WithValue(req1.Context(), machineIDContextKey{}, "machine-etag"))
	rec1 := httptest.NewRecorder()
	handler.HandleUnread(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("unread first: expected 200, got %d", rec1.Code)
	}
	etag := rec1.Header().Get("ETag")
	if etag == "" {
		t.Fatal("unread first: missing ETag header")
	}

	// Unread second fetch with If-None-Match -> 304.
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/notifications/unread", nil)
	req2.Header.Set("If-None-Match", etag)
	req2 = req2.WithContext(context.WithValue(req2.Context(), machineIDContextKey{}, "machine-etag"))
	rec2 := httptest.NewRecorder()
	handler.HandleUnread(rec2, req2)
	if rec2.Code != http.StatusNotModified {
		t.Fatalf("unread conditional: expected 304, got %d", rec2.Code)
	}

	// Pinned first fetch -> 200 with ETag, second fetch -> 304.
	preq1 := httptest.NewRequest(http.MethodGet, "/api/v1/notifications/pinned", nil)
	preq1 = preq1.WithContext(context.WithValue(preq1.Context(), machineIDContextKey{}, "machine-etag"))
	prec1 := httptest.NewRecorder()
	handler.HandlePinned(prec1, preq1)
	if prec1.Code != http.StatusOK {
		t.Fatalf("pinned first: expected 200, got %d", prec1.Code)
	}
	petag := prec1.Header().Get("ETag")
	if petag == "" {
		t.Fatal("pinned first: missing ETag header")
	}
	preq2 := httptest.NewRequest(http.MethodGet, "/api/v1/notifications/pinned", nil)
	preq2.Header.Set("If-None-Match", petag)
	preq2 = preq2.WithContext(context.WithValue(preq2.Context(), machineIDContextKey{}, "machine-etag"))
	prec2 := httptest.NewRecorder()
	handler.HandlePinned(prec2, preq2)
	if prec2.Code != http.StatusNotModified {
		t.Fatalf("pinned conditional: expected 304, got %d", prec2.Code)
	}
}

func TestHandleExecuteActionForbiddenForUnauthorizedMachine(t *testing.T) {
	handler, svc, _ := newNotificationHandlerTestService(t)
	ctx := context.Background()

	n, err := svc.CreateNotification(ctx, notification.CreateRequest{
		Title:        "Private Notice",
		Content:      "Only for user-alice",
		Category:     notification.CategoryCustom,
		AudienceType: notification.AudienceUser,
		AudienceIDs:  []string{"user-alice"},
		Actions:      []notification.NotificationAction{{ID: "confirm", Label: "确认", Style: notification.ActionStylePrimary}},
	})
	if err != nil {
		t.Fatalf("CreateNotification: %v", err)
	}
	if err := svc.PublishNotification(ctx, n.ID); err != nil {
		t.Fatalf("PublishNotification: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/"+n.ID+"/actions/confirm", nil)
	req.SetPathValue("id", n.ID)
	req.SetPathValue("action_id", "confirm")
	req = req.WithContext(context.WithValue(req.Context(), machineIDContextKey{}, "machine-bob"))
	rec := httptest.NewRecorder()
	handler.HandleExecuteAction(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unauthorized machine: expected 403, got %d body=%s", rec.Code, rec.Body.String())
	}
}

