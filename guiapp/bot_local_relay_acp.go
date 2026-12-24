package guiapp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// localRelayACPEndpoint finds the local ACP host (Mode B) on this computer.
// The process-local host is authoritative; the discovery files cover a host
// started by another process of the same user.
func localRelayACPEndpoint(a *App) (addr, token string, ok bool) {
	if a != nil {
		a.acpHostMu.Lock()
		h := a.acpHost
		a.acpHostMu.Unlock()
		if h != nil {
			addr = strings.TrimSpace(h.Addr())
			token = strings.TrimSpace(h.Token())
			if addr != "" && token != "" {
				return addr, token, true
			}
		}
	}
	host, port, tok, found := ReadACPHostEndpoint()
	tok = strings.TrimSpace(tok)
	if !found || port <= 0 || tok == "" {
		return "", "", false
	}
	host = strings.TrimSpace(host)
	if host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), tok, true
}

// localRelayACP opens the built-in Mode B stream used for OpACP / OpCheckACP.
// It is also the DialContext the local acp_agent tool uses. The ACP host
// token is injected here, on the person's computer: the cloud client never
// receives it.
func (a *App) localRelayACP(ctx context.Context) (net.Conn, error) {
	if err := localACPHealthErr(a); err != nil {
		return nil, err
	}
	return a.localRelayACPHostConn(ctx)
}

// localACPHealthErr is the Mode B fast-fail signal: when the local model
// endpoint is unreachable the request fails immediately with the reason
// instead of hanging while the ACP host retries.
func localACPHealthErr(a *App) error {
	health := localLLMHealth(a)
	if health.OK {
		return nil
	}
	msg := strings.TrimSpace(health.Detail)
	if msg == "" {
		msg = "本机大模型当前不可达"
	}
	return &localrelay.Err{Code: localrelay.CodeFailed, Message: msg}
}

func (a *App) localRelayACPHostConn(ctx context.Context) (net.Conn, error) {
	addr, token, ok := localRelayACPEndpoint(a)
	if !ok {
		return nil, &localrelay.Err{
			Code:    localrelay.CodeDisabled,
			Message: "本机的本地 ACP 服务没有运行（请在 设置 → 编程工具 里开启 ACP Host）",
		}
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, &localrelay.Err{Code: localrelay.CodeFailed, Message: "本机无法连接本地 ACP 服务：" + err.Error()}
	}
	return &acpTokenConn{Conn: conn, token: token}, nil
}

// localRelayACPTarget is the relay's ACP opener: it resolves the target in
// this computer's registry and either dials the built-in Mode B host or
// starts the configured stdio agent behind the local permission gate.
func (a *App) localRelayACPTarget(ctx context.Context, req localrelay.ACPOpenRequest) (net.Conn, error) {
	targetID := localrelay.ACPRequestTarget(req.Target)
	target, ok := localACPTargetByID(targetID)
	if !ok {
		return nil, &localrelay.Err{
			Code:    localrelay.CodeNotFound,
			Message: fmt.Sprintf("本机没有名为 %q 的 ACP 目标", targetID),
		}
	}
	if !target.Enabled {
		return nil, &localrelay.Err{
			Code:    localrelay.CodeDisabled,
			Message: fmt.Sprintf("本机的 ACP 目标 %q 已停用（设置 → 编程工具 → 本地 ACP 目标）", targetID),
		}
	}
	if target.ID != localrelay.ACPTargetDefault && !target.AllowCloudBots {
		return nil, &localrelay.Err{
			Code:    localrelay.CodeDisabled,
			Message: fmt.Sprintf("本机的 ACP 目标 %q 没有允许云 Bot 使用", targetID),
		}
	}
	kind := strings.ToLower(strings.TrimSpace(target.Kind))
	if kind == "" {
		if target.ID == localrelay.ACPTargetDefault {
			kind = "host"
		} else {
			kind = "stdio"
		}
	}
	switch kind {
	case "host":
		if target.ID != localrelay.ACPTargetDefault {
			return nil, &localrelay.Err{
				Code:    localrelay.CodeDisabled,
				Message: fmt.Sprintf("本机的 ACP 目标 %q 类型 %q 不受支持（v1 只支持 stdio，host 只用于内置 maclaw）", targetID, kind),
			}
		}
		if err := localACPHealthErr(a); err != nil {
			return nil, err
		}
		conn, err := a.localRelayACPHostConn(ctx)
		if err != nil {
			return nil, err
		}
		recordLocalRelayAudit(localrelay.AuditEvent{
			At: time.Now().UTC(), Op: "acp_open", Caller: req.Caller,
			BotID: req.BotID, BotName: req.BotName, RunID: req.RunID,
			ACPTarget: targetID, Result: "opened",
		})
		return conn, nil
	case "stdio":
		return a.openLocalACPStdioTarget(ctx, target, req)
	default:
		return nil, &localrelay.Err{
			Code:    localrelay.CodeDisabled,
			Message: fmt.Sprintf("本机的 ACP 目标 %q 类型 %q 不受支持（v1 只支持 stdio）", targetID, kind),
		}
	}
}

// localACPProcessSlots enforces one live session per stdio target so a
// slow agent cannot be started over and over while it is still working.
var localACPProcessSlots struct {
	mu     sync.Mutex
	active map[string]int
}

const localACPTargetMaxConcurrent = 1

func acquireLocalACPTargetSlot(id string) bool {
	localACPProcessSlots.mu.Lock()
	defer localACPProcessSlots.mu.Unlock()
	if localACPProcessSlots.active == nil {
		localACPProcessSlots.active = map[string]int{}
	}
	if localACPProcessSlots.active[id] >= localACPTargetMaxConcurrent {
		return false
	}
	localACPProcessSlots.active[id]++
	return true
}

