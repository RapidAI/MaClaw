// Package versioncheck compares the build and wire versions reported by
// MaClaw components. It is deliberately small and dependency-free so every
// binary (GUI, Hub, MaClawSrv, desktopd) can share exactly the same verdict.
package versioncheck

import (
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	// ProtocolVersion is the current machine<->service wire compatibility
	// version. Version 0 is reserved for components built before this field
	// existed. Bump it only when a wire/feature incompatibility is introduced;
	// ordinary release versions continue to be compared separately.
	ProtocolVersion = 1

	ComponentMaclawGUI = "maclaw-gui"
	ComponentMaclawSrv = "maclawsrv"
	ComponentDesktopd  = "desktopd"
	ComponentHub       = "maclaw-hub"
)

type Info struct {
	Component       string `json:"component"`
	Version         string `json:"version"`
	ProtocolVersion int    `json:"protocol_version"`
	Commit          string `json:"commit,omitempty"`
	BuiltAt         string `json:"built_at,omitempty"`
}

type Relation string

const (
	RelationUnknown      Relation = "unknown"
	RelationMatched      Relation = "matched"
	RelationClientBehind Relation = "client_behind" // server is newer; client runs with reduced capability
	RelationServerBehind Relation = "server_behind" // client is newer; administrator should upgrade the server
)

type Assessment struct {
	Relation                 Relation `json:"relation"`
	ClientVersion            string   `json:"client_version,omitempty"`
	ServerVersion            string   `json:"server_version,omitempty"`
	ClientProtocolVersion    int      `json:"client_protocol_version"`
	ServerProtocolVersion    int      `json:"server_protocol_version"`
	Degraded                 bool     `json:"degraded"`
	UpgradeServerRecommended bool     `json:"upgrade_server_recommended"`
	Detail                   string   `json:"detail,omitempty"`
}

// NewInfo normalizes one component's build metadata. Release builds receive
// their version through -ldflags. Development builds fall back to the Go VCS
// stamp when one is embedded, so even an unofficial binary still carries an
// internal, inspectable version instead of an empty string.
func NewInfo(component, version, commit, builtAt string, protocol int) Info {
	component = strings.TrimSpace(component)
	version = normalizeVersionText(version)
	commit = strings.TrimSpace(commit)
	if version == "" || strings.EqualFold(version, "dev") {
		if commit == "" {
			commit = embeddedVCSRevision()
		}
		if commit != "" {
			version = "dev+" + shortRevision(commit)
		} else {
			version = "dev"
		}
	}
	if protocol < 0 {
		protocol = 0
	}
	return Info{
		Component:       component,
		Version:         version,
		ProtocolVersion: protocol,
		Commit:          commit,
		BuiltAt:         strings.TrimSpace(builtAt),
	}
}

func normalizeVersionText(version string) string {
	version = strings.TrimSpace(version)
	if len(version) > 64 {
		version = version[:64]
	}
	return strings.Trim(version, "\x00\r\n\t")
}

var embeddedRevision atomic.Value // string; negative caching is represented by ""

func embeddedVCSRevision() string {
	if cached, ok := embeddedRevision.Load().(string); ok {
		return cached
	}
	revision := ""
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range bi.Settings {
			if setting.Key == "vcs.revision" {
				revision = setting.Value
				break
			}
		}
	}
	embeddedRevision.Store(revision)
	return revision
}

func shortRevision(revision string) string {
	revision = strings.TrimSpace(revision)
	if len(revision) > 12 {
		return revision[:12]
	}
	return revision
}

