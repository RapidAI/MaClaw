package guiapp

import (
	"bytes"
	"context"
	"encoding/json"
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

// localRelayACP opens the stream used for OpACP / OpCheckACP. The ACP host
// token is injected here, on the person's computer: the cloud client never
// receives it.
func (a *App) localRelayACP(ctx context.Context) (net.Conn, error) {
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
