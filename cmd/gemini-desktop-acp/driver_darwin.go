//go:build darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// darwinDriver drives the Gemini for macOS desktop app through the macOS
// Accessibility (AX) API plus CGEvent clicks/keystrokes as a fallback. The app's
// web UI exposes the same control names as the Gemini for Windows app (zh-CN and
// English), so the label lists below mirror sidecar_source.cs. Every state
// decision (mode on/off, attached folder, menu open, busy) is read from AX
// attribute / structure state, never inferred from reply text.
//
// Set GEMINI_DESKTOP_ACP_DEBUG=1 to log status summaries and op steps to
// stderr; GEMINI_DESKTOP_ACP_DEBUG=2 additionally dumps the full AX tree after
// each snapshot. Logs never contain prompt or reply text.

var (
	newChatNames       = []string{"发起新对话", "新对话", "New chat"}
	chatModeNames      = []string{"对话", "Chat"}
	taskModeNames      = []string{"任务", "Task"}
	folderButtonNames  = []string{"文件夹", "Folder"}
	addFolderNames     = []string{"添加新文件夹", "Add new folder"}
	sendNames          = []string{"发送", "Send"}
	stopNames          = []string{"停止回答", "停止", "Stop response", "Stop answering", "Stop"}
	copyNames          = []string{"复制", "Copy"}
	removeFolderNames  = []string{"移除附加的文件夹", "Remove attached folder"}
	modeSelectorHints  = []string{"模式选择器", "模型选择器", "Model selector", "Model picker"}
	placeholderTexts   = []string{"问问 Gemini", "描述任务", "接着提问", "有什么需要我帮忙的吗？", "需要我为你做些什么？", "输入 @ 可使用关联应用、skill 等更多功能", "Ask Gemini", "Describe a task"}
	footerHints        = []string{"Gemini 是一款 AI 工具", "Gemini can make mistakes", "Gemini may display inaccurate info"}
	modelSpeakerNames  = []string{"Gemini 说", "Gemini says"}
	userPromptPrefixes = []string{"你说 ", "You said "}
	modelMenuRoles     = map[string]bool{"AXRadioButton": true, "AXMenuItem": true}
	folderItemRoles    = map[string]bool{"AXMenuItem": true, "AXRow": true, "AXCell": true}
)

func debugLevel() int {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GEMINI_DESKTOP_ACP_DEBUG"))) {
	case "", "0", "false", "off", "no":
		return 0
	case "2", "dump", "tree", "verbose":
		return 2
	default:
		return 1
	}
}

func dlogf(format string, args ...any) {
	fmt.Fprintf(stderr, "[gemini-desktop-acp] "+format+"\n", args...)
}

func debugf(format string, args ...any) {
	if debugLevel() >= 1 {
		dlogf("debug: "+format, args...)
	}
}

func debugTreeEnabled() bool { return debugLevel() >= 2 }

func truncateForLog(s string, max int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", "\\n"))
	if max <= 0 || len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

type darwinDriver struct {
	cfg Config
	mu  sync.Mutex
}

func newUIDriver(cfg Config) (UIDriver, error) {
	if err := loadAXFramework(); err != nil {
		return nil, err
	}
	dlogf("macOS UIDriver initialized (debug=%d)", debugLevel())
	return &darwinDriver{cfg: cfg}, nil
}

type darwinSnapshot struct {
	pid    int
	appRef uintptr
	tree   *axNode // owns the retained window element and its children
	stats  axWalkStats
	doc    string
	iconic bool

	winPos       axCGPoint
	winSize      axCGSize
	hasWinBounds bool
}

func (s *darwinSnapshot) release() {
	if s == nil {
		return
	}
	if s.tree != nil {
		s.tree.release()
		s.tree = nil
	}
	if s.appRef != 0 {
		cfRelease(s.appRef)
		s.appRef = 0
	}
}

// candidateGeminiPIDs returns PIDs that look like the Gemini for macOS desktop
// app's main process. Electron helper processes are skipped.
func candidateGeminiPIDs(cfg Config) []int {
	if raw := strings.TrimSpace(os.Getenv("GEMINI_DESKTOP_PID")); raw != "" {
		if pid, err := strconv.Atoi(raw); err == nil && pid > 0 {
			return []int{pid}
		}
	}
	out, err := exec.Command("ps", "-axww", "-o", "pid=,comm=").Output()
	if err != nil {
		debugf("ps failed: %v", err)
		return nil
	}
	expected := ""
	if cfg.GeminiExe != "" {
		base := strings.ToLower(filepath.Base(strings.TrimSpace(cfg.GeminiExe)))
		if base != "" && !strings.HasSuffix(base, ".app") {
			expected = base
		}
	}
	var pids []int
	seen := map[int]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		sep := strings.IndexAny(line, " \t")
		if sep <= 0 {
			continue
		}
		pid, perr := strconv.Atoi(strings.TrimSpace(line[:sep]))
		if perr != nil || pid <= 0 || seen[pid] {
			continue
		}
		commRaw := strings.TrimSpace(line[sep:])
		lower := strings.ToLower(commRaw)
		if lower == "" || strings.Contains(lower, "helper") || strings.Contains(lower, "--type=") {
			continue
		}
		base := strings.ToLower(filepath.Base(commRaw))
		match := base == "gemini" ||
			base == "google gemini" ||
			strings.Contains(lower, "/gemini.app/contents/macos/") ||
			(expected != "" && base == expected)
		if match {
			seen[pid] = true
			pids = append(pids, pid)
		}
	}
	sort.Ints(pids)
	debugf("gemini candidate pids=%v", pids)
	return pids
}

