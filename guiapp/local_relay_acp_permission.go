package guiapp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/acpagent"
	"github.com/RapidAI/CodeClaw/corelib/brand"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

const (
	localACPPermissionEvent = "local-acp-permission-prompt"
	localACPPermissionDone  = "local-acp-permission-prompt-done"
)

// localACPPermissionTimeout bounds how long a permission question waits on
// this computer. The person has to answer before it; afterwards it counts as
// refused (never as allowed).
var localACPPermissionTimeout = 120 * time.Second

// localACPMaxPendingPermissions bounds how many permission dialogs one agent
// connection can have open at once, so a misbehaving agent cannot flood the
// person with popups.
const localACPMaxPendingPermissions = 8

// LocalACPPermissionOption is one selectable answer the agent offered.
type LocalACPPermissionOption struct {
	OptionID string `json:"option_id"`
	Name     string `json:"name,omitempty"`
	Kind     string `json:"kind,omitempty"`
}

// LocalACPPermissionPrompt is the local question shown for one ACP
// session/request_permission call. It never goes to the cloud.
type LocalACPPermissionPrompt struct {
	ID         string                     `json:"id"`
	TargetID   string                     `json:"target_id"`
	TargetName string                     `json:"target_name"`
	ToolName   string                     `json:"tool_name,omitempty"`
	SessionID  string                     `json:"session_id,omitempty"`
	ToolCallID string                     `json:"tool_call_id,omitempty"`
	Summary    string                     `json:"summary,omitempty"`
	Options    []LocalACPPermissionOption `json:"options"`
	BotID      string                     `json:"bot_id,omitempty"`
	BotName    string                     `json:"bot_name,omitempty"`
	RunID      string                     `json:"run_id,omitempty"`
	Caller     string                     `json:"caller,omitempty"`
	Seconds    int                        `json:"seconds"`
	CreatedAt  string                     `json:"created_at,omitempty"`
}

type localACPConnContextKey struct{}

func withLocalACPConn(ctx context.Context, conn *localACPProcessConn) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, localACPConnContextKey{}, conn)
}

func localACPConnFromContext(ctx context.Context) *localACPProcessConn {
	if ctx == nil {
		return nil
	}
	conn, _ := ctx.Value(localACPConnContextKey{}).(*localACPProcessConn)
	return conn
}

// LocalACPPermissionDecision is the answer that goes back to the agent.
type LocalACPPermissionDecision struct {
	OptionID  string
	Cancelled bool
	// Reason is "user", "timeout", "cancelled", "closed", "no_prompt",
	// "session_full_control", "full_control" or "denied".
	Reason string
}

type localACPPermissionPending struct {
	prompt LocalACPPermissionPrompt
	answer chan LocalACPPermissionDecision
	conn   *localACPProcessConn
}

var localACPPermissionState struct {
	mu      sync.Mutex
	pending map[string]localACPPermissionPending
}

var localACPPermissionSeq atomic.Uint64

func localACPNewPermissionID() string {
	return fmt.Sprintf("acp-perm-%d-%d", time.Now().UnixNano(), localACPPermissionSeq.Add(1))
}

