package main

import (
	"bytes"
	"compress/zlib"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"crypto/sha256"
	"encoding/hex"

	"github.com/RapidAI/CodeClaw/MaClawSrv/relayservice"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// The local_computer tool reaches the person's own computer, where their
// MaClaw GUI runs: files in folders they allowed, and hosts on that
// computer's network (an intranet GPU server, a lab web UI). Hub relays each
// request over the GUI's outbound link; the GUI enforces the folders and
// asks the person before anything new. Bytes never pass through this
// process: a small helper in the cloud desktop connects to Hub with a
// one-file or one-tunnel token and streams them directly.

const localRelayToolName = "local_computer"

//go:embed localrelay_helper/maclaw_relay.py
var localRelayHelperSource string

// localRelayHelperPacked is the helper, zlib-compressed and base64 encoded.
var localRelayHelperPacked = func() string {
	var buf bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&buf, zlib.BestCompression)
	_, _ = zw.Write([]byte(localRelayHelperSource))
	_ = zw.Close()
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}()

var localRelayHelperSum = func() string {
	sum := sha256.Sum256([]byte(localRelayHelperSource))
	return hex.EncodeToString(sum[:])[:12]
}()

// localRelayHome is the desktop home; tests point it at a temp folder.
var localRelayHome = desktopHomeDir

func localRelayDir() string      { return path.Join(localRelayHome, ".maclaw", "relay") }
func localRelayStateDir() string { return path.Join(localRelayDir(), "state") }
func localRelayHelper() string {
	return path.Join(localRelayDir(), "maclaw_relay_"+localRelayHelperSum+".py")
}

// localRelayPost is the Hub call; tests replace it.
var localRelayPost = localRelayPostHub

// localRelayBash runs one shell command in the cloud desktop; tests replace it.
var localRelayBash = func(ctx context.Context, scope agentruntime.Scope, command string) (string, error) {
	if !desktopHubExecutesTool() {
		return "", fmt.Errorf("the cloud desktop is not reachable through Hub on this server, so the local relay cannot run")
	}
	return runDesktopHubTool(localRelayBashCtx(ctx), scope, "bash", map[string]any{"command": command})
}

// localRelayBashCtx gives every relay bash exec its own tool call id. One
// model local_computer call runs several bash sub-steps (stat the file, run
// the helper, poll its state); the desktop tool journal keys dedup on
// run+tool-call-id, so sharing the model call id replays the FIRST sub-step's
// output for every later one — the helper then never executes at all (the
// stat output masquerades as the helper result and the upload never starts).
func localRelayBashCtx(ctx context.Context) context.Context {
	if id := agentruntime.ToolCallID(ctx); id != "" {
		return agentruntime.WithToolCallID(ctx, fmt.Sprintf("%s/relay-%d", id, desktopToolSeq.Add(1)))
	}
	return ctx
}

// localRelayReply is the shared reply type: the bot's cloud desktop
// and the cloud agent read the same Hub answer, so there is one shape
// for it.
type localRelayReply = localrelay.Reply

// localRelayPostHub posts one op to Hub through the shared local-bridge
// client: the desktop entry is the one that trusts the tenant and the
// user in the body, and the cloud agent entry lives next to it.
func localRelayPostHub(ctx context.Context, body map[string]any) (localRelayReply, error) {
	client := desktopHubClientFromEnv()
	if client == nil {
		return localRelayReply{}, fmt.Errorf("this server is not connected to Hub, so the person's computer cannot be reached")
	}
	op, _ := body["op"].(string)
	// An approval waits for the person (up to 10 minutes on the GUI side).
	return relayservice.PostHub(ctx, relayservice.PostOptions{
		BaseURL: client.baseURL,
		Token:   client.token,
		Timeout: 12 * time.Minute,
	}, "", op, body)
}

// localRelayHubURL is Hub as the cloud desktop reaches it. MACLAW_RELAY_HUB_URL
// wins; otherwise MACLAW_HUB_URL, with a loopback host replaced by the Docker
// bridge gateway (MACLAW_RELAY_CONTAINER_HOST, default 172.17.0.1) because
// the desktop container's 127.0.0.1 is itself.
func localRelayHubURL() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("MACLAW_RELAY_HUB_URL")), "/"); v != "" {
		return v
	}
	base := strings.TrimRight(strings.TrimSpace(os.Getenv(desktopHubURLEnv)), "/")
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return base
	}
	switch strings.ToLower(u.Hostname()) {
	case "127.0.0.1", "localhost", "::1", "0.0.0.0":
		gw := strings.TrimSpace(os.Getenv("MACLAW_RELAY_CONTAINER_HOST"))
		if gw == "" {
			gw = "172.17.0.1"
		}
		if p := u.Port(); p != "" {
			u.Host = gw + ":" + p
		} else {
			u.Host = gw
		}
	}
	return strings.TrimRight(u.String(), "/")
}

type localRelayModule struct{}

func (localRelayModule) Descriptor() agentruntime.ModuleDescriptor {
	return agentruntime.ModuleDescriptor{ModuleID: "maclawsrv.localrelay", Version: "1.0.0", HeadlessSupport: true}
}

func localRelayAvailable(request agentruntime.TurnRequest) bool {
	if os.Getenv("MACLAW_LOCAL_RELAY") == "off" {
		return false
	}
	return desktopTurnUsesContainer(request) && (desktopHubConfigured() || localRelayTestEnabled)
}

// localRelayTestEnabled offers the tool without Hub (tests).
var localRelayTestEnabled bool

var localRelayActions = []string{"status", "find_host", "list", "read_text", "write_text", "upload", "download", "lan_copy", "transfer_status", "tunnel_open", "socks_open", "tunnel_close", "tunnel_list"}

func (localRelayModule) Tools(_ context.Context, request agentruntime.TurnRequest) ([]agentruntime.ToolDefinition, error) {
	var tools []agentruntime.ToolDefinition
	if localRelayAvailable(request) {
		tools = append(tools, localComputerTool())
	}
	if localTaskAvailable(request) {
		if !desktopBuiltinHostDisabled(request) {
			tools = append(tools, localTaskTool())
		}
		tools = append(tools, localKnowledgeTool())
		tools = append(tools, localDataAskTool())
	}
	return tools, nil
}

