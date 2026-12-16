package localrelay

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Root is one folder the person allowed. Write false is read-only.
type Root struct {
	Path  string `json:"path"`
	Write bool   `json:"write"`
}

// Settings is the person's policy for bots on this computer. It lives on
// this computer (the GUI's data folder), never on Hub.
type Settings struct {
	FilesEnabled bool   `json:"files_enabled"`
	Roots        []Root `json:"roots"`
	// MaxTransferMB caps one file in either direction.
	MaxTransferMB  int  `json:"max_transfer_mb"`
	NetworkEnabled bool `json:"network_enabled"`
	// NetAllow are targets the person pre-approved: "192.168.1.0/24",
	// "10.0.0.5:22", "gpu.lab:22,8888", "*.lan". With ask permission,
	// anything else asks first. Full access does not ask.
	NetAllow []string `json:"net_allow"`
	// MCPAllow are stdio MCP servers the person allowed for every caller:
	// an "always allow" answer to a server's question. Server names are
	// compared case-insensitively. The app's own task service ("maclaw")
	// is not listed here; it has its own switch.
	MCPAllow []string `json:"mcp_allow,omitempty"`
	// TunnelIdleMinutes closes a tunnel nobody used for this long.
	TunnelIdleMinutes int `json:"tunnel_idle_minutes"`
	// ConfirmSeconds is how long a question waits for the person.
	ConfirmSeconds int `json:"confirm_seconds"`
	// Permission is ask (the default: confirm each new folder or host) or
	// full (write files and reach local resources without asking). It is
	// the MBot caller's permission and is kept in sync with
	// Callers["mbot"], so an older GUI still reads the same answer.
	Permission string `json:"permission"`
	// Callers holds the per-caller access: ask, full or denied, for the
	// local files and for this computer's network.
	//
	// The whitelist (Roots, NetAllow) is NOT per caller: it says which
	// resources the person opened, and every caller shares it. The
	// isolation between callers is the denied bucket.
	Callers map[string]CallerAccess `json:"callers,omitempty"`
	// Approved are "always allow" answers: "<caller>|<bot id>|<class>".
	Approved []string `json:"approved"`
	// ACPTargets is the local ACP target registry as injected by the GUI.
	// It is deliberately not persisted with the relay policy: the registry
	// lives in its own local file and must not sync to Hub.
	ACPTargets []ACPTarget `json:"-"`
}

// AccessMode is one caller's permission for one kind of resource.
type AccessMode string

const (
	// AccessModeAsk confirms each new folder or host. It is the default.
	AccessModeAsk AccessMode = "ask"
	// AccessModeFull lets the caller act without a question.
	AccessModeFull AccessMode = "full"
	// AccessModeDenied refuses the caller outright, whatever the whitelist says.
	AccessModeDenied AccessMode = "denied"
)

// Caller names one kind of caller of the local relay.
type Caller string

const (
	// CallerMBot is a bot's cloud desktop on maclawsrv.
	CallerMBot Caller = "mbot"
	// CallerCloudAgent is a cloud agent instance on maclawsrv.
	CallerCloudAgent Caller = "cloud-agent"
)

// CallerOf maps a wire caller name to a Caller. An empty name is the MBot
// path: the bridge existed for bots before cloud agents joined it.
func CallerOf(name string) Caller {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case string(CallerCloudAgent):
		return CallerCloudAgent
	default:
		return CallerMBot
	}
}

// CallerAccess is one caller's access to the local files and the network.
type CallerAccess struct {
	// Files is the access to the folders on this computer.
	Files AccessMode `json:"files,omitempty"`
	// Network is the access to the hosts on this computer's network.
	Network AccessMode `json:"network,omitempty"`
}

// WhitelistEntry is the shared-whitelist item an "always allow" answer
// implies. It is empty when the answer needs no whitelist entry.
type WhitelistEntry struct {
	// Path is a folder to add to the allowed roots.
	Path string
	// Write is true when the answer covered a write.
	Write bool
	// Host is a "host:port" target to add to the allowed network targets.
	Host string
	// MCP is a stdio MCP server name to add to the shared allowed list.
	MCP string
}

const (
	DefaultMaxTransferMB     = 200
	HardMaxTransferMB        = 4096
	DefaultTunnelIdleMinutes = 30
	DefaultConfirmSeconds    = 120
	// BaseFolder is the folder under the home directory where bots write.
	BaseFolder = "MaClaw"
	// PermissionAsk confirms each new folder or host. PermissionFull lets a
	// bot write files and reach local resources without a question.
	PermissionAsk  = "ask"
	PermissionFull = "full"
)