// askLocalACPPermission shows one permission question and waits for
// AnswerLocalACPPermission. A closed context or timeout is a refusal.
func (a *App) askLocalACPPermission(ctx context.Context, p LocalACPPermissionPrompt) LocalACPPermissionDecision {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, localACPPermissionTimeout)
		defer cancel()
	}
	timeout := localACPPermissionTimeout
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 {
			timeout = remaining
		}
	}
	p.Seconds = int(timeout.Seconds())
	if p.Seconds <= 0 {
		p.Seconds = 1
	}
	if p.CreatedAt == "" {
		p.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	ch := make(chan LocalACPPermissionDecision, 1)
	conn := localACPConnFromContext(ctx)
	localACPPermissionState.mu.Lock()
	if conn != nil {
		if conn.isDenied() {
			localACPPermissionState.mu.Unlock()
			return LocalACPPermissionDecision{Cancelled: true, Reason: "denied"}
		}
		if conn.isAutoApprove() {
			localACPPermissionState.mu.Unlock()
			opt := localACPChooseAllowOption(p.Options)
			reason := "full_control"
			if conn.sessionFullControl.Load() {
				reason = "session_full_control"
			}
			return LocalACPPermissionDecision{OptionID: opt, Cancelled: opt == "", Reason: reason}
		}
	}
	if localACPPermissionState.pending == nil {
		localACPPermissionState.pending = map[string]localACPPermissionPending{}
	}
	localACPPermissionState.pending[p.ID] = localACPPermissionPending{prompt: p, answer: ch, conn: conn}
	localACPPermissionState.mu.Unlock()
	defer func() {
		localACPPermissionState.mu.Lock()
		delete(localACPPermissionState.pending, p.ID)
		localACPPermissionState.mu.Unlock()
		if a != nil {
			a.emitEvent(localACPPermissionDone, p.ID)
		}
	}()
	if a != nil {
		a.emitEvent(localACPPermissionEvent, p)
	}
	if FlashAndBeep != nil {
		FlashAndBeep()
	}
	if a != nil {
		a.notifyBotTakeoverSound()
	}
	if ShowNotification != nil {
		who := strings.TrimSpace(p.BotName)
		if who == "" {
			who = "Bot"
		}
		title := "「" + who + "」请求在本机执行操作"
		body := p.ToolName
		if strings.TrimSpace(p.Summary) != "" {
			body = p.Summary
		}
		if target := strings.TrimSpace(p.TargetName); target != "" {
			body = "[" + target + "] " + body
		}
		ShowNotification(title, trayBalloonBody(body+"，请在 "+brand.Current().DisplayName+" 窗口里允许或拒绝。"), 2)
	}
	select {
	case d := <-ch:
		return d
	case <-ctx.Done():
		reason := "closed"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			reason = "timeout"
		}
		return LocalACPPermissionDecision{Cancelled: true, Reason: reason}
	}
}

// AnswerLocalACPPermission answers one pending local ACP permission question.
// cancelled=true refuses it; otherwise optionId must be one of the options the
// agent offered.
func (a *App) AnswerLocalACPPermission(id, optionID string, cancelled bool) error {
	id = strings.TrimSpace(id)
	localACPPermissionState.mu.Lock()
	pending, ok := localACPPermissionState.pending[id]
	localACPPermissionState.mu.Unlock()
	if !ok {
		return fmt.Errorf("这个权限请求已经结束（超时或已回答）")
	}
	decision := LocalACPPermissionDecision{OptionID: strings.TrimSpace(optionID), Cancelled: cancelled, Reason: "user"}
	if !decision.Cancelled {
		if decision.OptionID == "" {
			decision.Cancelled = true
		} else {
			valid := false
			for _, opt := range pending.prompt.Options {
				if opt.OptionID == decision.OptionID {
					valid = true
					break
				}
			}
			if !valid {
				return fmt.Errorf("选项 %q 不在这个权限请求提供的选项里", decision.OptionID)
			}
		}
	}
	if decision.Cancelled {
		decision.OptionID = ""
		decision.Reason = "cancelled"
	}
	select {
	case pending.answer <- decision:
	default:
	}
	return nil
}

// AllowLocalACPSessionFullControl switches the current local ACP session to
// full control, immediately allowing the pending question and any other
// pending questions in the same session, and auto-approving all subsequent
// permission requests until that session ends.
func (a *App) AllowLocalACPSessionFullControl(id string) error {
	id = strings.TrimSpace(id)
	type resolved struct {
		ch       chan LocalACPPermissionDecision
		decision LocalACPPermissionDecision
	}
	var toSend []resolved
	var conn *localACPProcessConn
	var toolName string

	localACPPermissionState.mu.Lock()
	pending, ok := localACPPermissionState.pending[id]
	if !ok {
		localACPPermissionState.mu.Unlock()
		return fmt.Errorf("这个权限请求已经结束（超时或已回答）")
	}
	allowOpt := localACPChooseAllowOption(pending.prompt.Options)
	if allowOpt == "" {
		localACPPermissionState.mu.Unlock()
		return fmt.Errorf("这个权限请求没有可允许的选项")
	}
	conn = pending.conn
	if conn != nil && conn.isDenied() {
		localACPPermissionState.mu.Unlock()
		return fmt.Errorf("已禁止该调用方访问本机资源")
	}
	toolName = pending.prompt.ToolName
	if conn != nil {
		conn.enableSessionFullControl()
		for _, item := range localACPPermissionState.pending {
			if item.conn != conn {
				continue
			}
			opt := localACPChooseAllowOption(item.prompt.Options)
			if opt == "" {
				continue
			}
			toSend = append(toSend, resolved{
				ch:       item.answer,
				decision: LocalACPPermissionDecision{OptionID: opt, Reason: "session_full_control"},
			})
		}
	} else {
		toSend = append(toSend, resolved{
			ch:       pending.answer,
			decision: LocalACPPermissionDecision{OptionID: allowOpt, Reason: "session_full_control"},
		})
	}
	localACPPermissionState.mu.Unlock()

	if conn != nil {
		conn.audit("acp_session_full_control", toolName, "enabled", "user")
	}
	for _, item := range toSend {
		select {
		case item.ch <- item.decision:
		default:
		}
	}
	return nil
}