func localComputerTool() agentruntime.ToolDefinition {
	return agentruntime.ToolDefinition{
		Name: localRelayToolName,
		Description: "Reach the person's OWN computer (where their MaClaw app runs) and the network it sits on, relayed through that app. " +
			"Use it when the person mentions a file on their computer, wants a result saved to their computer, or wants you to work on a machine in their office/home network (an intranet GPU server, a NAS, a lab web page) that this cloud desktop cannot reach directly. " +
			"action=status first: whether the app is connected, which folders are allowed, size limit, which of the person's computers are online, and the local ACP targets it offers (acp_targets). To drive one of those local ACP programming tools (for example Antigravity) call acp_agent with target=<id>; do not use local_task or bash probing as a substitute for ACP. " +
			"action=find_host host= port= asks which of the person's computers can reach an address (port= default 22): the person may have computers on different networks, and an address learned on one of them is unreachable from another. Find the owner of the address first, then pass machine=<id> to the tunnel, the task or the file on that network. Every computer comes back as CAN REACH, CANNOT REACH or UNKNOWN; a computer that did not answer is UNKNOWN, so report it as unknown and never as a computer that cannot reach the address. " +
			"The person may have several computers online; the computer they are talking from answers unless the call names another one with machine=<id> (from action=status), for example the computer that sits on the network with the machine you want to reach. " +
			"action=list path= lists a folder (empty path lists the allowed folders). " +
			"action=upload local_path= copies one file from their computer into this cloud desktop (remote_path= optional; default is this run's project folder). " +
			"action=download remote_path= copies one file from this cloud desktop to their computer (local_folder= optional, default their MaClaw/<bot> folder; an existing file is never overwritten, a new name is chosen). Folders: zip/tar them first. " +
			"action=read_text path= returns one small UTF-8 text file (up to 256 KB) in the result. action=write_text path= name= text= saves one small UTF-8 text file on their computer under a new name and never overwrites an existing file (path empty = their MaClaw/<bot> folder). Use read_text/write_text for small text edits and upload/download for larger or binary files. " +
			"action=lan_copy host= user= remote_path= copies one file directly from a machine on the person's own network to their computer (port= default 22, password= or private_key=, or credential= naming an SSH login saved on their computer so the secret does not cross Hub; local_folder= optional; do not mix credential with password/private_key). The bytes never enter this cloud desktop or Hub, so when both the source machine and the destination are on that computer's LAN — for example copying from a home Mac/Linux machine to the person's Windows computer — prefer lan_copy over tunnel+download or cloud upload/download. Use tunnel+download only as fallback when lan_copy fails. " +
			"action=tunnel_open host= port= makes 127.0.0.1:<port> in this desktop reach that host on their network, so ssh/scp/rsync/curl work normally (e.g. ssh -p <port> user@127.0.0.1). action=socks_open starts a SOCKS5 proxy for many hosts. action=tunnel_list, tunnel_close id=. " +
			"With Ask (the default) the person approves new folders and hosts on their computer, so a call may wait; with Full access it does not wait and you can write files and reach local resources directly. A refusal or timeout is final for that request: tell them, do not retry silently. " +
			"Report exactly what the result says (saved path, size). A file placed on another machine is not a chat artifact: do not deliver that same file back. If the app is offline, say so and continue what you can without it.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":               map[string]any{"type": "string", "enum": localRelayActions},
				"path":                 map[string]any{"type": "string", "description": "list: a folder on the person's computer (full path or ~/...)."},
				"local_path":           map[string]any{"type": "string", "description": "upload: the file on the person's computer (full path or ~/...)."},
				"remote_path":          map[string]any{"type": "string", "description": "upload: destination in this cloud desktop (file or folder ending in /). download: the file in this cloud desktop to send. lan_copy: the file on the SSH source machine."},
				"local_folder":         map[string]any{"type": "string", "description": "download/lan_copy: destination folder on the person's computer; empty = their MaClaw/<bot> folder."},
				"name":                 map[string]any{"type": "string", "description": "download/lan_copy: file name to save as (default: the remote file's name)."},
				"host":                 map[string]any{"type": "string", "description": "tunnel_open/lan_copy/find_host: host name or IP on the person's network."},
				"port":                 map[string]any{"type": "integer", "description": "tunnel_open/lan_copy/find_host: TCP port on that host (22 for ssh)."},
				"user":                 map[string]any{"type": "string", "description": "lan_copy: SSH user on the source machine."},
				"password":             map[string]any{"type": "string", "description": "lan_copy: SSH password, passed only through the relay call and never persisted."},
				"private_key":          map[string]any{"type": "string", "description": "lan_copy: PEM private key instead of password, passed only through the relay call and never persisted."},
				"credential":           map[string]any{"type": "string", "description": "lan_copy: name of an SSH login saved on the person's computer instead of user+password/private_key; only the name crosses Hub."},
				"key_passphrase":       map[string]any{"type": "string", "description": "lan_copy: optional passphrase for private_key."},
				"text":                 map[string]any{"type": "string", "description": "write_text: UTF-8 text content to save (up to 256 KB)."},
				"host_key_fingerprint": map[string]any{"type": "string", "description": "lan_copy: optional SHA256 host-key fingerprint to pin the SSH server."},
				"local_port":           map[string]any{"type": "integer", "description": "tunnel_open/socks_open: port to listen on in this desktop (default: a free one)."},
				"machine":              map[string]any{"type": "string", "description": "which of the person's computers to use; empty = the computer the person is talking from. action=status lists the computers that are online."},
				"id":                   map[string]any{"type": "string", "description": "transfer_status/tunnel_close: the id from an earlier result."},
			},
			"required": []string{"action"},
		},
	}
}

func (m localRelayModule) InvokeTool(ctx context.Context, request agentruntime.TurnRequest, name string, args map[string]any) (string, error) {
	switch strings.TrimSpace(name) {
	case localTaskToolName:
		return m.invokeLocalTask(ctx, request, args)
	case localKnowledgeToolName:
		return m.invokeLocalKnowledge(ctx, request, args)
	case localDataAskToolName:
		return m.invokeLocalDataAsk(ctx, request, args)
	case localRelayToolName:
	default:
		return "", fmt.Errorf("unknown tool %s", name)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	scope, _, err := desktopScopeForTurn(request)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(scope.RunID) == "" {
		scope.RunID = strings.TrimSpace(request.Scope.RunID)
	}
	// The computer the person is talking from answers this call, unless it
	// names another one.
	ctx = withLocalRelayMachine(ctx, localRelayTargetMachine(request, args))
	ctx, _ = withLocalRelayAnswer(ctx)
	action := strings.ToLower(strings.TrimSpace(desktopArg(args, "action")))
	if botPhaseFromTurn(request) == "plan" {
		switch action {
		case "status", "list", "tunnel_list", "transfer_status":
		default:
			return "", fmt.Errorf("plan step: only status, list, tunnel_list and transfer_status run now; do %s in the execute step", action)
		}
	}
	started := time.Now()
	out, err := localRelayRun(ctx, scope, action, args)
	log.Printf("[local-relay] run=%s action=%s ms=%d err=%v", scope.RunID, action, time.Since(started).Milliseconds(), localRelayLogError(args, err))
	if err != nil {
		return out, err
	}
	// The work happened on one of the person's computers; say which one.
	return localRelayAnnotateMachine(out, localRelayAnswer(ctx)), nil
}

func localRelayBase(scope agentruntime.Scope, op string) map[string]any {
	return map[string]any{
		"tenant_id":   strings.TrimSpace(scope.TenantID),
		"user_id":     strings.TrimSpace(scope.UserID),
		"instance_id": strings.TrimSpace(scope.InstanceID),
		"run_id":      strings.TrimSpace(scope.RunID),
		"op":          op,
	}
}

// localRelayMachineKey carries the computer the caller named. The person
// may have several computers online; a bot that needs one of them (the one
// that can reach an intranet host, the one with the file) names it, and
// that computer answers the request.
type localRelayMachineKey struct{}

func withLocalRelayMachine(ctx context.Context, machine string) context.Context {
	if strings.TrimSpace(machine) == "" {
		return ctx
	}
	return context.WithValue(ctx, localRelayMachineKey{}, strings.TrimSpace(machine))
}

func localRelayMachine(ctx context.Context) string {
	machine, _ := ctx.Value(localRelayMachineKey{}).(string)
	return machine
}

// localRelayAnswerKey carries the computer that answered back from the call
// that asked. Hub names it in every reply, so the result can say which of the
// person's computers actually did the work.
type localRelayAnswerKey struct{}

func withLocalRelayAnswer(ctx context.Context) (context.Context, *string) {
	cell := new(string)
	return context.WithValue(ctx, localRelayAnswerKey{}, cell), cell
}

func localRelayAnswer(ctx context.Context) string {
	cell, _ := ctx.Value(localRelayAnswerKey{}).(*string)
	if cell == nil {
		return ""
	}
	return strings.TrimSpace(*cell)
}

// localRelayTargetMachine decides which of the person's computers answers a
// local call.
//
// An explicit machine= wins: the person may have several computers online,
// and the one that sits on the network with the machine the bot needs is
// named explicitly. Without a name the computer the person is TALKING FROM
// answers. Another computer of the same account holds another library and
// reaches another network, so answering in its place moves the work without
// saying so (2026-12-06: Bot 7 read the other computer's library and told
// the person that a Mac mini was unknown).
func localRelayTargetMachine(request agentruntime.TurnRequest, args map[string]any) string {
	if machine := strings.TrimSpace(desktopArg(args, "machine")); machine != "" {
		return machine
	}
	return desktopSenderMachine(request)
}

// localRelayAnnotateMachine says which computer answered. The person may
// have several, on different networks: a result that does not name its
// computer cannot be told apart from one about the machine in front of them.
func localRelayAnnotateMachine(text, machine string) string {
	machine = strings.TrimSpace(machine)
	if machine == "" {
		return text
	}
	// A JSON result stays a JSON result: the computer that answered becomes
	// a field of it, so the caller can still read the object it asked for.
	// A line of text appended to a JSON object would make it unreadable.
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		// The numbers keep their exact form: a task result can carry a 64-bit
		// id, and a float64 would round it on the way through.
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		var obj map[string]any
		if err := dec.Decode(&obj); err == nil {
			obj["answered_by_machine"] = machine
			if raw, err := json.Marshal(obj); err == nil {
				return string(raw)
			}
		}
	}
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
		// A JSON array has no field to put the computer in, and a line of
		// text after it would make it unreadable. The result stays JSON;
		// the computer is left out rather than the answer broken.
		return text
	}
	return text + "\n[answered by the person's computer " + machine + "]"
}

