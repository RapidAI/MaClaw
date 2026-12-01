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
	BlockHooks bool
}

// Result is one protocol dialogue. Transcript is stable across identical runs.
type Result struct {
	Tools      []plugin.ToolInfo
	CallOK     bool
	CallText   string
	Denied     bool
	Transcript string
}

// Run copies the source into a temp module, compiles a temp executable, and
// exchanges list_tools plus one call. A deny timeout does not deny. A rewrite
// timeout keeps the original text. The child is killed before Run returns.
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
	dataDir := filepath.Join(stage, "data")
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
	return talk(ctx, bin, dataDir, man, opt)
}

func talk(ctx context.Context, bin, dataDir string, man *plugin.PluginManifest, opt Options) (Result, error) {
	cmd := exec.CommandContext(ctx, bin)
	cmd.Dir = dataDir
	cmd.Env = childEnv(man, dataDir, opt.BlockHooks)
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
	var lines []string
	session := plugin.NewSession(stdout, stdin, func(string) {}, nil)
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
	var out Result
	out.Tools = list.Tools
	if granted(opt.Grants, "tool.deny") {
		resp, err := request(ctx, session, plugin.ProtocolMessage{
			ID: "decide-1", Method: "hook_decide", Name: toolName, Args: args, Event: ev,
		}, hookWait)
		if err == nil && resp.Deny != nil && *resp.Deny {
			out.Denied = true
			lines = append(lines, "hook_decide deny")
			lines = append(lines, "supervisor unregistered")
			out.Transcript = strings.Join(lines, "\n") + "\n"
			_, _ = request(ctx, session, plugin.ProtocolMessage{ID: "stop-1", Method: "shutdown"}, hookWait)
			return out, nil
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
		ID: "call-1", Method: "call_tool", Name: toolName, Args: args,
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
			text = resp.Text
		}
	}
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

func childEnv(man *plugin.PluginManifest, dataDir string, block bool) []string {
	env := append([]string{}, plugin.RuntimeEnvForTest(man)...)
	env = append(env, "MACLAW_PLUGIN_DATA="+dataDir)
	if block {
		env = append(env, "MACLAW_PLUGIN_SETTING_delay=block")
	}
	return env
}
