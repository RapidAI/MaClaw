package botmgmt

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/botfiles"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

type fakeAdmits struct {
	mu   sync.Mutex
	got  []string // bot|key|content
	busy int
}

func (f *fakeAdmits) admit(ctx context.Context, tenantID, userID, botID, content, phase, key string) (BotAdmission, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.busy > 0 {
		f.busy--
		return BotAdmission{}, ErrDesktopBusy
	}
	f.got = append(f.got, botID+"|"+key+"|"+content)
	return BotAdmission{Accepted: true, RunID: "run_" + key}, nil
}

func (f *fakeAdmits) list() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.got...)
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 1000; i++ { // 10s: tolerate full-suite load
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out")
}

func dispatchFixture(t *testing.T) (*Service, *fakeAdmits) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	f := &fakeAdmits{}
	svc.BotDispatch = true
	svc.dispatchAdmit = f.admit
	return svc, f
}

type delegateDesktopUpload struct {
	user        string
	path        string
	node        string
	kind        string
	orientation string
	body        []byte
}

type delegateDesktop struct {
	uploads []delegateDesktopUpload
}

func (d *delegateDesktop) Open(context.Context, string, string) (string, error) { return "", nil }
func (d *delegateDesktop) Stop(context.Context, string, string) error           { return nil }
func (d *delegateDesktop) UploadFile(ctx context.Context, _, user, path string, body io.Reader, size int64) (string, error) {
	raw, err := io.ReadAll(body)
	if err != nil || int64(len(raw)) != size {
		return "", io.ErrUnexpectedEOF
	}
	node, _ := desktoppool.PinnedComputer(ctx)
	d.uploads = append(d.uploads, delegateDesktopUpload{user: user, path: path, node: node, kind: DesktopKindFrom(ctx), orientation: DesktopOrientationFrom(ctx), body: raw})
	return "ok", nil
}

// A Linux bot's path means nothing in a teammate's Android redroid container.
// Hub moves the bytes itself and the order names the receiver-local copies.
func TestHubCopiesDelegateFilesIntoTargetAndroidDesktop(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_android", Name: "安卓测试员", OwnerUserID: "alice", InstanceID: "inst_android", CreatedAt: "2026-02-01T00:00:00Z", DesktopMode: desktop.BotDesktopModeIsolated, DesktopType: desktop.BotDesktopTypeAndroidTablet, Orientation: "landscape", NodeID: "node-android"},
	})
	f := &fakeAdmits{}
	desk := &delegateDesktop{}
	svc.BotDispatch = true
	svc.dispatchAdmit = f.admit
	svc.Desktop = desk
	svc.MailFileDir = t.TempDir()
	svc.BotFiles = &botfiles.Store{Dir: t.TempDir()}
	t.Cleanup(func() { _ = svc.BotFiles.Close() })
	ctx := context.Background()
	small, err := svc.StoreBotMailFile("tenant-a", "orders.csv", "text/csv", []byte("a,b"))
	if err != nil {
		t.Fatal(err)
	}
	large := []byte("large-video")
	meta, token, err := svc.BotFiles.Create("tenant-a", "alice", "", "", "video.mp4", "video/mp4", int64(len(large)))
	if err != nil {
		t.Fatal(err)
	}
	if meta, err = svc.BotFiles.Append(meta.ID, token, 0, bytes.NewReader(large)); err != nil {
		t.Fatal(err)
	}
	files := []BotMailFile{
		small,
		{Name: "video.mp4", MIME: "video/mp4", Size: len(large), SHA: meta.SHA256, Ref: meta.ID},
	}
	note, err := svc.PostBotDelegateFromInstance(ctx, "tenant-a", "alice", "inst_main", BotCrossNote{Target: "安卓测试员", Text: "核对附件", Order: "核对两个附件（我们共用同一云桌面，可直接读取）：/home/desktop/orders.csv 和 /home/desktop/video.mp4", Key: "files-1", Artifacts: []string{"/home/desktop/orders.csv", "/home/desktop/video.mp4"}, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(f.list()) == 1 })
	if len(desk.uploads) != 2 {
		t.Fatalf("uploads = %#v", desk.uploads)
	}
	wantUser := desktop.BotDesktopUser("alice", "bot_android")
	localPaths := []string{}
	for i, up := range desk.uploads {
		if up.user != wantUser || up.node != "node-android" || up.kind != desktop.BotDesktopTypeAndroidTablet || up.orientation != "landscape" {
			t.Fatalf("upload %d targeted user=%q node=%q kind=%q orientation=%q", i, up.user, up.node, up.kind, up.orientation)
		}
		if !strings.HasPrefix(up.path, desktop.MaterialsRoot+"/") {
			t.Fatalf("upload %d did not stay in the receiver materials folder: %q", i, up.path)
		}
		localPaths = append(localPaths, desktop.MaterialDisplayPath(up.path))
	}
	if string(desk.uploads[0].body) != "a,b" || string(desk.uploads[1].body) != string(large) {
		t.Fatalf("uploaded bytes = %q / %q", desk.uploads[0].body, desk.uploads[1].body)
	}
	admit := f.list()[0]
	for _, path := range localPaths {
		if !strings.Contains(admit, path) {
			t.Fatalf("receiver order does not name local copy %s: %s", path, admit)
		}
	}
	if !strings.Contains(admit, "发送方桌面上的原路径在你这里不可用") || strings.Contains(admit, "/home/desktop/orders.csv") || strings.Contains(admit, "共用同一云桌面") {
		t.Fatalf("receiver order does not replace sender-local paths: %s", admit)
	}
	if !strings.Contains(admit, "reply_to="+note.ID) {
		t.Fatalf("worker brief lost: %s", admit)
	}
}

// After PreferStore landing rewrites Artifacts to ~/素材, a keyless retry
// that still names the sender path must dedupe on Files, not open a second
// report (and a second wake).
func TestReportDedupeMatchesFilesAfterLocalArtifactRewrite(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z", NodeID: "node-main"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	desk := &delegateDesktop{}
	svc.BotDispatch = false
	svc.Desktop = desk
	svc.MailFileDir = t.TempDir()
	ctx := context.Background()
	shot, err := svc.StoreBotMailFile("tenant-a", "report.png", "image/png", []byte("png-dedupe"))
	if err != nil {
		t.Fatal(err)
	}
	first, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{
		Topic: "done", Text: "截图好了", Target: "bot_main",
		Artifacts: []string{"/home/desktop/Desktop/report.png"}, Files: []BotMailFile{shot},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Artifacts) != 1 || !strings.Contains(first.Artifacts[0], "素材") {
		t.Fatalf("first artifacts = %#v", first.Artifacts)
	}
	dup, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{
		Topic: "done", Text: "截图好了", Target: "bot_main",
		Artifacts: []string{"/home/desktop/Desktop/report.png"}, Files: []BotMailFile{shot},
	})
	if err != nil || !dup.Duplicate || dup.ID != first.ID {
		t.Fatalf("dup = %#v err=%v want id=%s", dup, err, first.ID)
	}
	if len(desk.uploads) != 1 {
		t.Fatalf("dedupe must not re-deliver: uploads=%#v", desk.uploads)
	}
	notes, err := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	reports := 0
	for _, n := range notes {
		if n.Kind == "report" && n.From == "bot_pub" {
			reports++
		}
	}
	if reports != 1 {
		t.Fatalf("reports = %d want 1 (notes=%#v)", reports, notes)
	}
}

