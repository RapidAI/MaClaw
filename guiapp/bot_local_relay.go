package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
	"github.com/RapidAI/CodeClaw/guiapp/wruntime"
	"github.com/gorilla/websocket"
)

// The local relay lets the person's cloud bots reach this computer: files in
// folders allowed in MBot管理 → 设置 → 本地访问, and hosts on this computer's
// network. This file keeps the outbound link to Hub, stores the policy on
// this computer, and shows the questions. corelib/localrelay does the rest.

const (
	localRelayPromptEvent   = "bot-local-access-prompt"
	localRelayPromptDone    = "bot-local-access-prompt-done"
	localRelayTransferEvent = "desktop-bot-local-transfer"
	localRelayLinkEvent     = "bot-local-access-link"
)

// BotLocalAccessState is what the settings tab shows.
type BotLocalAccessState struct {
	Settings  localrelay.Settings `json:"settings"`
	Connected bool                `json:"connected"`
	Home      string              `json:"home"`
	LinkError string              `json:"link_error,omitempty"`
}

type localRelayRuntime struct {
	mu        sync.Mutex
	started   bool
	connected bool
	linkError string
	agent     *localrelay.Agent
	pending   map[string]localRelayPending
	cancel    context.CancelFunc
}

type localRelayPending struct {
	prompt localrelay.Prompt
	answer chan localrelay.Answer
}

var localRelayState localRelayRuntime

// localRelaySettingsMu guards the settings file and its parsed cache.
var localRelaySettingsMu sync.Mutex

// localRelaySettingsCache is the last policy whose path, size, and
// modification time still match. The relay loop reads this every tick.
// Callers receive a copy, so an approval can append without growing the cache.
var localRelaySettingsCache struct {
	valid   bool
	missing bool
	path    string
	modTime time.Time
	size    int64
	value   localrelay.Settings
}

func localRelaySettingsPath() string {
	return filepath.Join(maclawpath.DataDir(), "bot_local_access.json")
}

func localRelayHome() string {
	home, _ := os.UserHomeDir()
	return home
}

// loadLocalRelaySettings reads the policy; a missing file is the default.
func loadLocalRelaySettings() localrelay.Settings {
	localRelaySettingsMu.Lock()
	defer localRelaySettingsMu.Unlock()
	return loadLocalRelaySettingsLocked()
}

func loadLocalRelaySettingsLocked() localrelay.Settings {
	p := localRelaySettingsPath()
	info, statErr := os.Stat(p)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			if localRelaySettingsCache.valid && localRelaySettingsCache.missing && localRelaySettingsCache.path == p {
				return cloneLocalRelaySettings(localRelaySettingsCache.value)
			}
			s := localrelay.DefaultSettings(localRelayHome()).Normalize()
			localRelaySettingsCache.valid = true
			localRelaySettingsCache.missing = true
			localRelaySettingsCache.path = p
			localRelaySettingsCache.modTime = time.Time{}
			localRelaySettingsCache.size = 0
			localRelaySettingsCache.value = cloneLocalRelaySettings(s)
			return cloneLocalRelaySettings(s)
		}
		return localrelay.DefaultSettings(localRelayHome()).Normalize()
	}
	if localRelaySettingsCache.valid && !localRelaySettingsCache.missing && localRelaySettingsCache.path == p &&
		localRelaySettingsCache.size == info.Size() && localRelaySettingsCache.modTime.Equal(info.ModTime()) {
		return cloneLocalRelaySettings(localRelaySettingsCache.value)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		localRelaySettingsCache.valid = false
		return localrelay.DefaultSettings(localRelayHome()).Normalize()
	}
	var s localrelay.Settings
	if json.Unmarshal(raw, &s) != nil {
		// A damaged file falls back to the safe default, never to "all on".
		s = localrelay.DefaultSettings(localRelayHome()).Normalize()
	} else {
		s = s.Normalize()
	}
	if again, againErr := os.Stat(p); againErr == nil && again.Size() == info.Size() && again.ModTime().Equal(info.ModTime()) {
		localRelaySettingsCache.valid = true
		localRelaySettingsCache.missing = false
		localRelaySettingsCache.path = p
		localRelaySettingsCache.modTime = again.ModTime()
		localRelaySettingsCache.size = again.Size()
		localRelaySettingsCache.value = cloneLocalRelaySettings(s)
	} else {
		localRelaySettingsCache.valid = false
	}
	return cloneLocalRelaySettings(s)
}

