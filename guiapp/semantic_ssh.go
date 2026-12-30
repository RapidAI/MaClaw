package guiapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/remote"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
)

const (
	semanticTrustedSSHAdapter        = "semantic_execute_trusted_ssh"
	semanticTrustedSSHImplementation = "trusted-ssh-execute-v1"
	// semanticTrustedSSHConnectImplementation is the session-less variant of the
	// same adapter: the schema admits host/credentials so the model can open a
	// session (or reuse the live one) instead of executing a command.
	semanticTrustedSSHConnectImplementation = "trusted-ssh-connect-v1"
	// semanticTrustedSSHSelectImplementation is the several-session variant.
	// The model names one live session, or passes host to open another.
	// Exec and connect stay one-session catalogs; select is the third mode,
	// never combined with them in one catalog build.
	semanticTrustedSSHSelectImplementation = "trusted-ssh-select-v1"
	// semanticTrustedSSHCommandTimeout is how long one dispatched remote
	// command may run. The shell prompt ends the wait early, so a short
	// command still returns immediately. This is the safety cap: an earlier
	// 30s probe sent Ctrl+C into apt and into a sleep that was only waiting
	// to read a log.
	semanticTrustedSSHCommandTimeout = semanticTrustedShellMaxTimeout
	// trustedSSHReconnectSettle is how long a re-dialed shell gets to draw
	// its login banner before the command baseline is taken, so the banner
	// does not land inside the command output.
	trustedSSHReconnectSettle = 2 * time.Second
)

// semanticSSHPublicationMode is the one catalog mode for this principal.
// A runtime hook forces exec. Otherwise the count of live sessions this
// principal opened decides the mode: zero publishes connect, one publishes
// exec, and any other count publishes select. Select names one of those
// sessions or opens another host. Sessions opened by another principal are
// not part of the count. "none" is not a count: only a nil handler has no mode.
func semanticSSHPublicationMode(bound int, runtimeHook bool) string {
	if runtimeHook {
		return "exec"
	}
	switch {
	case bound <= 0:
		return "connect"
	case bound == 1:
		return "exec"
	default:
		return "select"
	}
}

// semanticSSHCatalogMode is the mode half of semanticSSHCatalogDecision.
func semanticSSHCatalogMode(h *IMMessageHandler, principalID string) string {
	mode, _ := semanticSSHCatalogDecision(h, principalID)
	return mode
}

// semanticSSHCatalogDecision reads this principal's live sessions once.
// A runtime hook forces exec without listing. Otherwise zero publishes
// connect, one publishes exec, and any other count publishes select together
// with those session ids. A test may replace the count; the id list is still
// the real sessions, and a non-select count does not list them. A nil
// handler publishes nothing.
func semanticSSHCatalogDecision(h *IMMessageHandler, principalID string) (string, []string) {
	if h == nil {
		return "none", nil
	}
	if h.semanticTrustedSSH != nil {
		return "exec", nil
	}
	var sessions []*remote.SSHManagedSession
	bound := 0
	if h.sshCatalogBoundCount != nil {
		bound = h.sshCatalogBoundCount(principalID)
	} else {
		sessions = trustedSSHBoundSessions(h, principalID)
		bound = len(sessions)
	}
	mode := semanticSSHPublicationMode(bound, false)
	if mode != "select" {
		return mode, nil
	}
	if sessions == nil {
		sessions = trustedSSHBoundSessions(h, principalID)
	}
	return mode, trustedSSHSessionIDs(sessions)
}

// semanticTrustedSSHAnyPublished reports whether a governed ssh provider is
// in this principal's catalog build. Exactly one of exec, connect, or select
// publishes at a time. A nil handler publishes none.
func semanticTrustedSSHAnyPublished(h *IMMessageHandler, principalID string) bool {
	switch semanticSSHCatalogMode(h, principalID) {
	case "exec", "connect", "select":
		return true
	default:
		return false
	}
}

// sshAvailabilityMode names the published adapter mode for observability.
func sshAvailabilityMode(h *IMMessageHandler, principalID string) string {
	return semanticSSHCatalogMode(h, principalID)
}

// logSSHAvailabilityEvent emits the single observable event for the ssh
// availability stream (improvement plan §B4/§D1). ONE event source: maclaw.log
// counting and trajectory machine-reading both derive from this line and the
// model-visible rescue messages (which carry [ssh-rescue:<layer>] tokens).
// turn_total is the denominator for rescue-rate metrics; rescue is the
// numerator. Coverage notes: (1) turn_total counts MANAGED (semantic) turns
// only; legacy-router ssh turns never produce rescues and are excluded by
// design. (2) Petition/replan child revisions re-run the planner for the SAME
// user turn — sshAvailabilityCountEligible excludes their synthetic turn IDs,
// otherwise the denominator double-counts and dilutes the rescue rate.
func logSSHAvailabilityEvent(event string, fields ...string) {
	parts := append([]string{"event=" + event}, fields...)
	log.Printf("[ssh-availability] %s", strings.Join(parts, " "))
}

// sshAvailabilityCountEligible reports whether a planning call counts toward
// the turn_total denominator. Child-revision turn IDs (petition/replan) name
// planner re-runs of the same user turn, not new turns.
func sshAvailabilityCountEligible(turnID string) bool {
	turnID = strings.TrimSpace(turnID)
	return !strings.HasPrefix(turnID, "petition:") && !strings.HasPrefix(turnID, "replan:")
}

func semanticUnpublishedLegacySSHProvider(registered RegisteredTool) bool {
	for _, provision := range registered.CapabilityProvisions {
		if provision.Capability == tool.CapabilityShellExecuteRemoteHost {
			return true
		}
	}
	return false
}

// semanticTrustedSSHPublished reports the exec mode: a command-only surface
// bound to the one live session this principal owns (or a runtime binding).
func semanticTrustedSSHPublished(h *IMMessageHandler, principalID string) bool {
	return semanticSSHCatalogMode(h, principalID) == "exec"
}

// semanticTrustedSSHConnectPublished reports the connect mode: no runtime
// binding and no live session owned by this principal, so the only useful
// ssh surface is one that can OPEN a session. Another principal's session
// leaves this turn session-less. Without connect, a session-less turn
// (e.g. the user top-up turn "密码是 …" after a classifier degradation) has
// no connect path at all: the managed planner cannot plan an unbound exec
// adapter, leftover drops the builtin ssh tool on degraded classifications,
// and petitions die on the missing provider (production 2026-09-18 08:26).
func semanticTrustedSSHConnectPublished(h *IMMessageHandler, principalID string) bool {
	return semanticSSHCatalogMode(h, principalID) == "connect"
}

// semanticTrustedSSHSelectPublished reports the several-session mode. The
// model must name one live session or pass host to open another. Publishing
// nothing here is what made an already-managed petition report
// "no governed candidate" (production 2026-12-02 05:00,
// request desktop-ai-1796158758813-qerta507).
func semanticTrustedSSHSelectPublished(h *IMMessageHandler, principalID string) bool {
	return semanticSSHCatalogMode(h, principalID) == "select"
}

func trustedSSHBoundSessions(h *IMMessageHandler, principalID string) []*remote.SSHManagedSession {
	if h == nil || h.sshMgr == nil {
		return nil
	}
	return sshSessionsBoundToPrincipal(h.sshMgr.List(), principalID, guiRuntimeSSHSessionAlive)
}

// sshSessionsBoundToPrincipal keeps live sessions opened by principalID.
// Liveness is injected so the ownership rule can be tested without a PTY.
func sshSessionsBoundToPrincipal(sessions []*remote.SSHManagedSession, principalID string, alive func(*remote.SSHManagedSession) bool) []*remote.SSHManagedSession {
	if alive == nil {
		return nil
	}
	var out []*remote.SSHManagedSession
	for _, session := range sessions {
		if session == nil || !remote.SSHSessionOwnerMatches(session.OwnerID, principalID) {
			continue
		}
		if alive(session) {
			out = append(out, session)
		}
	}
	return out
}

func trustedSSHSingleBoundSession(h *IMMessageHandler, principalID string) *remote.SSHManagedSession {
	sessions := trustedSSHBoundSessions(h, principalID)
	if len(sessions) != 1 {
		return nil
	}
	return sessions[0]
}

func semanticTrustedSSHDefinition() map[string]interface{} {
	return map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        semanticTrustedSSHAdapter,
			"description": "Run one command on the host-bound remote session, or copy one remote file or directory onto this computer with remote_path and local_path. remote_path may be absolute or start with ~/. Pass a different host, user, or port to open that endpoint beside the bound session. While one session is open, the same endpoint, or no host, runs on it. When more than one session is open, pass host to choose one. After every session is released, pass host to open one again. session_id is not a field.",
			"parameters":  semanticTrustedSSHInvocationSchema(),
		},
	}
}

func semanticTrustedSSHInvocationSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"command": map[string]interface{}{
				"type": "string",
				"description": fmt.Sprintf(
					"Command to run on the already-connected remote session. The host waits for the shell prompt, then sends Ctrl+C. Default and maximum are %d seconds; the prompt ends the wait early. Pass timeout_seconds only to give the session back sooner. A sleep longer than the wait is interrupted.",
					semanticTrustedSSHTimeoutSeconds(),
				),
			},
			"timeout_seconds": map[string]interface{}{
				"type": "integer",
				"description": fmt.Sprintf(
					"Seconds to wait for the remote shell prompt before the host sends Ctrl+C. Default %d. Maximum %d. Used only with command.",
					semanticTrustedSSHTimeoutSeconds(), semanticTrustedSSHTimeoutSeconds(),
				),
			},
			"remote_path": semanticSSHRemotePathProperty(),
			"local_path":  semanticSSHLocalPathProperty(),
			// The catalog is bound for the whole turn, so a second endpoint and a
			// released session both reuse these fields. The wash keeps them
			// when the call names a different host, user, or port, and when
			// no session remains. While one session is open, the same
			// endpoint is decoration. While several are open, host chooses
			// which one, and a host that matches none opens another.
			"host": map[string]interface{}{
				"type":        "string",
				"description": "Hostname, IP, or OpenSSH alias. A different host opens another session beside the bound one. While one session is open, the same host is ignored and the command runs on that session. When more than one session is open, pass host to choose one. After every session is released, this is the host to open again.",
			},
			"user": map[string]interface{}{
				"type":        "string",
				"description": "SSH login user. With a different host, this is that machine's login. A different user on the same host opens another session. Omit it to stay with the bound session's user, including when host is an OpenSSH config alias that already sets User.",
			},
			"password": map[string]interface{}{
				"type":        "string",
				"description": "SSH password. Used to open an endpoint, and to connect a named session that cannot take a command. Ignored when that session can take the command.",
			},
			"port": map[string]interface{}{
				"type":        "integer",
				"description": "SSH port, default 22. A different port opens another session. Omit it to stay on the bound session's port.",
			},
			"label": map[string]interface{}{
				"type":        "string",
				"description": "Optional label for the saved host entry. Used when host names an endpoint to open.",
			},
		},
		// command and the path pair are alternatives. The wash rejects an
		// empty call and a one-sided path before the grant is spent.
		"additionalProperties": false,
	}
}