func TestAfterMailFileDeliverKeepsLocalWhenStoreStillHasSenderPaths(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z", NodeID: "node-main"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	svc.BotDispatch = false
	svc.Desktop = &delegateDesktop{}
	svc.MailFileDir = t.TempDir()
	ctx := context.Background()
	shot, err := svc.StoreBotMailFile("tenant-a", "shot.png", "image/png", []byte("png-lag"))
	if err != nil {
		t.Fatal(err)
	}
	note, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{
		Topic: "artifact", Text: "图", Target: "bot_main",
		Artifacts: []string{"/home/desktop/shot.png"}, Files: []BotMailFile{shot},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(note.Artifacts) != 1 || !strings.Contains(note.Artifacts[0], "素材") {
		t.Fatalf("post should deliver: %#v", note.Artifacts)
	}
	local := note.Artifacts[0]
	// Durable row rolled back to sender paths (remember lag / short-circuit).
	svc.mu.Lock()
	rec, err := svc.loadForUser(ctx, "tenant-a", "alice")
	if err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	stored := findCrossNote(rec.CrossNotes, note.ID)
	if stored == nil {
		svc.mu.Unlock()
		t.Fatal("missing note")
	}
	stored.Artifacts = []string{"/home/desktop/shot.png"}
	if err := svc.save(ctx, "tenant-a", rec); err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	svc.mu.Unlock()
	// In-memory note still names the local copy — deliver short-circuits;
	// afterMailFileDeliver must not re-apply the lagged sender Artifacts.
	note.Artifacts = []string{local}
	out := svc.afterMailFileDeliver("tenant-a", "alice", note)
	if len(out.Artifacts) != 1 || out.Artifacts[0] != local {
		t.Fatalf("local artifacts overwritten by lagged store: %#v want %s", out.Artifacts, local)
	}
}

func TestMailDeliverBudgetFollowsUploadBudget(t *testing.T) {
	small := mailDeliverBudget([]BotMailFile{{Size: 100}})
	if small < 2*time.Minute {
		t.Fatalf("small files should keep a 2m floor, got %v", small)
	}
	large := mailDeliverBudget([]BotMailFile{{Size: 200 << 20}})
	want := desktop.UploadBudget(200 << 20)
	if large < want {
		t.Fatalf("200MB budget should follow UploadBudget (%v), got %v", want, large)
	}
	empty := mailDeliverBudget(nil)
	if empty < 2*time.Minute {
		t.Fatalf("empty files should still keep the floor, got %v", empty)
	}
}

func TestNoteLocalMaterialFilesRejectsSenderMaterialsPath(t *testing.T) {
	// Worker's own ~/素材 path must not look "already delivered" for this note.
	n := BotCrossNote{
		ID:        "note_abc123",
		Files:     []BotMailFile{{Name: "shot.png", Size: 3, SHA: strings.Repeat("a", 64)}},
		Artifacts: []string{"~/素材/发布员/shot.png"},
	}
	if got := noteLocalMaterialFiles(n); got != nil {
		t.Fatalf("sender materials path treated as local: %#v", got)
	}
	n.Artifacts = []string{"/home/desktop/素材备份/shot.png"}
	if got := noteLocalMaterialFiles(n); got != nil {
		t.Fatalf("素材 substring treated as local: %#v", got)
	}
	n.Artifacts = []string{"~/素材/主/shot-note_abc123-1.png"}
	if got := noteLocalMaterialFiles(n); len(got) != 1 || got[0].Path != n.Artifacts[0] {
		t.Fatalf("hub copy not recognised: %#v", got)
	}
}

func TestNoteLocalMaterialFilesRequiresDelegateOrderRewrite(t *testing.T) {
	local := "~/素材/安卓/orders-note_d1-1.csv"
	n := BotCrossNote{
		ID:        "note_d1",
		Kind:      "delegate",
		Order:     "核对 /home/desktop/orders.csv",
		Files:     []BotMailFile{{Name: "orders.csv", Size: 3, SHA: strings.Repeat("b", 64)}},
		Artifacts: []string{local},
	}
	if got := noteLocalMaterialFiles(n); got != nil {
		t.Fatalf("delegate without order rewrite treated as local: %#v", got)
	}
	n.Order = "核对 " + local + "\n\n" + delegateFilesCopiedMarker + "，使用这些路径：\n- " + local + "）"
	if got := noteLocalMaterialFiles(n); len(got) != 1 || got[0].Path != local {
		t.Fatalf("delegate with rewritten order not recognised: %#v", got)
	}
}

func TestDeliverReportMailFilesIsIdempotent(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z", NodeID: "node-main"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	desk := &delegateDesktop{}
	svc.BotDispatch = false
	svc.Desktop = desk
	svc.MailFileDir = t.TempDir()
	ctx := context.Background()
	shot, err := svc.StoreBotMailFile("tenant-a", "shot.png", "image/png", []byte("png-once"))
	if err != nil {
		t.Fatal(err)
	}
	note, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{
		Topic: "artifact", Text: "图", Target: "bot_main",
		Artifacts: []string{"/home/desktop/Desktop/shot.png"}, Files: []BotMailFile{shot},
	})
	if err != nil {
		t.Fatal(err)
	}
	again := svc.deliverReportMailFiles("tenant-a", "alice", note)
	if len(again) != 1 || again[0] != note.Artifacts[0] {
		t.Fatalf("second deliver = %#v want %#v", again, note.Artifacts)
	}
	if len(desk.uploads) != 1 {
		t.Fatalf("uploads = %#v", desk.uploads)
	}
}