func (d *darwinDriver) loadSnapshot(ctx context.Context) (*darwinSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := loadAXFramework(); err != nil {
		return nil, err
	}
	if !axEnsureTrusted() {
		return nil, errors.New("未授予辅助功能权限：请在 系统设置 → 隐私与安全性 → 辅助功能 中勾选 gemini-desktop-acp（或启动它的 MaClaw.app；在终端里直接运行时勾选终端），然后重新运行本进程")
	}
	pids := candidateGeminiPIDs(d.cfg)
	if len(pids) == 0 {
		return nil, nil
	}
	var bestWin uintptr
	bestPid := 0
	bestScore := -1
	for _, pid := range pids {
		app := axUIElementCreateApplication(int32(pid))
		if app == 0 {
			continue
		}
		winsRef, errCode := axCopy(app, "AXWindows")
		cfRelease(app)
		if errCode != 0 || winsRef == 0 {
			debugf("pid %d AXWindows failed: AXError=%d", pid, errCode)
			continue
		}
		if cfGetTypeID(winsRef) == cfArrayGetTypeID() {
			count := cfArrayGetCount(winsRef)
			debugf("pid %d AXWindows count=%d", pid, count)
			for i := int64(0); i < count; i++ {
				w := cfArrayGetValueAtIndex(winsRef, i)
				if w == 0 {
					continue
				}
				role := axStringAttr(w, "AXRole")
				if role != "" && role != "AXWindow" {
					continue
				}
				subrole := axStringAttr(w, "AXSubrole")
				title := axStringAttr(w, "AXTitle")
				minimized, _ := axBoolAttr(w, "AXMinimized")
				score := 0
				if subrole == "AXStandardWindow" {
					score += 2
				}
				if strings.Contains(strings.ToLower(title), "gemini") {
					score += 4
				}
				if strings.TrimSpace(title) != "" {
					score += 1
				}
				if !minimized {
					score += 1
				}
				debugf("gemini pid=%d window role=%s subrole=%q title=%q minimized=%v score=%d", pid, role, subrole, title, minimized, score)
				if bestWin == 0 || score > bestScore {
					if bestWin != 0 {
						cfRelease(bestWin)
					}
					cfRetain(w)
					bestWin = w
					bestPid = pid
					bestScore = score
				}
			}
		}
		cfRelease(winsRef)
	}
	if bestWin == 0 {
		debugf("Gemini 进程存在（pids=%v）但没有可访问窗口", pids)
		return nil, nil
	}
	appRef := axUIElementCreateApplication(int32(bestPid))
	tree, stats := axReadTree(bestWin, 32, 4000)
	if tree == nil {
		if appRef != 0 {
			cfRelease(appRef)
		}
		cfRelease(bestWin)
		return nil, nil
	}
	snap := &darwinSnapshot{
		pid:    bestPid,
		appRef: appRef,
		tree:   tree,
		stats:  stats,
		doc:    tree.title,
		iconic: tree.minimized,
	}
	if tree.hasBounds {
		snap.winPos, snap.winSize, snap.hasWinBounds = tree.pos, tree.size, true
	}
	debugf("snapshot pid=%d title=%q iconic=%v bounds=%.0f,%.0f %.0fx%.0f nodes=%d truncated=%v errors=%d",
		snap.pid, snap.doc, snap.iconic, snap.winPos.X, snap.winPos.Y, snap.winSize.Width, snap.winSize.Height, stats.nodes, stats.truncated, stats.errs)
	if debugTreeEnabled() {
		dumpAXTree(snap)
	}
	return snap, nil
}

func dumpAXTree(s *darwinSnapshot) {
	dlogf("---- AX tree pid=%d title=%q nodes=%d truncated=%v ----", s.pid, s.doc, s.stats.nodes, s.stats.truncated)
	s.tree.forEach(func(n *axNode) bool {
		indent := strings.Repeat("  ", n.depth)
		bounds := ""
		if n.hasBounds {
			bounds = fmt.Sprintf(" (%.0f,%.0f %.0fx%.0f)", n.pos.X, n.pos.Y, n.size.Width, n.size.Height)
		}
		state := ""
		if n.enabledSet {
			state += fmt.Sprintf(" enabled=%v", n.enabled)
		}
		if n.selectedSet {
			state += fmt.Sprintf(" selected=%v", n.selected)
		}
		if n.expandedSet {
			state += fmt.Sprintf(" expanded=%v", n.expanded)
		}
		dlogf("AX %s%s sub=%q title=%q desc=%q help=%q val=%q id=%q%s%s",
			indent, n.role, n.subrole,
			truncateForLog(n.title, 80), truncateForLog(n.desc, 80), truncateForLog(n.help, 40),
			truncateForLog(n.value, 80), truncateForLog(n.identifier, 40), bounds, state)
		return true
	})
	dlogf("---- AX tree end ----")
}

// logAXSummary always logs compact diagnostics so a failed lookup reports what
// controls were actually visible in the AX tree.
func logAXSummary(s *darwinSnapshot, reason string) {
	if s == nil {
		dlogf("AX summary (%s): no snapshot", reason)
		return
	}
	var labels []string
	edits := 0
	texts := 0
	buttons := 0
	s.tree.forEach(func(n *axNode) bool {
		switch {
		case roleIsButtonLike(n.role):
			buttons++
			if len(labels) < 60 {
				name := n.label()
				if name == "" {
					name = n.value
				}
				labels = append(labels, fmt.Sprintf("%s:%q", n.role, truncateForLog(name, 48)))
			}
		case roleIsEdit(n.role):
			edits++
		case n.role == "AXStaticText":
			texts++
		}
		return true
	})
	dlogf("AX summary (%s): pid=%d nodes=%d buttons=%d edits=%d texts=%d truncated=%v labels=%s",
		reason, s.pid, s.stats.nodes, buttons, edits, texts, s.stats.truncated, strings.Join(labels, ", "))
}

// ---------------- snapshot queries ----------------

// findComposer picks the most likely prompt input: AXTextArea beats
// AXTextField, a larger/lower element beats a small sidebar search box.
func (s *darwinSnapshot) findComposer() *axNode {
	var best *axNode
	bestScore := math.Inf(-1)
	s.tree.forEach(func(n *axNode) bool {
		if !roleIsEdit(n.role) {
			return true
		}
		score := 0.0
		if n.role == "AXTextArea" {
			score += 1000
		}
		if n.hasBounds {
			score += float64(n.size.Width) * float64(n.size.Height)
			if s.hasWinBounds {
				cx := s.winPos.X + s.winSize.Width/2
				cy := s.winPos.Y + s.winSize.Height*0.75
				d := math.Abs(n.pos.X+n.size.Width/2-cx) + math.Abs(n.pos.Y+n.size.Height/2-cy)
				score -= d
			}
		}
		if strings.TrimSpace(n.value) != "" {
			score += 200
		}
		debugf("composer candidate role=%s label=%q bounds=%v score=%.0f", n.role, trim150(n.label()), n.hasBounds, score)
		if best == nil || score > bestScore {
			best = n
			bestScore = score
		}
		return true
	})
	return best
}

