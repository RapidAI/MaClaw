package guiapp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

const (
	maclawLLMProtocolACP = "acp"
	acpProviderURLPrefix = "acp://"
	acpProviderDefaultID = "acp"

	acpProviderKindACP = "acp"
	acpProviderKindCLI = "cli"
)

// ACPProviderCandidate represents one locally available ACP/CLI interface that
// the operator can add as an LLM provider in Provider Management to reuse the
// agent's already-logged-in identity. Discovery never executes any candidate
// binary; it inspects the local ACP target registry and checks PATH / known
// install locations for runnable files.
type ACPProviderCandidate struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	URL       string   `json:"url"`
	Kind      string   `json:"kind,omitempty"` // "acp" (stdio JSON-RPC) or "cli" (e.g. pi -p --mode json)
	Command   string   `json:"command"`
	Args      []string `json:"args,omitempty"`
	Cwd       string   `json:"cwd,omitempty"`
	Source    string   `json:"source"` // "registry" or "discovered"
	Available bool     `json:"available"`
	Detail    string   `json:"detail,omitempty"`
}

func isACPLLMProtocol(protocol, rawURL string) bool {
	if strings.EqualFold(strings.TrimSpace(protocol), maclawLLMProtocolACP) {
		return true
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawURL)), acpProviderURLPrefix)
}

func isACPLLMProvider(p corelib.MaclawLLMProvider) bool {
	return isACPLLMProtocol(p.Protocol, p.URL)
}

func isACPLLMConfig(c corelib.MaclawLLMConfig) bool {
	return isACPLLMProtocol(c.Protocol, c.URL)
}

func acpProviderTargetIDFromURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if !strings.HasPrefix(strings.ToLower(trimmed), acpProviderURLPrefix) {
		return ""
	}
	id := strings.TrimSpace(trimmed[len(acpProviderURLPrefix):])
	id = strings.Trim(id, "/")
	return strings.ToLower(id)
}

func normalizeACPLLMProvider(p corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	p.Protocol = maclawLLMProtocolACP
	p.Key = ""
	if p.Model == "" {
		p.Model = acpProviderDefaultID
	}
	p.ACPCommand = strings.TrimSpace(p.ACPCommand)
	p.ACPCwd = strings.TrimSpace(p.ACPCwd)
	if len(p.ACPArgs) > 0 {
		args := make([]string, 0, len(p.ACPArgs))
		for _, arg := range p.ACPArgs {
			if a := strings.TrimSpace(arg); a != "" {
				args = append(args, a)
			}
		}
		p.ACPArgs = args
	} else {
		p.ACPArgs = nil
	}
	if p.URL == "" {
		if id := acpProviderIDFromName(p.Name); id != "" {
			p.URL = acpProviderURLPrefix + id
		} else {
			p.URL = acpProviderURLPrefix + acpProviderDefaultID
		}
	}
	return p
}

func acpProviderIDFromName(name string) string {
	raw := strings.ToLower(strings.TrimSpace(name))
	if raw == "" {
		return ""
	}
	var b strings.Builder
	lastDash := false
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func sameACPCommandSpec(a, b corelib.MaclawLLMProvider) bool {
	cmdA := strings.TrimSpace(a.ACPCommand)
	cmdB := strings.TrimSpace(b.ACPCommand)
	if runtime.GOOS == "windows" {
		if !strings.EqualFold(cmdA, cmdB) {
			return false
		}
	} else if cmdA != cmdB {
		return false
	}
	if strings.TrimSpace(a.ACPCwd) != strings.TrimSpace(b.ACPCwd) {
		return false
	}
	if len(a.ACPArgs) != len(b.ACPArgs) {
		return false
	}
	for i := range a.ACPArgs {
		if strings.TrimSpace(a.ACPArgs[i]) != strings.TrimSpace(b.ACPArgs[i]) {
			return false
		}
	}
	return true
}

func isNonACPAgentAPI(id, command string) bool {
	normID := strings.ToLower(strings.TrimSpace(id))
	if normID == "antigravity-cli" || normID == "antigravity-agentapi" {
		return true
	}
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(strings.TrimSpace(command)), filepath.Ext(strings.TrimSpace(command))))
	return base == "agentapi"
}

