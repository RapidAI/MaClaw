package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

const inboundVideo = "北京三里屯优衣库-up-mx9en2l0-98sms6hk.mp4"

func inboundPlacement(words string) string {
	return words + "\n\n[素材]\n- ~/素材/Bot 6/" + inboundVideo
}

func TestDesktopTurnMaterialPaths(t *testing.T) {
	got := desktopTurnMaterialPaths(inboundPlacement("把这个视频发到macmini的桌面上"))
	if len(got) != 1 || got[0] != "~/素材/Bot 6/"+inboundVideo {
		t.Fatalf("paths = %#v", got)
	}
	// A resumed goal appends text after the list. The paths stay inputs.
	wrapped := inboundPlacement("把这个视频发到macmini的桌面上") + "\n用户这次说：继续"
	if again := desktopTurnMaterialPaths(wrapped); len(again) != 1 {
		t.Fatalf("wrapped paths = %#v", again)
	}
	for _, no := range []string{
		"把这个视频发到macmini的桌面上",
		"普通消息\n[素材]\n- /etc/passwd",
		"x[素材]\n- ~/素材/Bot 6/" + inboundVideo,
	} {
		if paths := desktopTurnMaterialPaths(no); len(paths) != 0 {
			t.Errorf("not a material list: %q -> %#v", no, paths)
		}
	}
	if base := desktopMaterialBase(`"C:\clips\` + inboundVideo + `"`); base != inboundVideo {
		t.Fatalf("base = %q", base)
	}
}

func TestDeliverSkipsTheAttachedMaterial(t *testing.T) {
	name := inboundVideo
	for _, words := range []string{
		"把这个视频发到macmini的桌面上",
		"send it to the mac mini desktop",
		"把这个视频发给我",
	} {
		ctx, slot := withDesktopShotSlot(context.Background())
		noteDesktopRequest(slot, inboundPlacement(words))
		got, err := deliverHeldBytes(ctx, agentruntime.Scope{}, name, "video/mp4", []byte("video-bytes"), "", "")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, "NOT ATTACHED") || strings.Contains(got, "Delivered") || strings.Contains(got, "separate message") {
			t.Fatalf("%q got %q", words, got)
		}
		slot.mu.Lock()
		n := len(slot.files)
		slot.mu.Unlock()
		if n != 0 {
			t.Fatalf("%q attached %d files", words, n)
		}
	}
}

func TestDeliverKeepsAnOlderFileThePersonAskedFor(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, "把上周的视频发给我")
	name := inboundVideo
	got, err := deliverHeldBytes(ctx, agentruntime.Scope{}, name, "video/mp4", []byte("video-bytes"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "Delivered "+name) {
		t.Fatalf("got %q", got)
	}
	slot.mu.Lock()
	n := len(slot.files)
	slot.mu.Unlock()
	if n != 1 {
		t.Fatalf("files = %d", n)
	}
}