func semanticSSHRemotePathProperty() map[string]interface{} {
	return map[string]interface{}{
		"type":        "string",
		"description": "File or directory on the connected remote host, including a host reached through ProxyJump such as gpu84. An absolute path or ~/path (the login home) is copied the way scp would copy it. Pair with local_path. Do not cat, base64, or scp the file through command. source_path is not a field.",
	}
}

func semanticSSHLocalPathProperty() map[string]interface{} {
	return map[string]interface{}{
		"type":        "string",
		"description": "Destination on this computer. An absolute path is used as given. A relative path resolves in the working directory. An existing directory keeps the remote file's name inside it. Pair with remote_path.",
	}
}

// hostBoundSSHDecoration lists legacy full-ssh-tool argument keys that are
// pinned host-side on the semantic surface: dropping them cannot change what
// executes because the session identity is bound by the host, not the model.
var hostBoundSSHDecoration = map[string]bool{
	"action": true, "session_id": true, "host": true, "user": true,
	"port": true, "label": true, "password": true, "key_path": true,
	"auth_method": true, "host_key_fingerprint": true, "capture_host_key": true,
	"force_new": true,
}

func semanticTrustedSSHConnectDefinition() map[string]interface{} {
	return map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        semanticTrustedSSHAdapter,
			"description": "Open or reuse an SSH session. Pass host, or host with remote_path and local_path to copy a file onto this computer in the same call. An OpenSSH alias such as gpu84 keeps its IdentityFile and ProxyJump.",
			"parameters":  semanticTrustedSSHConnectSchema(),
		},
	}
}

// semanticTrustedSSHConnectSchema is the session-less surface: it admits the
// connection fields the exec schema forbids. The catalog renderer rebuilds
// the top-level description from the mode-agnostic capability summary, then
// semanticRemoteHostSchemaCue appends whether host and the credential fields
// in this schema are required. Field descriptions still carry the rest.
//
// command is optional: the catalog is bound for the whole turn, so after a
// mid-turn connect the surface cannot switch to the exec schema — without
// this field the model's natural next call ({command: ...}) is rejected as an
// unknown field and the turn stalls (production 2026-09-18 14:08: connect
// succeeded, the exec-shaped follow-up was refused, and the model told the
// user to run commands in SecureCRT instead).
func semanticTrustedSSHConnectSchema() map[string]interface{} {
	strProp := func(description string) map[string]interface{} {
		return map[string]interface{}{"type": "string", "description": description}
	}
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"host":        strProp("Server hostname, IP, or an OpenSSH config alias such as gpu84. An alias uses ~/.ssh/config, including its IdentityFile and ProxyJump."),
			"user":        strProp("SSH login user. Omit it when host is an OpenSSH config alias that already sets User."),
			"password":    strProp("SSH password (or omit when using key auth configured host-side)."),
			"port":        map[string]interface{}{"type": "integer", "description": "SSH port, default 22."},
			"label":       strProp("Optional label for the saved host entry."),
			"command":     strProp("Optional command to run on the session right after connecting (the session is reused when one is already connected). Do not combine with remote_path or local_path."),
			"remote_path": semanticSSHRemotePathProperty(),
			"local_path":  semanticSSHLocalPathProperty(),
		},
		"required":             []string{"host"},
		"additionalProperties": false,
	}
}

func semanticTrustedSSHSelectDefinition(sessionIDs []string) map[string]interface{} {
	description := "Use one live SSH session this conversation opened, or open another. Pass session_id with command, or session_id with remote_path and local_path. Pass host to open a different machine; command there is optional. Do not pass session_id and host together."
	if len(sessionIDs) > 0 {
		description += " Live session ids: " + strings.Join(sessionIDs, ", ") + "."
	}
	return map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        semanticTrustedSSHAdapter,
			"description": description,
			"parameters":  semanticTrustedSSHSelectSchema(sessionIDs),
		},
	}
}

func semanticTrustedSSHSelectSchema(sessionIDs []string) map[string]interface{} {
	strProp := func(description string) map[string]interface{} {
		return map[string]interface{}{"type": "string", "description": description}
	}
	sessionDesc := "Id of a live session this conversation opened. Pair with command, or with remote_path and local_path. Do not also pass host."
	if len(sessionIDs) > 0 {
		sessionDesc = "One of: " + strings.Join(sessionIDs, ", ") + ". Pair with command, or with remote_path and local_path. Do not also pass host."
	}
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"session_id": strProp(sessionDesc),
			"host":       strProp("Server hostname, IP, or an OpenSSH config alias such as gpu84. Opens another session. Omit session_id when passing host. An alias uses ~/.ssh/config, including its IdentityFile and ProxyJump."),
			"user":       strProp("SSH login user. Omit it when host is an OpenSSH config alias that already sets User."),
			"password":   strProp("SSH password (or omit when using key auth configured host-side). Used only with host."),
			"port":       map[string]interface{}{"type": "integer", "description": "SSH port, default 22. Used only with host."},
			"label":      strProp("Optional label for the saved host entry. Used only with host."),
			"command":    strProp("Command to run on the named session, or on the session just opened when host is set. Do not combine with remote_path or local_path."),
			"timeout_seconds": map[string]interface{}{
				"type": "integer",
				"description": fmt.Sprintf(
					"Seconds to wait for the remote shell prompt before the host sends Ctrl+C. Default %d. Maximum %d. Used only with command.",
					semanticTrustedSSHTimeoutSeconds(), semanticTrustedSSHTimeoutSeconds(),
				),
			},
			"remote_path": semanticSSHRemotePathProperty(),
			"local_path":  semanticSSHLocalPathProperty(),
		},
		"additionalProperties": false,
	}
}