// Even when Hub leaves the wake to a live GUI (no xwake-), report files must
// still land on the target desktop so a later turn can open them.
func TestReportFilesCopyEvenWhenDispatchWakeIsSkipped(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z", NodeID: "node-main"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	desk := &delegateDesktop{}
	svc.BotDispatch = false // no wake; only the background report-file copy
	svc.Desktop = desk
	svc.MailFileDir = t.TempDir()
	ctx := context.Background()
	shot, err := svc.StoreBotMailFile("tenant-a", "report.png", "image/png", []byte("png-gui"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{
		Topic: "done", State: "completed", Text: "截图好了", Target: "bot_main",
		Artifacts: []string{"/home/desktop/Desktop/report.png"}, Files: []BotMailFile{shot},
	}); err != nil {
		t.Fatal(err)
	}
	if len(desk.uploads) != 1 {
		t.Fatalf("uploads = %#v", desk.uploads)
	}
	up := desk.uploads[0]
	if up.user != "alice" || !strings.HasPrefix(up.path, desktop.MaterialsRoot+"/") || string(up.body) != "png-gui" {
		t.Fatalf("upload = %#v", up)
	}
	local := desktop.MaterialDisplayPath(up.path)
	box, err := svc.BotMailbox(ctx, "tenant-a", "alice", "main", nil, true)
	if err != nil || len(box) != 1 || len(box[0].Artifacts) != 1 || box[0].Artifacts[0] != local {
		t.Fatalf("artifacts not rewritten to local path: %#v err=%v want %s", box, err, local)
	}
}

// A worker report's PreferStore attachments must land on the waking router's
// desktop — otherwise the router only sees sender paths it cannot open.
func TestHubCopiesWakeReportFilesOntoRouterDesktop(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z", NodeID: "node-main"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	f := &fakeAdmits{}
	desk := &delegateDesktop{}
	svc.BotDispatch = true
	svc.dispatchAdmit = f.admit
	svc.Desktop = desk
	svc.MailFileDir = t.TempDir()
	svc.BotFiles = &botfiles.Store{Dir: t.TempDir()}
	t.Cleanup(func() { _ = svc.BotFiles.Close() })
	ctx := context.Background()
	d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "测游戏", Order: "测一局"})
	if err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := svc.ClaimBotCrossStart(ctx, "tenant-a", "alice", "bot_pub", d.ID); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if _, err := svc.NoteBotCrossRun(ctx, "tenant-a", "alice", "bot_pub", d.ID, "run_wake_files"); err != nil {
		t.Fatal(err)
	}
	shot, err := svc.StoreBotMailFile("tenant-a", "report.png", "image/png", []byte("png-bytes"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{
		Topic: "done", State: "completed", Text: "截图好了", RunID: "run_wake_files", ReplyTo: d.ID,
		Artifacts: []string{"/home/desktop/Desktop/report.png"}, Files: []BotMailFile{shot},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(f.list()) == 1 })
	// deliverReportMailFiles runs before kickDispatch; wake enrich reuses
	// the ~/素材 Artifacts and must not upload again.
	if len(desk.uploads) != 1 {
		t.Fatalf("uploads = %#v", desk.uploads)
	}
	up := desk.uploads[0]
	if up.user != "alice" || !strings.HasPrefix(up.path, desktop.MaterialsRoot+"/") || string(up.body) != "png-bytes" {
		t.Fatalf("upload = %#v", up)
	}
	admit := f.list()[0]
	local := desktop.MaterialDisplayPath(up.path)
	if !strings.Contains(admit, local) || !strings.Contains(admit, wakeFilesCopiedMarker) {
		t.Fatalf("wake content missing local copy: %s", admit)
	}
	if !strings.HasPrefix(admit, "bot_main|") {
		t.Fatalf("wake must target the router: %s", admit)
	}
}

func TestGUIClaimCopiesDelegateFilesBeforeManualStart(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_android", Name: "安卓测试员", OwnerUserID: "alice", InstanceID: "inst_android", CreatedAt: "2026-02-01T00:00:00Z", DesktopMode: desktop.BotDesktopModeIsolated, DesktopType: desktop.BotDesktopTypeAndroidTablet, Orientation: "landscape", NodeID: "node-android"},
	})
	desk := &delegateDesktop{}
	svc.BotDispatch = false
	svc.Desktop = desk
	svc.MailFileDir = t.TempDir()
	ctx := context.Background()
	small, err := svc.StoreBotMailFile("tenant-a", "orders.csv", "text/csv", []byte("a,b"))
	if err != nil {
		t.Fatal(err)
	}
	note, err := svc.PostBotDelegateFromInstance(ctx, "tenant-a", "alice", "inst_main", BotCrossNote{
		Target: "安卓测试员", Text: "核对附件", Order: "删除临时行，核对 /home/desktop/orders.csv", Key: "manual-files-1",
		Artifacts: []string{"/home/desktop/orders.csv"}, Files: []BotMailFile{small},
	})
	if err != nil {
		t.Fatal(err)
	}
	claim, claimed, err := svc.ClaimBotCrossStart(ctx, "tenant-a", "alice", "bot_android", note.ID)
	if err != nil || !claimed {
		t.Fatalf("claimed=%v err=%v", claimed, err)
	}
	if len(desk.uploads) != 1 {
		t.Fatalf("uploads = %#v", desk.uploads)
	}
	up := desk.uploads[0]
	if up.user != desktop.BotDesktopUser("alice", "bot_android") || up.node != "node-android" || up.kind != desktop.BotDesktopTypeAndroidTablet {
		t.Fatalf("upload targeted wrong desktop: %#v", up)
	}
	local := desktop.MaterialDisplayPath(up.path)
	if !strings.Contains(claim.Order, local) || strings.Contains(claim.Order, "/home/desktop/orders.csv") {
		t.Fatalf("claim order was not rewritten: %q", claim.Order)
	}
	notes, err := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	stored := findCrossNote(notes, note.ID)
	if stored == nil || !strings.Contains(stored.Order, local) {
		t.Fatalf("stored order was not rewritten: %#v", stored)
	}
}

// PreferStore copies on GUI claim must not inherit a cancelled HTTP request
// deadline — otherwise a slow desktop put fails and the claim is rolled back
// even though the person already confirmed.
func TestGUIClaimFileCopySurvivesExpiredHTTPContext(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_android", Name: "安卓测试员", OwnerUserID: "alice", InstanceID: "inst_android", CreatedAt: "2026-02-01T00:00:00Z", DesktopMode: desktop.BotDesktopModeIsolated, DesktopType: desktop.BotDesktopTypeAndroidTablet, Orientation: "landscape", NodeID: "node-android"},
	})
	svc.BotDispatch = false
	svc.Desktop = nil // post must leave Artifacts as sender paths
	svc.MailFileDir = t.TempDir()
	ctx := context.Background()
	small, err := svc.StoreBotMailFile("tenant-a", "orders.csv", "text/csv", []byte("a,b"))
	if err != nil {
		t.Fatal(err)
	}
	note, err := svc.PostBotDelegateFromInstance(ctx, "tenant-a", "alice", "inst_main", BotCrossNote{
		Target: "安卓测试员", Text: "核对附件", Order: "核对 /home/desktop/orders.csv", Key: "manual-files-expired-ctx",
		Artifacts: []string{"/home/desktop/orders.csv"}, Files: []BotMailFile{small},
	})
	if err != nil {
		t.Fatal(err)
	}
	if local := noteLocalMaterialFiles(note); local != nil {
		t.Fatalf("post without desktop should not rewrite artifacts: %#v", note.Artifacts)
	}
	desk := &delegateDesktop{}
	svc.Desktop = desk
	expired, cancel := context.WithCancel(context.Background())
	cancel()
	claim, claimed, err := svc.ClaimBotCrossStart(expired, "tenant-a", "alice", "bot_android", note.ID)
	if err != nil || !claimed {
		t.Fatalf("claimed=%v err=%v", claimed, err)
	}
	if len(desk.uploads) != 1 {
		t.Fatalf("uploads = %#v", desk.uploads)
	}
	local := desktop.MaterialDisplayPath(desk.uploads[0].path)
	if !strings.Contains(claim.Order, local) {
		t.Fatalf("claim order missing local path: %q", claim.Order)
	}
	notes, err := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	stored := findCrossNote(notes, note.ID)
	if stored == nil || !strings.Contains(stored.Order, local) {
		t.Fatalf("stored order was not rewritten after expired claim ctx: %#v", stored)
	}
}