func isPiCLISpec(command string, args []string) bool {
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(strings.TrimSpace(command)), filepath.Ext(strings.TrimSpace(command))))
	if base != "pi" {
		return false
	}
	for _, a := range args {
		if strings.EqualFold(strings.TrimSpace(a), "acp") {
			return false
		}
	}
	return true
}

func resolvePiCLIPath() string {
	if found := lookPathNoExec("pi"); found != "" {
		return found
	}
	home, _ := os.UserHomeDir()
	var paths []string
	if runtime.GOOS == "windows" {
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			paths = append(paths, filepath.Join(appData, "npm", "pi.cmd"))
		}
		if home != "" {
			paths = append(paths, filepath.Join(home, "AppData", "Roaming", "npm", "pi.cmd"))
		}
	} else {
		if home != "" {
			paths = append(paths,
				filepath.Join(home, ".local", "bin", "pi"),
				filepath.Join(home, ".npm-global", "bin", "pi"),
			)
		}
		paths = append(paths, "/usr/local/bin/pi", "/opt/homebrew/bin/pi")
	}
	for _, p := range paths {
		if isRunnableFile(p) {
			return p
		}
	}
	return ""
}

// discoverLocalACPProviderCandidates gathers locally available external stdio
// ACP interfaces and headless CLI agents (such as Pi) that reuse the operator's
// already-logged-in credentials. The built-in `maclaw` host target is excluded
// because MaClaw cannot connect to itself as its own LLM provider.
func (a *App) discoverLocalACPProviderCandidates() []ACPProviderCandidate {
	invalidateLocalACPDiscoveryCache()
	out := make([]ACPProviderCandidate, 0, 8)
	seenIDs := make(map[string]bool)
	seenSigs := make(map[string]bool)

	add := func(c ACPProviderCandidate) {
		id := strings.ToLower(strings.TrimSpace(c.ID))
		if id == "" || seenIDs[id] {
			return
		}
		sig := localACPTargetCommandSig(c.Command, c.Args)
		if sig != "" && seenSigs[sig] {
			return
		}
		seenIDs[id] = true
		if sig != "" {
			seenSigs[sig] = true
		}
		if c.Kind == "" {
			c.Kind = acpProviderKindACP
		}
		out = append(out, c)
	}

	// 1. External stdio targets already registered / auto-discovered in local_acp_targets.
	for _, t := range loadLocalACPTargets() {
		if t.Builtin || strings.EqualFold(strings.TrimSpace(t.Kind), "host") {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(t.Kind), "stdio") {
			continue
		}
		avail, detail := a.localACPTargetAvailability(t)
		if !avail {
			if strings.TrimSpace(t.Command) == "" || !isRunnableFile(strings.TrimSpace(t.Command)) {
				continue
			}
			avail = true
			detail = ""
		}
		if isNonACPAgentAPI(t.ID, t.Command) {
			continue
		}
		if strings.TrimSpace(detail) == "" {
			detail = "已检测到本机 ACP 接口（复用其已登录身份）"
		}
		name := strings.TrimSpace(t.Name)
		if name == "" {
			name = t.ID
		}
		add(ACPProviderCandidate{
			ID:        t.ID,
			Name:      name,
			URL:       acpProviderURLPrefix + t.ID,
			Kind:      acpProviderKindACP,
			Command:   strings.TrimSpace(t.Command),
			Args:      append([]string(nil), t.Args...),
			Cwd:       strings.TrimSpace(t.Cwd),
			Source:    "registry",
			Available: avail,
			Detail:    detail,
		})
	}

	// 2. Additional discovered local ACP CLI candidates not yet in the registry.
	// Skip non-ACP `agentapi` shims (antigravity-cli / antigravity-agentapi):
	// they are one-shot CLI wrappers, not ACP stdio servers, and fail `initialize`.
	for _, c := range localACPTargetDiscoveryCandidates() {
		if !c.Exists || !filepath.IsAbs(c.Command) || isNonACPAgentAPI(c.ID, c.Command) {
			continue
		}
		name := strings.TrimSpace(c.Name)
		if name == "" {
			name = c.ID
		}
		add(ACPProviderCandidate{
			ID:        c.ID,
			Name:      name,
			URL:       acpProviderURLPrefix + c.ID,
			Kind:      acpProviderKindACP,
			Command:   strings.TrimSpace(c.Command),
			Args:      append([]string(nil), c.Args...),
			Source:    "discovered",
			Available: true,
			Detail:    c.Detail,
		})
	}

	// 3. Pi CLI headless RPC mode (reuses Pi's already-logged-in credentials without copying keys).
	if piPath := resolvePiCLIPath(); piPath != "" {
		add(ACPProviderCandidate{
			ID:        "pi",
			Name:      "Pi CLI",
			URL:       acpProviderURLPrefix + "pi",
			Kind:      acpProviderKindCLI,
			Command:   piPath,
			Args:      []string{"--mode", "rpc", "--no-tools", "--no-session"},
			Source:    "discovered",
			Available: true,
			Detail:    "复用 Pi 本机已登录身份（RPC 模式）",
		})
	}
	if piACP := lookPathNoExec("pi-acp"); piACP != "" {
		add(ACPProviderCandidate{
			ID:        "pi-acp",
			Name:      "Pi ACP",
			URL:       acpProviderURLPrefix + "pi-acp",
			Kind:      acpProviderKindACP,
			Command:   piACP,
			Source:    "discovered",
			Available: true,
			Detail:    "已检测到 pi-acp（复用 Pi 本机已登录身份）",
		})
	}

	return out
}

