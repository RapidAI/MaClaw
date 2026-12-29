// Package localrelay lets a cloud bot reach the computer where the person's
// MaClaw GUI runs: list and read files in folders the person allowed, write
// files there without overwriting anything, and open TCP connections to hosts
// on that computer's network (an intranet GPU server's ssh, a lab web UI).
//
// The GUI keeps one outbound WebSocket to Hub (no inbound port on the
// person's computer). Hub multiplexes that link with yamux and opens one
// stream per request. Each stream starts with a JSON request line from Hub and
// a JSON response line from the GUI; read, write and dial streams then carry
// raw bytes. The GUI enforces the folder and network policy and asks the
// person before anything new, unless they chose full access in Bot settings.
// Hub and MaClawSrv never decide what may be touched on that computer.
package localrelay

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Stream operations, sent by Hub as Request.Op.
const (
	// OpPing returns the GUI's policy summary (folders, switches, cap).
	OpPing = "ping"
	// OpList lists one allowed folder, or the allowed roots when Path is empty.
	OpList = "list"
	// OpCheckRead approves and stats one local file before a transfer.
	OpCheckRead = "check_read"
	// OpRead streams one local file (Response.Size bytes follow).
	OpRead = "read"
	// OpCheckWrite approves a local destination folder and name.
	OpCheckWrite = "check_write"
	// OpWrite receives Request.Size bytes and saves them under a new name.
	// The GUI answers twice: ready before the bytes, then the saved path.
	OpWrite = "write"
	// OpCheckDial approves a network target without connecting.
	OpCheckDial = "check_dial"
	// OpDial connects to Host:Port; the stream then carries the connection.
	OpDial = "dial"
	// OpReachCheck probes whether Host:Port is reachable from this computer
	// without asking the person: it is a reachability answer for choosing
	// which computer owns an address, not a tunnel. A caller that is denied
	// network access is still refused before any connect.
	OpReachCheck = "reach_check"
	// OpReadText returns one small text file's contents in Response.Text.
	OpReadText = "read_text"
	// OpWriteText saves Request.Text as a new small text file, never
	// overwriting an existing one.
	OpWriteText = "write_text"
	// OpFetch: the computer downloads a file from Hub's file store (URL)
	// into a folder, with resume. One answer after approval, one when done.
	OpFetch = "fetch"
	// OpLanCopy pulls one file from an SSH host the computer can reach,
	// saving it locally without sending the bytes through Hub. It answers
	// once after approval, then again when the file is saved.
	OpLanCopy = "lan_copy"
	// OpMCP runs one tool on a stdio MCP server configured on this computer.
	// The result text comes back on Response.Text. Env stays on the computer.
	OpMCP = "mcp"
	// OpCheckACP approves and verifies the local ACP host without opening a
	// session stream.
	OpCheckACP = "check_acp"
	// OpACP approves the local ACP host, answers once, and then carries the
	// ACP NDJSON stream to the host on this computer.
	OpACP = "acp"
	// OpAgentShareChat relays an OpenAI Chat Completions request to the
	// provider's local Agent Share gateway and streams back the OpenAI response.
	OpAgentShareChat = "agent_share_chat"
)

// Error codes in Response.Code. The bot tool turns them into plain sentences.
const (
	CodeOffline  = "offline"
	CodeDenied   = "denied"
	CodeTimeout  = "timeout"
	CodeNotFound = "not_found"
	CodeTooLarge = "too_large"
	CodeInvalid  = "invalid"
	CodeDisabled = "disabled"
	CodeFailed   = "failed"
	CodeExpired  = "expired"
)

// MaxLine bounds one JSON header line on a stream. It must hold the
// worst-case JSON encoding of MaxTextBytes: a control byte becomes a
// six-byte \\u00XX escape, so a 256 KiB text body can reach about 1.6 MB
// on the wire before the wrapper fields are added.
const MaxLine = 2 << 20

// MaxListEntries bounds one folder listing.
const MaxListEntries = 500

// MaxTextBytes bounds one small text file exchange (read_text/write_text).
const MaxTextBytes = 256 << 10

// ACPTargetDefault is the built-in local ACP target: the Mode B ACP host
// that runs inside the person's MaClaw GUI. An empty Request.ACPTarget means
// this target, so an older peer keeps working.
const ACPTargetDefault = "maclaw"

