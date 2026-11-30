package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/notification"
	_ "modernc.org/sqlite"
)

func newHubCenterNotificationHandlerTestService(t *testing.T) (*NotificationHandlers, *notification.Service, *notification.SQLiteStore) {
	t.Helper()

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store := notification.NewSQLiteStore(db)
	if err := store.InitSchema(context.Background()); err != nil {
		t.Fatalf("init notification schema: %v", err)
	}

	svc := notification.NewService(store, nil, nil)
	return NewNotificationHandlers(svc), svc, store
}

func TestHubCenterDeleteNotificationRejectsPublishedAndDeletesRevoked(t *testing.T) {
	handler, svc, store := newHubCenterNotificationHandlerTestService(t)
	ctx := context.Background()

	item, err := svc.CreateNotification(ctx, notification.CreateRequest{
		Title:        "HubCenter delete lifecycle",
		Content:      "Published notifications must be revoked before delete.",
		Category:     notification.CategorySystemAnnouncement,
		Priority:     notification.PriorityNormal,
		AudienceType: notification.AudienceAll,
		Status:       notification.StatusPublished,
		CreatedBy:    "admin-http-delete-test",
	})
	if err != nil {
		t.Fatalf("CreateNotification: %v", err)
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/admin/notifications/"+item.ID, nil)
	req.SetPathValue("id", item.ID)
	rec := httptest.NewRecorder()
	handler.DeleteNotification(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected published delete HTTP 400, got %d body=%s", rec.Code, rec.Body.String())
	}

	if err := svc.RevokeNotification(ctx, item.ID); err != nil {
		t.Fatalf("RevokeNotification: %v", err)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/admin/notifications/"+item.ID, nil)
	req.SetPathValue("id", item.ID)
	rec = httptest.NewRecorder()
	handler.DeleteNotification(rec, req)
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

// HubCenter decodes notification.CreateRequest directly. The schedule still
// has to survive that decode, and a value the desktop cannot apply is a
// validation error rather than a 500.
func TestHubCenterCreateNotificationKeepsBannerSchedule(t *testing.T) {
	handler, _, store := newHubCenterNotificationHandlerTestService(t)
	ctx := context.Background()

	post := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/notifications", strings.NewReader(body))
		rec := httptest.NewRecorder()
		handler.CreateNotification(rec, req)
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
	if rec.Code != http.StatusOK {
		t.Fatalf("create many/week: expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		Notification notification.Notification `json:"notification"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create: %v body=%s", err, rec.Body.String())
	}
	stored, err := store.GetByID(ctx, created.Notification.ID)
	if err != nil || stored == nil {
		t.Fatalf("stored notification: %v %+v", err, stored)
	}
	if stored.DisplayRepeat != notification.DisplayMany || stored.DisplayCycle != notification.DisplayWeek || stored.DisplayLimit != 4 {
		t.Fatalf("stored schedule = %q/%q/%d", stored.DisplayRepeat, stored.DisplayCycle, stored.DisplayLimit)
	}

	rec = post(`{
		"title": "bad cycle",
		"content": "c",
		"category": "system_announcement",
		"audience_type": "all",
		"pinned": true,
		"display_repeat": "once",
		"display_cycle": "hourly"
	}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid cycle: expected 400, got %d body=%s", rec.Code, rec.Body.String())
	}
}
