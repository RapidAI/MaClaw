package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/cloudagent"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
	"github.com/gorilla/websocket"
)

// localRelay is this Hub's broker between bots (through MaClawSrv and the
// cloud desktop) and the person's own computer (through their MaClaw GUI).
var localRelay = &localrelay.Broker{}

var localRelayUpgrader = websocket.Upgrader{
	CheckOrigin:     func(r *http.Request) bool { return true },
	ReadBufferSize:  64 << 10,
	WriteBufferSize: 64 << 10,
}

func localRelayKey(tenantID, userID string) string {
	owner, _ := desktop.SplitDesktopUser(strings.TrimSpace(userID))
	return localrelay.UserKey(store.NormalizeTenantID(tenantID), owner)
}

// wireLocalRelaySSH projects port-22 LAN relays into the bot SSH panel owned
// by botmgmt. The sshtool panel otherwise says "no SSH" while the bot is in
// fact reaching a LAN machine through the person's computer, which was both
// invisible and misleading. The row is synthetic (session id relay:<grant>);
// closing it revokes the Hub grant so the cloud-side listener can no longer
// use it.
func wireLocalRelaySSH(svc *botmgmt.Service) {
	if svc == nil {
		return
	}
	svc.LocalRelaySSHState = func(tenantID, userID, _ string) []botmgmt.SSHSessionView {
		// The panel is owner-scoped like the real SSH pool. Include relays of
		// every bot and name the bot in the detail line; hiding Bot 3's relay
		// while viewing Bot 4 would recreate the same false empty state.
		grants := localRelay.List(localRelayKey(tenantID, userID), "")
		out := make([]botmgmt.SSHSessionView, 0, len(grants))
		for _, g := range grants {
			if g.Kind != localrelay.KindForward || g.Port != 22 {
				continue
			}
			status := "connected"
			if g.Active > 0 {
				status = "active"
			}
			target := fmt.Sprintf("%s:%d", strings.TrimSpace(g.Host), g.Port)
			botName := strings.TrimSpace(g.BotName)
			if botName == "" {
				botName = strings.TrimSpace(g.BotID)
			}
			detail := fmt.Sprintf("本机网络中继到 %s；已承载 %d 次连接（%s 出 / %s 入）", target, g.Uses, localrelay.HumanSize(g.BytesUp), localrelay.HumanSize(g.BytesDown))
			if botName != "" {
				detail += "；" + botName + " 使用"
			}
			out = append(out, botmgmt.SSHSessionView{
				SessionID:  "relay:" + g.ID,
				HostID:     target,
				HostLabel:  strings.TrimSpace(g.Host) + "（本机中继）",
				Status:     status,
				LastOutput: detail,
				CreatedAt:  g.Created.Format(time.RFC3339),
				UpdatedAt:  g.LastUsed.Unix(),
			})
		}
		return out
	}
	svc.CloseLocalRelaySSH = func(tenantID, userID, _ string, sessionID string) error {
		id := strings.TrimPrefix(strings.TrimSpace(sessionID), "relay:")
		if id == "" || !localRelay.Revoke(localRelayKey(tenantID, userID), id) {
			return botmgmt.ErrNotFound
		}
		return nil
	}
}

// GetLocalRelayLinkHandler is the GUI's outbound link. The person's machine
// credential authenticates it; the link carries only this person's streams.
func GetLocalRelayLinkHandler(identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		ws, err := localRelayUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		key := localRelayKey(principal.TenantID, principal.UserID)
		machine := strings.TrimSpace(r.Header.Get("X-Machine-ID"))
		log.Printf("[local-relay] link up user=%s machine=%s", strings.TrimSpace(principal.UserID), machine)
		_ = localRelay.Attach(context.Background(), key, machine, localrelay.NewWSConn(ws))
		log.Printf("[local-relay] link down user=%s machine=%s", strings.TrimSpace(principal.UserID), machine)
	}
}

// LocalRelayConnectHandler is where the cloud desktop's helper connects with
// a grant token. The token is the only credential: it names one person, one
// bot, and one file or target, and it is minted only through the desktop API.
func LocalRelayConnectHandler() http.HandlerFunc {
	return localRelay.ServeConnect
}

