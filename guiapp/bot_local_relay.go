package guiapp

import (
	"context"
	"crypto/sha256"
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

	"github.com/RapidAI/CodeClaw/corelib/brand"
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
	Settings    localrelay.Settings        `json:"settings"`
	Connected   bool                       `json:"connected"`
	Home        string                     `json:"home"`
	LinkError   string                     `json:"link_error,omitempty"`
	Audit       []LocalRelayAuditEntry     `json:"audit,omitempty"`
	Credentials []LocalRelayCredentialView `json:"credentials,omitempty"`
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

// localRelaySettingsCache is the last policy whose path and content hash
// still match. The relay loop reads this every tick, so the file is read
// and hashed on every load; a same-size, same-mtime rewrite cannot hide a
// changed file. Callers receive a copy, so an approval can append without
// growing the cache.
var localRelaySettingsCache struct {
	valid   bool
	missing bool
	path    string
	sum     [32]byte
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
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			if localRelaySettingsCache.valid && localRelaySettingsCache.missing && localRelaySettingsCache.path == p {
				return cloneLocalRelaySettings(localRelaySettingsCache.value)
			}
			s := localrelay.DefaultSettings(localRelayHome()).Normalize()
			localRelaySettingsCache.valid = true
			localRelaySettingsCache.missing = true
			localRelaySettingsCache.path = p
			localRelaySettingsCache.sum = [32]byte{}
			localRelaySettingsCache.value = cloneLocalRelaySettings(s)
			return cloneLocalRelaySettings(s)
		}
		localRelaySettingsCache.valid = false
		return localrelay.DefaultSettings(localRelayHome()).Normalize()
	}
	sum := sha256.Sum256(raw)
	if localRelaySettingsCache.valid && !localRelaySettingsCache.missing && localRelaySettingsCache.path == p &&
		localRelaySettingsCache.sum == sum {
		return cloneLocalRelaySettings(localRelaySettingsCache.value)
	}
	var s localrelay.Settings
	if json.Unmarshal(raw, &s) != nil {
		// A damaged file falls back to the safe default, never to "all on".
		s = localrelay.DefaultSettings(localRelayHome()).Normalize()
	} else {
		s = s.Normalize()
	}
	localRelaySettingsCache.valid = true
	localRelaySettingsCache.missing = false
	localRelaySettingsCache.path = p
	localRelaySettingsCache.sum = sum
	localRelaySettingsCache.value = cloneLocalRelaySettings(s)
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
	if s.MCPAllow != nil {
		out.MCPAllow = append([]string(nil), s.MCPAllow...)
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
	if s.ACPTargets != nil {
		out.ACPTargets = append([]localrelay.ACPTarget(nil), s.ACPTargets...)
	}
	return out
}

// writeLocalRelayFileAtomic replaces p with data through a unique temp file
// in the same folder. A failed write or rename removes the temp file, so a
// secret-bearing file (saved SSH logins) is never left behind under a temp
// name, and two saves cannot clobber each other's temp file.
func writeLocalRelayFileAtomic(p string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(p)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		return err
	}
	cleanup = false
	return nil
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
	if err := writeLocalRelayFileAtomic(p, raw, 0o600); err != nil {
		return err
	}
	localRelaySettingsCache.valid = true
	localRelaySettingsCache.missing = false
	localRelaySettingsCache.path = p
	localRelaySettingsCache.sum = sha256.Sum256(raw)
	localRelaySettingsCache.value = cloneLocalRelaySettings(s)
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

// foldMCPAllowForSave keeps the shared MCP server list when a settings
// payload does not carry mcp_allow (an older dialog), and clears it when
// the person forgot every remembered "always allow" answer: the allowed
// servers are part of those answers.
func foldMCPAllowForSave(cur, in localrelay.Settings) localrelay.Settings {
	if in.MCPAllow != nil {
		return in
	}
	if len(in.Approved) == 0 {
		in.MCPAllow = nil
		return in
	}
	in.MCPAllow = cur.MCPAllow
	return in
}

// localRelayAccessMode normalizes one stored access mode.
func localRelayAccessMode(mode localrelay.AccessMode) localrelay.AccessMode {
	switch strings.ToLower(strings.TrimSpace(string(mode))) {
	case string(localrelay.AccessModeFull):
		return localrelay.AccessModeFull
	case string(localrelay.AccessModeDenied):
		return localrelay.AccessModeDenied
	default:
		return localrelay.AccessModeAsk
	}
}

// localRelayLegacyPermission normalizes the legacy ask/full field.
func localRelayLegacyPermission(perm string) string {
	if strings.EqualFold(strings.TrimSpace(perm), localrelay.PermissionFull) {
		return localrelay.PermissionFull
	}
	return localrelay.PermissionAsk
}