func trim150(v string) string { return truncateForLog(v, 60) }

func (s *darwinSnapshot) findClickableNamed(names []string) *axNode {
	var found *axNode
	s.tree.forEach(func(n *axNode) bool {
		if found != nil {
			return false
		}
		if roleIsButtonLike(n.role) && n.enabledOrUnset() && n.nameIn(names) {
			found = n
			return false
		}
		return true
	})
	return found
}

func (s *darwinSnapshot) collectEnabledButtonsNamed(names []string) []*axNode {
	var out []*axNode
	s.tree.forEach(func(n *axNode) bool {
		if n.role == "AXButton" && n.enabledOrUnset() && n.nameIn(names) {
			out = append(out, n)
		}
		return true
	})
	return out
}

func (s *darwinSnapshot) hasRemoveFolderNode() *axNode {
	return s.findClickableNamed(removeFolderNames)
}

func (s *darwinSnapshot) findFolderButton() *axNode {
	return s.findClickableNamed(folderButtonNames)
}

func (s *darwinSnapshot) findAddFolderButton() *axNode {
	return s.findClickableNamed(addFolderNames)
}

func (s *darwinSnapshot) structuralMode() string {
	if s.findFolderButton() != nil || s.hasRemoveFolderNode() != nil {
		return "task"
	}
	return "chat"
}

func (s *darwinSnapshot) findModeButton(names []string) *axNode {
	var found *axNode
	s.tree.forEach(func(n *axNode) bool {
		if found != nil {
			return false
		}
		if roleIsToggle(n.role) && n.enabledOrUnset() && n.nameIn(names) {
			found = n
			return false
		}
		return true
	})
	return found
}

func (s *darwinSnapshot) findModelButton() *axNode {
	var found *axNode
	s.tree.forEach(func(n *axNode) bool {
		if found != nil {
			return false
		}
		if roleIsButtonLike(n.role) && n.enabledOrUnset() && n.nameContains(modeSelectorHints) {
			found = n
			return false
		}
		return true
	})
	return found
}

func (s *darwinSnapshot) modelMenuTargets() []*axNode {
	var out []*axNode
	s.tree.forEach(func(n *axNode) bool {
		if modelMenuRoles[n.role] && n.enabledOrUnset() {
			out = append(out, n)
		}
		return true
	})
	return out
}

func isKnownActionLabel(n *axNode) bool {
	switch {
	case n.nameIn(addFolderNames), n.nameIn(folderButtonNames), n.nameIn(removeFolderNames),
		n.nameIn(newChatNames), n.nameIn(chatModeNames), n.nameIn(taskModeNames),
		n.nameIn(sendNames), n.nameIn(stopNames), n.nameIn(copyNames):
		return true
	}
	return false
}

// scanFolderMenu returns the open folder-menu entries and whether the "add
// folder" action is visible.
func (s *darwinSnapshot) scanFolderMenu() ([]*axNode, bool) {
	var items []*axNode
	hasAdd := false
	seen := map[string]bool{}
	s.tree.forEach(func(n *axNode) bool {
		if n.nameIn(addFolderNames) {
			hasAdd = true
			return true
		}
		if !folderItemRoles[n.role] || !n.enabledOrUnset() {
			return true
		}
		name := n.label()
		if name == "" || isKnownActionLabel(n) {
			return true
		}
		key := strings.ToLower(strings.TrimSpace(name))
		if seen[key] {
			return true
		}
		seen[key] = true
		items = append(items, n)
		return true
	})
	return items, hasAdd
}

// ---------------- status ----------------

func (d *darwinDriver) buildStatus(s *darwinSnapshot) UIStatus {
	st := UIStatus{Found: true, PID: s.pid, Doc: s.doc, Iconic: s.iconic}
	if composer := s.findComposer(); composer != nil {
		st.HasComposer = true
		st.ComposerName = composer.label()
		st.ComposerValue = composer.value
	}
	var chatBtn, taskBtn *axNode
	var buttonNames []string
	removeFolder := false
	modelLabel := ""
	hasNewChat := false
	copyCount := 0
	send := false
	stop := false

	s.tree.forEach(func(n *axNode) bool {
		if roleIsEdit(n.role) {
			return true
		}
		if n.role == "AXLink" && n.nameIn(newChatNames) {
			hasNewChat = true
		}
		if !roleIsButtonLike(n.role) {
			return true
		}
		nm := n.label()
		if nm != "" {
			buttonNames = append(buttonNames, nm)
		}
		switch {
		case n.nameIn(stopNames):
			stop = true
		case n.nameIn(sendNames):
			if n.enabledOrUnset() {
				send = true
			}
		case n.nameIn(copyNames):
			if n.role == "AXButton" && n.enabledOrUnset() {
				copyCount++
			}
		case n.nameIn(removeFolderNames):
			removeFolder = true
		case n.nameIn(chatModeNames) && roleIsToggle(n.role):
			if chatBtn == nil {
				chatBtn = n
			}
		case n.nameIn(taskModeNames) && roleIsToggle(n.role):
			if taskBtn == nil {
				taskBtn = n
			}
		case n.nameContains(modeSelectorHints):
			if modelLabel == "" {
				modelLabel = nm
			}
		}
		if n.nameIn(newChatNames) {
			hasNewChat = true
		}
		return true
	})

	st.Busy = stop
	st.Send = send
	st.CopyCount = copyCount
	st.FolderAttached = removeFolder
	if removeFolder {
		for i, nm := range buttonNames {
			hit := false
			for _, want := range removeFolderNames {
				if strings.EqualFold(strings.TrimSpace(nm), strings.TrimSpace(want)) {
					hit = true
					break
				}
			}
			if hit && i > 0 {
				st.FolderChip = buttonNames[i-1]
				break
			}
		}
	}
	st.NewChatPage = chatBtn != nil && taskBtn != nil
	st.ModeChatOn = chatBtn != nil && chatBtn.toggleOn()
	st.ModeTaskOn = taskBtn != nil && taskBtn.toggleOn()
	st.ModelLabel = modelLabel
	st.HasNewChat = hasNewChat
	debugf("status pid=%d found=%v iconic=%v doc=%q busy=%v send=%v copies=%d hasComposer=%v composerLen=%d composerName=%q newChatPage=%v modeChat=%v modeTask=%v folder=%v chip=%q model=%q hasNewChat=%v",
		st.PID, st.Found, st.Iconic, st.Doc, st.Busy, st.Send, st.CopyCount, st.HasComposer, utf8.RuneCountInString(st.ComposerValue), st.ComposerName,
		st.NewChatPage, st.ModeChatOn, st.ModeTaskOn, st.FolderAttached, st.FolderChip, st.ModelLabel, st.HasNewChat)
	return st
}