func trustedSSHSessionIDs(sessions []*remote.SSHManagedSession) []string {
	ids := make([]string, 0, len(sessions))
	for _, session := range sessions {
		if session == nil {
			continue
		}
		if id := strings.TrimSpace(session.ID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// semanticSSHSchemaMode reports which wash the rendered schema needs.
// Select admits both session_id and host. Connect requires host. An optional
// host on the exec schema is not a connect publication. The wash strips it
// when it names the bound endpoint, and keeps it for a different endpoint
// or after that session is gone. A nil schema stays exec so the wash strips
// session steering.
func semanticSSHSchemaMode(schema map[string]interface{}) string {
	props, _ := schema["properties"].(map[string]interface{})
	if props == nil {
		return "exec"
	}
	_, host := props["host"]
	_, session := props["session_id"]
	switch {
	case host && session:
		return "select"
	case host && semanticSSHSchemaRequires(schema, "host"):
		return "connect"
	default:
		return "exec"
	}
}

// semanticSSHExecFollowUpMode chooses the exec wash for a catalog that is
// still the one-session schema. exec strips host and runs on that session.
// exec_released keeps host, user, password, and port: no record remains,
// the call names an endpoint that is not open, or the only match cannot
// take a command. exec_matched keeps host and the password so the executor
// can find one session the catalog still calls open. The command runs
// there without dialing only when that transport has answered. A cached
// open verdict is not that answer, and the password stays for sshConnect.
// Two open sessions are not a released binding: a call with no host is
// refused, and that refusal does not say the binding was released. A
// runtime hook has no endpoint to compare, and a nil manager keeps the
// conservative strip.
func semanticSSHExecFollowUpMode(c *sharedAgentLoopCallbacks, argsJSON string) (string, error) {
	if c == nil || c.handler == nil || c.handler.semanticTrustedSSH != nil || c.handler.sshMgr == nil {
		return "exec", nil
	}
	sessions := trustedSSHOwnedSessionRecords(c.handler, c.trustedSSHPrincipal())
	if len(sessions) == 0 {
		return "exec_released", nil
	}
	if len(sessions) == 1 {
		if semanticSSHCallNamesAnotherEndpoint(argsJSON, sessions[0].HostConfig()) {
			return "exec_released", nil
		}
		return "exec", nil
	}
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &parsed) != nil || parsed == nil {
		return "exec", nil
	}
	if strings.TrimSpace(sshStringArg(parsed, "host")) == "" {
		return "", semanticSSHExecHostRequired("several remote sessions are open. Pass host to choose one. session_id is not a field on this turn.")
	}
	session, n := semanticSSHMatchOwnedSessions(sessions, parsed)
	switch n {
	case 0:
		return "exec_released", nil
	case 1:
		// A dead record cannot take the command. Leaving the call as a
		// connect keeps the password, so sshConnect can reconnect that
		// record or retire it and dial. A record the catalog still calls
		// open keeps host too, and also keeps the password: the executor
		// drops it only after the transport answers.
		if !guiRuntimeSSHSessionAlive(session) {
			return "exec_released", nil
		}
		return "exec_matched", nil
	default:
		return "", semanticSSHExecHostRequired("several open sessions match this host. Pass user or port to choose one.")
	}
}

func semanticSSHExecHostRequired(detail string) error {
	return &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_ssh_exec_host_required: " + detail + " The call was refused before execution, so the tool remains available."}
}

// trustedSSHOwnedSessionRecords is every session this principal opened,
// including a dead PTY. A dead record is still that endpoint. One session
// re-dials it through the bound executor. Several sessions leave a dead
// unique match as a connect, so the call's password is what reconnects or
// replaces it. Catalog liveness is a separate filter.
func trustedSSHOwnedSessionRecords(h *IMMessageHandler, principalID string) []*remote.SSHManagedSession {
	if h == nil || h.sshMgr == nil {
		return nil
	}
	return sshSessionsBoundToPrincipal(h.sshMgr.List(), principalID, func(*remote.SSHManagedSession) bool { return true })
}

// semanticSSHMatchOwnedSessions counts distinct endpoints this call names.
// Omitted user and port inherit each session, so a bare host matches every
// login on that host and the caller must see a count above one. One
// distinct endpoint returns the session to run: a live PTY wins over a dead
// record of the same endpoint. An empty host matches nothing.
func semanticSSHMatchOwnedSessions(sessions []*remote.SSHManagedSession, parsed map[string]interface{}) (*remote.SSHManagedSession, int) {
	if len(sessions) == 0 || parsed == nil {
		return nil, 0
	}
	host := strings.TrimSpace(sshStringArg(parsed, "host"))
	if host == "" {
		return nil, 0
	}
	user := strings.TrimSpace(sshStringArg(parsed, "user"))
	port := 0
	if _, ok := parsed["port"]; ok {
		if asked := sshToolPort(parsed); asked > 0 {
			port = asked
		}
	}
	matched := make(map[string]*remote.SSHManagedSession, len(sessions))
	for _, session := range sessions {
		if session == nil {
			continue
		}
		cfg := session.HostConfig()
		asked := cfg
		asked.Host = host
		if user != "" {
			asked.User = user
		}
		if port > 0 {
			asked.Port = port
		}
		if asked.SSHHostID() != cfg.SSHHostID() {
			continue
		}
		id := cfg.SSHHostID()
		matched[id] = preferHeldSSHSession(matched[id], session)
	}
	if len(matched) == 1 {
		for _, session := range matched {
			return session, 1
		}
	}
	return nil, len(matched)
}

// preferHeldSSHSession keeps the PTY a command can use. A live session wins
// over a dead record of the same endpoint. Otherwise an open status, then
// the newer update, then the smaller id.
func preferHeldSSHSession(current, next *remote.SSHManagedSession) *remote.SSHManagedSession {
	if current == nil {
		return next
	}
	if next == nil {
		return current
	}
	if guiRuntimeSSHSessionAlive(next) != guiRuntimeSSHSessionAlive(current) {
		if guiRuntimeSSHSessionAlive(next) {
			return next
		}
		return current
	}
	currentSummary := current.GetSummary()
	nextSummary := next.GetSummary()
	currentOpen := remote.SessionStatus(currentSummary.Status).IsOpen()
	nextOpen := remote.SessionStatus(nextSummary.Status).IsOpen()
	if nextOpen != currentOpen {
		if nextOpen {
			return next
		}
		return current
	}
	if nextSummary.UpdatedAt != currentSummary.UpdatedAt {
		if nextSummary.UpdatedAt > currentSummary.UpdatedAt {
			return next
		}
		return current
	}
	if next.ID < current.ID {
		return next
	}
	return current
}

// semanticSSHCallHasRemoteWork reports a command or a download. A host with
// neither is a connect, and a single path is not a download.
func semanticSSHCallHasRemoteWork(args map[string]interface{}) bool {
	if args == nil {
		return false
	}
	if strings.TrimSpace(sshStringArg(args, "command")) != "" {
		return true
	}
	return strings.TrimSpace(sshStringArg(args, "remote_path")) != "" &&
		strings.TrimSpace(sshStringArg(args, "local_path")) != ""
}

const (
	// semanticSSHMatchedRun executes on the session. The transport has
	// answered and the call is a command or a download.
	semanticSSHMatchedRun = "run"
	// semanticSSHMatchedBound is a host-only call whose transport has
	// answered. The refusal keeps the grant and does not call sshConnect.
	// A second keepalive is not cached, and a failed one retires the
	// session that just answered. Select names the session id. Exec and
	// connect name the host, because session_id is not a field there.
	semanticSSHMatchedBound = "bound"
	// semanticSSHMatchedConnect opens through sshConnect. The transport has
	// not answered, so this call's password reconnects or replaces it.
	semanticSSHMatchedConnect = "connect"
)

// semanticSSHSessionWritable is the transport answer used to choose among
// those actions. A test can replace it. Production reads the keepalive.
var semanticSSHSessionWritable = trustedSSHSessionWritable

// semanticSSHMatchedSessionAction separates a catalog-open session from one
// that can take a command. A cached open verdict is not that answer.
func semanticSSHMatchedSessionAction(writable, work bool) string {
	if !writable {
		return semanticSSHMatchedConnect
	}
	if work {
		return semanticSSHMatchedRun
	}
	return semanticSSHMatchedBound
}

// semanticSSHKnownSessionCanRun is the in-place exec gate. The transport
// has to have answered a keepalive, and the call has to be a command or a
// download. guiRuntimeSSHSessionAlive is the catalog read: an unanswered
// probe still counts as open, and that is not permission to drop the
// password and reconnect with the stored secret.
func semanticSSHKnownSessionCanRun(session *remote.SSHManagedSession, args map[string]interface{}) bool {
	return semanticSSHMatchedSessionAction(semanticSSHSessionWritable(session), semanticSSHCallHasRemoteWork(args)) == semanticSSHMatchedRun
}

// semanticSSHHostOnlyRefusal is the refusal for a host-only call whose
// transport has already answered. Nil means the session has no id to name
// on the select schema, so the caller may still connect. Every other
// answer keeps the grant. Select names that session id and tells the model
// to omit host on that call. A different host, user, or port still opens
// another session. Exec and connect name host, user, and port in prose:
// a bare command is refused while several sessions are open, and a JSON
// template would be copied with its placeholder command. The stored
// password is not part of the sentence. The one-session wash keeps its
// own sentence, which does tell the model to send the command alone.
func semanticSSHHostOnlyRefusal(implementationID string, session *remote.SSHManagedSession) error {
	if session == nil {
		return nil
	}
	if strings.TrimSpace(implementationID) == semanticTrustedSSHSelectImplementation {
		id := strings.TrimSpace(session.ID)
		if id == "" {
			return nil
		}
		quoted := strconv.Quote(id)
		return fmt.Errorf("trusted_ssh_session_already_bound: that endpoint already has session_id %s. Pass session_id %s with command, or with remote_path and local_path, and omit host on that call. A different host, user, or port opens another session. The call was refused before execution, so the tool remains available.", quoted, quoted)
	}
	host, user, port := semanticSSHBoundEndpoint(session)
	return fmt.Errorf("trusted_ssh_session_already_bound: that endpoint already has a session. Pass host %s, user %s, and port %d again, together with command, or together with remote_path and local_path. Do not send command alone. session_id is not a field on this turn. The call was refused before execution, so the tool remains available.", strconv.Quote(host), strconv.Quote(user), port)
}

func semanticSSHBoundEndpoint(session *remote.SSHManagedSession) (string, string, int) {
	port := 22
	if session == nil {
		return "", "", port
	}
	cfg := session.HostConfig()
	if cfg.Port > 0 {
		port = cfg.Port
	}
	return cfg.Host, cfg.User, port
}

// semanticSSHInPlaceLostBeforeWrite reports that the command was never
// written. The stored reconnect failed, and this call's password is still
// the one that can replace it. A disconnect after the write is unknown and
// must not dial again.
func semanticSSHInPlaceLostBeforeWrite(result string) bool {
	if !strings.Contains(result, "trusted_ssh_session_disconnected") {
		return false
	}
	return tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: result})
}

// semanticSSHFillMatchedEndpoint copies the user and port the matcher
// inherited. sshConnect reads them from the arguments, so an omitted user
// would be refused and an omitted port would dial 22. The stored password
// stays on the session: ReconnectByID uses it, and a new dial uses only the
// password on this call.
func semanticSSHFillMatchedEndpoint(session *remote.SSHManagedSession, args map[string]interface{}) map[string]interface{} {
	if session == nil || args == nil {
		return args
	}
	cfg := session.HostConfig()
	out := make(map[string]interface{}, len(args)+2)
	for key, value := range args {
		out[key] = value
	}
	if strings.TrimSpace(sshStringArg(out, "user")) == "" && strings.TrimSpace(cfg.User) != "" {
		out["user"] = cfg.User
	}
	if sshToolPort(out) <= 0 && cfg.Port > 0 {
		out["port"] = cfg.Port
	}
	return out
}

// semanticSSHDropCrossHostLabel removes a label that names some other
// session. SelectReusableSSHSession treats that label as the same session
// across host ids, so a repeated label would run the new host's command on
// the old session. A label that no open session uses stays, and it names
// the session about to be opened.
func semanticSSHDropCrossHostLabel(c *sharedAgentLoopCallbacks, argsJSON string) string {
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &parsed) != nil || parsed == nil {
		return argsJSON
	}
	if !semanticSSHOmitCrossHostLabel(c, parsed) {
		return argsJSON
	}
	body, err := json.Marshal(parsed)
	if err != nil {
		return argsJSON
	}
	return string(body)
}

// semanticSSHOmitCrossHostLabel removes a label that names some other
// session. The exec wash drops it before a new host is admitted. Select and
// connect never take that wash, and their dial is sshConnect, whose
// admission matches a configured label across host ids. The same drop has
// to run on that dial or the new host's command lands on the old session.
func semanticSSHOmitCrossHostLabel(c *sharedAgentLoopCallbacks, args map[string]interface{}) bool {
	if c == nil || c.handler == nil || c.handler.sshMgr == nil || args == nil {
		return false
	}
	label := strings.TrimSpace(sshStringArg(args, "label"))
	if label == "" {
		return false
	}
	asked := semanticSSHAskedIdentity(args)
	for _, session := range trustedSSHOwnedSessionRecords(c.handler, c.trustedSSHPrincipal()) {
		if semanticSSHLabelCrossMatches(session, label, asked) {
			delete(args, "label")
			return true
		}
	}
	return false
}

func semanticSSHAskedIdentity(parsed map[string]interface{}) string {
	cfg := remote.SSHHostConfig{
		Host: strings.TrimSpace(sshStringArg(parsed, "host")),
		User: strings.TrimSpace(sshStringArg(parsed, "user")),
	}
	if port := sshToolPort(parsed); port > 0 {
		cfg.Port = port
	}
	return cfg.SSHHostID()
}

func semanticSSHLabelCrossMatches(session *remote.SSHManagedSession, label, askedHostID string) bool {
	label = strings.TrimSpace(label)
	if session == nil || label == "" {
		return false
	}
	summary := session.GetSummary()
	configured := strings.TrimSpace(summary.HostLabel)
	if configured == "" || configured == strings.TrimSpace(summary.HostID) {
		return false
	}
	if configured != label {
		return false
	}
	return session.HostConfig().SSHHostID() != strings.TrimSpace(askedHostID)
}

// semanticSSHCallNamesAnotherEndpoint compares the call with the bound
// endpoint. User and port count only when the call sets them; an omitted
// user or port stays with the bound session. Identity is SSHHostID, so a
// bracketed IP and port 0 are the same endpoint as the session.
func semanticSSHCallNamesAnotherEndpoint(argsJSON string, bound remote.SSHHostConfig) bool {
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &parsed) != nil || parsed == nil {
		return false
	}
	host := strings.TrimSpace(sshStringArg(parsed, "host"))
	if host == "" {
		return false
	}
	asked := bound
	asked.Host = host
	if user := strings.TrimSpace(sshStringArg(parsed, "user")); user != "" {
		asked.User = user
	}
	if _, ok := parsed["port"]; ok {
		if port := sshToolPort(parsed); port > 0 {
			asked.Port = port
		}
	}
	return asked.SSHHostID() != bound.SSHHostID()
}

func semanticSSHSchemaRequires(schema map[string]interface{}, name string) bool {
	switch required := schema["required"].(type) {
	case []string:
		for _, item := range required {
			if item == name {
				return true
			}
		}
	case []interface{}:
		for _, item := range required {
			if text, ok := item.(string); ok && text == name {
				return true
			}
		}
	}
	return false
}

// semanticSSHSchemaIsConnectMode reports whether the rendered schema requires
// host. Optional host on the exec schema is not connect mode. The wash
// strips that host when it names the bound endpoint, and keeps it when it
// names a different one.
func semanticSSHSchemaIsConnectMode(schema map[string]interface{}) bool {
	return semanticSSHSchemaMode(schema) == "connect"
}