func TestDeliverKeepsAFileTheRunMade(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	got, err := deliverHeldBytes(ctx, agentruntime.Scope{}, "notes.txt", "text/plain", []byte("done"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "Delivered notes.txt") {
		t.Fatalf("got %q", got)
	}
}

func TestDeliverInboundEchoNeedsTheAttachmentList(t *testing.T) {
	ctx, _ := withDesktopShotSlot(context.Background())
	if _, skip := desktopSkipInboundEcho(ctx, inboundVideo, ""); skip {
		t.Fatal("an unrecorded request skipped the upload")
	}
	if _, skip := desktopSkipInboundEcho(context.Background(), inboundVideo, ""); skip {
		t.Fatal("a turn with no slot skipped the upload")
	}
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	copied := "/home/desktop/素材/Bot 6/" + inboundVideo
	if _, skip := desktopSkipInboundEcho(ctx, "", copied); !skip {
		t.Fatal("the container path of the attached file was delivered")
	}
	if _, skip := desktopSkipInboundEcho(ctx, "video.mp4", "/tmp/video.mp4"); skip {
		t.Fatal("a file this run named itself was treated as the attachment")
	}
}

func TestDeliverSkipsAttachedMaterialBeforeReadingIt(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	prevBash := desktopDeliverLargeBash
	desktopDeliverLargeBash = func(context.Context, agentruntime.Scope, string) (string, error) {
		t.Fatal("the attached file was read in order to deliver it")
		return "", nil
	}
	t.Cleanup(func() { desktopDeliverLargeBash = prevBash })
	prevFile := desktopRemoteFile
	desktopRemoteFile = func(context.Context, string, string, string, string, string, string, string) (string, error) {
		t.Fatal("the attached file was fetched as a declared output")
		return "", nil
	}
	t.Cleanup(func() { desktopRemoteFile = prevFile })

	resolved := "/home/desktop/Desktop/" + inboundVideo
	got, err := deliverDesktopLargeAtItem(ctx, agentruntime.Scope{}, resolved, inboundVideo, 1, "")
	if err != nil || !strings.Contains(got, "NOT ATTACHED") {
		t.Fatalf("large deliver %q %v", got, err)
	}
	noteDesktopOutput(ctx, "/home/desktop/Desktop/"+inboundVideo)
	slot.mu.Lock()
	noted := len(slot.outputs)
	slot.mu.Unlock()
	if noted != 1 {
		t.Fatalf("declared output was not recorded: %d", noted)
	}
	msg := &agentservice.Message{}
	n, err := autoDeliverReplyFiles(ctx, agentruntime.Scope{UserID: "alice::desk::bot_a"}, msg)
	if err != nil || n != 0 || len(msg.Attachments) != 0 {
		t.Fatalf("auto deliver n=%d err=%v attachments=%v", n, err, msg.Attachments)
	}
}

func restoreMaterialMeasure(t *testing.T) {
	t.Helper()
	prevSize, prevHash := desktopFileSizeFn, desktopFileHashFn
	t.Cleanup(func() {
		desktopFileSizeFn, desktopFileHashFn = prevSize, prevHash
	})
}

func TestDeliverLabelDoesNotHideANewFile(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	restoreMaterialMeasure(t)
	desktopFileSizeFn = func(context.Context, agentruntime.Scope, string) (int64, bool) {
		t.Fatal("the stored name was measured instead of recognized")
		return 0, false
	}
	if _, skip := desktopSkipInboundEcho(ctx, inboundVideo, ""); !skip {
		t.Fatal("the attachment name was delivered")
	}
	summary := "/home/desktop/work/summary.pdf"
	if _, skip := desktopSkipInboundEcho(ctx, inboundVideo, summary); skip {
		t.Fatal("the download name hid a different file")
	}
	desktopFileSizeFn = func(context.Context, agentruntime.Scope, string) (int64, bool) {
		return 0, false
	}
	got, err := deliverHeldBytes(ctx, agentruntime.Scope{}, inboundVideo, "application/pdf", []byte("%PDF-1.4 summary"), "", summary)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "NOT ATTACHED") || !strings.Contains(got, "Delivered") {
		t.Fatalf("got %q", got)
	}
	slot.mu.Lock()
	n := len(slot.files)
	slot.mu.Unlock()
	if n != 1 {
		t.Fatalf("files = %d", n)
	}
}

func TestDeliverSkipsARenamedCopyOfTheAttachment(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	restoreMaterialMeasure(t)
	material, err := desktop.ContainerPath("~/素材/Bot 6/" + inboundVideo)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("same-video-bytes")
	sum := sha256.Sum256(payload)
	hash := hex.EncodeToString(sum[:])
	desktopFileSizeFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (int64, bool) {
		if resolved != material {
			t.Fatalf("sized %s", resolved)
		}
		return int64(len(payload)), true
	}
	desktopFileHashFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (string, bool) {
		if resolved != material {
			t.Fatalf("hashed %s", resolved)
		}
		return hash, true
	}
	got, err := deliverHeldBytes(ctx, agentruntime.Scope{}, "clip.mp4", "video/mp4", payload, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "NOT ATTACHED") || !strings.Contains(got, inboundVideo) || strings.Contains(got, "Delivered") || strings.Contains(got, "separate message") {
		t.Fatalf("got %q", got)
	}
	slot.mu.Lock()
	n := len(slot.files)
	slot.mu.Unlock()
	if n != 0 {
		t.Fatalf("attached %d", n)
	}
}