// GUI closed: the server-side main bot delegates, Hub starts the teammate,
// the run end lands in main's mailbox and wakes main server-side.
func TestHubRunsCrossBotTaskWithoutGUI(t *testing.T) {
	svc, f := dispatchFixture(t)
	ctx := context.Background()
	d, err := svc.PostBotDelegateFromInstance(ctx, "tenant-a", "alice", "inst_main", BotCrossNote{Target: "发布员", Text: "导出订单", Order: "导出本月订单\n包括每一个 sheet", Key: "k1"})
	if err != nil {
		t.Fatal(err)
	}
	again, err := svc.PostBotDelegateFromInstance(ctx, "tenant-a", "alice", "inst_main", BotCrossNote{Target: "发布员", Text: "导出订单", Order: "导出本月订单\n包括每一个 sheet", Key: "k1"})
	if err != nil || again.ID != d.ID || !again.Duplicate {
		t.Fatalf("idempotent delegate: %+v %v", again, err)
	}
	waitFor(t, func() bool { return len(f.list()) == 1 })
	if got := f.list()[0]; !strings.HasPrefix(got, "bot_pub|xdel-"+d.ID+"|导出本月订单\n包括每一个 sheet\n") || !strings.Contains(got, "reply_to="+d.ID) {
		t.Fatalf("admit = %q", got)
	}
	// The GUI may not start it a second time.
	if _, claimed, _ := svc.ClaimBotCrossStart(ctx, "tenant-a", "alice", "bot_pub", d.ID); claimed {
		t.Fatal("GUI won a claim Hub already started")
	}
	waitFor(t, func() bool {
		notes, _ := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
		n := findCrossNote(notes, d.ID)
		return n != nil && n.RunID == "run_xdel-"+d.ID
	})
	svc.reportDelegateRunEnd("tenant-a", "alice", "bot_pub", "run_xdel-"+d.ID, "succeeded", Reply{Text: "导出好了"}, nil)
	waitFor(t, func() bool { return len(f.list()) == 2 })
	if got := f.list()[1]; got[:len("bot_main|xwake-")] != "bot_main|xwake-" {
		t.Fatalf("main not woken: %q", got)
	}
	// One message wakes once.
	svc.kickDispatch("tenant-a", "alice")
	time.Sleep(100 * time.Millisecond)
	if n := len(f.list()); n != 2 {
		t.Fatalf("woke again: %v", f.list())
	}
}