// foldLegacyPermissionForSave folds the legacy Permission field a settings
// dialog sends into the MBot caller's bucket, without widening a caller the
// person turned off or overwriting an explicit three-state edit.
//
// The new dialog edits Callers["mbot"] (files and network, ask/full/denied)
// and also sends the legacy field derived from it. An older dialog only
// knows the legacy field, which stores a denied bucket as "ask". The rules:
//   - an MBot bucket in the payload that differs from the stored one is an
//     explicit three-state edit and wins;
//   - otherwise, a changed legacy field is a real old-dialog change (full ->
//     ask and ask -> full keep working) and applies to both halves;
//   - otherwise the stored MBot bucket is preserved, so saving an unchanged
//     old dialog (or editing roots/size) never widens denied.
//
// Other callers' buckets are kept from the stored settings: this dialog
// does not edit them.
func foldLegacyPermissionForSave(cur, in localrelay.Settings) localrelay.Settings {
	curMBot := localrelay.CallerAccess{
		Files:   cur.FileAccess(string(localrelay.CallerMBot)),
		Network: cur.NetworkAccess(string(localrelay.CallerMBot)),
	}
	chosen := curMBot
	inMBot, hasInMBot := localrelay.CallerAccess{}, false
	for k, v := range in.Callers {
		if strings.EqualFold(strings.TrimSpace(k), string(localrelay.CallerMBot)) {
			inMBot = localrelay.CallerAccess{
				Files:   localRelayAccessMode(v.Files),
				Network: localRelayAccessMode(v.Network),
			}
			hasInMBot = true
			break
		}
	}
	if hasInMBot && inMBot != curMBot {
		chosen = inMBot
	} else {
		inPerm := localRelayLegacyPermission(in.Permission)
		curPerm := localRelayLegacyPermission(cur.Permission)
		if strings.TrimSpace(in.Permission) != "" && inPerm != curPerm {
			mode := localrelay.AccessModeAsk
			if inPerm == localrelay.PermissionFull {
				mode = localrelay.AccessModeFull
			}
			chosen = localrelay.CallerAccess{Files: mode, Network: mode}
		}
	}
	out := in
	out.Callers = make(map[string]localrelay.CallerAccess, len(cur.Callers)+1)
	for k, v := range cur.Callers {
		if strings.EqualFold(strings.TrimSpace(k), string(localrelay.CallerMBot)) {
			continue
		}
		out.Callers[k] = v
	}
	out.Callers[string(localrelay.CallerMBot)] = chosen
	if chosen.Files == localrelay.AccessModeFull {
		out.Permission = localrelay.PermissionFull
	} else {
		out.Permission = localrelay.PermissionAsk
	}
	return out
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
	if srv := strings.TrimSpace(whitelist.MCP); srv != "" && !localRelayHostListed(s.MCPAllow, srv) {
		s.MCPAllow = append(s.MCPAllow, strings.ToLower(srv))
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
		Home: localRelayHome(),
		// The ACP target registry is local to this computer and injected on
		// every load; corelib/localrelay never reads local files itself.
		Load: func() localrelay.Settings {
			return localRelaySettingsWithACPTargets(a, loadLocalRelaySettings())
		},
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
		// ACP target on this computer; the host token never leaves it.
		ACP: a.localRelayACPTarget,
		// lan_copy pins the first SSH host key of each host on this computer
		// and refuses a changed key.
		HostKey: rememberLocalRelayHostKey,
		// lan_copy may name one SSH login saved on this computer instead of
		// receiving the secret through Hub.
		Credential: resolveLocalRelayCredential,
		// One audit record per relay request, shown in the settings dialog.
		Audit: recordLocalRelayAudit,
		// Agent Share forwards peer OpenAI requests to local providers with quota & failover.
		AgentShare: a.handleLocalRelayAgentShare,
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
// or network, when the MCP service is on, or when this machine has active
// Agent Share provider grants.
func (a *App) localRelayWanted() bool {
	s := loadLocalRelaySettings()
	if s.FilesEnabled || s.NetworkEnabled {
		return true
	}
	if mcpHostEnabledForRelay(a) {
		return true
	}
	return a.hasActiveAgentShareGrants()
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
	proxyFn, dialCtx := serverWebSocketProxyConfig()
	dialer := websocket.Dialer{Proxy: proxyFn, NetDialContext: dialCtx, HandshakeTimeout: 20 * time.Second, ReadBufferSize: 64 << 10, WriteBufferSize: 64 << 10}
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
		title := "「" + who + "」请求访问这台电脑"
		if localrelay.CallerOf(p.Caller) == localrelay.CallerCloudAgent {
			title = "云端 Agent「" + who + "」请求访问这台电脑"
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
	ask := "请在 " + brand.Current().DisplayName + " 窗口里允许或拒绝。"
	switch p.Kind {
	case "acp":
		if strings.TrimSpace(p.Target) != "" {
			return "使用本机的" + p.Target + "，" + ask
		}
		return "使用本机的本地 ACP（编程工具），" + ask
	case "network":
		return "连接 " + p.Target + "，" + ask
	case "write":
		return "保存文件到 " + p.Target + "，" + ask
	case "list":
		return "查看文件夹 " + p.Target + "，" + ask
	case "mcp":
		return "使用本机 MCP 服务 " + p.Target + "，" + ask
	}
	return "读取 " + p.Target + "，" + ask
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
	audit := listLocalRelayAudit(50)
	credentials := listLocalRelayCredentialViews()
	localRelayState.mu.Lock()
	defer localRelayState.mu.Unlock()
	return &BotLocalAccessState{
		Settings: s, Connected: localRelayState.connected, Home: localRelayHome(), LinkError: localRelayState.linkError,
		Audit: audit, Credentials: credentials,
	}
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
	cur := loadLocalRelaySettingsLocked()
	in = foldMCPAllowForSave(cur, in)
	in = foldLegacyPermissionForSave(cur, in)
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
	settleLocalACPPermissionsFor(s, localrelay.CallerMBot)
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
