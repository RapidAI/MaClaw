package acpagent

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// RunnerConfig describes how to reach an external ACP agent.
//
// Three transports are supported: "stdio" (default) spawns Command/Args and
// speaks NDJSON over the pipes, "tcp" dials a running ACP host, and
// "localrelay" opens a stream to the local ACP host on the person's computer
// through the local bridge (DialContext).
type RunnerConfig struct {
	Transport string
	Command   string
	Args      []string
	Cwd       string
	Env       map[string]string

	Host  string
	Port  int
	Token string

	// DialContext opens the ACP stream for the "localrelay" transport. The
	// local bridge supplies it: the connection reaches the person's computer
	// through the outbound GUI link, and the local ACP token is injected on
	// that computer, never here.
	DialContext func(ctx context.Context) (net.Conn, error)

	// AutoApprove answers agent permission requests with allow_once. A
	// delegated task is an explicit operator request, so the workspace stays
	// writable; paths outside the workspace are still refused by the
	// workspace-scoped filesystem.
	AutoApprove bool

	// AuthMethod is the ACP authenticate method id used when the agent needs
	// a credential before it can create a session (for example
	// "gemini-api-key"). Empty means no authentication is attempted.
	AuthMethod string
	// AuthToken is the credential for AuthMethod. It is sent as the
	// "apiKey" params key unless AuthParams already carries one.
	AuthToken string
	// AuthParams replaces the authenticate request params. The method id is
	// added as "methodId" when the map does not carry one, and the credential
	// is added as "apiKey" when the map does not carry it either.
	AuthParams map[string]any
}

// RunResult is the outcome of one delegated ACP turn.
type RunResult struct {
	// Text is the assistant text the agent produced.
	Text string
	// ToolCalls lists the tool calls the agent reported, in order.
	ToolCalls []string
	// StopReason is the ACP stop reason of the turn.
	StopReason string
}

// DefaultRunTimeout bounds one delegated turn when the caller sets no deadline.
const DefaultRunTimeout = 30 * time.Minute

// RunTask runs one task on the external ACP agent and returns its transcript.
//
// The agent works inside cfg.Cwd: its file reads and writes are served from
// that workspace, so the changes land on the same disk the caller sees.
func RunTask(ctx context.Context, cfg RunnerConfig, task string) (RunResult, error) {
	text := strings.TrimSpace(task)
	if text == "" {
		return RunResult{}, fmt.Errorf("acpagent: empty task")
	}
	secrets := runnerSecrets(cfg)
	localRelay := isLocalRelayTransport(cfg.Transport)
	client, cleanup, err := connectRunner(ctx, cfg)
	if err != nil {
		return RunResult{}, err
	}
	defer cleanup()

	clientCaps := map[string]any{}
	if !localRelay {
		// The local-relay agent runs on the person's computer and works on
		// its own files there. This process must not advertise (or serve)
		// its filesystem to that agent.
		clientCaps["fs"] = map[string]any{"readTextFile": true, "writeTextFile": true}
	}
	initParams := InitializeParams{
		ProtocolVersion:    ProtocolVersion,
		ClientCapabilities: clientCaps,
		ClientInfo:         ImplementationInfo{Name: "maclaw", Title: "MaClaw", Version: "1"},
	}
	if token := strings.TrimSpace(cfg.Token); token != "" && !localRelay {
		// MaClaw Mode B authenticates the client during initialize. With the
		// local relay transport the token stays on the person's computer and
		// is injected there while forwarding initialize.
		initParams.AuthToken = token
	}
	initCtx, initCancel := context.WithTimeout(ctx, 30*time.Second)
	initRes, err := client.Initialize(initCtx, initParams)
	initCancel()
	if err != nil {
		return RunResult{}, fmt.Errorf("acpagent: initialize: %w", redactError(err, secrets))
	}

	// The agent lists the credential methods it accepts in the initialize
	// result. An agent that needs one refuses session/new until the client
	// authenticates, so the handshake happens before the session is opened.
	auth := newACPAuth(client, cfg, initRes.AuthMethodIDs())
	if auth.configured() && len(auth.methods()) > 0 {
		auth.authenticate(ctx)
	}

	cwd := strings.TrimSpace(cfg.Cwd)
	sessionID, err := openSession(ctx, client, cwd)
	if err != nil && auth.required(err) {
		// The agent refused the session because it is not authenticated.
		// Authenticate and try once more.
		if auth.authenticate(ctx) {
			sessionID, err = openSession(ctx, client, cwd)
		}
	}
	if err != nil {
		if auth.required(err) {
			return RunResult{}, auth.failure(err)
		}
		return RunResult{}, fmt.Errorf("acpagent: session/new: %w", redactError(err, secrets))
	}

	collector := &runCollector{}
	client.SetUpdateHandler(collector.onUpdate)

	var fs FileSystem
	if cwd != "" && !localRelay {
		fs = LocalFileSystem{Root: cwd}
	}
	decider := DenyPermission
	if cfg.AutoApprove {
		decider = AutoApprovePermission
	}
	client.SetReverseHandler(DefaultReverseHandler(fs, decider))

	stop, err := client.SessionPrompt(ctx, sessionID, []ContentBlock{{Type: "text", Text: text}})
	if err != nil {
		return RunResult{}, fmt.Errorf("acpagent: session/prompt: %w", redactError(err, secrets))
	}
	return RunResult{
		Text:       collector.text(),
		ToolCalls:  collector.toolCalls(),
		StopReason: stop,
	}, nil
}

