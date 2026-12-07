package cloudagent

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/MaClawSrv/relayservice"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// cloudRelayTunnel is one tunnel the cloud agent opened.
//
// The listener runs in this process: the agent's bash shares the machine,
// so a 127.0.0.1 port here is the same port the command sees. The grant
// is refreshed when Hub forgets it — Hub keeps grants in memory, so a Hub
// restart must not end the task.
type cloudRelayTunnel struct {
	mu     sync.Mutex
	svc    *relayservice.Service
	ident  localrelay.Identity
	tunnel *relayservice.Tunnel
	ln     net.Listener
	cancel context.CancelFunc
	// ctx is the tunnel's own lifetime: it ends when the tunnel is closed.
	ctx context.Context
	// lastUsed is when the tunnel last carried a connection.
	lastUsed time.Time
	// active counts the connections running on the tunnel. A tunnel with a
	// live connection is never idle: a long session must not be cut off
	// by the idle sweep.
	active int
}

// cloudTunnelIdle is how long a tunnel may sit unused before its listener
// is closed. Hub's grant has an idle timeout of its own, but the listener
// in this process would keep a port and a goroutine alive.
const cloudTunnelIdle = 15 * time.Minute

// cloudSocksIdle is the same for a proxy: a proxy the model opened on
// purpose is used by several commands in a row, so it waits longer before
// the sweeper takes the port back.
const cloudSocksIdle = 60 * time.Minute

var (
	cloudTunnelMu sync.Mutex
	cloudTunnels  = map[string]*cloudRelayTunnel{}
)

// relayHubURL is Hub as this process reaches it.
func (h *agentHost) relayHubURL() string {
	if h == nil || h.inst == nil {
		return ""
	}
	return h.inst.meta.HubLoopback
}

// token is the grant token the tunnel uses right now.
func (c *cloudRelayTunnel) token() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tunnel.Token
}

// remint mints a fresh grant after Hub forgot the old one.
//
// The tunnel keeps its id, its target and its local port: only the
// credential changes, so the model does not have to start over.
func (c *cloudRelayTunnel) remint(ctx context.Context) (localrelay.Grant, error) {
	reply, err := c.svc.GrantTunnel(ctx, c.ident, c.tunnel.Kind, c.tunnel.Host, c.tunnel.Port, c.tunnel.Machine)
	if err != nil {
		return localrelay.Grant{}, err
	}
	c.mu.Lock()
	c.tunnel.Token = reply.Token
	c.tunnel.GrantID = reply.ID
	// The service keeps its own copy, so it is handed one taken under
	// this tunnel's lock.
	snapshot := *c.tunnel
	c.mu.Unlock()
	c.svc.Put(&snapshot)
	return localrelay.Grant{Token: reply.Token}, nil
}

func (c *cloudRelayTunnel) dialer(hubURL string) *localrelay.ConnDialer {
	return &localrelay.ConnDialer{
		HubURL: hubURL,
		Token:  c.token(),
		Grant:  c.remint,
	}
}

// serve accepts connections and carries them over the bridge.
func (c *cloudRelayTunnel) serve(ctx context.Context, hubURL string) {
	if c.tunnel.Kind == localrelay.KindSocks {
		// The proxy carries its traffic inside the localrelay package,
		// so this tunnel cannot see the request it is serving: the
		// listener counts the connections instead.
		ln := &countingListener{Listener: c.ln, onAccept: c.beginUse, onClose: c.endUse}
		_ = c.dialer(hubURL).ListenSocks(ctx, ln)
		return
	}
	for {
		conn, err := c.ln.Accept()
		if err != nil {
			return
		}
		go c.pipe(ctx, conn, hubURL)
	}
}

func (c *cloudRelayTunnel) pipe(ctx context.Context, conn net.Conn, hubURL string) {
	defer conn.Close()
	c.beginUse()
	defer c.endUse()
	up, err := c.dialer(hubURL).Dial(ctx)
	if err != nil {
		return
	}
	defer up.Close()
	localrelay.Pipe(conn, up)
}

// stop closes the listener.
func (c *cloudRelayTunnel) stop() {
	if c == nil {
		return
	}
	if c.cancel != nil {
		c.cancel()
	}
	if c.ln != nil {
		_ = c.ln.Close()
	}
}

