package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// TurnInput is one turn mapped onto the Gemini desktop UI. TaskManager fills
// it from a TaskRequest (and the ACP server from its session state).
type TurnInput struct {
	SessionID string
	Cwd       string
	Mode      string // "task" or "chat"; empty falls back to Config.Mode
	Model     string
	Prompt    string
}

var errTurnCancelled = errors.New("已取消")

func (m *TaskManager) runTurn(ctx context.Context, in TurnInput, progress func(string), emit func(string) error) (string, error) {
	t0 := time.Now()
	phase := func(name string) {
		if progress != nil {
			progress(name)
		}
		m.log.Printf("phase %-12s +%s", name, time.Since(t0).Round(time.Millisecond))
	}
	cfg := m.cfg
	poll := cfg.PollInterval
	if poll <= 0 {
		poll = 700 * time.Millisecond
	}
	turnTimeout := cfg.TurnTimeout
	if turnTimeout <= 0 {
		turnTimeout = 5 * time.Minute
	}
	waitIdle := cfg.WaitIdle
	if waitIdle <= 0 {
		waitIdle = 30 * time.Second
	}
	stallGrace := cfg.StallGrace
	if stallGrace <= 0 {
		stallGrace = 5 * time.Second
	}
	statusFailAfter := cfg.StatusFailAfter
	if statusFailAfter <= 0 {
		statusFailAfter = 30 * time.Second
	}

	// 0. Serialise across processes: the Gemini window is one shared resource,
	// so a second process (bot MCP server, another MaClaw child) waits here.
	if cfg.LockName != "" {
		unlock, lerr := m.acquireTurnLock(ctx)
		if lerr != nil {
			return "", m.lockWaitError(ctx, lerr)
		}
		defer unlock()
		if waited := time.Since(t0); waited > time.Second {
			m.log.Printf("waited %s for another process's Gemini desktop turn", waited.Round(time.Millisecond))
		}
	}

	// 1. Locate the Gemini desktop window (optionally start the app).
	st, err := m.driver.Status(ctx)
	if err != nil {
		return "", fmt.Errorf("读取 Gemini 桌面端窗口失败：%w", err)
	}
	if !st.Found {
		if cfg.LaunchGemini {
			if lerr := launchGeminiDesktop(cfg.GeminiExe); lerr != nil {
				return "", fmt.Errorf("未找到 Gemini 桌面端窗口，启动也失败：%w", lerr)
			}
			if _, werr := waitForGeminiWindow(ctx, m.driver, 45*time.Second); werr != nil {
				return "", fmt.Errorf("等待 Gemini 桌面端窗口失败：%w", werr)
			}
			st, err = m.driver.Status(ctx)
			if err != nil {
				return "", fmt.Errorf("读取 Gemini 桌面端窗口失败：%w", err)
			}
		} else {
			return "", errors.New("未找到 Gemini 桌面端窗口：请先启动 Gemini for Windows 并保持登录")
		}
	}

	// 2. Wait for any in-flight generation in the shared window to finish.
	if st.Busy {
		deadline := time.Now().Add(waitIdle)
		for st.Busy {
			if time.Now().After(deadline) {
				return "", fmt.Errorf("Gemini 桌面端正忙于生成其它回答（已等待 %s），请稍后重试", waitIdle.Round(time.Second))
			}
			if err := sleepCtx(ctx, poll); err != nil {
				return "", errTurnCancelled
			}
			st, err = m.driver.Status(ctx)
			if err != nil {
				return "", fmt.Errorf("读取 Gemini 桌面端窗口失败：%w", err)
			}
			if !st.Found {
				return "", errors.New("Gemini 桌面端窗口已关闭")
			}
		}
	}

	phase("idle")
	// 3. Chromium serves stale UIA state for a minimized window and stops
	// rendering for a fully covered one. Restore/raise it without focus for the
	// turn (the driver only raises when the window is actually occluded), then
	// put a previously minimized window back afterwards.
	wasMinimized := st.Iconic
	if _, err := m.driver.RestoreNoActivate(ctx); err != nil {
		return "", fmt.Errorf("恢复 Gemini 窗口失败：%w", err)
	}
	if wasMinimized && cfg.MinimizeAfterTurn {
		defer func() {
			minCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = m.driver.Minimize(minCtx)
		}()
	}

	if cfg.NewChat {
		var lastErr error
		for attempt := 0; attempt < 3; attempt++ {
			if err := m.driver.NewChat(ctx); err != nil {
				return "", fmt.Errorf("新建 Gemini 对话失败：%w", err)
			}
			wait := 5 * time.Second
			if attempt == 2 {
				wait = 15 * time.Second
			}
			lastErr = m.waitNewChatReadyFor(ctx, wait)
			if lastErr == nil {
				break
			}
			m.log.Printf("new chat attempt %d: %v", attempt+1, lastErr)
			if ctx.Err() != nil {
				return "", errTurnCancelled
			}
		}
		if lastErr != nil {
			return "", lastErr
		}
		phase("new_chat")
	}
	if ctx.Err() != nil {
		return "", errTurnCancelled
	}

	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == "" {
		mode = strings.ToLower(strings.TrimSpace(cfg.Mode))
	}
	if mode == "" {
		mode = "task"
	}
	if mode != "chat" && mode != "task" {
		return "", fmt.Errorf("无效模式 %q（仅支持 task / chat）", in.Mode)
	}
	if err := m.driver.SelectMode(ctx, mode); err != nil {
		return "", fmt.Errorf("选择 Gemini 模式失败：%w", err)
	}
	phase("mode")

	if mode == "task" {
		folder := strings.TrimSpace(in.Cwd)
		if folder == "" {
			folder = strings.TrimSpace(cfg.Folder)
		}
		if folder == "" {
			return "", errors.New("任务模式需要工作目录：请给 ACP 提供商设置工作目录（cwd）或给 gemini-desktop-acp 传 -folder 参数")
		}
		folder = filepath.Clean(folder)
		if fi, err := os.Stat(folder); err != nil || !fi.IsDir() {
			return "", fmt.Errorf("任务模式工作目录不存在：%s", folder)
		}
		if err := m.ensureTaskFolder(ctx, folder); err != nil {
			return "", err
		}
		phase("folder")
	}
	if ctx.Err() != nil {
		return "", errTurnCancelled
	}

	model := normalizeModelID(in.Model)
	if model == "" {
		model = normalizeModelID(cfg.Model)
	}
	if model != "" && model != "keep" {
		if err := m.driver.SelectModel(ctx, model); err != nil {
			return "", fmt.Errorf("选择 Gemini 模型失败：%w", err)
		}
		phase("model")
	}

	// 4. Compose and send.
	before, err := m.driver.Status(ctx)
	if err != nil {
		return "", fmt.Errorf("读取 Gemini 桌面端窗口失败：%w", err)
	}
	if before.Busy {
		return "", errors.New("Gemini 桌面端正忙于生成其它回答，请稍后重试")
	}
	comp, err := m.driver.SetComposer(ctx, in.Prompt)
	if err != nil {
		return "", fmt.Errorf("写入 Gemini 输入框失败：%w", err)
	}
	if !comp.Matched {
		return "", errors.New("写入 Gemini 输入框失败：输入框内容与请求不一致")
	}
	if !comp.Send {
		if err := m.waitFor(ctx, 5*time.Second, func(st UIStatus) bool { return st.Send }); err != nil {
			if ctx.Err() != nil {
				return "", errTurnCancelled
			}
			return "", fmt.Errorf("Gemini 输入框未出现发送按钮（内容可能未被接受）：%v", err)
		}
	}
	phase("composer")
	// Once Send is attempted the shared Gemini window may be generating. Any
	// abnormal exit below (cancel, timeout, send error, window closed, status
	// failure) must click Stop so the window is not left generating unattended.
	sendAttempted := false
	replySettled := false
	defer func() {
		if sendAttempted && !replySettled {
			m.stopQuietly()
		}
	}()
	sendAttempted = true
	if err := m.driver.Send(ctx); err != nil {
		return "", fmt.Errorf("发送到 Gemini 桌面端失败：%w", err)
	}
	phase("sent")

	// 5. Wait for the turn to finish: the stop control disappears and a new
	// assistant action bar (copy control) appears.
	deadline := time.Now().Add(turnTimeout)
	started := false
	startedAt := time.Now()
	sawBusy := false
	var idleSince time.Time
	var lastStatusErr error
	var statusErrSince time.Time
	for {
		if ctx.Err() != nil {
			return "", errTurnCancelled
		}
		if time.Now().After(deadline) {
			if lastStatusErr != nil {
				return "", fmt.Errorf("等待 Gemini 桌面端回复超时（%s）；最近一次状态读取错误：%v", turnTimeout.Round(time.Second), lastStatusErr)
			}
			return "", fmt.Errorf("等待 Gemini 桌面端回复超时（%s）", turnTimeout.Round(time.Second))
		}
		if err := sleepCtx(ctx, poll); err != nil {
			return "", errTurnCancelled
		}
		st, err := m.driver.Status(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return "", errTurnCancelled
			}
			// A broken sidecar must surface its real error instead of being
			// polled silently until the whole turn timeout elapses.
			if statusErrSince.IsZero() {
				statusErrSince = time.Now()
			} else if time.Since(statusErrSince) >= statusFailAfter {
				return "", fmt.Errorf("读取 Gemini 桌面端窗口状态持续失败（%s）：%w", statusFailAfter.Round(time.Second), err)
			}
			lastStatusErr = err
			continue
		}
		statusErrSince = time.Time{}
		lastStatusErr = nil
		if !st.Found {
			return "", errors.New("Gemini 桌面端窗口已关闭")
		}
		if !started {
			if st.Busy {
				sawBusy = true
			}
			if st.Busy || st.CopyCount > before.CopyCount || !st.Send {
				started = true
			} else if time.Since(startedAt) > 15*time.Second && st.Send {
				return "", errors.New("Gemini 桌面端未开始处理该消息（消息可能未发出）")
			}
			continue
		}
		if st.Busy {
			sawBusy = true
			idleSince = time.Time{}
		}
		if !st.Busy && st.CopyCount > before.CopyCount {
			// Confirm the settled state survives one more poll.
			if err := sleepCtx(ctx, 200*time.Millisecond); err != nil {
				return "", errTurnCancelled
			}
			st2, err := m.driver.Status(ctx)
			if err == nil && !st2.Busy && st2.CopyCount > before.CopyCount {
				replySettled = true
				break
			}
			continue
		}
		// Generation was observed running and then stopped without a new
		// assistant message (the user pressed Stop, or the reply failed).
		// Fail promptly instead of waiting out the whole turn timeout.
		if sawBusy && !st.Busy {
			if idleSince.IsZero() {
				idleSince = time.Now()
			} else if time.Since(idleSince) >= stallGrace {
				return "", errors.New("Gemini 桌面端已停止生成（未产生回复），可能被手动停止或生成中断")
			}
		} else {
			idleSince = time.Time{}
		}
	}

	phase("reply_ready")
	reply, err := m.extractReply(ctx, emit)
	if err != nil {
		return "", err
	}
	phase("emitted")
	return reply, nil
}