func localRelayCall(ctx context.Context, scope agentruntime.Scope, op string, extra map[string]any) (localRelayReply, error) {
	body := localRelayBase(scope, op)
	for k, v := range extra {
		body[k] = v
	}
	// The named computer travels with every call of this turn, so one
	// action picks the computer and the rest of the turn stays on it.
	if machine := localRelayMachine(ctx); machine != "" {
		body["machine"] = machine
	}
	reply, err := localRelayPost(ctx, body)
	if err != nil {
		return reply, err
	}
	if cell, ok := ctx.Value(localRelayAnswerKey{}).(*string); ok {
		*cell = reply.Machine
	}
	if !reply.OK {
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = "the person's computer refused the request"
		}
		if reply.Code == localrelay.CodeExpired {
			// Hub keeps grants and tunnels in memory, so a Hub restart ends
			// them. A tunnel-creating call reopens through its own action; any
			// other call just retries and the desktop requests a fresh grant.
			if op == "grant_forward" || op == "grant_socks" {
				msg += " (the relay grant has expired, for example after a Hub restart; re-open it with action=tunnel_open or action=socks_open and try again)"
			} else {
				msg += " (the relay grant has expired, for example after a Hub restart; retry the action)"
			}
		}
		err := &localrelay.Err{Code: reply.Code, Message: msg}
		// The person's own computer is the one that is not there. The duty
		// waits for that machine, not for the person's words, so the
		// condition is named and the duty can check it itself.
		if code := localrelay.CodeOf(err); code == localrelay.CodeOffline || code == localrelay.CodeTimeout ||
			strings.Contains(msg, "nobody answered the question on the computer") {
			desktopNoteRunBlocker(scope.RunID, desktopMachineConditionClass)
		}
		return reply, err
	}
	return reply, nil
}

// localRelayLogError removes secrets from an error before it is written
// to the server log. An MCP tool error can echo its arguments (an SSH
// password, for example), and a plaintext lan_copy credential can appear
// in an error from the computer; the log must not keep either.
func localRelayLogError(args map[string]any, err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	secrets := make([]string, 0, 8)
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			secrets = append(secrets, s)
		}
	}
	add(desktopArg(args, "password"))
	add(desktopArg(args, "private_key"))
	add(desktopArg(args, "key_passphrase"))
	if raw := strings.TrimSpace(desktopArg(args, "args")); raw != "" {
		var v any
		if json.Unmarshal([]byte(raw), &v) == nil {
			localRelayCollectArgStrings(v, add)
		} else {
			add(raw)
		}
	}
	for _, secret := range secrets {
		msg = localrelay.RedactSecret(msg, secret)
	}
	return errors.New(msg)
}

func localRelayCollectArgStrings(v any, add func(string)) {
	switch x := v.(type) {
	case string:
		add(x)
	case []any:
		for _, item := range x {
			localRelayCollectArgStrings(item, add)
		}
	case map[string]any:
		for _, item := range x {
			localRelayCollectArgStrings(item, add)
		}
	}
}

func localRelayIntArg(args map[string]any, key string) int {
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

// localRelayProtectedLocalPath names local material that must never be
// copied into a cloud desktop by the bot-facing relay tool. The relay is for
// user documents, not for duplicating the app's operational database or
// private keys onto a server. Knowledge and task facts have structured tools;
// SSH private keys should remain on the person's computer.
func localRelayProtectedLocalPath(p string) string {
	lower := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"))
	if lower == "" {
		return ""
	}
	parts := strings.FieldsFunc(lower, func(r rune) bool { return r == '/' || r == 92 })
	if len(parts) == 0 {
		return ""
	}
	base := parts[len(parts)-1]
	switch base {
	case "id_rsa", "id_ed25519", "id_ecdsa", "id_dsa":
		return "an SSH private key"
	case ".netrc", ".git-credentials":
		return "stored login credentials"
	}
	inSSH := false
	for i, part := range parts {
		// The whole .maclaw tree is the app's internal state: memory.db and
		// memories.json live in .maclaw/memory (not .maclaw/data, which is
		// where an earlier guard looked — run_d6dd0b19 pulled memory.db,
		// memory.db-wal, memories.json and config.db straight through that
		// hole), config.db sits at its root, logs and task workspaces fill
		// the rest. None of it is user content; the structured tools answer
		// every legitimate question about it.
		if strings.HasPrefix(part, ".maclaw") {
			return "MaClaw's internal application data"
		}
		if part == ".gnupg" && i+1 < len(parts) && parts[i+1] == "private-keys-v1.d" {
			return "GPG private-key material"
		}
		if part == ".ssh" {
			inSSH = true
		}
		if part == ".aws" && base == "credentials" {
			return "cloud credentials"
		}
		if part == ".kube" && base == "config" {
			return "Kubernetes credentials"
		}
		if part == ".docker" && base == "config.json" {
			return "registry credentials"
		}
	}
	if inSSH {
		// Private keys often have custom names. The safe public artifacts are
		// the explicit allowlist; everything else in ~/.ssh stays local.
		switch {
		case strings.HasSuffix(base, ".pub"), base == "config", base == "known_hosts", base == "known_hosts2", base == "authorized_keys":
		default:
			return "SSH private-key material"
		}
	}
	return ""
}

func localRelayRun(ctx context.Context, scope agentruntime.Scope, action string, args map[string]any) (string, error) {
	// The computer the caller named travels with every call of this turn, so
	// one action picks the computer and the rest of the turn stays on it. An
	// empty name keeps the computer the turn is already pinned to.
	if machine := strings.TrimSpace(desktopArg(args, "machine")); machine != "" {
		ctx = withLocalRelayMachine(ctx, machine)
	}
	switch action {
	case "status":
		return localRelayStatus(ctx, scope)
	case "find_host":
		return localRelayFindHost(ctx, scope, args)
	case "list":
		return localRelayList(ctx, scope, desktopArg(args, "path"))
	case "upload":
		return localRelayUpload(ctx, scope, desktopArg(args, "local_path"), desktopArg(args, "remote_path"))
	case "download":
		return localRelayDownload(ctx, scope, desktopArg(args, "remote_path"), desktopArg(args, "local_folder"), desktopArg(args, "name"))
	case "read_text":
		return localRelayReadText(ctx, scope, desktopArg(args, "path"))
	case "write_text":
		return localRelayWriteText(ctx, scope, desktopArg(args, "path"), desktopArg(args, "name"), desktopArg(args, "text"))
	case "lan_copy":
		return localRelayLANCopy(ctx, scope, args)
	case "transfer_status":
		return localRelayTransferStatus(ctx, scope, desktopArg(args, "id"))
	case "tunnel_open":
		return localRelayTunnel(ctx, scope, localrelay.KindForward, desktopArg(args, "host"), localRelayIntArg(args, "port"), localRelayIntArg(args, "local_port"))
	case "socks_open":
		return localRelayTunnel(ctx, scope, localrelay.KindSocks, "", 0, localRelayIntArg(args, "local_port"))
	case "tunnel_close":
		return localRelayClose(ctx, scope, desktopArg(args, "id"))
	case "tunnel_list":
		return localRelayTunnels(ctx, scope)
	}
	return "", fmt.Errorf("action must be one of %s", strings.Join(localRelayActions, ", "))
}

// localRelayProbeOp posts one relay request without touching the turn's
// answer cell: a probe asks several computers at once, and that cell holds
// one computer.
func localRelayProbeOp(ctx context.Context, scope agentruntime.Scope, op string, extra map[string]any) (localRelayReply, error) {
	body := localRelayBase(scope, op)
	for k, v := range extra {
		body[k] = v
	}
	reply, err := localRelayPost(ctx, body)
	if err != nil {
		return reply, err
	}
	if !reply.OK {
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = "the person's computer refused the request"
		}
		return reply, &localrelay.Err{Code: reply.Code, Message: msg}
	}
	return reply, nil
}