// DefaultSettings: bots may write only in ~/MaClaw (each bot gets its own
// subfolder) and read Downloads, Desktop and Documents. Permission is ask, so
// every new folder or host asks the person first. The network relay is on.
func DefaultSettings(home string) Settings {
	s := Settings{
		FilesEnabled:      true,
		MaxTransferMB:     DefaultMaxTransferMB,
		NetworkEnabled:    true,
		TunnelIdleMinutes: DefaultTunnelIdleMinutes,
		ConfirmSeconds:    DefaultConfirmSeconds,
		Permission:        PermissionAsk,
	}
	if strings.TrimSpace(home) != "" {
		s.Roots = []Root{
			{Path: filepath.Join(home, BaseFolder), Write: true},
			{Path: filepath.Join(home, "Downloads")},
			{Path: filepath.Join(home, "Desktop")},
			{Path: filepath.Join(home, "Documents")},
		}
	}
	return s
}

// Normalize fills limits and drops empty or duplicate entries.
func (s Settings) Normalize() Settings {
	if s.MaxTransferMB <= 0 {
		s.MaxTransferMB = DefaultMaxTransferMB
	}
	if s.MaxTransferMB > HardMaxTransferMB {
		s.MaxTransferMB = HardMaxTransferMB
	}
	if s.TunnelIdleMinutes <= 0 {
		s.TunnelIdleMinutes = DefaultTunnelIdleMinutes
	}
	if s.ConfirmSeconds <= 0 {
		s.ConfirmSeconds = DefaultConfirmSeconds
	}
	if s.ConfirmSeconds > 600 {
		s.ConfirmSeconds = 600
	}
	switch strings.ToLower(strings.TrimSpace(s.Permission)) {
	case PermissionFull:
		s.Permission = PermissionFull
	default:
		s.Permission = PermissionAsk
	}
	s.Callers = normalizeCallers(s.Callers, s.Permission)
	seen := map[string]int{}
	var roots []Root
	for _, r := range s.Roots {
		p := strings.TrimSpace(r.Path)
		if p == "" || !filepath.IsAbs(p) {
			continue
		}
		p = filepath.Clean(p)
		key := foldPath(p)
		if i, ok := seen[key]; ok {
			roots[i].Write = roots[i].Write || r.Write
			continue
		}
		seen[key] = len(roots)
		roots = append(roots, Root{Path: p, Write: r.Write})
	}
	s.Roots = roots
	s.NetAllow = cleanList(s.NetAllow)
	s.MCPAllow = cleanList(s.MCPAllow)
	s.Approved = cleanList(s.Approved)
	s.ACPTargets = NormalizeACPTargets(s.ACPTargets)
	return s
}

// NormalizeACPTargetID lowercases and trims a target id.
func NormalizeACPTargetID(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

// NormalizeACPTargets trims, lowercases ids, fills defaults and drops
// duplicate or empty entries. The input slice is never reused.
func NormalizeACPTargets(list []ACPTarget) []ACPTarget {
	if len(list) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]ACPTarget, 0, len(list))
	for _, t := range list {
		id := NormalizeACPTargetID(t.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if strings.TrimSpace(t.Name) == "" {
			t.Name = id
		} else {
			t.Name = strings.TrimSpace(t.Name)
		}
		t.ID = id
		t.Kind = strings.ToLower(strings.TrimSpace(t.Kind))
		if t.Kind == "" {
			if id == ACPTargetDefault {
				t.Kind = "host"
			} else {
				t.Kind = "stdio"
			}
		}
		if t.AllowedRoots != nil {
			roots := make([]string, 0, len(t.AllowedRoots))
			for _, root := range t.AllowedRoots {
				root = strings.TrimSpace(root)
				if root != "" {
					roots = append(roots, root)
				}
			}
			t.AllowedRoots = roots
		}
		out = append(out, t)
	}
	return out
}

// ACPTargetByID finds one configured target. Callers normalize the id first.
func (s Settings) ACPTargetByID(id string) (ACPTarget, bool) {
	id = NormalizeACPTargetID(id)
	if id == "" {
		return ACPTarget{}, false
	}
	for _, t := range s.ACPTargets {
		if NormalizeACPTargetID(t.ID) == id {
			return t, true
		}
	}
	return ACPTarget{}, false
}

