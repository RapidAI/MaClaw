package guiapp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/acpagent"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
)

// LocalACPTarget is one local ACP endpoint the person exposes to cloud bots.
// The registry lives in <data>/local_acp_targets.json and never syncs to Hub.
type LocalACPTarget struct {
	ID             string            `json:"id"`
	Name           string            `json:"name,omitempty"`
	Kind           string            `json:"kind"`
	Builtin        bool              `json:"builtin,omitempty"`
	Enabled        bool              `json:"enabled"`
	Command        string            `json:"command,omitempty"`
	Args           []string          `json:"args,omitempty"`
	Cwd            string            `json:"cwd,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	AllowCloudBots bool              `json:"allow_cloud_bots"`
	AutoApprove    bool              `json:"auto_approve"`
	AllowedRoots   []string          `json:"allowed_roots,omitempty"`
}

// LocalACPTargetView is one target as shown in the settings panel.
type LocalACPTargetView struct {
	LocalACPTarget
	Available bool   `json:"available"`
	Detail    string `json:"detail,omitempty"`
}

// LocalACPTargetCandidate is a discovered local ACP entry point. Discovery
// only checks that the file exists (and PATH entries); it never runs it.
type LocalACPTargetCandidate struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
	Exists  bool     `json:"exists"`
	Detail  string   `json:"detail,omitempty"`
	// Verified is false until the person runs the explicit handshake test.
	Verified bool `json:"verified"`
}

type localACPTargetsFile struct {
	Version      int              `json:"version"`
	Targets      []LocalACPTarget `json:"targets"`
	DismissedIDs []string         `json:"dismissed_ids,omitempty"`
}

var localACPTargetsMu sync.Mutex

var localACPTargetIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

func localACPTargetsPath() string {
	return filepath.Join(maclawpath.DataDir(), "local_acp_targets.json")
}

func builtinLocalACPTarget() LocalACPTarget {
	return LocalACPTarget{
		ID: localrelay.ACPTargetDefault, Name: "MaClaw AI 助手", Kind: "host",
		Builtin: true, Enabled: true, AllowCloudBots: true,
	}
}

// normalizeLocalACPTargets is the lenient load path: lowercases ids, drops
// duplicates, repairs the built-in target and fills default kinds/names.
func normalizeLocalACPTargets(list []LocalACPTarget) []LocalACPTarget {
	out := make([]LocalACPTarget, 0, len(list)+1)
	seen := map[string]bool{}
	builtinFound := false
	add := func(t LocalACPTarget) {
		id := strings.ToLower(strings.TrimSpace(t.ID))
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		t.ID = id
		t.Name = strings.TrimSpace(t.Name)
		if t.Name == "" {
			t.Name = id
		}
		t.Kind = strings.ToLower(strings.TrimSpace(t.Kind))
		if id == localrelay.ACPTargetDefault {
			builtinFound = true
			b := builtinLocalACPTarget()
			b.Enabled = t.Enabled
			// A file that never stored the built-in entry has Enabled=false in
			// the raw struct; treat a missing enable flag on maclaw as on to
			// preserve the historical behaviour.
			if !t.Enabled && t.Name == id {
				b.Enabled = true
			}
			b.Name = "MaClaw AI 助手"
			out = append(out, b)
			return
		}
		t.Builtin = false
		if t.Kind == "" {
			t.Kind = "stdio"
		}
		t.Command = strings.TrimSpace(t.Command)
		t.Cwd = strings.TrimSpace(t.Cwd)
		if t.Args == nil {
			t.Args = []string{}
		}
		if t.AllowedRoots != nil {
			roots := make([]string, 0, len(t.AllowedRoots))
			for _, root := range t.AllowedRoots {
				if root = strings.TrimSpace(root); root != "" {
					roots = append(roots, filepath.Clean(root))
				}
			}
			t.AllowedRoots = roots
		}
		out = append(out, t)
	}
	for _, t := range list {
		add(t)
	}
	if !builtinFound {
		out = append([]LocalACPTarget{builtinLocalACPTarget()}, out...)
	}
	return out
}

// validateLocalACPTarget checks one target the person wants to save. The v1
// registry supports the built-in host target and external stdio targets.
func validateLocalACPTarget(t LocalACPTarget) (LocalACPTarget, error) {
	id := strings.ToLower(strings.TrimSpace(t.ID))
	if id == "" {
		return t, errors.New("目标 id 不能为空")
	}
	if id == localrelay.ACPTargetDefault {
		b := builtinLocalACPTarget()
		b.Enabled = t.Enabled
		return b, nil
	}
	if !localACPTargetIDPattern.MatchString(id) {
		return t, fmt.Errorf("目标 id %q 无效：只能包含小写字母、数字、-、_ 和 .，且不超过 32 个字符", id)
	}
	kind := strings.ToLower(strings.TrimSpace(t.Kind))
	if kind == "" {
		kind = "stdio"
	}
	if kind != "stdio" {
		return t, fmt.Errorf("目标 %q 的类型 %q 不受支持：v1 只支持 stdio 目标（host 只用于内置 maclaw）", id, kind)
	}
	name := strings.TrimSpace(t.Name)
	if name == "" {
		name = id
	}
	command := strings.TrimSpace(t.Command)
	if command == "" {
		return t, fmt.Errorf("目标 %q 缺少启动命令（command）", id)
	}
	if !filepath.IsAbs(command) {
		return t, fmt.Errorf("目标 %q 的启动命令必须是绝对路径：%s", id, command)
	}
	if strings.ContainsAny(command, "\r\n\x00") {
		return t, fmt.Errorf("目标 %q 的启动命令包含非法字符", id)
	}
	info, err := os.Stat(command)
	if err != nil {
		return t, fmt.Errorf("目标 %q 的启动命令不存在：%s", id, command)
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		return t, fmt.Errorf("目标 %q 的启动命令不是文件：%s", id, command)
	}
	cwd := strings.TrimSpace(t.Cwd)
	if cwd != "" {
		if !filepath.IsAbs(cwd) {
			return t, fmt.Errorf("目标 %q 的工作目录必须是绝对路径：%s", id, cwd)
		}
		if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
			return t, fmt.Errorf("目标 %q 的工作目录不存在：%s", id, cwd)
		}
	}
	args := make([]string, 0, len(t.Args))
	for _, a := range t.Args {
		if strings.ContainsAny(a, "\x00\r\n") {
			return t, fmt.Errorf("目标 %q 的参数包含非法字符", id)
		}
		args = append(args, a)
	}
	env := map[string]string{}
	for key, value := range t.Env {
		key = strings.TrimSpace(key)
		if key == "" || strings.ContainsAny(key, "=\x00") {
			continue
		}
		if strings.ContainsAny(value, "\x00") {
			return t, fmt.Errorf("目标 %q 的环境变量 %q 包含非法字符", id, key)
		}
		env[key] = value
	}
	roots := make([]string, 0, len(t.AllowedRoots))
	for _, root := range t.AllowedRoots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		if !filepath.IsAbs(root) {
			return t, fmt.Errorf("目标 %q 的允许根目录必须是绝对路径：%s", id, root)
		}
		roots = append(roots, filepath.Clean(root))
	}
	return LocalACPTarget{
		ID: id, Name: name, Kind: kind, Enabled: t.Enabled,
		Command: command, Args: args, Cwd: cwd, Env: env,
		AllowCloudBots: t.AllowCloudBots, AutoApprove: t.AutoApprove,
		AllowedRoots: roots,
	}, nil
}

func loadLocalACPTargetsLocked() []LocalACPTarget {
	path := localACPTargetsPath()
	file, _ := loadLocalACPTargetsFileSQLite(filepath.Dir(path), path)
	base := normalizeLocalACPTargets(file.Targets)
	return mergeAutoDiscoveredLocalACPTargets(base, file.DismissedIDs)
}

// mergeAutoDiscoveredLocalACPTargets appends installed CLI ACP targets (such
// as Antigravity `agy acp`) that are not already configured in the registry
// (by id or by command+args signature) and have not been explicitly dismissed.
func mergeAutoDiscoveredLocalACPTargets(base []LocalACPTarget, dismissedIDs []string) []LocalACPTarget {
	seenIDs := make(map[string]bool, len(base))
	seenCmds := make(map[string]bool, len(base))
	for _, t := range base {
		seenIDs[strings.ToLower(strings.TrimSpace(t.ID))] = true
		if sig := localACPTargetCommandSig(t.Command, t.Args); sig != "" {
			seenCmds[sig] = true
		}
	}
	dismissed := make(map[string]bool, len(dismissedIDs))
	for _, id := range dismissedIDs {
		if norm := strings.ToLower(strings.TrimSpace(id)); norm != "" {
			dismissed[norm] = true
		}
	}
	out := append([]LocalACPTarget(nil), base...)
	for _, dt := range autoDiscoveredLocalACPTargets() {
		id := strings.ToLower(strings.TrimSpace(dt.ID))
		if id == "" || seenIDs[id] || dismissed[id] {
			continue
		}
		if sig := localACPTargetCommandSig(dt.Command, dt.Args); sig != "" && seenCmds[sig] {
			continue
		}
		seenIDs[id] = true
		out = append(out, dt)
	}
	return out
}

func localACPTargetCommandSig(command string, args []string) string {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return ""
	}
	cmd = filepath.Clean(cmd)
	if runtime.GOOS == "windows" {
		cmd = strings.ToLower(cmd)
	}
	if len(args) == 0 {
		return cmd
	}
	return cmd + "\x00" + strings.Join(args, "\x00")
}

func computeDismissedLocalACPTargetIDs(kept map[string]bool) []string {
	dismissed := map[string]bool{}
	path := localACPTargetsPath()
	if prev, err := loadLocalACPTargetsFileSQLite(filepath.Dir(path), path); err == nil {
		for _, id := range prev.DismissedIDs {
			if norm := strings.ToLower(strings.TrimSpace(id)); norm != "" && !kept[norm] {
				dismissed[norm] = true
			}
		}
	}
	for _, dt := range autoDiscoveredLocalACPTargets() {
		id := strings.ToLower(strings.TrimSpace(dt.ID))
		if id != "" && !kept[id] {
			dismissed[id] = true
		}
	}
	if len(dismissed) == 0 {
		return nil
	}
	out := make([]string, 0, len(dismissed))
	for id := range dismissed {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func loadLocalACPTargets() []LocalACPTarget {
	localACPTargetsMu.Lock()
	defer localACPTargetsMu.Unlock()
	return loadLocalACPTargetsLocked()
}

func saveLocalACPTargets(list []LocalACPTarget) ([]LocalACPTarget, error) {
	localACPTargetsMu.Lock()
	defer localACPTargetsMu.Unlock()
	seen := map[string]bool{}
	validated := make([]LocalACPTarget, 0, len(list)+1)
	builtinSeen := false
	for _, t := range list {
		v, err := validateLocalACPTarget(t)
		if err != nil {
			return nil, err
		}
		if seen[v.ID] {
			return nil, fmt.Errorf("目标 id %q 重复", v.ID)
		}
		seen[v.ID] = true
		if v.ID == localrelay.ACPTargetDefault {
			builtinSeen = true
		}
		validated = append(validated, v)
	}
	if !builtinSeen {
		validated = append([]LocalACPTarget{builtinLocalACPTarget()}, validated...)
		seen[localrelay.ACPTargetDefault] = true
	}
	normalized := normalizeLocalACPTargets(validated)
	dismissed := computeDismissedLocalACPTargetIDs(seen)
	path := localACPTargetsPath()
	if err := saveLocalACPTargetsFileSQLite(filepath.Dir(path), localACPTargetsFile{
		Version:      1,
		Targets:      normalized,
		DismissedIDs: dismissed,
	}); err != nil {
		return nil, err
	}
	invalidateLocalACPDiscoveryCache()
	return normalized, nil
}

// localACPTargetByID reads the registry and returns one target.
func localACPTargetByID(id string) (LocalACPTarget, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		id = localrelay.ACPTargetDefault
	}
	for _, t := range loadLocalACPTargets() {
		if strings.EqualFold(t.ID, id) {
			return t, true
		}
	}
	return LocalACPTarget{}, false
}

// ---- local LLM health for the built-in Mode B target ----

type localLLMHealthResult struct {
	OK       bool
	Provider string
	URL      string
	Detail   string
}

var localLLMHealthCache struct {
	mu  sync.Mutex
	key string
	at  time.Time
	res localLLMHealthResult
}

const localLLMHealthTTL = 3 * time.Second

// localLLMHealth probes whether the local MaClaw assistant's configured model
// endpoint accepts a TCP connection. It is a fast-fail signal for Mode B: an
// unreachable endpoint (for example the self-ds 192.168.1.201:8888 that was
// refusing connections) must not leave an ACP request hanging. When no model
// configuration is available (first run, tests without config), it does not
// block the legacy path.
func localLLMHealth(a *App) localLLMHealthResult {
	if a == nil {
		return localLLMHealthResult{OK: true}
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return localLLMHealthResult{OK: true}
	}
	resolved, err := agentservice.ResolveLLMConfig(cfg)
	if err != nil || strings.TrimSpace(resolved.URL) == "" {
		return localLLMHealthResult{OK: true}
	}
	provider := strings.TrimSpace(resolved.ProviderName)
	if provider == "" {
		provider = strings.TrimSpace(cfg.MaclawLLMCurrentProvider)
	}
	if provider == "" {
		provider = strings.TrimSpace(resolved.Model)
	}
	key := strings.TrimSpace(resolved.URL) + "|" + provider
	now := time.Now()
	localLLMHealthCache.mu.Lock()
	if localLLMHealthCache.key == key && now.Sub(localLLMHealthCache.at) < localLLMHealthTTL {
		res := localLLMHealthCache.res
		localLLMHealthCache.mu.Unlock()
		return res
	}
	localLLMHealthCache.mu.Unlock()

	hostPort := localLLMHostPort(resolved.URL)
	res := localLLMHealthResult{OK: true, Provider: provider, URL: resolved.URL}
	if hostPort != "" {
		dialer := net.Dialer{Timeout: 3 * time.Second}
		conn, dialErr := dialer.Dial("tcp", hostPort)
		if dialErr != nil {
			res.OK = false
			res.Detail = fmt.Sprintf("本机大模型不可达（%s %s）：%v", provider, resolved.URL, dialErr)
		} else {
			_ = conn.Close()
		}
	}
	localLLMHealthCache.mu.Lock()
	localLLMHealthCache.key = key
	localLLMHealthCache.at = now
	localLLMHealthCache.res = res
	localLLMHealthCache.mu.Unlock()
	return res
}

func localLLMHostPort(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	if u, err := url.Parse(trimmed); err == nil && u.Host != "" {
		host := u.Host
		if _, _, err := net.SplitHostPort(host); err == nil {
			return host
		}
		if strings.EqualFold(u.Scheme, "https") {
			return net.JoinHostPort(host, "443")
		}
		return net.JoinHostPort(host, "80")
	}
	fallback := strings.TrimPrefix(strings.TrimPrefix(trimmed, "http://"), "https://")
	if i := strings.IndexAny(fallback, "/?"); i >= 0 {
		fallback = fallback[:i]
	}
	if fallback == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(fallback); err == nil {
		return fallback
	}
	return net.JoinHostPort(fallback, "80")
}

// localACPTargetAvailability reports whether one registry target looks usable.
func (a *App) localACPTargetAvailability(t LocalACPTarget) (bool, string) {
	if !t.Enabled {
		return false, "目标已停用"
	}
	kind := strings.ToLower(strings.TrimSpace(t.Kind))
	if kind == "host" {
		if t.ID != localrelay.ACPTargetDefault {
			return false, "不支持的 target 类型（host 只用于内置 maclaw 目标）"
		}
		health := localLLMHealth(a)
		if !health.OK {
			return false, health.Detail
		}
		return true, ""
	}
	if kind != "stdio" {
		return false, "不支持的 target 类型"
	}
	command := strings.TrimSpace(t.Command)
	if command == "" {
		return false, "未配置启动命令"
	}
	if !filepath.IsAbs(command) {
		return false, "启动命令必须是绝对路径"
	}
	info, err := os.Stat(command)
	if err != nil || info.IsDir() || !info.Mode().IsRegular() {
		return false, "目标程序不存在"
	}
	if cwd := strings.TrimSpace(t.Cwd); cwd != "" {
		if !filepath.IsAbs(cwd) {
			return false, "工作目录必须是绝对路径"
		}
		if dirInfo, statErr := os.Stat(cwd); statErr != nil || !dirInfo.IsDir() {
			return false, "工作目录不存在"
		}
	}
	return true, ""
}

// localRelaySettingsWithACPTargets injects the local target registry into the
// relay settings. corelib/localrelay never reads local files itself.
func localRelaySettingsWithACPTargets(a *App, s localrelay.Settings) localrelay.Settings {
	list := loadLocalACPTargets()
	targets := make([]localrelay.ACPTarget, 0, len(list))
	for _, t := range list {
		available, detail := a.localACPTargetAvailability(t)
		targets = append(targets, localrelay.ACPTarget{
			ID: t.ID, Name: t.Name, Kind: t.Kind, Builtin: t.Builtin,
			Enabled: t.Enabled, AllowCloudBots: t.AllowCloudBots, AutoApprove: t.AutoApprove,
			AllowedRoots: append([]string(nil), t.AllowedRoots...),
			Available:    available, Detail: detail,
		})
	}
	s.ACPTargets = targets
	return s
}

// ---- discovery (existence / PATH checks only, never runs a candidate) ----

type localACPDiscoveryEntry struct {
	candidate    LocalACPTargetCandidate
	autoRegister bool
}

func isRunnableFile(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return false
	}
	return true
}

func resolveAgyCLIPath(home, localAppData string) string {
	if found := lookPathNoExec("agy"); found != "" {
		return found
	}
	var paths []string
	if runtime.GOOS == "windows" {
		if localAppData != "" {
			paths = append(paths, filepath.Join(localAppData, "agy", "bin", "agy.exe"))
		}
		if home != "" {
			paths = append(paths, filepath.Join(home, ".agy", "bin", "agy.exe"))
		}
	} else {
		if home != "" {
			paths = append(paths,
				filepath.Join(home, ".agy", "bin", "agy"),
				filepath.Join(home, ".local", "bin", "agy"),
			)
		}
		paths = append(paths, "/usr/local/bin/agy", "/opt/homebrew/bin/agy")
	}
	for _, p := range paths {
		if isRunnableFile(p) {
			return p
		}
	}
	if len(paths) > 0 {
		return paths[0]
	}
	return ""
}

func localACPTargetDiscoveryEntries() []localACPDiscoveryEntry {
	home, _ := os.UserHomeDir()
	localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if localAppData == "" && home != "" {
		localAppData = filepath.Join(home, "AppData", "Local")
	}
	agy := resolveAgyCLIPath(home, localAppData)
	geminiDesktopACP := resolveGeminiDesktopACPBridge()
	agentapiCLI := ""
	agentapiLS := ""
	if home != "" {
		ext := ""
		if runtime.GOOS == "windows" {
			ext = ".bat"
		}
		agentapiCLI = filepath.Join(home, ".gemini", "antigravity-cli", "bin", "agentapi"+ext)
		agentapiLS = filepath.Join(home, ".gemini", "antigravity", "bin", "agentapi"+ext)
	}
	entries := []localACPDiscoveryEntry{
		{
			candidate:    LocalACPTargetCandidate{ID: "antigravity", Name: "Antigravity (agy acp)", Kind: "stdio", Command: agy, Args: []string{"acp"}},
			autoRegister: true,
		},
		{
			candidate:    LocalACPTargetCandidate{ID: "antigravity-cli", Name: "Antigravity CLI agentapi", Kind: "stdio", Command: agentapiCLI},
			autoRegister: false,
		},
		{
			candidate:    LocalACPTargetCandidate{ID: "antigravity-agentapi", Name: "Antigravity agentapi", Kind: "stdio", Command: agentapiLS},
			autoRegister: false,
		},
		// Gemini for Windows desktop ACP bridge. The task-mode entry is the
		// default (it attaches the session cwd as the task folder); the
		// chat-mode entry is offered as a separate selectable target because
		// the mode is fixed per provider process (-mode task|chat).
		{
			candidate:    LocalACPTargetCandidate{ID: geminiDesktopACPProviderID, Name: "Gemini 桌面端（任务模式）", Kind: "stdio", Command: geminiDesktopACP, Args: []string{"-mode", "task"}},
			autoRegister: true,
		},
		{
			candidate:    LocalACPTargetCandidate{ID: geminiDesktopACPChatProviderID, Name: "Gemini 桌面端（对话模式）", Kind: "stdio", Command: geminiDesktopACP, Args: []string{"-mode", "chat"}},
			autoRegister: false,
		},
	}
	pathTools := []struct {
		id   string
		name string
		bin  string
		args []string
	}{
		{id: "gemini", name: "Gemini CLI", bin: "gemini", args: []string{"--experimental-acp"}},
		{id: "claude-code-acp", name: "Claude Code ACP", bin: "claude-code-acp"},
		{id: "codex-acp", name: "Codex ACP", bin: "codex-acp"},
		{id: "opencode", name: "OpenCode (opencode acp)", bin: "opencode", args: []string{"acp"}},
	}
	for _, tool := range pathTools {
		if found := lookPathNoExec(tool.bin); found != "" {
			entries = append(entries, localACPDiscoveryEntry{
				candidate:    LocalACPTargetCandidate{ID: tool.id, Name: tool.name, Kind: "stdio", Command: found, Args: tool.args},
				autoRegister: true,
			})
		} else {
			entries = append(entries, localACPDiscoveryEntry{
				candidate:    LocalACPTargetCandidate{ID: tool.id, Name: tool.name, Kind: "stdio", Command: tool.bin, Args: tool.args, Detail: "PATH 中没有找到 " + tool.bin},
				autoRegister: true,
			})
		}
	}
	for i := range entries {
		c := &entries[i].candidate
		if strings.TrimSpace(c.Command) == "" {
			c.Exists = false
			c.Detail = "未找到"
			continue
		}
		if !filepath.IsAbs(c.Command) {
			c.Exists = false
			if strings.TrimSpace(c.Detail) == "" {
				c.Detail = "文件不存在"
			}
			continue
		}
		if isRunnableFile(c.Command) {
			c.Exists = true
			c.Detail = "文件存在（未验证协议）"
		} else {
			c.Exists = false
			c.Detail = "文件不存在"
		}
	}
	for i := range entries {
		c := &entries[i].candidate
		if c.ID != geminiDesktopACPProviderID && c.ID != geminiDesktopACPChatProviderID {
			continue
		}
		switch {
		case !c.Exists:
			c.Detail = "未找到 gemini-desktop-acp.exe（运行 build_win.bat，或 go build -o dist/gemini-desktop-acp.exe ./cmd/gemini-desktop-acp/）"
		case c.ID == geminiDesktopACPProviderID:
			c.Detail = "复用 Gemini for Windows 已登录账号；任务模式自动附加会话工作目录到 Gemini 任务"
		default:
			c.Detail = "复用 Gemini for Windows 已登录账号；对话模式不需要工作目录"
		}
	}
	return entries
}

func localACPTargetDiscoveryCandidates() []LocalACPTargetCandidate {
	entries := localACPTargetDiscoveryEntries()
	out := make([]LocalACPTargetCandidate, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.candidate)
	}
	return out
}

var localACPDiscoveryCache struct {
	mu      sync.Mutex
	key     string
	at      time.Time
	targets []LocalACPTarget
}

const localACPDiscoveryCacheTTL = 5 * time.Second

func localACPDiscoveryEnvKey() string {
	return os.Getenv("PATH") + "\x00" + os.Getenv("PATHEXT") + "\x00" + os.Getenv("LOCALAPPDATA") + "\x00" + os.Getenv("HOME") + "\x00" + os.Getenv("USERPROFILE")
}

func invalidateLocalACPDiscoveryCache() {
	localACPDiscoveryCache.mu.Lock()
	localACPDiscoveryCache.key = ""
	localACPDiscoveryCache.at = time.Time{}
	localACPDiscoveryCache.targets = nil
	localACPDiscoveryCache.mu.Unlock()
}

// autoDiscoveredLocalACPTargets returns installed CLI ACP servers that are
// immediately exposed to cloud bots (with AutoApprove off so tool permission
// prompts inside the session remain gated on this computer). Results are
// cached briefly by environment key so hot-path relay loads do not rescan PATH.
func autoDiscoveredLocalACPTargets() []LocalACPTarget {
	key := localACPDiscoveryEnvKey()
	now := time.Now()
	localACPDiscoveryCache.mu.Lock()
	if localACPDiscoveryCache.key == key && now.Sub(localACPDiscoveryCache.at) < localACPDiscoveryCacheTTL {
		cached := cloneLocalACPTargets(localACPDiscoveryCache.targets)
		localACPDiscoveryCache.mu.Unlock()
		return cached
	}
	localACPDiscoveryCache.mu.Unlock()

	entries := localACPTargetDiscoveryEntries()
	out := make([]LocalACPTarget, 0, len(entries))
	for _, e := range entries {
		if !e.autoRegister || !e.candidate.Exists || !filepath.IsAbs(e.candidate.Command) {
			continue
		}
		out = append(out, LocalACPTarget{
			ID:             e.candidate.ID,
			Name:           e.candidate.Name,
			Kind:           "stdio",
			Enabled:        true,
			Command:        e.candidate.Command,
			Args:           append([]string(nil), e.candidate.Args...),
			AllowCloudBots: true,
			AutoApprove:    false,
		})
	}
	localACPDiscoveryCache.mu.Lock()
	localACPDiscoveryCache.key = key
	localACPDiscoveryCache.at = now
	localACPDiscoveryCache.targets = cloneLocalACPTargets(out)
	localACPDiscoveryCache.mu.Unlock()
	return out
}

func cloneLocalACPTargets(list []LocalACPTarget) []LocalACPTarget {
	if len(list) == 0 {
		return nil
	}
	out := make([]LocalACPTarget, len(list))
	for i, t := range list {
		t.Args = append([]string(nil), t.Args...)
		t.AllowedRoots = append([]string(nil), t.AllowedRoots...)
		out[i] = t
	}
	return out
}

// lookPathNoExec resolves a bare executable name on PATH by checking files
// only; it never starts the program.
func lookPathNoExec(name string) string {
	pathEnv := os.Getenv("PATH")
	if strings.TrimSpace(pathEnv) == "" {
		return ""
	}
	var exts []string
	if runtime.GOOS == "windows" {
		allowed := map[string]bool{".exe": true, ".cmd": true, ".bat": true, ".com": true}
		if raw := os.Getenv("PATHEXT"); len(raw) > 0 {
			for _, ext := range strings.Split(raw, ";") {
				ext = strings.ToLower(strings.TrimSpace(ext))
				if allowed[ext] {
					exts = append(exts, ext)
				}
			}
		}
		if len(exts) == 0 {
			exts = []string{".exe", ".cmd", ".bat"}
		}
	} else {
		exts = []string{""}
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		dir = strings.TrimSpace(dir)
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		for _, ext := range exts {
			candidate := filepath.Join(dir, name+ext)
			if isRunnableFile(candidate) {
				return candidate
			}
		}
	}
	return ""
}

// ---- explicit handshake test ----

// localACPProbeTimeout bounds the explicit test handshake.
const localACPProbeTimeout = 60 * time.Second

// probeLocalACPTarget spawns the candidate, sends ACP initialize and waits for
// a result. It is only called from the explicit "Test" button, and always
// tears the process tree down before returning.
func probeLocalACPTarget(ctx context.Context, command string, args []string, cwd string, env map[string]string) (map[string]any, error) {
	command = strings.TrimSpace(command)
	if command == "" || !filepath.IsAbs(command) {
		return nil, errors.New("启动命令必须是绝对路径")
	}
	info, err := os.Stat(command)
	if err != nil || info.IsDir() || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("启动命令不存在：%s", command)
	}
	if cwd != "" {
		if !filepath.IsAbs(cwd) {
			return nil, errors.New("工作目录必须是绝对路径")
		}
		if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("工作目录不存在：%s", cwd)
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, localACPProbeTimeout)
	defer cancel()
	proc, err := startLocalACPAgentProcess(command, args, cwd, env)
	if err != nil {
		return nil, err
	}
	defer proc.Close()
	initReq := map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{
			"protocolVersion":    acpagent.ProtocolVersion,
			"clientCapabilities": map[string]any{},
			"clientInfo":         map[string]any{"name": "maclaw", "title": "MaClaw", "version": "1"},
		},
	}
	if err := writeJSONLine(proc.stdin, initReq); err != nil {
		return nil, fmt.Errorf("发送 initialize 失败：%w", err)
	}
	type readResult struct {
		line []byte
		err  error
	}
	ch := make(chan readResult, 16)
	done := make(chan struct{})
	defer close(done)
	go func() {
		reader := bufio.NewReaderSize(proc.stdout, 32*1024)
		for {
			line, rerr := readLocalACPLine(reader, localrelay.MaxLine)
			select {
			case ch <- readResult{line: line, err: rerr}:
			case <-done:
				return
			}
			if rerr != nil {
				return
			}
		}
	}()
	noise := ""
	noiseDetail := func() string {
		parts := []string{}
		if strings.TrimSpace(noise) != "" {
			parts = append(parts, "目标输出不是 JSON："+clipLocalRelayText(noise, 200))
		}
		if detail := strings.TrimSpace(proc.stderrText()); detail != "" {
			parts = append(parts, "目标错误输出："+clipLocalRelayText(detail, 400))
		}
		return strings.Join(parts, "；")
	}
	for {
		select {
		case <-probeCtx.Done():
			msg := "握手测试超时（60s）：目标没有响应 initialize"
			if detail := noiseDetail(); detail != "" {
				msg += "（" + detail + "）"
			}
			return nil, errors.New(msg)
		case res := <-ch:
			trimmed := bytesTrimSpace(res.line)
			if len(trimmed) == 0 {
				if res.err != nil {
					detail := noiseDetail()
					if detail != "" {
						return nil, fmt.Errorf("握手失败：目标已退出（%v）：%s", res.err, detail)
					}
					return nil, fmt.Errorf("握手失败：目标已退出（%v）", res.err)
				}
				continue
			}
			var msg map[string]json.RawMessage
			if err := json.Unmarshal(trimmed, &msg); err != nil {
				// Some agents print warnings on stdout before the protocol
				// answer. Keep the last line for diagnostics and keep reading.
				noise = string(trimmed)
				if res.err != nil {
					detail := noiseDetail()
					if detail != "" {
						return nil, fmt.Errorf("握手失败：目标已退出（%v）：%s", res.err, detail)
					}
					return nil, fmt.Errorf("握手失败：目标已退出（%v）", res.err)
				}
				continue
			}
			if _, isMethod := msg["method"]; isMethod {
				// A notification (or a reverse request) from the agent, not
				// the response to our initialize request.
				if res.err != nil {
					detail := noiseDetail()
					if detail != "" {
						return nil, fmt.Errorf("握手失败：目标已退出（%v）：%s", res.err, detail)
					}
					return nil, fmt.Errorf("握手失败：目标已退出（%v）", res.err)
				}
				continue
			}
			if idRaw, ok := msg["id"]; !ok || strings.TrimSpace(string(idRaw)) != "1" {
				// A response to something else: not our answer.
				if res.err != nil {
					detail := noiseDetail()
					if detail != "" {
						return nil, fmt.Errorf("握手失败：目标已退出（%v）：%s", res.err, detail)
					}
					return nil, fmt.Errorf("握手失败：目标已退出（%v）", res.err)
				}
				continue
			}
			if errRaw, ok := msg["error"]; ok && len(bytesTrimSpace(errRaw)) > 0 && string(bytesTrimSpace(errRaw)) != "null" {
				return nil, fmt.Errorf("握手失败：目标返回错误：%s", clipLocalRelayText(string(errRaw), 300))
			}
			var result map[string]any
			if raw, ok := msg["result"]; !ok || json.Unmarshal(raw, &result) != nil {
				return nil, fmt.Errorf("握手失败：响应缺少 result：%s", clipLocalRelayText(string(trimmed), 200))
			}
			out := map[string]any{"ok": true}
			if pv, ok := result["protocolVersion"]; ok {
				out["protocol_version"] = pv
			}
			if caps, ok := result["agentCapabilities"]; ok {
				out["agent_capabilities"] = caps
			}
			return out, nil
		}
	}
}

// ---- Wails bindings for the settings panel ----

// GetLocalACPTargets returns the local ACP target registry with availability.
func (a *App) GetLocalACPTargets() map[string]any {
	list := loadLocalACPTargets()
	views := make([]LocalACPTargetView, 0, len(list))
	for _, t := range list {
		available, detail := a.localACPTargetAvailability(t)
		views = append(views, LocalACPTargetView{LocalACPTarget: t, Available: available, Detail: detail})
	}
	return map[string]any{"ok": true, "path": localACPTargetsPath(), "targets": views}
}

// SaveLocalACPTargets validates and stores the local ACP target registry.
func (a *App) SaveLocalACPTargets(targets []LocalACPTarget) map[string]any {
	saved, err := saveLocalACPTargets(targets)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	views := make([]LocalACPTargetView, 0, len(saved))
	for _, t := range saved {
		available, detail := a.localACPTargetAvailability(t)
		views = append(views, LocalACPTargetView{LocalACPTarget: t, Available: available, Detail: detail})
	}
	return map[string]any{"ok": true, "path": localACPTargetsPath(), "targets": views}
}

// DiscoverLocalACPTargets lists likely local ACP entry points without running
// any of them.
func (a *App) DiscoverLocalACPTargets() map[string]any {
	invalidateLocalACPDiscoveryCache()
	return map[string]any{"ok": true, "candidates": localACPTargetDiscoveryCandidates()}
}

// ProbeLocalACPTarget runs the explicit ACP initialize handshake against a
// candidate and tears the process tree down afterwards. It never adds or
// enables a target on its own.
func (a *App) ProbeLocalACPTarget(command string, args []string, cwd string, env map[string]string) map[string]any {
	ctx, cancel := context.WithTimeout(context.Background(), localACPProbeTimeout)
	defer cancel()
	res, err := probeLocalACPTarget(ctx, command, args, cwd, env)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	return res
}

func bytesTrimSpace(raw []byte) []byte {
	return []byte(strings.TrimSpace(string(raw)))
}

func clipLocalRelayText(s string, max int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if max <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

// writeJSONLine writes one NDJSON message to w.
func writeJSONLine(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = w.Write(raw)
	return err
}

// keep exec import used on all platforms via process helpers in the other file.
var _ = exec.Command