// localRelayFindHost asks every computer of the person which of them can
// reach an address. The person may have computers on different networks, and
// an address learned on one of them is unreachable from another, so the bot
// has to know the owner of the address before it opens a tunnel there or
// runs a task on that network. The probes run at the same time: a computer
// that cannot reach the address waits for the connect to time out, and the
// person should not wait for that one after the others have answered.
func localRelayFindHost(ctx context.Context, scope agentruntime.Scope, args map[string]any) (string, error) {
	host := strings.TrimSpace(desktopArg(args, "host"))
	if host == "" {
		return "", fmt.Errorf("host is required (for ssh, port=22)")
	}
	port := localRelayIntArg(args, "port")
	if port <= 0 {
		port = 22
	}
	if port > 65535 {
		return "", fmt.Errorf("port must be between 1 and 65535")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	status, err := localRelayProbeOp(ctx, scope, "status", nil)
	if err != nil {
		return "", err
	}
	machines := status.Machines
	if len(machines) == 0 {
		// A Hub that does not list the computers still names the one that
		// answered: that computer is worth asking.
		if answering := strings.TrimSpace(status.Machine); answering != "" {
			machines = []string{answering}
		}
	}
	// A computer the caller named is the only one worth asking: the point
	// of the probe is to find the owner of an address, and the caller
	// already said which computer it means.
	if named := strings.TrimSpace(desktopArg(args, "machine")); named != "" {
		machines = []string{named}
	}
	if len(machines) == 0 {
		return "", localrelay.ErrOffline
	}
	type reach struct {
		machine string
		addr    string
		err     error
	}
	reached := make(chan reach, len(machines))
	for _, machine := range machines {
		go func(machine string) {
			pctx, pcancel := context.WithTimeout(ctx, 40*time.Second)
			defer pcancel()
			reply, err := localRelayProbeOp(pctx, scope, "reach_check", map[string]any{
				"machine": machine, "host": host, "port": port,
			})
			r := reach{machine: machine}
			if err != nil {
				r.err = err
			} else {
				r.addr = reply.Addr
			}
			reached <- r
		}(machine)
	}
	var lines []string
	var owners []string
	var unknown []string
	var unreachable []string
	for range machines {
		r := <-reached
		if r.err != nil {
			verdict := localRelayProbeVerdict(r.err)
			if verdict.unknown {
				// The cause says why nothing was learned; the computer's own
				// words would only repeat it.
				cause := verdict.cause
				if cause == "" {
					cause = localRelayProbeError(r.err)
				}
				unknown = append(unknown, r.machine)
				lines = append(lines, fmt.Sprintf("- %s: UNKNOWN (%s): whether it can reach the address is unknown", r.machine, cause))
				continue
			}
			// The computer answered and could not connect: that is a proved
			// conclusion, and the computer's own words are the proof.
			detail := localRelayProbeError(r.err)
			if detail == "" {
				detail = verdict.cause
			} else if verdict.cause != "" {
				detail = verdict.cause + ": " + detail
			}
			unreachable = append(unreachable, r.machine)
			lines = append(lines, fmt.Sprintf("- %s: CANNOT REACH (%s)", r.machine, detail))
			continue
		}
		lines = append(lines, fmt.Sprintf("- %s: CAN REACH (%s)", r.machine, r.addr))
		owners = append(owners, r.machine)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Address %s:%d on the person's computers:\n", host, port)
	b.WriteString(strings.Join(lines, "\n"))
	switch len(owners) {
	case 1:
		fmt.Fprintf(&b, "\nThe computer that can reach it is %s. Use machine=%s for the tunnel, the task or the file on that network.", owners[0], owners[0])
	case 0:
		if len(unknown) > 0 {
			b.WriteString("\nNo computer said it can reach it. The address may be on a network none of them is on, or the person may have to turn the network relay on.")
		} else {
			b.WriteString("\nNone of the person's computers can reach it right now. The address may be on a network none of them is on, or the person may have to turn the network relay on.")
		}
	default:
		fmt.Fprintf(&b, "\nThese computers can reach it: %s. Name the one that owns the network with machine=<id>.", strings.Join(owners, ", "))
	}
	if len(unreachable) > 0 {
		fmt.Fprintf(&b, "\n%s answered and could not connect, so the address is out of reach from %s.", strings.Join(unreachable, ", "), strings.Join(unreachable, ", "))
	}
	if len(unknown) > 0 {
		// A computer that did not answer has a third state, and the bot
		// must keep it: it may be asleep, offline, or its network may be
		// off for bots. Saying "cannot reach" would be a conclusion the
		// probe never made, and the bot would act on it.
		fmt.Fprintf(&b, "\n%s did not answer: report %s as UNKNOWN, not as a computer that cannot reach the address.", strings.Join(unknown, ", "), strings.Join(unknown, ", "))
	}
	return b.String(), nil
}

// localRelayProbeOutcome is what one probe learned about one computer.
type localRelayProbeOutcome struct {
	// cause says why the probe ended the way it did, in the words the
	// bot can hand to the person: the computer did not answer, it is not
	// connected, the probe never reached it.
	cause string
	// unknown says the probe did NOT learn whether the computer can reach
	// the address: nobody answered, or the answer came too late.
	unknown bool
}

// localRelayProbeVerdict says what a failed probe actually learned.
//
// A computer that did not answer is not a computer that cannot reach the
// address: the answer may have been too late, the computer may be asleep,
// or the person may have turned its network off for bots. Saying "cannot
// reach it" would be a claim the probe never proved, and the bot would act
// on it. A computer that ANSWERED that it could not connect is the only
// case that proves the address is out of reach.
func localRelayProbeVerdict(err error) localRelayProbeOutcome {
	if err == nil {
		return localRelayProbeOutcome{cause: "the computer answered and could reach it"}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return localRelayProbeOutcome{cause: "the computer did not answer in time", unknown: true}
	}
	var relayErr *localrelay.Err
	if !errors.As(err, &relayErr) {
		// The probe never reached the computer: the server could not talk
		// to Hub, or Hub answered with something the server cannot read.
		// Nothing was learned about the address.
		return localRelayProbeOutcome{cause: "the probe never reached the computer", unknown: true}
	}
	switch localrelay.CodeOf(err) {
	case localrelay.CodeOffline:
		return localRelayProbeOutcome{cause: "the app on that computer is not connected right now", unknown: true}
	case localrelay.CodeTimeout:
		return localRelayProbeOutcome{cause: "the computer did not answer in time", unknown: true}
	case localrelay.CodeDisabled:
		return localRelayProbeOutcome{cause: "the person turned network access for bots off on that computer", unknown: true}
	case localrelay.CodeDenied:
		return localRelayProbeOutcome{cause: "the computer refused the probe", unknown: true}
	default:
		return localRelayProbeOutcome{cause: "the computer answered and could not connect"}
	}
}

// localRelayProbeError keeps a failure short enough to read on one line.
func localRelayProbeError(err error) string {
	msg := strings.TrimSpace(err.Error())
	msg = strings.ReplaceAll(msg, "\n", " ")
	if msg == "" {
		return "no answer"
	}
	if runes := []rune(msg); len(runes) > 160 {
		msg = string(runes[:160]) + "..."
	}
	return msg
}

// localRelayCallerMode is one caller's access for one kind of resource: the
// caller's own answer (ask, full or denied) when the app sends it, else the
// legacy MBot permission an older app only knows.
func localRelayCallerMode(mode, legacy string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case string(localrelay.AccessModeFull):
		return string(localrelay.AccessModeFull)
	case string(localrelay.AccessModeDenied):
		return string(localrelay.AccessModeDenied)
	case string(localrelay.AccessModeAsk):
		return string(localrelay.AccessModeAsk)
	}
	if strings.EqualFold(strings.TrimSpace(legacy), localrelay.PermissionFull) {
		return string(localrelay.AccessModeFull)
	}
	return string(localrelay.AccessModeAsk)
}

func localRelayStatus(ctx context.Context, scope agentruntime.Scope) (string, error) {
	r, err := localRelayCall(ctx, scope, "status", nil)
	if err != nil {
		return "", err
	}
	if !r.Online {
		return "", localrelay.ErrOffline
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The person's MaClaw app is connected")
	if s := r.Summary; s != nil {
		if s.OS != "" {
			fmt.Fprintf(&b, " (%s)", s.OS)
		}
		b.WriteString(".\n")
		fileMode := localRelayCallerMode(s.FilePermission, s.Permission)
		netMode := localRelayCallerMode(s.NetworkPermission, s.Permission)
		switch {
		case !s.FilesEnabled:
			b.WriteString("Files: turned off by the person.\n")
		case fileMode == string(localrelay.AccessModeDenied):
			b.WriteString("Files: refused for bots on this computer (turned off in MBot管理 → 设置 → 本地访问). File requests are refused; do not retry them until the person turns it back on.\n")
		case fileMode == string(localrelay.AccessModeFull):
			fmt.Fprintf(&b, "Files: on, full access, up to %d MB per file. Reading and writing do not ask, including folders that are not listed. Your own folder there: %s\nDefault folders:\n", s.MaxTransferMB, s.BotFolder)
			for _, root := range s.Roots {
				fmt.Fprintf(&b, "- %s\n", root.Name)
			}
		default:
			fmt.Fprintf(&b, "Files: on, up to %d MB per file. Your own folder there: %s\nAllowed folders (anything else asks the person):\n", s.MaxTransferMB, s.BotFolder)
			for _, root := range s.Roots {
				mode := "read"
				if root.Write {
					mode = "read+write"
				}
				fmt.Fprintf(&b, "- %s (%s)\n", root.Name, mode)
			}
		}
		switch {
		case !s.NetworkEnabled:
			b.WriteString("Network relay: turned off by the person.\n")
		case netMode == string(localrelay.AccessModeDenied):
			b.WriteString("Network relay: refused for bots on this computer (turned off in MBot管理 → 设置 → 本地访问). Connections and probes are refused; do not retry them until the person turns it back on.\n")
		case netMode == string(localrelay.AccessModeFull):
			fmt.Fprintf(&b, "Network relay: on, full access (hosts do not ask; idle tunnels close after %d min).\n", s.TunnelIdleMinutes)
		default:
			fmt.Fprintf(&b, "Network relay: on (new hosts ask the person first; idle tunnels close after %d min).\n", s.TunnelIdleMinutes)
		}
		if s.ACPTargets != nil {
			if len(s.ACPTargets) == 0 {
				b.WriteString("Local ACP targets: none enabled for cloud bots (use acp_agent for local ACP; do not substitute local_task or bash probing).\n")
			} else {
				b.WriteString("Local ACP targets (use acp_agent with target=<id>; do not substitute local_task or bash probing):\n")
				for _, target := range s.ACPTargets {
					state := "available"
					if !target.Available {
						state = "unavailable"
						if strings.TrimSpace(target.Detail) != "" {
							state += " (" + strings.TrimSpace(target.Detail) + ")"
						}
					}
					fmt.Fprintf(&b, "- %s (%s, %s): %s\n", target.ID, target.Name, target.Kind, state)
				}
			}
		}
	} else {
		b.WriteString(".\n")
	}
	if strings.TrimSpace(r.MachineError) != "" {
		fmt.Fprintf(&b, "%s\n", strings.TrimSpace(r.MachineError))
	}
	if len(r.Machines) > 0 {
		fmt.Fprintf(&b, "Computers online (newest first): %s\n", strings.Join(r.Machines, ", "))
		b.WriteString("Pass machine=<id> to work on one of them when the person has more than one computer online.\n")
	}
	if len(r.Grants) > 0 {
		b.WriteString(localRelayGrantLines(r.Grants))
	}
	return strings.TrimSpace(b.String()), nil
}

func localRelayList(ctx context.Context, scope agentruntime.Scope, p string) (string, error) {
	r, err := localRelayCall(ctx, scope, "list", map[string]any{"path": p})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if strings.TrimSpace(p) == "" {
		full := r.Summary != nil && localRelayCallerMode(r.Summary.FilePermission, r.Summary.Permission) == string(localrelay.AccessModeFull)
		if full {
			b.WriteString("Folders on the person's computer (full access; other folders can be used without asking):\n")
			for _, e := range r.Entries {
				fmt.Fprintf(&b, "%s\n", e.Name)
			}
			return strings.TrimSpace(b.String()), nil
		}
		b.WriteString("Allowed folders on the person's computer:\n")
		for _, e := range r.Entries {
			mode := "read"
			if e.Write {
				mode = "read+write"
			}
			fmt.Fprintf(&b, "%s (%s)\n", e.Name, mode)
		}
		return strings.TrimSpace(b.String()), nil
	}
	fmt.Fprintf(&b, "%s (%d entries%s):\n", r.Path, len(r.Entries), map[bool]string{true: ", first 500 shown", false: ""}[r.Truncated])
	for _, e := range r.Entries {
		if e.Dir {
			fmt.Fprintf(&b, "[dir] %s\n", e.Name)
			continue
		}
		fmt.Fprintf(&b, "%s  %s  %s\n", e.Name, localrelay.HumanSize(e.Size), e.ModTime)
	}
	return strings.TrimSpace(b.String()), nil
}

// localRelayRemotePath resolves a cloud-desktop path; a relative one is in
// the run's project folder.
func localRelayRemotePath(scope agentruntime.Scope, p string) (string, error) {
	p = strings.TrimSpace(p)
	dir := strings.HasSuffix(p, "/")
	if p != "" && !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~") {
		if wd := desktopRunWorkDir(scope); wd != "" {
			p = path.Join(wd, p)
		}
	}
	if p == "" {
		return "", nil
	}
	resolved, err := desktop.ContainerPath(p)
	if err != nil {
		return "", err
	}
	if dir {
		resolved += "/"
	}
	return resolved, nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

// localRelayScript installs the helper when it is missing, stores the token
// in a private file, and runs the helper. The token never appears in a
// result, a log line, or the process list.
func localRelayScript(id, token, run string) string {
	helper := localRelayHelper()
	var b strings.Builder
	fmt.Fprintf(&b, "set -e; umask 077; mkdir -p %s %s\n", shellQuote(localRelayDir()), shellQuote(localRelayStateDir()))
	// zlib+base64 keeps the whole install inside one bash command (16 KB).
	fmt.Fprintf(&b, "if [ ! -f %s ]; then python3 -c 'import base64,sys,zlib;sys.stdout.buffer.write(zlib.decompress(base64.b64decode(sys.stdin.read())))' > %s.tmp <<'MACLAW_RELAY_EOF'\n%s\nMACLAW_RELAY_EOF\nmv %s.tmp %s; fi\n", shellQuote(helper), shellQuote(helper), localRelayHelperPacked, shellQuote(helper), shellQuote(helper))
	if token != "" {
		fmt.Fprintf(&b, "printf '%%s' %s > %s\n", shellQuote(token), shellQuote(localRelayTokenFile(id)))
	}
	b.WriteString(run)
	return b.String()
}

func localRelayTokenFile(id string) string { return path.Join(localRelayStateDir(), id+".token") }
func localRelayStateFile(id string) string { return path.Join(localRelayStateDir(), id+".json") }

var localRelayResultRe = regexp.MustCompile(`(?m)^MACLAW_RELAY_RESULT (\{.*\})\s*$`)

type localRelayState struct {
	State  string `json:"state"`
	Done   int64  `json:"done"`
	Total  int64  `json:"total"`
	Path   string `json:"path"`
	Local  string `json:"local"`
	Port   int    `json:"port"`
	PID    int    `json:"pid"`
	Code   string `json:"code"`
	Error  string `json:"error"`
	Conns  int    `json:"conns"`
	SHA256 string `json:"sha256"`
}

func parseLocalRelayResult(out string) (localRelayState, bool) {
	m := localRelayResultRe.FindAllStringSubmatch(out, -1)
	if len(m) == 0 {
		return localRelayState{}, false
	}
	var st localRelayState
	if json.Unmarshal([]byte(m[len(m)-1][1]), &st) != nil {
		return localRelayState{}, false
	}
	return st, true
}

// lr_… are relay grants; bf_… are uploads into Hub's bot file store.
var localRelayIDRe = regexp.MustCompile(`^(lr_[0-9a-f]{6,32}|bf_[0-9a-f]{23})$`)

func localRelayHelperRun(ctx context.Context, scope agentruntime.Scope, id, token, args string, wait int) (localRelayState, error) {
	if !localRelayIDRe.MatchString(id) {
		return localRelayState{}, fmt.Errorf("Hub returned an invalid relay id")
	}
	run := fmt.Sprintf("python3 %s %s --url %s --token-file %s --state %s --wait %d --detach\n",
		shellQuote(localRelayHelper()), args, shellQuote(localRelayHubURL()), shellQuote(localRelayTokenFile(id)), shellQuote(localRelayStateFile(id)), wait)
	out, err := localRelayBash(ctx, scope, localRelayScript(id, token, run))
	st, ok := parseLocalRelayResult(out)
	if !ok {
		if err != nil {
			return st, fmt.Errorf("the relay helper did not start in the cloud desktop: %v", err)
		}
		return st, fmt.Errorf("the relay helper did not report a result in the cloud desktop: %s", localRelayTail(out))
	}
	return st, nil
}

func localRelayTail(out string) string {
	out = strings.TrimSpace(out)
	if len(out) > 400 {
		out = "…" + out[len(out)-400:]
	}
	return out
}

func localRelayUpload(ctx context.Context, scope agentruntime.Scope, local, remote string) (string, error) {
	if strings.TrimSpace(local) == "" {
		return "", fmt.Errorf("local_path is required: the file on the person's computer")
	}
	if what := localRelayProtectedLocalPath(local); what != "" {
		return "", fmt.Errorf("refusing to copy %s into the cloud desktop; use local_knowledge_search for MaClaw data, or a managed SSH/session mechanism instead of copying private keys", what)
	}
	dest, err := localRelayRemotePath(scope, remote)
	if err != nil {
		return "", err
	}
	r, err := localRelayCall(ctx, scope, "grant_to_cloud", map[string]any{"path": local, "remote": dest})
	if err != nil {
		return "", err
	}
	name := localrelay.SafeName(r.Name)
	if name == "" {
		name = "file"
	}
	switch {
	case dest == "":
		wd := desktopRunWorkDir(scope)
		if wd == "" {
			wd = path.Join(localRelayHome, "local-files")
		}
		dest = path.Join(wd, name)
	case strings.HasSuffix(dest, "/"):
		dest = path.Join(dest, name)
	}
	st, err := localRelayHelperRun(ctx, scope, r.ID, r.Token, "get --out "+shellQuote(dest), 75)
	if err != nil {
		return "", err
	}
	return localRelayTransferText(r.ID, "upload", r.LocalPath, st)
}

func localRelayDownload(ctx context.Context, scope agentruntime.Scope, remote, folder, name string) (string, error) {
	src, err := localRelayRemotePath(scope, remote)
	if err != nil || src == "" || strings.HasSuffix(src, "/") {
		return "", fmt.Errorf("remote_path must name one file in this cloud desktop (zip a folder first)")
	}
	if strings.TrimSpace(name) == "" {
		name = path.Base(src)
	}
	// Ask the person's computer first (folder, size limit, approval), so
	// nothing is uploaded that it would refuse.
	r, err := localRelayCall(ctx, scope, "grant_to_local", map[string]any{"path": folder, "name": name, "remote": src})
	if err != nil {
		return "", err
	}
	// The bytes go through Hub's file store; the computer pulls them over
	// HTTP with resume (the same path as large chat deliveries).
	ref, size, serr := botFileStoreFromDesktop(ctx, scope, src, name, 20*time.Minute)
	if serr != nil && strings.Contains(serr.Error(), "no bot file store yet") {
		// An older Hub: stream through the relay instead.
		st, err := localRelayHelperRun(ctx, scope, r.ID, r.Token, fmt.Sprintf("put --file %s --max %d", shellQuote(src), r.MaxBytes), 75)
		if err != nil {
			return "", err
		}
		return localRelayTransferText(r.ID, "download", src, st)
	}
	_, _ = localRelayCall(context.WithoutCancel(ctx), scope, "close", map[string]any{"id": r.ID})
	if serr != nil {
		return "", serr
	}
	if r.MaxBytes > 0 && size > r.MaxBytes {
		return "", fmt.Errorf("%s is %s, above the %s limit set on the person's computer", src, desktopHumanSize(int(size)), desktopHumanSize(int(r.MaxBytes)))
	}
	f, err := localRelayCall(ctx, scope, "fetch_to_local", map[string]any{"ref": ref, "path": folder, "name": name, "remote": src})
	if err != nil {
		return "", err
	}
	if f.State == "running" {
		return fmt.Sprintf("%s (%s) is uploaded; the person's computer is downloading it into %s now and shows the progress there. It resumes by itself if the connection breaks.", path.Base(src), desktopHumanSize(int(size)), f.Path), nil
	}
	return fmt.Sprintf("Saved %s (%s) on the person's computer at %s.", path.Base(src), desktopHumanSize(int(size)), f.Path), nil
}

// localRelayReadText returns one small UTF-8 text file from the person's
// computer. The folder policy and consent are enforced by the computer.
func localRelayReadText(ctx context.Context, scope agentruntime.Scope, p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("path is required: the text file on the person's computer")
	}
	r, err := localRelayCall(ctx, scope, "read_text", map[string]any{"path": p})
	if err != nil {
		return "", err
	}
	name := firstDesktopText(r.Path, r.Name, p)
	return fmt.Sprintf("%s (%s):\n%s", name, localrelay.HumanSize(r.Size), r.Text), nil
}

// localRelayWriteText saves one small UTF-8 text file on the person's
// computer under a new name; an existing file is never overwritten.
func localRelayWriteText(ctx context.Context, scope agentruntime.Scope, p, name, text string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("name is required for write_text")
	}
	if len(text) > localrelay.MaxTextBytes {
		return "", &localrelay.Err{Code: localrelay.CodeTooLarge, Message: fmt.Sprintf("the text is %s, above the %d KB limit; use upload for larger files", localrelay.HumanSize(int64(len(text))), localrelay.MaxTextBytes>>10)}
	}
	r, err := localRelayCall(ctx, scope, "write_text", map[string]any{
		"path": strings.TrimSpace(p), "name": name, "text": text,
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Saved %s (%s) on the person's computer at %s.", firstDesktopText(r.Name, name), localrelay.HumanSize(r.Size), r.Path), nil
}

// localRelayLANCopy pulls one file straight from a LAN SSH host onto the
// person's computer. The cloud desktop never sees the bytes; this call only
// brokers the small control request. A credential= names an SSH login saved
// on the person's computer, so no secret crosses Hub; plaintext password or
// private_key stays supported for older callers and is never copied into
// the result text.
func localRelayLANCopy(ctx context.Context, scope agentruntime.Scope, args map[string]any) (string, error) {
	host := strings.TrimSpace(desktopArg(args, "host"))
	user := strings.TrimSpace(desktopArg(args, "user"))
	credential := strings.TrimSpace(desktopArg(args, "credential"))
	remote := strings.TrimSpace(desktopArg(args, "remote_path"))
	folder := strings.TrimSpace(desktopArg(args, "local_folder"))
	name := strings.TrimSpace(desktopArg(args, "name"))
	port := localRelayIntArg(args, "port")
	if port <= 0 {
		port = 22
	}
	if host == "" || remote == "" {
		return "", fmt.Errorf("host and remote_path are required: the SSH source machine on the person's network")
	}
	if port > 65535 {
		return "", fmt.Errorf("port is out of range")
	}
	if what := localRelayProtectedLocalPath(remote); what != "" {
		return "", fmt.Errorf("refusing to copy %s from the remote machine; copy ordinary user files instead of credential or key material", what)
	}
	password := desktopArg(args, "password")
	privateKey := desktopArg(args, "private_key")
	if credential == "" {
		if user == "" {
			return "", fmt.Errorf("user is required for lan_copy unless credential names an SSH login saved on the person's computer")
		}
		if password == "" && strings.TrimSpace(privateKey) == "" {
			return "", fmt.Errorf("credential, password or private_key is required for lan_copy; ask the person for the SSH login instead of guessing")
		}
	} else if password != "" || strings.TrimSpace(privateKey) != "" {
		return "", fmt.Errorf("use credential= or password=/private_key= for lan_copy, not both")
	}
	payload := map[string]any{
		"path": folder, "name": name,
		"host": host, "port": port, "user": user,
		"remote_path": remote, "host_key_fingerprint": desktopArg(args, "host_key_fingerprint"),
	}
	if credential != "" {
		payload["credential"] = credential
	} else {
		payload["password"] = password
		payload["private_key"] = privateKey
		payload["key_passphrase"] = desktopArg(args, "key_passphrase")
	}
	r, err := localRelayCall(ctx, scope, "lan_copy", payload)
	if err != nil {
		return "", err
	}
	shownName := firstDesktopText(r.Name, path.Base(remote))
	from := fmt.Sprintf("%s@%s:%d", user, host, port)
	if credential != "" {
		from = fmt.Sprintf("%s (saved credential %s)@%s:%d", firstDesktopText(user, "saved login"), credential, host, port)
	}
	if r.State == "running" {
		return fmt.Sprintf("%s is copying directly from %s to the person's computer at %s. The bytes do not pass through the cloud. The computer shows the transfer progress; use action=list path=<local_folder> later if you need to confirm completion.", shownName, from, r.Path), nil
	}
	return fmt.Sprintf("Saved %s (%s) on the person's computer at %s; copied directly over the LAN from %s, not through the cloud.", shownName, localrelay.HumanSize(r.Size), r.Path, from), nil
}

func localRelayTransferText(id, kind, from string, st localRelayState) (string, error) {
	switch st.State {
	case "done":
		if kind == "upload" {
			return fmt.Sprintf("Copied %s from the person's computer to %s in this cloud desktop (%s).", firstDesktopText(st.Local, from), st.Path, localrelay.HumanSize(st.Total)), nil
		}
		return fmt.Sprintf("Saved %s to the person's computer as %s (%s).", from, st.Path, localrelay.HumanSize(st.Total)), nil
	case "running", "starting":
		return fmt.Sprintf("Still transferring (%s of %s so far). It continues in the background: call action=transfer_status id=%s to check; do not report it as finished yet.", localrelay.HumanSize(st.Done), localrelay.HumanSize(st.Total), id), nil
	}
	msg := strings.TrimSpace(st.Error)
	if msg == "" {
		msg = "the transfer failed"
	}
	return "", &localrelay.Err{Code: firstDesktopText(st.Code, localrelay.CodeFailed), Message: "transfer failed: " + msg}
}

func localRelayReadState(ctx context.Context, scope agentruntime.Scope, id string) (localRelayState, error) {
	if !localRelayIDRe.MatchString(id) {
		return localRelayState{}, fmt.Errorf("id must be the lr_… id from an earlier result")
	}
	out, err := localRelayBash(ctx, scope, fmt.Sprintf("printf 'MACLAW_RELAY_RESULT '; cat %s 2>/dev/null || echo '{\"state\":\"unknown\"}'; echo", shellQuote(localRelayStateFile(id))))
	st, ok := parseLocalRelayResult(out)
	if !ok {
		if err == nil {
			err = errors.New(localRelayTail(out))
		}
		return st, fmt.Errorf("could not read the transfer state: %v", err)
	}
	return st, nil
}

type localRelayStateWithID struct {
	localRelayState
	ID string `json:"id"`
}

// localRelayReadStates reads the helper state files for several relay ids in
// one desktop bash call. It is deliberately best-effort: Hub still knows
// about a grant after the cloud-side listener has died, and callers need the
// grant list even when a state file is absent or unreadable.
func localRelayReadStates(ctx context.Context, scope agentruntime.Scope, ids []string) map[string]localRelayState {
	out := make(map[string]localRelayState, len(ids))
	if len(ids) == 0 {
		return out
	}
	paths := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		if !localRelayIDRe.MatchString(id) || seen[id] {
			continue
		}
		seen[id] = true
		paths = append(paths, localRelayStateFile(id))
	}
	if len(paths) == 0 {
		return out
	}
	rawPaths, _ := json.Marshal(paths)
	cmd := fmt.Sprintf("printf 'MACLAW_RELAY_RESULT '; python3 - <<'PY'\nimport json, os\nout = []\nfor p in %s:\n    try:\n        with open(p) as f:\n            d = json.load(f)\n        d['id'] = os.path.basename(p)[:-5]\n        out.append(d)\n    except Exception:\n        pass\nprint(json.dumps({'states': out}, separators=(',', ':')))\nPY\n", rawPaths)
	text, err := localRelayBash(ctx, scope, cmd)
	m := localRelayResultRe.FindAllStringSubmatch(text, -1)
	if len(m) == 0 {
		_ = err
		return out
	}
	var payload struct {
		States []localRelayStateWithID `json:"states"`
	}
	if json.Unmarshal([]byte(m[len(m)-1][1]), &payload) != nil {
		return out
	}
	for _, st := range payload.States {
		if st.ID != "" {
			out[st.ID] = st.localRelayState
		}
	}
	return out
}

func localRelayTransferStatus(ctx context.Context, scope agentruntime.Scope, id string) (string, error) {
	st, err := localRelayReadState(ctx, scope, id)
	if err != nil {
		return "", err
	}
	if st.State == "unknown" {
		return "", fmt.Errorf("no transfer or tunnel %s in this cloud desktop", id)
	}
	if st.State == "listening" {
		return fmt.Sprintf("Tunnel %s is listening on 127.0.0.1:%d (%d connections so far).%s", id, st.Port, st.Conns, localRelayErrNote(st)), nil
	}
	if st.State == "closed" {
		return fmt.Sprintf("Tunnel %s is closed: %s", id, st.Error), nil
	}
	return localRelayTransferText(id, map[bool]string{true: "upload", false: "download"}[st.Local != ""], "", st)
}

func localRelayErrNote(st localRelayState) string {
	if strings.TrimSpace(st.Error) == "" {
		return ""
	}
	return " Last connection error: " + st.Error
}

// localRelayReuseForwardTunnel reports the already-open forward tunnel to the
// same host:port instead of minting a duplicate. A grant whose helper never
// came up (or died) does not count — the caller then opens a fresh one. An
// explicit local_port the existing listener does not match cannot be
// satisfied by reuse either.
func localRelayReuseForwardTunnel(ctx context.Context, scope agentruntime.Scope, host string, port, localPort int) (string, bool) {
	r, err := localRelayCall(ctx, scope, "grants", nil)
	if err != nil {
		return "", false
	}
	wantHost := strings.ToLower(strings.TrimSpace(host))
	for _, g := range r.Grants {
		if g.Kind != localrelay.KindForward || g.Port != port {
			continue
		}
		if strings.ToLower(strings.TrimSpace(g.Host)) != wantHost {
			continue
		}
		st, serr := localRelayReadState(ctx, scope, g.ID)
		if serr != nil || st.State != "listening" || st.Port == 0 {
			continue
		}
		if localPort > 0 && st.Port != localPort {
			continue
		}
		idle := ""
		if g.IdleMin > 0 {
			idle = fmt.Sprintf(" It closes after %d idle minutes.", g.IdleMin)
		}
		target := fmt.Sprintf("%s:%d", host, port)
		return localRelayForwardTunnelText(g.ID, st, target, host, r.Addr, idle, true), true
	}
	return "", false
}

// localRelayForwardTunnelText is the user-facing instruction for one forward
// tunnel, fresh or reused: how to reach the person's network host through
// 127.0.0.1 in this desktop, and how to close it.
func localRelayForwardTunnelText(id string, st localRelayState, target, host, addr, idle string, reused bool) string {
	lead := fmt.Sprintf("Tunnel %s open", id)
	if reused {
		lead = fmt.Sprintf("Tunnel %s is already open", id)
	}
	_ = addr // connections stay inside the desktop; the hub address never enters the instructions
	return fmt.Sprintf("%s: 127.0.0.1:%d in this cloud desktop reaches %s on the person's network (each new connection may ask them once).%s\n"+
		"ssh -p %d USER@127.0.0.1 ; scp -P %d file USER@127.0.0.1: ; curl http://127.0.0.1:%d/\n"+
		"Close it with action=tunnel_close id=%s when done.",
		lead, st.Port, firstDesktopText(target, host), idle, st.Port, st.Port, st.Port, id)
}

func localRelayTunnel(ctx context.Context, scope agentruntime.Scope, kind, host string, port, localPort int) (string, error) {
	if localPort < 0 || localPort > 65535 {
		return "", fmt.Errorf("local_port is out of range")
	}
	host = strings.TrimSpace(host)
	op := "grant_socks"
	extra := map[string]any{}
	if kind == localrelay.KindForward {
		if host == "" || port <= 0 || port > 65535 {
			return "", fmt.Errorf("host and port are required (for ssh, port=22)")
		}
		if reused, ok := localRelayReuseForwardTunnel(ctx, scope, host, port, localPort); ok {
			return reused, nil
		}
		op = "grant_forward"
		extra["host"], extra["port"] = host, port
	}
	r, err := localRelayCall(ctx, scope, op, extra)
	if err != nil {
		return "", err
	}
	mode := "socks"
	if kind == localrelay.KindForward {
		mode = "forward"
	}
	st, err := localRelayHelperRun(ctx, scope, r.ID, r.Token, fmt.Sprintf("%s --port %d", mode, localPort), 15)
	if err != nil {
		_, _ = localRelayCall(ctx, scope, "close", map[string]any{"id": r.ID})
		return "", err
	}
	if st.State != "listening" || st.Port == 0 {
		_, _ = localRelayCall(ctx, scope, "close", map[string]any{"id": r.ID})
		msg := firstDesktopText(st.Error, "it did not start listening")
		return "", fmt.Errorf("the tunnel could not start in the cloud desktop: %s", msg)
	}
	idle := ""
	if r.IdleMin > 0 {
		idle = fmt.Sprintf(" It closes after %d idle minutes.", r.IdleMin)
	}
	if kind == localrelay.KindForward {
		target := fmt.Sprintf("%s:%d", host, port)
		return localRelayForwardTunnelText(r.ID, st, target, host, r.Addr, idle, false), nil
	}
	return fmt.Sprintf("SOCKS5 proxy %s open on 127.0.0.1:%d in this cloud desktop; connections go out from the person's computer (each new host asks them once).%s\n"+
		"curl --socks5-hostname 127.0.0.1:%d http://HOST:PORT/ ; ssh -o ProxyCommand=\"python3 %s stdio %%h %%p --url %s --token-file %s\" USER@HOST\n"+
		"Close it with action=tunnel_close id=%s when done.",
		r.ID, st.Port, idle, st.Port, localRelayHelper(), localRelayHubURL(), localRelayTokenFile(r.ID), r.ID), nil
}

func localRelayClose(ctx context.Context, scope agentruntime.Scope, id string) (string, error) {
	if !localRelayIDRe.MatchString(id) {
		return "", fmt.Errorf("id must be the lr_… id from tunnel_open or tunnel_list")
	}
	r, err := localRelayCall(ctx, scope, "close", map[string]any{"id": id})
	if err != nil {
		return "", err
	}
	stateFile := localRelayStateFile(id)
	_, berr := localRelayBash(ctx, scope, fmt.Sprintf("p=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1])).get(\"pid\",0))' %s 2>/dev/null || echo 0); [ \"$p\" -gt 1 ] 2>/dev/null && kill \"$p\" 2>/dev/null; rm -f %s %s; echo closed",
		shellQuote(stateFile), shellQuote(localRelayTokenFile(id)), shellQuote(stateFile)))
	text := fmt.Sprintf("Tunnel %s closed", id)
	if !r.Closed {
		text = fmt.Sprintf("Tunnel %s was already closed on Hub", id)
	}
	if berr != nil {
		return text + fmt.Sprintf("; stopping its listener in the cloud desktop failed: %v", berr), nil
	}
	return text + "; its listener in the cloud desktop is stopped.", nil
}

func localRelayTunnels(ctx context.Context, scope agentruntime.Scope) (string, error) {
	r, err := localRelayCall(ctx, scope, "grants", nil)
	if err != nil {
		return "", err
	}
	if len(r.Grants) == 0 {
		return "No open tunnels or pending transfers.", nil
	}
	return strings.TrimSpace(localRelayGrantLines(r.Grants)), nil
}

func localRelayGrantLines(grants []localrelay.Grant) string {
	var b strings.Builder
	b.WriteString("Open relays:\n")
	for _, g := range grants {
		switch g.Kind {
		case localrelay.KindForward:
			fmt.Fprintf(&b, "- %s tunnel to %s:%d, %d connections, %s out / %s in\n", g.ID, g.Host, g.Port, g.Uses, localrelay.HumanSize(g.BytesUp), localrelay.HumanSize(g.BytesDown))
		case localrelay.KindSocks:
			fmt.Fprintf(&b, "- %s SOCKS proxy, %d connections, last %s\n", g.ID, g.Uses, firstDesktopText(g.LastTarget, "none"))
		default:
			fmt.Fprintf(&b, "- %s pending %s of %s\n", g.ID, g.Kind, firstDesktopText(g.Name, g.LocalPath))
		}
	}
	return b.String()
}
