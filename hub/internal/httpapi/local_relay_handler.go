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
	// not logged or stored.
	User               string `json:"user"`
	Password           string `json:"password"`
	PrivateKey         string `json:"private_key"`
	KeyPassphrase      string `json:"key_passphrase"`
	RemotePath         string `json:"remote_path"`
	HostKeyFingerprint string `json:"host_key_fingerprint"`
	// Server, Tool and Args are one stdio MCP call (op mcp_call).
	Server string `json:"server"`
	Tool   string `json:"tool"`
	Args   string `json:"args"`

	// Machine names one computer of this person to serve the request.
	// Empty means the newest live computer of this person.
	Machine string `json:"machine"`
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
func PostLocalRelayHandler(bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in localRelayRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in); err != nil {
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
		base := localrelay.Request{BotID: botID, BotName: botName, RunID: strings.TrimSpace(in.RunID), Remote: strings.TrimSpace(in.Remote), Machine: strings.TrimSpace(in.Machine)}
		ctx, cancel := context.WithTimeout(r.Context(), 11*time.Minute)
		defer cancel()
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
					writeRelayFailure(w, err)
					return
				default:
					// The computer the caller named is offline. The list
					// above still answers, so the caller can pick one that
					// is online instead of being told to ask again.
					out["machine_error"] = err.Error()
				}
			}
			out["grants"] = localRelay.List(key, botID)
			writeJSON(w, http.StatusOK, out)
		case "list":
			req := base
			req.Op, req.Path = localrelay.OpList, in.Path
			resp, err := localRelay.Call(ctx, key, req)
			if err != nil {
				writeRelayFailure(w, err)
				return
			}
			writeJSON(w, http.StatusOK, relayMachineField(map[string]any{"ok": true, "path": resp.Path, "entries": resp.Entries, "truncated": resp.Truncated, "summary": resp.Summary}, resp.Machine))
		case "grant_to_cloud":
			req := base
			req.Op, req.Path = localrelay.OpCheckRead, in.Path
			resp, err := localRelay.Call(ctx, key, req)
			if err != nil {
				writeRelayFailure(w, err)
				return
			}
			g := localRelay.Mint(localrelay.Grant{Key: key, BotID: botID, BotName: botName, RunID: base.RunID, Kind: localrelay.KindToCloud, LocalPath: resp.Path, Name: resp.Name, Size: resp.Size, Remote: base.Remote, Machine: resp.Machine})
			log.Printf("[local-relay] grant op=%s kind=%s machine=%s id=%s", in.Op, g.Kind, g.Machine, g.ID)
			writeJSON(w, http.StatusOK, relayMachineField(map[string]any{"ok": true, "id": g.ID, "token": g.Token, "local_path": resp.Path, "name": resp.Name, "size": resp.Size}, resp.Machine))
		case "grant_to_local":
			sum, _, err := ping()
			if err != nil {
				writeRelayFailure(w, err)
				return
			}
			req := base
			req.Op, req.Path, req.Name = localrelay.OpCheckWrite, in.Path, in.Name
			resp, err := localRelay.Call(ctx, key, req)
			if err != nil {
				writeRelayFailure(w, err)
				return
			}
			max := int64(sum.MaxTransferMB) << 20
			g := localRelay.Mint(localrelay.Grant{Key: key, BotID: botID, BotName: botName, RunID: base.RunID, Kind: localrelay.KindToLocal, LocalPath: resp.Path, Name: resp.Name, MaxSize: max, Remote: base.Remote, Machine: resp.Machine})
			log.Printf("[local-relay] grant op=%s kind=%s machine=%s id=%s", in.Op, g.Kind, g.Machine, g.ID)
			writeJSON(w, http.StatusOK, relayMachineField(map[string]any{"ok": true, "id": g.ID, "token": g.Token, "folder": resp.Path, "name": resp.Name, "max_bytes": max}, resp.Machine))
		case "fetch_to_local":
			// The cloud file is already in Hub's bot file store; the person's
			// computer pulls it over HTTP (Range, resume) into the folder.
			if botFiles == nil {
				writeRelayFailure(w, &localrelay.Err{Code: localrelay.CodeFailed, Message: "this server has no file store"})
				return
			}
			tenant, fileOwner := botFileOwner(in.TenantID, owner)
			m, err := botFiles.Get(tenant, fileOwner, strings.TrimSpace(in.Ref))
			if err != nil {
				writeRelayFailure(w, &localrelay.Err{Code: localrelay.CodeNotFound, Message: "the uploaded file is not on the server: " + err.Error()})
				return
			}
			link, _ := botFiles.SignedPath(m)
			req := base
			req.Path, req.Name, req.Size, req.URL, req.Ref, req.SHA256 = in.Path, firstNonBlank(in.Name, m.Name), m.Size, link, m.ID, m.SHA256
			resp, err := localRelay.Fetch(ctx, key, req, 9*time.Minute)
			if err != nil {
				writeRelayFailure(w, err)
				return
			}
			out := map[string]any{"ok": true, "state": firstNonBlank(resp.State, "done"), "path": resp.Path, "name": resp.Name, "size": m.Size}
			writeJSON(w, http.StatusOK, relayMachineField(out, resp.Machine))
		case "grant_forward", "grant_socks":
			sum, _, err := ping()
			if err != nil {
				writeRelayFailure(w, err)
				return
			}
			if !sum.NetworkEnabled {
				writeRelayFailure(w, &localrelay.Err{Code: localrelay.CodeDisabled, Message: "the person turned off network access for bots on their computer (MBot管理 → 设置 → 本地访问)"})
				return
			}
			g := localrelay.Grant{Key: key, BotID: botID, BotName: botName, RunID: base.RunID, Kind: localrelay.KindSocks, Idle: time.Duration(sum.TunnelIdleMinutes) * time.Minute}
			addr := ""
			if in.Op == "grant_forward" {
				req := base
				req.Op, req.Host, req.Port = localrelay.OpCheckDial, strings.TrimSpace(in.Host), in.Port
				resp, err := localRelay.Call(ctx, key, req)
				if err != nil {
					writeRelayFailure(w, err)
					return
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
			writeJSON(w, http.StatusOK, relayMachineField(map[string]any{"ok": true, "id": g.ID, "token": g.Token, "kind": g.Kind, "addr": addr, "idle_minutes": g.IdleMin, "expires": g.Expires.Format(time.RFC3339)}, g.Machine))
		case "lan_copy":
			// The computer pulls bytes directly from the SSH host. This Hub
			// process forwards only the small control request and result.
			req := base
			req.Path, req.Name = in.Path, in.Name
			req.Host, req.Port = strings.TrimSpace(in.Host), in.Port
			req.User, req.Password = strings.TrimSpace(in.User), in.Password
			req.PrivateKey, req.KeyPassphrase = in.PrivateKey, in.KeyPassphrase
			req.RemotePath, req.HostKeyFingerprint = strings.TrimSpace(in.RemotePath), strings.TrimSpace(in.HostKeyFingerprint)
			resp, err := localRelay.LanCopy(ctx, key, req, 9*time.Minute)
			if err != nil {
				writeRelayFailure(w, err)
				return
			}
			writeJSON(w, http.StatusOK, relayMachineField(map[string]any{"ok": true, "state": firstNonBlank(resp.State, "done"), "path": resp.Path, "name": resp.Name, "size": resp.Size}, resp.Machine))
		case "reach_check":
			// Which of the person's computers can reach this address? They
			// may sit on different networks, and an address learned on one
			// of them is unreachable from another, so the bot has to know
			// the owner of the address before it opens a tunnel there. The
			// computer is named in the request: a named computer answers or
			// nobody does, so the answer never lands on another one.
			req := base
			req.Op, req.Host, req.Port = localrelay.OpDial, strings.TrimSpace(in.Host), in.Port
			resp, err := localRelay.Call(ctx, key, req)
			if err != nil {
				// The computer is named when it answered and refused: the
				// broker fills the machine in before it reads the refusal.
				// When nobody answered there is no machine to name, and the
				// error text says which computer was asked for.
				writeJSON(w, http.StatusOK, relayMachineField(map[string]any{"ok": false, "code": localrelay.CodeOf(err), "error": err.Error()}, resp.Machine))
				return
			}
			writeJSON(w, http.StatusOK, relayMachineField(map[string]any{"ok": true, "addr": resp.Addr}, resp.Machine))
		case "mcp_call":
			req := base
			req.Op = localrelay.OpMCP
			req.Server, req.Tool, req.Args = strings.TrimSpace(in.Server), strings.TrimSpace(in.Tool), in.Args
			resp, err := localRelay.Call(ctx, key, req)
			if err != nil {
				writeRelayFailure(w, err)
				return
			}
			writeJSON(w, http.StatusOK, relayMachineField(map[string]any{"ok": true, "text": resp.Text}, resp.Machine))
		case "close":
			found := localRelay.Revoke(key, strings.TrimSpace(in.ID))
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "closed": found})
		case "grants":
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "grants": localRelay.List(key, botID)})
		default:
			writeRelayFailure(w, errors.New("unknown relay op "+in.Op))
		}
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