// openCloudTunnel mints a grant and starts the listener.
//
// The listener runs in this process, so a 127.0.0.1 port here is the same
// port the agent's own commands see.
func openCloudTunnel(ctx context.Context, svc *relayservice.Service, ident localrelay.Identity, hubURL, kind, host string, port, localPort int, machine string) (*cloudRelayTunnel, error) {
	reply, err := svc.GrantTunnel(ctx, ident, kind, host, port, machine)
	if err != nil {
		return nil, err
	}
	t := &relayservice.Tunnel{
		ID:      reply.ID,
		Kind:    reply.Kind,
		Host:    host,
		Port:    port,
		Machine: reply.Machine,
		GrantID: reply.ID,
		Token:   reply.Token,
		Caller:  string(ident.Caller()),
		BotID:   ident.BotID(),
		State:   relayservice.TunnelGranted,
	}
	if strings.TrimSpace(t.Kind) == "" {
		t.Kind = kind
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort)))
	if err != nil {
		// An unused grant would keep the person's computer waiting for a
		// listener that never comes.
		_, _ = svc.Post(ctx, ident, "close", map[string]any{"id": reply.ID})
		return nil, err
	}
	actual := localPort
	if addr, ok := ln.Addr().(*net.TCPAddr); ok {
		actual = addr.Port
	}
	t.LocalPort = actual
	t.State = relayservice.TunnelOpen
	svc.Put(t)

	ct := &cloudRelayTunnel{svc: svc, ident: ident, tunnel: t, ln: ln, lastUsed: time.Now()}
	// The tunnel outlives the turn: the next command uses the port.
	tctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	ct.cancel = cancel
	ct.ctx = tctx
	cloudTunnelMu.Lock()
	cloudTunnels[t.ID] = ct
	cloudTunnelMu.Unlock()
	go ct.serve(tctx, hubURL)
	go ct.reap(tctx)
	return ct, nil
}

// touch marks the tunnel as used.
func (c *cloudRelayTunnel) touch() {
	c.mu.Lock()
	c.lastUsed = time.Now()
	c.mu.Unlock()
}

// idleFor reports whether the tunnel has been unused for that long. A
// tunnel with a connection on it is never idle.
func (c *cloudRelayTunnel) idleFor(d time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active > 0 {
		return false
	}
	if c.lastUsed.IsZero() {
		return false
	}
	return time.Since(c.lastUsed) >= d
}

// beginUse marks a connection as running on this tunnel.
func (c *cloudRelayTunnel) beginUse() {
	c.mu.Lock()
	c.active++
	c.lastUsed = time.Now()
	c.mu.Unlock()
}

// endUse marks the connection as finished.
func (c *cloudRelayTunnel) endUse() {
	c.mu.Lock()
	if c.active > 0 {
		c.active--
	}
	c.lastUsed = time.Now()
	c.mu.Unlock()
}

// countingListener counts the connections running through a listener.
//
// A proxy serves its traffic inside the localrelay package, so the tunnel
// never sees the request it is carrying: the count is what tells the
// sweeper a busy proxy from one the model simply forgot.
type countingListener struct {
	net.Listener
	onAccept func()
	onClose  func()
}

// Accept takes one connection and counts it until it is closed.
func (l *countingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if l.onAccept != nil {
		l.onAccept()
	}
	return &countedConn{Conn: conn, onClose: l.onClose}, nil
}

// countedConn takes its connection off the count when it is closed.
type countedConn struct {
	net.Conn
	once    sync.Once
	onClose func()
}

// Close closes the connection and reports the end of it.
func (c *countedConn) Close() error {
	c.once.Do(func() {
		if c.onClose != nil {
			c.onClose()
		}
	})
	return c.Conn.Close()
}

// idleWindow is how long this tunnel may sit unused.
//
// A proxy is opened on purpose and may serve several commands in a row,
// so it survives longer between two requests than a forward tunnel does.
func (c *cloudRelayTunnel) idleWindow() time.Duration {
	if c != nil && c.tunnel != nil && c.tunnel.Kind == localrelay.KindSocks {
		return cloudSocksIdle
	}
	return cloudTunnelIdle
}

// alive reports whether the tunnel still serves connections.
func (c *cloudRelayTunnel) alive() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ctx != nil && c.ctx.Err() == nil && c.ln != nil
}

// reap closes a tunnel nobody used for a while.
//
// Hub's grant has an idle timeout of its own, but the listener in this
// process would keep a port and a goroutine alive. An unused tunnel is
// closed here, so the process does not accumulate one per command.
func (c *cloudRelayTunnel) reap(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !c.idleFor(c.idleWindow()) {
				continue
			}
			c.close()
			return
		}
	}
}

// close stops the listener and revokes the grant on Hub.
func (c *cloudRelayTunnel) close() {
	if c == nil {
		return
	}
	cloudTunnelMu.Lock()
	delete(cloudTunnels, c.tunnel.ID)
	cloudTunnelMu.Unlock()
	c.stop()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = c.svc.CloseTunnel(ctx, c.ident, c.tunnel.ID)
}

// findCloudTunnel returns an open tunnel to the same target of the same
// caller.
//
// One tunnel per target: an SSH command must not open a new grant and a
// new listener every time, or a long session leaves one port behind per
// command.
func findCloudTunnel(ident localrelay.Identity, host string, port int) *cloudRelayTunnel {
	cloudTunnelMu.Lock()
	defer cloudTunnelMu.Unlock()
	for _, ct := range cloudTunnels {
		if ct == nil || ct.tunnel == nil {
			continue
		}
		if ct.tunnel.Kind != localrelay.KindForward {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(ct.tunnel.Host), strings.TrimSpace(host)) || ct.tunnel.Port != port {
			continue
		}
		if ident.BotID() != "" && ct.tunnel.BotID != "" && ct.tunnel.BotID != ident.BotID() {
			continue
		}
		if !ct.alive() {
			continue
		}
		return ct
	}
	return nil
}