func releaseLocalACPTargetSlot(id string) {
	localACPProcessSlots.mu.Lock()
	defer localACPProcessSlots.mu.Unlock()
	if localACPProcessSlots.active == nil {
		return
	}
	if n := localACPProcessSlots.active[id]; n <= 1 {
		delete(localACPProcessSlots.active, id)
	} else {
		localACPProcessSlots.active[id] = n - 1
	}
}

func (a *App) openLocalACPStdioTarget(ctx context.Context, target LocalACPTarget, req localrelay.ACPOpenRequest) (net.Conn, error) {
	targetID := target.ID
	if !acquireLocalACPTargetSlot(targetID) {
		return nil, &localrelay.Err{
			Code:    localrelay.CodeFailed,
			Message: fmt.Sprintf("本机的 ACP 目标 %q 正在处理另一个会话，请稍后再试", targetID),
		}
	}
	release := func() { releaseLocalACPTargetSlot(targetID) }
	auditOpen := func(result, errText string) {
		recordLocalRelayAudit(localrelay.AuditEvent{
			At: time.Now().UTC(), Op: "acp_open", Caller: req.Caller,
			BotID: req.BotID, BotName: req.BotName, RunID: req.RunID,
			ACPTarget: targetID, Result: result, Error: errText,
		})
	}
	proc, err := startLocalACPAgentProcess(target.Command, target.Args, target.Cwd, target.Env)
	if err != nil {
		release()
		auditOpen("failed", err.Error())
		return nil, &localrelay.Err{Code: localrelay.CodeFailed, Message: "启动本机 ACP 目标失败：" + err.Error()}
	}
	roots := append([]string(nil), target.AllowedRoots...)
	if len(roots) == 0 && len(req.AllowedRoots) > 0 {
		roots = append([]string(nil), req.AllowedRoots...)
	}
	name := strings.TrimSpace(target.Name)
	if name == "" {
		name = targetID
	}
	caller := req.Caller
	cfg := localACPPermissionConfig{
		TargetID:     targetID,
		TargetName:   name,
		AllowedRoots: roots,
		TargetCwd:    target.Cwd,
		AutoApprove:  req.FilesFull,
		AccessMode: func() localrelay.AccessMode {
			return loadLocalRelaySettings().FileAccess(caller)
		},
		BotID:   req.BotID,
		BotName: req.BotName,
		RunID:   req.RunID,
		Caller:  req.Caller,
		Audit:   recordLocalRelayAudit,
		Ask: func(pctx context.Context, p LocalACPPermissionPrompt) LocalACPPermissionDecision {
			return a.askLocalACPPermission(pctx, p)
		},
	}
	conn := newLocalACPProcessConn(proc, cfg, release)
	auditOpen("opened", "")
	return conn, nil
}

// acpTokenConn rewrites the first request line (initialize) on its way to
// the local ACP host so params.authToken carries the per-process token.
// Everything after that line is forwarded untouched.
type acpTokenConn struct {
	net.Conn
	token    string
	mu       sync.Mutex
	pending  []byte
	injected bool
}

func (c *acpTokenConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.injected {
		return c.Conn.Write(p)
	}
	c.pending = append(c.pending, p...)
	idx := bytes.IndexByte(c.pending, '\n')
	if idx < 0 {
		if len(c.pending) > localrelay.MaxLine {
			// Not an NDJSON line: forward it as-is instead of buffering
			// forever.
			data := c.pending
			c.pending = nil
			c.injected = true
			if _, err := c.Conn.Write(data); err != nil {
				return 0, err
			}
		}
		return len(p), nil
	}
	line := c.pending[:idx]
	rest := c.pending[idx+1:]
	rewritten := injectACPAuthToken(line, c.token)
	out := make([]byte, 0, len(rewritten)+1+len(rest))
	out = append(out, rewritten...)
	out = append(out, '\n')
	out = append(out, rest...)
	c.pending = nil
	c.injected = true
	n, err := c.Conn.Write(out)
	if err != nil {
		return 0, err
	}
	if n != len(out) {
		return 0, io.ErrShortWrite
	}
	return len(p), nil
}

// injectACPAuthToken adds authToken to an initialize request. Other lines,
// and malformed input, pass through unchanged.
func injectACPAuthToken(line []byte, token string) []byte {
	token = strings.TrimSpace(token)
	trimmed := bytes.TrimSpace(line)
	if token == "" || len(trimmed) == 0 || trimmed[0] != '{' {
		return line
	}
	var msg map[string]json.RawMessage
	if json.Unmarshal(trimmed, &msg) != nil {
		return line
	}
	var method string
	rawMethod, ok := msg["method"]
	if !ok || json.Unmarshal(rawMethod, &method) != nil || method != "initialize" {
		return line
	}
	params := map[string]json.RawMessage{}
	if raw, ok := msg["params"]; ok {
		if t := bytes.TrimSpace(raw); len(t) > 0 && !bytes.Equal(t, []byte("null")) {
			if json.Unmarshal(raw, &params) != nil {
				return line
			}
		}
	}
	tokRaw, err := json.Marshal(token)
	if err != nil {
		return line
	}
	params["authToken"] = tokRaw
	paramsRaw, err := json.Marshal(params)
	if err != nil {
		return line
	}
	msg["params"] = paramsRaw
	out, err := json.Marshal(msg)
	if err != nil {
		return line
	}
	return out
}