func cloneLocalRelaySettings(s localrelay.Settings) localrelay.Settings {
	out := s
	if s.Roots != nil {
		out.Roots = append([]localrelay.Root(nil), s.Roots...)
	}
	if s.NetAllow != nil {
		out.NetAllow = append([]string(nil), s.NetAllow...)
	}
	if s.Approved != nil {
		out.Approved = append([]string(nil), s.Approved...)
	}
	if s.Callers != nil {
		out.Callers = make(map[string]localrelay.CallerAccess, len(s.Callers))
		for key, access := range s.Callers {
			out.Callers[key] = access
		}
	}
	return out
}

func saveLocalRelaySettingsLocked(s localrelay.Settings) error {
	s = s.Normalize()
	// The legacy permission field is the MBot caller's answer. Keeping
	// both in sync lets an older GUI read the same decision. "denied"
	// has no legacy spelling, and the old GUI asks rather than refuses.
	switch s.FileAccess(string(localrelay.CallerMBot)) {
	case localrelay.AccessModeFull:
		s.Permission = localrelay.PermissionFull
	default:
		s.Permission = localrelay.PermissionAsk
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	p := localRelaySettingsPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		return err
	}
	if info, err := os.Stat(p); err == nil {
		localRelaySettingsCache.valid = true
		localRelaySettingsCache.missing = false
		localRelaySettingsCache.path = p
		localRelaySettingsCache.modTime = info.ModTime()
		localRelaySettingsCache.size = info.Size()
		localRelaySettingsCache.value = cloneLocalRelaySettings(s)
	} else {
		localRelaySettingsCache.valid = false
	}
	return nil
}

// applyLegacyPermission folds the legacy permission field into the MBot
// caller's bucket.
//
// The dialog on the local-access page changes that field, and that choice
// IS the MBot caller's answer. The bucket has to follow it, otherwise an
// older "full" in the bucket would win and the person could never go back
// to asking.
func applyLegacyPermission(s localrelay.Settings) localrelay.Settings {
	perm := strings.TrimSpace(s.Permission)
	if perm == "" {
		return s
	}
	mode := localrelay.AccessModeAsk
	if strings.EqualFold(perm, localrelay.PermissionFull) {
		mode = localrelay.AccessModeFull
	}
	if s.Callers == nil {
		s.Callers = map[string]localrelay.CallerAccess{}
	}
	s.Callers[string(localrelay.CallerMBot)] = localrelay.CallerAccess{Files: mode, Network: mode}
	return s
}

// foldLegacyPermissionForSave folds the legacy Permission field a settings
// dialog sends into the MBot caller's bucket, without widening a caller the
// person turned off.
//
// The legacy field only knows ask and full, so a policy whose MBot bucket is
// denied is stored with permission "ask". A dialog that loads that policy
// and saves it back (changing roots, the size limit or nothing at all) sends
// "ask"; applying that blindly would silently turn denied into ask. The
// legacy answer is therefore only applied when it differs from the stored
// legacy answer. A real change still wins: full -> ask keeps working.
func foldLegacyPermissionForSave(cur, in localrelay.Settings) localrelay.Settings {
	perm := strings.TrimSpace(in.Permission)
	if perm == "" {
		return in
	}
	curPerm := strings.TrimSpace(cur.Permission)
	if curPerm == "" {
		curPerm = localrelay.PermissionAsk
	}
	if strings.EqualFold(perm, curPerm) &&
		cur.FileAccess(string(localrelay.CallerMBot)) == localrelay.AccessModeDenied {
		out := in
		out.Callers = make(map[string]localrelay.CallerAccess, len(in.Callers)+1)
		for k, v := range in.Callers {
			out.Callers[k] = v
		}
		out.Callers[string(localrelay.CallerMBot)] = localrelay.CallerAccess{
			Files:   cur.FileAccess(string(localrelay.CallerMBot)),
			Network: cur.NetworkAccess(string(localrelay.CallerMBot)),
		}
		out.Permission = cur.Permission
		return out
	}
	return applyLegacyPermission(in)
}