// relayTunnel opens one tunnel and reports it to the model.
func (h *agentHost) relayTunnel(ctx context.Context, svc *relayservice.Service, ident localrelay.Identity, kind, host string, port, localPort int, machine string) (string, bool) {
	host = strings.TrimSpace(host)
	if kind == localrelay.KindForward {
		if host == "" || port <= 0 || port > 65535 {
			return "host 和 port 是必填的（ssh 用 port=22）。", true
		}
	}
	if localPort < 0 || localPort > 65535 {
		return "local_port 超出范围。", true
	}
	ct, err := openCloudTunnel(ctx, svc, ident, h.relayHubURL(), kind, host, port, localPort, machine)
	if err != nil {
		return relayFailure(err), true
	}
	t := ct.tunnel
	if t.Kind == localrelay.KindSocks {
		return fmt.Sprintf("SOCKS5 代理 %s 已开在本进程 127.0.0.1:%d，连接从用户的电脑出去（每个新主机都会问用户一次）。用 action=tunnel_close id=%s 关闭。", t.ID, t.LocalPort, t.ID), false
	}
	return fmt.Sprintf("隧道 %s 已开：本进程 127.0.0.1:%d 到达用户网络里的 %s（每次新连接可能问用户一次）。用 ssh -p %d USER@127.0.0.1 或 curl http://127.0.0.1:%d/ 访问；用 action=tunnel_close id=%s 关闭。", t.ID, t.LocalPort, t.Target(), t.LocalPort, t.LocalPort, t.ID), false
}

// relayTunnels lists the tunnels this server knows.
func (h *agentHost) relayTunnels(ctx context.Context, svc *relayservice.Service, ident localrelay.Identity) (string, bool) {
	tunnels := svc.List()
	var lines []string
	for _, t := range tunnels {
		if t.State == relayservice.TunnelClosed {
			continue
		}
		switch t.Kind {
		case localrelay.KindForward:
			lines = append(lines, fmt.Sprintf("- %s → %s，本地端口 %d", t.ID, t.Target(), t.LocalPort))
		case localrelay.KindSocks:
			lines = append(lines, fmt.Sprintf("- %s SOCKS 代理，本地端口 %d", t.ID, t.LocalPort))
		default:
			lines = append(lines, fmt.Sprintf("- %s %s", t.ID, t.Kind))
		}
	}
	if len(lines) == 0 {
		return "现在没有打开的隧道。", false
	}
	return "打开的隧道：\n" + strings.Join(lines, "\n"), false
}

// relayClose closes one tunnel: the listener stops and the grant is
// revoked on Hub.
func (h *agentHost) relayClose(ctx context.Context, svc *relayservice.Service, ident localrelay.Identity, id string) (string, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "id 是必填的：之前结果里的隧道 id。", true
	}
	cloudTunnelMu.Lock()
	ct := cloudTunnels[id]
	delete(cloudTunnels, id)
	cloudTunnelMu.Unlock()
	if ct != nil {
		ct.stop()
	}
	closed, err := svc.CloseTunnel(ctx, ident, id)
	if err != nil {
		return relayFailure(err), true
	}
	if closed {
		return "隧道 " + id + " 已关闭，监听也停了。", false
	}
	return "隧道 " + id + " 在 Hub 上已经关掉了。", false
}

// cloudRestoreTunnels rebuilds the tunnels that were open when the srv
// stopped.
//
// Hub keeps grants in memory, so the old one is gone: the tunnel is
// re-minted and its listener started again on the same local port. The
// model finds the tunnel where it left it instead of starting over.
func cloudRestoreTunnels(ctx context.Context, rt *Runtime) {
	if rt == nil {
		return
	}
	svc := cloudRelayService(rt)
	if svc == nil {
		return
	}
	// The identity of a stored tunnel is resolved before its grant is
	// re-minted: the client needs the instance to reach Hub.
	svc.Restore(ctx, func(t *relayservice.Tunnel) (localrelay.Identity, error) {
		inst, err := rt.instance(t.BotID)
		if err != nil || inst == nil {
			return nil, fmt.Errorf("the instance that opened this tunnel is gone")
		}
		return relayIdentity(inst), nil
	}, func(ctx context.Context, t *relayservice.Tunnel) error {
		inst, err := rt.instance(t.BotID)
		if err != nil || inst == nil {
			return fmt.Errorf("the instance that opened this tunnel is gone")
		}
		ident := relayIdentity(inst)
		ctx = withRelayInstance(ctx, inst)
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(t.LocalPort)))
		if err != nil {
			return err
		}
		ct := &cloudRelayTunnel{svc: svc, ident: ident, tunnel: t, ln: ln, lastUsed: time.Now()}
		tctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		ct.cancel = cancel
		ct.ctx = tctx
		cloudTunnelMu.Lock()
		cloudTunnels[t.ID] = ct
		cloudTunnelMu.Unlock()
		go ct.serve(tctx, inst.meta.HubLoopback)
		go ct.reap(tctx)
		return nil
	})
}
