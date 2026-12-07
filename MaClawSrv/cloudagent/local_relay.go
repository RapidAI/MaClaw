package cloudagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/MaClawSrv/relayservice"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// The local_computer tool reaches the person's own computer, where their
// MaClaw app runs, and the network that computer sits on. It is the same
// bridge the bot's cloud desktop uses: the person's computer opens the
// link, Hub relays, and the computer itself decides what is allowed and
// asks the person when a new target shows up.
//
// The cloud agent runs in the srv process, so its tunnel listener lives
// here too: a 127.0.0.1 port in this process is the same port the agent's
// own bash sees.

const localRelayToolName = "local_computer"

// localRelayActions are the actions the tool offers.
//
// socks_open is only listed when the instance may open a general proxy.
// The tool list is what the model reads; a tool that is always refused
// costs a round of guessing and one useless approval prompt.
func localRelayActions(socks bool) []string {
	actions := []string{"status", "find_host", "list", "upload", "download", "lan_copy", "tunnel_open", "tunnel_list", "tunnel_close"}
	if socks {
		actions = append(actions, "socks_open")
	}
	return actions
}

// localRelayToolDescription tells the model what the bridge is for and
// what the person sees when a new target appears.
const localRelayToolDescription = "访问用户自己的电脑（他们 MaClaw 客户端所在的那台）以及这台电脑所在的内网，流量经由该客户端转发。" +
	"当用户提到自己电脑上的文件、要把结果存到他的电脑、或者要操作他办公室/家里的内网机器（内网 GPU 服务器、NAS、内网网页）时用它。" +
	"action=status 先看：客户端是否在线、允许哪些目录、单文件上限、哪些电脑在线。" +
	"action=find_host host= port= 问用户的哪台电脑能到达某个地址（port 默认 22）：用户可能有多台电脑在不同网络，在一个网络上学到的地址在另一个网络上不可达。" +
	"action=list path= 列目录（空 path 列出允许的目录）。" +
	"action=upload local_path= 把用户电脑上的一个文件复制到本工作区。" +
	"action=download remote_path= 把工作区里的一个文件复制到用户电脑。" +
	"action=lan_copy host= user= remote_path= 把用户内网某台机器上的一个文件直接复制到他的电脑（字节不经过云端）。" +
	"action=tunnel_open host= port= 让本进程里的 127.0.0.1:<port> 到达他网络上的那台主机，ssh/scp/curl 可以直接用。" +
	"action=tunnel_list、action=tunnel_close id= 管理隧道。" +
	"默认是「询问」：用户会为新的目录和主机确认一次，可能需要等待；选「完全控制」时不等待。" +
	"拒绝或超时对本次请求就是最终结果，如实告诉用户，不要自己重试。用户电脑离线时如实说明并继续做能做的事。"

// localRelayToolDef is the tool the cloud agent sees.
func localRelayToolDef(socks bool) map[string]interface{} {
	return fnTool(localRelayToolName, localRelayToolDescription, map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"action":         map[string]interface{}{"type": "string", "enum": localRelayActions(socks)},
			"path":           map[string]interface{}{"type": "string", "description": "list: 用户电脑上的目录。"},
			"local_path":     map[string]interface{}{"type": "string", "description": "upload: 用户电脑上的文件。"},
			"remote_path":    map[string]interface{}{"type": "string", "description": "upload/download: 工作区里的文件；lan_copy: 内网源机器上的文件。"},
			"local_folder":   map[string]interface{}{"type": "string", "description": "download/lan_copy: 用户电脑上的目标目录。"},
			"name":           map[string]interface{}{"type": "string", "description": "download/lan_copy: 保存的文件名。"},
			"host":           map[string]interface{}{"type": "string", "description": "tunnel_open/lan_copy/find_host: 用户网络里的主机名或 IP。"},
			"port":           map[string]interface{}{"type": "integer", "description": "tunnel_open/lan_copy/find_host: 端口（ssh 用 22）。"},
			"user":           map[string]interface{}{"type": "string", "description": "lan_copy: 内网源机器的 SSH 用户名。"},
			"password":       map[string]interface{}{"type": "string", "description": "lan_copy: SSH 密码，只在本次转发里传，不落盘。"},
			"private_key":    map[string]interface{}{"type": "string", "description": "lan_copy: PEM 私钥，只在本次转发里传，不落盘。"},
			"key_passphrase": map[string]interface{}{"type": "string", "description": "lan_copy: 私钥口令。"},
			"local_port":     map[string]interface{}{"type": "integer", "description": "tunnel_open/socks_open: 本地监听端口（默认自动选）。"},
			"machine":        map[string]interface{}{"type": "string", "description": "用哪台电脑；空 = 用户正在说话的那台。"},
			"id":             map[string]interface{}{"type": "string", "description": "tunnel_close: 之前结果里的隧道 id。"},
		},
		"required": []string{"action"},
	})
}

