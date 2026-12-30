//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

// boundedBuffer keeps the tail of a child process's stderr for error messages.
type boundedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() < 8192 {
		b.buf.Write(p)
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// sidecarDriver drives Gemini for Windows through the compiled UIA sidecar.
// Calls are serialized; a crashed or wedged sidecar is restarted on demand.
type sidecarDriver struct {
	sem    chan struct{} // serialises sidecar calls; ctx-aware wait
	mu     sync.Mutex
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  chan string
	stderr *boundedBuffer
	closed bool
}

func newUIDriver(_ Config) (UIDriver, error) {
	return newSidecarDriver(), nil
}

func newSidecarDriver() *sidecarDriver {
	return &sidecarDriver{sem: make(chan struct{}, 1)}
}

func (d *sidecarDriver) startLocked() error {
	exe, err := sidecarExePath()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("打开 sidecar stdin 失败: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("打开 sidecar stdout 失败: %w", err)
	}
	errBuf := &boundedBuffer{}
	cmd.Stderr = errBuf
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return fmt.Errorf("启动 UIA sidecar 失败: %w", err)
	}
	lines := make(chan string, 8)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	d.cmd = cmd
	d.stdin = stdin
	d.lines = lines
	d.stderr = errBuf
	return nil
}

func (d *sidecarDriver) killLocked() {
	if d.stdin != nil {
		_ = d.stdin.Close()
		d.stdin = nil
	}
	if d.cmd != nil {
		if d.cmd.Process != nil {
			_ = d.cmd.Process.Kill()
		}
		_ = d.cmd.Wait()
		d.cmd = nil
	}
	d.lines = nil
}

func (d *sidecarDriver) stderrTextLocked() string {
	if d.stderr == nil {
		return ""
	}
	return strings.TrimSpace(d.stderr.String())
}

// sidecarDeadError reports that the sidecar child process exited or its pipe
// broke. A read-only op can be safely replayed on a freshly started sidecar.
type sidecarDeadError struct {
	msg string
}

func (e *sidecarDeadError) Error() string { return e.msg }

// sidecarRetryableOp lists the read-only, idempotent ops that are safe to
// replay once when the sidecar died mid-call. State-changing ops (send/stop
// clicks, composer writes, folder dialogs, mode/model selection) are never
// replayed automatically because repeating them could double-act on the shared
// Gemini window.
func sidecarRetryableOp(op string) bool {
	switch op {
	case "ping", "echo", "status", "folder_menu", "reply_text", "clip_get":
		return true
	}
	return false
}

// call runs one sidecar op. When the sidecar process died (not a ctx cancel,
// not the hard timeout, not an ok:false response), a retryable read-only op is
// transparently re-run on a fresh sidecar instead of failing the turn.
func (d *sidecarDriver) call(ctx context.Context, op string, fields map[string]any, out any) error {
	err := d.callOnce(ctx, op, fields, out)
	if err == nil || !sidecarRetryableOp(op) || ctx.Err() != nil {
		return err
	}
	var dead *sidecarDeadError
	if !errors.As(err, &dead) {
		return err
	}
	return d.callOnce(ctx, op, fields, out)
}

func (d *sidecarDriver) callOnce(ctx context.Context, op string, fields map[string]any, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Wait for exclusive use of the sidecar with ctx support: a caller whose
	// deadline passes while queued must not later send a request with an
	// already-expired ctx and kill the live sidecar out from under a turn.
	select {
	case d.sem <- struct{}{}:
		defer func() { <-d.sem }()
	case <-ctx.Done():
		return ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if d.closed {
		return errors.New("UIA sidecar 已关闭")
	}
	if d.cmd == nil {
		if err := d.startLocked(); err != nil {
			return err
		}
	}
	req := map[string]any{"op": op}
	for k, v := range fields {
		req[k] = v
	}
	line, err := json.Marshal(req)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if _, err := d.stdin.Write(line); err != nil {
		stderr := d.stderrTextLocked()
		d.killLocked()
		if stderr != "" {
			return &sidecarDeadError{msg: fmt.Sprintf("UIA sidecar 写入失败: %v (%s)", err, clipText(stderr, 300))}
		}
		return &sidecarDeadError{msg: fmt.Sprintf("UIA sidecar 写入失败: %v", err)}
	}
	select {
	case respLine, ok := <-d.lines:
		if !ok {
			stderr := d.stderrTextLocked()
			d.killLocked()
			if stderr != "" {
				return &sidecarDeadError{msg: fmt.Sprintf("UIA sidecar 已退出（%s）", clipText(stderr, 300))}
			}
			return &sidecarDeadError{msg: "UIA sidecar 已退出"}
		}
		return decodeSidecarResponse(op, respLine, out)
	case <-ctx.Done():
		d.killLocked()
		return ctx.Err()
	case <-time.After(90 * time.Second):
		d.killLocked()
		return fmt.Errorf("UIA sidecar 调用超时: %s", op)
	}
}

func decodeSidecarResponse(op, line string, out any) error {
	var env struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &env); err != nil {
		return fmt.Errorf("UIA sidecar 响应无法解析: %w", err)
	}
	if !env.OK {
		msg := strings.TrimSpace(env.Error)
		if msg == "" {
			msg = "未知错误"
		}
		return errors.New(msg)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(line), out); err != nil {
			return fmt.Errorf("UIA sidecar 响应字段错误: %w", err)
		}
	}
	return nil
}