// DiscoverLocalACPProviders returns locally available ACP/CLI interfaces that
// can be added as LLM providers in Provider Management. It never executes any
// candidate binary.
func (a *App) DiscoverLocalACPProviders() map[string]any {
	candidates := a.discoverLocalACPProviderCandidates()
	return map[string]any{
		"ok":         true,
		"candidates": candidates,
	}
}

func resolveACPProviderSpec(cfg corelib.MaclawLLMConfig) (command string, args []string, cwd string, err error) {
	command = strings.TrimSpace(cfg.ACPCommand)
	args = append([]string(nil), cfg.ACPArgs...)
	cwd = strings.TrimSpace(cfg.ACPCwd)

	if command == "" {
		targetID := acpProviderTargetIDFromURL(cfg.URL)
		if targetID == "pi" {
			if piPath := resolvePiCLIPath(); piPath != "" {
				command = piPath
				if len(args) == 0 {
					args = []string{"--mode", "rpc", "--no-tools", "--no-session"}
				}
			}
		} else if targetID == "pi-acp" {
			if piACP := lookPathNoExec("pi-acp"); piACP != "" {
				command = piACP
			}
		}
		if command == "" && targetID != "" {
			if t, ok := localACPTargetByID(targetID); ok && !t.Builtin && strings.EqualFold(t.Kind, "stdio") {
				command = strings.TrimSpace(t.Command)
				if len(args) == 0 {
					args = append([]string(nil), t.Args...)
				}
				if cwd == "" {
					cwd = strings.TrimSpace(t.Cwd)
				}
			}
		}
		if command == "" && targetID != "" {
			for _, c := range localACPTargetDiscoveryCandidates() {
				if strings.EqualFold(strings.TrimSpace(c.ID), targetID) && c.Exists {
					command = strings.TrimSpace(c.Command)
					if len(args) == 0 {
						args = append([]string(nil), c.Args...)
					}
					break
				}
			}
		}
	}

	if command == "" {
		return "", nil, "", errors.New("ACP/CLI 启动命令未配置")
	}
	if !filepath.IsAbs(command) {
		return "", nil, "", fmt.Errorf("ACP/CLI 启动命令必须是绝对路径：%s", command)
	}
	info, statErr := os.Stat(command)
	if statErr != nil || info.IsDir() || !info.Mode().IsRegular() {
		return "", nil, "", fmt.Errorf("ACP/CLI 启动命令不存在：%s", command)
	}
	if cwd != "" {
		if !filepath.IsAbs(cwd) {
			return "", nil, "", fmt.Errorf("ACP/CLI 工作目录必须是绝对路径：%s", cwd)
		}
		if dirInfo, dirErr := os.Stat(cwd); dirErr != nil || !dirInfo.IsDir() {
			return "", nil, "", fmt.Errorf("ACP/CLI 工作目录不存在：%s", cwd)
		}
	}
	return command, args, cwd, nil
}