// relayInstanceKey carries the turn's instance to the relay client.
type relayInstanceKey struct{}

func withRelayInstance(ctx context.Context, inst *instance) context.Context {
	return context.WithValue(ctx, relayInstanceKey{}, inst)
}

func relayInstance(ctx context.Context) *instance {
	inst, _ := ctx.Value(relayInstanceKey{}).(*instance)
	return inst
}

// cloudRelayClient posts relay ops as the instance of the running turn.
//
// The tenant and the owner never travel from here: Hub resolves them from
// the instance id, so a cloud agent cannot reach another person's computer
// by naming one.
type cloudRelayClient struct {
	rt *Runtime
}

func (c *cloudRelayClient) Post(ctx context.Context, op string, body map[string]any) (localrelay.Reply, error) {
	inst := relayInstance(ctx)
	if inst == nil && c.rt != nil {
		// A restored tunnel re-mints its grant without a turn behind it: the
		// instance id travels in the body, so the client finds the instance
		// again instead of giving up on the tunnel.
		if id, _ := body["bot_id"].(string); strings.TrimSpace(id) != "" {
			if found, err := c.rt.instance(id); err == nil {
				inst = found
			}
		}
	}
	if inst == nil {
		return localrelay.Reply{}, errors.New("本地桥缺少实例信息")
	}
	payload := map[string]any{}
	for k, v := range body {
		if k == "tenant_id" || k == "user_id" {
			continue
		}
		payload[k] = v
	}
	// The admin secret only travels to an address this deployment
	// trusts: the co-located hub or the provisioned origin. A provision
	// must not be able to steer the credential to another host.
	if !hubCallable(inst.meta) {
		return localrelay.Reply{}, errors.New("本地桥的 Hub 地址未通过来源校验，已拒绝发送管理凭据")
	}
	secret := ""
	if c.rt != nil {
		secret = c.rt.adminSecret
	}
	return relayservice.PostHub(ctx, relayservice.PostOptions{
		BaseURL:     inst.meta.HubLoopback,
		AdminSecret: secret,
	}, inst.meta.ID, op, payload)
}

var (
	cloudRelayMu sync.Mutex
	cloudRelays  = map[string]*relayservice.Service{}
)

// cloudRelayService is the shared local-bridge service of one runtime.
//
// One service per runtime: a tunnel is a property of the person's
// network, not of one instance, and the state has to survive a restart of
// this process.
func cloudRelayService(rt *Runtime) *relayservice.Service {
	if rt == nil {
		return nil
	}
	cloudRelayMu.Lock()
	defer cloudRelayMu.Unlock()
	if svc, ok := cloudRelays[rt.root]; ok {
		return svc
	}
	svc := relayservice.New(&cloudRelayClient{rt: rt}, "", filepath.Join(rt.root, "relay"))
	cloudRelays[rt.root] = svc
	return svc
}

// relayIdentity is the caller the person's computer sees.
func relayIdentity(inst *instance) localrelay.Identity {
	if inst == nil {
		return localrelay.StaticIdentity{Kind: localrelay.CallerCloudAgent}
	}
	return localrelay.StaticIdentity{Kind: localrelay.CallerCloudAgent, ID: inst.meta.ID, Name: inst.meta.Name}
}

var (
	cloudSocksMu sync.Mutex
	cloudSocks   = map[string]cloudSocksBit{}
)

type cloudSocksBit struct {
	allowed bool
	at      time.Time
}