// Assess compares a client with the service it is talking to. The ordering
// rule is deliberately asymmetric:
//
//   - an older client may continue using a newer service, but only with the
//     capabilities its own build understands (degraded mode);
//   - a newer client talking to an older service must surface an upgrade
//     recommendation, because the client may already depend on server-side
//     capabilities the service cannot provide.
func Assess(client, server Info) Assessment {
	out := Assessment{
		Relation:              RelationUnknown,
		ClientVersion:         client.Version,
		ServerVersion:         server.Version,
		ClientProtocolVersion: client.ProtocolVersion,
		ServerProtocolVersion: server.ProtocolVersion,
	}
	switch {
	case client.ProtocolVersion > server.ProtocolVersion:
		out.Relation = RelationServerBehind
		out.UpgradeServerRecommended = true
		out.Detail = "client wire protocol is newer than the service"
		return out
	case client.ProtocolVersion < server.ProtocolVersion:
		out.Relation = RelationClientBehind
		out.Degraded = true
		out.Detail = "service wire protocol is newer than the client; newer capabilities are unavailable"
		return out
	}

	cmp, ok := CompareVersions(client.Version, server.Version)
	if !ok {
		out.Detail = "one or both components did not report a comparable version"
		return out
	}
	switch {
	case cmp < 0:
		out.Relation = RelationClientBehind
		out.Degraded = true
		out.Detail = "client version is older than the service; newer capabilities are unavailable"
	case cmp > 0:
		out.Relation = RelationServerBehind
		out.UpgradeServerRecommended = true
		out.Detail = "client version is newer than the service; upgrade the service"
	default:
		out.Relation = RelationMatched
	}
	return out
}

// CompareVersions compares dotted numeric release versions numerically.
// It accepts an optional leading v/V, a pre-release suffix, and build metadata.
// Missing numeric parts are treated as zero, so 8.5.1 predates 8.5.1.1.
//
// MaClawSrv used to expose the bare monotonic build number (for example
// "12758") while the GUI used the full release form ("8.5.1.12758"). When one
// side is a single number and the other has at least four parts, the single
// number is compared with the fourth part. This keeps already-deployed legacy
// binaries ordered correctly without manually editing their version strings.
func CompareVersions(a, b string) (int, bool) {
	a = normalizeVersionText(a)
	b = normalizeVersionText(b)
	if a == "" || b == "" {
		return 0, false
	}
	if a == b {
		return 0, true
	}
	pa, oka := parseNumericVersion(a)
	pb, okb := parseNumericVersion(b)
	if !oka || !okb {
		return 0, false
	}
	if len(pa) == 1 && len(pb) >= 4 {
		return compareInts(pa[0], pb[3]), true
	}
	if len(pb) == 1 && len(pa) >= 4 {
		return compareInts(pa[3], pb[0]), true
	}
	width := len(pa)
	if len(pb) > width {
		width = len(pb)
	}
	for i := 0; i < width; i++ {
		av, bv := 0, 0
		if i < len(pa) {
			av = pa[i]
		}
		if i < len(pb) {
			bv = pb[i]
		}
		if av < bv {
			return -1, true
		}
		if av > bv {
			return 1, true
		}
	}
	return 0, true
}

func compareInts(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func parseNumericVersion(v string) ([]int, bool) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	v = strings.SplitN(v, "+", 2)[0]
	v = strings.SplitN(v, "-", 2)[0]
	if v == "" {
		return nil, false
	}
	fields := strings.Split(v, ".")
	if len(fields) > 8 {
		return nil, false
	}
	out := make([]int, 0, len(fields))
	for _, field := range fields {
		if field == "" {
			return nil, false
		}
		for i := 0; i < len(field); i++ {
			if field[i] < '0' || field[i] > '9' {
				return nil, false
			}
		}
		n, err := strconv.Atoi(field)
		if err != nil {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

// Holder keeps one component's immutable-after-startup build metadata behind a
// lock, so the ldflags-injected values can be installed once at process start
// and read cheaply from any goroutine afterwards. desktopd and hub share this
// instead of carrying two copies of the same mutex-plus-snapshot boilerplate.
type Holder struct {
	mu        sync.RWMutex
	component string
	protocol  int
	info      Info
}

func NewHolder(component, version, commit, builtAt string, protocol int) *Holder {
	h := &Holder{component: component, protocol: protocol}
	h.info = NewInfo(component, version, commit, builtAt, protocol)
	return h
}

// Set replaces the build metadata. It is meant for process start; tests use it
// to simulate release binaries. Component identity and protocol version are
// fixed at construction — they describe the binary, not the build stamp.
func (h *Holder) Set(version, commit, builtAt string) {
	h.mu.Lock()
	h.info = NewInfo(h.component, version, commit, builtAt, h.protocol)
	h.mu.Unlock()
}

// Current returns a copy of the metadata; callers never race with Set.
func (h *Holder) Current() Info {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.info
}