// semanticTrustedSSHConnectArgsAllowed is the second-layer argument check for
// the connect surface, mirroring semanticTrustedSSHArgsAllowed on the exec
// side. Canonicalization has already enforced the closed schema.
func semanticTrustedSSHConnectArgsAllowed(args map[string]interface{}) (map[string]interface{}, error) {
	host, _ := args["host"].(string)
	if strings.TrimSpace(host) == "" {
		return nil, fmt.Errorf("trusted_ssh_connect_host_required")
	}
	if user, _ := args["user"].(string); strings.TrimSpace(user) == "" {
		delete(args, "user")
	}
	if err := semanticSSHDownloadShapeError(args, true); err != nil {
		return nil, err
	}
	return args, nil
}

// semanticSSHInvocationArgs washes model-supplied ssh arguments before
// canonical schema validation, the same boundary role as
// semanticShellInvocationArgs. It runs against BOTH published modes; the
// caller passes the mode (derived from the rendered schema via
// semanticSSHSchemaIsConnectMode). The conversation history still shows the
// legacy ssh tool's action/session_id/host/password shapes, so the model
// repeats them (production 2026-09-18 "查看磁盘使用情况" turn: session_id and
// connect-shaped retries rejected, several iterations burned before a bare
// {command} call succeeded).
//
// Washing rules, all pre-execution so the one-shot grant stays live:
//   - exec mode (bound session): exec-shaped calls drop host-bound
//     decoration (session_id/host/user/port/label/password/key material/action).
//     A connect-shaped call with no command is rejected: the session is
//     already bound, and mapping it to a no-op command would fake a connection.
//     exec_released is the same schema after that session is gone, when
//     the call names an endpoint none of the open sessions already has, or
//     when the only match cannot take a command. A call that passes host
//     keeps the connect fields and opens that host; any other call still
//     strips them. exec_matched is several open sessions and a host that
//     names exactly one session the catalog still calls open: host, user,
//     port, and password stay, including a call that has no command yet.
//     Execute runs a command when the transport has answered. A host-only
//     call is refused after that answer and does not connect again. Select
//     names the session id. Exec and connect name the host in prose. Any
//     other match connects with this call's password. Label and session
//     steering are dropped. A label that belongs to a different session
//     is dropped before this wash, on the open-beside path.
//   - connect mode (session-less, host/user/password schema): only pure
//     legacy decoration washes away (action, session_id — the action IS
//     connect on this surface and session_id cannot steer the host-bound
//     dial). host/user/password/port/label stay untouched; missing or
//     unknown fields fail closed in canonicalization so nothing the model
//     asked for is silently dropped.
//   - exec mode folds the local-shell aliases "timeout" and a decimal-string
//     timeout_seconds into timeout_seconds before validation. wait_seconds
//     and any other key that would change execution without a schema field
//     still pass through untouched so canonicalization rejects them.
//   - a file copy is remote_path plus local_path. Legacy names such as
//     source_path fold onto those fields. A one-sided path or a mix with
//     command is refused before execution so the same ssh tool stays listed.
//
// semanticSSHInvocationArgsMode washes one ssh call for the schema that was
// actually published. Exec and connect keep their existing washes. Select
// keeps session_id and host, and refuses a call that names both or neither.
// exec_matched keeps the endpoint and the password. It does not decide
// whether that session can take a command; the catalog verdict is not a
// keepalive answer.
func semanticSSHInvocationArgsMode(argsJSON, mode string) (string, error) {
	// Every mode can carry the password, and the model wrote it into the
	// arguments: register the value before the mode branches, so a path
	// that forgets it cannot leave the password in clear in the trajectory.
	rememberSSHCredentialArgs(argsJSON)
	switch mode {
	case "select":
		return semanticSSHSelectInvocationArgs(argsJSON)
	case "connect":
		return semanticSSHInvocationArgs(argsJSON, true, false)
	case "exec_released":
		return semanticSSHInvocationArgs(argsJSON, false, true)
	case "exec_matched":
		return semanticSSHMatchedEndpointArgs(argsJSON)
	default:
		return semanticSSHInvocationArgs(argsJSON, false, false)
	}
}

// rememberSSHCredentialArgs registers the credential the model put into the
// call arguments. The registration happens before the mode branches: a mode
// that keeps the password and a mode that drops it both carry it in the
// arguments the model wrote, and both reach the trajectory.
func rememberSSHCredentialArgs(argsJSON string) {
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &parsed) != nil || parsed == nil {
		return
	}
	if password, ok := parsed["password"].(string); ok {
		rememberCredentialSecret(password)
	}
}

// semanticSSHMatchedEndpointArgs keeps host, user, port, and password for a
// call that names one session among several. A call with no command stays
// too: the catalog can still call the session open when its transport has
// not answered, and rejecting it here would drop the password. Execute
// refuses a host-only call after a keepalive answer. It does not open the
// session again to learn an id it already holds. Label would attach the
// call to a different session.
func semanticSSHMatchedEndpointArgs(argsJSON string) (string, error) {
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &parsed) != nil || parsed == nil {
		return argsJSON, nil
	}
	changed, err := foldSemanticSSHPathAliases(parsed)
	if err != nil {
		return "", err
	}
	action, _ := parsed["action"].(string)
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "upload":
		return "", &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_ssh_upload_unavailable: this ssh tool copies from the remote host onto this computer with remote_path and local_path, or runs command. It does not upload. The call was refused before execution, so the tool remains available."}
	}
	if _, ok := parsed["timeout_seconds"]; !ok {
		if alias, ok := parsed["timeout"]; ok {
			delete(parsed, "timeout")
			parsed["timeout_seconds"] = alias
			changed = true
		}
	}
	if raw, ok := parsed["timeout_seconds"]; ok {
		if text, isString := raw.(string); isString {
			if seconds, convErr := strconv.Atoi(strings.TrimSpace(text)); convErr == nil {
				parsed["timeout_seconds"] = seconds
				changed = true
			}
		}
	}
	keep := map[string]bool{
		"command": true, "timeout_seconds": true, "remote_path": true, "local_path": true,
		"host": true, "user": true, "port": true, "password": true,
	}
	for key := range parsed {
		if keep[key] {
			continue
		}
		if hostBoundSSHDecoration[key] {
			delete(parsed, key)
			changed = true
		}
	}
	if err := semanticSSHDownloadShapeError(parsed, true); err != nil {
		return "", err
	}
	normalized, err := normalizeSemanticSSHDownloadPaths(parsed)
	if err != nil {
		return "", err
	}
	changed = changed || normalized
	if !changed {
		return argsJSON, nil
	}
	body, err := json.Marshal(parsed)
	if err != nil {
		return argsJSON, nil
	}
	return string(body), nil
}

func semanticSSHSelectInvocationArgs(argsJSON string) (string, error) {
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &parsed) != nil || parsed == nil {
		return argsJSON, nil
	}
	changed, err := foldSemanticSSHPathAliases(parsed)
	if err != nil {
		return "", err
	}
	action, _ := parsed["action"].(string)
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "upload":
		return "", &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_ssh_upload_unavailable: this ssh tool copies from the remote host onto this computer with remote_path and local_path, or runs command. It does not upload. The call was refused before execution, so the tool remains available."}
	}
	if _, ok := parsed["action"]; ok {
		delete(parsed, "action")
		changed = true
	}
	if _, ok := parsed["timeout_seconds"]; !ok {
		if alias, ok := parsed["timeout"]; ok {
			delete(parsed, "timeout")
			parsed["timeout_seconds"] = alias
			changed = true
		}
	}
	if raw, ok := parsed["timeout_seconds"]; ok {
		if text, isString := raw.(string); isString {
			if seconds, convErr := strconv.Atoi(strings.TrimSpace(text)); convErr == nil {
				parsed["timeout_seconds"] = seconds
				changed = true
			}
		}
	}
	if err := semanticSSHSelectShapeError(parsed); err != nil {
		return "", err
	}
	// A named session is already open. user, password, port, and the other
	// connect decorations cannot steer it, and semanticTrustedSSHArgsAllowed
	// rejects them after the schema has already accepted them. Drop them
	// here, while the grant is still unspent. A host call keeps them: that
	// path opens a session.
	if strings.TrimSpace(sshStringArg(parsed, "session_id")) != "" {
		if semanticSSHDropBoundDecoration(parsed) {
			changed = true
		}
	}
	normalized, err := normalizeSemanticSSHDownloadPaths(parsed)
	if err != nil {
		return "", err
	}
	changed = changed || normalized
	if !changed {
		return argsJSON, nil
	}
	body, err := json.Marshal(parsed)
	if err != nil {
		return argsJSON, nil
	}
	return string(body), nil
}

// semanticSSHDropBoundDecoration removes connect-only keys from a call that
// already named a live session. session_id itself stays.
func semanticSSHDropBoundDecoration(parsed map[string]interface{}) bool {
	changed := false
	for key := range hostBoundSSHDecoration {
		if key == "session_id" {
			continue
		}
		if _, ok := parsed[key]; ok {
			delete(parsed, key)
			changed = true
		}
	}
	return changed
}

func semanticSSHSelectShapeError(parsed map[string]interface{}) error {
	sessionID := strings.TrimSpace(sshStringArg(parsed, "session_id"))
	host := strings.TrimSpace(sshStringArg(parsed, "host"))
	if sessionID != "" && host != "" {
		return &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_ssh_select_conflict: pass session_id to run a command on a live session, or host to open another session, not both. The call was refused before execution, so the tool remains available."}
	}
	if sessionID == "" && host == "" {
		return &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_ssh_select_target_required: pass session_id of a live session with command, or host to open another session. The call was refused before execution, so the tool remains available."}
	}
	if sessionID != "" {
		command := strings.TrimSpace(sshStringArg(parsed, "command"))
		remote := strings.TrimSpace(sshStringArg(parsed, "remote_path"))
		local := strings.TrimSpace(sshStringArg(parsed, "local_path"))
		if command == "" && remote == "" && local == "" {
			return &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_ssh_call_shape: pass command to run a shell command on session_id, or remote_path and local_path to copy a file onto this computer. The call was refused before execution, so the tool remains available."}
		}
	}
	return semanticSSHDownloadShapeError(parsed, host != "")
}

