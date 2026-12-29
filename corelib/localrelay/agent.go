package localrelay

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/botlog"
	"github.com/RapidAI/CodeClaw/corelib/keyedlock"
	"github.com/hashicorp/yamux"
	"golang.org/x/crypto/ssh"
)

// ACPOpenRequest names the local ACP target a relay request approved.
// Target is normalized (never empty). FilesFull is the caller's file access;
// AutoApprove follows FilesFull so that enabling full control for local
// resources lets the caller use local ACP targets without repeated prompts,
// while ask mode always prompts locally.
type ACPOpenRequest struct {
	Target       string
	TargetName   string
	Kind         string
	AllowedRoots []string
	AutoApprove  bool
	FilesFull    bool
	BotID        string
	BotName      string
	RunID        string
	Caller       string
}

// Answer is the person's reply to one Prompt.
type Answer string

const (
	AnswerDeny   Answer = "deny"
	AnswerOnce   Answer = "once"
	AnswerAlways Answer = "always"
)

// Prompt is one question shown on the person's computer.
type Prompt struct {
	ID      string `json:"id"`
	BotID   string `json:"bot_id"`
	BotName string `json:"bot_name"`
	// Kind is read, write, list, network, acp or mcp.
	Kind string `json:"kind"`
	// Caller is the kind of caller asking: "mbot" or "cloud-agent".
	// The person sees who is asking.
	Caller string `json:"caller,omitempty"`
	// Target is the local path or host:port.
	Target string `json:"target"`
	// Folder is the folder the file lives in. An "always allow" answer
	// remembers the folder, not the file: the person opened the folder,
	// and the next file in it must not ask again.
	Folder string `json:"folder,omitempty"`
	// Remote is the cloud-side path of a transfer.
	Remote string `json:"remote,omitempty"`
	// Outside: the path is outside every allowed folder.
	Outside bool `json:"outside,omitempty"`
	// Private: a LAN, link-local or loopback address. Local: this computer.
	Private bool  `json:"private,omitempty"`
	Local   bool  `json:"local,omitempty"`
	Size    int64 `json:"size,omitempty"`
	// Seconds the question waits before it counts as no.
	Seconds int `json:"seconds"`
	// ACPTarget is the local ACP target id for Kind "acp" prompts.
	ACPTarget string `json:"acp_target,omitempty"`
}

// TransferEvent reports one transfer or tunnel connection for the bot chat.
type TransferEvent struct {
	ID        string `json:"id"`
	BotID     string `json:"bot_id"`
	BotName   string `json:"bot_name,omitempty"`
	RunID     string `json:"run_id,omitempty"`
	Direction string `json:"direction"` // to_cloud, to_local, tunnel
	Name      string `json:"name,omitempty"`
	LocalPath string `json:"local_path,omitempty"`
	Remote    string `json:"remote,omitempty"`
	Target    string `json:"target,omitempty"`
	Size      int64  `json:"size,omitempty"`
	Done      int64  `json:"done"`
	State     string `json:"state"` // running, done, failed, closed
	Error     string `json:"error,omitempty"`
}

// SSHCredential is one saved SSH login used by OpLanCopy. It is resolved
// on the person's computer by name; only the name travels with the request.
type SSHCredential struct {
	User          string
	Password      string
	PrivateKey    string
	KeyPassphrase string
}

// AuditEvent is one finished relay request for the local audit log. It
// carries the operation, caller, target, and result, never request secrets
// (Password, PrivateKey, Args, or Text).
type AuditEvent struct {
	At         time.Time `json:"at"`
	Op         string    `json:"op"`
	Caller     string    `json:"caller,omitempty"`
	BotID      string    `json:"bot_id,omitempty"`
	BotName    string    `json:"bot_name,omitempty"`
	RunID      string    `json:"run_id,omitempty"`
	Path       string    `json:"path,omitempty"`
	Host       string    `json:"host,omitempty"`
	Port       int       `json:"port,omitempty"`
	Server     string    `json:"server,omitempty"`
	Tool       string    `json:"tool,omitempty"`
	ACPTarget  string    `json:"acp_target,omitempty"`
	Result     string    `json:"result"`
	Error      string    `json:"error,omitempty"`
	DurationMs int64     `json:"duration_ms,omitempty"`
}

// Agent answers Hub's streams on the person's computer.
type Agent struct {
	Home string
	// Load returns the current policy. Required.
	Load func() Settings
	// Remember persists an "always allow" decision: the key, and the
	// shared-whitelist entry the decision implies.
	Remember func(key string, whitelist WhitelistEntry) error
	// Ask shows a question and waits; nil answers no to everything new.
	Ask func(ctx context.Context, p Prompt) Answer
	// Notify receives transfer progress; may be nil.
	Notify func(TransferEvent)
	// Lookup resolves host names; nil uses net.LookupIP.
	Lookup func(string) ([]net.IP, error)
	// Dial connects to a checked address; nil uses net.Dialer.
	Dial func(ctx context.Context, addr string) (net.Conn, error)
	// Fetch downloads from Hub's file store; nil refuses OpFetch.
	Fetch Fetcher
	// RefreshLink returns a new signed path for a stored file whose link
	// expired; may be nil.
	RefreshLink func(ctx context.Context, ref string) (string, error)
	// MCP runs one stdio MCP tool configured on this computer. Nil refuses.
	MCP func(ctx context.Context, serverID, toolName, argsJSON string) (string, error)
	// ACP opens a connection to one local ACP target on this computer. The
	// GUI decides which target to start or dial, injects the Mode B token
	// on this side, and keeps the cloud side from seeing it. Nil refuses
	// OpACP.
	ACP func(ctx context.Context, req ACPOpenRequest) (net.Conn, error)
	// HostKey checks or pins the SSH host key of a lan_copy (trust on first
	// use on the person's computer). Nil keeps the old behaviour of not
	// verifying the host key.
	HostKey func(host string, key ssh.PublicKey) error
	// Credential resolves a saved SSH login on this computer by name for
	// lan_copy. The secret stays here; only the name crosses Hub. Nil
	// refuses requests that name a credential.
	Credential func(name string) (SSHCredential, error)
	// Audit receives one event per finished relay request for local
	// auditing (who, what, where, result). Nil disables the hook. Secrets
	// (passwords, private keys, MCP args, text bodies) are never included.
	Audit func(AuditEvent)
	// AgentShare handles OpAgentShareChat streams for peer LLM sharing.
	// The handler owns reading req.Size bytes of OpenAI request JSON and
	// writing the JSON header line + OpenAI response stream.
	AgentShare func(ctx context.Context, req Request, stream net.Conn) error

	mu     sync.Mutex
	grants map[string]time.Time
	locks  keyedlock.Table
}