// MCPAllowed reports whether a stdio MCP server was allowed for every
// caller on this computer ("always allow" on its question).
func (s Settings) MCPAllowed(server string) bool {
	server = strings.ToLower(strings.TrimSpace(server))
	if server == "" {
		return false
	}
	for _, v := range s.MCPAllow {
		if strings.ToLower(strings.TrimSpace(v)) == server {
			return true
		}
	}
	return false
}

func cleanList(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[strings.ToLower(v)] {
			continue
		}
		seen[strings.ToLower(v)] = true
		out = append(out, v)
	}
	return out
}

// FullAccess reports whether bots may write files and reach local resources
// without a question. Anything else, including an empty value, asks.
//
// It is the MBot caller's answer: the legacy name is kept because the
// summary the bots read still carries it.
func (s Settings) FullAccess() bool {
	if _, ok := s.lookupCaller(string(CallerMBot)); ok {
		return s.FileAccess(string(CallerMBot)) == AccessModeFull
	}
	return strings.EqualFold(strings.TrimSpace(s.Permission), PermissionFull)
}

// FileAccess returns the caller's access to the folders on this computer.
// An unknown caller gets AccessModeAsk: the bridge asks before it acts.
func (s Settings) FileAccess(caller string) AccessMode {
	return s.callerAccess(caller).Files
}

// NetworkAccess returns the caller's access to this computer's network.
func (s Settings) NetworkAccess(caller string) AccessMode {
	return s.callerAccess(caller).Network
}

// callerAccess answers for one caller. A settings value that was never
// normalized still answers for the MBot caller: the legacy permission is
// that caller's permission.
func (s Settings) callerAccess(caller string) CallerAccess {
	key := strings.ToLower(strings.TrimSpace(caller))
	if acc, ok := s.lookupCaller(key); ok {
		return CallerAccess{
			Files:   normalizeAccess(acc.Files, AccessModeAsk),
			Network: normalizeAccess(acc.Network, AccessModeAsk),
		}
	}
	if key == string(CallerMBot) {
		legacy := legacyAccess(s.Permission)
		return CallerAccess{Files: legacy, Network: legacy}
	}
	return CallerAccess{Files: AccessModeAsk, Network: AccessModeAsk}
}

// lookupCaller finds one caller's bucket, case-insensitively.
func (s Settings) lookupCaller(caller string) (CallerAccess, bool) {
	key := strings.ToLower(strings.TrimSpace(caller))
	if key == "" {
		return CallerAccess{}, false
	}
	if acc, ok := s.Callers[key]; ok {
		return acc, true
	}
	for name, acc := range s.Callers {
		if strings.ToLower(strings.TrimSpace(name)) == key {
			return acc, true
		}
	}
	return CallerAccess{}, false
}

// normalizeCallers fills the per-caller buckets. The MBot bucket falls back
// to the legacy global permission; the cloud agent bucket defaults to ask
// and never inherits a global "full".
func normalizeCallers(callers map[string]CallerAccess, legacy string) map[string]CallerAccess {
	out := map[string]CallerAccess{}
	for name, acc := range callers {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" {
			continue
		}
		out[key] = CallerAccess{Files: acc.Files, Network: acc.Network}
	}
	mbot := out[string(CallerMBot)]
	mbot.Files = normalizeAccess(mbot.Files, legacyAccess(legacy))
	mbot.Network = normalizeAccess(mbot.Network, legacyAccess(legacy))
	out[string(CallerMBot)] = mbot
	cloud := out[string(CallerCloudAgent)]
	cloud.Files = normalizeAccess(cloud.Files, AccessModeAsk)
	cloud.Network = normalizeAccess(cloud.Network, AccessModeAsk)
	out[string(CallerCloudAgent)] = cloud
	return out
}

// legacyAccess maps the old two-state permission onto a three-state access.
func legacyAccess(permission string) AccessMode {
	if strings.EqualFold(strings.TrimSpace(permission), PermissionFull) {
		return AccessModeFull
	}
	return AccessModeAsk
}

// normalizeAccess keeps a known access and fills an empty one with fallback.
//
// An explicit "ask" is an answer, not a missing value: the new field wins
// over the legacy one (F13). Only an empty value falls back.
func normalizeAccess(value AccessMode, fallback AccessMode) AccessMode {
	switch AccessMode(strings.ToLower(strings.TrimSpace(string(value)))) {
	case AccessModeFull:
		return AccessModeFull
	case AccessModeDenied:
		return AccessModeDenied
	case AccessModeAsk:
		return AccessModeAsk
	}
	return fallback
}