// settleLocalACPPermissionsFor releases pending local ACP permission questions
// for one caller when the user switches that caller's local access setting to
// full control or denied.
func settleLocalACPPermissionsFor(s localrelay.Settings, caller localrelay.Caller) {
	mode := s.FileAccess(string(caller))
	if mode != localrelay.AccessModeFull && mode != localrelay.AccessModeDenied {
		return
	}
	type resolved struct {
		ch       chan LocalACPPermissionDecision
		decision LocalACPPermissionDecision
	}
	var toSend []resolved
	localACPPermissionState.mu.Lock()
	for _, item := range localACPPermissionState.pending {
		if localrelay.CallerOf(item.prompt.Caller) != caller {
			continue
		}
		if mode == localrelay.AccessModeFull {
			opt := localACPChooseAllowOption(item.prompt.Options)
			if opt == "" {
				continue
			}
			toSend = append(toSend, resolved{
				ch:       item.answer,
				decision: LocalACPPermissionDecision{OptionID: opt, Reason: "full_control"},
			})
		} else {
			toSend = append(toSend, resolved{
				ch:       item.answer,
				decision: LocalACPPermissionDecision{Cancelled: true, Reason: "denied"},
			})
		}
	}
	localACPPermissionState.mu.Unlock()
	for _, item := range toSend {
		select {
		case item.ch <- item.decision:
		default:
		}
	}
}

