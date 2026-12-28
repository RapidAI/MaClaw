// Package sandbox builds a plugin outside the running GUI and talks to it.
// The child is not registered with GoModuleSupervisor.
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/plugin"
)

const hookWait = 2 * time.Second

// Options selects the source directory and which advanced grants the fake host holds.
// Grants may be empty. BlockHooks makes deny and result-rewrite sleep past hookWait.
type Options struct {
	Dir        string
	Grants     []string
	Tool       string
	Args       map[string]any
	Command    string
	CommandArg string
	BlockHooks bool
}

// Result is one protocol dialogue. Transcript is stable across identical runs.
type Result struct {
	Tools             []plugin.ToolInfo
	Commands          []plugin.CommandInfo
	CallOK            bool
	CallText          string
	CommandText       string
	AdditionalContext string
	ProgressEvents    []string
	Denied            bool
	Asked             bool
	AskReason         string
	UIPort            int
	Transcript        string
}

// Run copies the source into a temp module, compiles a temp executable, and
// exchanges list_tools, optional commands, host_call KV, hooks, and one call.
// A deny timeout does not deny. A rewrite timeout keeps the original text.
// The child is killed before Run returns.
func Run(ctx context.Context, opt Options) (Result, error) {
	dir := strings.TrimSpace(opt.Dir)
	if dir == "" {
		return Result{}, fmt.Errorf("plugintest: -dir is required")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Result{}, err
	}
	stage, err := os.MkdirTemp("", "maclaw-plugintest-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(stage)
	src := filepath.Join(stage, "src")
	if err := plugin.CopySourceTree(abs, src); err != nil {
		return Result{}, err
	}
	dataDir := filepath.Join(src, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return Result{}, err
	}
	var man *plugin.PluginManifest
	var spec *plugin.GoModuleSpec
	sdkAPI := ""
	if parsed, err := plugin.ParseManifestFile(filepath.Join(src, "plugin.yaml")); err == nil {
		man = parsed
		spec = parsed.GoModule
		sdkAPI = parsed.SDKAPI
	} else if !errors.Is(err, os.ErrNotExist) {
		return Result{}, err
	}
	if _, err := plugin.Compile(ctx, plugin.CompileOptions{
		Root:   src,
		Spec:   spec,
		SDKAPI: sdkAPI,
	}); err != nil {
		return Result{}, err
	}
	bin := filepath.Join(src, "bin", plugin.SidecarBinaryName())
	return talk(ctx, bin, src, dataDir, man, opt)
}

func talk(ctx context.Context, bin, root, dataDir string, man *plugin.PluginManifest, opt Options) (Result, error) {
	cmd := exec.CommandContext(ctx, bin)
	cmd.Dir = dataDir
	cmd.Env = childEnv(root, man, dataDir, opt.BlockHooks)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return Result{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return Result{}, err
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()
	var (
		lines      []string
		progressMu sync.Mutex
		progress   []string
		uiPort     int
		uiMu       sync.Mutex
	)
	session := plugin.NewSession(stdout, stdin, func(string) {}, func(port int) {
		uiMu.Lock()
		uiPort = port
		uiMu.Unlock()
	})
	session.SetProgressHandler(func(_ string, text string, _ int) {
		if strings.TrimSpace(text) == "" {
			return
		}
		progressMu.Lock()
		progress = append(progress, text)
		progressMu.Unlock()
	})
	session.SetHostCallHandler(func(_ context.Context, req plugin.ProtocolMessage) plugin.ProtocolMessage {
		switch strings.ToLower(strings.TrimSpace(req.Action)) {
		case "kv.get":
			v, ok, err := plugin.KVGet(root, req.Key)
			if err != nil {
				return plugin.ProtocolMessage{OK: false, Error: err.Error()}
			}
			return plugin.ProtocolMessage{OK: true, Found: ok, Text: string(v)}
		case "kv.set":
			if err := plugin.KVSet(root, req.Key, []byte(req.Text)); err != nil {
				return plugin.ProtocolMessage{OK: false, Error: err.Error()}
			}
			return plugin.ProtocolMessage{OK: true}
		case "kv.delete":
			if err := plugin.KVDelete(root, req.Key); err != nil {
				return plugin.ProtocolMessage{OK: false, Error: err.Error()}
			}
			return plugin.ProtocolMessage{OK: true}
		case "kv.list":
			items, err := plugin.KVList(root, req.Prefix, req.Limit)
			if err != nil {
				return plugin.ProtocolMessage{OK: false, Error: err.Error()}
			}
			return plugin.ProtocolMessage{OK: true, Items: items}
		case "notify":
			return plugin.ProtocolMessage{OK: true}
		case "session.info":
			return plugin.ProtocolMessage{OK: true, Data: map[string]any{"session_id": "plugintest", "workspace": root, "project_dir": root}}
		case "inject_context":
			if !granted(opt.Grants, "session.context") {
				return plugin.ProtocolMessage{OK: false, Error: "permission session.context required"}
			}
			return plugin.ProtocolMessage{OK: true}
		default:
			return plugin.ProtocolMessage{OK: false, Error: "unknown host_call action"}
		}
	})

	list, err := request(ctx, session, plugin.ProtocolMessage{ID: "list-1", Method: "list_tools"}, 10*time.Second)
	if err != nil {
		return Result{}, err
	}
	if !list.OK || len(list.Tools) == 0 {
		return Result{}, fmt.Errorf("list_tools not ok")
	}
	names := make([]string, 0, len(list.Tools))
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	lines = append(lines, "list_tools ok "+strings.Join(names, ","))

	var out Result
	out.Tools = list.Tools
	out.Commands = list.Commands
	if len(list.Commands) > 0 {
		cmdNames := make([]string, 0, len(list.Commands))
		for _, c := range list.Commands {
			cmdNames = append(cmdNames, c.Name)
		}
		lines = append(lines, "list_commands ok "+strings.Join(cmdNames, ","))
	}

	if targetCmd := strings.TrimSpace(opt.Command); targetCmd != "" {
		cmdResp, cmdErr := request(ctx, session, plugin.ProtocolMessage{
			ID: "cmd-1", Method: "run_command", Name: targetCmd, Text: opt.CommandArg, SessionID: "plugintest", Workspace: root,
		}, 10*time.Second)
		if cmdErr != nil {
			return out, cmdErr
		}
		if !cmdResp.OK {
			return out, fmt.Errorf("run_command: %s", cmdResp.Error)
		}
		out.CommandText = cmdResp.Text
		lines = append(lines, "run_command ok "+cmdResp.Text)
	}

	toolName := strings.TrimSpace(opt.Tool)
	var chosen plugin.ToolInfo
	if toolName == "" {
		chosen = list.Tools[0]
		toolName = chosen.Name
	} else {
		for _, tool := range list.Tools {
			if tool.Name == toolName {
				chosen = tool
				break
			}
		}
	}
	ev := &plugin.HookEvent{Name: "pre_tool_call", Phase: "pre", Tool: toolName}
	if _, err := request(ctx, session, plugin.ProtocolMessage{ID: "hook-pre", Method: "hook_event", Event: ev}, hookWait); err == nil {
		lines = append(lines, "hook_event ok pre_tool_call")
	}
	args := map[string]any{}
	if opt.Args != nil {
		for k, v := range opt.Args {
			args[k] = v
		}
	} else if requiresText(chosen) {
		args["text"] = "ping"
	}
	if granted(opt.Grants, "tool.deny") {
		resp, err := request(ctx, session, plugin.ProtocolMessage{
			ID: "decide-1", Method: "hook_decide", Name: toolName, Args: args, Event: ev,
		}, hookWait)
		if err == nil {
			decision := strings.ToLower(strings.TrimSpace(resp.Decision))
			if decision == "" && resp.Deny != nil && *resp.Deny {
				decision = "deny"
			}
			if decision == "deny" {
				out.Denied = true
				lines = append(lines, "hook_decide deny")
				lines = append(lines, "supervisor unregistered")
				out.Transcript = strings.Join(lines, "\n") + "\n"
				_, _ = request(ctx, session, plugin.ProtocolMessage{ID: "stop-1", Method: "shutdown"}, hookWait)
				return out, nil
			}
			if decision == "ask" {
				out.Asked = true
				out.AskReason = resp.Reason
				lines = append(lines, "hook_decide ask")
				lines = append(lines, "supervisor unregistered")
				out.Transcript = strings.Join(lines, "\n") + "\n"
				_, _ = request(ctx, session, plugin.ProtocolMessage{ID: "stop-1", Method: "shutdown"}, hookWait)
				return out, nil
			}
		}
	}
	if granted(opt.Grants, "tool.rewrite_args") {
		resp, err := request(ctx, session, plugin.ProtocolMessage{
			ID: "rewrite-args-1", Method: "hook_rewrite_args", Name: toolName, Args: args, Event: ev,
		}, hookWait)
		if err == nil && resp.OK && resp.Args != nil {
			args = resp.Args
		}
	}
	call, err := request(ctx, session, plugin.ProtocolMessage{
		ID: "call-1", Method: "call_tool", Name: toolName, Args: args, SessionID: "plugintest", Workspace: root,
	}, 30*time.Second)
	if err != nil {
		return out, err
	}
	if !call.OK {
		return out, fmt.Errorf("call_tool: %s", call.Error)
	}
	text := call.Text
	if granted(opt.Grants, "tool.rewrite_result") {
		resp, err := request(ctx, session, plugin.ProtocolMessage{
			ID: "rewrite-result-1", Method: "hook_rewrite_result", Name: toolName, Text: text,
			Event: &plugin.HookEvent{Name: "post_tool_call", Phase: "post", Tool: toolName, Outcome: "ok"},
		}, hookWait)
		if err == nil && resp.OK {
			if resp.Text != "" {
				text = resp.Text
			}
			out.AdditionalContext = resp.AdditionalContext
		}
	}
	progressMu.Lock()
	out.ProgressEvents = append([]string(nil), progress...)
	progressMu.Unlock()
	uiMu.Lock()
	out.UIPort = uiPort
	uiMu.Unlock()
	out.CallOK = true
	out.CallText = text
	lines = append(lines, "call_tool ok "+text)
	lines = append(lines, "supervisor unregistered")
	out.Transcript = strings.Join(lines, "\n") + "\n"
	_, _ = request(ctx, session, plugin.ProtocolMessage{ID: "stop-1", Method: "shutdown"}, hookWait)
	return out, nil
}

func request(ctx context.Context, session *plugin.Session, msg plugin.ProtocolMessage, wait time.Duration) (plugin.ProtocolMessage, error) {
	cctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	return session.Request(cctx, msg)
}

func granted(grants []string, name string) bool {
	for _, grant := range grants {
		if grant == name {
			return true
		}
	}
	return false
}

func requiresText(tool plugin.ToolInfo) bool {
	for _, name := range tool.Required {
		if name == "text" {
			return true
		}
	}
	return tool.Name == "echo"
}

func childEnv(root string, man *plugin.PluginManifest, dataDir string, block bool) []string {
	env := append([]string{}, plugin.RuntimeEnvForTest(man)...)
	if root != "" && man != nil && len(man.SettingsSchema) > 0 {
		seen := make(map[string]bool, len(env))
		for _, kv := range env {
			if idx := strings.IndexByte(kv, '='); idx > 0 {
				seen[kv[:idx]] = true
			}
		}
		for _, f := range man.SettingsSchema {
			key := "MACLAW_PLUGIN_SETTING_" + f.Key
			if !seen[key] && f.Default != "" {
				env = append(env, key+"="+f.Default)
			}
		}
	}
	env = append(env, "MACLAW_PLUGIN_DATA="+dataDir)
	if block {
		env = append(env, "MACLAW_PLUGIN_SETTING_delay=block")
	}
	return env
}
