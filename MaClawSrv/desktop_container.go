package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

func init() {
	agentservice.DesktopWeb = desktopBotWeb
	agentservice.FinishDesktopRound = finishDesktopRound
	desktopMemoryPressured = readDesktopMemoryPressure
	agentservice.RememberDesktopOutputContract = noteParsedDeliverableContract
	agentservice.BeginDesktopDeliverableExtraction = noteDesktopExtractionPending
	agentservice.DesktopFinishSentence = desktopFinishSentence
	agentservice.DesktopRoomSayMissing = desktopRoomSayMissing
	agentservice.DesktopStopCause = desktopStopCauseForRun
	agentservice.DesktopTurnNeedsFinish = func(runID string) bool {
		if desktopDeclaredOutcome(runID) != "" {
			return false
		}
		// A plain reply never touched the desktop. Forcing finish there
		// turns the chat into a partial task.
		desktopRecStateMu.Lock()
		steps := desktopRecRunSteps[strings.TrimSpace(runID)]
		desktopRecStateMu.Unlock()
		return steps
	}
}

// desktopRemoteFile is set by tests. Production asks Hub, which asks the
// Docker service that owns the user's desktop.
var desktopRemoteFile func(ctx context.Context, tenantID, userID, action, filePath, content, oldString, newString string) (string, error)

// desktopRemoteBash is set by tests. Production runs the command in the container.
var desktopRemoteBash func(ctx context.Context, tenantID, userID, command string) (string, error)

// desktopRemoteHTTP is set by tests. Production fetches through the container network.
var desktopRemoteHTTP func(ctx context.Context, tenantID, userID, rawURL string) (string, int, string, error)

func desktopBotWeb(ctx context.Context, tenantID, userID, kind, query, rawURL string, maxChars int) (string, error) {
	switch kind {
	case "search":
		return desktopBotSearch(ctx, tenantID, userID, query)
	case "fetch":
		return desktopBotFetch(ctx, tenantID, userID, rawURL, maxChars)
	default:
		return "", fmt.Errorf("desktop web action is invalid")
	}
}

// desktopBotSearch searches with the owner's configured engines. The
// engine list and the paid API keys live in the account configuration the
// Hub writes; see desktop_search.go.
func desktopBotSearch(ctx context.Context, tenantID, userID, query string) (string, error) {
	return desktopSearch(ctx, tenantID, userID, query)
}

func desktopBotFetch(ctx context.Context, tenantID, userID, rawURL string, maxChars int) (string, error) {
	rawURL, err := desktop.PublicURL(rawURL)
	if err != nil {
		return "", err
	}
	body, status, kind, err := desktopContainerHTTP(ctx, tenantID, userID, rawURL)
	if err != nil {
		return "", err
	}
	text := body
	if desktop.LooksLikeHTML(kind, body) {
		text = desktop.HTMLText(body)
	}
	if maxChars <= 0 {
		maxChars = 16384
	}
	if len(text) > maxChars {
		text, _ = desktop.CapHead(text, maxChars)
	}
	return fmt.Sprintf("URL: %s\nStatus: %d\n\n%s", rawURL, status, text), nil
}

// desktopRemoteProxyMode is set by tests. Production asks Hub.
var desktopRemoteProxyMode func(ctx context.Context, tenantID, userID string) (DesktopProxyMode, error)

// desktopProxyModeText answers action=proxy_mode. It only reads: switching
// the proxy is the person's decision in Settings, never the bot's.
func desktopProxyModeText(ctx context.Context, tenantID, userID string) (string, error) {
	var (
		mode DesktopProxyMode
		err  error
	)
	switch {
	case desktopRemoteProxyMode != nil:
		mode, err = desktopRemoteProxyMode(ctx, tenantID, userID)
	default:
		client := desktopHubClientFromEnv()
		if client == nil {
			return "", fmt.Errorf("this bot's desktop is the person's cloud desktop, and the connection is not configured")
		}
		mode, err = client.ProxyMode(ctx, tenantID, userID)
	}
	if err != nil {
		return "", err
	}
	meaning := map[string]string{
		"proxy":  "all traffic goes through the overseas proxy",
		"direct": "all traffic goes out directly from the desktop host",
		"smart":  "mainland China sites (jd.com, taobao, baidu, ...) go direct, everything else through the proxy",
	}[mode.Mode]
	text := fmt.Sprintf("Desktop network mode: %s (%s).", mode.Mode, meaning)
	if mode.Locked {
		text += " The administrator locked this setting."
	}
	return text + " Only the person can change it (Desktop Bot > Settings > Network); ask them if a site needs a different route.", nil
}

