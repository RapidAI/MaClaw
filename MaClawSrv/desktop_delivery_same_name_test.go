package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// A report delivered under one name is one report. Handing over a second
// copy under the same name is the repeated output the person complained
// about: the file was rebuilt from scratch and arrived with different bytes
// (Bot 1, 2026-12-10: 北京今日天气报告_2026-12-10.pdf four times, 132617 /
// 124056 / 65389 / 80531 bytes).
func TestDesktopDeliveryRefusesASecondCopyOfTheSameNameInOneChat(t *testing.T) {
	store, err := agentservice.NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	bindDesktopSteps(store)
	defer bindDesktopSteps(nil)

	scope := agentruntime.Scope{RunID: "run-2", SessionID: "sess-1", TenantID: "t", UserID: "u", InstanceID: "i"}
	// The first copy already reached the person in an earlier run of the
	// same chat.
	const path = "/home/desktop/Desktop/北京今日天气报告_2026-12-10.pdf"
	if err := store.RecordDesktopDeliveryPublishedPath("run-1", "fp-old", "北京今日天气报告_2026-12-10.pdf", path, "sess-1"); err != nil {
		t.Fatal(err)
	}

	ctx, slot := withDesktopShotSlot(context.Background())
	out, err := deliverHeldBytes(ctx, scope, "北京今日天气报告_2026-12-10.pdf", "application/pdf", []byte("%PDF-1.4 rebuilt"), "", path)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(out, "已经交付过一次") {
		t.Fatalf("the second copy must be refused: %q", out)
	}
	// The text ends up in the person's chat: a cloud path there is a path
	// the person cannot open.
	if strings.Contains(out, path) {
		t.Fatalf("the reply must not carry the cloud path: %q", out)
	}
	if len(slot.files) != 0 {
		t.Fatalf("a second copy was attached: %d", len(slot.files))
	}
}

// Another name is another file: it is delivered normally.
func TestDesktopDeliveryDeliversAnotherNameInTheSameChat(t *testing.T) {
	store, err := agentservice.NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	bindDesktopSteps(store)
	defer bindDesktopSteps(nil)

	scope := agentruntime.Scope{RunID: "run-3", SessionID: "sess-1", TenantID: "t", UserID: "u", InstanceID: "i"}
	if err := store.RecordDesktopDeliveryPublishedPath("run-1", "fp-old", "北京今日天气报告_2026-12-10.pdf", "/home/desktop/Desktop/北京今日天气报告_2026-12-10.pdf", "sess-1"); err != nil {
		t.Fatal(err)
	}

	ctx, slot := withDesktopShotSlot(context.Background())
	out, err := deliverHeldBytes(ctx, scope, "上海明日出行提示.txt", "text/plain", []byte("plain text"), "", "/home/desktop/Desktop/上海明日出行提示.txt")
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(out, "Delivered") {
		t.Fatalf("out=%q", out)
	}
	if len(slot.files) != 1 {
		t.Fatalf("the file must be attached: %d", len(slot.files))
	}
}

// The delivery receipt must not carry the cloud path: this text ends up in
// the person's chat. The path lives in the ledger instead.
func TestDesktopDeliveryReceiptHasNoCloudPath(t *testing.T) {
	const path = "/home/desktop/Desktop/北京今日天气报告_2026-12-10.pdf"
	text := desktopDeliveredWithEvidence("北京今日天气报告_2026-12-10.pdf", 90072, []byte("%PDF-1.4 weather"))
	if strings.Contains(text, path) || strings.Contains(text, "/home/desktop") {
		t.Fatalf("text=%q", text)
	}
}
