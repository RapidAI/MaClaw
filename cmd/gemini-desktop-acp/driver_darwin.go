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

type darwinDriver struct {
	cfg Config
	mu  sync.Mutex

	pidCache   []int
	pidCacheAt time.Time
}

// geminiPIDs caches the ps scan briefly so polling status does not spawn a
// process several times per second.
func (d *darwinDriver) geminiPIDs() []int {
	if !d.pidCacheAt.IsZero() && time.Since(d.pidCacheAt) < 1500*time.Millisecond {
		return d.pidCache
	}
	pids := candidateGeminiPIDs(d.cfg)
	d.pidCache, d.pidCacheAt = pids, time.Now()
	return pids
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
}

// candidateGeminiPIDs returns PIDs that look like the Gemini for macOS desktop
// app's main process. Electron helper processes are skipped.
func candidateGeminiPIDs(cfg Config) []int {
	if raw := strings.TrimSpace(os.Getenv("GEMINI_DESKTOP_PID")); raw != "" {
		if pid, err := strconv.Atoi(raw); err == nil && pid > 0 {
			return []int{pid}
		}
	}
	out, err := exec.Command("/bin/ps", "-axww", "-o", "pid=,comm=").Output()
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
			strings.Contains(lower, "gemini.app") ||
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
	pids := d.geminiPIDs()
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
				// Prefer the main chat window over smaller utility/settings
				// windows when both titles look like Gemini.
				sizeBonus := 0
				if sz, ok := axSizeAttr(w, "AXSize"); ok && sz.Width > 0 && sz.Height > 0 {
					sizeBonus = int(sz.Width*sz.Height) / 200000
					if sizeBonus > 8 {
						sizeBonus = 8
					}
				}
				score += sizeBonus
				debugf("gemini pid=%d window role=%s subrole=%q title=%q minimized=%v sizeBonus=%d score=%d", pid, role, subrole, title, minimized, sizeBonus, score)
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
	tree, stats := axReadTree(bestWin, 40, 4000)
	if tree == nil {
		cfRelease(bestWin)
		return nil, nil
	}
	snap := &darwinSnapshot{
		pid:    bestPid,
		tree:   tree,
		stats:  stats,
		doc:    tree.title,
		iconic: tree.minimized,
	}
	if x, y, w, h, ok := tree.bounds(); ok {
		snap.winPos = axCGPoint{X: x, Y: y}
		snap.winSize = axCGSize{Width: w, Height: h}
		snap.hasWinBounds = true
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
		if x, y, w, h, ok := n.bounds(); ok {
			bounds = fmt.Sprintf(" (%.0f,%.0f %.0fx%.0f)", x, y, w, h)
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
		val := truncateForLog(n.value, 80)
		title := truncateForLog(n.title, 80)
		desc := truncateForLog(n.desc, 80)
		if n.role == "AXStaticText" || roleIsEdit(n.role) || n.role == "AXHeading" {
			// Never dump prompt/reply text into logs; lengths are enough to
			// tell whether the control is populated.
			val = fmt.Sprintf("<text:%d>", utf8.RuneCountInString(n.value))
			title = fmt.Sprintf("<text:%d>", utf8.RuneCountInString(n.title))
			desc = fmt.Sprintf("<text:%d>", utf8.RuneCountInString(n.desc))
		}
		dlogf("AX %s%s sub=%q title=%q desc=%q help=%q val=%q id=%q%s%s",
			indent, n.role, n.subrole,
			title, desc, truncateForLog(n.help, 40),
			val, truncateForLog(n.identifier, 40), bounds, state)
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
		if _, _, w, h, ok := n.bounds(); ok {
			score += w * h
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
		debugf("composer candidate role=%s label=%q score=%.0f", n.role, truncateForLog(n.label(), 60), score)
		if best == nil || score > bestScore {
			best = n
			bestScore = score
		}
		return true
	})
	return best
}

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

func (s *darwinSnapshot) collectEnabledButtons() []*axNode {
	var exact, loose []*axNode
	s.tree.forEach(func(n *axNode) bool {
		if n.role != "AXButton" || !n.enabledOrUnset() {
			return true
		}
		if nodeMatchesCopyExact(n) {
			exact = append(exact, n)
		} else if nodeMatchesCopyLoose(n) {
			loose = append(loose, n)
		}
		return true
	})
	// Prefer the message action button; only fall back to prefix matches when
	// the app's label is not exactly "复制"/"Copy".
	if len(exact) > 0 {
		return exact
	}
	return loose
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
		if !modelMenuRoles[n.role] || !n.enabledOrUnset() {
			return true
		}
		if n.nameContains(modeSelectorHints) || isKnownActionLabel(n) {
			return true
		}
		out = append(out, n)
		return true
	})
	return out
}