// GetPendingLocalACPPermissions lists permission questions still waiting, for
// a view that mounted after they were raised.
func (a *App) GetPendingLocalACPPermissions() []LocalACPPermissionPrompt {
	localACPPermissionState.mu.Lock()
	defer localACPPermissionState.mu.Unlock()
	out := make([]LocalACPPermissionPrompt, 0, len(localACPPermissionState.pending))
	for _, p := range localACPPermissionState.pending {
		out = append(out, p.prompt)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ---- the permission gate on one stdio ACP connection ----

type localACPPermissionConfig struct {
	TargetID     string
	TargetName   string
	AllowedRoots []string
	TargetCwd    string
	AutoApprove  bool
	AccessMode   func() localrelay.AccessMode
	BotID        string
	BotName      string
	RunID        string
	Caller       string
	Timeout      time.Duration
	Ask          func(ctx context.Context, p LocalACPPermissionPrompt) LocalACPPermissionDecision
	Audit        func(ev localrelay.AuditEvent)
}

type localACPPendingPermission struct {
	prompt  LocalACPPermissionPrompt
	ids     []json.RawMessage
	started time.Time
}

// localACPProcessConn is a net.Conn over one ACP agent's stdin/stdout. It
// intercepts agent->cloud session/request_permission requests and answers
// them locally, checks session/new cwd against allowed_roots, and forwards
// every other message byte-for-byte.
type localACPProcessConn struct {
	proc *localACPProcess
	cfg  localACPPermissionConfig

	ctx     context.Context
	cancel  context.CancelFunc
	closed  chan struct{}
	closing sync.Once

	inMu  sync.Mutex
	inBuf []byte

	outMu  sync.Mutex
	outR   *io.PipeReader
	outW   *io.PipeWriter
	rawOut bool

	agentMu sync.Mutex

	permMu             sync.Mutex
	pending            map[string]*localACPPendingPermission
	sessionFullControl atomic.Bool

	release func()
}

func (c *localACPProcessConn) enableSessionFullControl() {
	if c != nil {
		c.sessionFullControl.Store(true)
	}
}

func (c *localACPProcessConn) isDenied() bool {
	if c == nil || c.cfg.AccessMode == nil {
		return false
	}
	return c.cfg.AccessMode() == localrelay.AccessModeDenied
}

func (c *localACPProcessConn) isAutoApprove() bool {
	if c == nil {
		return false
	}
	if c.cfg.AccessMode != nil {
		switch c.cfg.AccessMode() {
		case localrelay.AccessModeDenied:
			return false
		case localrelay.AccessModeFull:
			return true
		default:
			return c.sessionFullControl.Load()
		}
	}
	return c.cfg.AutoApprove || c.sessionFullControl.Load()
}

func newLocalACPProcessConn(proc *localACPProcess, cfg localACPPermissionConfig, release func()) *localACPProcessConn {
	ctx, cancel := context.WithCancel(context.Background())
	outR, outW := io.Pipe()
	c := &localACPProcessConn{
		proc:    proc,
		cfg:     cfg,
		ctx:     ctx,
		cancel:  cancel,
		closed:  make(chan struct{}),
		outR:    outR,
		outW:    outW,
		pending: map[string]*localACPPendingPermission{},
		release: release,
	}
	if c.cfg.Timeout <= 0 {
		c.cfg.Timeout = localACPPermissionTimeout
	}
	if c.cfg.Audit == nil {
		c.cfg.Audit = recordLocalRelayAudit
	}
	go c.pumpRead()
	return c
}

func (c *localACPProcessConn) isClosed() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

func (c *localACPProcessConn) writeCloudLine(line []byte) error {
	c.outMu.Lock()
	defer c.outMu.Unlock()
	if c.rawOut {
		return net.ErrClosed
	}
	_, err := c.outW.Write(line)
	return err
}

func (c *localACPProcessConn) writeAgentJSON(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	c.agentMu.Lock()
	defer c.agentMu.Unlock()
	if c.isClosed() {
		return net.ErrClosed
	}
	if _, err := c.proc.stdin.Write(raw); err != nil {
		return err
	}
	return nil
}

func (c *localACPProcessConn) pumpRead() {
	reader := bufio.NewReaderSize(c.proc.stdout, 32*1024)
	defer func() {
		_ = c.outW.CloseWithError(io.EOF)
		go c.Close()
	}()
	for {
		line, err := readLocalACPLine(reader, localrelay.MaxLine)
		if len(line) > 0 {
			if !c.handleAgentLine(line) {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func readLocalACPLine(r *bufio.Reader, max int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(chunk) > 0 {
			if len(buf)+len(chunk) > max {
				return nil, errors.New("本地 ACP 目标输出超过单行大小上限")
			}
			buf = append(buf, chunk...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == nil {
			return buf, nil
		}
		return buf, err
	}
}

// handleAgentLine processes one line from the agent. It returns false when
// the session must end (fail-closed).
func (c *localACPProcessConn) handleAgentLine(line []byte) bool {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return true
	}
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &msg); err != nil {
		c.audit("acp_protocol", "", "failed", "无法解析本地 ACP 目标的输出")
		c.failClosed(errors.New("本地 ACP 目标输出了无法解析的内容（已按安全策略结束会话）"))
		return false
	}
	var method string
	if raw, ok := msg["method"]; ok {
		_ = json.Unmarshal(raw, &method)
	}
	if method == "session/request_permission" {
		return c.handlePermissionRequest(msg)
	}
	if err := c.writeCloudLine(line); err != nil {
		return false
	}
	return true
}

// failClosed ends the session: other messages are never forwarded and the
// agent process tree is torn down.
func (c *localACPProcessConn) failClosed(cause error) {
	_ = cause
	go func() {
		_ = c.Close()
	}()
}

func (c *localACPProcessConn) handlePermissionRequest(msg map[string]json.RawMessage) bool {
	rawID, hasID := msg["id"]
	rawID = bytes.TrimSpace(rawID)
	if !hasID || len(rawID) == 0 || bytes.Equal(rawID, []byte("null")) {
		c.audit("acp_permission", "session/request_permission", "denied", "权限请求缺少 JSON-RPC id")
		c.failClosed(errors.New("本地 ACP 目标发送了没有 id 的权限请求"))
		return false
	}
	var params map[string]any
	if raw, ok := msg["params"]; ok && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			c.audit("acp_permission", "session/request_permission", "denied", "权限请求参数无法解析")
			c.failClosed(errors.New("本地 ACP 目标的权限请求参数无法解析"))
			return false
		}
	}
	sessionID := localACPAnyString(params["sessionId"])
	toolCallID := localACPAnyString(params["toolCallId"])
	toolName := localACPAnyString(params["toolName"])
	summary := ""
	if tc, ok := params["toolCall"].(map[string]any); ok {
		if id := localACPAnyString(tc["toolCallId"]); id != "" {
			toolCallID = id
		}
		title := localACPAnyString(tc["title"])
		kind := localACPAnyString(tc["kind"])
		if title != "" {
			toolName = title
		} else if toolName == "" {
			toolName = kind
		}
		summary = localACPSummarizeToolCall(tc)
	}
	if toolName == "" {
		toolName = "session/request_permission"
	}
	options := make([]LocalACPPermissionOption, 0, 4)
	if rawOpts, ok := params["options"].([]any); ok {
		for _, item := range rawOpts {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			id := strings.TrimSpace(localACPAnyString(m["optionId"]))
			if id == "" {
				continue
			}
			name := strings.TrimSpace(localACPAnyString(m["name"]))
			if name == "" {
				name = id
			}
			kind := strings.ToLower(strings.TrimSpace(localACPAnyString(m["kind"])))
			options = append(options, LocalACPPermissionOption{OptionID: id, Name: name, Kind: kind})
		}
	}
	if len(options) == 0 {
		c.audit("acp_permission", toolName, "denied", "权限请求没有提供可选项")
		if err := c.writeAgentJSON(localACPPermissionResultMessage(rawID, "", true)); err != nil {
			c.failClosed(err)
			return false
		}
		return true
	}

	// Duplicate (sessionId, toolCallId) requests while one question is open
	// join the same question instead of popping another dialog.
	key := sessionID + "\x00" + toolCallID
	if toolCallID == "" && sessionID == "" {
		key = "id:" + string(rawID)
	} else if toolCallID == "" {
		key = "id:" + string(rawID)
	}
	c.permMu.Lock()
	if existing, ok := c.pending[key]; ok {
		existing.ids = append(existing.ids, append(json.RawMessage(nil), rawID...))
		c.permMu.Unlock()
		return true
	}
	if len(c.pending) >= localACPMaxPendingPermissions {
		c.permMu.Unlock()
		c.audit("acp_permission", toolName, "denied", "同时等待的权限请求过多")
		if err := c.writeAgentJSON(localACPPermissionResultMessage(rawID, "", true)); err != nil {
			c.failClosed(err)
			return false
		}
		return true
	}
	c.permMu.Unlock()

	if c.isDenied() {
		c.audit("acp_permission", toolName, "denied", "caller_denied")
		reject := localACPChooseRejectOption(options)
		if err := c.writeAgentJSON(localACPPermissionResultMessage(rawID, reject, reject == "")); err != nil {
			c.failClosed(err)
			return false
		}
		return true
	}

	if c.isAutoApprove() {
		optionID := localACPChooseAllowOption(options)
		result := "auto_approve"
		errText := ""
		if optionID == "" {
			result = "denied"
			errText = "没有可自动批准的 allow 选项"
		}
		c.audit("acp_permission", toolName, result, errText)
		if err := c.writeAgentJSON(localACPPermissionResultMessage(rawID, optionID, optionID == "")); err != nil {
			c.failClosed(err)
			return false
		}
		return true
	}

	prompt := LocalACPPermissionPrompt{
		ID:         localACPNewPermissionID(),
		TargetID:   c.cfg.TargetID,
		TargetName: c.cfg.TargetName,
		ToolName:   toolName,
		SessionID:  sessionID,
		ToolCallID: toolCallID,
		Summary:    summary,
		Options:    options,
		BotID:      c.cfg.BotID,
		BotName:    c.cfg.BotName,
		RunID:      c.cfg.RunID,
		Caller:     c.cfg.Caller,
		Seconds:    int(c.cfg.Timeout / time.Second),
		CreatedAt:  time.Now().UTC().Format(time.RFC3339),
	}
	if prompt.Seconds <= 0 {
		prompt.Seconds = 1
	}
	entry := &localACPPendingPermission{
		prompt:  prompt,
		ids:     []json.RawMessage{append(json.RawMessage(nil), rawID...)},
		started: time.Now(),
	}
	c.permMu.Lock()
	c.pending[key] = entry
	c.permMu.Unlock()

	ask := c.cfg.Ask
	timeout := c.cfg.Timeout
	go func() {
		if ask == nil {
			c.resolvePermission(key, LocalACPPermissionDecision{Cancelled: true, Reason: "no_prompt"})
			return
		}
		ctx, cancel := context.WithTimeout(withLocalACPConn(c.ctx, c), timeout)
		defer cancel()
		decision := ask(ctx, prompt)
		c.resolvePermission(key, decision)
	}()
	return true
}

func (c *localACPProcessConn) resolvePermission(key string, decision LocalACPPermissionDecision) {
	c.permMu.Lock()
	entry, ok := c.pending[key]
	if ok {
		delete(c.pending, key)
	}
	c.permMu.Unlock()
	if !ok || entry == nil {
		return
	}
	optionID := ""
	allow := false
	if !decision.Cancelled && decision.OptionID != "" {
		for _, opt := range entry.prompt.Options {
			if opt.OptionID != decision.OptionID {
				continue
			}
			kind := strings.ToLower(strings.TrimSpace(opt.Kind))
			switch {
			case kind == acpagent.PermissionAllowOnce || kind == acpagent.PermissionAllowAlways || strings.HasPrefix(kind, "allow"):
				optionID = opt.OptionID
				allow = true
			case strings.HasPrefix(kind, "reject"):
				optionID = opt.OptionID
			}
			break
		}
	}
	if optionID == "" {
		if reject := localACPChooseRejectOption(entry.prompt.Options); reject != "" {
			optionID = reject
		}
	}
	result := "deny"
	if allow {
		result = "allow"
	}
	if decision.Reason == "timeout" {
		result = "timeout"
	} else if decision.Reason == "closed" || decision.Reason == "no_prompt" {
		result = "cancelled"
	}
	for _, id := range entry.ids {
		if err := c.writeAgentJSON(localACPPermissionResultMessage(id, optionID, optionID == "")); err != nil {
			c.failClosed(err)
			break
		}
	}
	c.audit("acp_permission", entry.prompt.ToolName, result, decision.Reason)
}

func localACPPermissionResultMessage(id json.RawMessage, optionID string, cancelled bool) map[string]any {
	outcome := map[string]any{"outcome": acpagent.PermissionOutcomeRefused}
	if !cancelled && strings.TrimSpace(optionID) != "" {
		outcome = map[string]any{
			"outcome":  acpagent.PermissionOutcomeChosen,
			"optionId": strings.TrimSpace(optionID),
		}
	}
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      json.RawMessage(id),
		"result":  map[string]any{"outcome": outcome},
	}
}

func localACPChooseAllowOption(options []LocalACPPermissionOption) string {
	for _, want := range []string{acpagent.PermissionAllowOnce, acpagent.PermissionAllowAlways} {
		for _, opt := range options {
			if strings.EqualFold(opt.Kind, want) {
				return opt.OptionID
			}
		}
	}
	for _, opt := range options {
		if strings.HasPrefix(strings.ToLower(opt.Kind), "allow") {
			return opt.OptionID
		}
	}
	return ""
}

func localACPChooseRejectOption(options []LocalACPPermissionOption) string {
	for _, want := range []string{acpagent.PermissionRejectOnce, acpagent.PermissionRejectAlways} {
		for _, opt := range options {
			if strings.EqualFold(opt.Kind, want) {
				return opt.OptionID
			}
		}
	}
	for _, opt := range options {
		if strings.HasPrefix(strings.ToLower(opt.Kind), "reject") {
			return opt.OptionID
		}
	}
	return ""
}

func localACPAnyString(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case float64:
		if t == float64(int64(t)) {
			return fmt.Sprintf("%d", int64(t))
		}
		return fmt.Sprintf("%v", t)
	case json.Number:
		return t.String()
	case bool:
		return fmt.Sprintf("%v", t)
	}
	return ""
}

func localACPSummarizeToolCall(tc map[string]any) string {
	parts := make([]string, 0, 4)
	if title := localACPAnyString(tc["title"]); title != "" {
		parts = append(parts, title)
	}
	if kind := localACPAnyString(tc["kind"]); kind != "" {
		parts = append(parts, "["+kind+"]")
	}
	if locs, ok := tc["locations"].([]any); ok {
		for _, item := range locs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if p := localACPAnyString(m["path"]); p != "" {
				parts = append(parts, p)
			}
		}
	}
	if rawInput, ok := tc["rawInput"]; ok && rawInput != nil {
		if raw, err := json.Marshal(rawInput); err == nil && len(raw) > 2 {
			parts = append(parts, clipLocalRelayText(string(raw), 240))
		}
	}
	if len(parts) == 0 {
		if id := localACPAnyString(tc["toolCallId"]); id != "" {
			parts = append(parts, id)
		}
	}
	return clipLocalRelayText(strings.Join(parts, " "), 500)
}

