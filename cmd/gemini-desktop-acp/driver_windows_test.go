//go:build windows

package main

import (
	"context"
	"testing"
	"time"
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