// GUI open: the main bot's mail is left to the GUI; a peer is still woken.
func TestHubLeavesMainWakeToLiveGUIAndRetriesBusyDesktop(t *testing.T) {
	svc, f := dispatchFixture(t)
	ctx := context.Background()
	if _, err := svc.BotMailbox(ctx, "tenant-a", "alice", "main", nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{Topic: "done", Text: "好了"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if len(f.list()) != 0 {
		t.Fatalf("woke main while its GUI reads: %v", f.list())
	}
	f.mu.Lock()
	f.busy = 1
	f.mu.Unlock()
	if _, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "report", Target: "bot_pub", Topic: "reply", Text: "用第一个"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	notes, _ := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
	for _, n := range notes {
		if n.Target == "bot_pub" && n.WokenAt != "" {
			t.Fatal("busy wake was not undone")
		}
	}
	svc.kickDispatch("tenant-a", "alice") // the run-end kick
	waitFor(t, func() bool { return len(f.list()) == 1 })
}

// The GUI is reading the primary mailbox. A group-room line is still the
// person speaking, so Hub wakes the primary on the cloud bot. A teammate
// report in the same mailbox stays with the GUI.
func TestRoomSpeechWakesThePrimaryWhileTheGUIIsReading(t *testing.T) {
	svc, f := dispatchFixture(t)
	ctx := context.Background()
	if _, err := svc.BotMailbox(ctx, "tenant-a", "alice", "main", nil, false); err != nil {
		t.Fatal(err)
	}
	name := "项目群"
	room, err := svc.SaveRoom(ctx, "tenant-a", "alice", "", RoomInput{Name: &name, Members: []string{"主", "发布员"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, woken, err := svc.PostRoomMessage(ctx, "tenant-a", "alice", room.ID, "你好呀"); err != nil {
		t.Fatal(err)
	} else if len(woken) != 1 || woken[0] != "bot_main" {
		t.Fatalf("woken = %v", woken)
	}
	notes, err := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range notes {
		if n.Target == "bot_main" && strings.Contains(n.Text, "你好呀") {
			if n.Topic != "room" || !strings.HasPrefix(n.Key, "room-") {
				t.Fatalf("room mail = %+v", n)
			}
		}
	}
	waitFor(t, func() bool { return len(f.list()) == 1 })
	got := f.list()[0]
	if !strings.HasPrefix(got, "bot_main|xroom-") || !strings.Contains(got, "你好呀") || !strings.Contains(got, "对下面每一条调用一次 action=say") || strings.Contains(got, "其他 MBot 发来的新消息") {
		t.Fatalf("admit = %q", got)
	}
	// The only listener of a greeting used to be told "没有要补充的就不要调用
	// say". That wake is one-shot, and the room shows nothing else, so the
	// admit must not authorize silence.
	if strings.Contains(got, "不要调用 say") || strings.Contains(got, "保持沉默") {
		t.Fatalf("sole listener was told it may stay silent: %q", got)
	}
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{Topic: "done", Text: "好了"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	for _, line := range f.list() {
		if strings.HasPrefix(line, "bot_main|xwake-") || strings.Contains(line, "好了") {
			t.Fatalf("teammate report woke main while the GUI reads: %v", f.list())
		}
	}
	if _, woken, err := svc.PostRoomMessage(ctx, "tenant-a", "alice", room.ID, "@发布员 在吗"); err != nil {
		t.Fatal(err)
	} else if len(woken) != 1 || woken[0] != "bot_pub" {
		t.Fatalf("mention woken = %v", woken)
	}
	waitFor(t, func() bool {
		for _, line := range f.list() {
			if strings.HasPrefix(line, "bot_pub|xroom-") && strings.Contains(line, "在吗") {
				return true
			}
		}
		return false
	})
	for _, line := range f.list() {
		if strings.HasPrefix(line, "bot_main|xwake-") || strings.Contains(line, "好了") {
			t.Fatalf("teammate report woke main while the GUI reads: %v", f.list())
		}
	}
}

// An admit that never starts a run must not burn the room note. Two
// failures are tried again; the third start keeps the note woken.
func TestRoomWakeAdmitRetriesBeforeARunStarts(t *testing.T) {
	svc := roomDispatchQuiet(t)
	ctx := context.Background()
	room := postQuietRoom(t, svc, ctx, "你好呀")
	calls := 0
	svc.dispatchAdmit = func(ctx context.Context, tenantID, userID, botID, content, phase, key string) (BotAdmission, error) {
		calls++
		if calls < 3 {
			return BotAdmission{}, ErrSrv
		}
		if !strings.HasPrefix(key, "xroom-") || !strings.Contains(content, "你好呀") {
			t.Errorf("admit = %s %q", key, content)
		}
		return BotAdmission{Accepted: true, RunID: "run_room"}, nil
	}
	if !svc.dispatchOnce("tenant-a", "alice") || !svc.dispatchOnce("tenant-a", "alice") {
		t.Fatal("failed admits were not retried")
	}
	if svc.dispatchOnce("tenant-a", "alice") {
		t.Fatal("the start was treated as busy")
	}
	if calls != 3 {
		t.Fatalf("admits = %d", calls)
	}
	if svc.dispatchOnce("tenant-a", "alice") || calls != 3 {
		t.Fatalf("woken note was admitted again, calls=%d", calls)
	}
	said, err := svc.ListSaid(ctx, "tenant-a", "alice", room.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range said {
		if strings.Contains(n.Text, roomWakeUnstartedLine) {
			t.Fatalf("a started run still posted the give-up line: %+v", said)
		}
	}
}

// Three admits that never return a run leave one line in the room and
// stop. A fourth pass must not call the model again.
func TestRoomWakeAdmitGivesUpWithoutARun(t *testing.T) {
	svc := roomDispatchQuiet(t)
	ctx := context.Background()
	room := postQuietRoom(t, svc, ctx, "你好呀")
	calls := 0
	svc.dispatchAdmit = func(ctx context.Context, tenantID, userID, botID, content, phase, key string) (BotAdmission, error) {
		calls++
		return BotAdmission{}, ErrSrv
	}
	if !svc.dispatchOnce("tenant-a", "alice") || !svc.dispatchOnce("tenant-a", "alice") {
		t.Fatal("first failures were not retried")
	}
	if svc.dispatchOnce("tenant-a", "alice") {
		t.Fatal("the last failure was retried")
	}
	if calls != 3 {
		t.Fatalf("admits = %d", calls)
	}
	if svc.dispatchOnce("tenant-a", "alice") || calls != 3 {
		t.Fatalf("gave-up note was admitted again, calls=%d", calls)
	}
	said, err := svc.ListSaid(ctx, "tenant-a", "alice", room.ID)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, item := range said {
		if item.Text == roomWakeUnstartedLine && item.From == "bot_main" && item.Kind == "say" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("give-up lines = %d in %+v", n, said)
	}
}

func TestDispatchClaimHoldCoversPreferStorePrep(t *testing.T) {
	hold := dispatchClaimHold()
	// Must outlast a max-size PreferStore put plus the admit window; the old
	// admit-only freshness (~3.5min) expired mid-copy after a Hub restart.
	min := desktop.UploadBudget(int64(desktop.UploadMax)) + dispatchAdmitWait
	if hold < min {
		t.Fatalf("claim hold %v < prep+admit %v", hold, min)
	}
	started := time.Now().UTC().Add(-(dispatchAdmitWait + time.Minute))
	if !dispatchClaimFresh(started.Format(time.RFC3339), time.Now()) {
		t.Fatalf("claim should still be fresh after admit-wait+1m (prep may still be running)")
	}
	stale := time.Now().UTC().Add(-(hold + time.Minute))
	if dispatchClaimFresh(stale.Format(time.RFC3339), time.Now()) {
		t.Fatalf("claim should expire after the full hold")
	}
}

// PreferStore copies can take longer than dispatchAdmitWait. The admit
// deadline must start after file prep, or a slow put leaves admit dead.
func TestDispatchAdmitDeadlineStartsAfterFilePrep(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z", NodeID: "node-pub"},
	})
	svc.BotDispatch = false
	svc.MailFileDir = t.TempDir()
	delay := 150 * time.Millisecond
	svc.Desktop = &slowDelegateDesktop{delay: delay}
	var admitUntil time.Duration
	svc.dispatchAdmit = func(ctx context.Context, tenantID, userID, botID, content, phase, key string) (BotAdmission, error) {
		if dl, ok := ctx.Deadline(); ok {
			admitUntil = time.Until(dl)
		}
		if ctx.Err() != nil {
			return BotAdmission{}, ctx.Err()
		}
		return BotAdmission{Accepted: true, RunID: "run_after_prep"}, nil
	}
	shot, err := svc.StoreBotMailFile("tenant-a", "shot.png", "image/png", []byte("png-slow"))
	if err != nil {
		t.Fatal(err)
	}
	// Skip Post deliver so runDispatchJob must prepare itself.
	note := BotCrossNote{
		ID: "note_slow_prep", Owner: "alice", From: "bot_main", Target: "bot_pub",
		Kind: "delegate", Text: "看图", Order: "打开 /home/desktop/shot.png",
		Artifacts: []string{"/home/desktop/shot.png"}, Files: []BotMailFile{shot},
		CreatedAt: svc.now().UTC().Format(time.RFC3339),
	}
	started, busy := svc.runDispatchJob("tenant-a", "alice", dispatchJob{
		kind: "delegate", botID: "bot_pub", noteIDs: []string{note.ID},
		content: note.Order, key: "xdel-" + note.ID,
		targetBot: Bot{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", NodeID: "node-pub"},
		note: note,
	})
	if !started || busy {
		t.Fatalf("started=%v busy=%v admitUntil=%v", started, busy, admitUntil)
	}
	// After a delayed put, admit must still see nearly the full wait — not a
	// leftover sliced by the prep time (the old bug left ~3min−delay).
	if admitUntil < dispatchAdmitWait-30*time.Millisecond {
		t.Fatalf("admit deadline eaten by file prep: until=%v want≈%v", admitUntil, dispatchAdmitWait)
	}
}

type slowDelegateDesktop struct {
	delegateDesktop
	delay time.Duration
}

func (d *slowDelegateDesktop) UploadFile(ctx context.Context, tenant, user, path string, body io.Reader, size int64) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(d.delay):
	}
	return d.delegateDesktop.UploadFile(ctx, tenant, user, path, body, size)
}

// A teammate wake that fails before a run stays marked. Those notes spend
// the hourly cap; retrying them the room way would loop.
func TestTeammateWakeAdmitFailureDoesNotRetry(t *testing.T) {
	svc, _ := dispatchFixture(t)
	svc.dispatchAdmit = func(ctx context.Context, tenantID, userID, botID, content, phase, key string) (BotAdmission, error) {
		return BotAdmission{}, ErrSrv
	}
	started, busy := svc.runDispatchJob("tenant-a", "alice", dispatchJob{
		kind: "wake", botID: "bot_pub", noteIDs: []string{"note-wake"}, content: "检查收件箱", key: "xwake-note-wake",
	})
	if started || busy {
		t.Fatalf("started=%v busy=%v", started, busy)
	}
	if svc.dispatch.fails["note-wake"] != 0 {
		t.Fatalf("fails = %d", svc.dispatch.fails["note-wake"])
	}
}

func roomDispatchQuiet(t *testing.T) *Service {
	t.Helper()
	svc, _ := dispatchFixture(t)
	svc.BotDispatch = false
	return svc
}

func postQuietRoom(t *testing.T, svc *Service, ctx context.Context, text string) BotRoom {
	t.Helper()
	name := "项目群"
	room, err := svc.SaveRoom(ctx, "tenant-a", "alice", "", RoomInput{Name: &name, Members: []string{"主", "发布员"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, woken, err := svc.PostRoomMessage(ctx, "tenant-a", "alice", room.ID, text); err != nil {
		t.Fatal(err)
	} else if len(woken) != 1 || woken[0] != "bot_main" {
		t.Fatalf("woken = %v", woken)
	}
	return room
}

func TestHubHoldsDestructiveDelegateForThePerson(t *testing.T) {
	svc, f := dispatchFixture(t)
	ctx := context.Background()
	d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "删除旧订单"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		notes, _ := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
		n := findCrossNote(notes, d.ID)
		return n != nil && n.HeldAt != ""
	})
	for _, got := range f.list() {
		if got[:len("bot_pub")] == "bot_pub" {
			t.Fatalf("destructive order started: %v", got)
		}
	}
	// A bare claim must not win while the order waits for the person: the
	// GUI's auto-continue used to claim held delegates with nobody ever
	// confirming anything (2026-12-05, SciCalc).
	if _, claimed, _ := svc.ClaimBotCrossStart(ctx, "tenant-a", "alice", "bot_pub", d.ID); claimed {
		t.Fatal("a held delegate must not be claimable before the person approves")
	}
	// The person's 允许 lets Hub's own dispatcher run it, so the work does
	// not depend on the confirming GUI staying open.
	if _, err := svc.ApproveBotCrossNote(ctx, "tenant-a", "alice", "bot_pub", d.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		for _, got := range f.list() {
			if got[:len("bot_pub")] == "bot_pub" {
				return true
			}
		}
		return false
	})
	notes, _ := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
	if n := findCrossNote(notes, d.ID); n == nil || n.StartedBy != "hub" {
		t.Fatalf("approved delegate did not dispatch: %+v", n)
	}
}

func TestFullControlBotNeverHoldsDestructiveDelegate(t *testing.T) {
	svc, f := dispatchFixture(t)
	ctx := context.Background()
	if err := svc.SetOwnerControlMode(ctx, "tenant-a", "alice", "full"); err != nil {
		t.Fatal(err)
	}
	// Payment class included: 完全控制 means nothing delegated inside this
	// team waits for the person (2026-12-05, user-decided).
	d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "付款下单买一瓶汽水", Key: "full-control"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Confirm != "none" {
		t.Fatalf("full-control bot delegate confirm=%q", d.Confirm)
	}
	waitFor(t, func() bool {
		for _, got := range f.list() {
			if got[:len("bot_pub")] == "bot_pub" {
				return true
			}
		}
		return false
	})
	notes, _ := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
	if n := findCrossNote(notes, d.ID); n == nil || n.HeldAt != "" {
		t.Fatalf("full-control delegate must never hold: %+v", n)
	}
}

func TestRejectedDelegateNeverRunsAndTellsSender(t *testing.T) {
	svc, f := dispatchFixture(t)
	ctx := context.Background()
	d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "删除旧订单", Key: "reject-me"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		notes, _ := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
		n := findCrossNote(notes, d.ID)
		return n != nil && n.HeldAt != ""
	})
	if _, err := svc.RejectBotCrossNote(ctx, "tenant-a", "alice", "bot_pub", d.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	for _, got := range f.list() {
		if got[:len("bot_pub")] == "bot_pub" {
			t.Fatalf("rejected delegate started: %v", got)
		}
	}
	if _, claimed, _ := svc.ClaimBotCrossStart(ctx, "tenant-a", "alice", "bot_pub", d.ID); claimed {
		t.Fatal("a rejected delegate must not be claimable")
	}
	notes, _ := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
	found := false
	for _, n := range notes {
		if n.Kind == "report" && n.Topic == "rejected" && n.ReplyTo == d.ID && n.Target == "bot_main" {
			found = true
		}
	}
	if !found {
		t.Fatal("the sender was not told about the rejection")
	}
}

func TestDelegateConfirmIsStampedForTheGUI(t *testing.T) {
	svc, _ := dispatchFixture(t)
	svc.BotDispatch = false
	ctx := context.Background()
	cases := []struct{ text, want string }{
		// Install inside the receiver bot's own cloud desktop is the team's
		// workflow itself, not a consequential act on the person's machine.
		{"安装 vscode", "none"},
		{"please install evince", "none"},
		{"删除旧订单", "confirm"},
		// Uninstalling the tested app is part of the install workflow inside
		// the receiver's own cloud desktop: a re-signed APK cannot install
		// over the old signature without it.
		{"卸载重装网盘客户端", "none"},
		{"please adb uninstall com.maclaw.tipcalc then install", "none"},
		{"付款下单", "confirm"},
		{"不要删除这些文件", "none"},
		{"打开示例网站", "none"},
		// A wipe/delete verb without a destructive object is an in-app
		// instruction, not a consequential act: a calculator test must press
		// the Clear key and a keyboard test must press delete (2026-12-05,
		// SciCalc: both test delegates were held on "C 清空回 0").
		{"⌫ 能整段删掉 sin( 这类函数名；C 清空回 0", "none"},
		{"先算 6×7，然后在清空后输入 Ans+8 = 50", "none"},
		{"15. 清除与退格：⌫ 只删一个字符；C 清空后显示 0", "none"},
		{"press delete to remove the last character", "none"},
		{"清空缓存目录", "confirm"},
		{"把素材文件全部删除", "confirm"},
		{"delete the workspace files", "confirm"},
	}
	for _, c := range cases {
		d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: c.text, Key: c.want + c.text})
		if err != nil || d.Confirm != c.want {
			t.Fatalf("%q confirm=%q err=%v", c.text, d.Confirm, err)
		}
	}
}

func TestReportIdempotencyKey(t *testing.T) {
	svc, _ := dispatchFixture(t)
	svc.BotDispatch = false
	ctx := context.Background()
	a, _ := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{Topic: "progress", Text: "50%", Key: "run1:a"})
	b, _ := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{Topic: "progress", Text: "50% again", Key: "run1:a"})
	if a.ID == "" || b.ID != a.ID || !b.Duplicate {
		t.Fatalf("a=%+v b=%+v", a, b)
	}
}

