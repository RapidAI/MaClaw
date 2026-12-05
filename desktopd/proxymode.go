package desktopd

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// Desktop egress proxy modes. The mode is chosen per user desktop container
// and decided inside the bridge forward-proxy listener by the connection's
// source IP, so switching never changes the container's env (no rebuild, no
// browser restart, logins kept).
const (
	// ProxyModeProxy: everything goes through the upstream except the host's
	// DirectSuffixes (the behavior before modes existed).
	ProxyModeProxy = "proxy"
	// ProxyModeDirect: everything is dialed from this host.
	ProxyModeDirect = "direct"
	// ProxyModeSmart: mainland sites (cnrules.go) and DirectSuffixes are
	// dialed directly, everything else through the upstream.
	ProxyModeSmart = "smart"
	// DefaultProxyMode applies to users without a stored mode and to
	// connections whose source IP maps to no known desktop.
	DefaultProxyMode = ProxyModeSmart
)

// NormalizeProxyMode accepts proxy/direct/smart ("always" is an alias of
// proxy). An empty value returns "" (inherit the default).
func NormalizeProxyMode(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case ProxyModeProxy, "always":
		return ProxyModeProxy, nil
	case ProxyModeDirect:
		return ProxyModeDirect, nil
	case ProxyModeSmart:
		return ProxyModeSmart, nil
	}
	return "", fmt.Errorf("%w: proxy mode must be proxy, direct or smart", ErrInvalid)
}

// ContainerIPResolver lists the bridge IPs of running desktop containers,
// keyed by IP with the container name as value.
type ContainerIPResolver func(ctx context.Context) (map[string]string, error)

// proxyModeRefreshGap is how long a successful listing stays trusted, and
// how often an unknown or untrusted address may start another docker
// listing. lastRefresh throttles attempts, including ones that fail; a
// failed listing does not renew trust. A release this process did not see
// (dockerd restart, crash-restart) is picked up on the next lookup once the
// gap has elapsed. The duration is the reconciliation period; do not
// shorten it to chase one connection.
const proxyModeRefreshGap = 5 * time.Second

// proxyModeLookupTimeout bounds one docker listing. A forced reload after a
// move and an unknown-IP lookup share it. It is not the refresh gap.
const proxyModeLookupTimeout = 5 * time.Second

// ProxyModeStore keeps each desktop container's mode (persisted to
// stateDir/proxy_modes.json) and the source IP → container map the listener
// uses to find it.
type ProxyModeStore struct {
	path     string
	resolver ContainerIPResolver
	now      func() time.Time

	mu          sync.Mutex
	modes       map[string]string // container name → mode
	ips         map[string]string // source IP → container name (mode key)
	holders     map[string]string // source IP → container that held it
	lastRefresh time.Time         // last attempt start; throttles retries
	appliedAt   time.Time         // last time a listing was stored
	refreshGen  uint64            // started attempts
	appliedGen  uint64            // last attempt whose result was stored
	releaseSeq  uint64            // observed releases; stale listings must not undo them
	releasing   int               // open releases; listings must not apply
	proxies     []*ForwardProxy
}

type proxyModeFile struct {
	Modes map[string]string `json:"modes"`
}

// NewProxyModeStore loads stateDir/proxy_modes.json. An empty stateDir keeps
// modes in memory only.
func NewProxyModeStore(stateDir string, resolver ContainerIPResolver) *ProxyModeStore {
	s := &ProxyModeStore{resolver: resolver, now: time.Now, modes: map[string]string{}, ips: map[string]string{}}
	if strings.TrimSpace(stateDir) != "" {
		s.path = filepath.Join(stateDir, "proxy_modes.json")
		if raw, err := os.ReadFile(s.path); err == nil {
			var file proxyModeFile
			if err := json.Unmarshal(raw, &file); err != nil {
				log.Printf("[desktopd] proxy_modes.json unreadable, starting empty: %v", err)
			} else {
				for name, mode := range file.Modes {
					if m, err := NormalizeProxyMode(mode); err == nil && m != "" {
						s.modes[name] = m
					}
				}
			}
		}
	}
	return s
}