// rememberLocalRelayApproval stores one "always allow" answer.
//
// The answer also lands in the shared whitelist: the person said this
// folder or this host may be used, and the whitelist is what every
// caller on this computer reads. The per-agent key stays for the
// answers the whitelist cannot carry.
func rememberLocalRelayApproval(key string, whitelist localrelay.WhitelistEntry) error {
	localRelaySettingsMu.Lock()
	defer localRelaySettingsMu.Unlock()
	s := loadLocalRelaySettingsLocked()
	s.Approved = append(s.Approved, key)
	if p := strings.TrimSpace(whitelist.Path); p != "" {
		found := false
		for i := range s.Roots {
			if strings.EqualFold(strings.TrimSpace(s.Roots[i].Path), p) {
				found = true
				// A folder that was allowed read-only (Downloads, Desktop and
				// Documents start that way) becomes writable when the person
				// answers "always allow" to a write. The whitelist is shared,
				// so the write has to land on the root for the next caller too;
				// keeping only the per-bot Approved key left every other bot
				// asking again.
				if whitelist.Write {
					s.Roots[i].Write = true
				}
				break
			}
		}
		if !found {
			s.Roots = append(s.Roots, localrelay.Root{Path: p, Write: whitelist.Write})
		}
	}
	if h := strings.TrimSpace(whitelist.Host); h != "" && !localRelayHostListed(s.NetAllow, h) {
		s.NetAllow = append(s.NetAllow, h)
	}
	return saveLocalRelaySettingsLocked(s)
}

// localRelayRootListed reports whether a folder is already allowed.
func localRelayRootListed(roots []localrelay.Root, path string) bool {
	for _, r := range roots {
		if strings.EqualFold(strings.TrimSpace(r.Path), path) {
			return true
		}
	}
	return false
}

// localRelayHostListed reports whether a host:port is already allowed.
func localRelayHostListed(list []string, host string) bool {
	for _, v := range list {
		if strings.EqualFold(strings.TrimSpace(v), host) {
			return true
		}
	}
	return false
}

// startLocalRelay keeps the link to Hub up for the life of the app.
func (a *App) startLocalRelay() {
	localRelayState.mu.Lock()
	if localRelayState.started {
		localRelayState.mu.Unlock()
		return
	}
	localRelayState.started = true
	// A transfer that was still running when the app stopped is over: nobody
	// is moving those bytes any more.
	closeStaleBotRelayTransfers()
	ctx, cancel := context.WithCancel(context.Background())
	localRelayState.cancel = cancel
	localRelayState.agent = &localrelay.Agent{
		Home:     localRelayHome(),
		Load:     loadLocalRelaySettings,
		Remember: rememberLocalRelayApproval,
		Ask:      a.askLocalRelay,
		Notify: func(ev localrelay.TransferEvent) {
			// The log is written before the event leaves: the panel reads the
			// log when it hears about a transfer, so the record has to be there.
			recordBotRelayTransfer(ev)
			a.emitEvent(localRelayTransferEvent, ev)
		},
		// Cloud files reach this computer from Hub's file store over HTTP.
		Fetch:       a.botFileFetcher(),
		RefreshLink: a.botFileRefresh,
		MCP:         a.localRelayMCP,
		// A cloud bot's acp_agent (transport localrelay) drives the local
		// ACP host on this computer; the host token never leaves it.
		ACP: a.localRelayACP,
		// lan_copy pins the first SSH host key of each host on this computer
		// and refuses a changed key.
		HostKey: rememberLocalRelayHostKey,
	}
	agent := localRelayState.agent
	localRelayState.mu.Unlock()
	go a.localRelayLoop(ctx, agent)
}