// cloudSocksAllowed reports the cached capability bit.
//
// The tool list is built on every turn and must not wait on a network
// call, so this only reads what the refresher learned. A bit that was
// never learned counts as off: the general proxy stays closed until the
// refresher has heard otherwise.
func cloudSocksAllowed(rt *Runtime, inst *instance) bool {
	if rt == nil || inst == nil {
		return false
	}
	cloudSocksMu.Lock()
	defer cloudSocksMu.Unlock()
	bit, ok := cloudSocks[inst.meta.ID]
	return ok && bit.allowed
}

// cloudSocksRefresh asks Hub whether this instance may open the general
// proxy and remembers the answer for a few minutes.
//
// The bit belongs to the instance and is off by default. The computer's
// own policy never turns it on, and a whitelist hit does not either.
func cloudSocksRefresh(ctx context.Context, rt *Runtime, inst *instance) bool {
	if rt == nil || inst == nil {
		return false
	}
	key := inst.meta.ID
	cloudSocksMu.Lock()
	bit, ok := cloudSocks[key]
	cloudSocksMu.Unlock()
	if ok && time.Since(bit.at) < 5*time.Minute {
		return bit.allowed
	}
	svc := cloudRelayService(rt)
	if svc == nil {
		return false
	}
	reply, err := svc.Post(ctx, relayIdentity(inst), "capabilities", nil)
	allowed := err == nil && reply.OK && reply.Socks
	cloudSocksMu.Lock()
	cloudSocks[key] = cloudSocksBit{allowed: allowed, at: time.Now()}
	cloudSocksMu.Unlock()
	return allowed
}

// cloudRelayTool returns the tool definition this turn may offer.
func (h *agentHost) cloudRelayTool() map[string]interface{} {
	ctx := h.turn
	if ctx == nil {
		ctx = context.Background()
	}
	return localRelayToolDef(cloudSocksAllowed(h.rt, h.inst))
}

// execLocalRelay runs one local_computer action.
func (h *agentHost) execLocalRelay(argsJSON string) (string, bool) {
	if h == nil || h.inst == nil || h.rt == nil {
		return "本地桥不可用：这一轮没有绑定云端实例。", true
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "action 参数无效。", true
	}
	ctx := h.turn
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = withRelayInstance(ctx, h.inst)
	svc := cloudRelayService(h.rt)
	if svc == nil {
		return "本地桥不可用：这个服务器没有配置本地桥服务。", true
	}
	ident := relayIdentity(h.inst)
	action := strings.ToLower(strings.TrimSpace(stringArg(args, "action")))
	switch action {
	case "status":
		return h.relayStatus(ctx, svc, ident)
	case "find_host":
		return h.relayFindHost(ctx, svc, ident, args)
	case "list":
		return h.relayList(ctx, svc, ident, stringArg(args, "path"))
	case "upload":
		return h.relayUpload(ctx, svc, ident, stringArg(args, "local_path"), stringArg(args, "remote_path"))
	case "download":
		return h.relayDownload(ctx, svc, ident, stringArg(args, "remote_path"), stringArg(args, "local_folder"), stringArg(args, "name"))
	case "lan_copy":
		return h.relayLANCopy(ctx, svc, ident, args)
	case "tunnel_open":
		return h.relayTunnel(ctx, svc, ident, localrelay.KindForward, stringArg(args, "host"), relayIntArg(args, "port"), relayIntArg(args, "local_port"), stringArg(args, "machine"))
	case "socks_open":
		// The tool list only shows the proxy when the bit was already on.
		// Here the answer is asked again: the owner may have turned it on
		// since the last refresh.
		if !cloudSocksRefresh(ctx, h.rt, h.inst) {
			return "这个云端实例没有开放通用代理，请在实例设置里开启后再用 socks_open。", true
		}
		return h.relayTunnel(ctx, svc, ident, localrelay.KindSocks, "", 0, relayIntArg(args, "local_port"), stringArg(args, "machine"))
	case "tunnel_list":
		return h.relayTunnels(ctx, svc, ident)
	case "tunnel_close":
		return h.relayClose(ctx, svc, ident, stringArg(args, "id"))
	}
	return "action 只能是 " + strings.Join(localRelayActions(true), "、") + "。", true
}