func TestDeliverKeepsADifferentFileOfTheSameSize(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	restoreMaterialMeasure(t)
	payload := []byte("same-video-bytes")
	desktopFileSizeFn = func(context.Context, agentruntime.Scope, string) (int64, bool) {
		return int64(len(payload)), true
	}
	desktopFileHashFn = func(context.Context, agentruntime.Scope, string) (string, bool) {
		return strings.Repeat("ab", 32), true
	}
	got, err := deliverHeldBytes(ctx, agentruntime.Scope{}, "clip.mp4", "video/mp4", payload, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "NOT ATTACHED") || !strings.Contains(got, "Delivered clip.mp4") {
		t.Fatalf("got %q", got)
	}
	slot.mu.Lock()
	n := len(slot.files)
	slot.mu.Unlock()
	if n != 1 {
		t.Fatalf("files = %d", n)
	}
}

func TestDeliverSkipsRenamedCopyBeforeReadingIt(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	restoreMaterialMeasure(t)
	material, err := desktop.ContainerPath("~/素材/Bot 6/" + inboundVideo)
	if err != nil {
		t.Fatal(err)
	}
	copied := "/tmp/video.mp4"
	const size int64 = 6772455
	const hash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	desktopFileSizeFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (int64, bool) {
		if resolved != material && resolved != copied {
			t.Fatalf("sized %s", resolved)
		}
		return size, true
	}
	desktopFileHashFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (string, bool) {
		if resolved != material && resolved != copied {
			t.Fatalf("hashed %s", resolved)
		}
		return hash, true
	}
	prevFile := desktopRemoteFile
	desktopRemoteFile = func(context.Context, string, string, string, string, string, string, string) (string, error) {
		t.Fatal("the renamed copy was read in order to deliver it")
		return "", nil
	}
	t.Cleanup(func() { desktopRemoteFile = prevFile })
	prevBash := desktopDeliverLargeBash
	desktopDeliverLargeBash = func(context.Context, agentruntime.Scope, string) (string, error) {
		t.Fatal("the renamed copy was split in order to deliver it")
		return "", nil
	}
	t.Cleanup(func() { desktopDeliverLargeBash = prevBash })

	got, err := deliverDesktopPath(ctx, agentruntime.Scope{}, copied, "clip.mp4", "")
	if err != nil || !strings.Contains(got, "NOT ATTACHED") || !strings.Contains(got, inboundVideo) || strings.Contains(got, "Delivered") {
		t.Fatalf("deliver %q %v", got, err)
	}
}

