package plugin

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// LiveCommand is one slash command exported by a running sidecar.
type LiveCommand struct {
	PluginID string      `json:"plugin_id"`
	Command  CommandInfo `json:"command"`
}

// HostSessionInfo is read-only session metadata returned to sidecars via host_call session.info.
type HostSessionInfo struct {
	SessionID  string
	Workspace  string
	ProjectDir string
}

// HostServiceCallbacks wires host-side actions that sidecars can invoke via host_call.
type HostServiceCallbacks struct {
	Notify        func(pluginName, level, title, text string)
	SessionInfo   func(sessionID string) HostSessionInfo
	InjectContext func(pluginName, sessionID, text string) error
	OnLifecycle   func(pluginName string)
}

// CallToolOptions carries optional per-call metadata and streaming progress sink.
type CallToolOptions struct {
	SessionID  string
	Workspace  string
	OnProgress func(text string, percent int)
}

const (
	maxAdditionalContext = 4 * 1024
	maxInjectContext     = 2 * 1024
	maxSteerMessage      = 2 * 1024
	commandRunTimeout    = 30 * time.Second
)

// SetHostServices configures host-side callbacks for sidecar reverse RPCs and lifecycle invalidation.
func (s *GoModuleSupervisor) SetHostServices(cb HostServiceCallbacks) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.hostServices = cb
	s.mu.Unlock()
}

func (s *GoModuleSupervisor) notifyLifecycle(name string) {
	if s == nil || name == "" {
		return
	}
	s.mu.Lock()
	fn := s.hostServices.OnLifecycle
	s.mu.Unlock()
	if fn != nil {
		fn(name)
	}
}

// LiveCommands lists every slash command across all running sidecars in deterministic plugin-id order.
func (s *GoModuleSupervisor) LiveCommands() []LiveCommand {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.live))
	for name := range s.live {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]LiveCommand, 0)
	for _, name := range names {
		lp := s.live[name]
		if lp == nil {
			continue
		}
		for _, cmd := range lp.Commands {
			out = append(out, LiveCommand{PluginID: name, Command: cmd})
		}
	}
	return out
}

// Commands returns the registered slash commands for one running plugin.
func (s *GoModuleSupervisor) Commands(name string) []CommandInfo {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	lp := s.live[name]
	if lp == nil {
		return nil
	}
	return append([]CommandInfo(nil), lp.Commands...)
}

// FindCommand resolves a slash command token (without leading "/").
// Supports both "<plugin>:<command>" and bare "<command>" (first plugin in byte order wins).
func (s *GoModuleSupervisor) FindCommand(rawName string) (LiveCommand, bool) {
	token := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(rawName, "/")))
	if token == "" || s == nil {
		return LiveCommand{}, false
	}
	all := s.LiveCommands()
	if pluginID, cmdName, ok := strings.Cut(token, ":"); ok {
		for _, item := range all {
			if strings.EqualFold(item.PluginID, pluginID) && strings.EqualFold(item.Command.Name, cmdName) {
				return item, true
			}
		}
		return LiveCommand{}, false
	}
	for _, item := range all {
		if strings.EqualFold(item.Command.Name, token) {
			return item, true
		}
	}
	return LiveCommand{}, false
}