// relayFailure turns a relay error into a line the model can act on.
//
// The person's computer being offline is a normal state, not a fault: it
// gets its own wording so the model parks the work instead of retrying.
func relayFailure(err error) string {
	if err == nil {
		return ""
	}
	var relayErr *localrelay.Err
	if errors.As(err, &relayErr) {
		switch relayErr.Code {
		case localrelay.CodeOffline:
			return "用户的电脑当前没有连接，暂时访问不到它的文件或内网。请把这个步骤挂起，等用户上线后再继续，不要反复重试。"
		case localrelay.CodeTimeout:
			return "用户的电脑这次没有回应。请把这个步骤挂起，等用户上线后再继续，不要反复重试。"
		case localrelay.CodeDenied:
			return "用户的电脑拒绝了这次访问：" + relayErr.Error()
		case localrelay.CodeDisabled:
			return relayErr.Error()
		}
	}
	return relayErrText(err)
}

func relayErrText(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimSpace(err.Error())
}

func (h *agentHost) relayStatus(ctx context.Context, svc *relayservice.Service, ident localrelay.Identity) (string, bool) {
	reply, err := svc.Post(ctx, ident, "status", nil)
	if err != nil {
		return relayFailure(err), true
	}
	var b strings.Builder
	b.WriteString("用户的 MaClaw 客户端在线")
	if reply.Summary != nil {
		if reply.Summary.OS != "" {
			b.WriteString("（" + reply.Summary.OS + "）")
		}
		b.WriteString("。\n")
		s := reply.Summary
		if s.FilesEnabled {
			b.WriteString(fmt.Sprintf("本地文件：可用，单文件上限 %d MB。", s.MaxTransferMB))
			switch {
			case s.FilePermission == string(localrelay.AccessModeDenied):
				b.WriteString("当前调用方被禁止访问本地文件。\n")
			case s.FilePermission == string(localrelay.AccessModeFull):
				b.WriteString("当前调用方是完全控制，不再询问。\n")
			default:
				b.WriteString("新目录会先问用户。允许的目录：\n")
				for _, root := range s.Roots {
					b.WriteString("- " + root.Name + "\n")
				}
			}
		} else {
			b.WriteString("本地文件：用户已关闭。\n")
		}
		if s.NetworkEnabled {
			switch {
			case s.NetworkPermission == string(localrelay.AccessModeDenied):
				b.WriteString("内网访问：当前调用方被禁止。\n")
			case s.NetworkPermission == string(localrelay.AccessModeFull):
				b.WriteString("内网访问：完全控制，新主机不再询问。\n")
			default:
				b.WriteString("内网访问：新主机会先问用户。\n")
			}
		} else {
			b.WriteString("内网访问：用户已关闭。\n")
		}
	} else {
		b.WriteString("。\n")
	}
	if len(reply.Machines) > 0 {
		b.WriteString("在线的电脑（新的在前）：" + strings.Join(reply.Machines, "、") + "\n")
		b.WriteString("用户有多台电脑时，用 machine=<id> 指定要做的那台。\n")
	}
	if strings.TrimSpace(reply.MachineError) != "" {
		b.WriteString(strings.TrimSpace(reply.MachineError) + "\n")
	}
	return strings.TrimSpace(b.String()), false
}