// openSession creates one ACP session with a bounded deadline.
func openSession(ctx context.Context, client *Client, cwd string) (string, error) {
	sessionCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return client.SessionNew(sessionCtx, cwd, nil)
}

// isLocalRelayTransport reports whether kind names the local-relay transport.
func isLocalRelayTransport(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "localrelay", "local-relay", "local_relay", "relay", "bridge", "localbridge", "local_bridge":
		return true
	}
	return false
}

// connectRunner opens the transport and returns the client plus its cleanup.
func connectRunner(ctx context.Context, cfg RunnerConfig) (*Client, func(), error) {
	if isLocalRelayTransport(cfg.Transport) {
		if cfg.DialContext == nil {
			return nil, nil, fmt.Errorf("acpagent: localrelay transport needs a local bridge connection")
		}
		conn, err := cfg.DialContext(ctx)
		if err != nil {
			return nil, nil, err
		}
		client := NewClient(conn, conn)
		client.SetCloser(conn)
		return client, func() { _ = client.Close() }, nil
	}
	if strings.EqualFold(strings.TrimSpace(cfg.Transport), "tcp") {
		host := strings.TrimSpace(cfg.Host)
		if host == "" {
			host = "127.0.0.1"
		}
		if cfg.Port <= 0 {
			return nil, nil, fmt.Errorf("acpagent: tcp transport needs a port")
		}
		dialer := net.Dialer{Timeout: 10 * time.Second}
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(cfg.Port)))
		if err != nil {
			return nil, nil, err
		}
		client := NewClient(conn, conn)
		client.SetCloser(conn)
		return client, func() { _ = client.Close() }, nil
	}

	command := strings.TrimSpace(cfg.Command)
	if command == "" {
		return nil, nil, fmt.Errorf("acpagent: no ACP agent command configured")
	}
	proc, err := SpawnAgent(ctx, AgentCommand{
		Command: command,
		Args:    cfg.Args,
		Cwd:     cfg.Cwd,
		Env:     cfg.Env,
	})
	if err != nil {
		return nil, nil, err
	}
	return proc.Client, func() { _ = proc.Close() }, nil
}

// runCollector gathers the transcript of one delegated turn.
type runCollector struct {
	textParts []string
	tools     []string
}

func (c *runCollector) onUpdate(params SessionUpdateParams) {
	kind, _ := params.Update["sessionUpdate"].(string)
	switch kind {
	case "agent_message_chunk":
		if text := UpdateText(params.Update); text != "" {
			c.textParts = append(c.textParts, text)
		}
	case "tool_call":
		title, _ := params.Update["title"].(string)
		if trimmed := strings.TrimSpace(title); trimmed != "" {
			c.tools = append(c.tools, trimmed)
		}
	case "tool_call_update":
		title, _ := params.Update["title"].(string)
		status, _ := params.Update["status"].(string)
		trimmed := strings.TrimSpace(title)
		if trimmed == "" {
			return
		}
		if status != "" {
			trimmed += " " + status
		}
		c.tools = append(c.tools, trimmed)
	}
}

func (c *runCollector) text() string {
	return strings.TrimSpace(strings.Join(c.textParts, "\n"))
}

func (c *runCollector) toolCalls() []string {
	return append([]string(nil), c.tools...)
}

// UpdateText extracts the text of an ACP session/update payload.
func UpdateText(update map[string]any) string {
	content, ok := update["content"]
	if !ok {
		return ""
	}
	switch typed := content.(type) {
	case string:
		return strings.TrimSpace(typed)
	case map[string]any:
		return strings.TrimSpace(contentBlockText(typed))
	case []any:
		var parts []string
		for _, item := range typed {
			block, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if text := strings.TrimSpace(contentBlockText(block)); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n"))
	}
	return ""
}

// contentBlockText reads the text of one ACP content block.
func contentBlockText(block map[string]any) string {
	if text, ok := block["text"].(string); ok {
		return text
	}
	if resource, ok := block["resource"].(map[string]any); ok {
		if text, ok := resource["text"].(string); ok {
			return text
		}
	}
	return ""
}