// ---------------- activating controls ----------------

func activateAppRef(pid int) error {
	app := axUIElementCreateApplication(int32(pid))
	if app == 0 {
		return errors.New("无法创建 AX 应用对象")
	}
	defer cfRelease(app)
	if code := axSetBoolAttr(app, "AXFrontmost", true); code != 0 {
		return fmt.Errorf("设置 AXFrontmost 失败: AXError=%d", code)
	}
	return nil
}

func activateNode(n *axNode, pid int) (string, error) {
	if n == nil {
		return "", errors.New("控件为空")
	}
	for _, action := range []string{"AXPress", "AXShowMenu", "AXConfirm"} {
		if code := axPerform(n.ref, action); code == 0 {
			debugf("activate %q role=%s via %s", truncateForLog(n.label(), 60), n.role, action)
			return action, nil
		} else {
			debugf("activate %q via %s failed: AXError=%d", truncateForLog(n.label(), 60), action, code)
		}
	}
	if n.hasBounds && n.size.Width > 0 && n.size.Height > 0 {
		x := n.pos.X + n.size.Width/2
		y := n.pos.Y + n.size.Height/2
		if err := cgClick(x, y); err == nil {
			debugf("activate %q via CGEvent click at (%.0f,%.0f)", truncateForLog(n.label(), 60), x, y)
			return "mouse_click", nil
		} else {
			debugf("activate %q CGEvent click failed: %v", truncateForLog(n.label(), 60), err)
		}
	}
	return "", fmt.Errorf("无法触发 %q（AXPress/AXShowMenu/AXConfirm/鼠标点击均失败）", truncateForLog(n.label(), 60))
}

func focusNode(n *axNode) error {
	if n == nil {
		return errors.New("控件为空")
	}
	if code := axSetBoolAttr(n.ref, "AXFocused", true); code == 0 {
		return nil
	} else {
		debugf("AXFocused failed: AXError=%d", code)
	}
	if n.hasBounds && n.size.Width > 0 && n.size.Height > 0 {
		return cgClick(n.pos.X+n.size.Width/2, n.pos.Y+n.size.Height/2)
	}
	return errors.New("无法聚焦控件")
}

// ---------------- clipboard ----------------

func clipboardRead(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "pbpaste").Output()
	if err != nil {
		return "", fmt.Errorf("pbpaste 失败: %w", err)
	}
	return string(out), nil
}

func clipboardWrite(ctx context.Context, text string) error {
	cmd := exec.CommandContext(ctx, "pbcopy")
	cmd.Stdin = strings.NewReader(text)
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("pbcopy 失败: %w (%s)", err, msg)
		}
		return fmt.Errorf("pbcopy 失败: %w", err)
	}
	return nil
}

// valueMatches mirrors the Windows sidecar's comparison: exact match, or equal
// after trimming trailing whitespace/newlines, or after nbsp normalization.
func valueMatches(got, want string) bool {
	a := strings.ReplaceAll(strings.ReplaceAll(got, "\r\n", "\n"), "\r", "\n")
	b := strings.ReplaceAll(strings.ReplaceAll(want, "\r\n", "\n"), "\r", "\n")
	if a == b {
		return true
	}
	if strings.TrimRight(a, " \n\t") == strings.TrimRight(b, " \n\t") {
		return true
	}
	if strings.ReplaceAll(a, "\u00a0", " ") == strings.ReplaceAll(b, "\u00a0", " ") {
		return true
	}
	return false
}

func normalizeFolderPath(p string) string {
	t := strings.TrimSpace(strings.Trim(strings.TrimSpace(p), `"`))
	for len(t) > 1 && strings.HasSuffix(t, "/") {
		t = t[:len(t)-1]
	}
	return t
}

func anyItemMatchesPath(candidates []string, target, home string) bool {
	t := normalizeFolderPath(target)
	if t == "" {
		return false
	}
	base := filepath.Base(t)
	for _, item := range candidates {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if strings.EqualFold(item, t) || strings.EqualFold(item, base) {
			return true
		}
		if strings.HasSuffix(strings.ToLower(item), strings.ToLower(t)) {
			return true
		}
		if home != "" && strings.HasPrefix(t, normalizeFolderPath(home)+"/") {
			tilde := "~/" + t[len(normalizeFolderPath(home))+1:]
			if strings.EqualFold(item, tilde) || strings.HasSuffix(strings.ToLower(item), strings.ToLower(tilde)) {
				return true
			}
		}
	}
	return false
}

func labelMatchesModel(name, model string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	lower := strings.ToLower(name)
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "auto":
		return strings.Contains(lower, "自动") || strings.Contains(lower, "auto")
	case "helium":
		return strings.Contains(lower, "helium")
	case "neon":
		return strings.Contains(lower, "neon")
	case "carbon":
		return strings.Contains(lower, "carbon")
	default:
		return strings.Contains(lower, strings.ToLower(strings.TrimSpace(model)))
	}
}

// ---------------- UIDriver ----------------

func (d *darwinDriver) Status(ctx context.Context) (UIStatus, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	snap, err := d.loadSnapshot(ctx)
	if err != nil {
		return UIStatus{}, err
	}
	if snap == nil {
		return UIStatus{}, nil
	}
	defer snap.release()
	return d.buildStatus(snap), nil
}