// nodeMatchesCopyExact matches the exact labels used by the Gemini app.
// nodeMatchesCopyLoose additionally accepts a prefix on the localized copy
// labels in case macOS appends a shortcut or a "response"/"code" qualifier.
func nodeMatchesCopyExact(n *axNode) bool {
	return n.nameIn(copyNames)
}

func nodeMatchesCopyLoose(n *axNode) bool {
	if nodeMatchesCopyExact(n) {
		return true
	}
	for _, candidate := range n.candidateNames() {
		lower := strings.ToLower(strings.TrimSpace(candidate))
		if strings.HasPrefix(lower, "copy") || strings.HasPrefix(lower, "复制") {
			return true
		}
	}
	return false
}

// itemDisplayName resolves the visible name of a menu row/item. Some AXRow
// entries carry no label themselves and only expose their text as an
// AXStaticText child.
func itemDisplayName(n *axNode) string {
	if n == nil {
		return ""
	}
	if name := n.label(); name != "" {
		return name
	}
	var found string
	n.forEach(func(c *axNode) bool {
		if c == n {
			return true
		}
		if (c.role == "AXStaticText" || c.role == "AXHeading") && len(found) == 0 {
			found = strings.TrimSpace(c.textValue())
			if found != "" {
				return false
			}
		}
		return true
	})
	return found
}