// RunCommand executes one plugin-registered slash command directly without an LLM turn.
func (s *GoModuleSupervisor) RunCommand(ctx context.Context, pluginID, cmdName, rawInput, sessionID, workspace string) (ProtocolMessage, error) {
	if s == nil {
		return ProtocolMessage{}, fmt.Errorf("plugin supervisor unavailable")
	}
	s.mu.Lock()
	lp := s.live[pluginID]
	s.mu.Unlock()
	if lp == nil || lp.Session == nil {
		return ProtocolMessage{}, fmt.Errorf("plugin %s is not running", pluginID)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cmdCtx, cancel := context.WithTimeout(ctx, commandRunTimeout)
	defer cancel()
	id := nextProtoID("cmd")
	started := time.Now()
	resp, err := lp.Session.Request(cmdCtx, ProtocolMessage{
		ID:        id,
		Method:    "run_command",
		Name:      cmdName,
		Text:      rawInput,
		SessionID: sessionID,
		Workspace: workspace,
	})
	status := "ok"
	if err != nil {
		status = "error"
		if ctx.Err() != nil || cmdCtx.Err() != nil {
			status = "canceled"
			cancelCtx, cancelDone := context.WithTimeout(context.Background(), 300*time.Millisecond)
			_, _ = lp.Session.Request(cancelCtx, ProtocolMessage{ID: nextProtoID("cancel"), Method: "cancel_call", CallID: id})
			cancelDone()
		}
	} else if !resp.OK {
		status = "error"
	}
	notePluginPhase(pluginLog{root: lp.Root, scope: lp.scope, name: lp.Name}, "command", status, time.Since(started).Milliseconds(), 0, 0)
	if err != nil {
		return ProtocolMessage{}, err
	}
	resp.Text = clipToolText(resp.Text)
	resp.Error = clipToolError(resp.Error)
	return resp, nil
}

// PushConfigChanged pushes live effective settings to a running sidecar without restart or recompile.
func (s *GoModuleSupervisor) PushConfigChanged(ctx context.Context, name string, settings map[string]string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	lp := s.live[name]
	s.mu.Unlock()
	if lp == nil || lp.Session == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resp, err := lp.Session.Request(reqCtx, ProtocolMessage{
		ID:       nextProtoID("cfg"),
		Method:   "config_changed",
		Settings: settings,
	})
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("config_changed failed: %s", resp.Error)
	}
	s.notifyLifecycle(name)
	return nil
}

// DecideFull asks one tool.deny holder and returns the structured allow/deny/ask outcome.
func (s *GoModuleSupervisor) DecideFull(ctx context.Context, name, toolName string, args map[string]any) (DecideOutcome, error) {
	resp, ok, err := s.grantedRequest(ctx, name, "tool.deny", ProtocolMessage{
		Method: "hook_decide", Name: toolName, Args: args,
	})
	if !ok || err != nil || !resp.OK {
		return DecideOutcome{Action: "allow"}, err
	}
	action := strings.ToLower(strings.TrimSpace(resp.Decision))
	if action == "" {
		if resp.Deny != nil && *resp.Deny {
			action = "deny"
		} else {
			action = "allow"
		}
	}
	switch action {
	case "deny", "ask", "allow":
	default:
		action = "allow"
	}
	return DecideOutcome{Action: action, Reason: clip(strings.TrimSpace(resp.Reason), 512)}, nil
}

// RewriteResultFull asks one tool.rewrite_result holder and returns rewritten text plus optional additional_context.
func (s *GoModuleSupervisor) RewriteResultFull(ctx context.Context, name, toolName, text string) (RewriteResultOutcome, error) {
	resp, ok, err := s.grantedRequest(ctx, name, "tool.rewrite_result", ProtocolMessage{
		Method: "hook_rewrite_result", Name: toolName, Text: text,
	})
	if !ok || err != nil || !resp.OK {
		return RewriteResultOutcome{}, err
	}
	out := RewriteResultOutcome{
		Text:              clipToolText(resp.Text),
		AdditionalContext: strings.TrimSpace(resp.AdditionalContext),
	}
	if len(out.AdditionalContext) > maxAdditionalContext {
		out.AdditionalContext = out.AdditionalContext[:maxAdditionalContext]
	}
	return out, nil
}

// TurnStopping asks one turn.steer holder whether the agent turn should continue with a steering message.
func (s *GoModuleSupervisor) TurnStopping(ctx context.Context, name string, ev HookEvent, assistantText string) (SteerOutcome, error) {
	if ev.Name == "" {
		ev.Name = "turn_stopping"
	}
	if ev.Phase == "" {
		ev.Phase = "stopping"
	}
	clipped := assistantText
	if len(clipped) > 16*1024 {
		clipped = clipped[:16*1024]
	}
	resp, ok, err := s.grantedRequest(ctx, name, "turn.steer", ProtocolMessage{
		Method: "hook_turn_stopping",
		Event:  &ev,
		Text:   clipped,
	})
	if !ok || err != nil || !resp.OK || !resp.Steer {
		return SteerOutcome{}, err
	}
	msg := strings.TrimSpace(resp.Text)
	if msg == "" {
		return SteerOutcome{}, nil
	}
	if len(msg) > maxSteerMessage {
		msg = msg[:maxSteerMessage]
	}
	return SteerOutcome{Steer: true, Message: msg}, nil
}

