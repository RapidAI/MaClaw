package botmgmt

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

type fakeCollabDesktopControl struct {
	rawURL string
	ctls   []map[string]any
}

func (f *fakeCollabDesktopControl) Open(ctx context.Context, tenantID, userID string) (string, error) {
	return f.rawURL, nil
}
func (f *fakeCollabDesktopControl) Stop(ctx context.Context, tenantID, userID string) error {
	return nil
}
func (f *fakeCollabDesktopControl) PeekDesktopView(ctx context.Context, tenantID, userID string) (string, error) {
	return f.rawURL, nil
}
func (f *fakeCollabDesktopControl) Ctl(ctx context.Context, tenantID, userID string, request map[string]any) (map[string]any, error) {
	f.ctls = append(f.ctls, request)
	return map[string]any{"ok": true}, nil
}

func setupCollabDesktopTestService(t *testing.T, rawURL string) (*Service, *fakeCollabDesktopControl, string) {
	t.Helper()
	prevDial := HandoffOriginDialable
	HandoffOriginDialable = func(string) bool { return true }
	t.Cleanup(func() { HandoffOriginDialable = prevDial })

	settings := &memSettings{}
	svc := NewService(settings)
	dc := &fakeCollabDesktopControl{rawURL: rawURL}
	svc.Desktop = dc
	ctx := context.Background()

	rec := record{
		Bots: []Bot{
			{ID: "bot_iso", Name: "Bot Iso", OwnerUserID: "bob", InstanceID: "inst_iso", DesktopMode: desktop.BotDesktopModeIsolated},
			{ID: "bot_shared", Name: "Bot Shared", OwnerUserID: "bob", InstanceID: "inst_sh", DesktopMode: desktop.BotDesktopModeShared},
			{ID: "bot_empty", Name: "Bot Empty", OwnerUserID: "bob", InstanceID: "inst_em", DesktopMode: ""},
			{ID: "bot_none", Name: "Bot None", OwnerUserID: "bob", InstanceID: "inst_no", DesktopMode: desktop.BotDesktopModeNone},
			{ID: "bot_host", Name: "Bot Host", OwnerUserID: "bob", InstanceID: "inst_hg", DesktopMode: desktop.BotDesktopModeIsolated, ComputerNodeID: "node1:gui"},
			{ID: "bot_android", Name: "Bot Android", OwnerUserID: "bob", InstanceID: "inst_an", DesktopMode: desktop.BotDesktopModeIsolated, DesktopType: "android_phone"},
		},
		Collabs: []*CollabInvite{
			{
				ID:           "collab_1",
				FromUserID:   "alice",
				FromContact:  "alice@example.com",
				ToUserID:     "bob",
				ToContact:    "bob@example.com",
				Status:       CollabAccepted,
				Permissions:  []string{"send"},
				SharedBotIDs: []string{"bot_iso", "bot_shared", "bot_empty", "bot_none", "bot_host", "bot_android"},
				CreatedAt:    "2026-12-31T10:00:00Z",
				UpdatedAt:    "2026-12-31T10:00:00Z",
			},
			{
				ID:           "collab_2",
				FromUserID:   "charlie",
				FromContact:  "charlie@example.com",
				ToUserID:     "bob",
				ToContact:    "bob@example.com",
				Status:       CollabAccepted,
				Permissions:  []string{"send"},
				SharedBotIDs: []string{"bot_iso"},
				CreatedAt:    "2026-12-31T10:00:00Z",
				UpdatedAt:    "2026-12-31T10:00:00Z",
			},
		},
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal seed: %v", err)
	}
	if err := settings.Set(ctx, storageKey("t1"), string(raw)); err != nil {
		t.Fatalf("save seed: %v", err)
	}
	return svc, dc, "t1"
}

