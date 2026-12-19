package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

const (
	stdioHelperMarkerEnv        = "GO_WANT_MCP_STDIO_HELPER"
	stdioHelperIgnoreEOF        = "MCP_STDIO_HELPER_IGNORE_EOF"
	stdioHelperSpawnGrandchild  = "MCP_STDIO_HELPER_SPAWN_GRANDCHILD"
	stdioHelperGrandchildMarker = "MCP_STDIO_HELPER_GRANDCHILD"
	stdioHelperSlowInitialize   = "MCP_STDIO_HELPER_SLOW_INITIALIZE"
)

func stdioTestConfig(t *testing.T, extraEnv map[string]string) StdioConfig {
	t.Helper()
	self, err := os.Executable()
	if err != nil || strings.TrimSpace(self) == "" {
		t.Skip("os.Executable unavailable")
	}
	env := map[string]string{stdioHelperMarkerEnv: "1"}
	for k, v := range extraEnv {
		env[k] = v
	}
	work := t.TempDir()
	t.Setenv("MACLAW_MCP_SPAWN_TRUST_DIRS", work)
	return StdioConfig{
		Name:       "stdio-transport-test",
		Command:    self,
		Args:       []string{"-test.run=^TestStdioTransportHelperProcess$"},
		Env:        env,
		WorkingDir: work,
	}
}

func cloneStdioConfigForTest(in StdioConfig) StdioConfig {
	out := in
	out.Args = append([]string(nil), in.Args...)
	if in.Env != nil {
		out.Env = make(map[string]string, len(in.Env))
		for k, v := range in.Env {
			out.Env[k] = v
		}
	}
	return out
}