// ---- cloud -> agent direction ----

// Write forwards cloud requests to the agent, checking session/new cwd
// against the target's allowed_roots first.
func (c *localACPProcessConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.inMu.Lock()
	defer c.inMu.Unlock()
	if c.isClosed() {
		return 0, net.ErrClosed
	}
	c.inBuf = append(c.inBuf, p...)
	for {
		idx := bytes.IndexByte(c.inBuf, '\n')
		if idx < 0 {
			break
		}
		line := append([]byte(nil), c.inBuf[:idx+1]...)
		c.inBuf = c.inBuf[idx+1:]
		if err := c.handleCloudLine(line); err != nil {
			return 0, err
		}
	}
	if len(c.inBuf) > localrelay.MaxLine {
		c.audit("acp_protocol", "", "failed", "发送给本地 ACP 目标的消息超过大小上限")
		return 0, errors.New("发送给本地 ACP 目标的消息超过大小上限")
	}
	return len(p), nil
}

func (c *localACPProcessConn) handleCloudLine(line []byte) error {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return nil
	}
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &msg); err != nil {
		c.audit("acp_protocol", "", "failed", "云端发送了无法解析的 ACP 消息")
		return errors.New("无法解析发送给本地 ACP 的目标消息")
	}
	var method string
	if raw, ok := msg["method"]; ok {
		_ = json.Unmarshal(raw, &method)
	}
	forward := line
	if method == "session/new" && len(c.cfg.AllowedRoots) > 0 {
		next, err := c.checkSessionNew(msg, line)
		if err != nil {
			return err
		}
		if next == nil {
			return nil
		}
		forward = next
	}
	c.agentMu.Lock()
	defer c.agentMu.Unlock()
	if c.isClosed() {
		return net.ErrClosed
	}
	if _, err := c.proc.stdin.Write(forward); err != nil {
		return err
	}
	return nil
}