// ACPTarget is one local ACP endpoint the GUI offers to cloud bots.
//
// In Settings it carries the person's configuration (Command, Args, AllowCloudBots,
// AutoApprove, AllowedRoots). In a Summary only ID, Name, Kind, Available and a
// redacted Detail are filled in: the local command line, environment and
// allowed roots stay on the computer.
type ACPTarget struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	// Kind is "host" (the built-in Mode B ACP host) or "stdio" (a local
	// ACP agent process spoken to over stdin/stdout NDJSON).
	Kind    string `json:"kind,omitempty"`
	Builtin bool   `json:"builtin,omitempty"`
	Enabled bool   `json:"enabled,omitempty"`
	// AllowCloudBots lets a cloud caller open this target through the local
	// relay. Defaults to false for targets the person adds; the built-in
	// maclaw target is allowed by default for backward compatibility.
	AllowCloudBots bool `json:"allow_cloud_bots,omitempty"`
	// AutoApprove lets the GUI answer an external target's permission
	// requests locally. It only takes effect while the caller has full file
	// access; the cloud runner's own AutoApprove never applies here.
	AutoApprove bool `json:"auto_approve,omitempty"`
	// AllowedRoots confines session/new cwd on this computer when set.
	AllowedRoots []string `json:"allowed_roots,omitempty"`
	// Available reports whether the target looks ready on this computer.
	Available bool `json:"available"`
	// Detail is a redacted reason shown to the person / bot.
	Detail string `json:"detail,omitempty"`
}

// Request is the first line Hub writes on a stream.
type Request struct {
	ID      string `json:"id,omitempty"`
	Op      string `json:"op"`
	BotID   string `json:"bot_id,omitempty"`
	BotName string `json:"bot_name,omitempty"`
	RunID   string `json:"run_id,omitempty"`
	// Caller is the kind of caller: "mbot" or "cloud-agent". An empty
	// value means the MBot path, so an older peer keeps working.
	Caller string `json:"caller,omitempty"`
	// Machine names one computer of this person. When set, that computer
	// answers the request and the bytes follow it; another computer of the
	// same person is used only when this one cannot serve the request.
	Machine string `json:"machine,omitempty"`
	// Path is the local file (read, check_read), folder (list, write,
	// check_write; empty means the bot's own MaClaw folder).
	Path string `json:"path,omitempty"`
	// Name is the file name for write and check_write.
	Name string `json:"name,omitempty"`
	// Size is how many bytes follow a write request.
	Size int64  `json:"size,omitempty"`
	Host string `json:"host,omitempty"`
	Port int    `json:"port,omitempty"`
	// Remote is the cloud-side path of a transfer, shown to the person.
	Remote string `json:"remote,omitempty"`
	// URL, Ref and SHA256 name a file in Hub's file store (OpFetch).
	URL    string `json:"url,omitempty"`
	Ref    string `json:"ref,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	// User, Password, PrivateKey and RemotePath are one constrained SSH pull
	// (OpLanCopy). Credentials are transient relay input: they are never
	// persisted on the computer or written to its logs. HostKeyFingerprint,
	// when supplied, pins the SSH server key (SHA256 fingerprint).
	User               string `json:"user,omitempty"`
	Password           string `json:"password,omitempty"`
	PrivateKey         string `json:"private_key,omitempty"`
	KeyPassphrase      string `json:"key_passphrase,omitempty"`
	RemotePath         string `json:"remote_path,omitempty"`
	HostKeyFingerprint string `json:"host_key_fingerprint,omitempty"`
	// Text is the content of a small text file (OpWriteText).
	Text string `json:"text,omitempty"`
	// Credential names an SSH login saved on the person's computer (OpLanCopy).
	// Only the name crosses Hub; the secret stays on the computer.
	Credential string `json:"credential,omitempty"`
	// Server, Tool and Args are one stdio MCP call (OpMCP). Args is a JSON object.
	Server string `json:"server,omitempty"`
	Tool   string `json:"tool,omitempty"`
	Args   string `json:"args,omitempty"`
	// ACPTarget names the local ACP target for OpCheckACP / OpACP. Empty
	// means the built-in default target (maclaw).
	ACPTarget string `json:"acp_target,omitempty"`
	// ShareID identifies the Agent Share relation for OpAgentShareChat.
	ShareID string `json:"share_id,omitempty"`
	// Encoding optionally specifies payload compression for OpAgentShareChat (e.g. "gzip").
	Encoding string `json:"encoding,omitempty"`
}

// Entry is one row of a folder listing.
type Entry struct {
	Name    string `json:"name"`
	Dir     bool   `json:"dir,omitempty"`
	Size    int64  `json:"size,omitempty"`
	ModTime string `json:"mtime,omitempty"`
	Write   bool   `json:"write,omitempty"`
}

// Summary is the GUI's policy as a bot may see it.
type Summary struct {
	FilesEnabled   bool    `json:"files_enabled"`
	NetworkEnabled bool    `json:"network_enabled"`
	Roots          []Entry `json:"roots,omitempty"`
	MaxTransferMB  int     `json:"max_transfer_mb,omitempty"`
	BotFolder      string  `json:"bot_folder,omitempty"`
	OS             string  `json:"os,omitempty"`
	// TunnelIdleMinutes closes an unused tunnel after this long.
	TunnelIdleMinutes int `json:"tunnel_idle_minutes,omitempty"`
	// Permission is ask or full. Empty means an older app that still asks.
	Permission string `json:"permission,omitempty"`
	// Caller is the kind of caller this summary answers for.
	Caller string `json:"caller,omitempty"`
	// FilePermission and NetworkPermission are the caller's own answers:
	// ask, full or denied.
	FilePermission    string `json:"file_permission,omitempty"`
	NetworkPermission string `json:"network_permission,omitempty"`
	// ACPTargets lists the local ACP targets this caller may ask for. It is
	// always present (possibly empty) on a new GUI so Hub can tell "no
	// target enabled" from an old GUI that does not know targets at all.
	ACPTargets []ACPTarget `json:"acp_targets"`
}

// Response is the GUI's answer line.
type Response struct {
	OK        bool     `json:"ok"`
	Code      string   `json:"code,omitempty"`
	Error     string   `json:"error,omitempty"`
	Path      string   `json:"path,omitempty"`
	Name      string   `json:"name,omitempty"`
	Size      int64    `json:"size,omitempty"`
	Addr      string   `json:"addr,omitempty"`
	Entries   []Entry  `json:"entries,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	Summary   *Summary `json:"summary,omitempty"`
	// State is "running" when Hub stopped waiting for a fetch that goes on.
	State string `json:"state,omitempty"`
	// Text is the MCP tool result (OpMCP).
	Text string `json:"text,omitempty"`
	// Machine is the computer that answered. Hub fills it in, so that a
	// grant and the bytes that follow it name the same computer. The GUI
	// never sends it.
	Machine string `json:"machine,omitempty"`
}