func (d *sidecarDriver) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	d.killLocked()
	return nil
}

func (d *sidecarDriver) Status(ctx context.Context) (UIStatus, error) {
	var st UIStatus
	if err := d.call(ctx, "status", nil, &st); err != nil {
		return UIStatus{}, err
	}
	return st, nil
}

func (d *sidecarDriver) RestoreNoActivate(ctx context.Context) (bool, error) {
	var res struct {
		Restored bool `json:"restored"`
	}
	if err := d.call(ctx, "restore_noactivate", nil, &res); err != nil {
		return false, err
	}
	return res.Restored, nil
}

func (d *sidecarDriver) Minimize(ctx context.Context) error {
	return d.call(ctx, "minimize", nil, nil)
}

func (d *sidecarDriver) NewChat(ctx context.Context) error {
	return d.call(ctx, "new_chat", nil, nil)
}

func (d *sidecarDriver) SelectMode(ctx context.Context, mode string) error {
	return d.call(ctx, "select_mode", map[string]any{"mode": mode}, nil)
}

func (d *sidecarDriver) SelectModel(ctx context.Context, model string) error {
	var res struct {
		Changed bool   `json:"changed"`
		Label   string `json:"label"`
	}
	if err := d.call(ctx, "select_model", map[string]any{"model": model}, &res); err != nil {
		return err
	}
	return nil
}

func (d *sidecarDriver) OpenFolderMenu(ctx context.Context) (FolderMenu, error) {
	var menu FolderMenu
	if err := d.call(ctx, "folder_menu", nil, &menu); err != nil {
		return FolderMenu{}, err
	}
	return menu, nil
}

func (d *sidecarDriver) ChooseFolder(ctx context.Context, path string) (bool, error) {
	var res struct {
		Picked bool `json:"picked"`
	}
	if err := d.call(ctx, "folder_choose", map[string]any{"path": path}, &res); err != nil {
		return false, err
	}
	return res.Picked, nil
}

func (d *sidecarDriver) AddFolder(ctx context.Context, path string) (bool, error) {
	var res struct {
		Added    bool `json:"added"`
		Attached bool `json:"attached"`
	}
	if err := d.call(ctx, "folder_add", map[string]any{"path": path}, &res); err != nil {
		return false, err
	}
	return res.Attached, nil
}

func (d *sidecarDriver) SetComposer(ctx context.Context, text string) (ComposerResult, error) {
	var res ComposerResult
	if err := d.call(ctx, "composer_set", map[string]any{"text": text}, &res); err != nil {
		return ComposerResult{}, err
	}
	return res, nil
}

func (d *sidecarDriver) Send(ctx context.Context) error {
	return d.call(ctx, "send_click", nil, nil)
}

func (d *sidecarDriver) Stop(ctx context.Context) (bool, error) {
	var res struct {
		Stopped bool `json:"stopped"`
	}
	if err := d.call(ctx, "stop_click", nil, &res); err != nil {
		return false, err
	}
	return res.Stopped, nil
}

func (d *sidecarDriver) CopyLatest(ctx context.Context) (int, error) {
	var res struct {
		Invoked   bool `json:"invoked"`
		CopyCount int  `json:"copyCount"`
	}
	if err := d.call(ctx, "copy_latest", nil, &res); err != nil {
		return 0, err
	}
	return res.CopyCount, nil
}

func (d *sidecarDriver) FallbackReplyText(ctx context.Context) (string, error) {
	var res struct {
		Text string `json:"text"`
	}
	if err := d.call(ctx, "reply_text", nil, &res); err != nil {
		return "", err
	}
	return res.Text, nil
}

func (d *sidecarDriver) ClipboardGet(ctx context.Context) (string, bool, error) {
	var res struct {
		Text    string `json:"text"`
		HasText bool   `json:"hasText"`
	}
	if err := d.call(ctx, "clip_get", nil, &res); err != nil {
		return "", false, err
	}
	return res.Text, res.HasText, nil
}

func (d *sidecarDriver) ClipboardSet(ctx context.Context, text string) error {
	return d.call(ctx, "clip_set", map[string]any{"text": text}, nil)
}

func clipText(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 || len(s) <= max {
		return s
	}
	// Cut on a UTF-8 rune boundary so a truncated Chinese error message stays
	// valid UTF-8 instead of ending in a partial multi-byte sequence.
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}