func semanticSSHInvocationArgs(argsJSON string, connectMode, released bool) (string, error) {
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &parsed) != nil || parsed == nil {
		return argsJSON, nil
	}
	// The password the model supplied is a credential: remember its value
	// so it can be masked wherever it appears (the request text, the
	// transcript, the trajectory) instead of only in the arguments.
	if password, ok := parsed["password"].(string); ok {
		rememberCredentialSecret(password)
	}
	changed, err := foldSemanticSSHPathAliases(parsed)
	if err != nil {
		return "", err
	}
	action, _ := parsed["action"].(string)
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "upload":
		return "", &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_ssh_upload_unavailable: this ssh tool copies from the remote host onto this computer with remote_path and local_path, or runs command. It does not upload. The call was refused before execution, so the tool remains available."}
	}
	if connectMode {
		for _, key := range []string{"action", "session_id"} {
			if _, ok := parsed[key]; ok {
				delete(parsed, key)
				changed = true
			}
		}
		if err := semanticSSHDownloadShapeError(parsed, true); err != nil {
			return "", err
		}
	} else {
		command := strings.TrimSpace(sshStringArg(parsed, "command"))
		remote := strings.TrimSpace(sshStringArg(parsed, "remote_path"))
		local := strings.TrimSpace(sshStringArg(parsed, "local_path"))
		// released means these host fields are a connect, not decoration.
		// The bound session is gone, or this call names a different endpoint
		// and the first session stays up. The exec schema already lists host,
		// because this turn cannot publish a new catalog.
		releasedConnect := released && strings.TrimSpace(sshStringArg(parsed, "host")) != ""
		if !releasedConnect && command == "" && remote == "" && local == "" {
			switch strings.ToLower(strings.TrimSpace(action)) {
			case "connect", "login", "open":
				if released {
					return "", &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_ssh_connect_host_required: the bound session was released. Pass host to open it again. The call was refused before execution, so the tool remains available."}
				}
				return "", &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_ssh_session_already_bound: a remote session is already bound host-side for this turn; do not connect or reconnect. Call ssh with {\"command\": \"...\"} to run a command, or {\"remote_path\": \"...\", \"local_path\": \"...\"} to copy a file onto this computer."}
			}
		}
		// Same correctable shapes as the local shell: "timeout" and "60" must not
		// burn the grant. A real timeout_seconds wins over the alias.
		if _, ok := parsed["timeout_seconds"]; !ok {
			if alias, ok := parsed["timeout"]; ok {
				delete(parsed, "timeout")
				parsed["timeout_seconds"] = alias
				changed = true
			}
		}
		if raw, ok := parsed["timeout_seconds"]; ok {
			if text, isString := raw.(string); isString {
				if seconds, convErr := strconv.Atoi(strings.TrimSpace(text)); convErr == nil {
					parsed["timeout_seconds"] = seconds
					changed = true
				}
			}
		}
		if releasedConnect {
			for _, key := range []string{"action", "session_id", "force_new", "key_path", "auth_method", "host_key_fingerprint", "capture_host_key"} {
				if _, ok := parsed[key]; ok {
					delete(parsed, key)
					changed = true
				}
			}
		} else {
			for key := range parsed {
				if key == "command" || key == "timeout_seconds" || key == "remote_path" || key == "local_path" {
					continue
				}
				if hostBoundSSHDecoration[key] {
					delete(parsed, key)
					changed = true
				}
			}
		}
		if err := semanticSSHDownloadShapeError(parsed, releasedConnect); err != nil {
			return "", err
		}
	}
	normalized, err := normalizeSemanticSSHDownloadPaths(parsed)
	if err != nil {
		return "", err
	}
	changed = changed || normalized
	if !changed {
		return argsJSON, nil
	}
	// Execution-affecting or unknown keys (if any) stay in the washed map so
	// canonicalization rejects them: silently dropping them would run something
	// different from what the model asked for.
	body, err := json.Marshal(parsed)
	if err != nil {
		return argsJSON, nil
	}
	return string(body), nil
}

func foldSemanticSSHPathAliases(parsed map[string]interface{}) (bool, error) {
	changed := false
	for _, alias := range []string{"source_path", "src_path", "remote_file", "from_path"} {
		folded, err := foldSemanticSSHPathAlias(parsed, alias, "remote_path")
		if err != nil {
			return false, err
		}
		changed = changed || folded
	}
	for _, alias := range []string{"local_file", "dest_path", "destination_path", "save_path", "output_path", "target_path"} {
		folded, err := foldSemanticSSHPathAlias(parsed, alias, "local_path")
		if err != nil {
			return false, err
		}
		changed = changed || folded
	}
	return changed, nil
}

func foldSemanticSSHPathAlias(parsed map[string]interface{}, alias, canonical string) (bool, error) {
	raw, ok := parsed[alias]
	if !ok {
		return false, nil
	}
	aliasText, isString := raw.(string)
	if !isString {
		return false, nil
	}
	if existing, exists := parsed[canonical]; exists {
		existingText, _ := existing.(string)
		if strings.TrimSpace(existingText) != strings.TrimSpace(aliasText) {
			return false, &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_ssh_download_paths_required: " + alias + " and " + canonical + " disagree. Pass remote_path and local_path. The call was refused before execution, so the tool remains available."}
		}
		delete(parsed, alias)
		return true, nil
	}
	parsed[canonical] = strings.TrimSpace(aliasText)
	delete(parsed, alias)
	return true, nil
}

func semanticSSHDownloadShapeError(parsed map[string]interface{}, connectMode bool) error {
	command := strings.TrimSpace(sshStringArg(parsed, "command"))
	remote := strings.TrimSpace(sshStringArg(parsed, "remote_path"))
	local := strings.TrimSpace(sshStringArg(parsed, "local_path"))
	_, hasRemote := parsed["remote_path"]
	_, hasLocal := parsed["local_path"]
	if command != "" && (hasRemote || hasLocal) {
		return &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_ssh_conflicting_fields: pass either command, or remote_path together with local_path. The call was refused before execution, so the tool remains available."}
	}
	if hasRemote != hasLocal || (hasRemote && (remote == "" || local == "")) {
		return &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_ssh_download_paths_required: copy a file with both remote_path (on the server) and local_path (on this computer). source_path is not a field. The call was refused before execution, so the tool remains available."}
	}
	if !connectMode && command == "" && remote == "" && local == "" {
		return &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_ssh_call_shape: pass command to run a shell command, or remote_path and local_path to copy a file onto this computer. session_id is not a field. The call was refused before execution, so the tool remains available."}
	}
	return nil
}

// normalizeSemanticSSHDownloadPaths cleans a copy's paths before the grant is
// spent. filepath.Clean would drop a trailing separator, which is the signal
// that a not-yet-created local path is a directory, so local_path is only
// trimmed and checked here.
func normalizeSemanticSSHDownloadPaths(parsed map[string]interface{}) (bool, error) {
	changed := false
	if _, ok := parsed["remote_path"]; ok {
		raw := sshStringArg(parsed, "remote_path")
		cleaned, err := semanticSSHRemotePath(raw)
		if err != nil {
			if errors.Is(err, errSemanticSSHRemoteHomeUser) {
				return false, &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_ssh_remote_path_required: ~otheruser is not expanded. Pass ~, ~/path, or an absolute remote path. The call was refused before execution, so the tool remains available."}
			}
			return false, &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_ssh_remote_path_required: pass one remote file or directory path, with no line breaks. The call was refused before execution, so the tool remains available."}
		}
		if cleaned != raw {
			parsed["remote_path"] = cleaned
			changed = true
		}
	}
	if _, ok := parsed["local_path"]; ok {
		raw := sshStringArg(parsed, "local_path")
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00") {
			return false, &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_ssh_local_path_required: pass one local destination path, with no line breaks. The call was refused before execution, so the tool remains available."}
		}
		if trimmed != raw {
			parsed["local_path"] = trimmed
			changed = true
		}
	}
	return changed, nil
}

func semanticTrustedSSHArgsAllowed(args map[string]interface{}) (command string, timeout time.Duration, remotePath, localPath string, err error) {
	timeout = semanticTrustedSSHCommandTimeout
	hasCommand := false
	hasRemote := false
	hasLocal := false
	for key, raw := range args {
		switch key {
		case "command":
			value, ok := raw.(string)
			if !ok {
				return "", 0, "", "", fmt.Errorf("trusted_ssh_arguments_rejected")
			}
			command, hasCommand = value, true
		case "timeout_seconds":
			seconds, ok := semanticIntArg(raw)
			if !ok || seconds < 1 {
				return "", 0, "", "", fmt.Errorf("trusted_ssh_arguments_rejected")
			}
			timeout = time.Duration(seconds) * time.Second
			if timeout > semanticTrustedShellMaxTimeout {
				timeout = semanticTrustedShellMaxTimeout
			}
		case "remote_path":
			value, ok := raw.(string)
			if !ok {
				return "", 0, "", "", fmt.Errorf("trusted_ssh_arguments_rejected")
			}
			remotePath, hasRemote = value, true
		case "local_path":
			value, ok := raw.(string)
			if !ok {
				return "", 0, "", "", fmt.Errorf("trusted_ssh_arguments_rejected")
			}
			localPath, hasLocal = value, true
		default:
			return "", 0, "", "", fmt.Errorf("trusted_ssh_arguments_rejected")
		}
	}
	command = strings.TrimSpace(command)
	remotePath = strings.TrimSpace(remotePath)
	localPath = strings.TrimSpace(localPath)
	if (hasCommand && command != "") && (hasRemote || hasLocal) {
		return "", 0, "", "", fmt.Errorf("trusted_ssh_conflicting_fields")
	}
	if hasRemote || hasLocal {
		if !hasRemote || remotePath == "" || !hasLocal || localPath == "" {
			return "", 0, "", "", fmt.Errorf("trusted_ssh_download_paths_required")
		}
		return "", timeout, remotePath, localPath, nil
	}
	if !hasCommand || command == "" {
		return "", 0, "", "", fmt.Errorf("trusted_ssh_command_required")
	}
	return command, timeout, "", "", nil
}

// recordedSSHRefusalAfterEffect keeps the refusal text and drops the
// unexecuted marker. The caller has already produced an effect, so the
// admission must be completed as a failure rather than retracted.
func recordedSSHRefusalAfterEffect(result string) string {
	text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(result), "[system rejected]"))
	text = strings.TrimSpace(strings.TrimPrefix(text, "arguments_rejected:"))
	if text == "" {
		text = "trusted_ssh_download_rejected"
	}
	return "[system rejected] " + text
}

func semanticPrefixedRejection(err error) string {
	if err == nil {
		return "[system rejected]"
	}
	msg := strings.TrimSpace(err.Error())
	if strings.HasPrefix(msg, "[system rejected]") || strings.HasPrefix(msg, "[system unknown]") {
		return msg
	}
	return "[system rejected] " + msg
}

// semanticSSHCommandTimeout is the wait for one command. An absent
// timeout_seconds keeps the safety cap. A shorter value gives the session
// back sooner. A value past the cap clamps to the cap. A present value that
// is not a positive whole number is rejected before a dial.
func semanticSSHCommandTimeout(args map[string]interface{}) (time.Duration, error) {
	raw, ok := args["timeout_seconds"]
	if !ok || raw == nil {
		return semanticTrustedSSHCommandTimeout, nil
	}
	seconds, ok := semanticIntArg(raw)
	if !ok || seconds < 1 {
		return 0, fmt.Errorf("trusted_ssh_arguments_rejected")
	}
	timeout := time.Duration(seconds) * time.Second
	if timeout > semanticTrustedShellMaxTimeout {
		timeout = semanticTrustedShellMaxTimeout
	}
	return timeout, nil
}