func (h *agentHost) relayFindHost(ctx context.Context, svc *relayservice.Service, ident localrelay.Identity, args map[string]any) (string, bool) {
	host := strings.TrimSpace(stringArg(args, "host"))
	if host == "" {
		return "host 是必填的（ssh 用 port=22）。", true
	}
	port := relayIntArg(args, "port")
	if port <= 0 {
		port = 22
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	status, err := svc.Post(ctx, ident, "status", nil)
	if err != nil {
		return relayFailure(err), true
	}
	machines := status.Machines
	if named := strings.TrimSpace(stringArg(args, "machine")); named != "" {
		machines = []string{named}
	}
	if len(machines) == 0 && strings.TrimSpace(status.Machine) != "" {
		machines = []string{strings.TrimSpace(status.Machine)}
	}
	if len(machines) == 0 {
		return localrelay.ErrOffline.Error(), true
	}
	type reach struct {
		machine string
		addr    string
		err     error
	}
	results := make(chan reach, len(machines))
	for _, machine := range machines {
		go func(machine string) {
			pctx, pcancel := context.WithTimeout(ctx, 40*time.Second)
			defer pcancel()
			reply, err := svc.Post(pctx, ident, "reach_check", map[string]any{
				"machine": machine, "host": host, "port": port,
			})
			r := reach{machine: machine}
			if err != nil {
				r.err = err
			} else {
				r.addr = reply.Addr
			}
			results <- r
		}(machine)
	}
	var owners, unknown, unreachable []string
	var lines []string
	for range machines {
		r := <-results
		switch {
		case r.err == nil:
			lines = append(lines, fmt.Sprintf("- %s: 可以到达（%s）", r.machine, r.addr))
			owners = append(owners, r.machine)
		case localrelay.CodeOf(r.err) == localrelay.CodeOffline || localrelay.CodeOf(r.err) == localrelay.CodeTimeout:
			lines = append(lines, fmt.Sprintf("- %s: 未知（电脑没有回应）", r.machine))
			unknown = append(unknown, r.machine)
		default:
			lines = append(lines, fmt.Sprintf("- %s: 到达不了（%s）", r.machine, relayErrText(r.err)))
			unreachable = append(unreachable, r.machine)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "地址 %s:%d 在用户各台电脑上的情况：\n", host, port)
	b.WriteString(strings.Join(lines, "\n"))
	switch len(owners) {
	case 1:
		fmt.Fprintf(&b, "\n能到达它的是 %s。隧道和其它操作都用 machine=%s。", owners[0], owners[0])
	case 0:
		b.WriteString("\n现在没有电脑说它能到达这个地址。请把地址所属的网络告诉用户，或者请用户打开网络中继。")
	default:
		fmt.Fprintf(&b, "\n能到达它的电脑有：%s。用 machine=<id> 指定一台。", strings.Join(owners, "、"))
	}
	if len(unknown) > 0 {
		fmt.Fprintf(&b, "\n%s 没有回应：按「未知」报告，不要当成到达不了。", strings.Join(unknown, "、"))
	}
	return strings.TrimSpace(b.String()), false
}

func (h *agentHost) relayList(ctx context.Context, svc *relayservice.Service, ident localrelay.Identity, p string) (string, bool) {
	reply, err := svc.Post(ctx, ident, "list", map[string]any{"path": p})
	if err != nil {
		return relayFailure(err), true
	}
	var b strings.Builder
	if strings.TrimSpace(p) == "" {
		b.WriteString("用户电脑上允许的目录：\n")
		for _, e := range reply.Entries {
			mode := "read"
			if e.Write {
				mode = "read+write"
			}
			b.WriteString(e.Name + " (" + mode + ")\n")
		}
		return strings.TrimSpace(b.String()), false
	}
	fmt.Fprintf(&b, "%s（%d 项）：\n", reply.Path, len(reply.Entries))
	for _, e := range reply.Entries {
		if e.Dir {
			b.WriteString("[dir] " + e.Name + "\n")
			continue
		}
		fmt.Fprintf(&b, "%s  %s  %s\n", e.Name, localrelay.HumanSize(e.Size), e.ModTime)
	}
	return strings.TrimSpace(b.String()), false
}

// relayUpload copies one file from the person's computer into this
// workspace. The bytes travel through the bridge, never through the
// model.
func (h *agentHost) relayUpload(ctx context.Context, svc *relayservice.Service, ident localrelay.Identity, local, remote string) (string, bool) {
	if strings.TrimSpace(local) == "" {
		return "local_path 是必填的：用户电脑上的文件。", true
	}
	// The destination is resolved first: a path that leaves the
	// workspace never reaches Hub, so no grant is spent on it.
	dest := ""
	if strings.TrimSpace(remote) != "" {
		resolved, err := resolveInJail(h.root, remote)
		if err != nil {
			return "remote 路径必须留在工作区里：" + remote, true
		}
		dest = resolved
	}
	reply, err := svc.Post(ctx, ident, "grant_to_cloud", map[string]any{"path": local, "remote": remote})
	if err != nil {
		return relayFailure(err), true
	}
	name := localrelay.SafeName(reply.Name)
	if name == "" {
		name = "file"
	}
	if dest == "" {
		dest = filepath.Join(h.root, name)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "工作区里建目录失败：" + err.Error(), true
	}
	conn, err := h.relayDialer(ctx, reply.Token).Get(ctx)
	if err != nil {
		return relayFailure(err), true
	}
	defer conn.Close()
	f, err := os.Create(dest)
	if err != nil {
		return "在工作区里建文件失败：" + err.Error(), true
	}
	defer f.Close()
	written, err := io.Copy(f, io.LimitReader(conn, reply.Size))
	if err != nil {
		return "从用户电脑取文件失败：" + err.Error(), true
	}
	return fmt.Sprintf("已把用户电脑上的 %s（%s）复制到工作区 %s。", name, localrelay.HumanSize(written), dest), false
}

// relayDownload copies one file from this workspace to the person's
// computer.
func (h *agentHost) relayDownload(ctx context.Context, svc *relayservice.Service, ident localrelay.Identity, remote, folder, name string) (string, bool) {
	src := strings.TrimSpace(remote)
	if src == "" {
		return "remote_path 是必填的：工作区里的文件。", true
	}
	// The file has to be inside this workspace: the path comes from the
	// model, and an absolute path would read any file on this server.
	resolved, err := resolveInJail(h.root, src)
	if err != nil {
		return "remote_path 必须指向工作区里的一个文件。", true
	}
	src = resolved
	info, statErr := os.Stat(src)
	if statErr != nil || info.IsDir() {
		return "remote_path 必须指向工作区里的一个文件（目录请先打包）。", true
	}
	if strings.TrimSpace(name) == "" {
		name = filepath.Base(src)
	}
	reply, err := svc.Post(ctx, ident, "grant_to_local", map[string]any{"path": folder, "name": name, "remote": src})
	if err != nil {
		return relayFailure(err), true
	}
	conn, err := h.relayDialer(ctx, reply.Token).Put(ctx, info.Size())
	if err != nil {
		return relayFailure(err), true
	}
	defer conn.Close()
	f, err := os.Open(src)
	if err != nil {
		return "打开工作区文件失败：" + err.Error(), true
	}
	defer f.Close()
	if _, err := io.Copy(conn, f); err != nil {
		return "把文件送到用户电脑失败：" + err.Error(), true
	}
	return fmt.Sprintf("已把工作区的 %s（%s）复制到用户电脑上，保存为 %s。", filepath.Base(src), localrelay.HumanSize(info.Size()), name), false
}

// relayLANCopy asks the person's computer to pull one file straight from
// a host on its own network. The bytes never reach this process.
func (h *agentHost) relayLANCopy(ctx context.Context, svc *relayservice.Service, ident localrelay.Identity, args map[string]any) (string, bool) {
	host := strings.TrimSpace(stringArg(args, "host"))
	user := strings.TrimSpace(stringArg(args, "user"))
	remote := strings.TrimSpace(stringArg(args, "remote_path"))
	folder := strings.TrimSpace(stringArg(args, "local_folder"))
	name := strings.TrimSpace(stringArg(args, "name"))
	port := relayIntArg(args, "port")
	if port <= 0 {
		port = 22
	}
	if host == "" || user == "" || remote == "" {
		return "host、user、remote_path 是必填的：用户内网源机器上的 SSH 登录与文件。", true
	}
	password := stringArg(args, "password")
	privateKey := stringArg(args, "private_key")
	if password == "" && strings.TrimSpace(privateKey) == "" {
		return "lan_copy 需要 password 或 private_key，请向用户要登录凭据，不要猜。", true
	}
	reply, err := svc.Post(ctx, ident, "lan_copy", map[string]any{
		"path": folder, "name": name,
		"host": host, "port": port, "user": user,
		"password": password, "private_key": privateKey, "key_passphrase": stringArg(args, "key_passphrase"),
		"remote_path": remote,
	})
	if err != nil {
		return relayFailure(err), true
	}
	shown := reply.Name
	if strings.TrimSpace(shown) == "" {
		shown = filepath.Base(remote)
	}
	return fmt.Sprintf("已把 %s@%s:%d 上的 %s 直接复制到用户电脑的 %s（字节没有经过云端）。", user, host, port, shown, reply.Path), false
}

// relayDialer is the tunnel client for this instance.
func (h *agentHost) relayDialer(ctx context.Context, token string) *localrelay.ConnDialer {
	hub := ""
	if h.inst != nil {
		hub = h.inst.meta.HubLoopback
	}
	return &localrelay.ConnDialer{HubURL: hub, Token: token}
}

func relayIntArg(args map[string]any, key string) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		return n
	}
	return 0
}