func (a *App) stopLocalRelay() {
	localRelayState.mu.Lock()
	cancel := localRelayState.cancel
	localRelayState.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func setLocalRelayLink(a *App, connected bool, errText string) {
	localRelayState.mu.Lock()
	changed := localRelayState.connected != connected || localRelayState.linkError != errText
	localRelayState.connected, localRelayState.linkError = connected, errText
	localRelayState.mu.Unlock()
	if changed {
		a.emitEvent(localRelayLinkEvent, map[string]any{"connected": connected, "error": errText})
	}
}

type localRelayDialError struct {
	status       int
	err          error
	unconfigured bool
}

func (e *localRelayDialError) Error() string {
	if e.status != 0 {
		return fmt.Sprintf("Hub answered HTTP %d", e.status)
	}
	return e.err.Error()
}

// localRelayWake lets a settings change reconnect without waiting out the
// idle sleep. One buffered signal is enough; a live link is not dropped.
var localRelayWake = make(chan struct{}, 1)

func nudgeLocalRelay() {
	select {
	case localRelayWake <- struct{}{}:
	default:
	}
}

// localRelayWanted keeps the outbound link up when the person allows files
// or network, or when the MCP service is on. The bot's task calls ride this
// link, so MCP does not require the file/network switches or an open port.
func (a *App) localRelayWanted() bool {
	s := loadLocalRelaySettings()
	if s.FilesEnabled || s.NetworkEnabled {
		return true
	}
	return mcpHostEnabledForRelay(a)
}

func (a *App) localRelayLoop(ctx context.Context, agent *localrelay.Agent) {
	failures := 0
	for ctx.Err() == nil {
		if !a.localRelayWanted() {
			setLocalRelayLink(a, false, "")
			if sleepRelay(ctx, 30*time.Second) != nil {
				return
			}
			continue
		}
		started := time.Now()
		err := a.localRelayOnce(ctx, agent)
		setLocalRelayLink(a, false, errText(err))
		if ctx.Err() != nil {
			return
		}
		var wait time.Duration
		wait, failures = localRelayRetryWait(err, failures, started)
		if sleepRelay(ctx, wait) != nil {
			return
		}
	}
}

// localRelayRetryWait is the pause before the next dial, and the failure
// count to keep. A missing Hub address sits at the same 32s cap a run of
// dial failures already reaches, and the count starts over so a later
// outage still begins at 2s. An older Hub and an auth refusal keep their
// own pauses.
func localRelayRetryWait(err error, failures int, started time.Time) (time.Duration, int) {
	var de *localRelayDialError
	switch {
	case errors.As(err, &de) && de.unconfigured:
		return 32 * time.Second, 0
	case errors.As(err, &de) && (de.status == http.StatusNotFound || de.status == http.StatusMethodNotAllowed):
		return 10 * time.Minute, failures
	case errors.As(err, &de) && (de.status == http.StatusUnauthorized || de.status == http.StatusForbidden):
		return 2 * time.Minute, failures
	default:
		if time.Since(started) > time.Minute {
			failures = 0
		}
		failures++
		return time.Duration(1<<min(failures, 5)) * time.Second, failures
	}
}

func sleepRelay(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-localRelayWake:
		return nil
	case <-t.C:
		return nil
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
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

func (a *App) localRelayOnce(ctx context.Context, agent *localrelay.Agent) error {
	hubURL, token, err := a.getHubCredentials()
	if err != nil {
		return &localRelayDialError{err: err, unconfigured: desktopBotSchedulesUseLocal(err)}
	}
	wsURL := hubURL
	switch {
	case strings.HasPrefix(wsURL, "https://"):
		wsURL = "wss://" + strings.TrimPrefix(wsURL, "https://")
	case strings.HasPrefix(wsURL, "http://"):
		wsURL = "ws://" + strings.TrimPrefix(wsURL, "http://")
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	if cfg, loadErr := a.LoadConfig(); loadErr == nil {
		if machineID := strings.TrimSpace(groupDiscussionAgentID(cfg)); machineID != "" {
			header.Set("X-Machine-ID", machineID)
		}
	}
	dialer := websocket.Dialer{Proxy: http.ProxyFromEnvironment, HandshakeTimeout: 20 * time.Second, ReadBufferSize: 64 << 10, WriteBufferSize: 64 << 10}
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	ws, resp, err := dialer.DialContext(dctx, wsURL+localrelay.LinkPath, header)
	cancel()
	if err != nil {
		if resp != nil {
			return &localRelayDialError{status: resp.StatusCode, err: err}
		}
		return &localRelayDialError{err: err}
	}
	setLocalRelayLink(a, true, "")
	log.Printf("[local-relay] linked to %s", strings.TrimSpace(hubURL))
	err = agent.ServeGUI(ctx, localrelay.NewWSConn(ws))
	log.Printf("[local-relay] link ended: %v", err)
	return err
}

// askLocalRelay shows one question and waits for AnswerBotLocalAccessPrompt.
func (a *App) askLocalRelay(ctx context.Context, p localrelay.Prompt) localrelay.Answer {
	ch := make(chan localrelay.Answer, 1)
	localRelayState.mu.Lock()
	if localRelayState.pending == nil {
		localRelayState.pending = map[string]localRelayPending{}
	}
	localRelayState.pending[p.ID] = localRelayPending{prompt: p, answer: ch}
	localRelayState.mu.Unlock()
	defer func() {
		localRelayState.mu.Lock()
		delete(localRelayState.pending, p.ID)
		localRelayState.mu.Unlock()
		a.emitEvent(localRelayPromptDone, p.ID)
	}()
	a.emitEvent(localRelayPromptEvent, p)
	if FlashAndBeep != nil {
		FlashAndBeep()
	}
	// The bot asks to reach this computer and the person has to answer here.
	// The tray message says so; the alert sound says it from another room.
	a.notifyBotTakeoverSound()
	if ShowNotification != nil {
		who := strings.TrimSpace(p.BotName)
		if who == "" {
			who = "Bot"
		}
		title := "MaClaw：" + who + " 请求访问这台电脑"
		if localrelay.CallerOf(p.Caller) == localrelay.CallerCloudAgent {
			title = "MaClaw：云端 Agent「" + who + "」请求访问这台电脑"
		}
		ShowNotification(title, trayBalloonBody(localRelayPromptLine(p)), 2)
	}
	select {
	case ans := <-ch:
		return ans
	case <-ctx.Done():
		return localrelay.AnswerDeny
	}
}

func localRelayPromptLine(p localrelay.Prompt) string {
	switch p.Kind {
	case "acp":
		return "使用本机的本地 ACP（编程工具），请在 MaClaw 窗口里允许或拒绝。"
	case "network":
		return "连接 " + p.Target + "，请在 MaClaw 窗口里允许或拒绝。"
	case "write":
		return "保存文件到 " + p.Target + "，请在 MaClaw 窗口里允许或拒绝。"
	case "list":
		return "查看文件夹 " + p.Target + "，请在 MaClaw 窗口里允许或拒绝。"
	case "mcp":
		return "使用本机 MCP 服务 " + p.Target + "，请在 MaClaw 窗口里允许或拒绝。"
	}
	return "读取 " + p.Target + "，请在 MaClaw 窗口里允许或拒绝。"
}

// AnswerBotLocalAccessPrompt answers one question: deny, once, or always.
func (a *App) AnswerBotLocalAccessPrompt(id, answer string) error {
	localRelayState.mu.Lock()
	p, ok := localRelayState.pending[strings.TrimSpace(id)]
	localRelayState.mu.Unlock()
	if !ok {
		return fmt.Errorf("这个请求已经结束（超时或已回答）")
	}
	ans := localrelay.Answer(strings.TrimSpace(answer))
	switch ans {
	case localrelay.AnswerOnce, localrelay.AnswerAlways, localrelay.AnswerDeny:
	default:
		ans = localrelay.AnswerDeny
	}
	select {
	case p.answer <- ans:
	default:
	}
	return nil
}

// GetPendingBotLocalAccessPrompts lists questions still waiting, for a view
// that mounted after they were raised.
func (a *App) GetPendingBotLocalAccessPrompts() []localrelay.Prompt {
	localRelayState.mu.Lock()
	defer localRelayState.mu.Unlock()
	out := make([]localrelay.Prompt, 0, len(localRelayState.pending))
	for _, p := range localRelayState.pending {
		out = append(out, p.prompt)
	}
	return out
}

func localRelaySnapshot(s localrelay.Settings) *BotLocalAccessState {
	localRelayState.mu.Lock()
	defer localRelayState.mu.Unlock()
	return &BotLocalAccessState{Settings: s, Connected: localRelayState.connected, Home: localRelayHome(), LinkError: localRelayState.linkError}
}

// GetBotLocalAccess returns the policy and the link state for the settings tab.
func (a *App) GetBotLocalAccess() (*BotLocalAccessState, error) {
	return localRelaySnapshot(loadLocalRelaySettings()), nil
}

// SaveBotLocalAccess stores the policy on this computer. Relative folders
// are refused so a root cannot silently mean "wherever the app started".
func (a *App) SaveBotLocalAccess(in localrelay.Settings) (*BotLocalAccessState, error) {
	for _, r := range in.Roots {
		p := localrelay.ExpandHome(r.Path, localRelayHome())
		if strings.TrimSpace(p) != "" && !filepath.IsAbs(p) {
			return nil, fmt.Errorf("文件夹要写完整路径：%s", r.Path)
		}
	}
	for i := range in.Roots {
		in.Roots[i].Path = localrelay.ExpandHome(in.Roots[i].Path, localRelayHome())
	}
	localRelaySettingsMu.Lock()
	in = foldLegacyPermissionForSave(loadLocalRelaySettingsLocked(), in)
	err := saveLocalRelaySettingsLocked(in)
	s := loadLocalRelaySettingsLocked()
	localRelaySettingsMu.Unlock()
	if err != nil {
		return nil, err
	}
	// Questions from the MBot caller that the new settings already answer
	// are released: full allows them, denied refuses them. Questions from
	// another caller (the cloud agent) or for the other half of the access
	// keep waiting for the person.
	settleLocalRelayPromptsFor(s, localrelay.CallerMBot)
	a.startLocalRelay()
	nudgeLocalRelay()
	return localRelaySnapshot(s), nil
}

// settleLocalRelayPromptsFor releases the questions of one caller that the
// saved settings already answer: a question whose resource kind is now full
// gets "once" (approve re-reads the settings and lets it in), and one whose
// kind is now denied gets "deny" so it leaves the screen. A question from
// another caller is never answered here: switching the MBot to full access
// must not silently approve a pending cloud agent question. The lock is not
// held across the send: the waiter locks it again while finishing.
func settleLocalRelayPromptsFor(s localrelay.Settings, caller localrelay.Caller) {
	localRelayState.mu.Lock()
	var allow, deny []chan localrelay.Answer
	for _, p := range localRelayState.pending {
		if localrelay.CallerOf(p.prompt.Caller) != caller {
			continue
		}
		mode := s.FileAccess(string(caller))
		if p.prompt.Kind == "network" {
			mode = s.NetworkAccess(string(caller))
		}
		switch mode {
		case localrelay.AccessModeFull:
			allow = append(allow, p.answer)
		case localrelay.AccessModeDenied:
			deny = append(deny, p.answer)
		}
	}
	localRelayState.mu.Unlock()
	for _, ch := range allow {
		select {
		case ch <- localrelay.AnswerOnce:
		default:
		}
	}
	for _, ch := range deny {
		select {
		case ch <- localrelay.AnswerDeny:
		default:
		}
	}
}

// PickBotLocalAccessFolder opens the folder chooser for a new allowed root.
func (a *App) PickBotLocalAccessFolder() (string, error) {
	if a == nil || a.ctx == nil {
		return "", fmt.Errorf("window is not ready")
	}
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{Title: "选择允许 MBot 访问的文件夹", DefaultDirectory: localRelayHome()})
}