func semanticTrustedSSHTimeoutSeconds() int {
	seconds := int(semanticTrustedSSHCommandTimeout / time.Second)
	if seconds < 1 {
		return 1
	}
	return seconds
}

// semanticSSHAuthRejected reports that the remote host refused the
// credentials.
//
// This is not a tool problem: the governed surface is there, the session is
// there, and the password is wrong. Reading it as "the tool is unavailable"
// sends the operator (and the model) looking in the wrong place.
func semanticSSHAuthRejected(err error) bool {
	if err == nil {
		return false
	}
	return semanticSSHAuthRejectedText(err.Error())
}

// semanticSSHAuthRejectedText reports whether a text — an error or a
// connect result — describes a credential refusal. The marker set mirrors
// sshtool.classifySSHError, the dial-side classifier: a handshake
// failure and a bare permission-denied are authentication refusals in
// x/crypto/ssh, and a reconnect error reaches this check through
// trustedSSHCommandResult too.
func semanticSSHAuthRejectedText(message string) bool {
	lower := strings.ToLower(message)
	for _, marker := range []string{
		"no supported methods remain",
		"unable to authenticate",
		"authentication failed",
		"auth failed",
		"handshake failed",
		"permission denied",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// semanticSSHConnectDialFailure classifies a connect result that left no
// session. An argument problem (a missing user) never reached the wire:
// completing the rejection would consume the grant, so a corrected host
// or password could not connect. An authentication refusal did reach the
// wire and was executed: reporting it as unexecuted invites the model to
// re-issue the same credential, which fails the same way and can trip
// server-side throttling. Classify it as the exec path does.
func semanticSSHConnectDialFailure(result string) string {
	if semanticSSHAuthRejectedText(result) {
		return semanticPrefixedRejection(fmt.Errorf("trusted_ssh_auth_failed")) + remoteSSHAuthHint()
	}
	return semanticUnexecutedRejection(fmt.Errorf("%s", strings.TrimSpace(result)))
}

// remoteSSHAuthHint tells the operator what to check when the remote host
// refused the credentials.
func remoteSSHAuthHint() string {
	return "\n[system] 远端拒绝了凭据（认证失败）。这不是能力缺失：请核对用户名与口令，或改用密钥认证（key_path）。出口 IP 被封禁表现为连接超时或被拒，不是这一条。"
}

// remoteSSHTimeoutHint tells the model why the host interrupted the command.
// A wait below the safety cap can be raised. The cap itself cannot.
func remoteSSHTimeoutHint(waited time.Duration) string {
	if waited <= 0 {
		waited = semanticTrustedSSHCommandTimeout
	}
	waitedSeconds := int(waited / time.Second)
	maxSeconds := semanticTrustedSSHTimeoutSeconds()
	if waited >= semanticTrustedShellMaxTimeout {
		return fmt.Sprintf("\n[system] Host waited %d seconds for the shell prompt, then sent Ctrl+C. That is the safety cap. Start a longer job in the background and poll it with a short command; do not sleep inside the remote command.", waitedSeconds)
	}
	return fmt.Sprintf("\n[system] Host waited %d seconds for the shell prompt, then sent Ctrl+C. Pass a larger timeout_seconds (maximum %d) to wait longer. sleep longer than that wait is interrupted the same way.", waitedSeconds, maxSeconds)
}

func (h *IMMessageHandler) executeTrustedSSH(principalID, command string, timeout time.Duration) (string, error) {
	if h == nil {
		return "", effectNotStarted(fmt.Errorf("trusted_ssh_session_unavailable"))
	}
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return "", effectNotStarted(fmt.Errorf("trusted_ssh_principal_required"))
	}
	if h.semanticTrustedSSH != nil {
		return h.semanticTrustedSSH(principalID, command)
	}
	// A raw ssh/scp line is a policy denial. It stays a recorded rejection so
	// the same bypass is not offered again as a fresh call.
	if rejection, rejected := tool.RejectRawSSHCommand(command); rejected {
		return "", fmt.Errorf("%s", rejection)
	}
	session := trustedSSHSingleBoundSession(h, principalID)
	if session == nil {
		// A session this principal opened that has since died is still its
		// only binding: re-dialing it is how a dropped session recovers.
		session = trustedSSHRecoverableBoundSession(h, principalID)
	}
	if session == nil {
		return "", effectNotStarted(fmt.Errorf("trusted_ssh_session_unavailable"))
	}
	return executeTrustedBoundSSH(h.sshMgr, session, command, timeout)
}

// trustedSSHSessionByID resolves one session this principal opened.
// A missing id and another principal's session are the same unavailable
// result, so a guessed id does not confirm that the session exists.
func (h *IMMessageHandler) trustedSSHSessionByID(principalID, sessionID string) (*remote.SSHManagedSession, error) {
	if h == nil || h.sshMgr == nil {
		return nil, effectNotStarted(fmt.Errorf("trusted_ssh_session_unavailable"))
	}
	session, ok := h.sshMgr.Get(sessionID)
	return trustedSSHOwnedSession(session, ok, principalID, sessionID)
}

func trustedSSHOwnedSession(session *remote.SSHManagedSession, ok bool, principalID, sessionID string) (*remote.SSHManagedSession, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || !ok || session == nil || strings.TrimSpace(session.ID) != sessionID {
		return nil, effectNotStarted(fmt.Errorf("trusted_ssh_session_unavailable"))
	}
	if !remote.SSHSessionOwnerMatches(session.OwnerID, principalID) {
		return nil, effectNotStarted(fmt.Errorf("trusted_ssh_session_unavailable"))
	}
	return session, nil
}

// executeTrustedSSHChecked runs one check on sessionID when select mode
// named it. An empty id keeps the single-session executor.
func (h *IMMessageHandler) executeTrustedSSHChecked(principalID, sessionID, command string, timeout time.Duration) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return h.executeTrustedSSH(principalID, command, timeout)
	}
	session, err := h.trustedSSHSessionByID(principalID, sessionID)
	if err != nil {
		return "", err
	}
	return h.executeTrustedSSHOnSession(principalID, session, command, timeout)
}

func (h *IMMessageHandler) executeTrustedSSHOnSession(principalID string, session *remote.SSHManagedSession, command string, timeout time.Duration) (string, error) {
	if h != nil && h.semanticTrustedSSH != nil {
		return h.semanticTrustedSSH(principalID, command)
	}
	if rejection, rejected := tool.RejectRawSSHCommand(command); rejected {
		return "", fmt.Errorf("%s", rejection)
	}
	if h == nil || session == nil || !remote.SSHSessionOwnerMatches(session.OwnerID, principalID) {
		return "", effectNotStarted(fmt.Errorf("trusted_ssh_session_unavailable"))
	}
	return executeTrustedBoundSSH(h.sshMgr, session, command, timeout)
}

// trustedSSHRecoverableBoundSession is the single session this principal
// opened when no live bound session exists. A dead PTY is still the
// principal's binding; the exec path re-dials it instead of refusing.
func trustedSSHRecoverableBoundSession(h *IMMessageHandler, principalID string) *remote.SSHManagedSession {
	if h == nil || h.sshMgr == nil {
		return nil
	}
	sessions := sshSessionsBoundToPrincipal(h.sshMgr.List(), principalID, func(*remote.SSHManagedSession) bool { return true })
	if len(sessions) != 1 || guiRuntimeSSHSessionAlive(sessions[0]) {
		return nil
	}
	return sessions[0]
}

// trustedSSHSessionWritable positively confirms the bound session can take a
// command right now: locally open and its transport answers a keepalive
// inside the probe window. guiRuntimeSSHSessionAlive is optimistic — an
// unanswered in-flight probe still counts as bound — but a caller about to
// commit a command to the connection needs a yes, not the absence of a no.
func trustedSSHSessionWritable(session *remote.SSHManagedSession) bool {
	if !sshSessionLocallyOpen(session) {
		return false
	}
	h := session.PTY()
	return h != nil && h.TransportLive()
}

func executeTrustedBoundSSH(mgr *remote.SSHSessionManager, session *remote.SSHManagedSession, command string, timeout time.Duration) (string, error) {
	if mgr == nil || session == nil {
		return "", effectNotStarted(fmt.Errorf("trusted_ssh_session_unavailable"))
	}
	if timeout <= 0 {
		timeout = semanticTrustedSSHCommandTimeout
	}
	// The command has not been written, so a dead session is re-dialed
	// instead of refused. A dropped transport would otherwise stall the
	// turn on a rejection the exec surface cannot repair.
	if !trustedSSHSessionWritable(session) {
		recErr := mgr.ReconnectByID(session.ID)
		if recErr != nil {
			return "", effectNotStarted(fmt.Errorf("trusted_ssh_session_disconnected: %v", recErr))
		}
		if !trustedSSHSessionWritable(session) {
			return "", effectNotStarted(fmt.Errorf("trusted_ssh_session_disconnected"))
		}
		time.Sleep(trustedSSHReconnectSettle)
	}
	handleBefore := session.PTY()
	before := session.LineCount()
	_, err := mgr.WriteInputChecked(session.ID, command)
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "disconnect") || strings.Contains(msg, "not found") || strings.Contains(msg, "no handle") || strings.Contains(err.Error(), "重连") {
			return "", fmt.Errorf("trusted_ssh_session_disconnected")
		}
		return "", err
	}
	// Any reconnect — WriteInputChecked's own or a concurrent one — swaps
	// the PTY and clears the preview buffer, so a different handle means the
	// absolute line numbers restarted. The old baseline would then hide the
	// reply; baseline 0 keeps the banner rather than losing output.
	if session.PTY() != handleBefore {
		before = 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	lines, status := mgr.WaitForOutputContext(ctx, session.ID, before, timeout)
	output, err := trustedSSHWaitResult(lines, status, ctx.Err(), command)
	if err != nil {
		if strings.Contains(err.Error(), "outcome_unobserved") {
			return "", trustedSSHUnobservedError(mgr, session, lines)
		}
		return "", err
	}
	// The PTY echoes the command before its output. A long echo sits in front
	// of uptime/disk/memory and is what the preview keeps when the capture
	// exceeds the terminal budget.
	return stripLeadingCommandEcho(output, command), nil
}