// onceTTL is how long a "once" answer covers the same class. A path outside
// the allowed folders is asked again soon; a folder class or a network
// target lasts the session so an ssh reconnect does not ask every time.
func onceTTL(class string) time.Duration {
	if strings.HasPrefix(class, "path:") {
		return 10 * time.Minute
	}
	return 12 * time.Hour
}

func (a *Agent) settings() Settings {
	if a == nil || a.Load == nil {
		return Settings{}
	}
	return a.Load().Normalize()
}

func (a *Agent) granted(key string, s Settings) bool {
	for _, k := range s.Approved {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	until, ok := a.grants[key]
	return ok && time.Now().Before(until)
}

// approve asks once per bot and class. Concurrent requests of the same
// class wait for the first answer instead of stacking questions. Full
// access skips the question. A switch to full access is read again after
// the wait, so a question already on screen and the request queued behind
// it are allowed too, without storing a per-path grant.
//
// kind picks the half of the caller's access that applies: files or
// network. The caller's own switch decides whether the question is asked
// at all.
func (a *Agent) approve(ctx context.Context, s Settings, caller Caller, kind, botID, class string, p Prompt) error {
	if a.accessFor(s, caller, kind) == AccessModeFull {
		return nil
	}
	// A target on the shared whitelist does not ask: the person opened
	// this folder (or this host, or this MCP server) for every caller on
	// this computer, so another caller may use it without a question of
	// its own. This is what makes "always allow" worth anything: the
	// answer lands in the shared list and nobody asks again.
	if whitelistHit(class, s) {
		return nil
	}
	key := approvalKey(caller, botID, class)
	legacyKey := legacyApprovalKey(botID, class)
	if a.granted(key, s) || (caller == CallerMBot && a.granted(legacyKey, s)) {
		return nil
	}
	unlockApprove := a.locks.Lock(key)
	defer unlockApprove()
	fresh := a.settings()
	if a.accessFor(fresh, caller, kind) == AccessModeDenied {
		return errCallerDeniedForKind(caller, kind)
	}
	if a.accessFor(fresh, caller, kind) == AccessModeFull || whitelistHit(class, fresh) || a.granted(key, fresh) || (caller == CallerMBot && a.granted(legacyKey, fresh)) {
		return nil
	}
	if a.Ask == nil {
		return &Err{Code: CodeDenied, Message: "this computer cannot show the question, so the request was refused"}
	}
	p.ID = newID()
	p.Caller = string(caller)
	p.Seconds = fresh.ConfirmSeconds
	askCtx, cancel := context.WithTimeout(ctx, time.Duration(fresh.ConfirmSeconds)*time.Second)
	defer cancel()
	answer := a.Ask(askCtx, p)
	// The person may have turned this caller off while the question was
	// on screen. The refusal is final: an answer that arrived after the
	// switch does not bring the caller back.
	after := a.settings()
	switch a.accessFor(after, caller, kind) {
	case AccessModeDenied:
		return errCallerDeniedForKind(caller, kind)
	case AccessModeFull:
		return nil
	}
	switch answer {
	case AnswerOnce, AnswerAlways:
		a.mu.Lock()
		if a.grants == nil {
			a.grants = map[string]time.Time{}
		}
		a.grants[key] = time.Now().Add(onceTTL(class))
		a.mu.Unlock()
		if answer == AnswerAlways && a.Remember != nil {
			if err := a.Remember(key, whitelistFor(class, p)); err != nil {
				botlog.Write(botID, "localrelay.remember", err)
			}
		}
		return nil
	}
	if askCtx.Err() != nil && ctx.Err() == nil {
		return &Err{Code: CodeTimeout, Message: fmt.Sprintf("nobody answered the question on the computer within %d seconds, so it was not allowed", fresh.ConfirmSeconds)}
	}
	if ctx.Err() != nil {
		return &Err{Code: CodeTimeout, Message: "the request was cancelled before the person answered"}
	}
	return &Err{Code: CodeDenied, Message: "the person declined this on their computer"}
}

// approvalKey names one remembered answer. The caller kind is part of the
// key so an MBot and a cloud agent that happen to share an id can never use
// each other's answer.
func approvalKey(caller Caller, botID, class string) string {
	return string(caller) + "|" + strings.TrimSpace(botID) + "|" + class
}

// legacyApprovalKey is the key format older versions stored. It stays valid
// for the MBot caller only: a cloud agent's old key is indistinguishable from
// an MBot's with the same id, so a cloud agent asks once more instead.
func legacyApprovalKey(botID, class string) string {
	return strings.TrimSpace(botID) + "|" + class
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func respondErr(w io.Writer, err error) {
	var e *Err
	if !errors.As(err, &e) {
		e = &Err{Code: CodeFailed, Message: err.Error()}
	}
	_ = WriteLine(w, Response{Code: e.Code, Error: e.Message})
}

var agentStreamBufReaderPool = sync.Pool{
	New: func() any { return bufio.NewReaderSize(nil, 32<<10) },
}

// ServeStream handles one stream until it is done and closes it.
func (a *Agent) ServeStream(ctx context.Context, stream net.Conn) {
	defer stream.Close()
	br := agentStreamBufReaderPool.Get().(*bufio.Reader)
	br.Reset(stream)
	var req Request
	_ = stream.SetReadDeadline(time.Now().Add(30 * time.Second))
	readErr := ReadLineBuffered(br, &req)
	var prefetched []byte
	if readErr == nil {
		if n := br.Buffered(); n > 0 {
			prefetched = make([]byte, n)
			_, _ = io.ReadFull(br, prefetched)
		}
	}
	br.Reset(nil)
	agentStreamBufReaderPool.Put(br)
	if readErr != nil {
		return
	}
	_ = stream.SetReadDeadline(time.Time{})
	conn := stream
	if len(prefetched) > 0 {
		conn = &bufConn{Conn: stream, buf: prefetched}
	}
	started := time.Now()
	err := a.handle(ctx, conn, req)
	fields := []string{"op", req.Op, "run", req.RunID, "ms", strconv.FormatInt(time.Since(started).Milliseconds(), 10)}
	if req.Path != "" {
		fields = append(fields, "path", req.Path)
	}
	if req.Host != "" {
		fields = append(fields, "target", net.JoinHostPort(req.Host, strconv.Itoa(req.Port)))
	}
	if req.Op == OpMCP {
		// Args can carry an SSH password. The server and tool are enough
		// to see which call failed on the way across Hub.
		fields = append(fields, "server", req.Server, "tool", req.Tool)
	}
	if req.Op == OpACP || req.Op == OpCheckACP {
		fields = append(fields, "acp_target", ACPRequestTarget(req.ACPTarget))
	}
	var logErr error
	if err != nil {
		logErr = errors.New(redactRequestError(req, err))
	}
	if req.Op != OpPing {
		botlog.Write(firstNonEmpty(req.BotID, "localrelay"), "localrelay."+req.Op, logErr, fields...)
	}
	if a.Audit != nil && req.Op != OpPing {
		result := "ok"
		if err != nil {
			result = CodeOf(err)
		}
		a.Audit(AuditEvent{
			At: time.Now().UTC(), Op: clipAuditField(req.Op, 64), Caller: string(CallerOf(req.Caller)),
			BotID: clipAuditField(req.BotID, 128), BotName: clipAuditField(req.BotName, 128), RunID: clipAuditField(req.RunID, 128),
			Path: clipAuditField(req.Path, 512), Host: clipAuditField(req.Host, 256), Port: req.Port,
			Server: clipAuditField(req.Server, 128), Tool: clipAuditField(req.Tool, 128),
			ACPTarget: clipAuditField(acpAuditTarget(req), 64),
			Result:    result, Error: auditErrorText(req, err),
			DurationMs: time.Since(started).Milliseconds(),
		})
	}
	if err != nil {
		respondErr(stream, err)
	}
}

// redactRequestError removes the request's secrets from an error message
// before it is written to a local log or the audit trail: an MCP tool that
// echoes its arguments must not store an SSH password anywhere.
func redactRequestError(req Request, err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	for _, secret := range auditSecrets(req) {
		msg = RedactSecret(msg, secret)
	}
	return msg
}

// auditErrorText keeps an audit error on one line and bounded.
func auditErrorText(req Request, err error) string {
	if err == nil {
		return ""
	}
	msg := strings.Join(strings.Fields(redactRequestError(req, err)), " ")
	if runes := []rune(msg); len(runes) > 240 {
		msg = string(runes[:240]) + "..."
	}
	return msg
}

// clipAuditField keeps one audit field bounded: an oversized path or host
// from a request must not grow the local audit file without limit.
func clipAuditField(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

// auditSecrets collects every secret a request can carry. Credential names
// are not secrets: the saved login stays on the computer.
func auditSecrets(req Request) []string {
	out := make([]string, 0, 8)
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	add(req.Password)
	add(req.PrivateKey)
	add(req.KeyPassphrase)
	if args := strings.TrimSpace(req.Args); args != "" {
		var v any
		if json.Unmarshal([]byte(args), &v) == nil {
			collectAuditStrings(v, add)
		} else {
			add(args)
		}
	}
	return out
}

func collectAuditStrings(v any, add func(string)) {
	switch x := v.(type) {
	case string:
		add(x)
	case []any:
		for _, item := range x {
			collectAuditStrings(item, add)
		}
	case map[string]any:
		for _, item := range x {
			collectAuditStrings(item, add)
		}
	}
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

var errFilesOff = &Err{Code: CodeDisabled, Message: "bots may not use files on this computer: it is turned off in the 本地访问 settings"}
var errNetOff = &Err{Code: CodeDisabled, Message: "bots may not reach this computer's network: it is turned off in the 本地访问 settings"}

// Resource kinds: which half of a caller's access a request touches.
const (
	resourceFiles   = "files"
	resourceNetwork = "network"
)

// errCallerDenied refuses one caller for one kind of resource. The person
// turned that caller off in the settings, so the refusal is final: the
// caller must not retry it.
func errCallerDenied(caller Caller, what string) error {
	return &Err{Code: CodeDenied, Message: fmt.Sprintf("%s may not use %s on this computer: it is turned off in %s", callerLabel(caller), what, callerSettingsPath(caller))}
}

// callerLabel names the caller for the bot that reads the refusal.
func callerLabel(caller Caller) string {
	if caller == CallerCloudAgent {
		return "the cloud agent"
	}
	return "bots"
}

// errCallerDeniedForKind refuses one caller for the half of the resource
// the request touches.
func errCallerDeniedForKind(caller Caller, kind string) error {
	if kind == resourceNetwork {
		return errCallerDenied(caller, "local resources")
	}
	return errCallerDenied(caller, "files")
}

// callerSettingsPath names where the person turns this caller back on.
func callerSettingsPath(caller Caller) string {
	if caller == CallerCloudAgent {
		return "MaClaw 设置 → 云端 Agent"
	}
	return "MBot管理 → 设置 → 本地访问"
}

// whitelistHit reports whether the class names a target the person
// already allowed for every caller: a folder inside the shared roots, a
// host that matched a shared rule, or a third-party MCP server on the
// shared MCP list. The class prefix is what CheckPath, CheckNet and mcp()
// computed, so the answer follows the same decision.
func whitelistHit(class string, s Settings) bool {
	if strings.HasPrefix(class, "root:") || strings.HasPrefix(class, "netrule:") {
		return true
	}
	if strings.HasPrefix(class, "mcp:") {
		return s.MCPAllowed(strings.TrimPrefix(class, "mcp:"))
	}
	return false
}

// accessFor returns the caller's access for one kind of resource.
func (a *Agent) accessFor(s Settings, caller Caller, kind string) AccessMode {
	if kind == resourceNetwork {
		return s.NetworkAccess(string(caller))
	}
	return s.FileAccess(string(caller))
}

// whitelistFor turns an "always allow" answer into the shared-whitelist
// entry it implies. A folder outside the allowed roots becomes a root; a
// network target becomes an allowed host; a third-party MCP server
// becomes an allowed server. A target that is already a root, a rule or
// an allowed server needs no entry.
func whitelistFor(class string, p Prompt) WhitelistEntry {
	switch {
	case strings.HasPrefix(class, "mcp:"):
		return WhitelistEntry{MCP: strings.TrimSpace(strings.TrimPrefix(class, "mcp:"))}
	case strings.HasPrefix(class, "path:"):
		// The entry is the FOLDER, not the file: a root that points at a
		// file is not a folder, and the next file in that folder would
		// ask again.
		folder := strings.TrimSpace(p.Folder)
		if folder == "" {
			folder = strings.TrimSpace(p.Target)
		}
		return WhitelistEntry{Path: folder, Write: strings.Contains(class, ":write:")}
	case strings.HasPrefix(class, "net:"):
		return WhitelistEntry{Host: strings.TrimSpace(p.Target)}
	}
	return WhitelistEntry{}
}

func (a *Agent) handle(ctx context.Context, stream net.Conn, req Request) error {
	// Fast-path OpAgentShareChat before loading local file/network/ACP settings:
	// Agent Share enforces its own local grant + quota rules in corelib/agentshare
	// and does not consult bot_local_access.json or ACP target probes.
	if req.Op == OpAgentShareChat {
		if a.AgentShare == nil {
			return &Err{Code: CodeDisabled, Message: "agent share is not available on this computer"}
		}
		if err := WriteLine(stream, Response{OK: true}); err != nil {
			return err
		}
		return a.AgentShare(ctx, req, stream)
	}
	s := a.settings()
	caller := CallerOf(req.Caller)
	// The caller's own switch comes first: a caller that is turned off is
	// refused whatever the shared whitelist says. The whitelist says which
	// resources the person opened; the caller bucket says who may use them.
	switch req.Op {
	case OpList, OpCheckRead, OpRead, OpReadText, OpCheckWrite, OpWrite, OpWriteText, OpFetch, OpMCP:
		if s.FileAccess(string(caller)) == AccessModeDenied {
			return errCallerDenied(caller, "files")
		}
	case OpCheckDial, OpDial, OpReachCheck:
		if s.NetworkAccess(string(caller)) == AccessModeDenied {
			return errCallerDenied(caller, "local resources")
		}
	case OpCheckACP, OpACP:
		if s.FileAccess(string(caller)) == AccessModeDenied {
			return errCallerDenied(caller, "local ACP")
		}
	case OpLanCopy:
		// lan_copy does both halves: it reads a file AND reaches the
		// intranet machine the file comes from. A caller that may not
		// reach the network may not pull a file off an intranet machine
		// either, so both switches apply.
		if s.FileAccess(string(caller)) == AccessModeDenied {
			return errCallerDenied(caller, "files")
		}
		if s.NetworkAccess(string(caller)) == AccessModeDenied {
			return errCallerDenied(caller, "local resources")
		}
	}
	switch req.Op {
	case OpPing:
		return WriteLine(stream, Response{OK: true, Summary: a.summary(s, req)})
	case OpList:
		if !s.FilesEnabled {
			return errFilesOff
		}
		return a.list(ctx, stream, s, req)
	case OpCheckRead, OpRead:
		if !s.FilesEnabled {
			return errFilesOff
		}
		return a.read(ctx, stream, s, req)
	case OpReadText:
		if !s.FilesEnabled {
			return errFilesOff
		}
		return a.readText(ctx, stream, s, req)
	case OpCheckWrite, OpWrite:
		if !s.FilesEnabled {
			return errFilesOff
		}
		return a.write(ctx, stream, s, req)
	case OpWriteText:
		if !s.FilesEnabled {
			return errFilesOff
		}
		return a.writeText(ctx, stream, s, req)
	case OpFetch:
		if !s.FilesEnabled {
			return errFilesOff
		}
		return a.fetch(ctx, stream, s, req)
	case OpLanCopy:
		if !s.FilesEnabled {
			return errFilesOff
		}
		if !s.NetworkEnabled {
			return errNetOff
		}
		return a.lanCopy(ctx, stream, s, req)
	case OpCheckDial, OpDial:
		if !s.NetworkEnabled {
			return errNetOff
		}
		return a.dial(ctx, stream, s, req)
	case OpReachCheck:
		if !s.NetworkEnabled {
			return errNetOff
		}
		return a.reachCheck(ctx, stream, s, req)
	case OpMCP:
		return a.mcp(ctx, stream, s, req)
	case OpCheckACP, OpACP:
		return a.acp(ctx, stream, s, req)
	}
	return &Err{Code: CodeInvalid, Message: "unknown request " + req.Op}
}

// ACPRequestTarget normalizes a request's ACP target id: empty means the
// built-in default target.
func ACPRequestTarget(target string) string {
	target = NormalizeACPTargetID(target)
	if target == "" {
		return ACPTargetDefault
	}
	return target
}

func acpAuditTarget(req Request) string {
	if req.Op != OpACP && req.Op != OpCheckACP {
		return ""
	}
	return ACPRequestTarget(req.ACPTarget)
}

// resolveACPTarget applies the local registry and the cloud-exposure rules:
//   - the built-in default target (maclaw) keeps its historical behaviour when
//     the settings carry no target list; when listed it only has to be enabled;
//   - any other target must exist, be enabled and explicitly allow cloud bots.
//     Full file access is not a substitute for that permission.
func (a *Agent) resolveACPTarget(s Settings, targetID string) (ACPTarget, error) {
	target, found := s.ACPTargetByID(targetID)
	if targetID == ACPTargetDefault {
		if !found {
			return ACPTarget{ID: ACPTargetDefault, Name: "MaClaw AI 助手", Kind: "host", Builtin: true, Enabled: true, AllowCloudBots: true, Available: true}, nil
		}
		if !target.Enabled {
			return ACPTarget{}, &Err{Code: CodeDisabled, Message: "本机的默认 ACP 目标（maclaw）已在 设置 → 编程工具 → 本地 ACP 目标 里停用"}
		}
		// The built-in target is open to cloud bots by default even when an
		// older config omits allow_cloud_bots.
		target.AllowCloudBots = true
		return target, nil
	}
	if !found {
		return ACPTarget{}, &Err{Code: CodeNotFound, Message: fmt.Sprintf("本机没有名为 %q 的 ACP 目标（请在本机 MaClaw 的 设置 → 编程工具 → 本地 ACP 目标 中添加并启用）", targetID)}
	}
	if !target.Enabled {
		return ACPTarget{}, &Err{Code: CodeDisabled, Message: fmt.Sprintf("本机的 ACP 目标 %q 已停用（设置 → 编程工具 → 本地 ACP 目标）", targetID)}
	}
	if !target.AllowCloudBots {
		return ACPTarget{}, &Err{Code: CodeDisabled, Message: fmt.Sprintf("本机的 ACP 目标 %q 没有允许云 Bot 使用：请在本机 MaClaw 的 设置 → 编程工具 → 本地 ACP 目标 里勾选「允许云 Bot」", targetID)}
	}
	kind := strings.ToLower(strings.TrimSpace(target.Kind))
	if kind == "" {
		kind = "stdio"
	}
	if kind != "stdio" {
		return ACPTarget{}, &Err{Code: CodeDisabled, Message: fmt.Sprintf("本机的 ACP 目标 %q 类型 %q 不受支持（v1 只支持 stdio，host 只用于内置 maclaw）", targetID, kind)}
	}
	if !target.Available {
		detail := strings.TrimSpace(target.Detail)
		if detail == "" {
			detail = "目标不可用"
		}
		return ACPTarget{}, &Err{Code: CodeFailed, Message: fmt.Sprintf("本机的 ACP 目标 %q 当前不可用：%s", targetID, detail)}
	}
	target.Kind = kind
	return target, nil
}

// acp approves the caller once per target, then either answers an
// availability check or pipes the ACP stream to the target connection.
func (a *Agent) acp(ctx context.Context, stream net.Conn, s Settings, req Request) error {
	if a == nil || a.ACP == nil {
		return &Err{Code: CodeDisabled, Message: "this computer cannot serve local ACP"}
	}
	caller := CallerOf(req.Caller)
	targetID := ACPRequestTarget(req.ACPTarget)
	target, err := a.resolveACPTarget(s, targetID)
	if err != nil {
		return err
	}
	targetName := strings.TrimSpace(target.Name)
	if targetName == "" {
		targetName = targetID
	}
	// The default target keeps the old approval class so an existing
	// "always allow" answer stays valid. Every external target has its own
	// class and never shares an approval with another target.
	class := "acp"
	promptTarget := "本地 ACP（编程工具）"
	if targetID != ACPTargetDefault {
		class = "acp:" + targetID
		promptTarget = "本地 ACP：" + targetName
	}
	if err := a.approve(ctx, s, caller, resourceFiles, req.BotID, class, Prompt{
		BotID: req.BotID, BotName: req.BotName, Kind: "acp", Target: promptTarget, ACPTarget: targetID,
	}); err != nil {
		return err
	}
	filesFull := s.FileAccess(string(caller)) == AccessModeFull
	openReq := ACPOpenRequest{
		Target:       targetID,
		TargetName:   targetName,
		Kind:         target.Kind,
		AllowedRoots: append([]string(nil), target.AllowedRoots...),
		AutoApprove:  filesFull,
		FilesFull:    filesFull,
		BotID:        req.BotID,
		BotName:      req.BotName,
		RunID:        req.RunID,
		Caller:       string(caller),
	}
	conn, err := a.ACP(ctx, openReq)
	if err != nil {
		return err
	}
	if req.Op == OpCheckACP {
		_ = conn.Close()
		return WriteLine(stream, Response{OK: true})
	}
	defer conn.Close()
	if err := WriteLine(stream, Response{OK: true}); err != nil {
		return nil
	}
	ev := TransferEvent{ID: newID(), BotID: req.BotID, BotName: req.BotName, RunID: req.RunID, Direction: "acp", Target: targetID, State: "running"}
	a.notify(ev)
	up, down := Pipe(stream, conn)
	ev.Done = up + down
	ev.State = "closed"
	a.notify(ev)
	return nil
}

func (a *Agent) mcp(ctx context.Context, stream net.Conn, s Settings, req Request) error {
	if a == nil || a.MCP == nil {
		return &Err{Code: CodeFailed, Message: "this computer cannot run MCP tools"}
	}
	server := strings.TrimSpace(req.Server)
	tool := strings.TrimSpace(req.Tool)
	// The app's own task service ("maclaw") has its own switch (the MCP host
	// setting) and local_task drives it on every task. Any other stdio MCP
	// server configured on this computer can run local commands, so it goes
	// through the same consent as files: full access skips the question, ask
	// confirms each server once, denied is already refused in handle.
	if !builtinRelayMCPServer(server) {
		class := "mcp:" + strings.ToLower(server)
		target := server
		if tool != "" {
			target += " · " + tool
		}
		if err := a.approve(ctx, s, CallerOf(req.Caller), resourceFiles, req.BotID, class, Prompt{BotID: req.BotID, BotName: req.BotName, Kind: "mcp", Target: target}); err != nil {
			return err
		}
	}
	text, err := a.MCP(ctx, server, tool, req.Args)
	if err != nil {
		return err
	}
	return WriteLine(stream, Response{OK: true, Text: fitMCPText(text)})
}

// builtinRelayMCPServer names the app's own task service. It is gated by the
// MCP host switch and is not asked about per call.
func builtinRelayMCPServer(server string) bool {
	switch strings.ToLower(strings.TrimSpace(server)) {
	case "maclaw", "maclaw-gui":
		return true
	}
	return false
}

func (a *Agent) summary(s Settings, req Request) *Summary {
	caller := CallerOf(req.Caller)
	out := &Summary{FilesEnabled: s.FilesEnabled, NetworkEnabled: s.NetworkEnabled, MaxTransferMB: s.MaxTransferMB, OS: runtime.GOOS, TunnelIdleMinutes: s.TunnelIdleMinutes, Permission: s.Permission, ACPTargets: []ACPTarget{}}
	out.Caller = string(caller)
	out.FilePermission = string(s.FileAccess(string(caller)))
	out.NetworkPermission = string(s.NetworkAccess(string(caller)))
	// A caller whose file access is turned off gets no folder list: the
	// summary is returned by ping/status even when every file op is refused,
	// and the folders on this computer are not the denied caller's business.
	if s.FilesEnabled && s.FileAccess(string(caller)) != AccessModeDenied {
		for _, r := range s.Roots {
			out.Roots = append(out.Roots, Entry{Name: r.Path, Dir: true, Write: r.Write})
		}
		out.BotFolder = s.BotFolder(req.BotName, req.BotID)
		out.ACPTargets = advertisedACPTargets(s.ACPTargets)
	}
	return out
}

// advertisedACPTargets builds the sanitized target list a bot may see: only
// enabled targets, and only those allowed for cloud bots (the built-in
// maclaw target is allowed by default). Command lines, environment and
// allowed roots never leave the computer.
func advertisedACPTargets(list []ACPTarget) []ACPTarget {
	out := make([]ACPTarget, 0, len(list))
	for _, t := range list {
		id := NormalizeACPTargetID(t.ID)
		if id == "" || !t.Enabled {
			continue
		}
		if id != ACPTargetDefault && !t.AllowCloudBots {
			continue
		}
		name := strings.TrimSpace(t.Name)
		if name == "" {
			name = id
		}
		kind := strings.ToLower(strings.TrimSpace(t.Kind))
		if kind == "" {
			if id == ACPTargetDefault {
				kind = "host"
			} else {
				kind = "stdio"
			}
		}
		out = append(out, ACPTarget{ID: id, Name: name, Kind: kind, Available: t.Available, Detail: t.Detail})
	}
	return out
}

func (a *Agent) list(ctx context.Context, stream net.Conn, s Settings, req Request) error {
	if strings.TrimSpace(req.Path) == "" {
		var entries []Entry
		for _, r := range s.Roots {
			entries = append(entries, Entry{Name: r.Path, Dir: true, Write: r.Write})
		}
		return WriteLine(stream, Response{OK: true, Entries: entries, Summary: a.summary(s, req)})
	}
	d, err := s.CheckPath(req.Path, a.Home, AccessRead)
	if err != nil {
		return err
	}
	info, err := os.Stat(d.Resolved)
	if err != nil {
		return &Err{Code: CodeNotFound, Message: err.Error()}
	}
	if !info.IsDir() {
		return &Err{Code: CodeInvalid, Message: d.Resolved + " is a file, not a folder"}
	}
	if err := a.approve(ctx, s, CallerOf(req.Caller), resourceFiles, req.BotID, d.Class, Prompt{BotID: req.BotID, BotName: req.BotName, Kind: "list", Target: d.Resolved, Outside: d.Outside}); err != nil {
		return err
	}
	items, err := os.ReadDir(d.Resolved)
	if err != nil {
		return &Err{Code: CodeFailed, Message: err.Error()}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].IsDir() != items[j].IsDir() {
			return items[i].IsDir()
		}
		return strings.ToLower(items[i].Name()) < strings.ToLower(items[j].Name())
	})
	resp := Response{OK: true, Path: d.Resolved}
	for _, it := range items {
		if len(resp.Entries) >= MaxListEntries {
			resp.Truncated = true
			break
		}
		e := Entry{Name: it.Name(), Dir: it.IsDir()}
		if fi, err := it.Info(); err == nil {
			if !it.IsDir() {
				e.Size = fi.Size()
			}
			e.ModTime = fi.ModTime().Format(time.RFC3339)
		}
		resp.Entries = append(resp.Entries, e)
	}
	return WriteLine(stream, resp)
}

func (a *Agent) read(ctx context.Context, stream net.Conn, s Settings, req Request) error {
	d, err := s.CheckPath(req.Path, a.Home, AccessRead)
	if err != nil {
		return err
	}
	info, err := os.Stat(d.Resolved)
	if err != nil {
		return &Err{Code: CodeNotFound, Message: err.Error()}
	}
	if !info.Mode().IsRegular() {
		return &Err{Code: CodeInvalid, Message: d.Resolved + " is not a regular file (a folder is listed with action=local_list; send its files one by one or zip it first)"}
	}
	if info.Size() > s.MaxBytes() {
		return &Err{Code: CodeTooLarge, Message: fmt.Sprintf("%s is %s, above the %d MB limit set on this computer", d.Resolved, HumanSize(info.Size()), s.MaxTransferMB)}
	}
	if err := a.approve(ctx, s, CallerOf(req.Caller), resourceFiles, req.BotID, d.Class, Prompt{BotID: req.BotID, BotName: req.BotName, Kind: "read", Target: d.Resolved, Folder: filepath.Dir(d.Resolved), Remote: req.Remote, Outside: d.Outside, Size: info.Size()}); err != nil {
		return err
	}
	if req.Op == OpCheckRead {
		return WriteLine(stream, Response{OK: true, Path: d.Resolved, Name: filepath.Base(d.Resolved), Size: info.Size()})
	}
	f, err := os.Open(d.Resolved)
	if err != nil {
		return &Err{Code: CodeFailed, Message: err.Error()}
	}
	defer f.Close()
	size := info.Size()
	if err := WriteLine(stream, Response{OK: true, Path: d.Resolved, Name: filepath.Base(d.Resolved), Size: size}); err != nil {
		return nil
	}
	ev := TransferEvent{ID: newID(), BotID: req.BotID, BotName: req.BotName, RunID: req.RunID, Direction: "to_cloud", Name: filepath.Base(d.Resolved), LocalPath: d.Resolved, Remote: req.Remote, Size: size, State: "running"}
	a.notify(ev)
	n, cerr := io.Copy(stream, &progressReader{r: io.LimitReader(f, size), ev: &ev, notify: a.notify})
	ev.Done = n
	if cerr != nil || n != size {
		ev.State = "failed"
		ev.Error = fmt.Sprintf("sent %s of %s", HumanSize(n), HumanSize(size))
		if cerr != nil {
			ev.Error += ": " + cerr.Error()
		}
		a.notify(ev)
		return nil // the stream is broken; the other side sees the short count
	}
	ev.State = "done"
	a.notify(ev)
	return nil
}

// readText returns one small UTF-8 text file in the response line. It uses
// the same folder policy and consent as read; larger or binary files use
// the streaming read path instead.
func (a *Agent) readText(ctx context.Context, stream net.Conn, s Settings, req Request) error {
	d, err := s.CheckPath(req.Path, a.Home, AccessRead)
	if err != nil {
		return err
	}
	f, err := os.Open(d.Resolved)
	if err != nil {
		if os.IsNotExist(err) {
			return &Err{Code: CodeNotFound, Message: err.Error()}
		}
		return &Err{Code: CodeFailed, Message: err.Error()}
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return &Err{Code: CodeFailed, Message: err.Error()}
	}
	if !info.Mode().IsRegular() {
		return &Err{Code: CodeInvalid, Message: d.Resolved + " is not a regular file (a folder is listed with action=local_list)"}
	}
	if info.Size() > MaxTextBytes {
		return &Err{Code: CodeTooLarge, Message: fmt.Sprintf("%s is %s, above the %d KB small-text limit; use download for larger files", d.Resolved, HumanSize(info.Size()), MaxTextBytes>>10)}
	}
	if err := a.approve(ctx, s, CallerOf(req.Caller), resourceFiles, req.BotID, d.Class, Prompt{BotID: req.BotID, BotName: req.BotName, Kind: "read", Target: d.Resolved, Folder: filepath.Dir(d.Resolved), Remote: req.Remote, Outside: d.Outside, Size: info.Size()}); err != nil {
		return err
	}
	// Read through a hard cap from the same handle that was stat'ed, so a
	// file that grows after approval cannot be pulled into memory whole.
	raw, err := io.ReadAll(io.LimitReader(f, MaxTextBytes+1))
	if err != nil {
		return &Err{Code: CodeFailed, Message: err.Error()}
	}
	if len(raw) > MaxTextBytes {
		return &Err{Code: CodeTooLarge, Message: fmt.Sprintf("%s grew above the %d KB small-text limit; use download for larger files", d.Resolved, MaxTextBytes>>10)}
	}
	if !utf8.Valid(raw) {
		return &Err{Code: CodeInvalid, Message: d.Resolved + " is not UTF-8 text; use download to copy it as bytes"}
	}
	return WriteLine(stream, Response{OK: true, Path: d.Resolved, Name: filepath.Base(d.Resolved), Size: int64(len(raw)), Text: string(raw)})
}

// writeText saves one small UTF-8 text file under a new name, never
// overwriting an existing file, with the same folder policy and consent as
// write.
func (a *Agent) writeText(ctx context.Context, stream net.Conn, s Settings, req Request) error {
	folder, err := a.writeFolder(s, req)
	if err != nil {
		return err
	}
	d, err := s.CheckPath(folder, a.Home, AccessWrite)
	if err != nil {
		return err
	}
	if info, err := os.Stat(d.Resolved); err != nil || !info.IsDir() {
		return &Err{Code: CodeInvalid, Message: d.Resolved + " is not a folder"}
	}
	name := SafeName(req.Name)
	if name == "" {
		return &Err{Code: CodeInvalid, Message: "the file name is empty or invalid"}
	}
	if len(req.Text) > MaxTextBytes {
		return &Err{Code: CodeTooLarge, Message: fmt.Sprintf("the text is %s, above the %d KB limit; use upload for larger files", HumanSize(int64(len(req.Text))), MaxTextBytes>>10)}
	}
	if err := a.approve(ctx, s, CallerOf(req.Caller), resourceFiles, req.BotID, d.Class, Prompt{BotID: req.BotID, BotName: req.BotName, Kind: "write", Target: filepath.Join(d.Resolved, name), Folder: d.Resolved, Remote: req.Remote, Outside: d.Outside, Size: int64(len(req.Text))}); err != nil {
		return err
	}
	f, full, err := CreateUnique(d.Resolved, name)
	if err != nil {
		return &Err{Code: CodeFailed, Message: err.Error()}
	}
	ev := TransferEvent{ID: newID(), BotID: req.BotID, BotName: req.BotName, RunID: req.RunID, Direction: "to_local", Name: filepath.Base(full), LocalPath: full, Remote: req.Remote, Size: int64(len(req.Text)), State: "running"}
	a.notify(ev)
	n, werr := io.WriteString(f, req.Text)
	if serr := f.Sync(); werr == nil {
		werr = serr
	}
	if clerr := f.Close(); werr == nil {
		werr = clerr
	}
	ev.Done = int64(n)
	if werr != nil || n != len(req.Text) {
		_ = os.Remove(full)
		msg := fmt.Sprintf("wrote %s of %s; the partial file was removed", HumanSize(int64(n)), HumanSize(int64(len(req.Text))))
		if werr != nil {
			msg += ": " + werr.Error()
		}
		ev.State, ev.Error = "failed", msg
		a.notify(ev)
		return &Err{Code: CodeFailed, Message: msg}
	}
	ev.State = "done"
	a.notify(ev)
	return WriteLine(stream, Response{OK: true, Path: full, Name: filepath.Base(full), Size: int64(n)})
}

func (a *Agent) writeFolder(s Settings, req Request) (string, error) {
	folder := strings.TrimSpace(req.Path)
	botFolder := s.BotFolder(req.BotName, req.BotID)
	if folder == "" {
		if botFolder == "" {
			return "", &Err{Code: CodeDenied, Message: "no writable folder is allowed on this computer; add one in MBot管理 → 设置 → 本地访问"}
		}
		folder = botFolder
	}
	folder = ExpandHome(folder, a.Home)
	if botFolder != "" && filepath.IsAbs(folder) && Within(botFolder, filepath.Clean(folder)) {
		// The bot's own folder (and subfolders) are made on first use, but
		// only while the deepest existing ancestor still resolves inside the
		// configured writable root: a symlink or junction under the bot
		// folder must not make MkdirAll create folders outside the root
		// before the path policy ever sees the target.
		if a.mayCreateBotFolder(s, folder) {
			if err := os.MkdirAll(folder, 0o755); err != nil {
				return "", &Err{Code: CodeFailed, Message: err.Error()}
			}
		}
	}
	return folder, nil
}

// mayCreateBotFolder reports whether creating folder (and its missing
// parents) stays inside a configured writable root. A root that does not
// exist yet is safe: nothing under it can be a symlink.
func (a *Agent) mayCreateBotFolder(s Settings, folder string) bool {
	folder = filepath.Clean(folder)
	root := ""
	for _, r := range s.Roots {
		if r.Write && Within(r.Path, folder) && len(r.Path) > len(root) {
			root = r.Path
		}
	}
	if root == "" {
		return false
	}
	if _, err := os.Lstat(root); err != nil {
		return os.IsNotExist(err)
	}
	cur := folder
	for {
		if _, err := os.Lstat(cur); err == nil {
			break
		} else if !os.IsNotExist(err) {
			return false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
	realAnc, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return false
	}
	realRoot := root
	if rr, err := filepath.EvalSymlinks(root); err == nil {
		realRoot = rr
	}
	return Within(realRoot, realAnc)
}

func (a *Agent) write(ctx context.Context, stream net.Conn, s Settings, req Request) error {
	folder, err := a.writeFolder(s, req)
	if err != nil {
		return err
	}
	d, err := s.CheckPath(folder, a.Home, AccessWrite)
	if err != nil {
		return err
	}
	if info, err := os.Stat(d.Resolved); err != nil || !info.IsDir() {
		return &Err{Code: CodeInvalid, Message: d.Resolved + " is not a folder"}
	}
	name := SafeName(req.Name)
	if name == "" {
		return &Err{Code: CodeInvalid, Message: "the file name is empty or invalid"}
	}
	if req.Size < 0 || req.Size > s.MaxBytes() {
		return &Err{Code: CodeTooLarge, Message: fmt.Sprintf("the file is %s, above the %d MB limit set on this computer", HumanSize(req.Size), s.MaxTransferMB)}
	}
	if err := a.approve(ctx, s, CallerOf(req.Caller), resourceFiles, req.BotID, d.Class, Prompt{BotID: req.BotID, BotName: req.BotName, Kind: "write", Target: filepath.Join(d.Resolved, name), Folder: d.Resolved, Remote: req.Remote, Outside: d.Outside, Size: req.Size}); err != nil {
		return err
	}
	if req.Op == OpCheckWrite {
		return WriteLine(stream, Response{OK: true, Path: d.Resolved, Name: name})
	}
	f, full, err := CreateUnique(d.Resolved, name)
	if err != nil {
		return &Err{Code: CodeFailed, Message: err.Error()}
	}
	if err := WriteLine(stream, Response{OK: true, Path: full, Name: filepath.Base(full)}); err != nil {
		f.Close()
		os.Remove(full)
		return nil
	}
	ev := TransferEvent{ID: newID(), BotID: req.BotID, BotName: req.BotName, RunID: req.RunID, Direction: "to_local", Name: filepath.Base(full), LocalPath: full, Remote: req.Remote, Size: req.Size, State: "running"}
	a.notify(ev)
	n, cerr := io.Copy(f, &progressReader{r: io.LimitReader(stream, req.Size), ev: &ev, notify: a.notify})
	if serr := f.Sync(); cerr == nil {
		cerr = serr
	}
	if clerr := f.Close(); cerr == nil {
		cerr = clerr
	}
	ev.Done = n
	if cerr != nil || n != req.Size {
		os.Remove(full)
		msg := fmt.Sprintf("received %s of %s; the partial file was removed", HumanSize(n), HumanSize(req.Size))
		if cerr != nil {
			msg += ": " + cerr.Error()
		}
		ev.State, ev.Error = "failed", msg
		a.notify(ev)
		return &Err{Code: CodeFailed, Message: msg}
	}
	ev.State = "done"
	a.notify(ev)
	return WriteLine(stream, Response{OK: true, Path: full, Name: filepath.Base(full), Size: n})
}

func (a *Agent) dial(ctx context.Context, stream net.Conn, s Settings, req Request) error {
	d, err := s.CheckNet(req.Host, req.Port, a.Lookup)
	if err != nil {
		return err
	}
	target := net.JoinHostPort(req.Host, strconv.Itoa(req.Port))
	if !d.Allowed {
		if err := a.approve(ctx, s, CallerOf(req.Caller), resourceNetwork, req.BotID, d.Class, Prompt{BotID: req.BotID, BotName: req.BotName, Kind: "network", Target: target, Private: d.Private, Local: d.Local}); err != nil {
			return err
		}
	}
	if req.Op == OpCheckDial {
		return WriteLine(stream, Response{OK: true, Addr: d.Addr})
	}
	dial := a.Dial
	if dial == nil {
		dial = func(ctx context.Context, addr string) (net.Conn, error) {
			var dd net.Dialer
			return dd.DialContext(ctx, "tcp", addr)
		}
	}
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	conn, err := dial(dctx, d.Addr)
	cancel()
	if err != nil {
		return &Err{Code: CodeFailed, Message: fmt.Sprintf("this computer could not connect to %s (%s): %v", target, d.Addr, err)}
	}
	defer conn.Close()
	if err := WriteLine(stream, Response{OK: true, Addr: d.Addr}); err != nil {
		return nil
	}
	ev := TransferEvent{ID: newID(), BotID: req.BotID, BotName: req.BotName, RunID: req.RunID, Direction: "tunnel", Target: target, State: "running"}
	a.notify(ev)
	up, down := Pipe(stream, conn)
	ev.Done = up + down
	ev.State = "closed"
	a.notify(ev)
	return nil
}

// reachCheck answers whether this computer can open a TCP connection to a
// target. It is a reachability probe for choosing which computer owns an
// address, not a tunnel: no approval question is asked, but a caller denied
// network access is refused in handle before it gets here. The connection is
// closed immediately after a successful connect.
func (a *Agent) reachCheck(ctx context.Context, stream net.Conn, s Settings, req Request) error {
	d, err := s.CheckNet(req.Host, req.Port, a.Lookup)
	if err != nil {
		return err
	}
	dial := a.Dial
	if dial == nil {
		dial = func(ctx context.Context, addr string) (net.Conn, error) {
			var dd net.Dialer
			return dd.DialContext(ctx, "tcp", addr)
		}
	}
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	conn, err := dial(dctx, d.Addr)
	cancel()
	if err != nil {
		target := net.JoinHostPort(req.Host, strconv.Itoa(req.Port))
		return &Err{Code: CodeFailed, Message: fmt.Sprintf("this computer could not connect to %s (%s): %v", target, d.Addr, err)}
	}
	_ = conn.Close()
	return WriteLine(stream, Response{OK: true, Addr: d.Addr})
}

func (a *Agent) notify(ev TransferEvent) {
	if a.Notify != nil {
		a.Notify(ev)
	}
}

// Pipe copies both ways until either side ends and returns bytes a→b, b→a.
func Pipe(a, b net.Conn) (int64, int64) {
	// The counters are written by the copy goroutines and read here, possibly
	// while the second direction is still draining after the timeout: they
	// are atomics so that read never races with the other copy.
	var ab, ba atomic.Int64
	done := make(chan struct{}, 2)
	go func() {
		n, _ := io.Copy(b, a)
		ab.Store(n)
		closeWrite(b)
		done <- struct{}{}
	}()
	go func() {
		n, _ := io.Copy(a, b)
		ba.Store(n)
		closeWrite(a)
		done <- struct{}{}
	}()
	<-done
	// Give the other direction a moment to drain a half-close, then end both.
	select {
	case <-done:
	case <-time.After(30 * time.Second):
	}
	a.Close()
	b.Close()
	return ab.Load(), ba.Load()
}

func closeWrite(c net.Conn) {
	type halfCloser interface{ CloseWrite() error }
	if hc, ok := c.(halfCloser); ok {
		_ = hc.CloseWrite()
		return
	}
	// A yamux stream half-closes on Close: it sends FIN, reads stay open.
	if s, ok := c.(*yamux.Stream); ok {
		_ = s.Close()
	}
}

type progressReader struct {
	r      io.Reader
	ev     *TransferEvent
	notify func(TransferEvent)
	last   time.Time
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.ev.Done += int64(n)
	if time.Since(p.last) > 400*time.Millisecond {
		p.last = time.Now()
		p.notify(*p.ev)
	}
	return n, err
}

// HumanSize prints bytes as B, KB, MB or GB.
func HumanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.2f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
