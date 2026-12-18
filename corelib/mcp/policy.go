package mcp

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Shared MCP admission policy.
//
// These helpers are the single source of truth for the local/remote entry
// rules that used to live only in corelib/agentservice. Hosts (agentservice,
// guiapp, TUI plugin install, account-level bot MCP) call them at registration
// and again at spawn time. The policy is intentionally a floor, not a sandbox:
//   - remote endpoints: http/https only; cloud-metadata / link-local / CGNAT /
//     IPv6 ULA hosts are always blocked, loopback and RFC1918 stay allowed.
//   - local argv: bounded count/length, no CR/LF/NUL (they corrupt the stdio
//     JSON-RPC framing). Shell metacharacters are inert because spawn never
//     goes through a shell.
//   - local env: identifier keys only, loader-injection names blocked.
//   - spawn target: the resolved binary must not live in a world-writable /
//     temporary directory (or a symlink into one).

const (
	MaxCommandArgs   = 256
	MaxArgLen        = 4096
	MaxEnvEntries    = 64
	MaxEnvValueLen   = 4096
	maxCommandLength = 4096
)

// mcpEnvBlockedKeys are environment variable names that would let a local MCP
// server load arbitrary code into its child process and therefore must never
// be settable from a registration payload.
var mcpEnvBlockedKeys = map[string]struct{}{
	"path":              {},
	"ld_preload":        {},
	"ld_library_path":   {},
	"dyld_insert_libs":  {},
	"dyld_library_path": {},
	"pythonpath":        {},
	"python_startup":    {},
	"node_path":         {},
	"node_options":      {},
	"rubyopt":           {},
	"rubylib":           {},
	"perl5lib":          {},
	"perl5opt":          {},
	"bash_env":          {},
	"env":               {},
	"shellopts":         {},
	"gconv_path":        {},
	"pathext":           {},
	"comspec":           {},
	"systemroot":        {},
	"windir":            {},
}

var envKeyAllowedRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidateRemoteEndpoint refuses MCP remote endpoints that point at cloud
// instance-metadata or link-local infrastructure. Loopback and RFC1918 stay
// permitted: MCP-over-HTTP from localhost is a supported deployment.
//
// This check is SYNTAX ONLY and never resolves DNS. Name-to-address binding is
// enforced at dial time by NewPrivateHTTPClient / AssertDialAllowed.
func ValidateRemoteEndpoint(raw string) error {
	endpoint := strings.TrimSpace(raw)
	if endpoint == "" {
		return fmt.Errorf("endpoint_url is required")
	}
	parsed, err := parseHTTPURL(endpoint)
	if err != nil {
		return err
	}
	host := strings.Trim(strings.Trim(parsed, "[]"), ".")
	if host == "" {
		return fmt.Errorf("endpoint_url host is required")
	}
	if IsAlwaysBlockedMCPHost(host) {
		return fmt.Errorf("endpoint_url host %q is always blocked (cloud metadata or link-local)", host)
	}
	return nil
}

// parseHTTPURL validates an http(s) URL and returns its hostname. Kept in
// policy.go so every host uses the same scheme/host rules.
func parseHTTPURL(endpoint string) (string, error) {
	var scheme, rest string
	if i := strings.Index(endpoint, "://"); i > 0 {
		scheme = strings.ToLower(endpoint[:i])
		rest = endpoint[i+3:]
	} else {
		return "", fmt.Errorf("invalid endpoint_url: missing scheme")
	}
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("endpoint_url must use http or https")
	}
	if rest == "" {
		return "", fmt.Errorf("endpoint_url host is required")
	}
	authority := rest
	if i := strings.IndexAny(authority, "/?#"); i >= 0 {
		authority = authority[:i]
	}
	if i := strings.LastIndex(authority, "@"); i >= 0 {
		authority = authority[i+1:]
	}
	host := authority
	if strings.HasPrefix(host, "[") {
		if end := strings.Index(host, "]"); end > 0 {
			host = host[1:end]
		}
	} else if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	if strings.TrimSpace(host) == "" {
		return "", fmt.Errorf("endpoint_url host is required")
	}
	return host, nil
}