// handleHostCall executes one reverse RPC from a running sidecar.
func (s *GoModuleSupervisor) handleHostCall(lp *LivePlugin, req ProtocolMessage) ProtocolMessage {
	if lp == nil {
		return ProtocolMessage{OK: false, Error: "plugin unavailable"}
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "kv.get":
		if strings.TrimSpace(lp.Root) == "" {
			return ProtocolMessage{OK: false, Error: "kv unavailable"}
		}
		val, found, err := KVGet(lp.Root, req.Key)
		if err != nil {
			return ProtocolMessage{OK: false, Error: err.Error()}
		}
		return ProtocolMessage{OK: true, Found: found, Text: string(val)}
	case "kv.set":
		if strings.TrimSpace(lp.Root) == "" {
			return ProtocolMessage{OK: false, Error: "kv unavailable"}
		}
		if err := KVSet(lp.Root, req.Key, []byte(req.Text)); err != nil {
			return ProtocolMessage{OK: false, Error: err.Error()}
		}
		return ProtocolMessage{OK: true}
	case "kv.delete":
		if strings.TrimSpace(lp.Root) == "" {
			return ProtocolMessage{OK: false, Error: "kv unavailable"}
		}
		if err := KVDelete(lp.Root, req.Key); err != nil {
			return ProtocolMessage{OK: false, Error: err.Error()}
		}
		return ProtocolMessage{OK: true}
	case "kv.list":
		if strings.TrimSpace(lp.Root) == "" {
			return ProtocolMessage{OK: false, Error: "kv unavailable"}
		}
		items, err := KVList(lp.Root, req.Prefix, req.Limit)
		if err != nil {
			return ProtocolMessage{OK: false, Error: err.Error()}
		}
		return ProtocolMessage{OK: true, Items: items}
	case "notify":
		s.mu.Lock()
		fn := s.hostServices.Notify
		s.mu.Unlock()
		if fn != nil {
			level := strings.ToLower(strings.TrimSpace(req.Level))
			switch level {
			case "info", "success", "warning", "error":
			default:
				level = "info"
			}
			fn(lp.Name, level, clip(strings.TrimSpace(req.Title), 120), clip(strings.TrimSpace(req.Text), 512))
		}
		return ProtocolMessage{OK: true}
	case "session.info":
		s.mu.Lock()
		fn := s.hostServices.SessionInfo
		s.mu.Unlock()
		info := HostSessionInfo{SessionID: req.SessionID}
		if fn != nil {
			info = fn(req.SessionID)
		}
		return ProtocolMessage{
			OK: true,
			Data: map[string]any{
				"session_id":  info.SessionID,
				"workspace":   info.Workspace,
				"project_dir": info.ProjectDir,
			},
		}
	case "inject_context":
		if !s.HasGrant(lp.Name, "session.context") {
			return ProtocolMessage{OK: false, Error: "permission session.context required"}
		}
		text := strings.TrimSpace(req.Text)
		if text == "" {
			return ProtocolMessage{OK: false, Error: "empty context text"}
		}
		if len(text) > maxInjectContext {
			return ProtocolMessage{OK: false, Error: "inject_context exceeds 2KiB"}
		}
		s.mu.Lock()
		fn := s.hostServices.InjectContext
		s.mu.Unlock()
		if fn == nil {
			return ProtocolMessage{OK: false, Error: "inject_context unavailable"}
		}
		if err := fn(lp.Name, strings.TrimSpace(req.SessionID), text); err != nil {
			return ProtocolMessage{OK: false, Error: err.Error()}
		}
		return ProtocolMessage{OK: true}
	default:
		return ProtocolMessage{OK: false, Error: "unknown host_call action: " + action}
	}
}