// desktopWakeRetryBudget is how long a fetch waits out a warm start.
// Fetch and search do not start the GUI; they only retry a 503 that says
// the machine is already waking.
var (
	desktopWakeRetryBudget = 60 * time.Second
	desktopWakeRetryGap    = 2 * time.Second
)

func desktopContainerHTTP(ctx context.Context, tenantID, userID, rawURL string) (string, int, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := time.Now().Add(desktopWakeRetryBudget)
	var body, kind string
	var status int
	var err error
	for {
		body, status, kind, err = desktopContainerHTTPCall(ctx, tenantID, userID, rawURL)
		if err == nil || !desktopbot.IsWaking(err) || time.Now().After(deadline) {
			break
		}
		timer := time.NewTimer(desktopWakeRetryGap)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", 0, "", ctx.Err()
		case <-timer.C:
		}
	}
	if err != nil && (desktopbot.IsWaking(err) || desktopbot.IsDesktopAsleep(err)) {
		return "", 0, "", desktopbot.AsWakeFault(err)
	}
	return body, status, kind, err
}

func desktopContainerHTTPCall(ctx context.Context, tenantID, userID, rawURL string) (string, int, string, error) {
	if desktopRemoteHTTP != nil {
		return desktopRemoteHTTP(ctx, tenantID, userID, rawURL)
	}
	if client := desktopHubClientFromEnv(); client != nil {
		return client.HTTP(ctx, tenantID, userID, rawURL)
	}
	return "", 0, "", fmt.Errorf("this bot's desktop is the person's cloud desktop, and the connection is not configured")
}

func operateDesktopContainer(ctx context.Context, scope agentruntime.Scope, action string, args map[string]any) (string, error) {
	switch action {
	case "file_read", "file_write", "file_edit", "file_list":
		return desktopContainerFile(ctx, scope, action, args)
	case "bash":
		ctx = context.WithValue(ctx, desktopNeedsScreenKey{}, desktopBashNeedsScreen(args))
		names := desktopBashSecretNames(args)
		if desktopLongJobInternal(ctx) {
			names = desktopBashSecretsOnContext(ctx)
		}
		text, err := desktopContainerBashSecrets(ctx, scope, desktopArg(args, "command"), names)
		if err != nil {
			if strings.TrimSpace(text) == "" {
				return "", err
			}
			return "", fmt.Errorf("%s", strings.TrimSpace(text))
		}
		return text, nil
	default:
		return "", fmt.Errorf("%s", desktopbot.DesktopActionInvalid)
	}
}

func desktopContainerFile(ctx context.Context, scope agentruntime.Scope, action string, args map[string]any) (string, error) {
	if !desktopRunSessionCapabilities(scope).SupportsContainerFile {
		return "", fmt.Errorf("this desktop session does not support container file actions; use app_open, app_probe, app_run, window, or computer actions instead")
	}
	wire := strings.TrimPrefix(action, "file_")
	filePath := desktopArg(args, "path")
	if wire == "list" && filePath == "" {
		filePath = desktop.ContainerHome
	}
	resolved, err := desktop.ContainerPath(filePath)
	if err != nil {
		return "", fmt.Errorf("desktop %s rejected the path: %w", action, err)
	}
	if err := desktopPathConfined(scope, resolved); err != nil {
		return "", err
	}
	content := desktopRawArg(args, "content")
	oldString := desktopRawArg(args, "old_string")
	newString := desktopRawArg(args, "new_string")
	if wire == "write" {
		if _, ok := args["content"].(string); !ok {
			return "", fmt.Errorf("%s", desktopbot.FileWriteNeedsContent)
		}
		if len(content) > desktop.FileContentMax {
			return "", fmt.Errorf("%s", desktopbot.FileTooLarge)
		}
	}
	if wire == "edit" {
		if oldString == "" {
			return "", fmt.Errorf("%s", desktopbot.FileEditNeedsOld)
		}
	}
	if desktopRemoteFile != nil {
		return desktopRemoteFile(ctx, scope.TenantID, scope.UserID, wire, resolved, content, oldString, newString)
	}
	if client := desktopHubClientFromEnv(); client != nil {
		return client.File(ctx, scope.TenantID, scope.UserID, wire, resolved, content, oldString, newString)
	}
	if err := refuseLocalDesktop(ctx); err != nil {
		return "", err
	}
	return desktopLocalFile(ctx, wire, resolved, content, oldString, newString)
}