// ValidateCommandArgs hardens the argv handed to exec.CommandContext. It does
// not reject shell metacharacters (spawn never uses a shell); it rejects NUL,
// CR/LF and oversized argv.
func ValidateCommandArgs(in []string) ([]string, error) {
	if len(in) > MaxCommandArgs {
		return nil, fmt.Errorf("too many args (limit %d)", MaxCommandArgs)
	}
	out := make([]string, 0, len(in))
	for i, slot := range in {
		if slot == "" {
			continue
		}
		if strings.ContainsAny(slot, "\r\n\x00") {
			return nil, fmt.Errorf("arg %d contains a control character", i)
		}
		if len(slot) > MaxArgLen {
			return nil, fmt.Errorf("arg %d too long (limit %d bytes)", i, MaxArgLen)
		}
		out = append(out, slot)
	}
	return out, nil
}

// ValidateEnv enforces identifier keys, blocks loader-injection names and
// rejects newline/NUL values and oversized entries.
func ValidateEnv(in map[string]string) (map[string]string, error) {
	if len(in) > MaxEnvEntries {
		return nil, fmt.Errorf("too many env entries (limit %d)", MaxEnvEntries)
	}
	if len(in) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		if !envKeyAllowedRe.MatchString(key) {
			return nil, fmt.Errorf("env key %q is not a valid POSIX/Win identifier", truncatePolicyForErr(key))
		}
		if _, blocked := mcpEnvBlockedKeys[strings.ToLower(key)]; blocked {
			return nil, fmt.Errorf("env key %q is reserved for runtime safety", key)
		}
		if strings.ContainsAny(v, "\r\n\x00") {
			return nil, fmt.Errorf("env value for %q must not contain newline / NUL", key)
		}
		if len(v) > MaxEnvValueLen {
			return nil, fmt.Errorf("env value for %q too long (limit %d bytes)", key, MaxEnvValueLen)
		}
		out[key] = v
	}
	if len(out) > MaxEnvEntries {
		return nil, fmt.Errorf("too many env entries (limit %d)", MaxEnvEntries)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// ValidateCommandSyntax rejects empty, over-long or control-character command
// strings and lexical paths inside an untrusted spawn directory. It does not
// require the binary to exist or resolve on PATH, so registration can succeed
// for a command that is installed later; ValidateSpawnTarget runs the resolved
// check immediately before spawn.
func ValidateCommandSyntax(command string) error {
	command = strings.TrimSpace(command)
	if command == "" {
		return fmt.Errorf("empty command")
	}
	if len(command) > maxCommandLength {
		return fmt.Errorf("command too long (limit %d bytes)", maxCommandLength)
	}
	if strings.ContainsAny(command, "\r\n\x00") {
		return fmt.Errorf("command contains control characters")
	}
	// Only inspect the lexical directory when the command names a path. A bare
	// name (npx/node/uvx) is resolved at spawn time.
	if strings.ContainsAny(command, `/\`) && !filepath.IsAbs(command) {
		if abs, err := filepath.Abs(command); err == nil {
			command = abs
		}
	}
	if filepath.IsAbs(command) {
		if policyIsRunningExecutable(command) {
			return nil
		}
		dir := filepath.Clean(filepath.Dir(command))
		if dirInUntrustedSpawnDir(dir) {
			return fmt.Errorf("command resolves to %s, inside untrusted directory", truncatePolicyForErr(command))
		}
	}
	return nil
}

// policyIsRunningExecutable reports whether path is the currently running
// binary (or resolves to it). Tests re-exec the go test binary itself as a
// helper MCP server, and that binary lives in a temp build directory.
func policyIsRunningExecutable(path string) bool {
	path = filepath.Clean(path)
	self, err := os.Executable()
	if err != nil || self == "" {
		return false
	}
	self = filepath.Clean(self)
	if policyPathsEqual(self, path) {
		return true
	}
	if resolvedSelf, err := filepath.EvalSymlinks(self); err == nil && policyPathsEqual(filepath.Clean(resolvedSelf), path) {
		return true
	}
	if si, err := os.Stat(self); err == nil {
		if ti, err := os.Stat(path); err == nil && os.SameFile(si, ti) {
			return true
		}
	}
	return false
}

// UntrustedLocalSpawnDirs returns directories a local MCP binary must never be
// launched from.
func UntrustedLocalSpawnDirs() []string {
	dirs := []string{os.TempDir(), "/tmp", "/var/tmp", "/dev/shm"}
	if runtime.GOOS == "windows" {
		dirs = append(dirs,
			filepath.Join(os.Getenv("SystemRoot"), "Temp"),
			filepath.Join(os.Getenv("SystemRoot"), "Tasks"),
		)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, "Downloads"))
	}
	out := make([]string, 0, len(dirs))
	seen := make(map[string]struct{}, len(dirs))
	for _, d := range dirs {
		if d == "" {
			continue
		}
		clean := filepath.Clean(d)
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	return out
}

func dirInUntrustedSpawnDir(dir string) bool {
	dir = filepath.Clean(dir)
	if trusted := mcpSpawnTrustedTestDirs(); len(trusted) > 0 && trustedDirContains(trusted, dir) {
		return false
	}
	for _, root := range UntrustedLocalSpawnDirs() {
		if policyPathsEqual(dir, root) || policyIsPathUnder(dir, root) {
			return true
		}
	}
	return false
}

// ValidateSpawnTarget rejects commands that resolve into a world-writable /
// temporary directory, following symlinks. The currently running executable is
// always allowed (tests re-exec the test binary as a helper MCP server).
func ValidateSpawnTarget(command string) error {
	if err := ValidateCommandSyntax(command); err != nil {
		return err
	}
	command = strings.TrimSpace(command)
	resolved := command
	if !strings.ContainsAny(command, `/\`) {
		lp, err := exec.LookPath(command)
		if err != nil {
			return fmt.Errorf("unable to resolve %q on PATH: %w", command, err)
		}
		resolved = lp
	} else {
		abs, err := filepath.Abs(command)
		if err != nil {
			return fmt.Errorf("unable to resolve %q to an absolute path: %w", command, err)
		}
		resolved = abs
	}
	target, err := filepath.EvalSymlinks(resolved)
	if err != nil {
		// Some binaries do not exist yet; fall back to the lexical path so the
		// directory check still applies.
		target = resolved
	}
	target = filepath.Clean(target)
	if policyIsRunningExecutable(resolved) || policyIsRunningExecutable(target) {
		return nil
	}
	dir := filepath.Clean(filepath.Dir(target))
	if dirInUntrustedSpawnDir(dir) {
		return fmt.Errorf("command resolves to %s, inside untrusted directory", truncatePolicyForErr(target))
	}
	return nil
}

// mcpSpawnTrustedTestDirs reads MACLAW_MCP_SPAWN_TRUST_DIRS. Deployment must
// not set it; it exists for go test helper binaries built into %TEMP%.
func mcpSpawnTrustedTestDirs() []string {
	raw := strings.TrimSpace(os.Getenv("MACLAW_MCP_SPAWN_TRUST_DIRS"))
	if raw == "" {
		return nil
	}
	out := make([]string, 0, 2)
	for _, d := range filepath.SplitList(raw) {
		if d = strings.TrimSpace(d); d != "" {
			out = append(out, filepath.Clean(d))
		}
	}
	return out
}

func trustedDirContains(trusted []string, dir string) bool {
	for _, t := range trusted {
		if policyPathsEqual(dir, t) || policyIsPathUnder(dir, t) {
			return true
		}
	}
	return false
}

func policyPathsEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func policyIsPathUnder(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return rel != "."
}

func truncatePolicyForErr(s string) string {
	const limit = 64
	if len(s) <= limit {
		return s
	}
	return s[:limit] + "..."
}