func (d *darwinDriver) RestoreNoActivate(ctx context.Context) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	snap, err := d.loadSnapshot(ctx)
	if err != nil {
		return false, err
	}
	if snap == nil {
		return false, errors.New("Gemini 窗口未找到")
	}
	defer snap.release()
	wasMinimized := snap.iconic
	if wasMinimized {
		if code := axSetBoolAttr(snap.tree.ref, "AXMinimized", false); code != 0 {
			debugf("RestoreNoActivate un-minimize failed: AXError=%d", code)
		}
		for i := 0; i < 25; i++ {
			if err := sleepCtx(ctx, 100*time.Millisecond); err != nil {
				return false, err
			}
			if minNow, ok := axBoolAttr(snap.tree.ref, "AXMinimized"); ok && !minNow {
				break
			}
		}
	}
	// Raise the window so Chromium keeps rendering even when another window
	// covers it (mirrors the Windows TOPMOST round-trip, without activation).
	if code := axPerform(snap.tree.ref, "AXRaise"); code != 0 {
		debugf("RestoreNoActivate AXRaise failed: AXError=%d", code)
	}
	nowMinimized := snap.iconic
	if minNow, ok := axBoolAttr(snap.tree.ref, "AXMinimized"); ok {
		nowMinimized = minNow
	}
	restored := wasMinimized && !nowMinimized
	debugf("RestoreNoActivate wasMinimized=%v nowMinimized=%v restored=%v", wasMinimized, nowMinimized, restored)
	return restored, nil
}

func (d *darwinDriver) Minimize(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	snap, err := d.loadSnapshot(ctx)
	if err != nil {
		return err
	}
	if snap == nil {
		return errors.New("Gemini 窗口未找到")
	}
	defer snap.release()
	code := axSetBoolAttr(snap.tree.ref, "AXMinimized", true)
	if code != 0 {
		return fmt.Errorf("最小化 Gemini 窗口失败: AXError=%d", code)
	}
	if err := sleepCtx(ctx, 200*time.Millisecond); err != nil {
		return err
	}
	minNow, ok := axBoolAttr(snap.tree.ref, "AXMinimized")
	if ok && !minNow {
		return errors.New("最小化 Gemini 窗口未生效")
	}
	return nil
}

func (d *darwinDriver) NewChat(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	snap, err := d.loadSnapshot(ctx)
	if err != nil {
		return err
	}
	if snap == nil {
		return errors.New("Gemini 窗口未找到")
	}
	defer snap.release()
	node := snap.findClickableNamed(newChatNames)
	if node == nil {
		logAXSummary(snap, "new chat button missing")
		return errors.New("未找到“发起新对话”入口")
	}
	if _, aerr := activateNode(node, snap.pid); aerr != nil {
		return fmt.Errorf("无法触发“发起新对话”: %w", aerr)
	}
	return nil
}