func desktopContainerBash(ctx context.Context, scope agentruntime.Scope, command string) (string, error) {
	return desktopContainerBashSecrets(ctx, scope, command, nil)
}

func desktopContainerBashSecrets(ctx context.Context, scope agentruntime.Scope, command string, names []string) (string, error) {
	if !desktopRunSessionCapabilities(scope).SupportsBash {
		return "", fmt.Errorf("this desktop session does not support container bash; use app_open, app_probe, app_run, window, or computer actions instead")
	}
	if err := desktopBashConfined(scope, command); err != nil {
		return "", err
	}
	// Validate the model's command before any secret file exists.
	if _, err := desktop.BashArgs(desktopContainerName(), command); err != nil {
		return "", fmt.Errorf("desktop bash rejected the command: %w", err)
	}
	secrets := desktopSecretsNamed(scope, names)
	wrapped, path, err := desktopStageSecretEnv(ctx, scope, command, secrets)
	if err != nil {
		return "", err
	}
	text, err := desktopRunContainerBash(ctx, scope, wrapped)
	if err != nil && path != "" {
		desktopRemoveSecretFile(ctx, scope, path)
		err = errors.New(desktopScrubSecrets(err.Error(), secrets))
	}
	return desktopScrubSecrets(text, secrets), err
}

func desktopRunContainerBash(ctx context.Context, scope agentruntime.Scope, command string) (string, error) {
	if desktopRemoteBash != nil {
		return desktopRemoteBash(ctx, scope.TenantID, scope.UserID, strings.TrimSpace(command))
	}
	if client := desktopHubClientFromEnv(); client != nil {
		return client.Bash(ctx, scope.TenantID, scope.UserID, strings.TrimSpace(command))
	}
	if err := refuseLocalDesktop(ctx); err != nil {
		return "", err
	}
	return desktopLocalBash(ctx, command)
}

func desktopRemoveSecretFile(ctx context.Context, scope agentruntime.Scope, path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	_, _ = desktopRunContainerBash(ctx, scope, "rm -f "+bashSingleQuote(path))
}

// desktopStageSecretEnv writes the named secrets to a 0600 file and wraps the
// command so the shell sources that file, deletes it, runs the command, and
// unsets the names. The values are not part of the process command line.
// The unset is the next line, not a "; " glued to the command: a trailing
// "&", a heredoc terminator, or a "#" comment would otherwise swallow or
// reject the cleanup. A background child started by the command keeps the
// environment it inherited; unset in this shell does not reach that child.
// path is empty when nothing was written. A command that already contains a
// value is refused before the file exists.
func desktopStageSecretEnv(ctx context.Context, scope agentruntime.Scope, command string, secrets map[string]string) (string, string, error) {
	if len(secrets) == 0 {
		return command, "", nil
	}
	var body strings.Builder
	var names []string
	for name, value := range secrets {
		if !desktopbot.ValidSecretName(name) || value == "" {
			continue
		}
		if strings.Contains(command, value) {
			return "", "", fmt.Errorf("the command would put a secret on the process command line")
		}
		body.WriteString(name)
		body.WriteByte('=')
		body.WriteString(bashSingleQuote(value))
		body.WriteByte('\n')
		names = append(names, name)
	}
	if body.Len() == 0 {
		return command, "", nil
	}
	sort.Strings(names)
	path := desktopSecretEnvPath(scope)
	if _, err := desktopContainerFile(ctx, scope, "file_write", map[string]any{"path": path, "content": body.String()}); err != nil {
		return "", "", err
	}
	quoted := bashSingleQuote(path)
	wrapped := "chmod 0600 " + quoted + "; set -a; . " + quoted + "; set +a; rm -f " + quoted + "\n" + command + "\n__mc_st=$?\nunset " + strings.Join(names, " ") + "\nexit $__mc_st"
	return wrapped, path, nil
}

type desktopBashSecretsCtxKey struct{}

// withoutDesktopBashSecrets drops names staged for the user's command.
// Later polls on the same call must not write the secret file again.
func withoutDesktopBashSecrets(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, desktopBashSecretsCtxKey{}, []string{})
}

func withDesktopBashSecrets(ctx context.Context, names []string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	clean := desktopNormalizeSecretNames(names)
	if len(clean) == 0 {
		return ctx
	}
	return context.WithValue(ctx, desktopBashSecretsCtxKey{}, clean)
}

func desktopBashSecretsOnContext(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	names, _ := ctx.Value(desktopBashSecretsCtxKey{}).([]string)
	return append([]string(nil), names...)
}