// attach registers a listener whose tunnels are closed when a mode changes.
func (s *ProxyModeStore) attach(p *ForwardProxy) {
	if s == nil || p == nil {
		return
	}
	s.mu.Lock()
	s.proxies = append(s.proxies, p)
	s.mu.Unlock()
}

// Mode reports the stored mode of one user's desktop, DefaultProxyMode when
// none is stored.
func (s *ProxyModeStore) Mode(tenantID, userID string) string {
	name := proxyModeContainer(tenantID, userID)
	if s == nil || name == "" {
		return DefaultProxyMode
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if mode := s.modes[name]; mode != "" {
		return mode
	}
	return DefaultProxyMode
}

// Set stores one user's mode and, when it changed, closes that desktop's open
// tunnels so keep-alive connections re-dial on the new route. It reports
// whether the mode changed.
func (s *ProxyModeStore) Set(ctx context.Context, tenantID, userID, mode string) (bool, error) {
	if s == nil {
		return false, fmt.Errorf("%w: proxy modes are not enabled on this host", ErrInvalid)
	}
	mode, err := NormalizeProxyMode(mode)
	if err != nil {
		return false, err
	}
	if mode == "" {
		mode = DefaultProxyMode
	}
	name := proxyModeContainer(tenantID, userID)
	if name == "" {
		return false, fmt.Errorf("%w: tenant_id and user_id are required", ErrInvalid)
	}
	s.mu.Lock()
	stored := s.modes[name]
	previous := stored
	if previous == "" {
		previous = DefaultProxyMode
	}
	if mode == DefaultProxyMode {
		delete(s.modes, name)
	} else {
		s.modes[name] = mode
	}
	err = s.persistLocked()
	if err != nil {
		if stored == "" {
			delete(s.modes, name)
		} else {
			s.modes[name] = stored
		}
		s.mu.Unlock()
		return false, err
	}
	s.mu.Unlock()
	if previous == mode {
		return false, nil
	}
	// The mode is already stored. The HTTP request that asked for the
	// switch often dies while docker is still listing; a cancelled listing
	// would keep the previous address owners and block the gap recheck, so
	// a recycled address would wear this user's new mode. When the last
	// successful listing is already older than the gap, those addresses may
	// have been handed to someone else, so a failed reload must not close
	// their tunnels.
	s.refreshForced(ctx)
	s.mu.Lock()
	if s.now().Sub(s.appliedAt) >= proxyModeRefreshGap {
		s.mu.Unlock()
		return true, nil
	}
	var ips []string
	for ip, container := range s.ips {
		if container == name {
			ips = append(ips, ip)
		}
	}
	proxies := append([]*ForwardProxy{}, s.proxies...)
	s.mu.Unlock()
	for _, p := range proxies {
		p.closeTunnelsFrom(ips)
	}
	return true, nil
}

func (s *ProxyModeStore) persistLocked() error {
	if s.path == "" {
		return nil
	}
	raw, err := json.MarshalIndent(proxyModeFile{Modes: s.modes}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// modeForIP resolves the mode for a connection's source IP. A listed
// address is trusted only while the last successful listing is inside
// proxyModeRefreshGap. A failed recheck does not extend that window, so a
// recycled address cannot keep the previous owner's mode for another gap.
// An address that is absent, or whose listing is already older than the
// gap, gets DefaultProxyMode.
func (s *ProxyModeStore) modeForIP(ip string) string {
	if s == nil || ip == "" {
		return DefaultProxyMode
	}
	s.mu.Lock()
	name, ok := s.ips[ip]
	trusted := ok && s.now().Sub(s.appliedAt) < proxyModeRefreshGap
	canRefresh := s.now().Sub(s.lastRefresh) >= proxyModeRefreshGap
	s.mu.Unlock()
	if !trusted && canRefresh {
		ctx, cancel := context.WithTimeout(context.Background(), proxyModeLookupTimeout)
		s.refresh(ctx, false)
		cancel()
		s.mu.Lock()
		name, ok = s.ips[ip]
		trusted = ok && s.now().Sub(s.appliedAt) < proxyModeRefreshGap
		s.mu.Unlock()
	}
	if !trusted {
		return DefaultProxyMode
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if mode := s.modes[name]; mode != "" {
		return mode
	}
	return DefaultProxyMode
}

// refresh reloads the IP map from docker. Unless forced it runs at most once
// per proxyModeRefreshGap. lastRefresh moves when the attempt starts, so a
// failure still throttles the next non-force listing. appliedAt moves only
// when this generation stores the map. A slower lookup that started earlier
// does not write over a newer one. A listing that started before a
// release, or while that release is still open, does not write the address back.
func (s *ProxyModeStore) refresh(ctx context.Context, force bool) {
	if s == nil || s.resolver == nil {
		return
	}
	s.mu.Lock()
	if !force && s.now().Sub(s.lastRefresh) < proxyModeRefreshGap {
		s.mu.Unlock()
		return
	}
	s.lastRefresh = s.now()
	s.refreshGen++
	gen := s.refreshGen
	released := s.releaseSeq
	s.mu.Unlock()
	ips, err := s.resolver(ctx)
	if err != nil {
		log.Printf("[desktopd] desktop IP lookup failed: %v", err)
		return
	}
	owners, holders := decodeProxyIPListing(ips)
	s.mu.Lock()
	if gen >= s.appliedGen && released == s.releaseSeq && s.releasing == 0 {
		s.ips = owners
		s.holders = holders
		s.appliedGen = gen
		s.appliedAt = s.now()
	}
	s.mu.Unlock()
}

// forgetHolder drops every address currently attributed to one container.
// The following listing may fail, and a listing already in flight may have
// started before the release; neither may keep this container's old address
// mapped to its owner. Addresses of other containers stay.
func (s *ProxyModeStore) forgetHolder(holder string) {
	if s == nil {
		return
	}
	holder = strings.TrimPrefix(strings.TrimSpace(holder), "/")
	if holder == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	deleted := false
	for ip, name := range s.holders {
		if name != holder {
			continue
		}
		delete(s.holders, ip)
		delete(s.ips, ip)
		deleted = true
	}
	if deleted {
		s.releaseSeq++
	}
}

// beginHolderRelease drops one container's addresses and holds listings
// closed until endHolderRelease. docker restart frees the address in the
// middle of the call, and a disconnect is followed by later steps; either
// way a listing in that window must not put the old address back.
func (s *ProxyModeStore) beginHolderRelease(holder string) {
	if s == nil {
		return
	}
	holder = strings.TrimPrefix(strings.TrimSpace(holder), "/")
	s.mu.Lock()
	defer s.mu.Unlock()
	if holder != "" {
		for ip, name := range s.holders {
			if name != holder {
				continue
			}
			delete(s.holders, ip)
			delete(s.ips, ip)
		}
	}
	s.releasing++
	s.releaseSeq++
}

// endHolderRelease lets a listing that starts after the releasing call
// store the map. Listings that started while it was open stay discarded.
func (s *ProxyModeStore) endHolderRelease() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.releasing == 0 {
		return
	}
	s.releasing--
	s.releaseSeq++
}

// refreshForced reloads the IP map even inside the gap. The listing is
// detached from the caller and capped at proxyModeLookupTimeout. A cancelled
// caller would otherwise fail the listing, leave the previous owners in
// place, and block modeForIP's gap recheck for one period.
func (s *ProxyModeStore) refreshForced(ctx context.Context) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), proxyModeLookupTimeout)
	defer cancel()
	s.refresh(refreshCtx, true)
}