func (m *TaskManager) waitNewChatReadyFor(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		st, err := m.driver.Status(ctx)
		if err == nil && st.NewChatPage && st.HasComposer && !st.Busy {
			return nil
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = nil
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return fmt.Errorf("新建 Gemini 对话后未出现新对话页面（最近状态错误：%v）", lastErr)
			}
			return errors.New("新建 Gemini 对话后未出现新对话页面")
		}
		if err := sleepCtx(ctx, 120*time.Millisecond); err != nil {
			return errTurnCancelled
		}
	}
}

func (m *TaskManager) ensureTaskFolder(ctx context.Context, folder string) error {
	menu, err := m.driver.OpenFolderMenu(ctx)
	if err != nil {
		return fmt.Errorf("选择任务目录失败：%w", err)
	}
	if menu.Attached {
		st, _ := m.driver.Status(ctx)
		chip := strings.TrimSpace(st.FolderChip)
		if chip == "" || strings.EqualFold(chip, filepath.Base(folder)) {
			return nil
		}
		return fmt.Errorf("当前任务会话已附加其它文件夹（%s）；请使用 -new-chat=true 新建对话后再指定目录 %s", chip, folder)
	}
	picked, err := m.driver.ChooseFolder(ctx, folder)
	if err != nil {
		return fmt.Errorf("选择任务目录失败：%w", err)
	}
	if picked {
		if err := m.waitFor(ctx, 5*time.Second, func(st UIStatus) bool { return st.FolderAttached }); err != nil {
			if ctx.Err() != nil {
				return errTurnCancelled
			}
			// A posted click can miss while the page is still laying out; retry
			// once before giving up.
			if retry, retryErr := m.driver.ChooseFolder(ctx, folder); retryErr == nil && retry {
				if err2 := m.waitFor(ctx, 5*time.Second, func(st UIStatus) bool { return st.FolderAttached }); err2 == nil {
					return nil
				} else if ctx.Err() != nil {
					return errTurnCancelled
				}
			}
			return fmt.Errorf("已选择目录但未确认附加：%s（%v）", folder, err)
		}
		return nil
	}
	if !menu.HasAdd {
		return fmt.Errorf("任务目录菜单里没有 %s，也没有“添加新文件夹”入口", folder)
	}
	attached, err := m.driver.AddFolder(ctx, folder)
	if err != nil {
		return fmt.Errorf("添加任务目录失败：%w", err)
	}
	if !attached {
		// The Gemini connector may need a moment to mount a newly added folder.
		if err := m.waitFor(ctx, 15*time.Second, func(st UIStatus) bool { return st.FolderAttached }); err != nil {
			if ctx.Err() != nil {
				return errTurnCancelled
			}
			return fmt.Errorf("已添加目录但未确认附加：%s（%v）", folder, err)
		}
	}
	return nil
}