// Err is a Response failure carried as a Go error.
type Err struct {
	Code    string
	Message string
}

func (e *Err) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}

// Fail builds a failed Response.
func Fail(code, format string, args ...any) *Response {
	return &Response{Code: code, Error: fmt.Sprintf(format, args...)}
}

// AsErr returns the failure of a Response as an error, nil when OK.
func (r *Response) AsErr() error {
	if r == nil {
		return &Err{Code: CodeFailed, Message: "no answer from the computer"}
	}
	if r.OK {
		return nil
	}
	code := r.Code
	if code == "" {
		code = CodeFailed
	}
	return &Err{Code: code, Message: r.Error}
}

// CodeOf extracts the code of an *Err, or CodeFailed.
func CodeOf(err error) string {
	var e *Err
	if errors.As(err, &e) {
		return e.Code
	}
	return CodeFailed
}

// RedactSecret removes one secret from text. The JSON encoding is removed
// too, so a password that contains & or < does not survive Marshal. A short
// secret is removed only when it stands alone, so "run" does not erase
// the status word "running".
func RedactSecret(text, secret string) string {
	secret = strings.TrimSpace(secret)
	if secret == "" || text == "" {
		return text
	}
	if esc := jsonStringContents(secret); esc != secret {
		text = strings.ReplaceAll(text, esc, "••••")
	}
	if len([]rune(secret)) >= 8 {
		return strings.ReplaceAll(text, secret, "••••")
	}
	return redactBoundedSecret(text, secret)
}