// refreshIsolationProxyModes forces one IP-map reload after a container
// changes networks or gives its bridge address back. modeForIP trusts a
// mapped address only until proxyModeRefreshGap after the last successful
// listing, so a recycled address would keep the previous owner's mode until
// this runs or that gap passes.
// A nil store is a host with no proxy configured.
func (s *Service) refreshIsolationProxyModes(ctx context.Context) {
	if s == nil || s.ProxyModes == nil {
		return
	}
	s.ProxyModes.refreshForced(ctx)
}

// forgetProxyHolder drops one container's addresses from the proxy map
// before a listing. A nil store is a host with no proxy configured.
func (s *Service) forgetProxyHolder(name string) {
	if s == nil || s.ProxyModes == nil {
		return
	}
	s.ProxyModes.forgetHolder(name)
}

// beginProxyRelease opens a release for one container. It reports whether
// the store is holding listings closed.
func (s *Service) beginProxyRelease(name string) bool {
	if s == nil || s.ProxyModes == nil {
		return false
	}
	s.ProxyModes.beginHolderRelease(name)
	return true
}

// endProxyRelease closes the release opened by beginProxyRelease.
func (s *Service) endProxyRelease() {
	if s == nil || s.ProxyModes == nil {
		return
	}
	s.ProxyModes.endHolderRelease()
}