func (m *TaskManager) extractReply(ctx context.Context, emit func(string) error) (string, error) {
	// Read the reply through the assistant message's copy control, then put the
	// previous clipboard text back. A sentinel separates a fresh copy from stale
	// clipboard content (repeated identical answers included). The copy click is
	// asynchronous, so poll the clipboard briefly instead of sleeping a fixed
	// interval.
	//
	// The restore must survive a cancelled turn context (cancel, timeout) and
	// every error path, otherwise the sentinel or the reply stays on the user's
	// clipboard. It therefore runs through a short background context; when the
	// clipboard had no text before the turn, it is cleared instead of skipped.
	if ctx.Err() != nil {
		return "", errTurnCancelled
	}
	prevText, prevHadText, getErr := m.driver.ClipboardGet(ctx)
	if getErr != nil {
		m.log.Printf("read clipboard before reply: %v", getErr)
		rctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		prevText, prevHadText, getErr = m.driver.ClipboardGet(rctx)
		cancel()
		if getErr != nil {
			m.log.Printf("read clipboard retry: %v", getErr)
			prevHadText = false
		}
	}
	restored := false
	restoreClipboard := func() {
		if restored {
			return
		}
		restored = true
		restoreText := ""
		if prevHadText {
			restoreText = prevText
		}
		rctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := m.driver.ClipboardSet(rctx, restoreText); err != nil {
			m.log.Printf("restore clipboard: %v", err)
		}
	}
	defer restoreClipboard()

	sentinel := "\u200b" + randomHex(8)
	if err := m.driver.ClipboardSet(ctx, sentinel); err != nil {
		m.log.Printf("set clipboard sentinel: %v", err)
	}
	wait := m.cfg.ClipboardWait
	if wait <= 0 {
		wait = 1200 * time.Millisecond
	}

	var reply string
	for attempt := 0; attempt < 3 && reply == ""; attempt++ {
		if ctx.Err() != nil {
			break
		}
		if attempt > 0 {
			if err := sleepCtx(ctx, 150*time.Millisecond); err != nil {
				break
			}
		}
		if _, err := m.driver.CopyLatest(ctx); err != nil {
			m.log.Printf("copy latest reply: %v", err)
		}
		deadline := time.Now().Add(wait)
		for {
			if ctx.Err() != nil {
				break
			}
			if t, _, err := m.driver.ClipboardGet(ctx); err == nil {
				t = strings.TrimRight(t, "\r\n")
				if t != "" && t != sentinel {
					reply = t
					break
				}
			}
			if time.Now().After(deadline) {
				break
			}
			if err := sleepCtx(ctx, 40*time.Millisecond); err != nil {
				break
			}
		}
	}
	restoreClipboard()
	if ctx.Err() != nil {
		return "", errTurnCancelled
	}
	if strings.TrimSpace(reply) == "" {
		if fallback, err := m.driver.FallbackReplyText(ctx); err == nil && strings.TrimSpace(fallback) != "" {
			reply = strings.TrimSpace(fallback)
		}
	}
	if strings.TrimSpace(reply) == "" {
		return "", errors.New("未能读取 Gemini 桌面端的回复内容")
	}
	if emit != nil {
		if err := emit(reply); err != nil {
			return "", fmt.Errorf("发送 ACP 更新失败：%w", err)
		}
	}
	return reply, nil
}