func (c *localACPProcessConn) checkSessionNew(msg map[string]json.RawMessage, line []byte) ([]byte, error) {
	rawID := bytes.TrimSpace(msg["id"])
	params := map[string]json.RawMessage{}
	if raw, ok := msg["params"]; ok && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, fmt.Errorf("无法解析 session/new 参数：%w", err)
		}
	}
	if params == nil {
		params = map[string]json.RawMessage{}
	}
	var cwd string
	if raw, ok := params["cwd"]; ok {
		_ = json.Unmarshal(raw, &cwd)
	}
	cwd = strings.TrimSpace(cwd)
	if cwd == "" && strings.TrimSpace(c.cfg.TargetCwd) != "" && localRelayCwdAllowed(c.cfg.TargetCwd, c.cfg.AllowedRoots) {
		rawCwd, err := json.Marshal(c.cfg.TargetCwd)
		if err == nil {
			params["cwd"] = rawCwd
			if rawParams, err := json.Marshal(params); err == nil {
				msg["params"] = rawParams
				if rewritten, err := json.Marshal(msg); err == nil {
					return append(rewritten, '\n'), nil
				}
			}
		}
	}
	if !localRelayCwdAllowed(cwd, c.cfg.AllowedRoots) {
		errText := fmt.Sprintf("工作目录 %q 不在本机 ACP 目标允许的根目录里", cwd)
		c.audit("acp_cwd_denied", "session/new", "denied", errText)
		if len(rawID) == 0 || bytes.Equal(rawID, []byte("null")) {
			return nil, errors.New(errText)
		}
		resp := map[string]any{
			"jsonrpc": "2.0",
			"id":      json.RawMessage(rawID),
			"error":   map[string]any{"code": -32000, "message": errText},
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return nil, err
		}
		raw = append(raw, '\n')
		if err := c.writeCloudLine(raw); err != nil {
			return nil, err
		}
		return nil, nil
	}
	return line, nil
}