// A delegate saved while dispatch was off (a Hub that then restarted) is
// started by the boot scan of the persisted roster on the next Hub.
func TestHubBootScanResumesPendingDelegate(t *testing.T) {
	svc, f := dispatchFixture(t)
	ctx := context.Background()
	svc.kickDispatch("tenant-a", "alice") // puts alice on the roster
	waitFor(t, func() bool { return len(svc.loadDispatchRoster(ctx)) == 1 })
	svc.BotDispatch = false
	d, err := svc.PostBotDelegateFromInstance(ctx, "tenant-a", "alice", "inst_main", BotCrossNote{Target: "发布员", Text: "整理文件", Key: "boot"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if len(f.list()) != 0 {
		t.Fatal("started with dispatch off")
	}
	// "Restart": a new Service over the same store.
	next := &Service{System: svc.System, Directory: svc.Directory, Desktop: svc.Desktop, Now: svc.Now, BotDispatch: true, dispatchAdmit: f.admit}
	if n := next.ResumeBotDispatch(ctx); n != 1 {
		t.Fatalf("resumed %d users", n)
	}
	waitFor(t, func() bool { return len(f.list()) == 1 })
	if got := f.list()[0]; !strings.HasPrefix(got, "bot_pub|xdel-"+d.ID+"|整理文件\n") || !strings.Contains(got, "reply_to="+d.ID) {
		t.Fatalf("admit = %q", got)
	}
}

func TestRefundWakeKeepsANewerSlot(t *testing.T) {
	svc := NewService(nil)
	svc.dispatch.init()
	first := time.Unix(10, 0)
	second := time.Unix(20, 0)
	third := time.Unix(30, 0)
	svc.dispatch.wakes["tenant-a|alice|bot_a"] = []time.Time{first, second, third}
	svc.refundWake("tenant-a", "alice", "bot_a", second)
	slots := svc.dispatch.wakes["tenant-a|alice|bot_a"]
	if len(slots) != 2 || !slots[0].Equal(first) || !slots[1].Equal(third) {
		t.Fatalf("slots = %v", slots)
	}
}

// A bot with no computer answers ErrNoDesktopTurn, not ErrDesktopBusy, but a
// server-started job must still wait in the queue instead of being dropped.
func TestDispatchNoDesktopTurnWaitsInQueue(t *testing.T) {
	svc, _ := dispatchFixture(t)
	svc.dispatchAdmit = func(ctx context.Context, tenantID, userID, botID, content, phase, key string) (BotAdmission, error) {
		return BotAdmission{}, ErrNoDesktopTurn
	}
	started, busy := svc.runDispatchJob("tenant-a", "alice", dispatchJob{
		kind: "wake", botID: "bot_pub", content: "检查收件箱", key: "xwake-nodesk",
	})
	if started || !busy {
		t.Fatalf("started=%v busy=%v", started, busy)
	}
	if view := svc.DesktopQueueStatus("tenant-a", "alice", "bot_pub", "xwake-nodesk"); view.State != "queued" {
		t.Fatalf("queue = %+v", view)
	}
}

func TestBotTeamMetadataDescribesDesktopTopology(t *testing.T) {
	rec := &record{Bots: []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_android", Name: "安卓测试员", OwnerUserID: "alice", CreatedAt: "2026-01-02T00:00:00Z", DesktopMode: desktop.BotDesktopModeIsolated, DesktopType: desktop.BotDesktopTypeAndroidTablet},
	}, LocalBots: []LocalBot{{ID: "lb_1", Owner: "alice", Name: "家里电脑", Device: "windows"}}}
	team := botTeamMetadata(rec, "alice")
	for _, want := range []string{
		"bot_main\t主\ttrue\tcloud\tshared\tlinux",
		"bot_android\t安卓测试员\tfalse\tcloud\tisolated\tandroid_tablet",
		"lb_1\t家里电脑\tfalse\tlocal\tdevice\twindows",
	} {
		if !strings.Contains(team, want) {
			t.Fatalf("team metadata missing %q: %q", want, team)
		}
	}
}

// An install-only delegate is the receiver bot working its own cloud
// desktop: Hub starts it like any other order, without the person.
func TestHubStartsInstallOnlyDelegateWithoutHolding(t *testing.T) {
	svc, f := dispatchFixture(t)
	ctx := context.Background()
	d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "把 APK 覆盖安装到平板上并重跑全部用例"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(f.list()) > 0 })
	notes, _ := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
	if n := findCrossNote(notes, d.ID); n == nil || n.HeldAt != "" {
		t.Fatalf("install-only delegate was held: %+v", n)
	}
}