// displayNames returns the node's own candidate names plus descendant text
// (used for folder menu path matching).
func (n *axNode) displayNames() []string {
	names := n.candidateNames()
	n.forEach(func(c *axNode) bool {
		if c == n {
			return true
		}
		if (c.role == "AXStaticText" || c.role == "AXHeading") && len(names) < 12 {
			if t := strings.TrimSpace(c.textValue()); t != "" {
				names = append(names, t)
			}
		}
		return true
	})
	return names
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
// folder" action is visible. AXMenuItem entries are safe to collect any time;
// AXRow/AXCell entries are only collected when the menu is known to be open
// (includeRows) and never from an outline/table (sidebar history).
func (s *darwinSnapshot) scanFolderMenu(includeRows bool) ([]*axNode, bool) {
	var items []*axNode
	hasAdd := false
	seen := map[string]bool{}
	s.tree.forEach(func(n *axNode) bool {
		if n.nameIn(addFolderNames) {
			hasAdd = true
			return true
		}
		if !n.enabledOrUnset() {
			return true
		}
		if n.role != "AXMenuItem" {
			if !includeRows || !folderItemRoles[n.role] {
				return true
			}
			if n.hasAncestorRole("AXOutline", "AXTable") {
				return true
			}
		}
		name := itemDisplayName(n)
		if name == "" {
			name = n.label()
		}
		if stringInList(name, addFolderNames) {
			hasAdd = true
			return true
		}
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

// folderChipFor resolves the attached-folder name next to the remove-folder
// control. It prefers a sibling element (the chip label can be static text on
// macOS) and falls back to the preceding button name.
func folderChipFor(remove *axNode, buttonNames []string) string {
	if remove != nil && remove.parent != nil {
		sibs := remove.parent.children
		idx := -1
		for i, c := range sibs {
			if c == remove {
				idx = i
				break
			}
		}
		if idx >= 0 {
			pick := func(c *axNode) string {
				name := itemDisplayName(c)
				if strings.TrimSpace(name) == "" {
					name = c.textValue()
				}
				name = strings.TrimSpace(name)
				if name == "" || isKnownActionLabel(c) {
					return ""
				}
				return name
			}
			for i := idx - 1; i >= 0; i-- {
				if name := pick(sibs[i]); name != "" {
					return name
				}
			}
			for i := idx + 1; i < len(sibs); i++ {
				if name := pick(sibs[i]); name != "" {
					return name
				}
			}
		}
	}
	for i, nm := range buttonNames {
		if i == 0 {
			continue
		}
		prev := strings.TrimSpace(buttonNames[i-1])
		if prev == "" {
			continue
		}
		// Never report another toolbar control ("文件夹", "发送", ...) as the
		// attached folder chip.
		if stringInList(prev, folderButtonNames) || stringInList(prev, removeFolderNames) ||
			stringInList(prev, addFolderNames) || stringInList(prev, sendNames) ||
			stringInList(prev, stopNames) || stringInList(prev, copyNames) ||
			stringInList(prev, newChatNames) || stringInList(prev, chatModeNames) ||
			stringInList(prev, taskModeNames) {
			continue
		}
		for _, want := range removeFolderNames {
			if strings.EqualFold(strings.TrimSpace(nm), strings.TrimSpace(want)) {
				return prev
			}
		}
	}
	return ""
}

func (d *darwinDriver) buildStatus(s *darwinSnapshot) UIStatus {
	st := UIStatus{Found: true, PID: s.pid, Doc: s.doc, Iconic: s.iconic}
	if composer := s.findComposer(); composer != nil {
		st.HasComposer = true
		st.ComposerName = composer.label()
		st.ComposerValue = composer.value
	}
	var chatBtn, taskBtn, removeNode *axNode
	var buttonNames []string
	removeFolder := false
	modelLabel := ""
	hasNewChat := false
	copyCount := 0
	copyFallback := 0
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
		case nodeMatchesCopyLoose(n):
			if n.role == "AXButton" && n.enabledOrUnset() {
				if nodeMatchesCopyExact(n) {
					copyCount++
				} else {
					copyFallback++
				}
			}
		case n.nameIn(removeFolderNames):
			removeFolder = true
			if removeNode == nil {
				removeNode = n
			}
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

	if copyCount == 0 {
		copyCount = copyFallback
	}
	st.Busy = stop
	st.Send = send
	st.CopyCount = copyCount
	st.FolderAttached = removeFolder
	if removeFolder {
		st.FolderChip = folderChipFor(removeNode, buttonNames)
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
	if app != 0 {
		defer cfRelease(app)
		if code := axSetBoolAttr(app, "AXFrontmost", true); code == 0 {
			// AXFrontmost can report success without changing the frontmost
			// app (macOS cooperative activation). Confirm and fall back to
			// NSRunningApplication when the query disagrees.
			if cur := frontmostAppPID(); cur == 0 || cur == pid {
				return nil
			}
			if activateAppNative(pid) {
				debugf("activate app pid=%d via NSRunningApplication after AXFrontmost mismatch", pid)
				return nil
			}
			return nil
		} else if activateAppNative(pid) {
			debugf("activate app pid=%d via NSRunningApplication (AXFrontmost AXError=%d)", pid, code)
			return nil
		} else {
			return fmt.Errorf("激活 Gemini 窗口失败: AXFrontmost AXError=%d", code)
		}
	}
	if activateAppNative(pid) {
		debugf("activate app pid=%d via NSRunningApplication", pid)
		return nil
	}
	return errors.New("无法创建 AX 应用对象")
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
	if x0, y0, w, h, ok := n.bounds(); ok && w > 0 && h > 0 {
		// CGEvent clicks hit whatever window is topmost at the point, so make
		// sure the target app is frontmost before using the click fallback.
		if cur := frontmostAppPID(); cur != pid {
			if aerr := activateAppRef(pid); aerr == nil {
				time.Sleep(150 * time.Millisecond)
			}
		}
		x := x0 + w/2
		y := y0 + h/2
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
	if x, y, w, h, ok := n.bounds(); ok && w > 0 && h > 0 {
		return cgClick(x+w/2, y+h/2)
	}
	return errors.New("无法聚焦控件")
}

// ---------------- clipboard ----------------

func clipboardRead(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "/usr/bin/pbpaste").Output()
	if err != nil {
		return "", fmt.Errorf("pbpaste 失败: %w", err)
	}
	return string(out), nil
}

func clipboardWrite(ctx context.Context, text string) error {
	cmd := exec.CommandContext(ctx, "/usr/bin/pbcopy")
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
	if app := axUIElementCreateApplication(int32(snap.pid)); app != 0 {
		if hidden, ok := axBoolAttr(app, "AXHidden"); ok && hidden {
			if code := axSetBoolAttr(app, "AXHidden", false); code == 0 {
				debugf("RestoreNoActivate unhid the Gemini app")
			} else {
				debugf("RestoreNoActivate unhide failed: AXError=%d", code)
			}
		}
		cfRelease(app)
	}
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
	clicked := false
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
		if structural == mode && (on || clicked) {
			snap.release()
			debugf("SelectMode %s ready (on=%v clicked=%v structural=%s)", mode, on, clicked, structural)
			return nil
		}
		if !on {
			_, aerr := activateNode(btn, snap.pid)
			snap.release()
			if aerr != nil {
				return fmt.Errorf("切换模式失败: %w", aerr)
			}
			clicked = true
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
		menuOpen := false
		if btn != nil {
			label = btn.label()
			if btn.expandedSet {
				menuOpen = btn.expanded
			}
		}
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
	menuVisible := len(snap.modelMenuTargets()) > 0
	if btn != nil && ((btn.expandedSet && btn.expanded) || menuVisible) {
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
					break
				}
				continue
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
		fbtn := snap.findFolderButton()
		includeRows := fbtn != nil && fbtn.expandedSet && fbtn.expanded
		items, hasAdd := snap.scanFolderMenu(includeRows)
		if len(items) > 0 || hasAdd {
			names := make([]string, 0, len(items))
			for _, it := range items {
				names = append(names, itemDisplayName(it))
			}
			snap.release()
			debugf("folderMenu already open items=%v hasAdd=%v", names, hasAdd)
			return FolderMenu{Attached: false, Items: names, HasAdd: hasAdd}, nil
		}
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
			items2, hasAdd2 := s2.scanFolderMenu(true)
			if len(items2) > 0 || hasAdd2 {
				names := make([]string, 0, len(items2))
				for _, it := range items2 {
					names = append(names, itemDisplayName(it))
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
		fbtn := snap.findFolderButton()
		includeRows := fbtn != nil && fbtn.expandedSet && fbtn.expanded
		items, _ := snap.scanFolderMenu(includeRows)
		if len(items) == 0 {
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
			if snap.hasRemoveFolderNode() != nil {
				snap.release()
				return true, nil
			}
			items, _ = snap.scanFolderMenu(true)
			if len(items) == 0 {
				logAXSummary(snap, "folder menu items missing")
				snap.release()
				return false, nil
			}
		}
		found := false
		for _, it := range items {
			if !anyItemMatchesPath(it.displayNames(), path, home) {
				continue
			}
			display := itemDisplayName(it)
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
				names = append(names, itemDisplayName(it))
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

type axWindowInfo struct {
	role    string
	subrole string
	title   string
}

func appWindowsInfo(pid int) []axWindowInfo {
	app := axUIElementCreateApplication(int32(pid))
	if app == 0 {
		return nil
	}
	defer cfRelease(app)
	winsRef, errCode := axCopy(app, "AXWindows")
	if errCode != 0 || winsRef == 0 {
		return nil
	}
	defer cfRelease(winsRef)
	if cfGetTypeID(winsRef) != cfArrayGetTypeID() {
		return nil
	}
	count := cfArrayGetCount(winsRef)
	out := make([]axWindowInfo, 0, count)
	for i := int64(0); i < count; i++ {
		w := cfArrayGetValueAtIndex(winsRef, i)
		if w == 0 {
			continue
		}
		out = append(out, axWindowInfo{
			role:    axStringAttr(w, "AXRole"),
			subrole: axStringAttr(w, "AXSubrole"),
			title:   axStringAttr(w, "AXTitle"),
		})
	}
	return out
}

// axElementLooksModal reports whether the element or one of its near
// descendants is a sheet/dialog. macOS NSOpenPanel may be an AXSheet attached
// to the main window rather than a separate AXWindow.
func axElementLooksModal(el uintptr, depth int) bool {
	if el == 0 {
		return false
	}
	role := axStringAttr(el, "AXRole")
	sub := axStringAttr(el, "AXSubrole")
	if role == "AXSheet" || sub == "AXDialog" || sub == "AXSheet" || sub == "AXSystemDialog" {
		return true
	}
	if depth >= 5 {
		return false
	}
	childrenRef, errCode := axCopy(el, "AXChildren")
	if errCode != 0 || childrenRef == 0 {
		return false
	}
	defer cfRelease(childrenRef)
	if cfGetTypeID(childrenRef) != cfArrayGetTypeID() {
		return false
	}
	count := cfArrayGetCount(childrenRef)
	for i := int64(0); i < count; i++ {
		c := cfArrayGetValueAtIndex(childrenRef, i)
		if c != 0 && axElementLooksModal(c, depth+1) {
			return true
		}
	}
	return false
}

func hasModalInFocusedWindow(pid int) bool {
	app := axUIElementCreateApplication(int32(pid))
	if app == 0 {
		return false
	}
	defer cfRelease(app)
	win, errCode := axCopy(app, "AXFocusedWindow")
	if errCode != 0 || win == 0 {
		return false
	}
	defer cfRelease(win)
	return axElementLooksModal(win, 0)
}

func isModalWindowInfo(w axWindowInfo) bool {
	switch w.subrole {
	case "AXDialog", "AXSheet", "AXSystemDialog":
		return true
	}
	switch w.role {
	case "AXDialog", "AXSheet":
		return true
	}
	return false
}

// openPanelDetected reports whether the macOS open panel appears to be up: a
// new window, a dialog/sheet window in Gemini, or another process (the remote
// open-panel service) taking focus.
func openPanelDetected(pid, beforeWindowCount, beforeFrontPID int) (bool, string) {
	wins := appWindowsInfo(pid)
	if len(wins) > beforeWindowCount {
		return true, fmt.Sprintf("window count %d -> %d", beforeWindowCount, len(wins))
	}
	for _, w := range wins {
		if isModalWindowInfo(w) {
			return true, fmt.Sprintf("modal window role=%s subrole=%s title=%q", w.role, w.subrole, truncateForLog(w.title, 60))
		}
	}
	if hasModalInFocusedWindow(pid) {
		return true, "focused window contains AXSheet/AXDialog"
	}
	if front := frontmostAppPID(); front != 0 && front != pid && front != beforeFrontPID {
		for _, w := range appWindowsInfo(front) {
			if isModalWindowInfo(w) {
				return true, fmt.Sprintf("frontmost app %d modal window", front)
			}
		}
		return true, fmt.Sprintf("frontmost app changed to pid %d (not Gemini %d)", front, pid)
	}
	return false, ""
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
	pid := snap.pid
	snap.release()

	// Bring Gemini front BEFORE opening the folder popover: activating the app
	// after the popover is open can dismiss it, and keystrokes for the open
	// panel need Gemini (or the panel service) frontmost anyway.
	if aerr := activateAppRef(pid); aerr != nil {
		debugf("AddFolder activate app: %v", aerr)
	}
	if err := sleepCtx(ctx, 200*time.Millisecond); err != nil {
		return false, err
	}

	snap, err = d.loadSnapshot(ctx)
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
	beforeWindows := len(appWindowsInfo(pid))
	beforeFront := frontmostAppPID()
	if _, aerr := activateNode(addBtn, pid); aerr != nil {
		snap.release()
		return false, errors.New("无法点击“添加新文件夹”")
	}
	snap.release()
	debugf("AddFolder clicked add-folder button; waiting for the macOS open panel")

	panelUp := false
	for i := 0; i < 45; i++ {
		if err := sleepCtx(ctx, 200*time.Millisecond); err != nil {
			return false, err
		}
		if ok, why := openPanelDetected(pid, beforeWindows, beforeFront); ok {
			debugf("AddFolder open panel detected after %d polls: %s", i+1, why)
			panelUp = true
			break
		}
	}
	if !panelUp {
		for _, w := range appWindowsInfo(pid) {
			debugf("AddFolder window role=%s subrole=%s title=%q", w.role, w.subrole, truncateForLog(w.title, 60))
		}
		debugf("AddFolder: no open panel detected; aborting without sending keystrokes")
		return false, errors.New("未出现系统文件夹选择对话框")
	}
	// Only pull Gemini to the front when the panel did not take focus itself.
	if cur := frontmostAppPID(); cur == 0 || cur == pid {
		if aerr := activateAppRef(pid); aerr != nil {
			debugf("AddFolder activate app: %v", aerr)
		}
	}
	if err := sleepCtx(ctx, 350*time.Millisecond); err != nil {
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

func (d *darwinDriver) currentSendFlag(ctx context.Context) bool {
	snap, err := d.loadSnapshot(ctx)
	if err != nil || snap == nil {
		return false
	}
	defer snap.release()
	return d.buildStatus(snap).Send
}

func (d *darwinDriver) pasteIntoComposer(ctx context.Context, text string) (bool, string, error) {
	snap, err := d.loadSnapshot(ctx)
	if err != nil {
		return false, "", err
	}
	if snap == nil {
		return false, "", errors.New("Gemini 窗口未找到")
	}
	defer snap.release()
	composer := snap.findComposer()
	if composer == nil {
		logAXSummary(snap, "composer not found")
		return false, "", errors.New("未找到 Gemini 输入框")
	}
	if cur := frontmostAppPID(); cur == 0 || cur != snap.pid {
		if aerr := activateAppRef(snap.pid); aerr != nil {
			debugf("SetComposer activate app: %v", aerr)
		}
		if err := sleepCtx(ctx, 150*time.Millisecond); err != nil {
			return false, "", err
		}
	}
	if ferr := focusNode(composer); ferr != nil {
		debugf("SetComposer focus composer: %v", ferr)
	}
	if err := sleepCtx(ctx, 120*time.Millisecond); err != nil {
		return false, "", err
	}
	prevText, prevErr := clipboardRead(ctx)
	hadPrev := prevErr == nil && prevText != ""
	if werr := clipboardWrite(ctx, text); werr != nil {
		debugf("SetComposer clipboard write: %v", werr)
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if hadPrev {
			_ = clipboardWrite(rctx, prevText)
		} else {
			_ = clipboardWrite(rctx, "")
		}
	}()
	cgKey(keyCodeA, cgFlagMaskCommand)
	if err := sleepCtx(ctx, 80*time.Millisecond); err != nil {
		return false, "", err
	}
	cgKey(keyCodeV, cgFlagMaskCommand)
	debugf("SetComposer pasted prompt (chars=%d)", utf8.RuneCountInString(text))
	actual := ""
	matched := false
	for i := 0; i < 25 && !matched; i++ {
		if i > 0 {
			if err := sleepCtx(ctx, 80*time.Millisecond); err != nil {
				return false, actual, err
			}
		}
		actual = axStringAttr(composer.ref, "AXValue")
		if valueMatches(actual, text) {
			matched = true
		}
	}
	if !matched {
		// Focus/paste can re-render the composer node; confirm once on a fresh
		// snapshot before declaring the write failed.
		if fresh, ferr := d.loadSnapshot(ctx); ferr == nil && fresh != nil {
			if comp := fresh.findComposer(); comp != nil {
				actual = comp.value
				matched = valueMatches(actual, text)
			}
			fresh.release()
		}
	}
	return matched, actual, nil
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

	send := d.currentSendFlag(ctx)
	if !matched || !send {
		debugf("SetComposer AXValue matched=%v send=%v (want=%d chars got=%d chars); trying clipboard paste fallback",
			matched, send, utf8.RuneCountInString(text), utf8.RuneCountInString(actual))
		pm, pa, perr := d.pasteIntoComposer(ctx, text)
		if perr != nil {
			debugf("SetComposer paste fallback: %v", perr)
		} else {
			matched, actual = pm, pa
		}
		if cerr := ctx.Err(); cerr != nil {
			return ComposerResult{}, cerr
		}
		send = d.currentSendFlag(ctx)
	}
	if !matched {
		debugf("SetComposer mismatch (want=%d chars got=%d chars)", utf8.RuneCountInString(text), utf8.RuneCountInString(actual))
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
	copies := snap.collectEnabledButtons()
	if len(copies) == 0 {
		debugf("CopyLatest: no enabled copy buttons")
		logAXSummary(snap, "copy button missing")
		return 0, nil
	}
	target := copies[len(copies)-1]
	bestBottom := math.Inf(-1)
	for _, c := range copies {
		if _, y, _, h, ok := c.bounds(); ok && y+h > bestBottom {
			bestBottom = y + h
			target = c
		}
	}
	if _, aerr := activateNode(target, snap.pid); aerr != nil {
		debugf("CopyLatest click failed: %v", aerr)
		return len(copies), nil
	}
	debugf("CopyLatest invoked copy button %d/%d (bottom=%.0f)", len(copies), len(copies), bestBottom)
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
		if roleIsEdit(n.role) {
			if _, y, w, h, ok := n.bounds(); ok && w > 0 && h > 0 && y > winTop && y < composerTop {
				composerTop = y
			}
		}
		if n.role == "AXStaticText" || n.role == "AXHeading" {
			_, y, w, h, ok := n.bounds()
			if !ok || w <= 0 {
				return true
			}
			nm := n.textValue()
			for _, prefix := range userPromptPrefixes {
				if strings.HasPrefix(nm, prefix) {
					if bottom := y + h; bottom > promptBottom {
						promptBottom = bottom
					}
				}
			}
		}
		return true
	})

	var lines []string
	snap.tree.forEach(func(n *axNode) bool {
		if n.role != "AXStaticText" && n.role != "AXHeading" {
			return true
		}
		x, y, w, h, ok := n.bounds()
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