func localRelayCwdAllowed(cwd string, roots []string) bool {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" || !filepath.IsAbs(cwd) {
		return false
	}
	clean := resolveLocalPathSymlinks(filepath.Clean(cwd))
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" || !filepath.IsAbs(root) {
			continue
		}
		rootClean := resolveLocalPathSymlinks(filepath.Clean(root))
		if localPathWithinRoot(clean, rootClean) {
			return true
		}
	}
	return false
}

// resolveLocalPathSymlinks resolves symlinks/junctions as far as the path
// exists, then rejoins the not-yet-existing tail. Resolving only the full
// path would keep a lexical path whose parent is a symlink escaping a root.
func resolveLocalPathSymlinks(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	tail := []string{}
	cur := p
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		resolved, err := filepath.EvalSymlinks(cur)
		if err != nil {
			continue
		}
		parts := append([]string{resolved}, tail...)
		return filepath.Clean(filepath.Join(parts...))
	}
}

func localPathWithinRoot(candidate, root string) bool {
	if runtime.GOOS == "windows" {
		candidate = strings.ToLower(candidate)
		root = strings.ToLower(root)
	}
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// ---- net.Conn plumbing ----

func (c *localACPProcessConn) Read(p []byte) (int, error) {
	return c.outR.Read(p)
}

func (c *localACPProcessConn) Close() error {
	c.closing.Do(func() {
		close(c.closed)
		c.cancel()
		// Close the pipe writer before taking outMu: a writer blocked on
		// outW.Write holds outMu, and closing the writer unblocks it.
		_ = c.outW.CloseWithError(io.EOF)
		c.outMu.Lock()
		c.rawOut = true
		c.outMu.Unlock()
		_ = c.outR.Close()
		c.permMu.Lock()
		c.pending = map[string]*localACPPendingPermission{}
		c.permMu.Unlock()
		_ = c.proc.Close()
		if c.release != nil {
			c.release()
		}
	})
	return nil
}

type localACPAddr struct{ target string }

func (a localACPAddr) Network() string { return "acp" }
func (a localACPAddr) String() string {
	if strings.TrimSpace(a.target) != "" {
		return a.target
	}
	return "local-acp"
}

func (c *localACPProcessConn) LocalAddr() net.Addr {
	name := strings.TrimSpace(c.cfg.TargetName)
	if name == "" {
		name = c.cfg.TargetID
	}
	return localACPAddr{target: name}
}

func (c *localACPProcessConn) RemoteAddr() net.Addr {
	return localACPAddr{target: "cloud-relay"}
}

func (c *localACPProcessConn) SetDeadline(time.Time) error      { return nil }
func (c *localACPProcessConn) SetReadDeadline(time.Time) error  { return nil }
func (c *localACPProcessConn) SetWriteDeadline(time.Time) error { return nil }

func (c *localACPProcessConn) audit(op, tool, result, errText string) {
	if c.cfg.Audit == nil {
		return
	}
	c.cfg.Audit(localrelay.AuditEvent{
		At:        time.Now().UTC(),
		Op:        op,
		Caller:    c.cfg.Caller,
		BotID:     c.cfg.BotID,
		BotName:   c.cfg.BotName,
		RunID:     c.cfg.RunID,
		Tool:      clipLocalRelayText(tool, 128),
		ACPTarget: c.cfg.TargetID,
		Result:    result,
		Error:     clipLocalRelayText(errText, 300),
	})
}