func TestCollabDesktopGrantAllowlistAndHostConfirm(t *testing.T) {
	ctx := context.Background()
	svc, _, tenant := setupCollabDesktopTestService(t, "http://127.0.0.1:9999/vnc.html")

	// Unauthorized view is refused by default.
	if _, err := svc.GetCollabDesktopView(ctx, tenant, "alice", "collab_1", "bot_iso"); !errors.Is(err, ErrCollabDesktopForbidden) {
		t.Fatalf("expected ErrCollabDesktopForbidden, got %v", err)
	}
	// Shared, empty (defaults to shared), and none modes are refused.
	if err := svc.SetCollabBotDesktopGrant(ctx, tenant, "bob", "collab_1", "bot_shared", CollabDesktopAccessView, false); !errors.Is(err, ErrCollabSharedDesktopForbidden) {
		t.Fatalf("expected ErrCollabSharedDesktopForbidden for shared, got %v", err)
	}
	if err := svc.SetCollabBotDesktopGrant(ctx, tenant, "bob", "collab_1", "bot_empty", CollabDesktopAccessView, false); !errors.Is(err, ErrCollabSharedDesktopForbidden) {
		t.Fatalf("expected ErrCollabSharedDesktopForbidden for empty mode, got %v", err)
	}
	if err := svc.SetCollabBotDesktopGrant(ctx, tenant, "bob", "collab_1", "bot_none", CollabDesktopAccessView, false); !errors.Is(err, ErrCollabNoDesktop) {
		t.Fatalf("expected ErrCollabNoDesktop for none, got %v", err)
	}
	// Host GUI takeover requires confirm_host_risk=true.
	if err := svc.SetCollabBotDesktopGrant(ctx, tenant, "bob", "collab_1", "bot_host", CollabDesktopAccessTakeover, false); !errors.Is(err, ErrCollabHostTakeoverConfirmRequired) {
		t.Fatalf("expected ErrCollabHostTakeoverConfirmRequired, got %v", err)
	}
	if err := svc.SetCollabBotDesktopGrant(ctx, tenant, "bob", "collab_1", "bot_host", CollabDesktopAccessTakeover, true); err != nil {
		t.Fatalf("expected host_gui takeover with confirm_host_risk=true to succeed, got %v", err)
	}
	// Only owner may grant.
	if err := svc.SetCollabBotDesktopGrant(ctx, tenant, "alice", "collab_1", "bot_iso", CollabDesktopAccessView, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected inviter grant attempt refused, got %v", err)
	}
}