// MaxBytes is the per-file cap in bytes.
func (s Settings) MaxBytes() int64 {
	return int64(s.Normalize().MaxTransferMB) << 20
}

// BotFolder is the bot's own writable folder: <first writable root>/<bot>.
// A first writable root named MaClaw is preferred.
func (s Settings) BotFolder(botName, botID string) string {
	var base string
	for _, r := range s.Roots {
		if r.Write && strings.EqualFold(filepath.Base(r.Path), BaseFolder) {
			base = r.Path
			break
		}
	}
	if base == "" {
		for _, r := range s.Roots {
			if r.Write {
				base = r.Path
				break
			}
		}
	}
	if base == "" {
		return ""
	}
	name := SafeName(botName)
	if name == "" {
		name = SafeName(botID)
	}
	if name == "" {
		name = "bot"
	}
	return filepath.Join(base, name)
}

// Access is what a request does to a path.
type Access string

const (
	AccessRead  Access = "read"
	AccessWrite Access = "write"
)

// PathDecision is the policy answer for one path.
type PathDecision struct {
	// Resolved is the cleaned path with symlinks resolved (for a write, the
	// folder's resolved path).
	Resolved string
	// Root is the allowed root containing Resolved, "" when outside.
	Root string
	// Class is what one "always allow" answer covers.
	Class string
	// Outside is true when no allowed root covers this access.
	Outside bool
}

// ExpandHome turns a leading ~ into home.
func ExpandHome(p, home string) string {
	p = strings.TrimSpace(p)
	if home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(home, p[2:])
	}
	return p
}

// CheckPath resolves p (absolute after ~ expansion) and decides where it
// stands. The path must exist for a read; for a write p is the destination
// folder and must exist. Symlinks are resolved before the root test, so a
// link inside an allowed folder that points elsewhere counts as elsewhere.
func (s Settings) CheckPath(p, home string, access Access) (PathDecision, error) {
	p = ExpandHome(p, home)
	if p == "" || strings.ContainsRune(p, 0) || !utf8.ValidString(p) {
		return PathDecision{}, &Err{Code: CodeInvalid, Message: "the path is empty or invalid"}
	}
	if !filepath.IsAbs(p) {
		return PathDecision{}, &Err{Code: CodeInvalid, Message: fmt.Sprintf("use a full path on this computer, not %q", p)}
	}
	clean := filepath.Clean(p)
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return PathDecision{}, &Err{Code: CodeNotFound, Message: fmt.Sprintf("%s does not exist on this computer", clean)}
		}
		return PathDecision{}, &Err{Code: CodeFailed, Message: fmt.Sprintf("cannot open %s: %v", clean, err)}
	}
	if !filepath.IsAbs(resolved) {
		resolved, _ = filepath.Abs(resolved)
	}
	out := PathDecision{Resolved: resolved, Outside: true}
	best := -1
	for _, r := range s.Roots {
		if access == AccessWrite && !r.Write {
			continue
		}
		rootReal := r.Path
		if real, err := filepath.EvalSymlinks(r.Path); err == nil {
			rootReal = real
		}
		if Within(rootReal, resolved) && len(rootReal) > best {
			best = len(rootReal)
			out.Root = r.Path
			out.Outside = false
		}
	}
	if out.Outside {
		out.Class = "path:" + string(access) + ":" + foldPath(resolved)
	} else {
		out.Class = "root:" + string(access) + ":" + foldPath(out.Root)
	}
	return out, nil
}

// Within reports whether p is root or below it. Both must be clean and
// absolute. Case is ignored on Windows and macOS.
func Within(root, p string) bool {
	root, p = foldPath(filepath.Clean(root)), foldPath(filepath.Clean(p))
	if root == p {
		return true
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func foldPath(p string) string {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(p)
	}
	return p
}

var unsafeName = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)

// SafeName keeps one file name: no folders, no characters Windows refuses,
// no leading dots that would hide it, at most 180 bytes.
func SafeName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = unsafeName.ReplaceAllString(name, "_")
	name = strings.Trim(name, " .")
	if name == "" || name == "." || name == ".." {
		return ""
	}
	switch strings.ToUpper(strings.TrimSuffix(name, filepath.Ext(name))) {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "LPT1", "LPT2", "LPT3":
		name = "_" + name
	}
	for len(name) > 180 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