func probePiCLI(ctx context.Context, command, cwd string) (string, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := buildLocalAgentExecCommand(probeCtx, command, []string{"--version"}, cwd)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(errBuf.String())
		if detail != "" {
			return "", fmt.Errorf("Pi CLI 检测失败：%v（%s）", err, clipLocalRelayText(detail, 240))
		}
		return "", fmt.Errorf("Pi CLI 检测失败：%v", err)
	}
	ver := strings.TrimSpace(out.String())
	if ver == "" {
		ver = "ok"
	}
	return ver, nil
}

// buildLocalAgentExecCommand wraps .cmd/.bat shims via the shared cmd.exe
// helper on Windows so npm-installed CLI agents like pi.cmd run cleanly.
func buildLocalAgentExecCommand(ctx context.Context, command string, args []string, cwd string) *exec.Cmd {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		ext := strings.ToLower(filepath.Ext(command))
		if ext == ".cmd" || ext == ".bat" {
			cmd = newLocalACPBatCommand(command, args)
		}
	}
	if cmd == nil {
		cmd = exec.CommandContext(ctx, command, args...)
	}
	if strings.TrimSpace(cwd) != "" {
		cmd.Dir = strings.TrimSpace(cwd)
	}
	configureLocalACPCommand(cmd)
	return cmd
}

// testACPProviderLLM validates a local ACP/CLI provider:
//   - Pi CLI runs a fast `--version` check (reuses Pi's own logged-in session).
//   - ACP stdio agents run the explicit ACP `initialize` handshake and tear down.
func (a *App) testACPProviderLLM(llm corelib.MaclawLLMConfig) (corelib.MaclawLLMTestResult, error) {
	command, args, cwd, err := resolveACPProviderSpec(llm)
	if err != nil {
		return corelib.MaclawLLMTestResult{}, err
	}
	if isNonACPAgentAPI(acpProviderTargetIDFromURL(llm.URL), command) {
		return corelib.MaclawLLMTestResult{}, errors.New("agentapi 不是 ACP stdio 服务，无法完成握手。请删除此项，并在「+ 本机 ACP」中选择 Antigravity (agy acp)（agy.exe acp）")
	}
	if isPiCLISpec(command, args) {
		ver, err := probePiCLI(context.Background(), command, cwd)
		if err != nil {
			return corelib.MaclawLLMTestResult{}, err
		}
		return corelib.MaclawLLMTestResult{
			Message:           fmt.Sprintf("Pi CLI 就绪（v%s，复用本机已登录身份）", ver),
			VisionProbeStatus: string(visionProbeInconclusive),
		}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), localACPProbeTimeout)
	defer cancel()
	res, err := probeLocalACPTarget(ctx, command, args, cwd, nil)
	if err != nil {
		return corelib.MaclawLLMTestResult{}, err
	}
	msg := "ACP 握手成功（复用本机已登录身份）"
	if pv, ok := res["protocol_version"]; ok && pv != nil {
		msg = fmt.Sprintf("ACP 握手成功（protocolVersion=%v，复用本机已登录身份）", pv)
	}
	return corelib.MaclawLLMTestResult{
		Message:           msg,
		VisionProbeStatus: string(visionProbeInconclusive),
	}, nil
}