func TestCollabDesktopFailClosedReadOnlyAndTokenIsolation(t *testing.T) {
	ctx := context.Background()
	var gotQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		if strings.HasSuffix(r.URL.Path, "h264.html") && r.URL.Query().Get("missing") == "1" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer upstream.Close()

	svc, _, tenant := setupCollabDesktopTestService(t, upstream.URL+"/vnc.html")
	dUser := "bob:bot_iso"

	// Owner token must NEVER be reused for collab and vice versa.
	ownerURL := svc.gateDesktopHandoff(upstream.URL+"/vnc.html", dUser)
	ownerTok, _, err := ParseHandoffPath(ownerURL)
	if err != nil {
		t.Fatalf("parse owner url: %v", err)
	}
	if err := svc.SetCollabBotDesktopGrant(ctx, tenant, "bob", "collab_1", "bot_iso", CollabDesktopAccessView, false); err != nil {
		t.Fatalf("grant view: %v", err)
	}
	viewRes, err := svc.GetCollabDesktopView(ctx, tenant, "alice", "collab_1", "bot_iso")
	if err != nil || viewRes.Status != "ready" {
		t.Fatalf("GetCollabDesktopView: %+v err=%v", viewRes, err)
	}
	collabTok, _, err := ParseHandoffPath(viewRes.NoVNCURL)
	if err != nil {
		t.Fatalf("parse collab url: %v", err)
	}
	if collabTok == ownerTok {
		t.Fatalf("collab token collided with owner token")
	}

	// refreshDesktopHandoff must preserve collab metadata and NOT extend TTL.
	svc.mu.Lock()
	beforeUntil := svc.handoff[collabTok].until
	svc.mu.Unlock()
	svc.refreshDesktopHandoff(dUser, upstream.URL+"/vnc.html")
	svc.mu.Lock()
	afterView := svc.handoff[collabTok]
	svc.mu.Unlock()
	if afterView.collabID != "collab_1" || !afterView.readOnly || !afterView.until.Equal(beforeUntil) {
		t.Fatalf("refreshDesktopHandoff corrupted collab view: %+v", afterView)
	}

	// Fail-Closed: POST rejected (403 COLLAB_VIEW_ONLY).
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/desktop-handoff/"+collabTok+"/input", nil)
	svc.ProxyDesktopHandoff(rec, req, collabTok, "input")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "COLLAB_VIEW_ONLY") {
		t.Fatalf("expected 403 COLLAB_VIEW_ONLY on POST, got %d %s", rec.Code, rec.Body.String())
	}

	// Fail-Closed: websockify rejected (403 COLLAB_VIEW_ONLY).
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/desktop-handoff/"+collabTok+"/websockify", nil)
	svc.ProxyDesktopHandoff(rec, req, collabTok, "websockify")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "COLLAB_VIEW_ONLY") {
		t.Fatalf("expected 403 COLLAB_VIEW_ONLY on websockify, got %d %s", rec.Code, rec.Body.String())
	}

	// Fail-Closed: input=1 stripped and view_only=1 forced, plus no-store/no-referrer headers.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/desktop-handoff/"+collabTok+"/h264?input=1&view_only=0", nil)
	svc.ProxyDesktopHandoff(rec, req, collabTok, "h264")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on h264, got %d", rec.Code)
	}
	if strings.Contains(gotQuery, "input=") || !strings.Contains(gotQuery, "view_only=1") {
		t.Fatalf("expected input stripped and view_only=1, got query %q", gotQuery)
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("missing anti-leak headers: cc=%q ref=%q", rec.Header().Get("Cache-Control"), rec.Header().Get("Referrer-Policy"))
	}

	// Fail-Closed: h264.html 404 returns 501 DESKTOP_READONLY_STREAM_UNSUPPORTED instead of redirecting to vnc.html.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/desktop-handoff/"+collabTok+"/h264.html?missing=1&vnc=vnc.html", nil)
	svc.ProxyDesktopHandoff(rec, req, collabTok, "h264.html")
	if rec.Code != http.StatusNotImplemented || !strings.Contains(rec.Body.String(), "DESKTOP_READONLY_STREAM_UNSUPPORTED") {
		t.Fatalf("expected 501 DESKTOP_READONLY_STREAM_UNSUPPORTED, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestCollabDesktopTakeoverPreemptIdempotencyAndWSDisconnect(t *testing.T) {
	ctx := context.Background()
	svc, dc, tenant := setupCollabDesktopTestService(t, "http://127.0.0.1:9999/vnc.html")

	if err := svc.SetCollabBotDesktopGrant(ctx, tenant, "bob", "collab_1", "bot_iso", CollabDesktopAccessTakeover, false); err != nil {
		t.Fatalf("grant collab_1: %v", err)
	}
	if err := svc.SetCollabBotDesktopGrant(ctx, tenant, "bob", "collab_2", "bot_iso", CollabDesktopAccessTakeover, false); err != nil {
		t.Fatalf("grant collab_2: %v", err)
	}

	// Alice views (T_view) and begins takeover (T_ctrl).
	vRes, err := svc.GetCollabDesktopView(ctx, tenant, "alice", "collab_1", "bot_iso")
	if err != nil {
		t.Fatalf("view: %v", err)
	}
	viewTok, _, _ := ParseHandoffPath(vRes.NoVNCURL)

	tRes, err := svc.CollabDesktopTakeover(ctx, tenant, "alice", "alice@example.com", "collab_1", "bot_iso", "begin")
	if err != nil || !tRes.Active || tRes.NoVNCURL == "" {
		t.Fatalf("takeover begin: %+v err=%v", tRes, err)
	}
	ctrlTok, _, _ := ParseHandoffPath(tRes.NoVNCURL)
	if ctrlTok == viewTok {
		t.Fatalf("T_ctrl and T_view must be distinct tokens")
	}
	if len(dc.ctls) == 0 || dc.ctls[0]["op"] != desktop.CtlTakeoverBegin {
		t.Fatalf("expected upstream CtlTakeoverBegin, got %+v", dc.ctls)
	}

	// Simulate an upgraded WebSocket net.Conn tracked on T_ctrl.
	c1, c2 := net.Pipe()
	defer c2.Close()
	svc.mu.Lock()
	ctrlTracker := svc.handoff[ctrlTok].tracker
	svc.mu.Unlock()
	if _, ok := ctrlTracker.Track(c1); !ok {
		t.Fatalf("track conn on T_ctrl failed")
	}

	// Same holder begin is idempotent.
	if _, err := svc.CollabDesktopTakeover(ctx, tenant, "alice", "alice@example.com", "collab_1", "bot_iso", "begin"); err != nil {
		t.Fatalf("same-holder idempotent begin failed: %v", err)
	}
	// Different holder (charlie) gets ErrCollabTakeoverBusy.
	if _, err := svc.CollabDesktopTakeover(ctx, tenant, "charlie", "charlie@example.com", "collab_2", "bot_iso", "begin"); !errors.Is(err, ErrCollabTakeoverBusy) {
		t.Fatalf("expected ErrCollabTakeoverBusy for charlie, got %v", err)
	}

	// Active viewers list puts takeover holder first.
	viewers := svc.ActiveCollabDesktopViewers(tenant, "bot_iso")
	if len(viewers) != 1 || viewers[0].Mode != "takeover" || viewers[0].ViewerContact != "alice@example.com" {
		t.Fatalf("unexpected active viewers: %+v", viewers)
	}

	// Owner preempts: T_ctrl conn closes immediately, T_view stays alive!
	if !svc.PreemptCollabDesktopTakeover(ctx, tenant, "bot_iso", "bob") {
		t.Fatalf("expected PreemptCollabDesktopTakeover to return true")
	}
	buf := make([]byte, 1)
	_ = c2.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if _, rerr := c2.Read(buf); !errors.Is(rerr, io.EOF) {
		t.Fatalf("expected peer EOF immediately after preempt, got %v", rerr)
	}
	if _, ok := svc.handoffViewFor(ctrlTok); ok {
		t.Fatalf("T_ctrl should be revoked after preempt")
	}
	if _, ok := svc.handoffViewFor(viewTok); !ok {
		t.Fatalf("T_view should remain alive after owner preempt")
	}

	// End after preempt is idempotent (no error).
	if endRes, err := svc.CollabDesktopTakeover(ctx, tenant, "alice", "alice@example.com", "collab_1", "bot_iso", "end"); err != nil || endRes.Active {
		t.Fatalf("expected idempotent end after preempt, got %+v err=%v", endRes, err)
	}

	// Switching bot from isolated -> shared clears all grants and closes T_view
	// even if downstream MaClawSrv metadata sync is unconfigured in unit tests.
	if _, err := svc.SetBotDesktopMode(ctx, tenant, "bot_iso", desktop.BotDesktopModeShared); err != nil && !errors.Is(err, ErrAdminSecretMissing) {
		t.Fatalf("SetBotDesktopMode shared: %v", err)
	}
	if _, ok := svc.handoffViewFor(viewTok); ok {
		t.Fatalf("T_view must be revoked when bot switches to shared mode")
	}
	if _, err := svc.GetCollabDesktopView(ctx, tenant, "alice", "collab_1", "bot_iso"); !errors.Is(err, ErrCollabDesktopForbidden) {
		t.Fatalf("expected grant cleared after isolated->shared, got %v", err)
	}

	// Audit logs remain append-only and readable by owner.
	audits, err := svc.ListCollabDesktopAudit(ctx, tenant, "bob", "collab_1", "bot_iso", 50)
	if err != nil || len(audits) == 0 {
		t.Fatalf("expected audit rows, got %d err=%v", len(audits), err)
	}
}

func TestCollabDesktopAndroidTakeoverDoesNotMintControlToken(t *testing.T) {
	ctx := context.Background()
	svc, _, tenant := setupCollabDesktopTestService(t, "http://127.0.0.1:9999/vnc.html")
	if err := svc.SetCollabBotDesktopGrant(ctx, tenant, "bob", "collab_1", "bot_android", CollabDesktopAccessTakeover, false); err != nil {
		t.Fatalf("grant android: %v", err)
	}
	res, err := svc.CollabDesktopTakeover(ctx, tenant, "alice", "alice@example.com", "collab_1", "bot_android", "begin")
	if err != nil || !res.Active || res.NoVNCURL != "" {
		t.Fatalf("android takeover must not mint T_ctrl URL, got %+v err=%v", res, err)
	}
	if _, _, err := svc.ValidateCollabAndroidAccess(ctx, tenant, "alice", "collab_1", "bot_android", true); err != nil {
		t.Fatalf("ValidateCollabAndroidAccess(takeover) failed: %v", err)
	}
}

type fakeHijackRecorder struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (f *fakeHijackRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return f.conn, bufio.NewReadWriter(bufio.NewReader(f.conn), bufio.NewWriter(f.conn)), nil
}

func TestTrackingResponseWriterClosesHijackedConnOnRevoke(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c2.Close()
	tr := newHandoffConnTracker()
	tw := &trackingResponseWriter{
		ResponseWriter: &fakeHijackRecorder{ResponseRecorder: httptest.NewRecorder(), conn: c1},
		tracker:        tr,
	}
	conn, _, err := tw.Hijack()
	if err != nil {
		t.Fatalf("hijack: %v", err)
	}
	defer conn.Close()
	tr.CloseAll()
	_ = c2.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	buf := make([]byte, 1)
	if _, err := c2.Read(buf); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF on hijacked peer after CloseAll, got %v", err)
	}
}