// redactBoundedSecret removes a short secret only when it stands alone.
// Replacing every "run" would also erase the status word "running".
func redactBoundedSecret(text, secret string) string {
	if secret == "" || !strings.Contains(text, secret) {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	for text != "" {
		i := strings.Index(text, secret)
		if i < 0 {
			b.WriteString(text)
			break
		}
		b.WriteString(text[:i])
		rest := text[i+len(secret):]
		if secretBoundary(text[:i], true) && secretBoundary(rest, false) {
			b.WriteString("••••")
		} else {
			b.WriteString(secret)
		}
		text = rest
	}
	return b.String()
}

func secretBoundary(side string, before bool) bool {
	if side == "" {
		return true
	}
	var r rune
	var size int
	if before {
		r, size = utf8.DecodeLastRuneInString(side)
	} else {
		r, size = utf8.DecodeRuneInString(side)
	}
	if r == utf8.RuneError && size == 1 {
		return true
	}
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

func jsonStringContents(s string) string {
	raw, err := json.Marshal(s)
	if err != nil || len(raw) < 2 {
		return s
	}
	return string(raw[1 : len(raw)-1])
}

// mcpTextAlwaysFits is the longest result that stays under MaxLine even when
// every byte becomes a six-byte \u00XX escape, plus the response wrapper.
const mcpTextAlwaysFits = (MaxLine - 80) / 6

// fitMCPText keeps one MCP result on a single relay line. Results longer
// than 200000 bytes are cut first. A shorter result is cut only when JSON
// quoting would still pass MaxLine. The cut stays on a UTF-8 boundary.
func fitMCPText(text string) string {
	const marker = "\n…truncated"
	const prefer = 200000
	if len(text) <= prefer && (len(text) <= mcpTextAlwaysFits || mcpTextLineFits(text)) {
		return text
	}
	limit := len(text)
	cut := false
	if limit > prefer {
		limit = prefer
		cut = true
	}
	body := trimPartialUTF8(text[:limit])
	if cut {
		if mcpTextLineFits(body + marker) {
			return body + marker
		}
	} else if mcpTextLineFits(body) {
		return body
	}
	lo, hi := 0, len(body)
	best := 0
	for lo <= hi {
		mid := (lo + hi) / 2
		piece := trimPartialUTF8(body[:mid])
		if mcpTextLineFits(piece + marker) {
			best = len(piece)
			lo = mid + 1
			continue
		}
		if mid == 0 {
			break
		}
		hi = mid - 1
	}
	return trimPartialUTF8(body[:best]) + marker
}

func trimPartialUTF8(s string) string {
	// A cut lands inside the last rune, which is at most three leftover bytes.
	// Peeling further would delete a whole log because of one bad byte earlier.
	for i := 0; i < 3 && s != "" && !utf8.ValidString(s); i++ {
		s = s[:len(s)-1]
	}
	return s
}

func mcpTextLineFits(text string) bool {
	raw, err := json.Marshal(Response{OK: true, Text: text})
	return err == nil && len(raw)+1 <= MaxLine
}

// WriteLine writes v as one JSON line.
func WriteLine(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(raw)+1 > MaxLine {
		return fmt.Errorf("localrelay: header line is too long")
	}
	raw = append(raw, '\n')
	_, err = w.Write(raw)
	return err
}

// ReadLine reads exactly one JSON line into v. It reads one byte at a time
// so the raw bytes after the line stay in r for the caller.
func ReadLine(r io.Reader, v any) error {
	var buf bytes.Buffer
	one := make([]byte, 1)
	for {
		n, err := r.Read(one)
		if n == 1 {
			if one[0] == '\n' {
				break
			}
			if buf.Len() >= MaxLine {
				return fmt.Errorf("localrelay: header line is too long")
			}
			buf.WriteByte(one[0])
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) && buf.Len() == 0 {
				return io.ErrUnexpectedEOF
			}
			if errors.Is(err, io.EOF) {
				break
			}
			return err
		}
	}
	return json.Unmarshal(buf.Bytes(), v)
}

// ReadLineBuffered reads one newline-delimited JSON header line from br into v,
// bounding line length to MaxLine while preserving any subsequent pipelined bytes
// inside br for the caller.
func ReadLineBuffered(br *bufio.Reader, v any) error {
	var buf []byte
	for {
		frag, err := br.ReadSlice('\n')
		if len(frag) > 0 {
			line := frag
			if err == nil && len(line) > 0 && line[len(line)-1] == '\n' {
				line = line[:len(line)-1]
			}
			if len(buf) == 0 && err == nil {
				if len(line) > MaxLine {
					return fmt.Errorf("localrelay: header line is too long")
				}
				return json.Unmarshal(line, v)
			}
			if len(buf)+len(line) > MaxLine {
				return fmt.Errorf("localrelay: header line is too long")
			}
			buf = append(buf, line...)
		}
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(buf) == 0 {
				return io.ErrUnexpectedEOF
			}
			break
		}
		return err
	}
	return json.Unmarshal(buf, v)
}