// The blocked report of a held delegate is mailbox evidence, not a wake:
// waking the sender with it made the bot meta-work the blockage into fresh
// delegates, each held again (TipCalc, 2026-12-04).
func TestHeldDelegateBlockedReportNeverWakes(t *testing.T) {
	svc, f := dispatchFixture(t)
	ctx := context.Background()
	if _, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "删除旧订单", Key: "held-nowake"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		notes, _ := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
		for _, n := range notes {
			if n.Topic == "blocked" {
				return true
			}
		}
		return false
	})
	time.Sleep(150 * time.Millisecond)
	notes, _ := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
	found := false
	for _, n := range notes {
		if n.Topic != "blocked" {
			continue
		}
		found = true
		if n.WokenAt == "" {
			t.Fatalf("blocked report is wake-eligible: %+v", n)
		}
	}
	if !found {
		t.Fatal("no blocked report stored")
	}
	for _, got := range f.list() {
		if strings.Contains(got, "blocked") {
			t.Fatalf("the blocked report woke a bot: %v", got)
		}
	}
}

// A hold is a policy decision, not a permanent state: an install-only
// delegate held under the old policy must release and start once the policy
// stops gating installs, or every team with a pre-upgrade backlog stays
// stuck until the two-hour expiry (Bot 4 无动于衷, 2026-12-04).
func TestHeldInstallDelegateReleasesUnderCurrentPolicy(t *testing.T) {
	svc, f := dispatchFixture(t)
	ctx := context.Background()
	d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "把 APK 安装到平板复测", Key: "release-me"})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate the legacy state: held under the old install gate.
	rec, err := svc.loadForUser(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	for i := range rec.CrossNotes {
		if rec.CrossNotes[i].ID == d.ID {
			rec.CrossNotes[i].HeldAt = "2026-12-04T04:00:00Z"
		}
	}
	_ = svc.save(ctx, "tenant-a", rec)
	svc.mu.Unlock()
	svc.kickDispatch("tenant-a", "alice")
	waitFor(t, func() bool { return len(f.list()) > 0 })
	notes, _ := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
	n := findCrossNote(notes, d.ID)
	if n == nil || n.HeldAt != "" || n.StartedBy != "hub" {
		t.Fatalf("held install delegate did not release: %+v", n)
	}
}

// A payment order stays held under the current policy: policy release never
// un-holds what is still destructive.
func TestHeldPaymentDelegateStaysHeld(t *testing.T) {
	svc, f := dispatchFixture(t)
	ctx := context.Background()
	d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "付款下单买一瓶汽水", Key: "stay-held"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		notes, _ := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
		n := findCrossNote(notes, d.ID)
		return n != nil && n.HeldAt != ""
	})
	time.Sleep(150 * time.Millisecond)
	notes, _ := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
	n := findCrossNote(notes, d.ID)
	if n == nil || n.HeldAt == "" || n.StartedBy == "hub" {
		t.Fatalf("payment delegate must stay held: %+v", n)
	}
	for _, got := range f.list() {
		if got[:len("bot_pub")] == "bot_pub" {
			t.Fatalf("payment delegate started: %v", got)
		}
	}
}

