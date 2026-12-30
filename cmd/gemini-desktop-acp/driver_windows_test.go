//go:build windows

package main

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// TestSidecarRoundTripsUTF8Text pins the sidecar pipe encoding: the Go driver
// writes UTF-8 JSON, and the C# sidecar must decode stdin as UTF-8 no matter
// what the system ANSI/OEM code page is. Reading stdin with the console code
// page (GBK on zh-CN) turned Chinese prompts into mojibake inside Gemini.
func TestSidecarRoundTripsUTF8Text(t *testing.T) {
	if findCscExe() == "" || len(findSidecarRefAssemblies()) < 3 {
		t.Skip("csc.exe or UIAutomation assemblies unavailable")
	}
	d := newSidecarDriver()
	defer func() { _ = d.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	text := "请只回复两行：第一行 OK，第二行 DONE。不要调用任何工具。中文✓"
	var res struct {
		Text string `json:"text"`
	}
	if err := d.call(ctx, "echo", map[string]any{"text": text}, &res); err != nil {
		t.Fatalf("sidecar echo: %v", err)
	}
	if res.Text != text {
		t.Fatalf("echo mismatch:\n got: %q\nwant: %q", res.Text, text)
	}
}

// TestSidecarRetriesReadOnlyOpAfterProcessDies pins the crash-recovery path:
// when the sidecar process dies between calls, a read-only op (echo here) must
// transparently start a fresh sidecar and answer instead of failing the turn.
func TestClipTextKeepsValidUTF8(t *testing.T) {
	s := strings.Repeat("中文", 200) // 1200 bytes, 400 runes
	got := clipText(s, 301)
	if !utf8.ValidString(got) {
		t.Fatalf("clipText produced invalid UTF-8: %q", got)
	}
	if !strings.HasSuffix(got, "…") || len(got) > 301+len("…") {
		t.Fatalf("clipText len=%d value=%q", len(got), got)
	}
	if short := clipText("  abc  ", 10); short != "abc" {
		t.Fatalf("short clip=%q, want abc", short)
	}
}

func TestSidecarRetriesReadOnlyOpAfterProcessDies(t *testing.T) {
	if findCscExe() == "" || len(findSidecarRefAssemblies()) < 3 {
		t.Skip("csc.exe or UIAutomation assemblies unavailable")
	}
	d := newSidecarDriver()
	defer func() { _ = d.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	var res struct {
		Text string `json:"text"`
	}
	if err := d.call(ctx, "echo", map[string]any{"text": "before"}, &res); err != nil {
		t.Fatalf("initial echo: %v", err)
	}
	// Kill the sidecar behind the driver's back to simulate a crash.
	d.mu.Lock()
	if d.cmd != nil && d.cmd.Process != nil {
		_ = d.cmd.Process.Kill()
	}
	d.mu.Unlock()
	time.Sleep(150 * time.Millisecond)

	res.Text = ""
	if err := d.call(ctx, "echo", map[string]any{"text": "after"}, &res); err != nil {
		t.Fatalf("echo after sidecar death should retry on a fresh sidecar: %v", err)
	}
	if res.Text != "after" {
		t.Fatalf("echo after retry=%q, want after", res.Text)
	}
}

func TestSidecarRetryableOpsStayReadOnly(t *testing.T) {
	for _, op := range []string{"ping", "echo", "status", "folder_menu", "reply_text", "clip_get"} {
		if !sidecarRetryableOp(op) {
			t.Fatalf("%s should be retryable", op)
		}
	}
	for _, op := range []string{"send_click", "stop_click", "composer_set", "folder_choose", "folder_add", "select_mode", "select_model", "new_chat", "clip_set", "copy_latest"} {
		if sidecarRetryableOp(op) {
			t.Fatalf("%s must never be replayed automatically", op)
		}
	}
}