func (m *TaskManager) stopQuietly() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = m.driver.Stop(ctx)
}

func (m *TaskManager) waitFor(ctx context.Context, timeout time.Duration, cond func(UIStatus) bool) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		st, err := m.driver.Status(ctx)
		if err == nil {
			lastErr = nil
			if cond(st) {
				return nil
			}
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return fmt.Errorf("等待状态超时（最近一次状态读取错误：%v）", lastErr)
			}
			return errors.New("等待状态超时")
		}
		if err := sleepCtx(ctx, 100*time.Millisecond); err != nil {
			return err
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func normalizeModelID(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func isKnownModel(m string) bool {
	switch m {
	case "auto", "helium", "neon", "carbon":
		return true
	}
	return false
}

// lockWaitError maps a failed turn-lock acquisition to the caller-facing
// error. A caller context deadline is reported as a timeout rather than a
// cancellation (a 30s control-plane timeout can wrap a much longer LockWait),
// and LockWait is only named when LockWait itself expired.
func (m *TaskManager) lockWaitError(ctx context.Context, lerr error) error {
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errors.New("等待其它进程的 Gemini 桌面端任务结束超时")
		}
		return errTurnCancelled
	}
	if errors.Is(lerr, context.Canceled) || errors.Is(lerr, errTurnCancelled) {
		return errTurnCancelled
	}
	if errors.Is(lerr, context.DeadlineExceeded) {
		if m.cfg.LockWait > 0 {
			return fmt.Errorf("等待其它进程的 Gemini 桌面端任务结束超时（%s）", m.cfg.LockWait.Round(time.Second))
		}
		return errors.New("等待其它进程的 Gemini 桌面端任务结束超时")
	}
	return fmt.Errorf("等待其它进程的 Gemini 桌面端任务结束失败：%w", lerr)
}

// acquireTurnLock takes the cross-process turn mutex, bounded by Config.LockWait.
func (m *TaskManager) acquireTurnLock(ctx context.Context) (func(), error) {
	lockCtx := ctx
	var cancel context.CancelFunc
	if m.cfg.LockWait > 0 {
		lockCtx, cancel = context.WithTimeout(ctx, m.cfg.LockWait)
	}
	unlock, err := acquireTurnLock(lockCtx, m.cfg.LockName)
	if cancel != nil {
		cancel()
	}
	return unlock, err
}