func startStdioTestTransport(t *testing.T, cfg StdioConfig) *StdioTransport {
	t.Helper()
	tr := NewStdioTransport(cfg)
	if err := tr.Start(context.Background()); err != nil {
		t.Fatalf("Start() = %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	return tr
}

func callStdioToolRawWithTimeout(tr *StdioTransport, name string, args map[string]any, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	resp, err := tr.RoundTrip(ctx, Request{
		Method: "tools/call",
		Params: map[string]any{"name": name, "arguments": args},
	})
	if err != nil {
		return "", err
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		return "", fmt.Errorf("parse tool result %s: %w", resp.Result, err)
	}
	parts := make([]string, 0, len(res.Content))
	for _, c := range res.Content {
		if c.Text != "" {
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n"), nil
}

func callStdioToolRaw(tr *StdioTransport, name string, args map[string]any) (string, error) {
	return callStdioToolRawWithTimeout(tr, name, args, 30*time.Second)
}

func callStdioTestTool(t *testing.T, tr *StdioTransport, name string, args map[string]any) string {
	t.Helper()
	text, err := callStdioToolRaw(tr, name, args)
	if err != nil {
		t.Fatalf("tools/call %s: %v", name, err)
	}
	return text
}

func sameTestPath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	if ea, err := filepath.EvalSymlinks(a); err == nil {
		a = ea
	}
	if eb, err := filepath.EvalSymlinks(b); err == nil {
		b = eb
	}
	return a == b
}

func TestStdioTransportRoundTripNotifyAndConcurrentRequests(t *testing.T) {
	tr := startStdioTestTransport(t, stdioTestConfig(t, nil))

	resp, err := tr.RoundTrip(context.Background(), Request{Method: "initialize", Params: map[string]any{}})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(resp.Result, &init); err != nil || init.ProtocolVersion == "" {
		t.Fatalf("initialize result=%s err=%v", resp.Result, err)
	}
	if err := tr.Notify(context.Background(), Notification{Method: "notifications/initialized"}); err != nil {
		t.Fatalf("notify: %v", err)
	}
	if _, err := tr.RoundTrip(context.Background(), Request{Method: "  ping  "}); err != nil {
		t.Fatalf("whitespace-padded method: %v", err)
	}

	slowCh := make(chan string, 1)
	fastCh := make(chan string, 1)
	go func() {
		text, callErr := callStdioToolRaw(tr, "echo", map[string]any{"text": "slow", "delay_ms": 350})
		if callErr != nil {
			slowCh <- "error:" + callErr.Error()
			return
		}
		slowCh <- text
	}()
	time.Sleep(60 * time.Millisecond)
	go func() {
		text, callErr := callStdioToolRaw(tr, "echo", map[string]any{"text": "fast"})
		if callErr != nil {
			fastCh <- "error:" + callErr.Error()
			return
		}
		fastCh <- text
	}()

	select {
	case got := <-fastCh:
		if got != "fast" {
			t.Fatalf("fast request result = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("fast request blocked behind the slow request")
	}
	select {
	case got := <-slowCh:
		if got != "slow" {
			t.Fatalf("slow request result = %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("slow request did not complete")
	}
}

func TestStdioTransportConfigurableCallTimeout(t *testing.T) {
	cfg := stdioTestConfig(t, nil)
	cfg.CallTimeout = 120 * time.Millisecond
	tr := startStdioTestTransport(t, cfg)

	// A per-request Timeout lets a long call outlive the small default.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	resp, err := tr.RoundTrip(ctx, Request{
		Method:  "tools/call",
		Params:  map[string]any{"name": "echo", "arguments": map[string]any{"text": "long-ok", "delay_ms": 300}},
		Timeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("per-request timeout override: %v", err)
	}
	if got := callStdioTestTool(t, tr, "echo", map[string]any{"text": "sanity"}); got != "sanity" {
		t.Fatalf("sanity echo = %q", got)
	}
	if got := stdioResultText(t, resp.Result); got != "long-ok" {
		t.Fatalf("long call result = %q", got)
	}
	if elapsed := time.Since(start); elapsed < 250*time.Millisecond {
		t.Fatalf("long call returned after %s, want >= 250ms", elapsed)
	}

	// The transport default bounds a slow request, fails only that request and
	// keeps the process and other calls usable.
	start = time.Now()
	_, err = tr.RoundTrip(ctx, Request{
		Method: "tools/call",
		Params: map[string]any{"name": "echo", "arguments": map[string]any{"text": "too-slow", "delay_ms": 500}},
	})
	if err == nil || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("default call timeout error = %v, want timeout wrapping DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("default call timeout took %s", elapsed)
	}
	if !tr.Running() {
		t.Fatal("a call timeout must not stop the process")
	}
	if got := callStdioTestTool(t, tr, "echo", map[string]any{"text": "after-timeout"}); got != "after-timeout" {
		t.Fatalf("echo after timeout = %q", got)
	}
}

func stdioResultText(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("parse tool result %s: %v", raw, err)
	}
	parts := make([]string, 0, len(res.Content))
	for _, c := range res.Content {
		if c.Text != "" {
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func TestStdioTransportStderrRing(t *testing.T) {
	cfg := stdioTestConfig(t, nil)
	cfg.StderrLimit = 64
	tr := startStdioTestTransport(t, cfg)

	if got := callStdioTestTool(t, tr, "stderr", map[string]any{"size": 200}); got != "ok" {
		t.Fatalf("stderr tool result = %q", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(tr.StderrTail(), "LATEST_MARKER") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	tail := tr.StderrTail()
	if !strings.Contains(tail, "LATEST_MARKER") {
		t.Fatalf("stderr tail missing newest marker: %q", tail)
	}
	if strings.Contains(tail, "EARLY_MARKER") {
		t.Fatalf("stderr ring kept oldest bytes: %q", tail)
	}
	if len(tail) > cfg.StderrLimit {
		t.Fatalf("stderr tail length = %d, limit %d", len(tail), cfg.StderrLimit)
	}
	if tr.StderrDropped() <= 0 {
		t.Fatalf("StderrDropped() = %d, want > 0", tr.StderrDropped())
	}
	if got := len(tr.StderrBytes()); got != tr.StderrLen() || got == 0 {
		t.Fatalf("StderrBytes len=%d StderrLen=%d", got, tr.StderrLen())
	}
}

func TestReadStdioLineBounded(t *testing.T) {
	reader := bufio.NewReaderSize(strings.NewReader("alpha\nbeta\n"), 16)
	if got, err := readStdioLine(reader, 64); err != nil || got != "alpha" {
		t.Fatalf("first line = %q, %v", got, err)
	}
	if got, err := readStdioLine(reader, 64); err != nil || got != "beta" {
		t.Fatalf("second line = %q, %v", got, err)
	}
	if _, err := readStdioLine(reader, 64); !errors.Is(err, io.EOF) {
		t.Fatalf("clean EOF = %v, want io.EOF", err)
	}

	// A line longer than the bufio buffer but under the limit still assembles.
	big := strings.Repeat("x", 200) + "\n"
	reader = bufio.NewReaderSize(strings.NewReader(big), 16)
	if got, err := readStdioLine(reader, 512); err != nil || got != strings.Repeat("x", 200) {
		t.Fatalf("multi-fragment line len=%d err=%v", len(got), err)
	}

	// A line without newline past the limit fails instead of growing forever.
	reader = bufio.NewReaderSize(strings.NewReader(strings.Repeat("y", 1024)), 16)
	if _, err := readStdioLine(reader, 64); err == nil || !strings.Contains(err.Error(), "exceeded") {
		t.Fatalf("oversized line error = %v, want exceeded", err)
	}

	// A trailing partial line without newline is dropped with the EOF error.
	reader = bufio.NewReaderSize(strings.NewReader("partial"), 16)
	if _, err := readStdioLine(reader, 64); !errors.Is(err, io.EOF) {
		t.Fatalf("trailing partial line error = %v, want io.EOF", err)
	}
	if got := effectiveStdioResponseLineLimit(0); got != DefaultStdioResponseBytes {
		t.Fatalf("effectiveStdioResponseLineLimit(0) = %d, want %d", got, DefaultStdioResponseBytes)
	}
	if got := effectiveStdioResponseLineLimit(-1); got != DefaultStdioResponseBytes {
		t.Fatalf("effectiveStdioResponseLineLimit(-1) = %d, want %d", got, DefaultStdioResponseBytes)
	}
	if got := effectiveStdioResponseLineLimit(321); got != 321 {
		t.Fatalf("effectiveStdioResponseLineLimit(321) = %d, want 321", got)
	}
}

func TestStdioTransportStderrIsolatedPerGeneration(t *testing.T) {
	cfg := stdioTestConfig(t, nil)
	cfg.StderrLimit = 128
	tr := startStdioTestTransport(t, cfg)

	if got := callStdioTestTool(t, tr, "stderr", map[string]any{"size": 32}); got != "ok" {
		t.Fatalf("stderr tool result = %q", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(tr.StderrTail(), "LATEST_MARKER") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(tr.StderrTail(), "LATEST_MARKER") {
		t.Fatalf("first generation stderr tail = %q", tr.StderrTail())
	}
	oldRing := tr.stderrRing()
	if err := tr.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}
	if err := tr.Start(context.Background()); err != nil {
		t.Fatalf("restart Start() = %v", err)
	}
	newRing := tr.stderrRing()
	if newRing == nil || newRing == oldRing {
		t.Fatal("restart reused the previous generation's stderr ring")
	}
	if tail := tr.StderrTail(); tail != "" {
		t.Fatalf("new generation inherited stderr tail %q", tail)
	}
	if _, err := oldRing.Write([]byte("STALE_GENERATION_MARKER")); err != nil {
		t.Fatalf("write stale ring: %v", err)
	}
	if strings.Contains(tr.StderrTail(), "STALE_GENERATION_MARKER") {
		t.Fatalf("stale generation write leaked into current tail: %q", tr.StderrTail())
	}
	if got := callStdioTestTool(t, tr, "stderr", map[string]any{"size": 32}); got != "ok" {
		t.Fatalf("second stderr tool result = %q", got)
	}
	deadline = time.Now().Add(2 * time.Second)
	for !strings.Contains(tr.StderrTail(), "LATEST_MARKER") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(tr.StderrTail(), "LATEST_MARKER") {
		t.Fatalf("second generation stderr tail = %q", tr.StderrTail())
	}
}

func TestStdioTransportOversizedResponseLineFailsAndStops(t *testing.T) {
	cfg := stdioTestConfig(t, nil)
	cfg.ResponseLineLimit = 512
	tr := startStdioTestTransport(t, cfg)
	start := time.Now()
	_, err := callStdioToolRawWithTimeout(tr, "oversize", map[string]any{"size": 4096}, 10*time.Second)
	if err == nil {
		t.Fatal("oversized response line succeeded, want bounded-read error")
	}
	if !strings.Contains(err.Error(), "exceeded") {
		t.Fatalf("oversized response error = %v, want line-limit error", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("oversized response failed after %s, want prompt failure", elapsed)
	}
	deadline := time.Now().Add(5 * time.Second)
	for tr.Running() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if tr.Running() {
		t.Fatal("transport still running after oversized response line")
	}
}

func TestStdioTransportRepliesToUnsupportedServerRequest(t *testing.T) {
	tr := startStdioTestTransport(t, stdioTestConfig(t, nil))
	if got := callStdioTestTool(t, tr, "server_request", nil); got != "requested" {
		t.Fatalf("server_request tool result = %q", got)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(tr.StderrTail(), "SERVER_REQUEST_REPLY srv-42 -32601") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(tr.StderrTail(), "SERVER_REQUEST_REPLY srv-42 -32601") {
		t.Fatalf("server-initiated request was not answered with -32601: %q", tr.StderrTail())
	}
}

func TestStdioTransportStalledStdinWriteFailsPromptly(t *testing.T) {
	tr := startStdioTestTransport(t, stdioTestConfig(t, nil))
	if err := tr.Notify(context.Background(), Notification{Method: "test/stall"}); err != nil {
		t.Fatalf("stall notify: %v", err)
	}
	// Give the helper time to consume the notification and stop reading stdin;
	// even if it has not yet, the large write below overflows the pipe buffer.
	time.Sleep(100 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := tr.RoundTrip(ctx, Request{
		Method: "tools/call",
		Params: map[string]any{
			"name":      "echo",
			"arguments": map[string]any{"text": strings.Repeat("x", 1<<20)},
		},
	})
	if err == nil {
		t.Fatal("write to stalled stdin succeeded")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stalled write error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("stalled write took %s", elapsed)
	}
	deadline := time.Now().Add(5 * time.Second)
	for tr.Running() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if tr.Running() {
		t.Fatal("transport still running after a partial write poisoned stdin")
	}
}

func TestStdioTransportStalledStdinWriteHonorsRequestTimeout(t *testing.T) {
	tr := startStdioTestTransport(t, stdioTestConfig(t, nil))
	if err := tr.Notify(context.Background(), Notification{Method: "test/stall"}); err != nil {
		t.Fatalf("stall notify: %v", err)
	}
	time.Sleep(100 * time.Millisecond)

	start := time.Now()
	_, err := tr.RoundTrip(context.Background(), Request{
		Method: "tools/call",
		Params: map[string]any{
			"name":      "echo",
			"arguments": map[string]any{"text": strings.Repeat("y", 1<<20)},
		},
		Timeout: 400 * time.Millisecond,
	})
	if err == nil {
		t.Fatal("write to stalled stdin succeeded")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stalled write error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("per-request timeout did not bound stalled write: %s", elapsed)
	}
	deadline := time.Now().Add(5 * time.Second)
	for tr.Running() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if tr.Running() {
		t.Fatal("transport still running after a partial write poisoned stdin")
	}
}

func TestStdioTransportCloseSucceedsWhenGrandchildHoldsPipesAfterParentExit(t *testing.T) {
	cfg := stdioTestConfig(t, map[string]string{
		stdioHelperSpawnGrandchild: "1",
	})
	cfg.GracePeriod = 300 * time.Millisecond
	tr := startStdioTestTransport(t, cfg)
	if pid := strings.TrimSpace(callStdioTestTool(t, tr, "pid", nil)); pid == "" {
		t.Fatal("empty pid before close")
	}
	start := time.Now()
	if err := tr.Close(); err != nil {
		t.Fatalf("Close() with lingering grandchild = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("Close with lingering grandchild took %s", elapsed)
	}
	if tr.Running() || tr.Pid() != 0 {
		t.Fatalf("after Close: running=%v pid=%d", tr.Running(), tr.Pid())
	}
}

func TestStderrRingKeepsNewestBounded(t *testing.T) {
	r := newStderrRing(5)
	if n, err := r.Write([]byte("0123456789")); n != 10 || err != nil {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if got := r.String(); got != "56789" {
		t.Fatalf("after first write = %q, want 56789", got)
	}
	_, _ = r.Write([]byte("ab"))
	if got := r.String(); got != "789ab" {
		t.Fatalf("after wrap write = %q, want 789ab", got)
	}
	_, _ = r.Write([]byte("CDEFGH"))
	if got := r.String(); got != "DEFGH" {
		t.Fatalf("after oversized write = %q, want DEFGH", got)
	}
	if r.Len() != 5 {
		t.Fatalf("Len() = %d, want 5", r.Len())
	}
	if got := r.Dropped(); got != 13 {
		t.Fatalf("Dropped() = %d, want 13", got)
	}
	cp := r.Bytes()
	cp[0] = 'X'
	if got := r.String(); got != "DEFGH" {
		t.Fatalf("Bytes() exposed internal buffer: %q", got)
	}
	r.Reset()
	if r.String() != "" || r.Len() != 0 || r.Dropped() != 0 {
		t.Fatalf("after Reset: %q len=%d dropped=%d", r.String(), r.Len(), r.Dropped())
	}
	disabled := newStderrRing(0)
	_, _ = disabled.Write([]byte("abc"))
	if disabled.String() != "" || disabled.Len() != 0 {
		t.Fatalf("disabled ring kept data: %q", disabled.String())
	}
}

func TestStderrRingConcurrentWrites(t *testing.T) {
	r := newStderrRing(256)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			chunk := []byte{byte('a' + id)}
			for j := 0; j < 100; j++ {
				_, _ = r.Write(chunk)
				_ = r.String()
				_ = r.Len()
				_ = r.Dropped()
			}
		}(i)
	}
	wg.Wait()
	if r.Len() != 256 {
		t.Fatalf("Len() = %d, want 256", r.Len())
	}
	if got := len(r.String()); got != 256 {
		t.Fatalf("len(String()) = %d, want 256", got)
	}
}

func TestStdioTransportWorkingDirExplicitAndDefault(t *testing.T) {
	cfg := stdioTestConfig(t, nil)
	explicit := t.TempDir()
	cfg.WorkingDir = explicit
	t.Setenv("MACLAW_MCP_SPAWN_TRUST_DIRS", explicit)
	tr := startStdioTestTransport(t, cfg)
	if got := callStdioTestTool(t, tr, "cwd", nil); !sameTestPath(got, explicit) {
		t.Fatalf("child cwd = %q, want %q", got, explicit)
	}
	if !sameTestPath(tr.WorkingDir(), explicit) {
		t.Fatalf("WorkingDir() = %q, want %q", tr.WorkingDir(), explicit)
	}
	if err := tr.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}

	originalBase := corelib.MaclawBaseDir()
	t.Cleanup(func() { corelib.SetMaclawBaseDir(originalBase) })
	corelib.SetMaclawBaseDir(t.TempDir())

	cfg2 := stdioTestConfig(t, nil)
	cfg2.Name = "Default Work Dir Test"
	cfg2.WorkingDir = ""
	tr2 := startStdioTestTransport(t, cfg2)
	got := callStdioTestTool(t, tr2, "cwd", nil)
	want := defaultStdioWorkingDir(cfg2)
	if !sameTestPath(got, want) {
		t.Fatalf("default child cwd = %q, want %q", got, want)
	}
	root := filepath.Join(corelib.MaclawDataDir(), "mcp-work")
	if !strings.HasPrefix(strings.ToLower(filepath.Clean(got)), strings.ToLower(root)) {
		t.Fatalf("default child cwd = %q, want under %q", got, root)
	}
	if info, err := os.Stat(got); err != nil || !info.IsDir() {
		t.Fatalf("default working dir was not created: %v", err)
	}
	if defaultStdioWorkingDir(StdioConfig{Name: "alpha"}) == defaultStdioWorkingDir(StdioConfig{Name: "beta"}) {
		t.Fatal("default working dir must be dedicated per server")
	}
}

func TestStdioTransportChildEnvDropsHostSecrets(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-parent-openai-secret")
	t.Setenv("GITHUB_TOKEN", "ghp-parent-secret")
	t.Setenv("MACLAW_PROVIDER_KEY", "maclaw-host-secret")
	t.Setenv("NODE_OPTIONS", "--require /tmp/parent-inject.js")

	cfg := stdioTestConfig(t, map[string]string{"ENTRY_TOKEN": "entry-explicit-token"})
	tr := startStdioTestTransport(t, cfg)
	rawEnv := callStdioTestTool(t, tr, "env", nil)
	var env map[string]string
	if err := json.Unmarshal([]byte(rawEnv), &env); err != nil {
		t.Fatalf("parse child env dump: %v", err)
	}
	norm := make(map[string]string, len(env))
	for k, v := range env {
		norm[strings.ToLower(k)] = v
	}
	for _, leaked := range []string{"openai_api_key", "github_token", "maclaw_provider_key", "node_options"} {
		if v, ok := norm[leaked]; ok {
			t.Errorf("child process inherited host secret %s=%q", leaked, v)
		}
	}
	for k, want := range map[string]string{
		"go_want_mcp_stdio_helper": "1",
		"entry_token":              "entry-explicit-token",
	} {
		if got := norm[k]; got != want {
			t.Errorf("child env %s = %q, want %q", k, got, want)
		}
	}
	if os.Getenv("PATH") != "" && strings.TrimSpace(norm["path"]) == "" {
		t.Errorf("child process lost PATH; env keys = %d", len(norm))
	}
}

func TestStdioTransportGracefulCloseExitsOnStdinEOF(t *testing.T) {
	cfg := stdioTestConfig(t, nil)
	cfg.GracePeriod = 5 * time.Second
	tr := startStdioTestTransport(t, cfg)
	pidText := callStdioTestTool(t, tr, "pid", nil)
	pid, err := strconv.Atoi(strings.TrimSpace(pidText))
	if err != nil || pid <= 0 || tr.Pid() != pid {
		t.Fatalf("pid=%q transport.Pid()=%d err=%v", pidText, tr.Pid(), err)
	}

	start := time.Now()
	if err := tr.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}
	if elapsed := time.Since(start); elapsed >= 3*time.Second {
		t.Fatalf("graceful Close took %s; waited for the grace timer instead of exiting on stdin EOF", elapsed)
	}
	if tr.Running() || tr.Pid() != 0 {
		t.Fatalf("after Close: running=%v pid=%d", tr.Running(), tr.Pid())
	}
	if err := tr.Close(); err != nil {
		t.Fatalf("second Close() = %v", err)
	}
}

func TestStdioTransportCloseTreeKillsProcessAfterGrace(t *testing.T) {
	cfg := stdioTestConfig(t, map[string]string{
		stdioHelperIgnoreEOF:       "1",
		stdioHelperSpawnGrandchild: "1",
	})
	cfg.GracePeriod = 200 * time.Millisecond
	tr := startStdioTestTransport(t, cfg)
	if pidText := callStdioTestTool(t, tr, "pid", nil); strings.TrimSpace(pidText) == "" {
		t.Fatal("empty pid before close")
	}

	start := time.Now()
	if err := tr.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}
	elapsed := time.Since(start)
	if elapsed < 100*time.Millisecond {
		t.Fatalf("Close returned after %s, before grace period elapsed", elapsed)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("Close took %s after forced tree kill", elapsed)
	}
	if tr.Running() || tr.Pid() != 0 {
		t.Fatalf("after forced Close: running=%v pid=%d", tr.Running(), tr.Pid())
	}
	tr.stateMu.RLock()
	exited := tr.processExited
	tr.stateMu.RUnlock()
	if !exited {
		t.Fatal("forced Close returned without reaping the process")
	}
}

func TestStdioTransportProcessExitFailsPendingAndCapturesStderr(t *testing.T) {
	tr := startStdioTestTransport(t, stdioTestConfig(t, nil))
	if _, err := callStdioToolRaw(tr, "exit", nil); err == nil {
		t.Fatal("call to a tool that exits without responding should fail")
	}
	deadline := time.Now().Add(5 * time.Second)
	for tr.Running() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if tr.Running() {
		t.Fatal("transport still running after child exit")
	}
	deadline = time.Now().Add(5 * time.Second)
	for !strings.Contains(tr.StderrTail(), "CRASH_MARKER") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(tr.StderrTail(), "CRASH_MARKER") {
		t.Fatalf("stderr tail after crash = %q", tr.StderrTail())
	}
	if _, err := callStdioToolRaw(tr, "echo", map[string]any{"text": "dead"}); err == nil {
		t.Fatal("tools/call after process exit should fail")
	}
}

func TestStdioTransportNaturalExitWithGrandchildHoldingStderr(t *testing.T) {
	cfg := stdioTestConfig(t, map[string]string{
		stdioHelperSpawnGrandchild: "1",
	})
	cfg.GracePeriod = 300 * time.Millisecond
	tr := startStdioTestTransport(t, cfg)

	if _, err := callStdioToolRawWithTimeout(tr, "exit", nil, 5*time.Second); err == nil {
		t.Fatal("call to a tool that exits without responding should fail")
	}
	deadline := time.Now().Add(3 * time.Second)
	for tr.Running() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if tr.Running() {
		t.Fatal("transport still running after direct child exited while a grandchild held stderr")
	}
	if tr.Pid() != 0 {
		t.Fatalf("Pid after natural exit = %d, want 0", tr.Pid())
	}
	deadline = time.Now().Add(2 * time.Second)
	for !strings.Contains(tr.StderrTail(), "CRASH_MARKER") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(tr.StderrTail(), "CRASH_MARKER") {
		t.Fatalf("stderr tail after natural exit = %q", tr.StderrTail())
	}
}

func TestStdioTransportStartRejectsPolicyViolations(t *testing.T) {
	trusted := t.TempDir()
	t.Setenv("MACLAW_MCP_SPAWN_TRUST_DIRS", trusted)
	self, err := os.Executable()
	if err != nil || strings.TrimSpace(self) == "" {
		t.Skip("os.Executable unavailable")
	}
	base := StdioConfig{
		Name:       "policy-test",
		Command:    self,
		Args:       []string{"-test.run=^TestStdioTransportHelperProcess$"},
		Env:        map[string]string{stdioHelperMarkerEnv: "1"},
		WorkingDir: trusted,
	}
	cases := []struct {
		name   string
		mutate func(*StdioConfig)
		want   string
	}{
		{"empty command", func(c *StdioConfig) { c.Command = "   " }, "invalid command"},
		{"control char arg", func(c *StdioConfig) { c.Args = append(c.Args, "bad\narg") }, "invalid args"},
		{"blocked env PATH", func(c *StdioConfig) { c.Env["PATH"] = "/evil" }, "invalid env"},
		{"invalid env key", func(c *StdioConfig) { c.Env["BAD-KEY"] = "x" }, "invalid env"},
		{"control char working dir", func(c *StdioConfig) { c.WorkingDir = "bad\nwork" }, "control characters"},
		{"untrusted working dir", func(c *StdioConfig) { c.WorkingDir = t.TempDir() }, "untrusted directory"},
		{"untrusted lexical path", func(c *StdioConfig) {
			p := filepath.Join(t.TempDir(), "evil-server.exe")
			_ = os.WriteFile(p, []byte("mz"), 0o755)
			c.Command = p
		}, "untrusted directory"},
		{"unresolvable bare command", func(c *StdioConfig) {
			c.Command = "definitely-missing-mcp-binary-xyz"
		}, "command rejected"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := cloneStdioConfigForTest(base)
			tc.mutate(&cfg)
			tr := NewStdioTransport(cfg)
			err := tr.Start(context.Background())
			if err == nil {
				_ = tr.Close()
				t.Fatalf("Start() = nil, want error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Start() error = %v, want substring %q", err, tc.want)
			}
			if tr.Running() {
				t.Fatal("transport running after rejected Start")
			}
		})
	}
}

func TestStdioTransportStaleGenerationDoesNotClobberReplacement(t *testing.T) {
	tr := NewStdioTransport(StdioConfig{Name: "gen"})
	pendingCh := make(chan stdioPendingResponse, 1)
	tr.stateMu.Lock()
	tr.generation = 2
	tr.running = true
	tr.processExited = false
	tr.stateMu.Unlock()
	tr.pendingMu.Lock()
	tr.pending = map[int64]*stdioPendingRequest{7: {ch: pendingCh}}
	tr.pendingMu.Unlock()

	// Late exits from an older generation must not clear the replacement
	// state or fail the replacement's pending request.
	tr.finishProcess(1, nil, errors.New("old attempt exited"))
	tr.handleReadError(1, errors.New("old stdout closed"))
	tr.stateMu.RLock()
	running, exited := tr.running, tr.processExited
	tr.stateMu.RUnlock()
	if !running || exited {
		t.Fatalf("stale generation changed state: running=%v processExited=%v", running, exited)
	}
	select {
	case resp := <-pendingCh:
		t.Fatalf("stale generation failed current pending request: %#v", resp)
	default:
	}

	// The current generation's exit still updates state and fails pending work.
	tr.finishProcess(2, nil, errors.New("current exited"))
	tr.stateMu.RLock()
	running, exited = tr.running, tr.processExited
	tr.stateMu.RUnlock()
	if running || !exited {
		t.Fatalf("current generation exit not applied: running=%v processExited=%v", running, exited)
	}
	select {
	case resp := <-pendingCh:
		if resp.err == nil || !strings.Contains(resp.err.Error(), "current exited") {
			t.Fatalf("pending error = %v, want current exit error", resp.err)
		}
	default:
		t.Fatal("current generation exit did not fail pending request")
	}
}

func TestStdioTransportConcurrentStartStopAndGeneration(t *testing.T) {
	cfg := stdioTestConfig(t, nil)
	cfg.GracePeriod = 300 * time.Millisecond
	tr := NewStdioTransport(cfg)
	t.Cleanup(func() { _ = tr.Close() })

	const starters = 8
	var wg sync.WaitGroup
	startErrs := make(chan error, starters)
	for i := 0; i < starters; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			startErrs <- tr.Start(context.Background())
		}()
	}
	wg.Wait()
	close(startErrs)
	for err := range startErrs {
		if err != nil {
			t.Fatalf("concurrent Start() = %v", err)
		}
	}
	pid1 := callStdioTestTool(t, tr, "pid", nil)
	pid2 := callStdioTestTool(t, tr, "pid", nil)
	if strings.TrimSpace(pid1) != strings.TrimSpace(pid2) {
		t.Fatalf("concurrent Start launched multiple processes: %s vs %s", pid1, pid2)
	}

	const inflight = 4
	results := make(chan error, inflight)
	for i := 0; i < inflight; i++ {
		go func() {
			_, err := callStdioToolRawWithTimeout(tr, "echo", map[string]any{"text": "in-flight", "delay_ms": 1000}, 10*time.Second)
			results <- err
		}()
	}
	time.Sleep(80 * time.Millisecond)
	closeCh := make(chan error, 1)
	go func() { closeCh <- tr.Close() }()
	select {
	case err := <-closeCh:
		if err != nil {
			t.Fatalf("Close() = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return")
	}
	for i := 0; i < inflight; i++ {
		select {
		case err := <-results:
			if err == nil {
				t.Fatal("in-flight request succeeded after Close")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("in-flight request did not fail after Close")
		}
	}
	if tr.Running() {
		t.Fatal("transport still running after Close")
	}

	// Concurrent Start/Close calls are serialized and must not panic or race.
	var wg2 sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg2.Add(1)
		if i%2 == 0 {
			go func() {
				defer wg2.Done()
				_ = tr.Start(context.Background())
			}()
		} else {
			go func() {
				defer wg2.Done()
				_ = tr.Close()
			}()
		}
	}
	wg2.Wait()
	if err := tr.Close(); err != nil {
		t.Fatalf("final Close() = %v", err)
	}
	if tr.Running() {
		t.Fatal("transport still running after final Close")
	}

	if err := tr.Start(context.Background()); err != nil {
		t.Fatalf("restart Start() = %v", err)
	}
	if got := callStdioTestTool(t, tr, "echo", map[string]any{"text": "restarted"}); got != "restarted" {
		t.Fatalf("after restart echo = %q", got)
	}
	if tr.Generation() < 2 {
		t.Fatalf("Generation() = %d after restart, want >= 2", tr.Generation())
	}
}

func TestStdioTransportResolvedCommandUsesWorkingDir(t *testing.T) {
	work := t.TempDir()
	if got := resolveStdioCommand("./bin/server", work); !sameTestPath(got, filepath.Join(work, "bin", "server")) {
		t.Fatalf("relative command = %q, want %q", got, filepath.Join(work, "bin", "server"))
	}
	if got := resolveStdioCommand("npx", work); got != "npx" {
		t.Fatalf("bare command = %q, want npx", got)
	}
	rel := filepath.Join("bin", "server")
	if got := resolveStdioCommand(rel, work); !sameTestPath(got, filepath.Join(work, rel)) {
		t.Fatalf("relative %q command = %q, want %q", rel, got, filepath.Join(work, rel))
	}
	if runtime.GOOS == "windows" {
		if got := resolveStdioCommand(`tools\server.exe`, work); !sameTestPath(got, filepath.Join(work, "tools", "server.exe")) {
			t.Fatalf("windows relative command = %q, want %q", got, filepath.Join(work, "tools", "server.exe"))
		}
	}
	abs := filepath.Join(t.TempDir(), "server.exe")
	if got := resolveStdioCommand(abs, work); got != abs {
		t.Fatalf("absolute command = %q, want %q", got, abs)
	}
}

func TestValidateWorkingDirPolicy(t *testing.T) {
	if got, err := ValidateWorkingDir(""); err != nil || got != "" {
		t.Fatalf("ValidateWorkingDir(empty) = %q, %v", got, err)
	}
	if _, err := ValidateWorkingDir("bad\nwork"); err == nil {
		t.Fatal("ValidateWorkingDir accepted a control character")
	}
	trusted := t.TempDir()
	untrusted := t.TempDir()
	t.Setenv("MACLAW_MCP_SPAWN_TRUST_DIRS", trusted)
	if _, err := ValidateWorkingDir(untrusted); err == nil || !strings.Contains(err.Error(), "untrusted directory") {
		t.Fatalf("ValidateWorkingDir(untrusted) error = %v, want untrusted directory", err)
	}
	got, err := ValidateWorkingDir(trusted)
	if err != nil || !sameTestPath(got, trusted) {
		t.Fatalf("ValidateWorkingDir(%q) = %q, %v", trusted, got, err)
	}
}

func TestStdioTransportHelperProcess(t *testing.T) {
	if os.Getenv(stdioHelperGrandchildMarker) == "1" {
		for {
			time.Sleep(time.Hour)
		}
	}
	if os.Getenv(stdioHelperMarkerEnv) != "1" {
		return
	}
	if os.Getenv(stdioHelperSpawnGrandchild) == "1" {
		// Keep a grandchild alive on the same stdio pipes so the forced-close
		// test can prove the whole process tree is terminated and reaped.
		gc := exec.Command(os.Args[0], "-test.run=^TestStdioTransportHelperProcess$")
		gc.Env = append(os.Environ(), stdioHelperGrandchildMarker+"=1")
		gc.Stdout = os.Stdout
		gc.Stderr = os.Stderr
		_ = gc.Start()
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var stdoutMu sync.Mutex
	writeResponse := func(resp map[string]any) {
		data, err := json.Marshal(resp)
		if err != nil {
			return
		}
		data = append(data, '\n')
		stdoutMu.Lock()
		_, _ = os.Stdout.Write(data)
		stdoutMu.Unlock()
	}
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req struct {
			JSONRPC string                `json:"jsonrpc"`
			ID      json.RawMessage       `json:"id"`
			Method  string                `json:"method"`
			Params  json.RawMessage       `json:"params"`
			Error   *JSONRPCProtocolError `json:"error"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		if strings.TrimSpace(req.Method) == "" {
			// Response sent by the client to a server-initiated request.
			var idText string
			if json.Unmarshal(req.ID, &idText) == nil && strings.HasPrefix(idText, "srv-") && req.Error != nil {
				_, _ = fmt.Fprintf(os.Stderr, "SERVER_REQUEST_REPLY %s %d\n", idText, req.Error.Code)
			}
			continue
		}
		if req.Method == "test/stall" {
			// Stop draining stdin so the next large write fills the pipe and
			// exercises the client's bounded stdin write path.
			for {
				time.Sleep(time.Hour)
			}
		}
		if req.Method == "notifications/cancelled" {
			var cancel struct {
				RequestID json.RawMessage `json:"requestId"`
				Reason    string          `json:"reason"`
			}
			if json.Unmarshal(req.Params, &cancel) == nil {
				_, _ = fmt.Fprintf(os.Stderr, "CANCEL_NOTICE %s %s\n", strings.TrimSpace(string(cancel.RequestID)), cancel.Reason)
			}
			continue
		}
		var reqID int64
		if err := json.Unmarshal(req.ID, &reqID); err != nil || reqID == 0 {
			continue
		}
		id, method := reqID, req.Method
		params := append(json.RawMessage(nil), req.Params...)
		go func() {
			result, rpcErr := stdioHelperHandle(method, params, writeResponse)
			resp := map[string]any{"jsonrpc": "2.0", "id": id}
			if rpcErr != nil {
				resp["error"] = map[string]any{"code": rpcErr.Code, "message": rpcErr.Message}
			} else {
				resp["result"] = result
			}
			writeResponse(resp)
		}()
	}
	if os.Getenv(stdioHelperIgnoreEOF) == "1" {
		for {
			time.Sleep(time.Hour)
		}
	}
	os.Exit(0)
}

func stdioHelperHandle(method string, params json.RawMessage, emitNote func(map[string]any)) (any, *JSONRPCProtocolError) {
	switch method {
	case "initialize":
		if os.Getenv(stdioHelperSlowInitialize) == "1" {
			time.Sleep(2 * time.Second)
		}
		return map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "stdio-helper", "version": "1.0.0"},
		}, nil
	case "tools/list":
		return map[string]any{"tools": []map[string]any{{
			"name":        "echo",
			"description": "echo",
			"inputSchema": map[string]any{"type": "object"},
		}}}, nil
	case "tools/call":
		var call struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
			Meta      struct {
				ProgressToken json.RawMessage `json:"progressToken"`
			} `json:"_meta"`
		}
		if err := json.Unmarshal(params, &call); err != nil {
			return nil, &JSONRPCProtocolError{Code: -32602, Message: "invalid tools/call params"}
		}
		switch call.Name {
		case "echo":
			if delay := stdioHelperIntArg(call.Arguments, "delay_ms"); delay > 0 {
				time.Sleep(time.Duration(delay) * time.Millisecond)
			}
			text, _ := call.Arguments["text"].(string)
			return stdioHelperTextResult(text), nil
		case "sleep":
			time.Sleep(time.Duration(stdioHelperIntArg(call.Arguments, "sleep_ms")) * time.Millisecond)
			return stdioHelperTextResult("slept"), nil
		case "progress":
			token := strings.TrimSpace(string(call.Meta.ProgressToken))
			if emitNote != nil && token != "" && token != "null" {
				count := stdioHelperIntArg(call.Arguments, "count")
				if count <= 0 {
					count = 3
				}
				if distractor, _ := call.Arguments["distractor"].(bool); distractor {
					emitNote(map[string]any{
						"jsonrpc": "2.0",
						"method":  "notifications/progress",
						"params": map[string]any{
							"progressToken": "other-token",
							"progress":      99,
							"message":       "distractor",
						},
					})
				}
				for i := 1; i <= count; i++ {
					if delay := stdioHelperIntArg(call.Arguments, "delay_ms"); delay > 0 {
						time.Sleep(time.Duration(delay) * time.Millisecond)
					}
					emitNote(map[string]any{
						"jsonrpc": "2.0",
						"method":  "notifications/progress",
						"params": map[string]any{
							"progressToken": call.Meta.ProgressToken,
							"progress":      i,
							"total":         count,
							"message":       fmt.Sprintf("step %d", i),
						},
					})
				}
			}
			if hang := stdioHelperIntArg(call.Arguments, "hang_ms"); hang > 0 {
				time.Sleep(time.Duration(hang) * time.Millisecond)
			}
			return stdioHelperTextResult("progress-done"), nil
		case "hang":
			_, _ = os.Stderr.WriteString("HANG_STARTED\n")
			delay := stdioHelperIntArg(call.Arguments, "sleep_ms")
			if delay <= 0 {
				delay = 60000
			}
			time.Sleep(time.Duration(delay) * time.Millisecond)
			return stdioHelperTextResult("hung"), nil
		case "cwd":
			wd, _ := os.Getwd()
			return stdioHelperTextResult(wd), nil
		case "env":
			env := make(map[string]string)
			for _, kv := range os.Environ() {
				if k, v, ok := strings.Cut(kv, "="); ok {
					env[k] = v
				}
			}
			data, _ := json.Marshal(env)
			return stdioHelperTextResult(string(data)), nil
		case "stderr":
			size := stdioHelperIntArg(call.Arguments, "size")
			if size <= 0 {
				size = 64
			}
			_, _ = os.Stderr.WriteString("EARLY_MARKER " + strings.Repeat("x", size) + " LATEST_MARKER\n")
			return stdioHelperTextResult("ok"), nil
		case "oversize":
			size := stdioHelperIntArg(call.Arguments, "size")
			if size <= 0 {
				size = 4096
			}
			return stdioHelperTextResult(strings.Repeat("z", size)), nil
		case "server_request":
			payload, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      "srv-42",
				"method":  "sampling/createMessage",
				"params":  map[string]any{},
			})
			payload = append(payload, '\n')
			_, _ = os.Stdout.Write(payload)
			return stdioHelperTextResult("requested"), nil
		case "pid":
			return stdioHelperTextResult(strconv.Itoa(os.Getpid())), nil
		case "exit":
			_, _ = os.Stderr.WriteString("CRASH_MARKER\n")
			os.Exit(1)
			return nil, nil
		default:
			return nil, &JSONRPCProtocolError{Code: -32602, Message: "unknown tool: " + call.Name}
		}
	case "ping":
		return map[string]any{}, nil
	default:
		return nil, &JSONRPCProtocolError{Code: -32601, Message: "method not found: " + method}
	}
}

func stdioHelperTextResult(text string) map[string]any {
	return map[string]any{"content": []map[string]any{{"type": "text", "text": text}}}
}

func stdioHelperIntArg(args map[string]any, key string) int {
	if args == nil {
		return 0
	}
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}