func desktopBashSecretNames(args map[string]any) []string {
	if args == nil {
		return nil
	}
	switch raw := args["secrets"].(type) {
	case []string:
		return desktopNormalizeSecretNames(raw)
	case []any:
		var names []string
		for _, item := range raw {
			names = append(names, fmt.Sprint(item))
		}
		return desktopNormalizeSecretNames(names)
	case string:
		if strings.TrimSpace(raw) == "" {
			return nil
		}
		return desktopNormalizeSecretNames(strings.Split(raw, ","))
	default:
		return nil
	}
}

func desktopNormalizeSecretNames(names []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, name := range names {
		name = strings.ToUpper(strings.TrimSpace(name))
		if !desktopbot.ValidSecretName(name) || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func desktopSecretsNamed(scope agentruntime.Scope, names []string) map[string]string {
	names = desktopNormalizeSecretNames(names)
	if len(names) == 0 {
		return nil
	}
	all := desktopSecretsForScope(scope)
	out := map[string]string{}
	for _, name := range names {
		if value := all[name]; value != "" {
			out[name] = value
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func desktopSecretEnvPath(scope agentruntime.Scope) string {
	_, bot := desktop.SplitDesktopUser(scope.UserID)
	if bot == "" {
		bot = desktopBotOfInstance(scope.InstanceID)
	}
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	name := ".maclaw-secret-" + hex.EncodeToString(buf[:])
	if bot == "" {
		return "/tmp/" + name
	}
	return "/home/desktop/work/" + desktopWorkdirSafe.ReplaceAllString(bot, "_") + "/" + name
}

func desktopLocalFile(ctx context.Context, action, filePath, content, oldString, newString string) (string, error) {
	container := desktopContainerName()
	switch action {
	case "read":
		return desktopLocalOutput(ctx, desktop.FileReadArgs(container, filePath, desktop.FileReadMax), nil)
	case "bytes":
		return desktopLocalOutput(ctx, desktop.FileBytesArgs(container, filePath, desktop.FileBytesMax), nil)
	case "list":
		return desktopLocalOutput(ctx, desktop.FileListArgs(container, filePath), nil)
	case "write":
		text, err := desktopLocalOutput(ctx, desktop.FileWriteArgs(container, filePath), strings.NewReader(content))
		if err != nil {
			return text, err
		}
		return fmt.Sprintf("Wrote %s (%d bytes).", filePath, len(content)), nil
	case "edit":
		current, err := desktopLocalOutput(ctx, desktop.FileReadArgs(container, filePath, desktop.FileContentMax), nil)
		if err != nil {
			return current, err
		}
		if len(current) > desktop.FileContentMax {
			return "", fmt.Errorf("%s", desktopbot.FileTooLarge)
		}
		next, err := desktop.ApplyEdit(current, oldString, newString)
		if err != nil {
			return "", err
		}
		if _, err := desktopLocalOutput(ctx, desktop.FileWriteArgs(container, filePath), strings.NewReader(next)); err != nil {
			return "", err
		}
		return fmt.Sprintf("Updated %s.", filePath), nil
	default:
		return "", fmt.Errorf("%s", desktopbot.DesktopActionInvalid)
	}
}

func desktopLocalBash(ctx context.Context, command string) (string, error) {
	args, err := desktop.BashArgs(desktopContainerName(), command)
	if err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, desktop.BashBudget)
	defer cancel()
	text, exitCode, err := desktopLocalCommand(ctx, args)
	if err != nil {
		if ctx.Err() != nil {
			return desktop.ProgramOutput(text, exitCode, true), nil
		}
		return "", err
	}
	return desktop.ProgramOutput(text, exitCode, false), nil
}

func desktopLocalCommand(ctx context.Context, args []string) (string, int, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	out, err := cmd.CombinedOutput()
	text := string(out)
	if err == nil {
		return text, 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return text, exitErr.ExitCode(), nil
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		trimmed = err.Error()
	}
	return trimmed, 0, fmt.Errorf("%s", trimmed)
}

func desktopLocalOutput(ctx context.Context, args []string, stdin *strings.Reader) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	if stdin != nil {
		cmd.Stdin = stdin
	}
	out, err := cmd.CombinedOutput()
	text := string(out)
	if err != nil {
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			trimmed = err.Error()
		}
		return trimmed, fmt.Errorf("%s", trimmed)
	}
	return text, nil
}

func desktopRawArg(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	value, _ := args[key].(string)
	return value
}