// clipRelayAuditField keeps one audit log field bounded: a request can
// carry an arbitrarily long path or name, and the log line must stay small
// and on one line.
func clipRelayAuditField(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 || len(s) <= max {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

// normalizeRelayACPTarget normalizes the acp_grant target field. Empty is
// allowed on request but resolves to the built-in default target; an id with
// characters outside the allowed set is rejected before it reaches a computer.
func normalizeRelayACPTarget(raw string) (string, error) {
	target := localrelay.ACPTargetDefault
	if trimmed := strings.ToLower(strings.TrimSpace(raw)); trimmed != "" {
		target = trimmed
	}
	if len(target) > 64 {
		return "", &localrelay.Err{Code: localrelay.CodeInvalid, Message: "target 过长"}
	}
	for _, r := range target {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return "", &localrelay.Err{Code: localrelay.CodeInvalid, Message: "target 只能包含字母、数字、-、_ 和 ."}
	}
	return target, nil
}

type localRelayRequest struct {
	TenantID   string `json:"tenant_id"`
	UserID     string `json:"user_id"`
	InstanceID string `json:"instance_id"`
	RunID      string `json:"run_id"`
	Op         string `json:"op"`
	Path       string `json:"path"`
	Name       string `json:"name"`
	Remote     string `json:"remote"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	ID         string `json:"id"`
	// Ref is a file in the bot file store (op fetch_to_local).
	Ref string `json:"ref"`
	// User, Password, PrivateKey and RemotePath are one constrained LAN SSH
	// pull (op lan_copy). Hub forwards them inside this request only; they are
	// not logged or stored. Credential names a login saved on the person's
	// computer instead of sending the secret across Hub.
	User               string `json:"user"`
	Password           string `json:"password"`
	PrivateKey         string `json:"private_key"`
	KeyPassphrase      string `json:"key_passphrase"`
	RemotePath         string `json:"remote_path"`
	HostKeyFingerprint string `json:"host_key_fingerprint"`
	Credential         string `json:"credential"`
	// Text is the body of read_text/write_text (op).
	Text string `json:"text"`
	// Server, Tool and Args are one stdio MCP call (op mcp_call).
	Server string `json:"server"`
	Tool   string `json:"tool"`
	Args   string `json:"args"`

	// Machine names one computer of this person to serve the request.
	// Empty means the newest live computer of this person.
	Machine string `json:"machine"`

	// Target names the local ACP target for acp_grant (empty = maclaw).
	Target string `json:"target"`

	// SocksAllowed is the caller's SOCKS capability bit. It is not part of
	// the wire body: each entry decides it from its own state (MBot keeps
	// the old behaviour, a cloud agent needs the instance bit on). The
	// computer's own "full control" never turns it on.
	SocksAllowed bool `json:"-"`
}

func writeRelayFailure(w http.ResponseWriter, err error) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": false, "code": localrelay.CodeOf(err), "error": err.Error()})
}

// relayMachineField adds the computer that answered to a relay reply. The
// person may have several computers online, on different networks, and a
// result that does not say which one answered cannot be told apart from a
// result about the computer the person is sitting in front of.
func relayMachineField(out map[string]any, machine string) map[string]any {
	if machine = strings.TrimSpace(machine); machine != "" {
		out["machine"] = machine
	}
	return out
}

// PostLocalRelayHandler is MaClawSrv's side: status, listing, and minting
// tokens after the GUI approved the file or target. Each answer is the
// GUI's own result, or the exact reason it could not be reached.
// serveLocalRelayOp runs one relay op for one caller. The MBot entry and
// the cloud-agent entry share it, so both sides behave the same: the only
// differences between them are the caller recorded on the request and the
// SOCKS capability bit.
func serveLocalRelayOp(ctx context.Context, key string, base localrelay.Request, in localRelayRequest) (opOut map[string]any, opErr error) {
	botID, botName := base.BotID, base.BotName
	started := time.Now()
	defer func() {
		code := "ok"
		if opErr != nil {
			code = localrelay.CodeOf(opErr)
		} else if opOut != nil {
			if ok, _ := opOut["ok"].(bool); !ok {
				code, _ = opOut["code"].(string)
				if strings.TrimSpace(code) == "" {
					code = "denied"
				}
			}
		}
		machine := ""
		if opOut != nil {
			machine, _ = opOut["machine"].(string)
		}
		// One audit line per relay op. Request bodies and credentials are
		// deliberately absent: only who asked, what, where, and the result.
		path := strings.TrimSpace(in.Path)
		if path == "" {
			path = strings.TrimSpace(in.RemotePath)
		}
		log.Printf("[local-relay-audit] op=%q caller=%q bot=%q machine=%q target=%q path=%q host=%q port=%d server=%q tool=%q code=%q ms=%d",
			clipRelayAuditField(in.Op, 64), clipRelayAuditField(base.Caller, 64), clipRelayAuditField(botID, 128), clipRelayAuditField(machine, 128),
			clipRelayAuditField(strings.TrimSpace(in.Target), 64),
			clipRelayAuditField(path, 512), clipRelayAuditField(in.Host, 256), in.Port,
			clipRelayAuditField(in.Server, 128), clipRelayAuditField(in.Tool, 128), clipRelayAuditField(code, 64),
			time.Since(started).Milliseconds())
	}()
	owner, _ := desktop.SplitDesktopUser(strings.TrimSpace(in.UserID))
	ping := func() (*localrelay.Summary, string, error) {
		req := base
		req.Op = localrelay.OpPing
		pctx, pcancel := context.WithTimeout(ctx, 20*time.Second)
		defer pcancel()
		resp, err := localRelay.Call(pctx, key, req)
		if err != nil {
			return nil, "", err
		}
		sum := resp.Summary
		if sum == nil {
			sum = &localrelay.Summary{}
		}
		return sum, resp.Machine, nil
	}
	switch strings.TrimSpace(in.Op) {
	case "read_text":
		req := base
		req.Op, req.Path = localrelay.OpReadText, in.Path
		resp, err := localRelay.Call(ctx, key, req)
		if err != nil {
			return nil, err
		}
		return relayMachineField(map[string]any{"ok": true, "path": resp.Path, "name": resp.Name, "size": resp.Size, "text": resp.Text}, resp.Machine), nil
	case "write_text":
		if len(in.Text) > localrelay.MaxTextBytes {
			return nil, &localrelay.Err{Code: localrelay.CodeTooLarge, Message: fmt.Sprintf("the text is %s, above the %d KB small-text limit; use upload for larger files", localrelay.HumanSize(int64(len(in.Text))), localrelay.MaxTextBytes>>10)}
		}
		req := base
		req.Op, req.Path, req.Name, req.Text = localrelay.OpWriteText, in.Path, in.Name, in.Text
		resp, err := localRelay.Call(ctx, key, req)
		if err != nil {
			return nil, err
		}
		return relayMachineField(map[string]any{"ok": true, "path": resp.Path, "name": resp.Name, "size": resp.Size}, resp.Machine), nil
	case "status":
		online, machine, since := localRelay.Online(key)
		out := map[string]any{"ok": true, "online": online, "bot_id": botID, "bot_name": botName}
		if machines := localRelay.Machines(key); len(machines) > 0 {
			out["machines"] = machines
		}
		if online {
			out["machine"] = machine
			out["since"] = since.Format(time.RFC3339)
			sum, served, err := ping()
			switch {
			case err == nil:
				out["summary"] = sum
				if served != "" {
					out["machine"] = served
				}
			case strings.TrimSpace(in.Machine) == "":
				return nil, err
			default:
				// The computer the caller named is offline. The list
				// above still answers, so the caller can pick one that
				// is online instead of being told to ask again.
				out["machine_error"] = err.Error()
			}
		}
		out["grants"] = localRelay.List(key, botID)
		return out, nil
	case "list":
		req := base
		req.Op, req.Path = localrelay.OpList, in.Path
		resp, err := localRelay.Call(ctx, key, req)
		if err != nil {
			return nil, err
		}
		return relayMachineField(map[string]any{"ok": true, "path": resp.Path, "entries": resp.Entries, "truncated": resp.Truncated, "summary": resp.Summary}, resp.Machine), nil
	case "grant_to_cloud":
		req := base
		req.Op, req.Path = localrelay.OpCheckRead, in.Path
		resp, err := localRelay.Call(ctx, key, req)
		if err != nil {
			return nil, err
		}
		g := localRelay.Mint(localrelay.Grant{Key: key, BotID: botID, BotName: botName, Caller: base.Caller, RunID: base.RunID, Kind: localrelay.KindToCloud, LocalPath: resp.Path, Name: resp.Name, Size: resp.Size, Remote: base.Remote, Machine: resp.Machine})
		log.Printf("[local-relay] grant op=%s kind=%s caller=%s machine=%s id=%s", in.Op, g.Kind, g.Caller, g.Machine, g.ID)
		return relayMachineField(map[string]any{"ok": true, "id": g.ID, "token": g.Token, "local_path": resp.Path, "name": resp.Name, "size": resp.Size}, resp.Machine), nil
	case "grant_to_local":
		sum, _, err := ping()
		if err != nil {
			return nil, err
		}
		req := base
		req.Op, req.Path, req.Name = localrelay.OpCheckWrite, in.Path, in.Name
		resp, err := localRelay.Call(ctx, key, req)
		if err != nil {
			return nil, err
		}
		max := int64(sum.MaxTransferMB) << 20
		g := localRelay.Mint(localrelay.Grant{Key: key, BotID: botID, BotName: botName, Caller: base.Caller, RunID: base.RunID, Kind: localrelay.KindToLocal, LocalPath: resp.Path, Name: resp.Name, MaxSize: max, Remote: base.Remote, Machine: resp.Machine})
		log.Printf("[local-relay] grant op=%s kind=%s caller=%s machine=%s id=%s", in.Op, g.Kind, g.Caller, g.Machine, g.ID)
		return relayMachineField(map[string]any{"ok": true, "id": g.ID, "token": g.Token, "folder": resp.Path, "name": resp.Name, "max_bytes": max}, resp.Machine), nil
	case "fetch_to_local":
		// The cloud file is already in Hub's bot file store; the person's
		// computer pulls it over HTTP (Range, resume) into the folder.
		if botFiles == nil {
			return nil, &localrelay.Err{Code: localrelay.CodeFailed, Message: "this server has no file store"}
		}
		tenant, fileOwner := botFileOwner(in.TenantID, owner)
		m, err := botFiles.Get(tenant, fileOwner, strings.TrimSpace(in.Ref))
		if err != nil {
			return nil, &localrelay.Err{Code: localrelay.CodeNotFound, Message: "the uploaded file is not on the server: " + err.Error()}
		}
		link, _ := botFiles.SignedPath(m)
		req := base
		req.Path, req.Name, req.Size, req.URL, req.Ref, req.SHA256 = in.Path, firstNonBlank(in.Name, m.Name), m.Size, link, m.ID, m.SHA256
		resp, err := localRelay.Fetch(ctx, key, req, 9*time.Minute)
		if err != nil {
			return nil, err
		}
		out := map[string]any{"ok": true, "state": firstNonBlank(resp.State, "done"), "path": resp.Path, "name": resp.Name, "size": m.Size}
		return relayMachineField(out, resp.Machine), nil
	case "grant_forward", "grant_socks":
		// The SOCKS capability bit is the only thing that opens a general
		// proxy. The computer's own "full control" and a whitelist hit
		// never turn it on: this is the instance's own capability. It is
		// checked before the computer is asked, so a caller without the
		// bit learns the reason right away instead of waiting for a
		// computer that may be asleep.
		if in.Op == "grant_socks" && !in.SocksAllowed {
			return nil, &localrelay.Err{Code: localrelay.CodeDisabled, Message: "this cloud instance did not open the general proxy; turn it on in the instance settings"}
		}
		sum, _, err := ping()
		if err != nil {
			return nil, err
		}
		if !sum.NetworkEnabled {
			return nil, &localrelay.Err{Code: localrelay.CodeDisabled, Message: "the person turned off network access on their computer (本地访问设置)"}
		}
		g := localrelay.Grant{Key: key, BotID: botID, BotName: botName, Caller: base.Caller, RunID: base.RunID, Kind: localrelay.KindSocks, Idle: time.Duration(sum.TunnelIdleMinutes) * time.Minute}
		addr := ""
		if in.Op == "grant_forward" {
			req := base
			req.Op, req.Host, req.Port = localrelay.OpCheckDial, strings.TrimSpace(in.Host), in.Port
			resp, err := localRelay.Call(ctx, key, req)
			if err != nil {
				return nil, err
			}
			g.Kind, g.Host, g.Port, addr = localrelay.KindForward, req.Host, req.Port, resp.Addr
			g.Machine = resp.Machine
		} else {
			// A SOCKS proxy resolves every host on the computer that
			// serves it. It stays on that computer instead of following
			// whoever answers next, so the network it reaches does not
			// change under the bot's feet. A computer the caller named
			// wins over the newest one online.
			machine := strings.TrimSpace(in.Machine)
			if machine == "" {
				_, machine, _ = localRelay.Online(key)
			}
			g.Machine = machine
		}
		g = localRelay.Mint(g)
		return relayMachineField(map[string]any{"ok": true, "id": g.ID, "token": g.Token, "kind": g.Kind, "addr": addr, "idle_minutes": g.IdleMin, "expires": g.Expires.Format(time.RFC3339)}, g.Machine), nil
	case "lan_copy":
		// The computer pulls bytes directly from the SSH host. This Hub
		// process forwards only the small control request and result.
		req := base
		req.Path, req.Name = in.Path, in.Name
		req.Host, req.Port = strings.TrimSpace(in.Host), in.Port
		req.User, req.Password = strings.TrimSpace(in.User), in.Password
		req.PrivateKey, req.KeyPassphrase = in.PrivateKey, in.KeyPassphrase
		req.RemotePath, req.HostKeyFingerprint = strings.TrimSpace(in.RemotePath), strings.TrimSpace(in.HostKeyFingerprint)
		req.Credential = strings.TrimSpace(in.Credential)
		resp, err := localRelay.LanCopy(ctx, key, req, 9*time.Minute)
		if err != nil {
			return nil, err
		}
		return relayMachineField(map[string]any{"ok": true, "state": firstNonBlank(resp.State, "done"), "path": resp.Path, "name": resp.Name, "size": resp.Size}, resp.Machine), nil
	case "reach_check":
		// Which of the person's computers can reach this address? They
		// may sit on different networks, and an address learned on one
		// of them is unreachable from another, so the bot has to know
		// the owner of the address before it opens a tunnel there. The
		// computer is named in the request: a named computer answers or
		// nobody does, so the answer never lands on another one.
		req := base
		req.Op, req.Host, req.Port = localrelay.OpReachCheck, strings.TrimSpace(in.Host), in.Port
		resp, err := localRelay.Call(ctx, key, req)
		if err != nil && localrelay.CodeOf(err) == localrelay.CodeInvalid &&
			strings.Contains(strings.ToLower(err.Error()), "unknown request") {
			// An older GUI does not know reach_check; fall back to the
			// old check-and-dial probe so it keeps answering.
			req.Op = localrelay.OpDial
			resp, err = localRelay.Call(ctx, key, req)
		}
		if err != nil {
			// The computer is named when it answered and refused: the
			// broker fills the machine in before it reads the refusal.
			// When nobody answered there is no machine to name, and the
			// error text says which computer was asked for.
			return relayMachineField(map[string]any{"ok": false, "code": localrelay.CodeOf(err), "error": err.Error()}, resp.Machine), nil
		}
		return relayMachineField(map[string]any{"ok": true, "addr": resp.Addr}, resp.Machine), nil
	case "mcp_call":
		req := base
		req.Op = localrelay.OpMCP
		req.Server, req.Tool, req.Args = strings.TrimSpace(in.Server), strings.TrimSpace(in.Tool), in.Args
		resp, err := localRelay.Call(ctx, key, req)
		if err != nil {
			return nil, err
		}
		return relayMachineField(map[string]any{"ok": true, "text": resp.Text}, resp.Machine), nil
	case "acp_grant":
		// The local ACP host stays on the person's computer and its token
		// never leaves it. The grant only carries the approved stream.
		target, terr := normalizeRelayACPTarget(in.Target)
		if terr != nil {
			return nil, terr
		}
		if target != localrelay.ACPTargetDefault {
			// A non-default target must be advertised by a GUI that knows
			// targets at all. An older GUI drops the unknown field and would
			// silently connect the default Mode B host, so check the summary
			// first and refuse with an upgrade hint when acp_targets is absent.
			sum, _, perr := ping()
			if perr != nil {
				return nil, perr
			}
			if sum.ACPTargets == nil {
				return nil, &localrelay.Err{
					Code:    localrelay.CodeDisabled,
					Message: "本机 MaClaw 需要升级以支持 ACP 目标（当前版本只支持默认 maclaw 目标）",
				}
			}
			offered := false
			for _, t := range sum.ACPTargets {
				if !strings.EqualFold(strings.TrimSpace(t.ID), target) {
					continue
				}
				offered = true
				if !t.Available {
					detail := strings.TrimSpace(t.Detail)
					if detail == "" {
						detail = "目标当前不可用"
					}
					return nil, &localrelay.Err{
						Code:    localrelay.CodeFailed,
						Message: fmt.Sprintf("本机的 ACP 目标 %q 当前不可用：%s", target, detail),
					}
				}
				break
			}
			if !offered {
				return nil, &localrelay.Err{
					Code:    localrelay.CodeNotFound,
					Message: fmt.Sprintf("本机的本地 ACP 目标里没有 %q（可能未注册、未启用或未允许云 Bot；请在本机 MaClaw 的 设置 → 编程工具 → 本地 ACP 目标 中检查）", target),
				}
			}
		}
		req := base
		req.Op = localrelay.OpCheckACP
		req.ACPTarget = target
		resp, err := localRelay.Call(ctx, key, req)
		if err != nil {
			return nil, err
		}
		g := localRelay.Mint(localrelay.Grant{
			Key: key, BotID: botID, BotName: botName, Caller: base.Caller, RunID: base.RunID,
			Kind: localrelay.KindACP, Machine: resp.Machine, ACPTarget: target,
		})
		log.Printf("[local-relay] grant op=%s kind=%s caller=%s machine=%s target=%s id=%s", in.Op, g.Kind, g.Caller, g.Machine, g.ACPTarget, g.ID)
		return relayMachineField(map[string]any{
			"ok": true, "id": g.ID, "token": g.Token, "kind": g.Kind, "target": g.ACPTarget,
			"idle_minutes": g.IdleMin, "expires": g.Expires.Format(time.RFC3339),
		}, resp.Machine), nil
	case "close":
		// A caller closes only a grant of its own bot / instance: List is
		// filtered by bot id, and closing must not reach another bot's tunnel.
		found := localRelay.RevokeForBot(key, botID, strings.TrimSpace(in.ID))
		return map[string]any{"ok": true, "closed": found}, nil
	case "grants":
		return map[string]any{"ok": true, "grants": localRelay.List(key, botID)}, nil
	case "capabilities":
		// What this caller may open at all. The SOCKS bit is the
		// instance's own capability: the computer's policy never turns it
		// on, so the caller can keep the tool out of its list.
		return map[string]any{"ok": true, "socks": in.SocksAllowed}, nil
	default:
		return nil, errors.New("unknown relay op " + in.Op)
	}
}

// PostLocalRelayHandler is MaClawSrv's side: status, listing, and minting
// tokens after the GUI approved the file or target. Each answer is the
// GUI's own result, or the exact reason it could not be reached.
func PostLocalRelayHandler(bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in localRelayRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid relay request")
			return
		}
		owner, isolatedBot := desktop.SplitDesktopUser(strings.TrimSpace(in.UserID))
		if strings.TrimSpace(in.TenantID) == "" || owner == "" {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "tenant_id and user_id are required")
			return
		}
		key := localRelayKey(in.TenantID, owner)
		botID, botName := strings.TrimSpace(in.InstanceID), ""
		if bots != nil {
			bot, err := bots.BotByInstance(r.Context(), in.TenantID, owner, in.InstanceID)
			if err != nil && isolatedBot != "" {
				bot, err = bots.BotByInstance(r.Context(), in.TenantID, owner, isolatedBot)
			}
			if err == nil {
				botID, botName = bot.ID, bot.Name
			}
		}
		if botID == "" {
			botID = firstNonBlank(isolatedBot, "bot")
		}
		base := localrelay.Request{BotID: botID, BotName: botName, Caller: string(localrelay.CallerMBot), RunID: strings.TrimSpace(in.RunID), Remote: strings.TrimSpace(in.Remote), Machine: strings.TrimSpace(in.Machine)}
		ctx, cancel := context.WithTimeout(r.Context(), 11*time.Minute)
		defer cancel()
		// MBot has always been able to open a SOCKS tunnel. The computer
		// still decides which hosts the tunnel may reach.
		in.SocksAllowed = true
		out, err := serveLocalRelayOp(ctx, key, base, in)
		if err != nil {
			writeRelayFailure(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// CloudAgentRelayHandler is the cloud agent's way into the person's
// computer. The instance id in the path is the only identity: the tenant
// and the owner are resolved on the server, so a cloud agent can never
// reach another person's computer by naming one in the body.
func CloudAgentRelayHandler(svc *cloudagent.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "云端运行时不可用")
			return
		}
		id := strings.TrimSpace(r.PathValue("id"))
		tenantID, ownerID, srvNode, err := svc.InstanceOwner(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "没有找到这个云端实例")
			return
		}
		// A node srv reaches Hub over the open network, so its admin
		// secret is the gate; the public connection stays loopback-only.
		isNode, authed := svc.SrvAuth(r.Context(), tenantID, srvNode, r.Header.Get("X-MaClaw-Admin-Secret"))
		if !isNode && !cloudagent.LoopbackAddr(r.RemoteAddr) {
			writeError(w, http.StatusForbidden, "FORBIDDEN", "云端运行时不可用")
			return
		}
		if !authed {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "管理凭证无效")
			return
		}
		// The same switch that decides whether this owner's cloud agents may
		// run decides whether they may reach the person's computer: a scope
		// the admin turned off takes the bridge with it.
		_, _, enabled, err := svc.EffectiveLimits(r.Context(), tenantID, ownerID)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "云端运行时不可用")
			return
		}
		if !enabled {
			writeError(w, http.StatusForbidden, "CLOUD_AGENTS_DISABLED", cloudagent.DisabledMessage)
			return
		}
		var in localRelayRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid relay request")
			return
		}
		// The body may not name a tenant or an owner: the instance id
		// already decided both.
		in.TenantID, in.UserID = tenantID, ownerID
		name, err := svc.InstanceName(r.Context(), tenantID, ownerID, id)
		if err != nil {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "没有找到这个云端实例")
			return
		}
		socks, err := svc.RelaySocksEnabled(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "没有找到这个云端实例")
			return
		}
		base := localrelay.Request{BotID: id, BotName: name, Caller: string(localrelay.CallerCloudAgent), RunID: strings.TrimSpace(in.RunID), Remote: strings.TrimSpace(in.Remote), Machine: strings.TrimSpace(in.Machine)}
		in.SocksAllowed = socks
		ctx, cancel := context.WithTimeout(r.Context(), 11*time.Minute)
		defer cancel()
		out, err := serveLocalRelayOp(ctx, localRelayKey(tenantID, ownerID), base, in)
		if err != nil {
			writeRelayFailure(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func firstNonBlank(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