// trustedSSHUnobservedError reports a command whose wait ended without an
// observable outcome, and tries to leave a usable shell behind. The tail
// captured before the loss is evidence for the next call, not a result.
func trustedSSHUnobservedError(mgr *remote.SSHSessionManager, session *remote.SSHManagedSession, lines []string) error {
	if mgr != nil && session != nil {
		mgr.RecordExecFailure(session.ID)
	}
	var b strings.Builder
	b.WriteString("trusted_ssh_outcome_unobserved")
	if tail := trustedSSHPreDisconnectTail(lines); tail != "" {
		b.WriteString("\n--- 断线前观察到的输出（不完整，不代表命令成功或失败）---\n")
		b.WriteString(tail)
	}
	if recoverTrustedSSHSession(mgr, session) {
		b.WriteString("\n[system] 远端会话已自动重连。上一条命令结果未定（可能已执行、部分执行或被中断）；本轮请勿再发新的 ssh 命令，也不要重试刚才那条命令，请先向用户汇报断线前已观察到的输出，待下一轮再以只读命令核对远端状态后继续。")
	} else {
		// The binding cannot be repaired; drop it so the next call plans a
		// fresh connect instead of blocking again on the same dead session.
		if mgr != nil && session != nil {
			mgr.RemoveSession(session.ID)
		}
		b.WriteString("\n[system] 远端会话自动重连失败，会话已释放。请用 ssh 传入 host 重新连接后再试。")
	}
	return errors.New(b.String())
}

// trustedSSHPreDisconnectTail keeps the last lines observed before the
// session was lost, bounded so the evidence cannot crowd out the error.
func trustedSSHPreDisconnectTail(lines []string) string {
	const maxLines = 40
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	text := compactSSHPtyOutput(strings.Join(lines, "\n"))
	const maxBytes = 4000
	if len(text) > maxBytes {
		text = text[len(text)-maxBytes:]
		// The byte cut may land inside a multi-byte rune; drop leading
		// continuation bytes so the tail stays valid UTF-8.
		for len(text) > 0 {
			r, size := utf8.DecodeRuneInString(text)
			if r != utf8.RuneError || size > 1 {
				break
			}
			text = text[size:]
		}
	}
	return strings.TrimSpace(text)
}

// recoverTrustedSSHSession restores a session whose last command ended
// unobserved. A dead PTY is re-dialed outright. A live PTY whose shell
// ignored Ctrl+C is closed first — a plain reconnect keeps a live shell —
// so the channel drop HUPs the wedged command and the reconnect opens a
// fresh shell on the pooled connection. When the transport cannot answer,
// the signal itself would only park behind the stuck request: the client
// is closed first so every queued write, including the close, returns.
func recoverTrustedSSHSession(mgr *remote.SSHSessionManager, session *remote.SSHManagedSession) bool {
	if mgr == nil || session == nil {
		return false
	}
	if sshSessionLocallyOpen(session) {
		if handle := session.PTY(); handle != nil {
			if handle.TransportLive() {
				// Kill the captured wedged handle, not whatever the session
				// points at now — a concurrent reconnect may have swapped it.
				_ = handle.Kill()
			} else if !handle.ClientTransportLive() {
				// A dead channel must not condemn a healthy pooled
				// connection; the client dies only when the transport
				// itself cannot answer. Closing it first unblocks every
				// queued write, including the close below.
				if client := handle.SSHClient(); client != nil {
					_ = client.Close()
				}
			}
			_ = handle.Close()
		}
	}
	if err := mgr.ReconnectByID(session.ID); err != nil {
		return false
	}
	return trustedSSHSessionWritable(session)
}

// trustedSSHWaitResult classifies a finished wait. A deadline alone is not a
// failure: the command may have printed its prompt as the context expired.
// Only an explicit timeout notice means the wait gave up. A still-busy shell
// stays unobserved so another command is not written into it.
func trustedSSHWaitResult(lines []string, status remote.SessionStatus, waitErr error, command string) (string, error) {
	// The wait evidence is read by the shared rule (corelib/remote): the
	// desktop host and the headless host run the same wait implementation,
	// so the same physical event must classify the same way on both. This
	// function only maps that classification onto the desktop host's own
	// error codes.
	outcome, output := remote.ClassifySSHWaitOutcome(lines, status, waitErr)
	switch outcome {
	case remote.SSHOutcomeUnobserved:
		// The command was already written when the session ended, so whether
		// it ran is no longer observable. A deadline with empty output must
		// not win: that would look like a settled timeout and the next
		// command would be sent to a session that is gone.
		return "", fmt.Errorf("trusted_ssh_outcome_unobserved")
	case remote.SSHOutcomeInterrupted:
		// The host sent Ctrl+C and the shell prompt came back: the command
		// was stopped, so the outcome is settled (a failed one).
		if output == "" {
			return "", fmt.Errorf("trusted_ssh_timeout")
		}
		output = stripLeadingCommandEcho(compactSSHPtyOutput(output), command)
		if output == "" {
			return "", fmt.Errorf("trusted_ssh_timeout")
		}
		return "", fmt.Errorf("trusted_ssh_timeout: %s", output)
	case remote.SSHOutcomeSettled:
		if output == "" {
			return "", fmt.Errorf("trusted_ssh_empty")
		}
		// PTY capture pads each line out to the terminal width and leaves
		// bracketed paste / title sequences in the text. That padding, not
		// the metrics, is what pushed a status command over the preview
		// budget.
		output = compactSSHPtyOutput(output)
		if output == "" {
			return "", fmt.Errorf("trusted_ssh_empty")
		}
		return output, nil
	default:
		// An outcome this host does not know must not read as a success:
		// the command may still be running on the remote host.
		return "", fmt.Errorf("trusted_ssh_outcome_unobserved")
	}
}

// stripLeadingCommandEcho removes the PTY echo of command from the front of
// output. Wrapped echoes span lines at the terminal width. A line that mixes
// the tail of the echo with real output is left in place.
func stripLeadingCommandEcho(output, command string) string {
	return remote.StripLeadingCommandEcho(output, command)
}

// compactSSHPtyOutput strips terminal controls and trailing padding from one
// captured command. Internal spacing is kept so df/free columns stay readable.
func compactSSHPtyOutput(s string) string {
	return remote.CompactPtyOutput(s)
}

// semanticSSHLegacyReuseHint is the legacy connect recipe. That tool can
// close a session and force a new one. Governed ssh has neither field, so
// the sentence is removed before the model sees the result.
const semanticSSHLegacyReuseHint = "\n\n如该会话 exec 持续无响应：ssh(action=close, session_id=该会话) 后重新 connect，或 connect 传 force_new=true 强制新建"

// semanticSSHGovernedConnectResult is the connect banner shown by governed
// ssh. Recent output stays. The legacy close recipe does not.
func semanticSSHGovernedConnectResult(result string) string {
	return strings.Replace(result, semanticSSHLegacyReuseHint, "", 1)
}

// sshConnectResultForFollowUpCommand drops the login preview that sshConnect
// appends. A command issued in the same turn already returns its own output.
// The fresh-dial MOTD, the reused-session tail, and the auto-reconnect
// preview only compete with that output. On a refusal or an unobserved
// command the session header sits at the end with no command marker, so a
// leftover preview occupies the tail and can hide the session id.
func sshConnectResultForFollowUpCommand(result string) string {
	result = semanticSSHGovernedConnectResult(result)
	for _, marker := range []string{"\n\n--- 初始输出 ---\n", "\n\n--- 重连后输出 ---\n", "\n\n最近输出: "} {
		if i := strings.Index(result, marker); i >= 0 {
			result = result[:i]
		}
	}
	return result
}

// semanticSSHConnectDownloadResult puts the follow-up text first. The
// outcome classifier reads only the first line, and a connect banner would
// hide a refusal or an unobserved command. A copy receipt keeps its own
// first line; that line is the receipt, not a system outcome. The session
// header stays after the text, without the login preview.
func semanticSSHConnectDownloadResult(connectResult, downloadResult string) string {
	header := sshConnectResultForFollowUpCommand(connectResult)
	downloadResult = strings.TrimSpace(downloadResult)
	if downloadResult == "" {
		return header
	}
	if header == "" {
		return downloadResult
	}
	return downloadResult + "\n\n" + header
}

// semanticSSHConnectCommandFollowUp places an already-classified command
// result beside the connect banner. The caller passes trustedSSHCommandResult,
// or a watch body that already went through it. A refusal or an unobserved
// result leads, so the banner cannot record the dial as success and list
// another command. A normal result keeps the banner first and drops the
// login preview.
func semanticSSHConnectCommandFollowUp(connectResult, commandResult string) string {
	commandResult = strings.TrimSpace(commandResult)
	if semanticSelectionFailed(commandResult) || semanticSelectionOutcomeUnknown(commandResult) {
		return semanticSSHConnectDownloadResult(connectResult, commandResult)
	}
	header := sshConnectResultForFollowUpCommand(connectResult)
	if commandResult == "" {
		return header
	}
	marked := toolresult.CommandOutputMarker + "\n" + commandResult
	if header == "" {
		return marked
	}
	return header + "\n\n" + marked
}

// trustedSSHCommandResult is the model-facing text for one SSH command.
// A command that was never written stays retractable. A timeout is a settled
// failure. A lost session stays unknown.
func trustedSSHCommandResult(text string, err error, timeout time.Duration) string {
	if err != nil {
		var idle semanticEffectNotStarted
		if errors.As(err, &idle) {
			return semanticUnexecutedRejection(err)
		}
		// The unknown reading comes first: an error that says the session
		// went away may still be running on the remote host, and no other
		// reading may narrow that into a settled failure.
		if strings.Contains(err.Error(), "unavailable") || strings.Contains(err.Error(), "disconnect") || strings.Contains(err.Error(), "outcome_unobserved") {
			return "[system unknown] " + err.Error()
		}
		if strings.Contains(err.Error(), "trusted_ssh_timeout") {
			return semanticPrefixedRejection(err) + remoteSSHTimeoutHint(timeout)
		}
		if semanticSSHAuthRejected(err) {
			return semanticPrefixedRejection(fmt.Errorf("trusted_ssh_auth_failed")) + remoteSSHAuthHint()
		}
		return semanticPrefixedRejection(err)
	}
	out, projErr := semanticTrustedSSHResultProjection(text)
	if projErr != nil {
		return "[system unknown] " + projErr.Error()
	}
	return out
}

func semanticTrustedSSHResultProjection(text string) (string, error) {
	if strings.Contains(text, "[voice_base64") || strings.Contains(text, "[file_base64") {
		return "", fmt.Errorf("trusted_ssh_delivery_token")
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "reconnecting") || strings.Contains(lower, "auto-retry") {
		return "", fmt.Errorf("trusted_ssh_reconnect_forbidden")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("trusted_ssh_empty")
	}
	return text, nil
}

// sshSessionIDFromConnectResult reads the session id sshConnect prints.
func sshSessionIDFromConnectResult(result string) string {
	for _, line := range strings.Split(result, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "会话 ID:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "会话 ID:"))
		}
	}
	return ""
}

// errSemanticSSHRemoteHomeUser is "~otheruser". SFTP and this tool expand only
// the login home ("~" and "~/"). The wash rejects the other form before the
// grant is spent.
var errSemanticSSHRemoteHomeUser = errors.New("trusted_ssh_remote_home_user")

