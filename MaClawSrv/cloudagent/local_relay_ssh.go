package cloudagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// The ssh tool runs one command on a machine of the person's own network.
//
// The model writes the real address: the bridge carries the connection
// when the cloud cannot reach the machine, and the host key is still
// checked against that real address. The model never has to spell
// 127.0.0.1 or a rewritten port.

const sshToolName = "ssh"

// sshToolDef is the tool the cloud agent sees.
func sshToolDef() map[string]interface{} {
	return fnTool(sshToolName, "在用户内网的机器上执行一条命令（SSH）。"+
		"host 写真实的内网地址即可：内网地址会自动通过用户的电脑到达，host key 也仍按真实主机校验，不需要改写成 127.0.0.1。"+
		"公网地址直接连接，不打扰用户。只执行单条命令，不支持交互式终端。",
		map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"host":                 map[string]interface{}{"type": "string", "description": "内网机器的地址或主机名。"},
				"port":                 map[string]interface{}{"type": "integer", "description": "SSH 端口，默认 22。"},
				"user":                 map[string]interface{}{"type": "string", "description": "SSH 用户名。"},
				"command":              map[string]interface{}{"type": "string", "description": "要执行的命令。"},
				"password":             map[string]interface{}{"type": "string", "description": "SSH 密码；只用于这一次连接。"},
				"host_key_fingerprint": map[string]interface{}{"type": "string", "description": "可选：SHA256 主机指纹，用来锁定这台机器。"},
			},
			"required": []string{"host", "user", "command"},
		})
}

// execSSH runs one command on a host of the person's network.
func (h *agentHost) execSSH(argsJSON string) (string, bool) {
	if h == nil || h.inst == nil || h.rt == nil {
		return "SSH 工具不可用：这一轮没有绑定云端实例。", true
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "ssh 参数无效。", true
	}
	host := strings.TrimSpace(stringArg(args, "host"))
	user := strings.TrimSpace(stringArg(args, "user"))
	command := strings.TrimSpace(stringArg(args, "command"))
	if host == "" || user == "" || command == "" {
		return "host、user、command 是必填的。", true
	}
	port := relayIntArg(args, "port")
	if port <= 0 {
		port = 22
	}
	fingerprint := strings.TrimSpace(stringArg(args, "host_key_fingerprint"))
	observed := ""
	ctx := h.turn
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := remote.SSHHostConfig{
		Host:                      host,
		Port:                      port,
		User:                      user,
		Password:                  stringArg(args, "password"),
		AuthMethod:                "password",
		HostKeyFingerprint:        fingerprint,
		HostKeyFingerprintCapture: func(fp string) { observed = fp },
		ConnectTimeout:            15 * time.Second,
		// The dialer is the bridge: a host the cloud cannot reach is
		// reached through the person's computer, and the host key is
		// still checked against the real address.
		Dialer: h.rt.bridgeDialer(ctx, h.inst),
	}
	client, err := remote.DialSSH(cfg)
	if err != nil {
		return fmt.Sprintf("连不上 %s:%d：%v", host, port, err), true
	}
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return fmt.Sprintf("在 %s:%d 上开不了会话：%v", host, port, err), true
	}
	defer session.Close()
	var stdout, stderr strings.Builder
	session.Stdout = &stdout
	session.Stderr = &stderr
	runErr := session.Run(command)
	var b strings.Builder
	fmt.Fprintf(&b, "$ %s\n", command)
	if out := strings.TrimSpace(stdout.String()); out != "" {
		b.WriteString(out + "\n")
	}
	if errText := strings.TrimSpace(stderr.String()); errText != "" {
		b.WriteString(errText + "\n")
	}
	if observed != "" && fingerprint == "" {
		b.WriteString("(这台机器的主机指纹是 " + observed + "，写进 host_key_fingerprint 就能固定它)\n")
	}
	if runErr != nil {
		b.WriteString("命令没有成功结束：" + runErr.Error() + "\n")
	}
	return strings.TrimSpace(b.String()), false
}

// bridgeDialer dials for the cloud agent's SSH tool.
//
// A public host is dialed directly: the bridge is for the person's own
// network, and a direct connection is faster and does not wake the
// person. When the direct dial fails and the target sits on a private
// network, the bridge opens a per-host tunnel and the dial goes to that
// tunnel's local port. The host key is still checked against the real
// address: only the transport changes.
func (rt *Runtime) bridgeDialer(ctx context.Context, inst *instance) remote.Dialer {
	return func(dialCtx context.Context, network, addr string) (net.Conn, error) {
		host, portText, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		direct := &net.Dialer{Timeout: 5 * time.Second}
		conn, derr := direct.DialContext(dialCtx, network, addr)
		if derr == nil {
			return conn, nil
		}
		if !privateNetworkHost(host) {
			return nil, derr
		}
		port, _ := strconv.Atoi(portText)
		local, terr := rt.bridgeTunnelAddr(dialCtx, inst, host, port)
		if terr != nil {
			return nil, terr
		}
		return (&net.Dialer{Timeout: 15 * time.Second}).DialContext(dialCtx, network, local)
	}
}

// bridgeTunnelAddr opens a per-host tunnel and returns its local address.
func (rt *Runtime) bridgeTunnelAddr(ctx context.Context, inst *instance, host string, port int) (string, error) {
	svc := cloudRelayService(rt)
	if svc == nil {
		return "", errors.New("the local bridge is not available on this server")
	}
	ident := relayIdentity(inst)
	// One tunnel per target: the next command reuses it instead of
	// opening another grant, another port and another goroutine.
	if ct := findCloudTunnel(ident, host, port); ct != nil {
		ct.touch()
		return net.JoinHostPort("127.0.0.1", strconv.Itoa(ct.tunnel.LocalPort)), nil
	}
	ct, err := openCloudTunnel(ctx, svc, ident, relayHubURLOf(inst), localrelay.KindForward, host, port, 0, "")
	if err != nil {
		return "", fmt.Errorf("the intranet tunnel could not be opened: %v", err)
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(ct.tunnel.LocalPort)), nil
}

// relayHubURLOf is Hub as this process reaches it for one instance.
func relayHubURLOf(inst *instance) string {
	if inst == nil {
		return ""
	}
	return inst.meta.HubLoopback
}

// privateNetworkHost reports whether an address belongs to a network the
// cloud cannot reach on its own: a private range, a loopback, a
// link-local address, or a name that only exists locally.
func privateNetworkHost(host string) bool {
	host = strings.TrimSpace(strings.ToLower(host))
	if host == "" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
	}
	if !strings.Contains(host, ".") {
		// A name without a dot is a local one: the public DNS is not
		// asked about it.
		return true
	}
	return strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".internal")
}