func (d *darwinDriver) SelectMode(ctx context.Context, mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "chat" && mode != "task" {
		return errors.New("mode 必须是 chat 或 task")
	}
	names := taskModeNames
	if mode == "chat" {
		names = chatModeNames
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for attempt := 0; attempt < 24; attempt++ {
		snap, err := d.loadSnapshot(ctx)
		if err != nil {
			return err
		}
		if snap == nil {
			return errors.New("Gemini 窗口未找到")
		}
		btn := snap.findModeButton(names)
		if btn == nil {
			if attempt == 0 {
				logAXSummary(snap, "mode button missing")
			}
			snap.release()
			return errors.New("未找到模式切换按钮（对话/任务），请确认当前是新对话页面")
		}
		on := btn.toggleOn()
		structural := snap.structuralMode()
		if on && structural == mode {
			snap.release()
			debugf("SelectMode already %s", mode)
			return nil
		}
		if !on {
			_, aerr := activateNode(btn, snap.pid)
			snap.release()
			if aerr != nil {
				return fmt.Errorf("切换模式失败: %w", aerr)
			}
			if err := sleepCtx(ctx, 150*time.Millisecond); err != nil {
				return err
			}
			continue
		}
		snap.release()
		// Toggle already On: wait for the structural marker (task folder
		// picker) to render instead of clicking again, which toggles it off.
		if err := sleepCtx(ctx, 120*time.Millisecond); err != nil {
			return err
		}
	}
	return fmt.Errorf("切换模式未生效: %s", mode)
}

func (d *darwinDriver) waitModelSelected(ctx context.Context, model string, polls int) bool {
	for i := 0; i < polls; i++ {
		if err := sleepCtx(ctx, 160*time.Millisecond); err != nil {
			return false
		}
		snap, err := d.loadSnapshot(ctx)
		if err != nil || snap == nil {
			continue
		}
		btn := snap.findModelButton()
		label := ""
		if btn != nil {
			label = btn.label()
		}
		menuOpen := len(snap.modelMenuTargets()) > 0
		snap.release()
		debugf("waitModelSelected poll=%d label=%q menuOpen=%v want=%s", i, truncateForLog(label, 60), menuOpen, model)
		if labelMatchesModel(label, model) && !menuOpen {
			return true
		}
	}
	return false
}

func (d *darwinDriver) collapseModelMenu(ctx context.Context) {
	snap, err := d.loadSnapshot(ctx)
	if err != nil || snap == nil {
		return
	}
	btn := snap.findModelButton()
	if btn != nil && btn.expandedSet && btn.expanded {
		if _, aerr := activateNode(btn, snap.pid); aerr != nil {
			debugf("collapseModelMenu: %v", aerr)
		}
	}
	snap.release()
}

func (d *darwinDriver) SelectModel(ctx context.Context, model string) error {
	model = strings.ToLower(strings.TrimSpace(model))
	if model == "" {
		return errors.New("model 不能为空")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	lastLabel := ""
	for attempt := 0; attempt < 2; attempt++ {
		snap, err := d.loadSnapshot(ctx)
		if err != nil {
			return err
		}
		if snap == nil {
			return errors.New("Gemini 窗口未找到")
		}
		btn := snap.findModelButton()
		if btn == nil {
			logAXSummary(snap, "model selector missing")
			snap.release()
			return errors.New("未找到模型选择器按钮")
		}
		label := btn.label()
		if labelMatchesModel(label, model) {
			snap.release()
			debugf("SelectModel already %s (label=%q)", model, truncateForLog(label, 60))
			return nil
		}
		lastLabel = label
		expanded := btn.expandedSet && btn.expanded
		if !expanded {
			if _, aerr := activateNode(btn, snap.pid); aerr != nil {
				snap.release()
				return fmt.Errorf("展开模型选择器失败: %w", aerr)
			}
		}
		snap.release()

		activated := false
		for i := 0; i < 25 && !activated; i++ {
			if err := sleepCtx(ctx, 150*time.Millisecond); err != nil {
				return err
			}
			s2, err := d.loadSnapshot(ctx)
			if err != nil || s2 == nil {
				continue
			}
			targets := s2.modelMenuTargets()
			if i == 0 || len(targets) == 0 {
				debugf("SelectModel menu poll=%d targets=%d", i, len(targets))
			}
			for _, n := range targets {
				name := n.label()
				if name == "" {
					name = n.textValue()
				}
				if !labelMatchesModel(name, model) {
					continue
				}
				if _, aerr := activateNode(n, s2.pid); aerr == nil {
					activated = true
				}
				break
			}
			s2.release()
		}
		if !activated {
			snap2, _ := d.loadSnapshot(ctx)
			if snap2 != nil {
				logAXSummary(snap2, "model menu target missing")
				snap2.release()
			}
			d.collapseModelMenu(ctx)
			return fmt.Errorf("模型菜单中没有找到模型: %s", model)
		}
		if d.waitModelSelected(ctx, model, 30) {
			debugf("SelectModel changed to %s", model)
			return nil
		}
		d.collapseModelMenu(ctx)
	}
	return fmt.Errorf("模型切换未生效: 期望 %s，当前标签“%s”", model, lastLabel)
}

func (d *darwinDriver) folderMenuLocked(ctx context.Context) (FolderMenu, error) {
	for round := 0; round < 3; round++ {
		snap, err := d.loadSnapshot(ctx)
		if err != nil {
			return FolderMenu{}, err
		}
		if snap == nil {
			return FolderMenu{}, errors.New("Gemini 窗口未找到")
		}
		if snap.hasRemoveFolderNode() != nil {
			snap.release()
			debugf("folderMenu attached=true")
			return FolderMenu{Attached: true, Items: []string{}, HasAdd: false}, nil
		}
		items, hasAdd := snap.scanFolderMenu()
		if len(items) > 0 || hasAdd {
			names := make([]string, 0, len(items))
			for _, it := range items {
				names = append(names, it.label())
			}
			snap.release()
			debugf("folderMenu already open items=%v hasAdd=%v", names, hasAdd)
			return FolderMenu{Attached: false, Items: names, HasAdd: hasAdd}, nil
		}
		fbtn := snap.findFolderButton()
		if fbtn == nil {
			if round < 2 {
				snap.release()
				if err := sleepCtx(ctx, 200*time.Millisecond); err != nil {
					return FolderMenu{}, err
				}
				continue
			}
			logAXSummary(snap, "folder button missing")
			snap.release()
			return FolderMenu{}, errors.New("未找到任务模式的“文件夹”按钮（请确认已切换到任务模式）")
		}
		expanded := fbtn.expandedSet && fbtn.expanded
		if !expanded {
			if _, aerr := activateNode(fbtn, snap.pid); aerr != nil {
				snap.release()
				return FolderMenu{}, fmt.Errorf("展开文件夹菜单失败: %w", aerr)
			}
		}
		snap.release()
		for i := 0; i < 12; i++ {
			if err := sleepCtx(ctx, 80*time.Millisecond); err != nil {
				return FolderMenu{}, err
			}
			s2, err := d.loadSnapshot(ctx)
			if err != nil {
				return FolderMenu{}, err
			}
			if s2 == nil {
				continue
			}
			items2, hasAdd2 := s2.scanFolderMenu()
			if len(items2) > 0 || hasAdd2 {
				names := make([]string, 0, len(items2))
				for _, it := range items2 {
					names = append(names, it.label())
				}
				s2.release()
				debugf("folderMenu opened items=%v hasAdd=%v", names, hasAdd2)
				return FolderMenu{Attached: false, Items: names, HasAdd: hasAdd2}, nil
			}
			s2.release()
		}
		if err := sleepCtx(ctx, 120*time.Millisecond); err != nil {
			return FolderMenu{}, err
		}
	}
	snap, _ := d.loadSnapshot(ctx)
	if snap != nil {
		logAXSummary(snap, "folder menu did not appear")
		snap.release()
	}
	return FolderMenu{}, errors.New("文件夹菜单没有出现")
}

func (d *darwinDriver) OpenFolderMenu(ctx context.Context) (FolderMenu, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.folderMenuLocked(ctx)
}

func (d *darwinDriver) ChooseFolder(ctx context.Context, path string) (bool, error) {
	path = normalizeFolderPath(path)
	if path == "" {
		return false, errors.New("path 不能为空")
	}
	home, _ := os.UserHomeDir()
	d.mu.Lock()
	defer d.mu.Unlock()
	for round := 0; round < 2; round++ {
		snap, err := d.loadSnapshot(ctx)
		if err != nil {
			return false, err
		}
		if snap == nil {
			return false, errors.New("Gemini 窗口未找到")
		}
		if snap.hasRemoveFolderNode() != nil {
			snap.release()
			debugf("ChooseFolder already attached")
			return true, nil
		}
		items, _ := snap.scanFolderMenu()
		if len(items) == 0 {
			snap.release()
			if _, merr := d.folderMenuLocked(ctx); merr != nil {
				return false, merr
			}
			if err := sleepCtx(ctx, 100*time.Millisecond); err != nil {
				return false, err
			}
			continue
		}
		found := false
		for _, it := range items {
			if !anyItemMatchesPath(it.candidateNames(), path, home) {
				continue
			}
			display := it.label()
			if _, aerr := activateNode(it, snap.pid); aerr != nil {
				debugf("ChooseFolder activate %q failed: %v", truncateForLog(display, 60), aerr)
				continue
			}
			debugf("ChooseFolder clicked item %q for %s", truncateForLog(display, 80), path)
			found = true
			break
		}
		if !found {
			var names []string
			for _, it := range items {
				names = append(names, it.label())
			}
			debugf("ChooseFolder no menu item matched %s (items=%v)", path, names)
			snap.release()
			return false, nil
		}
		snap.release()
		for i := 0; i < 40; i++ {
			if err := sleepCtx(ctx, 90*time.Millisecond); err != nil {
				return true, nil
			}
			s2, err := d.loadSnapshot(ctx)
			if err != nil {
				debugf("ChooseFolder poll error: %v", err)
				continue
			}
			if s2 == nil {
				continue
			}
			attached := s2.hasRemoveFolderNode() != nil
			s2.release()
			if attached {
				debugf("ChooseFolder attached after %d polls", i+1)
				return true, nil
			}
		}
		debugf("ChooseFolder clicked item but folderAttached was not observed")
		return true, nil
	}
	return false, nil
}

func (d *darwinDriver) AddFolder(ctx context.Context, path string) (bool, error) {
	path = normalizeFolderPath(path)
	if path == "" {
		return false, errors.New("path 不能为空")
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	snap, err := d.loadSnapshot(ctx)
	if err != nil {
		return false, err
	}
	if snap == nil {
		return false, errors.New("Gemini 窗口未找到")
	}
	addBtn := snap.findAddFolderButton()
	if addBtn == nil {
		snap.release()
		if _, merr := d.folderMenuLocked(ctx); merr != nil {
			return false, merr
		}
		if err := sleepCtx(ctx, 100*time.Millisecond); err != nil {
			return false, err
		}
		snap, err = d.loadSnapshot(ctx)
		if err != nil {
			return false, err
		}
		if snap == nil {
			return false, errors.New("Gemini 窗口未找到")
		}
		addBtn = snap.findAddFolderButton()
	}
	if addBtn == nil {
		logAXSummary(snap, "add folder button missing")
		snap.release()
		return false, errors.New("未找到“添加新文件夹”按钮")
	}
	pid := snap.pid
	if _, aerr := activateNode(addBtn, pid); aerr != nil {
		snap.release()
		return false, errors.New("无法点击“添加新文件夹”")
	}
	snap.release()
	debugf("AddFolder clicked add-folder button; automating the macOS open panel")
	if err := sleepCtx(ctx, 900*time.Millisecond); err != nil {
		return false, err
	}
	if aerr := activateAppRef(pid); aerr != nil {
		debugf("AddFolder activate app: %v", aerr)
	}
	if err := sleepCtx(ctx, 250*time.Millisecond); err != nil {
		return false, err
	}

	prevText, prevErr := clipboardRead(ctx)
	hadPrev := prevErr == nil && prevText != ""
	if werr := clipboardWrite(ctx, path); werr != nil {
		debugf("AddFolder clipboard write: %v", werr)
	}
	restored := false
	restoreClip := func() {
		if restored {
			return
		}
		restored = true
		rctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if hadPrev {
			_ = clipboardWrite(rctx, prevText)
		} else {
			_ = clipboardWrite(rctx, "")
		}
	}
	defer restoreClip()

	// Cmd+Shift+G -> "Go to folder" sheet, paste the path, Return to navigate,
	// Return again to pick the folder.
	cgKey(keyCodeG, cgFlagMaskCommand|cgFlagMaskShift)
	debugf("AddFolder sent Cmd+Shift+G")
	if err := sleepCtx(ctx, 700*time.Millisecond); err != nil {
		return false, err
	}
	cgKey(keyCodeA, cgFlagMaskCommand)
	cgKey(keyCodeV, cgFlagMaskCommand)
	debugf("AddFolder pasted path (chars=%d)", utf8.RuneCountInString(path))
	if err := sleepCtx(ctx, 450*time.Millisecond); err != nil {
		return false, err
	}
	cgKey(keyCodeReturn, 0)
	if err := sleepCtx(ctx, 900*time.Millisecond); err != nil {
		return false, err
	}
	cgKey(keyCodeReturn, 0)
	if err := sleepCtx(ctx, 400*time.Millisecond); err != nil {
		return false, err
	}
	restoreClip()

	for i := 0; i < 80; i++ {
		if err := sleepCtx(ctx, 200*time.Millisecond); err != nil {
			return false, err
		}
		s2, err := d.loadSnapshot(ctx)
		if err != nil {
			debugf("AddFolder poll error: %v", err)
			continue
		}
		if s2 == nil {
			continue
		}
		attached := s2.hasRemoveFolderNode() != nil
		s2.release()
		if attached {
			debugf("AddFolder attached after %d polls", i+1)
			return true, nil
		}
	}
	debugf("AddFolder: folderAttached not observed after open-panel automation; closing panel")
	cgKey(keyCodeEscape, 0)
	cgKey(keyCodeEscape, 0)
	return false, nil
}

func (d *darwinDriver) SetComposer(ctx context.Context, text string) (ComposerResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	snap, err := d.loadSnapshot(ctx)
	if err != nil {
		return ComposerResult{}, err
	}
	if snap == nil {
		return ComposerResult{}, errors.New("Gemini 窗口未找到")
	}
	composer := snap.findComposer()
	if composer == nil {
		logAXSummary(snap, "composer not found")
		snap.release()
		return ComposerResult{}, errors.New("未找到 Gemini 输入框")
	}
	code := axSetStringAttr(composer.ref, "AXValue", text)
	debugf("SetComposer AXValue set AXError=%d (chars=%d)", code, utf8.RuneCountInString(text))

	matched := false
	actual := ""
	for i := 0; i < 20; i++ {
		if i > 0 {
			if err := sleepCtx(ctx, 60*time.Millisecond); err != nil {
				snap.release()
				return ComposerResult{}, err
			}
		}
		actual = axStringAttr(composer.ref, "AXValue")
		if valueMatches(actual, text) {
			matched = true
			break
		}
	}
	snap.release()

	if !matched {
		debugf("SetComposer AXValue did not stick (want=%d chars got=%d chars); trying clipboard paste fallback",
			utf8.RuneCountInString(text), utf8.RuneCountInString(actual))
		snap2, err := d.loadSnapshot(ctx)
		if err != nil {
			return ComposerResult{}, err
		}
		if snap2 == nil {
			return ComposerResult{}, errors.New("Gemini 窗口未找到")
		}
		comp2 := snap2.findComposer()
		if comp2 == nil {
			snap2.release()
			return ComposerResult{}, errors.New("未找到 Gemini 输入框")
		}
		if aerr := activateAppRef(snap2.pid); aerr != nil {
			debugf("SetComposer activate app: %v", aerr)
		}
		if ferr := focusNode(comp2); ferr != nil {
			debugf("SetComposer focus composer: %v", ferr)
		}
		if err := sleepCtx(ctx, 150*time.Millisecond); err != nil {
			snap2.release()
			return ComposerResult{}, err
		}
		prevText, prevErr := clipboardRead(ctx)
		hadPrev := prevErr == nil && prevText != ""
		if werr := clipboardWrite(ctx, text); werr != nil {
			debugf("SetComposer clipboard write: %v", werr)
		}
		cgKey(keyCodeA, cgFlagMaskCommand)
		if err := sleepCtx(ctx, 80*time.Millisecond); err != nil {
			snap2.release()
			return ComposerResult{}, err
		}
		cgKey(keyCodeV, cgFlagMaskCommand)
		debugf("SetComposer pasted prompt (chars=%d)", utf8.RuneCountInString(text))
		for i := 0; i < 25 && !matched; i++ {
			if i > 0 {
				if err := sleepCtx(ctx, 80*time.Millisecond); err != nil {
					snap2.release()
					return ComposerResult{}, err
				}
			}
			actual = axStringAttr(comp2.ref, "AXValue")
			if valueMatches(actual, text) {
				matched = true
			}
		}
		// Restore the user's clipboard through a background context so a
		// cancelled/timed-out op does not leave the prompt on it.
		rctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if hadPrev {
			_ = clipboardWrite(rctx, prevText)
		} else {
			_ = clipboardWrite(rctx, "")
		}
		cancel()
		snap2.release()
	}

	// Fresh snapshot for the send-button flag.
	send := false
	snap3, err := d.loadSnapshot(ctx)
	if err == nil && snap3 != nil {
		st := d.buildStatus(snap3)
		send = st.Send
		snap3.release()
	}
	if !matched {
		debugf("SetComposer mismatch after paste fallback (want=%d chars got=%d chars)",
			utf8.RuneCountInString(text), utf8.RuneCountInString(actual))
	}
	return ComposerResult{Matched: matched, Send: send}, nil
}

func (d *darwinDriver) Send(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	snap, err := d.loadSnapshot(ctx)
	if err != nil {
		return err
	}
	if snap == nil {
		return errors.New("Gemini 窗口未找到")
	}
	defer snap.release()
	el := snap.findClickableNamed(sendNames)
	if el == nil {
		logAXSummary(snap, "send button missing")
		return errors.New("未找到可用的“发送”按钮")
	}
	if _, aerr := activateNode(el, snap.pid); aerr != nil {
		return fmt.Errorf("点击“发送”失败: %w", aerr)
	}
	return nil
}

func (d *darwinDriver) Stop(ctx context.Context) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	snap, err := d.loadSnapshot(ctx)
	if err != nil {
		return false, err
	}
	if snap == nil {
		return false, errors.New("Gemini 窗口未找到")
	}
	defer snap.release()
	el := snap.findClickableNamed(stopNames)
	if el == nil {
		debugf("Stop: no stop button visible")
		return false, nil
	}
	if _, aerr := activateNode(el, snap.pid); aerr != nil {
		debugf("Stop click failed: %v", aerr)
		return false, nil
	}
	return true, nil
}

func (d *darwinDriver) CopyLatest(ctx context.Context) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	snap, err := d.loadSnapshot(ctx)
	if err != nil {
		return 0, err
	}
	if snap == nil {
		return 0, errors.New("Gemini 窗口未找到")
	}
	defer snap.release()
	copies := snap.collectEnabledButtonsNamed(copyNames)
	if len(copies) == 0 {
		debugf("CopyLatest: no enabled copy buttons")
		return 0, nil
	}
	last := copies[len(copies)-1]
	if _, aerr := activateNode(last, snap.pid); aerr != nil {
		debugf("CopyLatest click failed: %v", aerr)
		return len(copies), nil
	}
	debugf("CopyLatest invoked copy button %d/%d", len(copies), len(copies))
	return len(copies), nil
}

// FallbackReplyText mirrors the Windows sidecar's geometric sweep: collect
// visible static-text lines in the main answer column between the user prompt
// and the composer.
func (d *darwinDriver) FallbackReplyText(ctx context.Context) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	snap, err := d.loadSnapshot(ctx)
	if err != nil {
		return "", err
	}
	if snap == nil {
		return "", errors.New("Gemini 窗口未找到")
	}
	defer snap.release()

	winLeft := 0.0
	winRight := 1920.0
	winTop := 0.0
	winBottom := 1200.0
	if snap.hasWinBounds {
		winLeft = snap.winPos.X
		winTop = snap.winPos.Y
		winRight = winLeft + snap.winSize.Width
		winBottom = winTop + snap.winSize.Height
	} else {
		debugf("FallbackReplyText: window has no bounds; using defaults")
	}
	mainLeft := winLeft + (winRight-winLeft)*0.30
	composerTop := winTop + (winBottom-winTop)*0.80
	promptBottom := winTop

	snap.tree.forEach(func(n *axNode) bool {
		if roleIsEdit(n.role) && n.hasBounds {
			if n.pos.Y > winTop && n.pos.Y < composerTop {
				composerTop = n.pos.Y
			}
		}
		if n.role == "AXStaticText" && n.hasBounds && n.size.Width > 0 {
			nm := n.textValue()
			for _, prefix := range userPromptPrefixes {
				if strings.HasPrefix(nm, prefix) {
					if bottom := n.pos.Y + n.size.Height; bottom > promptBottom {
						promptBottom = bottom
					}
				}
			}
		}
		return true
	})

	var lines []string
	snap.tree.forEach(func(n *axNode) bool {
		if n.role != "AXStaticText" || !n.hasBounds {
			return true
		}
		x, y, w, h, ok := n.lineBounds()
		if !ok || w <= 0 || h <= 0 {
			return true
		}
		if x < mainLeft || y < promptBottom-2 || y >= composerTop-6 {
			return true
		}
		nm := n.textValue()
		if nm == "" || isKnownActionLabel(n) {
			return true
		}
		for _, p := range placeholderTexts {
			if strings.EqualFold(nm, p) {
				return true
			}
		}
		for _, p := range modelSpeakerNames {
			if strings.EqualFold(nm, p) {
				return true
			}
		}
		for _, hint := range footerHints {
			if strings.Contains(nm, hint) {
				return true
			}
		}
		for _, prefix := range userPromptPrefixes {
			if strings.HasPrefix(nm, prefix) {
				return true
			}
		}
		if len(lines) > 0 && lines[len(lines)-1] == nm {
			return true
		}
		lines = append(lines, nm)
		return true
	})
	text := strings.Join(lines, "\n")
	debugf("FallbackReplyText collected %d lines (%d chars)", len(lines), utf8.RuneCountInString(text))
	return text, nil
}

func (d *darwinDriver) ClipboardGet(ctx context.Context) (string, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	text, err := clipboardRead(ctx)
	if err != nil {
		return "", false, err
	}
	return text, text != "", nil
}

func (d *darwinDriver) ClipboardSet(ctx context.Context, text string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return clipboardWrite(ctx, text)
}

func (d *darwinDriver) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	debugf("macOS driver Close")
	return nil
}