func TestProgressAndRepeatedBlockedReportsDoNotSpamWake(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	d := BotCrossNote{ID: "note_del_1", Kind: "delegate", From: "bot_6", Target: "bot_1"}
	prog := BotCrossNote{ID: "note_p1", Kind: "report", From: "bot_1", Target: "bot_6", Topic: "progress", ReplyTo: d.ID}
	if !progressOrRepeatedBlockedWake([]BotCrossNote{d, prog}, prog, now) {
		t.Fatal("progress report must not wake target")
	}

	b1 := BotCrossNote{ID: "note_b1", Kind: "report", From: "bot_1", Target: "bot_6", Topic: "blocked", ReplyTo: d.ID}
	if progressOrRepeatedBlockedWake([]BotCrossNote{d, b1}, b1, now) {
		t.Fatal("first blocked report on an assignment should wake target")
	}

	b1Woken := b1
	b1Woken.WokenAt = now.Add(-30 * time.Minute).UTC().Format(time.RFC3339)
	b2 := BotCrossNote{ID: "note_b2", Kind: "report", From: "bot_1", Target: "bot_6", Topic: "blocked", ReplyTo: d.ID}
	if !progressOrRepeatedBlockedWake([]BotCrossNote{d, b1Woken, b2}, b2, now) {
		t.Fatal("repeated blocked report inside cooldown must not wake target again")
	}

	if progressOrRepeatedBlockedWake([]BotCrossNote{d, b1Woken, b2}, b2, now.Add(blockedWakeCooldown)) {
		t.Fatal("blocked report after cooldown should be allowed to wake target again")
	}

	done := BotCrossNote{ID: "note_done", Kind: "report", From: "bot_1", Target: "bot_6", Topic: "done", ReplyTo: d.ID}
	if progressOrRepeatedBlockedWake([]BotCrossNote{d, b1Woken, done}, done, now) {
		t.Fatal("terminal done report must still wake target")
	}

	// Blocked report without reply_to or on a new delegate from the same pair
	// must also be suppressed inside blockedWakeCooldown.
	bNoReply := BotCrossNote{ID: "note_b3", Kind: "report", From: "bot_1", Target: "bot_6", Topic: "blocked"}
	if !progressOrRepeatedBlockedWake([]BotCrossNote{d, b1Woken, bNoReply}, bNoReply, now) {
		t.Fatal("repeated blocked report without reply_to inside cooldown must not wake target again")
	}

	// Repeated question (求助) from the same sender->target inside cooldown
	// must not spam wakes either, while the first question still wakes.
	q1 := BotCrossNote{ID: "note_q1", Kind: "report", From: "bot_1", Target: "bot_6", Topic: "question", ReplyTo: d.ID}
	if progressOrRepeatedBlockedWake([]BotCrossNote{d, b1Woken, q1}, q1, now) {
		t.Fatal("first question report should still wake target")
	}
	q1Woken := q1
	q1Woken.WokenAt = now.Add(-15 * time.Minute).UTC().Format(time.RFC3339)
	q2 := BotCrossNote{ID: "note_q2", Kind: "report", From: "bot_1", Target: "bot_6", Topic: "question"}
	if !progressOrRepeatedBlockedWake([]BotCrossNote{d, q1Woken, q2}, q2, now) {
		t.Fatal("repeated question report inside cooldown must not wake target again")
	}

	// Terminal failed report shares topic "blocked" in assignments.go; it must
	// still wake even inside blockedWakeCooldown after a non-terminal block.
	failed := BotCrossNote{ID: "note_fail", Kind: "report", From: "bot_1", Target: "bot_6", Topic: "blocked", State: "failed", ReplyTo: d.ID}
	if progressOrRepeatedBlockedWake([]BotCrossNote{d, b1Woken, failed}, failed, now) {
		t.Fatal("terminal failed report must still wake target")
	}
}

func TestPrepareDelegateFilesCrossUserCollabRef(t *testing.T) {
	bobBot := Bot{
		ID:          "bot_b1",
		OwnerUserID: "bob",
		Name:        "Bot 1",
		DesktopMode: desktop.BotDesktopModeIsolated,
		CreatedAt:   "2026-01-01T00:00:00Z",
	}
	svc := primaryFixture(t, []Bot{bobBot})
	desk := &delegateDesktop{}
	svc.Desktop = desk
	svc.BotFiles = &botfiles.Store{Dir: t.TempDir()}
	t.Cleanup(func() { _ = svc.BotFiles.Close() })

	ctx := context.Background()
	alicePayload := []byte("coast-cycling-flutter-tar-gz-bytes")
	meta, token, err := svc.BotFiles.Create("tenant-a", "alice", "", "", "coast-cycling-flutter.tar.gz", "application/gzip", int64(len(alicePayload)))
	if err != nil {
		t.Fatal(err)
	}
	if meta, err = svc.BotFiles.Append(meta.ID, token, 0, bytes.NewReader(alicePayload)); err != nil {
		t.Fatal(err)
	}

	// Seed an Accepted collaboration invite between alice and bob.
	svc.mu.Lock()
	rec, err := svc.load(ctx, "tenant-a")
	if err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	rec.Collabs = append(rec.Collabs, &CollabInvite{
		ID:           "collab_1",
		FromUserID:   "alice",
		ToUserID:     "bob",
		Status:       CollabAccepted,
		SharedBotIDs: []string{bobBot.ID},
	})
	if err := svc.save(ctx, "tenant-a", rec); err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	svc.mu.Unlock()

	collabNote := BotCrossNote{
		ID:       "note_collab_1",
		Owner:    "bob",
		From:     "bot_a1",
		Target:   bobBot.ID,
		Kind:     "report",
		Topic:    "collab",
		CollabID: "collab_1",
		FromUser: "alice",
		Files: []BotMailFile{
			{Name: "coast-cycling-flutter.tar.gz", MIME: "application/gzip", Size: len(alicePayload), SHA: meta.SHA256, Ref: meta.ID},
		},
	}

	files, err := svc.prepareDelegateFiles(ctx, "tenant-a", "bob", bobBot, collabNote)
	if err != nil {
		t.Fatalf("prepareDelegateFiles for cross-user collab Ref failed: %v", err)
	}
	if len(files) != 1 || len(desk.uploads) != 1 {
		t.Fatalf("expected 1 uploaded file, got files=%+v uploads=%d", files, len(desk.uploads))
	}
	if string(desk.uploads[0].body) != string(alicePayload) {
		t.Fatalf("uploaded bytes mismatch: got %q", string(desk.uploads[0].body))
	}
	if !strings.HasPrefix(files[0].Path, "~/素材/") {
		t.Fatalf("expected ~/素材/ path, got %q", files[0].Path)
	}

	// Non-collab note must NOT be able to read another user's BotFiles Ref.
	nonCollabNote := collabNote
	nonCollabNote.ID = "note_non_collab"
	nonCollabNote.CollabID = ""
	if _, err := svc.prepareDelegateFiles(ctx, "tenant-a", "bob", bobBot, nonCollabNote); err == nil {
		t.Fatal("expected non-collab note to reject another user's BotFiles Ref")
	}

	// Revoked collaboration invite must ALSO reject cross-user BotFiles Ref.
	svc.mu.Lock()
	rec, err = svc.load(ctx, "tenant-a")
	if err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	rec.Collabs[0].Status = CollabRejected
	if err := svc.save(ctx, "tenant-a", rec); err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	svc.mu.Unlock()
	if _, err := svc.prepareDelegateFiles(ctx, "tenant-a", "bob", bobBot, collabNote); err == nil {
		t.Fatal("expected revoked collab note to reject sender's BotFiles Ref")
	}
}