// CreateUnique creates dir/name, or "name (1).ext", "name (2).ext", ... when
// that exists. O_EXCL makes it impossible to overwrite a file that appeared
// meanwhile. The caller writes and closes the file.
func CreateUnique(dir, name string) (*os.File, string, error) {
	name = SafeName(name)
	if name == "" {
		name = "file"
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 0; i < 1000; i++ {
		candidate := name
		if i > 0 {
			candidate = stem + " (" + strconv.Itoa(i) + ")" + ext
		}
		full := filepath.Join(dir, candidate)
		f, err := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			return f, full, nil
		}
		if os.IsExist(err) {
			continue
		}
		return nil, "", err
	}
	return nil, "", fmt.Errorf("too many files named %s", name)
}

// NetDecision is the policy answer for one network target.
type NetDecision struct {
	// IP is the address to dial: the one that was checked, so a later DNS
	// answer cannot swap the target.
	IP      net.IP
	Addr    string
	Allowed bool // pre-approved by a NetAllow rule
	Class   string
	Private bool // RFC1918, ULA, link-local or loopback
	Local   bool // loopback: this computer itself
}

// CheckNet resolves host with lookup (net.DefaultResolver when nil) and
// matches the NetAllow rules.
func (s Settings) CheckNet(host string, port int, lookup func(string) ([]net.IP, error)) (NetDecision, error) {
	host = strings.TrimSpace(strings.Trim(strings.TrimSpace(host), "[]"))
	if host == "" || port <= 0 || port > 65535 || strings.ContainsAny(host, " /\\@") {
		return NetDecision{}, &Err{Code: CodeInvalid, Message: "host or port is invalid"}
	}
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else {
		if lookup == nil {
			lookup = net.LookupIP
		}
		got, err := lookup(host)
		if err != nil || len(got) == 0 {
			return NetDecision{}, &Err{Code: CodeNotFound, Message: fmt.Sprintf("%s does not resolve on this computer's network", host)}
		}
		ips = got
	}
	sort.SliceStable(ips, func(i, j int) bool { return ips[i].To4() != nil && ips[j].To4() == nil })
	ip := ips[0]
	d := NetDecision{IP: ip, Addr: net.JoinHostPort(ip.String(), strconv.Itoa(port))}
	d.Local = ip.IsLoopback() || ip.IsUnspecified()
	d.Private = d.Local || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	d.Class = "net:" + strings.ToLower(host) + ":" + strconv.Itoa(port)
	for _, rule := range s.NetAllow {
		if MatchNetRule(rule, host, ip, port) {
			d.Allowed = true
			d.Class = "netrule:" + strings.ToLower(rule)
			break
		}
	}
	return d, nil
}

// MatchNetRule matches "cidr|ip|host|*.suffix[:port[,port...]]". A rule
// without ports allows every port.
func MatchNetRule(rule, host string, ip net.IP, port int) bool {
	rule = strings.TrimSpace(strings.ToLower(rule))
	if rule == "" {
		return false
	}
	target, ports := rule, ""
	if strings.HasPrefix(target, "[") {
		if end := strings.Index(target, "]"); end > 0 {
			ports = strings.TrimPrefix(target[end+1:], ":")
			target = target[1:end]
		}
	} else if i := strings.LastIndex(target, ":"); i >= 0 && strings.Count(target, ":") == 1 {
		target, ports = target[:i], target[i+1:]
	}
	if ports != "" {
		ok := false
		for _, p := range strings.Split(ports, ",") {
			p = strings.TrimSpace(p)
			if lo, hi, found := strings.Cut(p, "-"); found {
				l, e1 := strconv.Atoi(lo)
				h, e2 := strconv.Atoi(hi)
				if e1 == nil && e2 == nil && port >= l && port <= h {
					ok = true
				}
			} else if n, err := strconv.Atoi(p); err == nil && n == port {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if _, cidr, err := net.ParseCIDR(target); err == nil {
		return ip != nil && cidr.Contains(ip)
	}
	if rip := net.ParseIP(target); rip != nil {
		return ip != nil && rip.Equal(ip)
	}
	if strings.HasPrefix(target, "*.") {
		return strings.HasSuffix(host, target[1:])
	}
	return host == target
}