func semanticSSHRemotePath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\r\n\x00") {
		return "", fmt.Errorf("trusted_ssh_remote_path_required")
	}
	slash := filepath.ToSlash(raw)
	if slash == "~" || strings.HasPrefix(slash, "~/") {
		cleaned := cleanHomeRelativeRemotePath(slash)
		if cleaned == "" {
			return "", fmt.Errorf("trusted_ssh_remote_path_required")
		}
		return cleaned, nil
	}
	if strings.HasPrefix(slash, "~") {
		return "", errSemanticSSHRemoteHomeUser
	}
	cleaned := path.Clean(slash)
	// "/" is the remote filesystem, not one document or one output directory.
	if cleaned == "." || cleaned == "" || cleaned == "/" {
		return "", fmt.Errorf("trusted_ssh_remote_path_required")
	}
	return cleaned, nil
}

// cleanHomeRelativeRemotePath keeps the leading "~/" so a later ".." is
// resolved against the login home. path.Clean("~/../x") would drop the tilde
// and leave a path relative to the SFTP working directory.
func cleanHomeRelativeRemotePath(slash string) string {
	if slash == "~" || slash == "~/" {
		return "~"
	}
	// "~//foo" leaves a leading slash on the remainder. Cleaning that as a
	// rooted path would resolve ".." against "/" instead of the login home.
	rest := path.Clean(strings.TrimLeft(strings.TrimPrefix(slash, "~/"), "/"))
	if rest == "." || rest == "" {
		return "~"
	}
	return "~/" + rest
}

// resolveTrustedSSHLocalPath accepts an absolute destination, or a relative
// path under the caller's working directory. The copy is the user's own
// computer, so an absolute path is not confined to the project workspace.
// A trailing separator is restored after Clean: Clean would otherwise turn a
// new directory path into a file path before the destination join.
func (h *IMMessageHandler) resolveTrustedSSHLocalPath(userID, localPath string) (string, error) {
	localPath = strings.TrimSpace(localPath)
	if localPath == "" || strings.ContainsAny(localPath, "\r\n\x00") {
		return "", fmt.Errorf("trusted_ssh_local_path_required")
	}
	dirIntent := strings.HasSuffix(localPath, "/") || strings.HasSuffix(localPath, `\`)
	var resolved string
	if filepath.IsAbs(localPath) {
		resolved = filepath.Clean(localPath)
	} else {
		base := ""
		if h != nil {
			base = strings.TrimSpace(h.effectiveWorkingDirForUser(userID))
		}
		if base == "" {
			return "", fmt.Errorf("trusted_ssh_local_path_required: pass an absolute local_path")
		}
		resolved = filepath.Clean(filepath.Join(base, localPath))
	}
	if dirIntent && !strings.HasSuffix(resolved, string(os.PathSeparator)) {
		resolved += string(os.PathSeparator)
	}
	return resolved, nil
}

// semanticSSHLocalDestination matches scp: an existing directory, or a path
// that ends in a separator, receives the remote base name.
func semanticSSHLocalDestination(remotePath, localPath string) string {
	// A previous attempt created this directory and stopped before the copy
	// finished. Keep writing into it. The mark is filed under the cleaned
	// path, so the retry has to use that same path. Another remote path still
	// lands inside.
	markLocal := filepath.Clean(strings.TrimRight(localPath, `/\`))
	if remote.SameIncompleteDownload(markLocal, remotePath) {
		return markLocal
	}
	slashEnded := strings.HasSuffix(localPath, "/") || strings.HasSuffix(localPath, `\`)
	info, err := os.Stat(localPath)
	if slashEnded || (err == nil && info.IsDir()) {
		base := path.Base(path.Clean(filepath.ToSlash(remotePath)))
		// "~" is the login home. Its real directory name is not known until
		// the session expands it, so do not create a local file named "~".
		if base == "." || base == "/" || base == "" || base == "~" {
			return localPath
		}
		return filepath.Join(strings.TrimRight(localPath, `/\`), base)
	}
	return localPath
}

func (h *IMMessageHandler) downloadTrustedSSH(sessionID, remotePath, localPath string) string {
	if h == nil {
		return "下载失败: trusted_ssh_session_unavailable"
	}
	mgr := h.ensureSSHManager()
	resolved, finalLocal, result, err := mgr.SFTPDownloadForSession(sessionID, localPath, remotePath, semanticSSHLocalDestination)
	if resolved != "" {
		remotePath = resolved
	}
	if finalLocal != "" {
		localPath = finalLocal
	}
	if err != nil || result == nil {
		reason := "trusted_ssh_session_unavailable"
		if err != nil {
			reason = err.Error()
		}
		return fmt.Sprintf("下载失败: %s\nremote_path=%s\nlocal_path=%s", reason, remotePath, localPath)
	}
	return semanticSSHDownloadReceiptTransfer(remotePath, localPath, result)
}

const (
	semanticSSHHashMaxBytes int64 = 512 << 20
	semanticSSHHashMaxFiles       = 32
)

func semanticSSHDownloadReceipt(remotePath, localPath, transfer string) string {
	return semanticSSHDownloadReceiptBytes(remotePath, localPath, transfer, -1)
}

// semanticSSHDownloadReceiptBytes reports a finished copy. transferred < 0
// skips the size check (callers that only have the human-readable summary).
// The first line stays a fixed marker so a path cannot change the outcome.
func semanticSSHDownloadReceiptBytes(remotePath, localPath, transfer string, transferred int64) string {
	info, err := os.Stat(strings.TrimRight(localPath, `/\`))
	if err != nil {
		if transferred >= 0 {
			return semanticSSHDownloadFailure(fmt.Sprintf("local path is missing after the copy: %s", err.Error()), remotePath, localPath)
		}
		return semanticSSHDownloadHeader(remotePath, localPath, transfer)
	}
	if info.Mode().IsRegular() {
		if transferred >= 0 && info.Size() != transferred {
			return semanticSSHDownloadFailure(fmt.Sprintf("transferred %d bytes but local file is %d bytes", transferred, info.Size()), remotePath, localPath)
		}
		var b strings.Builder
		b.WriteString(semanticSSHDownloadHeader(remotePath, localPath, transfer))
		if info.Size() > semanticSSHHashMaxBytes {
			fmt.Fprintf(&b, "\nlocal_bytes=%d sha256=omitted exceeds %d bytes", info.Size(), semanticSSHHashMaxBytes)
			return b.String()
		}
		sum, hashErr := semanticSSHFileSHA256(localPath)
		if hashErr != nil {
			fmt.Fprintf(&b, "\nlocal_bytes=%d sha256=omitted %s", info.Size(), hashErr.Error())
			return b.String()
		}
		fmt.Fprintf(&b, "\nlocal_bytes=%d sha256=%s", info.Size(), sum)
		return b.String()
	}
	return semanticSSHDownloadHeader(remotePath, localPath, transfer)
}

// semanticSSHDownloadReceiptTransfer checks the files this transfer wrote.
// Summing the destination directory treats files that were already there as
// part of the copy and reports a finished download as failed.
func semanticSSHDownloadReceiptTransfer(remotePath, localPath string, result *remote.SFTPTransferResult) string {
	if result == nil {
		return semanticSSHDownloadFailure("empty transfer", remotePath, localPath)
	}
	extra, err := semanticSSHVerifyWritten(localPath, result.Written, result.Bytes)
	if err != nil {
		return semanticSSHDownloadFailure(err.Error(), remotePath, localPath)
	}
	return semanticSSHDownloadHeader(remotePath, localPath, result.String()) + extra
}

func semanticSSHVerifyWritten(localPath string, written []remote.SFTPWrittenFile, transferred int64) (string, error) {
	var total int64
	var extra strings.Builder
	var hashed int
	var omitted int
	for _, file := range written {
		info, err := os.Stat(file.Path)
		if err != nil {
			return "", fmt.Errorf("local file missing after copy: %s", file.Path)
		}
		if !info.Mode().IsRegular() || info.Size() != file.Bytes {
			return "", fmt.Errorf("transferred %d bytes but %s is %d bytes", file.Bytes, file.Path, info.Size())
		}
		total += file.Bytes
		label, err := semanticSSHWrittenLabel(localPath, file.Path)
		if err != nil {
			return "", err
		}
		if info.Size() > semanticSSHHashMaxBytes || hashed >= semanticSSHHashMaxFiles {
			omitted++
			if info.Size() > semanticSSHHashMaxBytes {
				if label == "" {
					fmt.Fprintf(&extra, "\nlocal_bytes=%d sha256=omitted exceeds %d bytes", info.Size(), semanticSSHHashMaxBytes)
				} else {
					fmt.Fprintf(&extra, "\nfile=%s local_bytes=%d sha256=omitted exceeds %d bytes", label, info.Size(), semanticSSHHashMaxBytes)
				}
			}
			continue
		}
		sum, hashErr := semanticSSHFileSHA256(file.Path)
		if hashErr != nil {
			omitted++
			if label == "" {
				fmt.Fprintf(&extra, "\nlocal_bytes=%d sha256=omitted %s", info.Size(), hashErr.Error())
			} else {
				fmt.Fprintf(&extra, "\nfile=%s local_bytes=%d sha256=omitted %s", label, info.Size(), hashErr.Error())
			}
			continue
		}
		hashed++
		if label == "" {
			fmt.Fprintf(&extra, "\nlocal_bytes=%d sha256=%s", info.Size(), sum)
		} else {
			fmt.Fprintf(&extra, "\nfile=%s local_bytes=%d sha256=%s", label, info.Size(), sum)
		}
	}
	if total != transferred {
		return "", fmt.Errorf("transferred %d bytes but written files total %d bytes", transferred, total)
	}
	if omitted > 0 {
		fmt.Fprintf(&extra, "\nsha256_omitted=%d", omitted)
	}
	return extra.String(), nil
}

// semanticSSHWrittenLabel returns a path relative to the destination directory.
// An empty label means the written path is the destination file itself.
func semanticSSHWrittenLabel(localPath, writtenPath string) (string, error) {
	localPath = filepath.Clean(strings.TrimRight(localPath, `/\`))
	writtenPath = filepath.Clean(writtenPath)
	if writtenPath == localPath {
		return "", nil
	}
	rel, err := filepath.Rel(localPath, writtenPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("written file is outside the destination")
	}
	return filepath.ToSlash(rel), nil
}

func semanticSSHDownloadHeader(remotePath, localPath, transfer string) string {
	return fmt.Sprintf("下载完成:\nremote_path=%s\nlocal_path=%s\n%s", remotePath, localPath, transfer)
}

func semanticSSHDownloadFailure(reason, remotePath, localPath string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "copy failed"
	}
	return fmt.Sprintf("下载失败: %s\nremote_path=%s\nlocal_path=%s", reason, remotePath, localPath)
}

func semanticSSHFileSHA256(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
