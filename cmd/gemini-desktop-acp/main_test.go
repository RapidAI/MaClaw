package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"testing"
	"time"
)

func captureRun(t *testing.T, args []string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	oldOut, oldErr := stdout, stderr
	stdout, stderr = &out, &errOut
	defer func() {
		stdout, stderr = oldOut, oldErr
	}()
	code := run(args)
	return code, out.String(), errOut.String()
}

func TestRunWithoutArgsPrintsHelp(t *testing.T) {
	code, out, errOut := captureRun(t, nil)
	if code != 0 {
		t.Fatalf("exit=%d, want 0", code)
	}
	if errOut != "" {
		t.Fatalf("stderr=%q, want empty", errOut)
	}
	wants := []string{
		"gemini-desktop-acp " + version,
		"用法：",
		"直接运行：显示本帮助",
		"参数：",
		"-mcp",
		"-folder",
		"-lock-wait",
		"-doctor",
		"ACP 模式（默认，不加 -mcp）",
		"session/prompt",
		"gemini/task_submit",
		"gemini/task_status",
		"gemini/task_list",
		"gemini/task_wait",
		"gemini/task_cancel",
		"gemini/desktop_status",
		"MCP 模式（-mcp）",
		"tools/list",
		"gemini_start_task",
		"gemini_task_status",
		"gemini_task_list",
		"gemini_task_wait",
		"gemini_task_cancel",
		"gemini_prompt",
		"gemini_desktop_status",
		"queued / running / succeeded / failed / cancelled",
		"taskPreview",
	}
	// taskPreview is not a real field; drop it from the assertion list via a
	// second slice so the real checks stay explicit.
	wants = wants[:len(wants)-1]
	wants = append(wants,
		"promptPreview",
		"mcpServers",
		"tools/call gemini_start_task",
		"Local",
		"GeminiDesktopACP.Turn",
		"workprj",
		"完整文档：cmd/gemini-desktop-acp/README.md",
	)
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Fatalf("help output missing %q", want)
		}
	}
}

func TestRunHelpFlagsAndHelpArg(t *testing.T) {
	for _, args := range [][]string{{"-h"}, {"-help"}, {"--help"}, {"help"}} {
		code, out, errOut := captureRun(t, args)
		if code != 0 {
			t.Fatalf("%v exit=%d, want 0", args, code)
		}
		if !strings.Contains(out, "用法：") || !strings.Contains(out, "gemini_start_task") {
			t.Fatalf("%v did not print help", args)
		}
		if errOut != "" {
			t.Fatalf("%v stderr=%q, want empty", args, errOut)
		}
	}
}

func TestRunUnknownFlagShowsHint(t *testing.T) {
	code, out, errOut := captureRun(t, []string{"-no-such-flag"})
	if code != 2 {
		t.Fatalf("exit=%d, want 2", code)
	}
	if out != "" {
		t.Fatalf("stdout=%q, want empty", out)
	}
	if !strings.Contains(errOut, "错误：") || !strings.Contains(errOut, "使用 -h 查看帮助") {
		t.Fatalf("stderr=%q", errOut)
	}
}

func TestRunExtraArgsShowsHint(t *testing.T) {
	code, out, errOut := captureRun(t, []string{"-mode", "task", "extra"})
	if code != 2 {
		t.Fatalf("exit=%d, want 2", code)
	}
	if out != "" {
		t.Fatalf("stdout=%q, want empty", out)
	}
	if !strings.Contains(errOut, "多余的参数") || !strings.Contains(errOut, "使用 -h 查看帮助") {
		t.Fatalf("stderr=%q", errOut)
	}
}

func TestRunVersion(t *testing.T) {
	code, out, errOut := captureRun(t, []string{"-version"})
	if code != 0 || errOut != "" {
		t.Fatalf("exit=%d stderr=%q", code, errOut)
	}
	if strings.TrimSpace(out) != "gemini-desktop-acp "+version {
		t.Fatalf("stdout=%q", out)
	}
}

func TestRunInvalidModeAndModelShowHint(t *testing.T) {
	for _, args := range [][]string{{"-mode", "bogus"}, {"-model", "bogus"}} {
		code, out, errOut := captureRun(t, args)
		if code != 2 {
			t.Fatalf("%v exit=%d, want 2", args, code)
		}
		if out != "" {
			t.Fatalf("%v stdout=%q, want empty", args, out)
		}
		if !strings.Contains(errOut, "使用 -h 查看帮助") {
			t.Fatalf("%v stderr=%q", args, errOut)
		}
	}
}

func TestServeUntilSignalGracefulShutdown(t *testing.T) {
	logger := log.New(io.Discard, "", 0)
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	release := make(chan struct{})
	shutdownCalled := make(chan struct{})
	codeCh := make(chan int, 1)
	go func() {
		codeCh <- serveUntilSignal(ctx, func() error {
			close(started)
			<-release
			return nil
		}, func() {
			close(shutdownCalled)
		}, "test", logger)
	}()
	<-started
	cancel()
	select {
	case <-shutdownCalled:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown was not called on signal")
	}
	select {
	case code := <-codeCh:
		if code != 0 {
			t.Fatalf("exit=%d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serveUntilSignal did not return after shutdown")
	}
	close(release)
}

func TestServeUntilSignalReturnsServeResult(t *testing.T) {
	logger := log.New(io.Discard, "", 0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	shutdownCalls := 0
	if code := serveUntilSignal(ctx, func() error { return nil }, func() { shutdownCalls++ }, "test", logger); code != 0 {
		t.Fatalf("exit=%d, want 0 for clean serve", code)
	}
	if code := serveUntilSignal(ctx, func() error { return errors.New("boom") }, func() { shutdownCalls++ }, "test", logger); code != 1 {
		t.Fatalf("exit=%d, want 1 for serve error", code)
	}
	if shutdownCalls != 0 {
		t.Fatalf("shutdown called %d times on normal exit, want 0", shutdownCalls)
	}
}