func TestDeliverProceedsWhenTheMaterialCannotBeMeasured(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	restoreMaterialMeasure(t)
	desktopFileSizeFn = func(context.Context, agentruntime.Scope, string) (int64, bool) {
		return 0, false
	}
	desktopFileHashFn = func(context.Context, agentruntime.Scope, string) (string, bool) {
		t.Fatal("a failed size still hashed the material")
		return "", false
	}
	got, err := deliverHeldBytes(ctx, agentruntime.Scope{}, "clip.mp4", "video/mp4", []byte("new-file"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "NOT ATTACHED") || !strings.Contains(got, "Delivered clip.mp4") {
		t.Fatalf("got %q", got)
	}
}

func TestDeliverDoesNotMeasureAPathOutsideMaterials(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, "看这个\n\n[素材]\n- ~/素材/../../etc/passwd")
	restoreMaterialMeasure(t)
	desktopFileSizeFn = func(context.Context, agentruntime.Scope, string) (int64, bool) {
		t.Fatal("a path outside ~/素材 was measured")
		return 0, false
	}
	got, err := deliverHeldBytes(ctx, agentruntime.Scope{}, "notes.txt", "text/plain", []byte("done"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "NOT ATTACHED") || !strings.Contains(got, "Delivered notes.txt") {
		t.Fatalf("got %q", got)
	}
	// The unresolvable line's base name is passwd. That is not an identity,
	// so a new file of that name is still delivered, and still not statted.
	got, err = deliverHeldBytes(ctx, agentruntime.Scope{}, "passwd", "text/plain", []byte("secret"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "NOT ATTACHED") || !strings.Contains(got, "Delivered passwd") {
		t.Fatalf("passwd %q", got)
	}
}

func TestMaterialMeasureParsers(t *testing.T) {
	if n, ok := parseStatSize("6772455\n"); !ok || n != 6772455 {
		t.Fatalf("size %d %v", n, ok)
	}
	if _, ok := parseStatSize("nope"); ok {
		t.Fatal("a word was a size")
	}
	hash := strings.Repeat("ab", 32)
	got, ok := parseSHA256(hash + "  /home/desktop/素材/Bot 6/a.mp4\n")
	if !ok || got != hash {
		t.Fatalf("hash %q %v", got, ok)
	}
	if _, ok := parseSHA256("abc"); ok {
		t.Fatal("a short token was a hash")
	}
}

func TestMaterialBytesProbeStaysOffWithoutAChannel(t *testing.T) {
	prev := desktopRemoteBash
	desktopRemoteBash = nil
	t.Cleanup(func() { desktopRemoteBash = prev })
	if desktopMaterialProbeReady(context.Background()) {
		t.Fatal("a test process probed the desktop")
	}
	if desktopHubClientFromEnv() == nil {
		ctx := context.WithValue(context.Background(), desktopCloudKey{}, true)
		if desktopMaterialChannelReady(ctx) {
			t.Fatal("a cloud desktop with no client has a measure path")
		}
		if !desktopMaterialChannelReady(context.Background()) {
			t.Fatal("a local desktop has no measure path")
		}
	}
	if _, ok := desktopFileSizeLive(context.Background(), agentruntime.Scope{}, "/tmp/x"); ok {
		t.Fatal("size was read")
	}
	if _, ok := desktopFileHashLive(context.Background(), agentruntime.Scope{}, "/tmp/x"); ok {
		t.Fatal("hash was read")
	}
}

func TestDeliverKeepsRewrittenBytesThatReuseTheAttachmentName(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	restoreMaterialMeasure(t)
	material, err := desktop.ContainerPath("~/素材/Bot 6/" + inboundVideo)
	if err != nil {
		t.Fatal(err)
	}
	desktopFileSizeFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (int64, bool) {
		if resolved != material {
			t.Fatalf("sized %s", resolved)
		}
		return 6772455, true
	}
	desktopFileHashFn = func(context.Context, agentruntime.Scope, string) (string, bool) {
		t.Fatal("a different size still hashed the attachment")
		return "", false
	}
	raw := []byte("rewritten summary")
	got, err := deliverHeldBytes(ctx, agentruntime.Scope{}, inboundVideo, "text/plain", raw, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "NOT ATTACHED") || !strings.Contains(got, "Delivered "+inboundVideo) {
		t.Fatalf("got %q", got)
	}
	slot.mu.Lock()
	n := len(slot.files)
	slot.mu.Unlock()
	if n != 1 {
		t.Fatalf("files = %d", n)
	}
}

func TestDeliverKeepsSameSizeBytesThatAreNotTheAttachment(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	restoreMaterialMeasure(t)
	payload := []byte("same-video-bytes")
	desktopFileSizeFn = func(context.Context, agentruntime.Scope, string) (int64, bool) {
		return int64(len(payload)), true
	}
	desktopFileHashFn = func(context.Context, agentruntime.Scope, string) (string, bool) {
		return strings.Repeat("cd", 32), true
	}
	got, err := deliverHeldBytes(ctx, agentruntime.Scope{}, inboundVideo, "video/mp4", payload, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "NOT ATTACHED") || !strings.Contains(got, "Delivered "+inboundVideo) {
		t.Fatalf("got %q", got)
	}
}

func TestDeliverKeepsARewrittenFileThatKeepsTheAttachmentName(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	restoreMaterialMeasure(t)
	material, err := desktop.ContainerPath("~/素材/Bot 6/" + inboundVideo)
	if err != nil {
		t.Fatal(err)
	}
	rewritten := "/home/desktop/Desktop/" + inboundVideo
	raw := []byte("rewritten summary")
	desktopFileSizeFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (int64, bool) {
		switch resolved {
		case material:
			return 6772455, true
		case rewritten:
			return int64(len(raw)), true
		default:
			t.Fatalf("sized %s", resolved)
			return 0, false
		}
	}
	desktopFileHashFn = func(context.Context, agentruntime.Scope, string) (string, bool) {
		t.Fatal("a different size still hashed the attachment")
		return "", false
	}
	prevFile := desktopRemoteFile
	desktopRemoteFile = func(context.Context, string, string, string, string, string, string, string) (string, error) {
		return base64.StdEncoding.EncodeToString(raw), nil
	}
	t.Cleanup(func() { desktopRemoteFile = prevFile })

	got, err := deliverDesktopPath(ctx, agentruntime.Scope{}, rewritten, inboundVideo, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "NOT ATTACHED") || !strings.Contains(got, "Delivered "+inboundVideo) {
		t.Fatalf("got %q", got)
	}
}

func TestDeliverSkipsTheSameNameOnlyWhenTheBytesMatch(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	restoreMaterialMeasure(t)
	material, err := desktop.ContainerPath("~/素材/Bot 6/" + inboundVideo)
	if err != nil {
		t.Fatal(err)
	}
	copied := "/home/desktop/Desktop/" + inboundVideo
	const hash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	desktopFileSizeFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (int64, bool) {
		if resolved != material && resolved != copied {
			t.Fatalf("sized %s", resolved)
		}
		return 6772455, true
	}
	desktopFileHashFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (string, bool) {
		if resolved != material && resolved != copied {
			t.Fatalf("hashed %s", resolved)
		}
		return hash, true
	}
	prevFile := desktopRemoteFile
	desktopRemoteFile = func(context.Context, string, string, string, string, string, string, string) (string, error) {
		t.Fatal("the same bytes were read in order to deliver them")
		return "", nil
	}
	t.Cleanup(func() { desktopRemoteFile = prevFile })
	prevBash := desktopDeliverLargeBash
	desktopDeliverLargeBash = func(context.Context, agentruntime.Scope, string) (string, error) {
		t.Fatal("the same bytes were split in order to deliver them")
		return "", nil
	}
	t.Cleanup(func() { desktopDeliverLargeBash = prevBash })

	got, err := deliverDesktopPath(ctx, agentruntime.Scope{}, copied, "", "")
	if err != nil || !strings.Contains(got, "NOT ATTACHED") || strings.Contains(got, "Delivered") {
		t.Fatalf("deliver %q %v", got, err)
	}
}

func TestDeliverSkipsTheAttachmentPathWithoutMeasuringItAgainstItself(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	restoreMaterialMeasure(t)
	desktopFileSizeFn = func(context.Context, agentruntime.Scope, string) (int64, bool) {
		t.Fatal("the attachment path was measured against itself")
		return 0, false
	}
	prevFile := desktopRemoteFile
	desktopRemoteFile = func(context.Context, string, string, string, string, string, string, string) (string, error) {
		t.Fatal("the attachment path was read in order to deliver it")
		return "", nil
	}
	t.Cleanup(func() { desktopRemoteFile = prevFile })
	copied := "/home/desktop/素材/Bot 6/" + inboundVideo
	got, err := deliverDesktopPath(ctx, agentruntime.Scope{}, copied, "", "")
	if err != nil || !strings.Contains(got, "NOT ATTACHED") || strings.Contains(got, "Delivered") {
		t.Fatalf("deliver %q %v", got, err)
	}
}

func armMaterialProbe(t *testing.T) {
	t.Helper()
	prev := desktopRemoteBash
	desktopRemoteBash = func(context.Context, string, string, string) (string, error) {
		t.Fatal("the material probe ran bash")
		return "", nil
	}
	t.Cleanup(func() { desktopRemoteBash = prev })
}

func TestMaterialSnapshotStaysOffWithoutAChannel(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	prev := desktopRemoteBash
	desktopRemoteBash = nil
	t.Cleanup(func() { desktopRemoteBash = prev })
	restoreMaterialMeasure(t)
	desktopFileSizeFn = func(context.Context, agentruntime.Scope, string) (int64, bool) {
		t.Fatal("snapshot probed without a channel")
		return 0, false
	}
	desktopSnapshotTurnMaterials(ctx, agentruntime.Scope{})
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.origins != nil || slot.originsReady {
		t.Fatalf("origins %+v ready %v", slot.origins, slot.originsReady)
	}
}

func TestMaterialSnapshotRecordsTheAttachment(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	armMaterialProbe(t)
	restoreMaterialMeasure(t)
	material, err := desktop.ContainerPath("~/素材/Bot 6/" + inboundVideo)
	if err != nil {
		t.Fatal(err)
	}
	const hash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	desktopFileSizeFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (int64, bool) {
		if resolved != material {
			t.Fatalf("sized %s", resolved)
		}
		return 6772455, true
	}
	hashed := 0
	desktopFileHashFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (string, bool) {
		hashed++
		if resolved != material {
			t.Fatalf("hashed %s", resolved)
		}
		return hash, true
	}
	desktopSnapshotTurnMaterials(ctx, agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "i"})
	desktopFileSizeFn = func(context.Context, agentruntime.Scope, string) (int64, bool) {
		t.Fatal("the snapshot ran twice")
		return 0, false
	}
	desktopSnapshotTurnMaterials(ctx, agentruntime.Scope{})
	slot.mu.Lock()
	rec, ok := slot.origins[material]
	ready := slot.originsReady
	measures := len(slot.measures)
	slot.mu.Unlock()
	if !ready || !ok || !rec.sizeOK || rec.size != 6772455 || !rec.hashOK || rec.hash != hash || hashed != 1 || measures != 0 {
		t.Fatalf("origin %+v ok %v ready %v hashed %d measures %d", rec, ok, ready, hashed, measures)
	}
}

func TestMaterialSnapshotSkipsHashAboveTheCap(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	armMaterialProbe(t)
	restoreMaterialMeasure(t)
	material, err := desktop.ContainerPath("~/素材/Bot 6/" + inboundVideo)
	if err != nil {
		t.Fatal(err)
	}
	const size = desktopMaterialOriginHashMax + 1
	desktopFileSizeFn = func(context.Context, agentruntime.Scope, string) (int64, bool) {
		return size, true
	}
	desktopFileHashFn = func(context.Context, agentruntime.Scope, string) (string, bool) {
		t.Fatal("a file over the cap was hashed")
		return "", false
	}
	desktopSnapshotTurnMaterials(ctx, agentruntime.Scope{})
	slot.mu.Lock()
	rec := slot.origins[material]
	slot.mu.Unlock()
	if !rec.sizeOK || rec.size != size || rec.hashOK || rec.hash != "" {
		t.Fatalf("origin %+v", rec)
	}
}

func TestDeliverKeepsAnInPlaceRewriteOfTheAttachment(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	restoreMaterialMeasure(t)
	material, err := desktop.ContainerPath("~/素材/Bot 6/" + inboundVideo)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte("rewritten summary")
	desktopRememberOrigin(ctx, material, desktopMeasuredFile{
		size: 6772455, sizeOK: true, hash: strings.Repeat("ab", 32), hashOK: true,
	})
	desktopFileSizeFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (int64, bool) {
		if resolved != material {
			t.Fatalf("sized %s", resolved)
		}
		return int64(len(raw)), true
	}
	desktopFileHashFn = func(context.Context, agentruntime.Scope, string) (string, bool) {
		t.Fatal("a different size still hashed the attachment")
		return "", false
	}
	prevFile := desktopRemoteFile
	desktopRemoteFile = func(context.Context, string, string, string, string, string, string, string) (string, error) {
		return base64.StdEncoding.EncodeToString(raw), nil
	}
	t.Cleanup(func() { desktopRemoteFile = prevFile })

	got, err := deliverDesktopPath(ctx, agentruntime.Scope{}, material, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "NOT ATTACHED") || !strings.Contains(got, "Delivered "+inboundVideo) {
		t.Fatalf("got %q", got)
	}
}

func TestDeliverSkipsAMovedCopyThatMatchesTheOrigin(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	restoreMaterialMeasure(t)
	material, err := desktop.ContainerPath("~/素材/Bot 6/" + inboundVideo)
	if err != nil {
		t.Fatal(err)
	}
	copied := "/tmp/clip.mp4"
	const hash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	desktopRememberOrigin(ctx, material, desktopMeasuredFile{size: 6772455, sizeOK: true, hash: hash, hashOK: true})
	desktopFileSizeFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (int64, bool) {
		if resolved == material {
			t.Fatal("the moved source was statted")
		}
		if resolved != copied {
			t.Fatalf("sized %s", resolved)
		}
		return 6772455, true
	}
	desktopFileHashFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (string, bool) {
		if resolved == material {
			t.Fatal("the moved source was hashed")
		}
		if resolved != copied {
			t.Fatalf("hashed %s", resolved)
		}
		return hash, true
	}
	prevFile := desktopRemoteFile
	desktopRemoteFile = func(context.Context, string, string, string, string, string, string, string) (string, error) {
		t.Fatal("the moved copy was read in order to deliver it")
		return "", nil
	}
	t.Cleanup(func() { desktopRemoteFile = prevFile })
	prevBash := desktopDeliverLargeBash
	desktopDeliverLargeBash = func(context.Context, agentruntime.Scope, string) (string, error) {
		t.Fatal("the moved copy was split in order to deliver it")
		return "", nil
	}
	t.Cleanup(func() { desktopDeliverLargeBash = prevBash })

	got, err := deliverDesktopPath(ctx, agentruntime.Scope{}, copied, "clip.mp4", "")
	if err != nil || !strings.Contains(got, "NOT ATTACHED") || !strings.Contains(got, inboundVideo) || strings.Contains(got, "Delivered") {
		t.Fatalf("deliver %q %v", got, err)
	}
}

func TestDeliverSkipsTheAttachmentPathWhenTheOriginStillMatches(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	restoreMaterialMeasure(t)
	material, err := desktop.ContainerPath("~/素材/Bot 6/" + inboundVideo)
	if err != nil {
		t.Fatal(err)
	}
	const hash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	desktopRememberOrigin(ctx, material, desktopMeasuredFile{size: 6772455, sizeOK: true, hash: hash, hashOK: true})
	desktopFileSizeFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (int64, bool) {
		if resolved != material {
			t.Fatalf("sized %s", resolved)
		}
		return 6772455, true
	}
	desktopFileHashFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (string, bool) {
		if resolved != material {
			t.Fatalf("hashed %s", resolved)
		}
		return hash, true
	}
	prevFile := desktopRemoteFile
	desktopRemoteFile = func(context.Context, string, string, string, string, string, string, string) (string, error) {
		t.Fatal("the unchanged attachment was read in order to deliver it")
		return "", nil
	}
	t.Cleanup(func() { desktopRemoteFile = prevFile })

	got, err := deliverDesktopPath(ctx, agentruntime.Scope{}, material, "", "")
	if err != nil || !strings.Contains(got, "NOT ATTACHED") || strings.Contains(got, "Delivered") {
		t.Fatalf("deliver %q %v", got, err)
	}
}

func TestDeliverSkipsARenamedCopyFromTheTurnStartSnapshot(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopRequest(slot, inboundPlacement("把这个视频发到macmini的桌面上"))
	armMaterialProbe(t)
	restoreMaterialMeasure(t)
	material, err := desktop.ContainerPath("~/素材/Bot 6/" + inboundVideo)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte("same-video-bytes")
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])
	desktopFileSizeFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (int64, bool) {
		if resolved != material {
			t.Fatalf("sized %s", resolved)
		}
		return int64(len(raw)), true
	}
	desktopFileHashFn = func(_ context.Context, _ agentruntime.Scope, resolved string) (string, bool) {
		if resolved != material {
			t.Fatalf("hashed %s", resolved)
		}
		return hash, true
	}
	desktopSnapshotTurnMaterials(ctx, agentruntime.Scope{})
	desktopFileSizeFn = func(context.Context, agentruntime.Scope, string) (int64, bool) {
		t.Fatal("the snapshot source was measured again at deliver time")
		return 0, false
	}
	desktopFileHashFn = func(context.Context, agentruntime.Scope, string) (string, bool) {
		t.Fatal("the snapshot source was hashed again at deliver time")
		return "", false
	}
	got, err := deliverHeldBytes(ctx, agentruntime.Scope{}, "clip.mp4", "video/mp4", raw, "", "")
	if err != nil || !strings.Contains(got, "NOT ATTACHED") || !strings.Contains(got, inboundVideo) || strings.Contains(got, "Delivered") {
		t.Fatalf("deliver %q %v", got, err)
	}
}