// removeRuntimeContainer deletes one proxy-mapped container. When the caller
// is already cancelled, the map is reloaded here: docker rm -f can free the
// address before this process observes that cancellation. A successful delete
// and a real docker error return without a reload; the caller reloads only
// after a delete it saw succeed.
func (s *Service) removeRuntimeContainer(ctx context.Context, name string) error {
	_, err := s.docker(ctx, "rm", "-f", name)
	// A missing container is already gone. A cancelled rm can still have
	// freed the address. A live docker error leaves the container in place.
	if err == nil || missingObject(err) || (ctx != nil && ctx.Err() != nil) {
		s.forgetProxyHolder(name)
	}
	if err != nil && ctx != nil && ctx.Err() != nil {
		s.refreshIsolationProxyModes(ctx)
	}
	return err
}

// proxyModeContainer names the container a (tenant, user) mode applies to. An
// isolated bot's desktop user lives in its owner's container, so the mode is
// the owner's.
func proxyModeContainer(tenantID, userID string) string {
	owner, _ := desktop.SplitDesktopUser(userID)
	return containerName(tenantID, owner)
}

// Snapshot lists stored non-default modes by container name (admin view).
func (s *ProxyModeStore) Snapshot() map[string]string {
	out := map[string]string{}
	if s == nil {
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.modes {
		out[k] = v
	}
	return out
}

// DesktopContainerIPs is the ContainerIPResolver backed by docker: every
// running desktop and its headless workspace, with each IP keyed to the
// owner's desktop container. The workspace shares that owner's network mode.
func (s *Service) DesktopContainerIPs(ctx context.Context) (map[string]string, error) {
	var ids []string
	for _, prefix := range []string{"maclaw-desktop-", workspacePrefix, "maclaw-redroid-"} {
		text, err := s.docker(ctx, "ps", "-q", "--filter", "name="+prefix)
		if err != nil {
			return nil, err
		}
		ids = append(ids, strings.Fields(text)...)
	}
	if len(ids) == 0 {
		return map[string]string{}, nil
	}
	// Labels let a redroid address map to the owner's desktop. A workspace
	// still maps by its name prefix. Old space-separated lines stay valid.
	// The holder is the container itself, so a later release can drop only
	// that container's addresses.
	args := append([]string{"inspect", "--format", `{{.Name}}|{{index .Config.Labels "maclaw.tenant"}}|{{index .Config.Labels "maclaw.user"}}{{range .NetworkSettings.Networks}} {{.IPAddress}}{{end}}`}, ids...)
	text, err := s.docker(ctx, args...)
	if err != nil {
		return nil, err
	}
	owners, holders := parseContainerIPRecords(text)
	return encodeProxyIPListing(owners, holders), nil
}

// ownerDesktopContainer is the desktop container a mode is stored under.
// A workspace (maclaw-work-<user key>) belongs to the same owner as
// maclaw-desktop-<user key>, so its traffic uses that mode.
func ownerDesktopContainer(name string) string {
	name = strings.TrimPrefix(name, "/")
	switch {
	case strings.HasPrefix(name, "maclaw-desktop-"):
		return name
	case strings.HasPrefix(name, workspacePrefix):
		key := strings.TrimPrefix(name, workspacePrefix)
		if key == "" || key == name {
			return ""
		}
		return "maclaw-desktop-" + key
	default:
		return ""
	}
}

func parseContainerIPs(text string) map[string]string {
	owners, _ := parseContainerIPRecords(text)
	return owners
}

// parseContainerIPRecords returns the mode key for each address and the
// container that was holding it. The mode key is the owner's desktop.
// The holder is this container's own name.
func parseContainerIPRecords(text string) (map[string]string, map[string]string) {
	owners := map[string]string{}
	holders := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.Contains(line, "|") {
			parseLabeledContainerIP(line, owners, holders)
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		holder := strings.TrimPrefix(parts[0], "/")
		name := ownerDesktopContainer(holder)
		if name == "" {
			continue
		}
		for _, ip := range parts[1:] {
			rememberContainerIP(owners, holders, ip, name, holder)
		}
	}
	return owners, holders
}

func rememberContainerIP(owners, holders map[string]string, ip, owner, holder string) {
	if owner == "" || net.ParseIP(ip) == nil {
		return
	}
	owners[ip] = owner
	if holder != "" {
		holders[ip] = holder
	}
}

// encodeProxyIPListing packs the mode key and the holding container into
// the resolver map. Listings that only know the mode key stay unchanged.
func encodeProxyIPListing(owners, holders map[string]string) map[string]string {
	out := map[string]string{}
	for ip, owner := range owners {
		if holder := holders[ip]; holder != "" {
			out[ip] = owner + "\x00" + holder
			continue
		}
		out[ip] = owner
	}
	return out
}

// decodeProxyIPListing splits a resolver result. A value without a holder
// is a mode key only.
func decodeProxyIPListing(raw map[string]string) (map[string]string, map[string]string) {
	owners := map[string]string{}
	holders := map[string]string{}
	for ip, value := range raw {
		owner, holder, ok := strings.Cut(value, "\x00")
		if owner == "" {
			continue
		}
		owners[ip] = owner
		if ok && holder != "" {
			holders[ip] = holder
		}
	}
	return owners, holders
}

// parseLabeledContainerIP reads name|tenant|user ip ip. Redroid rows map
// through the owner desktop. Desktop and workspace rows still use the name.
func parseLabeledContainerIP(line string, owners, holders map[string]string) {
	parts := strings.SplitN(line, "|", 3)
	if len(parts) < 3 {
		return
	}
	rawName := strings.TrimPrefix(strings.TrimSpace(parts[0]), "/")
	tenant := labelValue(parts[1])
	// index of a missing label prints nothing, then " <ip>". A workspace has
	// no maclaw.user, so that address must not be read as the user name.
	user, ips := splitLabelUserAndIPs(parts[2])
	var owner string
	if strings.HasPrefix(rawName, "maclaw-redroid-") {
		owner = redroidOwnerDesktop(tenant, user)
	} else {
		owner = ownerDesktopContainer(rawName)
	}
	for _, ip := range ips {
		rememberContainerIP(owners, holders, ip, owner, rawName)
	}
}

// splitLabelUserAndIPs separates the user label from the addresses the
// inspect template prints after it. A leading space means the label was
// empty. "<no value>" is docker's other spelling of a missing label.
func splitLabelUserAndIPs(tail string) (string, []string) {
	if strings.TrimSpace(tail) == "" {
		return "", nil
	}
	if strings.HasPrefix(tail, " ") {
		return "", strings.Fields(tail)
	}
	user, rest, ok := strings.Cut(tail, " ")
	if !ok {
		return labelValue(user), nil
	}
	return labelValue(user), strings.Fields(rest)
}

// redroidOwnerDesktop is the owner's Linux desktop for one phone. An empty
// user, or a user that is not a desktop id, stays unmapped so an unknown
// address keeps the default smart mode.
func redroidOwnerDesktop(tenant, user string) string {
	tenant = labelValue(tenant)
	user = labelValue(user)
	if tenant == "" || user == "" {
		return ""
	}
	owner, _ := desktop.SplitDesktopUser(user)
	if !desktop.ValidUserID(owner) {
		return ""
	}
	return containerName(tenant, owner)
}
