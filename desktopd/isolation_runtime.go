package desktopd

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// IsolationProxyStart is the anonymous forward proxy EnableUserIsolation
// binds when a desktop proxy URL is configured. An empty LegacyBind binds
// nothing and is not a startup failure.
type IsolationProxyStart struct {
	LegacyBind     string
	CanonicalURL   string
	Token          string
	Upstreams      *EgressSource
	DirectSuffixes []string
	ProxyURLSet    bool
}

// IsolationHealth is the isolation object on GET /v1/health. The flag-off
// process still reports it, with enabled false. Phase is off, migrating, or
// ready. PendingDetail names the containers still pending and why.
// RedroidPrivileged and BinderFSOK expose the phase-1 escape risk instead of
// letting an operator believe the network policy is a complete boundary.
type IsolationHealth struct {
	Enabled           bool              `json:"enabled"`
	Phase             string            `json:"phase,omitempty"`
	Pending           int               `json:"pending"`
	PendingDetail     map[string]string `json:"pending_detail,omitempty"`
	RollbackPending   int               `json:"rollback_pending"`
	LegacyListener    bool              `json:"legacy_listener"`
	RedroidPrivileged bool              `json:"redroid_privileged"`
	BinderFSOK        bool              `json:"binderfs_ok"`
}

func (s *Service) userIsolation() bool {
	return s != nil && s.UserIsolation
}

func (s *Service) isolationGateways() (linux, redroid string) {
	if s == nil {
		return "", ""
	}
	s.isolationMu.Lock()
	defer s.isolationMu.Unlock()
	return s.isolationGatewayLinux, s.isolationGatewayRedroid
}

func (s *Service) setIsolationGateways(linux, redroid string) {
	if s == nil {
		return
	}
	s.isolationMu.Lock()
	s.isolationGatewayLinux = linux
	s.isolationGatewayRedroid = redroid
	s.isolationMu.Unlock()
}

func (s *Service) iptablesBin() string {
	if s != nil && s.isolationIPTables != "" {
		return s.isolationIPTables
	}
	return "iptables"
}

func (s *Service) listenPort() string {
	if s == nil {
		return ""
	}
	s.isolationMu.Lock()
	defer s.isolationMu.Unlock()
	return s.isolationListenPort
}

// noteIsolationPending records one running container that still needs a
// move, a veth lock, or a proxy write. The lock is dropped before the
// proxy listener is touched. Rollback membership does not move that listener.
// While a sweep is active or its prefill is uncertain the listener stays
// open even before the first container is marked, so a successful operation
// on one container cannot close the old gateway while others still use it.
func (s *Service) noteIsolationPending(name string, pending bool) {
	s.noteIsolationPendingReason(name, pending, "")
}

// noteIsolationPendingReason is noteIsolationPending with a health detail
// reason. An empty reason on a new pending entry records "pending" so the
// health object always says why a name is still in the set.
func (s *Service) noteIsolationPendingReason(name string, pending bool, reason string) {
	if s == nil || name == "" {
		return
	}
	s.isolationMu.Lock()
	if s.isolationPending == nil {
		s.isolationPending = map[string]struct{}{}
	}
	if s.isolationPendingDetail == nil {
		s.isolationPendingDetail = map[string]string{}
	}
	if pending {
		s.isolationPending[name] = struct{}{}
		if reason != "" {
			s.isolationPendingDetail[name] = reason
		} else if s.isolationPendingDetail[name] == "" {
			s.isolationPendingDetail[name] = "pending"
		}
	} else {
		delete(s.isolationPending, name)
		delete(s.isolationPendingDetail, name)
		delete(s.isolationRetryNext, name)
		delete(s.isolationRetryAttempt, name)
	}
	proxy := s.isolationProxy
	legacy := s.isolationLegacyAddr
	s.isolationMu.Unlock()
	s.syncLegacyListener(proxy, legacy)
}

// effectivePendingLocked is the count used to decide the legacy listener.
// A running migration or an uncertain prefill counts as pending even when
// the explicit set is momentarily empty.
func (s *Service) effectivePendingLocked() int {
	n := len(s.isolationPending)
	if n == 0 && (s.isolationSweepActive || s.isolationPreseedUncertain) {
		return 1
	}
	return n
}

// isolationPhaseLocked derives off / migrating / ready.
func (s *Service) isolationPhaseLocked() string {
	if !s.UserIsolation {
		return "off"
	}
	if s.isolationSweepActive || s.isolationPreseedUncertain || len(s.isolationPending) > 0 {
		return "migrating"
	}
	return "ready"
}

func (s *Service) noteRollbackPending(name string, pending bool) {
	if s == nil || name == "" {
		return
	}
	s.isolationMu.Lock()
	defer s.isolationMu.Unlock()
	if s.isolationRollback == nil {
		s.isolationRollback = map[string]struct{}{}
	}
	if pending {
		s.isolationRollback[name] = struct{}{}
	} else {
		delete(s.isolationRollback, name)
	}
}

func (s *Service) noteMovePending(name string, pending bool) {
	if s.userIsolation() {
		s.noteIsolationPending(name, pending)
		return
	}
	s.noteRollbackPending(name, pending)
}

// noteMovePendingReason is noteMovePending with a health detail reason on
// the flag-on path. The rollback set has no detail.
func (s *Service) noteMovePendingReason(name string, pending bool, reason string) {
	if s.userIsolation() {
		s.noteIsolationPendingReason(name, pending, reason)
		return
	}
	s.noteRollbackPending(name, pending)
}

func (s *Service) isolationContains(name string) bool {
	if s == nil || name == "" {
		return false
	}
	s.isolationMu.Lock()
	defer s.isolationMu.Unlock()
	_, ok := s.isolationPending[name]
	return ok
}

func (s *Service) rollbackCount() int {
	if s == nil {
		return 0
	}
	s.isolationMu.Lock()
	defer s.isolationMu.Unlock()
	return len(s.isolationRollback)
}

// syncLegacyListener keeps the docker0 gateway socket only while the
// flag-on pending set is non-empty. A nil proxy or an empty legacy address
// is left alone. It does not call noteIsolationPending.
//
// The effective pending count is recomputed under isolationMu inside a
// dedicated serialized section. A caller's snapshot may already be stale:
// another goroutine can add a pending container between that snapshot and
// this call, and a stale zero must not close the socket the new container
// needs. Serializing here also keeps the check and the drop/add one step.
func (s *Service) syncLegacyListener(proxy *ForwardProxy, legacy string) {
	if s == nil || proxy == nil || legacy == "" {
		return
	}
	s.isolationLegacyMu.Lock()
	defer s.isolationLegacyMu.Unlock()
	s.isolationMu.Lock()
	pending := s.effectivePendingLocked()
	s.isolationMu.Unlock()
	want := IsolationLegacyListenerOpen(pending)
	if want {
		if !proxy.HasListener(legacy) {
			if err := proxy.AddListener(legacy); err != nil {
				log.Printf("[desktopd] isolation legacy listener: exit=%s %v", hostExitCode(err), err)
				return
			}
			log.Printf("[desktopd] isolation proxy legacy listener open pending=%d", pending)
		}
		s.isolationMu.Lock()
		s.isolationLegacyOpen = true
		s.isolationMu.Unlock()
		return
	}
	s.isolationMu.Lock()
	wasOpen := s.isolationLegacyOpen
	s.isolationMu.Unlock()
	proxy.DropListener(legacy)
	s.isolationMu.Lock()
	s.isolationLegacyOpen = false
	s.isolationMu.Unlock()
	if wasOpen {
		log.Printf("[desktopd] isolation proxy legacy listener closed")
	}
}

// NoteLegacyListener records the flag-off single listener for /v1/health.
func (s *Service) NoteLegacyListener(open bool) {
	if s == nil {
		return
	}
	s.isolationMu.Lock()
	s.isolationLegacyOpen = open
	s.isolationMu.Unlock()
}

// IsolationStatus is safe on a nil Service. Handler(nil) stays safe.
// The filesystem probe for binderfs runs outside isolationMu so /v1/health
// never holds the isolation lock across a stat.
func (s *Service) IsolationStatus() IsolationHealth {
	if s == nil {
		return IsolationHealth{}
	}
	s.isolationMu.Lock()
	var detail map[string]string
	if len(s.isolationPending) > 0 {
		detail = make(map[string]string, len(s.isolationPendingDetail))
		names := make([]string, 0, len(s.isolationPending))
		for name := range s.isolationPending {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			reason := s.isolationPendingDetail[name]
			if reason == "" {
				reason = "pending"
			}
			detail[name] = reason
		}
	}
	health := IsolationHealth{
		Enabled:           s.UserIsolation,
		Phase:             s.isolationPhaseLocked(),
		Pending:           len(s.isolationPending),
		PendingDetail:     detail,
		RollbackPending:   len(s.isolationRollback),
		LegacyListener:    s.isolationLegacyOpen,
		RedroidPrivileged: true,
	}
	s.isolationMu.Unlock()
	health.BinderFSOK = hostBinderFS()
	return health
}

// readHostNICs walks /sys/class/net. Tests replace it and restore it.
// A read failure is not a match: the caller stays pending.
var readHostNICs = defaultReadHostNICs

func defaultReadHostNICs() ([]HostNIC, error) {
	const dir = "/sys/class/net"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []HostNIC
	for _, ent := range entries {
		name := ent.Name()
		base := filepath.Join(dir, name)
		idx, err1 := readSysInt(filepath.Join(base, "ifindex"))
		link, err2 := readSysInt(filepath.Join(base, "iflink"))
		if err1 != nil || err2 != nil {
			continue
		}
		master := ""
		if target, err := os.Readlink(filepath.Join(base, "master")); err == nil {
			master = filepath.Base(target)
		}
		addr, _ := os.ReadFile(filepath.Join(base, "address"))
		out = append(out, HostNIC{
			Name:    name,
			IfIndex: idx,
			IfLink:  link,
			Master:  master,
			Address: strings.TrimSpace(string(addr)),
		})
	}
	return out, nil
}

func readSysInt(path string) (int, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(raw)))
}

// isolationVethInspectFormat renders pid|ip|mac|networks. The network lookup
// is guarded by with: NetworkSettings.Networks maps to pointers, and a
// missing key used to make text/template fail with a nil pointer error
// instead of returning an empty address plus the network list.
func isolationVethInspectFormat(network string) string {
	return `{{.State.Pid}}|{{with index .NetworkSettings.Networks "` + network + `"}}{{.IPAddress}}|{{.MacAddress}}{{else}}|{{end}}|{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}`
}

const isolationNetworksFormat = `{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}`

func (s *Service) containerNetworks(ctx context.Context, name string) []string {
	out, err := s.docker(ctx, "inspect", "--format", isolationNetworksFormat, name)
	if err != nil {
		return nil
	}
	return splitNetworkNames(out)
}

// lockBridgeVethSource pins the IPv4 source of one Linux veth. It does not
// set isolated, and it does not install an ARP rule.
func (s *Service) lockBridgeVethSource(ctx context.Context, name, network, bridgeDev string) error {
	return s.lockVeth(ctx, name, network, bridgeDev, false)
}

func (s *Service) lockRedroidVeth(ctx context.Context, name string) error {
	return s.lockVeth(ctx, name, IsolationBridgeRedroid, IsolationDevRedroid, true)
}

func (s *Service) lockVeth(ctx context.Context, name, network, bridgeDev string, redroid bool) error {
	_, err := s.lockVethDetail(ctx, name, network, bridgeDev, redroid)
	return err
}

// lockVethDetail is lockVeth and also returns the container's network names
// when the inspect template carried them (a five-field inspect from an older
// daemon leaves them unknown). The lock is idempotent: a signature already
// applied skips the redroid bridge link/fdb commands, while the source pin
// and ARP checks still run so a deleted rule is restored.
func (s *Service) lockVethDetail(ctx context.Context, name, network, bridgeDev string, redroid bool) ([]string, error) {
	out, err := s.docker(ctx, "inspect", "--format", isolationVethInspectFormat(network), name)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(strings.TrimSpace(out), "|")
	if len(parts) < 3 {
		return nil, fmt.Errorf("veth inspect: %s", strings.TrimSpace(out))
	}
	var networks []string
	if len(parts) > 3 {
		networks = splitNetworkNames(parts[3])
	}
	if len(networks) > 0 && !networkExact(networks, network) {
		return networks, fmt.Errorf("veth inspect: container not on %s", network)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || pid <= 0 {
		return networks, fmt.Errorf("veth inspect: pid %q", parts[0])
	}
	ip := strings.TrimSpace(parts[1])
	mac := strings.TrimSpace(parts[2])
	if ip == "" || (redroid && mac == "") {
		return networks, fmt.Errorf("veth inspect: missing address")
	}
	ifIndexText, err := s.hostCommand(ctx, "nsenter", "-t", strconv.Itoa(pid), "-n", "cat", "/sys/class/net/eth0/ifindex")
	if err != nil {
		return networks, err
	}
	ifIndex, err := strconv.Atoi(strings.TrimSpace(ifIndexText))
	if err != nil {
		return networks, fmt.Errorf("veth ifindex: %w", err)
	}
	nics, err := readHostNICs()
	if err != nil {
		return networks, err
	}
	veth, err := planUniqueVeth(nics, ifIndex, bridgeDev)
	if err != nil {
		return networks, err
	}
	sig := veth + "|" + ip + "|" + mac + "|" + strconv.Itoa(ifIndex)
	s.isolationVethMu.Lock()
	defer s.isolationVethMu.Unlock()
	s.isolationMu.Lock()
	prev := s.isolationVethLocked[name]
	s.isolationMu.Unlock()
	if redroid {
		if prev != sig {
			for _, argv := range IsolationRedroidLinkArgs(veth, mac) {
				if _, err := s.hostCommand(ctx, argv...); err != nil {
					return networks, err
				}
			}
		}
		arp := IsolationARPRules(s.isolationARP, veth, ip, mac)
		if len(arp) == 0 {
			return networks, fmt.Errorf("arp backend %q has no rules", s.isolationARP)
		}
		for _, argv := range arp {
			if err := s.runHostRule(ctx, argv); err != nil {
				return networks, err
			}
		}
	}
	for _, rule := range IsolationSourcePinRules(veth, ip) {
		if err := s.runHostRule(ctx, append([]string{s.iptablesBin()}, rule...)); err != nil {
			return networks, err
		}
	}
	s.isolationMu.Lock()
	if s.isolationVethLocked == nil {
		s.isolationVethLocked = map[string]string{}
	}
	s.isolationVethLocked[name] = sig
	s.isolationMu.Unlock()
	if s.rememberVethSignature(name, veth+" "+ip+" "+mac) {
		log.Printf("[desktopd] isolation veth container=%s veth=%s ip=%s mac=%s", name, veth, ip, mac)
	}
	return networks, nil
}

// rememberVethSignature reports whether this container's veth identity
// changed. The reconciler calls the lock every pass; only a new signature
// is logged.
func (s *Service) rememberVethSignature(name, sig string) bool {
	if s == nil || name == "" {
		return false
	}
	s.isolationMu.Lock()
	defer s.isolationMu.Unlock()
	if s.isolationVethSig == nil {
		s.isolationVethSig = map[string]string{}
	}
	if s.isolationVethSig[name] == sig {
		return false
	}
	s.isolationVethSig[name] = sig
	return true
}

// runHostRule skips -A when the same argv with -C already matches.
// -N "already exists" is not an error.
func (s *Service) runHostRule(ctx context.Context, argv []string) error {
	if len(argv) == 0 {
		return nil
	}
	// nft add rule has no -C. A second pass must not append the same ARP
	// expression every time the reconciler repairs a veth.
	if s.nftRulePresent(ctx, argv) {
		return nil
	}
	check := append([]string(nil), argv...)
	rewritten := false
	for i, tok := range check {
		if tok == "-A" {
			check[i] = "-C"
			rewritten = true
			break
		}
	}
	if rewritten {
		if _, err := s.hostCommand(ctx, check...); err == nil {
			return nil
		}
	}
	_, err := s.hostCommand(ctx, argv...)
	if err != nil && isolationRuleExists(err) {
		return nil
	}
	return err
}

// nftRulePresent is true when argv is `nft add rule` and that chain already
// contains the same expression. nft list quotes interface names; the compare
// ignores quotes and repeated spaces. A failed list is not "present": the
// caller still tries the add.
func (s *Service) nftRulePresent(ctx context.Context, argv []string) bool {
	if len(argv) < 7 || argv[0] != "nft" || argv[1] != "add" || argv[2] != "rule" {
		return false
	}
	want := normalizeRuleText(strings.Join(argv[6:], " "))
	if want == "" {
		return false
	}
	out, err := s.hostCommand(ctx, "nft", "list", "chain", argv[3], argv[4], argv[5])
	if err != nil {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(normalizeRuleText(line), want) {
			return true
		}
	}
	return false
}

func normalizeRuleText(text string) string {
	text = strings.ReplaceAll(text, `"`, "")
	text = strings.ReplaceAll(text, "'", "")
	return strings.Join(strings.Fields(text), " ")
}

func (s *Service) runHostIgnoreExists(ctx context.Context, argv []string) error {
	_, err := s.hostCommand(ctx, argv...)
	if err == nil || isolationRuleExists(err) {
		return nil
	}
	return err
}

func isolationRuleExists(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "already exists") || strings.Contains(text, "file exists")
}

// placeRunningRedroid follows NextRedroidStep. Connect the target network
// before any other network is disconnected. A stopped phone is never
// restarted and is never a pending member. The proxy write waits for the
// four facts. A membership change or a docker restart reloads the proxy
// map once: at wait-boot, before the long boot, or on return if the move
// stops earlier. A disconnect that frees an address, and a docker restart
// whose stop half frees it before the call returns, open a release first.
// That phone's addresses drop immediately, and a listing cannot put them
// back until the release closes at the reload. A cancelled disconnect
// counts as a release. A real disconnect error leaves the address in place
// and does not open one. Connecting a network does not either. An
// already-exact phone whose published port is current only locks and does
// not refresh.
func (s *Service) placeRunningRedroid(ctx context.Context, name, adbPort, publishBind, target, gateway string, wantLock, running bool, kind desktop.RedroidDeviceKind, orient desktop.RedroidOrientation) error {
	port, _ := strconv.Atoi(strings.TrimSpace(adbPort))
	obs := RedroidObs{
		Networks: s.containerNetworks(ctx, name),
		Target:   strings.TrimSpace(target),
		Running:  running,
		WantLock: wantLock,
	}
	// Stays set until the map is reloaded. wait-boot clears it so the boot
	// wait is not spent on a freed address. An earlier return (stopped
	// phone, lock or disconnect failure) reloads from this defer.
	moved := false
	releaseOpen := false
	noteRelease := func() {
		if releaseOpen {
			return
		}
		releaseOpen = s.beginProxyRelease(name)
	}
	finishRelease := func() {
		if !releaseOpen {
			return
		}
		s.endProxyRelease()
		releaseOpen = false
	}
	defer func() {
		finishRelease()
		if moved {
			s.refreshIsolationProxyModes(ctx)
		}
	}()
	for step := 0; step < 20; step++ {
		switch NextRedroidStep(obs) {
		case "connect-target":
			log.Printf("[desktopd] isolation redroid %s connect %s", name, obs.Target)
			if _, err := s.docker(ctx, "network", "connect", obs.Target, name); err != nil {
				log.Printf("[desktopd] isolation redroid %s connect %s: %v", name, obs.Target, err)
				if running {
					s.noteMovePendingReason(name, true, "network connect failed")
				}
				return err
			}
			moved = true
			obs.Networks = s.containerNetworks(ctx, name)
		case "disconnect-other":
			for _, netName := range append([]string(nil), obs.Networks...) {
				if netName == obs.Target {
					continue
				}
				log.Printf("[desktopd] isolation redroid %s disconnect %s", name, netName)
				if _, err := s.docker(ctx, "network", "disconnect", netName, name); err != nil {
					log.Printf("[desktopd] isolation redroid %s disconnect %s: %v", name, netName, err)
					// The daemon can drop this network, and free its address,
					// before this process observes the caller cancel. A real
					// docker error leaves the address in place.
					if ctx != nil && ctx.Err() != nil {
						moved = true
						noteRelease()
					}
					if running {
						s.noteMovePendingReason(name, true, "network disconnect failed")
					}
					return err
				}
				moved = true
				noteRelease()
			}
			obs.Networks = s.containerNetworks(ctx, name)
		case "stopped-done":
			s.noteMovePending(name, false)
			return nil
		case "lock-veth":
			var err error
			if obs.Target == IsolationBridgeRedroid {
				err = s.lockRedroidVeth(ctx, name)
			} else {
				err = s.lockBridgeVethSource(ctx, name, obs.Target, isolationBridgeDevice(obs.Target))
			}
			obs.VethChecked = true
			obs.VethOK = err == nil
			if err != nil {
				s.noteMovePendingReason(name, true, "veth lock failed")
				return err
			}
		case "check-mapping":
			portText, _ := s.docker(ctx, "port", name)
			obs.MappingStale = mappingStale(portText, publishBind, running)
			obs.RestartChecked = true
		case "docker-restart":
			// The stop half releases the bridge address before start
			// returns. Drop it before the call. Listings stay closed until
			// the reload, including when the call returns an error.
			noteRelease()
			if _, err := s.docker(ctx, "restart", name); err != nil {
				moved = true
				s.noteMovePendingReason(name, true, "docker restart failed")
				return err
			}
			// wait-boot reloads once, then clears this, so the defer does
			// not reload again after the boot.
			moved = true
			obs.Restarted = true
			obs.VethChecked = false
		case "wait-boot":
			// Membership is already final, and a restart has already
			// happened. Close the release and reload before the boot wait
			// so a freed address is not still mapped for that whole wait.
			if moved {
				finishRelease()
				s.refreshIsolationProxyModes(ctx)
				moved = false
			}
			if err := s.waitRedroidBoot(ctx, desktop.RedroidResolved{Container: name, ADBPort: port, Kind: kind, Orient: orient}); err != nil {
				s.noteMovePendingReason(name, true, "redroid boot wait failed")
				return err
			}
			obs.BootDone = true
		case "check-facts":
			s.readRedroidFacts(ctx, name, port, obs.Target, gateway, &obs)
		case "write-proxy":
			if err := s.applyRedroidProxy(ctx, port); err != nil {
				log.Printf("[desktopd] isolation redroid %s applyRedroidProxy: %v", name, err)
				s.noteMovePendingReason(name, true, "proxy write failed")
				return err
			}
			log.Printf("[desktopd] isolation redroid %s applyRedroidProxy ok", name)
			obs.ProxyWritten = true
		case "pending":
			s.noteMovePendingReason(name, true, "redroid facts incomplete")
			return fmt.Errorf("%w: isolation pending %s", ErrDocker, name)
		case "clear-pending":
			s.noteMovePending(name, false)
			return nil
		default:
			s.noteMovePendingReason(name, true, "redroid move incomplete")
			return fmt.Errorf("%w: isolation pending %s", ErrDocker, name)
		}
	}
	s.noteMovePendingReason(name, true, "redroid move exceeded step budget")
	return fmt.Errorf("%w: isolation move exceeded its step budget", ErrDocker)
}

func (s *Service) readRedroidFacts(ctx context.Context, name string, port int, target, gateway string, obs *RedroidObs) {
	nets := s.containerNetworks(ctx, name)
	obs.FactNetwork = networkExact(nets, target)
	portText, _ := s.docker(ctx, "port", name)
	obs.FactPort = portShowsADB(portText)
	factCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	out, err := s.hostCommand(factCtx, desktop.RedroidADBConnectArgs(port)...)
	cancel()
	obs.FactConnect = err == nil && redroidConnectOK(out)
	route, routeErr := s.hostCommand(ctx, desktop.RedroidADBArgs(port, "shell", "ip", "route")...)
	obs.FactRoute = routeErr == nil && gateway != "" && strings.Contains(route, gateway)
	obs.FactsChecked = true
}

func isolationBridgeDevice(network string) string {
	switch network {
	case IsolationBridgeDesktops:
		return IsolationDevDesktops
	case IsolationBridgeRedroid:
		return IsolationDevRedroid
	default:
		return "docker0"
	}
}

// finishRedroidIsolation is the flag-on open path. The proxy is written
// only after the four facts. F-Droid and the keyboard wait until pending
// is clear. The flag-off open still uses connectRedroidADB.
func (s *Service) finishRedroidIsolation(ctx context.Context, resolved desktop.RedroidResolved) error {
	bind, err := s.publishBind()
	if err != nil {
		return err
	}
	_, gw := s.isolationGateways()
	if err := s.placeRunningRedroid(ctx, resolved.Container, strconv.Itoa(resolved.ADBPort), bind, IsolationBridgeRedroid, gw, true, true, resolved.Kind, resolved.Orient); err != nil {
		return err
	}
	if s.isolationContains(resolved.Container) {
		return fmt.Errorf("%w: redroid isolation still pending", ErrDocker)
	}
	s.scheduleRedroidFDroid(resolved.ADBPort)
	s.scheduleRedroidADBKeyboard(resolved.ADBPort)
	s.scheduleRedroidBrowser(resolved.ADBPort)
	return nil
}

const isolationDesktopPSFormat = `{{.Names}}\t{{.Label "maclaw.tenant"}}\t{{.Label "maclaw.user"}}\t{{.Label "maclaw.memory"}}\t{{.Label "maclaw.cpus"}}\t{{.Label "maclaw.shm"}}\t{{.Label "` + desktop.ImageLabel + `"}}`

const isolationWorkspacePSFormat = `{{.Names}}\t{{.Label "maclaw.work.tenant"}}\t{{.Label "maclaw.work.user"}}\t{{.Label "maclaw.work.image"}}`

const isolationRedroidPSFormat = `{{.Names}}\t{{.State}}\t{{.Label "maclaw.tenant"}}\t{{.Label "maclaw.user"}}\t{{.Label "` + desktop.RedroidADBPortLabel + `"}}\t{{.Label "` + desktop.RedroidDeviceLabel + `"}}\t{{.Label "` + desktop.RedroidOrientationLabel + `"}}`

func (s *Service) sweepIsolation(ctx context.Context) {
	log.Printf("[desktopd] isolation sweep start")
	okDesktops := s.sweepRunningDesktops(ctx)
	okWorkspaces := s.sweepRunningWorkspaces(ctx)
	okRedroids := s.sweepRunningRedroids(ctx)
	if !s.userIsolation() {
		return
	}
	s.isolationMu.Lock()
	if okDesktops && okWorkspaces && okRedroids {
		s.isolationPreseedUncertain = false
	}
	proxy := s.isolationProxy
	legacy := s.isolationLegacyAddr
	s.isolationMu.Unlock()
	s.syncLegacyListener(proxy, legacy)
}

func (s *Service) sweepRunningDesktops(ctx context.Context) bool {
	text, err := s.docker(ctx, "ps", "--filter", "name=^maclaw-desktop-", "--format", isolationDesktopPSFormat)
	if err != nil {
		log.Printf("[desktopd] isolation desktop sweep: %v", err)
		return false
	}
	for _, fields := range isolationPSRows(text) {
		if len(fields) < 7 {
			continue
		}
		name := fields[0]
		spec := Spec{
			TenantID: labelValue(fields[1]),
			UserID:   labelValue(fields[2]),
			Memory:   labelValue(fields[3]),
			CPUs:     labelValue(fields[4]),
			ShmSize:  labelValue(fields[5]),
			Image:    labelValue(fields[6]),
		}
		if err := s.withUserContext(ctx, spec.TenantID, spec.UserID, func() error {
			s.sweepRecreateRunningDesktop(ctx, name, spec)
			return nil
		}); err != nil {
			log.Printf("[desktopd] isolation desktop %s: %v", name, err)
		}
		s.logSweepUser(spec.UserID)
	}
	return true
}

// sweepRecreateRunningDesktop replaces one desktop that is already running.
// A stopped desktop is not started and is not pending. The wake gate stays
// on for every other create.
func (s *Service) sweepRecreateRunningDesktop(ctx context.Context, name string, spec Spec) {
	current, err := s.inspect(ctx, name)
	if err != nil || !current.Exists || !current.Running {
		s.noteMovePending(name, false)
		return
	}
	spec, err = normalize(spec)
	if err != nil {
		log.Printf("[desktopd] isolation desktop %s: %v", name, err)
		return
	}
	if s.recreateReason(current, spec) == "" {
		if s.userIsolation() {
			if lockErr := s.lockBridgeVethSource(ctx, name, IsolationBridgeDesktops, IsolationDevDesktops); lockErr != nil {
				log.Printf("[desktopd] source lock %s: %v", name, lockErr)
				s.noteIsolationPendingReason(name, true, "veth lock failed")
			} else {
				s.noteIsolationPending(name, false)
			}
		} else {
			s.noteRollbackPending(name, false)
		}
		return
	}
	spec.sweepRunningRecreate = true
	if _, err := s.createUnlocked(ctx, spec); err != nil {
		log.Printf("[desktopd] isolation recreate %s: %v", name, err)
		s.noteMovePendingReason(name, true, "recreate failed")
		return
	}
	// createUnlocked already refreshed when it removed the old container.
	if !s.userIsolation() {
		s.noteRollbackPending(name, false)
	}
}

func (s *Service) sweepRunningWorkspaces(ctx context.Context) bool {
	text, err := s.docker(ctx, "ps", "--filter", "name=^"+workspacePrefix, "--format", isolationWorkspacePSFormat)
	if err != nil {
		log.Printf("[desktopd] isolation workspace sweep: %v", err)
		return false
	}
	for _, fields := range isolationPSRows(text) {
		if len(fields) < 4 {
			continue
		}
		name, tenant, user := fields[0], labelValue(fields[1]), labelValue(fields[2])
		image := labelValue(fields[3])
		if !s.userIsolation() {
			if IsolationNetworkReason(false, s.containerNetworks(ctx, name)) != IsolationReasonLeaveDesktops {
				s.noteRollbackPending(name, false)
				s.logSweepUser(user)
				continue
			}
		}
		spec := Spec{TenantID: tenant, UserID: user, Image: image, Memory: desktop.DefaultMemory, CPUs: desktop.DefaultCPUs, ShmSize: desktop.DefaultShmSize}
		if err := s.withUserContext(ctx, tenant, user, func() error {
			_, err := s.ensureWorkspace(ctx, spec)
			return err
		}); err != nil {
			log.Printf("[desktopd] isolation workspace %s: %v", name, err)
			s.noteMovePendingReason(name, true, "workspace recreate failed")
			s.logSweepUser(user)
			continue
		}
		if !s.userIsolation() {
			s.noteRollbackPending(name, false)
		}
		s.logSweepUser(user)
	}
	return true
}

func (s *Service) sweepRunningRedroids(ctx context.Context) bool {
	// ps -a includes stopped phones. A stopped container is moved onto the
	// target network and is not started; docker start stays on the open path,
	// after this connect.
	text, err := s.docker(ctx, "ps", "-a", "--filter", "name=^maclaw-redroid-", "--format", isolationRedroidPSFormat)
	if err != nil {
		log.Printf("[desktopd] isolation redroid sweep: %v", err)
		return false
	}
	target := IsolationBridgeRedroid
	wantLock := true
	_, gateway := s.isolationGateways()
	if !s.userIsolation() {
		target = IsolationDefaultBridge
		wantLock = false
		gateway = s.defaultBridgeGateway(ctx)
	}
	bind := ""
	if parsed, err := s.publishBind(); err == nil {
		bind = parsed
	}
	for _, fields := range isolationPSRows(text) {
		if len(fields) < 5 {
			continue
		}
		name := fields[0]
		state := strings.ToLower(strings.TrimSpace(fields[1]))
		switch state {
		case "removing", "dead":
			continue
		}
		tenant := labelValue(fields[2])
		user := labelValue(fields[3])
		adbPort := labelValue(fields[4])
		var kind desktop.RedroidDeviceKind
		var orient desktop.RedroidOrientation
		if len(fields) > 5 {
			kind = desktop.RedroidDeviceKind(labelValue(fields[5]))
		}
		if len(fields) > 6 {
			orient = desktop.RedroidOrientation(labelValue(fields[6]))
		}
		running := state == "running"
		if err := s.withUserContext(ctx, tenant, user, func() error {
			return s.placeRunningRedroid(ctx, name, adbPort, bind, target, gateway, wantLock, running, kind, orient)
		}); err != nil {
			log.Printf("[desktopd] isolation redroid %s: %v", name, err)
		}
		s.logSweepUser(user)
	}
	return true
}

func isolationPSRows(text string) [][]string {
	var rows [][]string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		fields[0] = strings.TrimPrefix(strings.TrimSpace(fields[0]), "/")
		rows = append(rows, fields)
	}
	return rows
}

func (s *Service) defaultBridgeGateway(ctx context.Context) string {
	out, err := s.docker(ctx, "network", "inspect", "--format", isolationBridgeInspectFormat, IsolationDefaultBridge)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.TrimSpace(out), "|")
	if len(parts) < 5 {
		return ""
	}
	return strings.TrimSpace(parts[4])
}

// missingNetwork is true only for a Docker "no such network" result.
// "executable file not found" contains "not found" and is not a missing network.
func missingNetwork(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	if strings.Contains(text, "executable") {
		return false
	}
	if strings.Contains(text, "no such network") || strings.Contains(text, "no such object") {
		return true
	}
	return strings.Contains(text, "not found") && strings.Contains(text, "network")
}

func (s *Service) isolationNetworkState(ctx context.Context, name string) (missing bool, err error) {
	_, err = s.docker(ctx, "network", "inspect", name)
	if err == nil {
		return false, nil
	}
	if missingNetwork(err) {
		return true, nil
	}
	return false, err
}

// SweepIsolationRollback runs on a flag-off start. Both isolation bridges
// missing means this host never enabled the flag; do not touch iptables.
// Docker missing is logged and is not fatal. Rules stay while any container
// is still on an isolation bridge.
func (s *Service) SweepIsolationRollback(ctx context.Context) {
	if s == nil || s.userIsolation() {
		return
	}
	log.Printf("[desktopd] user isolation off")
	linuxMissing, linuxErr := s.isolationNetworkState(ctx, IsolationBridgeDesktops)
	redroidMissing, redroidErr := s.isolationNetworkState(ctx, IsolationBridgeRedroid)
	if linuxErr != nil || redroidErr != nil {
		log.Printf("[desktopd] isolation rollback skipped: %v", firstErr(linuxErr, redroidErr))
		return
	}
	if linuxMissing && redroidMissing {
		// Both bridges missing does not mean the firewall is clean: an
		// interrupted enable can leave our chains or jumps behind without a
		// bridge. Remove only rules that are ours.
		if s.isolationFirewallResidual(ctx) {
			log.Printf("[desktopd] isolation rollback residual rules found")
			s.removeIsolationFirewall(ctx)
		}
		return
	}
	s.sweepIsolation(ctx)
	if s.rollbackCount() == 0 {
		s.removeIsolationFirewall(ctx)
	}
}

// isolationFirewallResidual reports whether any owned chain or jump is still
// present. A failed list is not evidence of a residual rule.
func (s *Service) isolationFirewallResidual(ctx context.Context) bool {
	bin := s.iptablesBin()
	checks := []struct {
		argv []string
		want string
	}{
		{[]string{bin, "-t", "filter", "-S", IsolationChainInput}, ""},
		{[]string{bin, "-t", "filter", "-S", IsolationChainFilter}, ""},
		{[]string{bin, "-t", "raw", "-S", IsolationChainRaw}, ""},
		{[]string{"ip6tables", "-t", "filter", "-S", IsolationChainIP6}, ""},
		{[]string{bin, "-t", "filter", "-S", "INPUT"}, "-j " + IsolationChainInput},
		{[]string{bin, "-t", "filter", "-S", "DOCKER-USER"}, "-j " + IsolationChainFilter},
		{[]string{bin, "-t", "raw", "-S", "PREROUTING"}, "-j " + IsolationChainRaw},
		{[]string{"ip6tables", "-t", "filter", "-S", "DOCKER-USER"}, "-j " + IsolationChainIP6},
	}
	for _, c := range checks {
		out, err := s.hostCommand(ctx, c.argv...)
		if err != nil {
			continue
		}
		if c.want == "" {
			// A successful "iptables -S <chain>" on a missing chain errors;
			// an empty successful output is not treated as a residual chain
			// (tests and wrappers may return empty output on success).
			if strings.TrimSpace(out) != "" {
				return true
			}
			continue
		}
		if strings.Contains(out, c.want) {
			return true
		}
	}
	if out, err := s.hostCommand(ctx, "ebtables", "-t", "nat", "-L", "PREROUTING", "--Lx"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if ebtablesOwnARPDrop(strings.Fields(line)) {
				return true
			}
		}
	}
	if out, err := s.hostCommand(ctx, "nft", "-a", "list", "chain", "bridge", "maclaw", "prerouting"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if _, ok := nftOwnARPHandle(line); ok {
				return true
			}
		}
	}
	return false
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) removeIsolationFirewall(ctx context.Context) {
	bin := s.iptablesBin()
	ip6Dump, ip6Err := s.hostCommand(ctx, "ip6tables", "-S", "DOCKER-USER")
	// A failed list is not "Docker has no other rules". Keep FORWARD.
	dropForward := ip6Err == nil && isolationIP6ForwardJumpShouldDrop(ip6Dump)
	ebtablesListing, ebtErr := s.hostCommand(ctx, "ebtables", "-t", "nat", "-L", "PREROUTING", "--Lx")
	if ebtErr != nil {
		ebtablesListing = ""
	}
	nftListing, nftErr := s.hostCommand(ctx, "nft", "-a", "list", "chain", "bridge", "maclaw", "prerouting")
	if nftErr != nil {
		nftListing = ""
	}
	commands := isolationRollbackFirewallArgs(bin, dropForward, ebtablesListing, nftListing)
	arpDeleted := 0
	for _, argv := range commands {
		if len(argv) > 0 && (argv[0] == "ebtables" || argv[0] == "nft") {
			arpDeleted++
		}
		_, _ = s.hostCommand(ctx, argv...)
	}
	log.Printf("[desktopd] isolation rollback rules forward_jump_removed=%t arp_deleted=%d", dropForward, arpDeleted)
}

// EnableUserIsolation builds the two bridges and the firewall, starts the
// listeners and prefills pending, then sweeps already-running containers in
// the background so /v1/health and the API stay reachable. A probe failure
// returns before any jump is inserted. On a failure it removes only the two
// bridges it created in this call and rolls back the firewall it attempted to
// install. Phase 1 does not chown and does not add no-new-privileges. Redroid
// stays privileged until binderfs; the network policy holds only before that
// escape.
func (s *Service) EnableUserIsolation(ctx context.Context, opt IsolationProxyStart) error {
	if s == nil {
		return fmt.Errorf("user isolation refused: nil service")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// A failed enable must still be able to remove the bridges and rules it
	// created when the caller's context was cancelled or timed out. The
	// rollback context keeps values and the deadline budget but drops the
	// caller's cancellation.
	rollbackCtx, cancelRollback := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancelRollback()
	check := IsolationEnableCheck{PublishBind: s.PublishBind, ProxyURLSet: opt.ProxyURLSet}
	var createdBridges []string
	removeCreatedBridges := func() {
		for _, name := range createdBridges {
			if _, err := s.docker(rollbackCtx, "network", "rm", name); err != nil {
				log.Printf("[desktopd] isolation cleanup bridge %s: %v", name, err)
			}
		}
	}
	for _, mod := range IsolationRequiredModules {
		if mod == "br_netfilter" {
			continue
		}
		if _, err := s.hostCommand(ctx, "modprobe", mod); err != nil && check.ModulesErr == nil {
			check.ModulesErr = fmt.Errorf("modprobe %s: %w", mod, err)
		}
	}
	gwL, driftL, createdL, errL := s.ensureIsolationBridgeTracked(ctx, IsolationBridgeDesktops, IsolationDevDesktops)
	if createdL {
		createdBridges = append(createdBridges, IsolationBridgeDesktops)
	}
	gwR, driftR, createdR, errR := s.ensureIsolationBridgeTracked(ctx, IsolationBridgeRedroid, IsolationDevRedroid)
	if createdR {
		createdBridges = append(createdBridges, IsolationBridgeRedroid)
	}
	if errL != nil || errR != nil {
		check.BridgeMissing = true
		check.BridgeCreateErr = firstErr(errL, errR)
	}
	check.BridgeOptionDrift = driftL || driftR
	check.GatewayLinux = gwL
	check.GatewayRedroid = gwR

	bin, missing, mismatch := s.probeIPv4Backend(ctx)
	check.IPv4BackendMissing = missing
	check.IPv4BackendMismatch = mismatch
	if bin != "" {
		s.isolationIPTables = bin
	}
	if _, err := s.hostCommand(ctx, "modprobe", "br_netfilter"); err != nil {
		check.BRNetfilterErr = err
	}
	if _, err := s.hostCommand(ctx, "sysctl", "-w", "net.bridge.bridge-nf-call-ip6tables=1"); err != nil {
		check.IP6JumpErr = err
	}
	for _, dev := range []string{IsolationDevDesktops, IsolationDevRedroid} {
		if _, err := s.hostCommand(ctx, IsolationBridgeSysctlArgs(dev)...); err != nil {
			check.BridgeSysctlErr = err
		}
	}
	backend, arpMissing := s.prepareARPBackend(ctx)
	check.ARPBackendsMissing = arpMissing
	if backend != "" {
		s.isolationARP = backend
	}
	if err := IsolationEnableFatal(check); err != nil {
		removeCreatedBridges()
		return err
	}
	log.Printf("[desktopd] isolation backend %s DOCKER-USER visible", s.iptablesBin())
	s.setIsolationGateways(gwL, gwR)
	if opt.ProxyURLSet {
		s.isolationMu.Lock()
		s.isolationListenPort = configuredProxyPortOrEmpty(opt.CanonicalURL)
		s.isolationMu.Unlock()
	}
	// Only roll back firewall rules when this attempt did not find our rules
	// already installed: an upgrade restart that fails midway must not delete
	// the firewall the previously running isolation process installed.
	hadFirewall := s.isolationFirewallResidual(rollbackCtx)
	if err := s.installIsolationRules(ctx); err != nil {
		log.Printf("[desktopd] isolation rules install failed exit=%s", hostExitCode(err))
		if strings.Contains(err.Error(), "ip6tables") {
			check.IP6JumpErr = err
		} else if strings.Contains(err.Error(), "sysctl") || strings.Contains(err.Error(), "br_netfilter") {
			check.BridgeSysctlErr = err
		} else {
			check.RuleInstallErr = err
		}
		if !hadFirewall {
			s.removeIsolationFirewall(rollbackCtx)
		}
		removeCreatedBridges()
		return IsolationEnableFatal(check)
	}
	desired := IsolationDesiredObservation(s.iptablesBin(), gwL, gwR, s.listenPort())
	s.isolationMu.Lock()
	s.isolationRuleSum = IsolationRuleChecksum(desired)
	s.isolationMu.Unlock()
	log.Printf("[desktopd] isolation rules installed count=%d", isolationDesiredRuleCount(desired))
	if err := s.ensureIsolationBootPersistence(); err != nil {
		log.Printf("[desktopd] %v", err)
	}
	if opt.ProxyURLSet {
		if err := s.startIsolationProxy(ctx, opt); err != nil {
			check.ListenerErr = err
			if !hadFirewall {
				s.removeIsolationFirewall(rollbackCtx)
			}
			removeCreatedBridges()
			return IsolationEnableFatal(check)
		}
	}
	s.preseedIsolationPending(ctx)
	s.startIsolationSweep(ctx)
	s.StartIsolationReconciler(ctx, 20*time.Second)
	s.startIsolationPendingRetry(ctx, 60*time.Second)
	log.Printf("[desktopd] user isolation enabled; redroid stays privileged until binderfs, so network policy holds only before a privileged escape")
	return nil
}

func configuredProxyPortOrEmpty(raw string) string {
	port, ok := configuredProxyPort(raw)
	if !ok {
		return ""
	}
	return port
}

func (s *Service) ensureIsolationBridge(ctx context.Context, name, device string) (gateway string, drift bool, err error) {
	gateway, drift, _, err = s.ensureIsolationBridgeTracked(ctx, name, device)
	return gateway, drift, err
}

// ensureIsolationBridgeTracked also reports whether this call created the
// bridge, so a later enable failure removes only what it created.
func (s *Service) ensureIsolationBridgeTracked(ctx context.Context, name, device string) (gateway string, drift, created bool, err error) {
	out, inspectErr := s.docker(ctx, "network", "inspect", "--format", isolationBridgeInspectFormat, name)
	if inspectErr == nil {
		gateway, drift = IsolationBridgeOptionsDrift(device, out)
		if IsolationBridgeAddressDrift(name, out) {
			drift = true
		}
		if drift {
			// An old bridge with drifted options or a stale subnet/address
			// would otherwise need an operator to remove it by hand. Detach
			// its containers, remove it and create the fixed bridge: running
			// containers are moved by the sweep and stopped ones are
			// reattached or recreated when they are woken.
			log.Printf("[desktopd] isolation bridge %s drifted; recreating", name)
			detached := s.disconnectIsolationBridge(ctx, name)
			if _, rmErr := s.docker(ctx, "network", "rm", name); rmErr != nil {
				// The old bridge is still there: put its containers back so a
				// failed removal does not leave them offline.
				s.reconnectIsolationBridge(ctx, name, detached)
				return gateway, true, false, rmErr
			}
			out, created, inspectErr = s.createIsolationBridge(ctx, name, device)
			if inspectErr != nil {
				return "", true, created, inspectErr
			}
			gateway, drift = IsolationBridgeOptionsDrift(device, out)
			if IsolationBridgeAddressDrift(name, out) {
				drift = true
			}
		}
		logIsolationBridge(name, out)
		return gateway, drift, created, nil
	}
	if !missingNetwork(inspectErr) {
		return "", false, false, inspectErr
	}
	out, created, inspectErr = s.createIsolationBridge(ctx, name, device)
	if inspectErr != nil {
		return "", false, created, inspectErr
	}
	gateway, drift = IsolationBridgeOptionsDrift(device, out)
	if IsolationBridgeAddressDrift(name, out) {
		drift = true
	}
	logIsolationBridge(name, out)
	return gateway, drift, created, nil
}

// createIsolationBridge creates the docker network and reads it back. created
// is true once docker accepted the create, so a later enable failure removes
// only what this call made.
func (s *Service) createIsolationBridge(ctx context.Context, name, device string) (string, bool, error) {
	if _, err := s.docker(ctx, IsolationNetworkCreateArgs(name, device)...); err != nil {
		return "", false, err
	}
	out, err := s.docker(ctx, "network", "inspect", "--format", isolationBridgeInspectFormat, name)
	if err != nil {
		return "", true, err
	}
	return out, true, nil
}

// disconnectIsolationBridge detaches every container from a drifted bridge
// before it is replaced and returns the containers it detached. A failed
// disconnect is logged; docker network rm still fails loudly if a container
// could not be detached.
func (s *Service) disconnectIsolationBridge(ctx context.Context, name string) []string {
	out, err := s.docker(ctx, "network", "inspect", "--format", "{{range .Containers}}{{.Name}}\n{{end}}", name)
	if err != nil {
		return nil
	}
	var detached []string
	for _, line := range strings.Split(out, "\n") {
		container := strings.TrimPrefix(strings.TrimSpace(line), "/")
		if container == "" {
			continue
		}
		if _, err := s.docker(ctx, "network", "disconnect", "-f", container, name); err != nil {
			log.Printf("[desktopd] isolation bridge %s disconnect %s: %v", name, container, err)
			continue
		}
		detached = append(detached, container)
	}
	if len(detached) > 0 {
		log.Printf("[desktopd] isolation bridge %s detached containers=%d", name, len(detached))
	}
	return detached
}

// reconnectIsolationBridge restores containers detached by
// disconnectIsolationBridge when the old bridge could not be removed.
func (s *Service) reconnectIsolationBridge(ctx context.Context, name string, containers []string) {
	for _, container := range containers {
		if _, err := s.docker(ctx, "network", "connect", name, container); err != nil {
			log.Printf("[desktopd] isolation bridge %s reconnect %s: %v", name, container, err)
		}
	}
}

func logIsolationBridge(name, inspected string) {
	parts := strings.Split(strings.TrimSpace(inspected), "|")
	field := func(i int) string {
		if i < len(parts) {
			return strings.TrimSpace(parts[i])
		}
		return ""
	}
	log.Printf("[desktopd] isolation bridge name=%s id=%s gateway=%s subnet=%s icc=%s ipv6=%s",
		name, field(5), field(4), field(6), field(1), field(3))
}

func (s *Service) probeIPv4Backend(ctx context.Context) (bin string, missing, mismatch bool) {
	var texts []string
	var bins []string
	for _, candidate := range []string{"iptables", "iptables-nft", "iptables-legacy"} {
		out, err := s.hostCommand(ctx, candidate, "-t", "filter", "-S", "DOCKER-USER")
		if err != nil {
			continue
		}
		texts = append(texts, strings.TrimSpace(out))
		bins = append(bins, candidate)
	}
	if len(texts) == 0 {
		return "", true, false
	}
	for i := 1; i < len(texts); i++ {
		if texts[i] != texts[0] {
			return bins[0], false, true
		}
	}
	// The source pins live in the raw table, which needs iptable_raw. A
	// backend that can see DOCKER-USER but not raw would install the jumps
	// and then fail the first veth lock.
	if _, err := s.hostCommand(ctx, bins[0], "-t", "raw", "-S", "PREROUTING"); err != nil {
		return bins[0], true, false
	}
	return bins[0], false, false
}

func (s *Service) arpBackendOrder() []string {
	order := []string{"ebtables", "nft"}
	switch s.isolationIPTables {
	case "iptables-nft":
		order = []string{"nft", "ebtables"}
	case "iptables-legacy":
		order = []string{"ebtables", "nft"}
	}
	return order
}

// arpBackendReady is the read-only check for one ARP backend. The ebtables
// nat table must be listable; nft needs a working ruleset query. The nft
// bridge table/chain itself is created automatically by
// ensureIsolationNftChain when that backend is chosen.
func (s *Service) arpBackendReady(ctx context.Context, candidate string) error {
	if candidate == "ebtables" {
		_, err := s.hostCommand(ctx, "ebtables", "-t", "nat", "-L", "PREROUTING", "--Lx")
		return err
	}
	_, err := s.hostCommand(ctx, "nft", "list", "ruleset")
	return err
}

// probeARPBackend is the read-only preflight probe. Enable uses
// prepareARPBackend, which also creates the nft table/chain.
func (s *Service) probeARPBackend(ctx context.Context) (backend string, missing bool) {
	for _, candidate := range s.arpBackendOrder() {
		if s.arpBackendReady(ctx, candidate) == nil {
			return candidate, false
		}
	}
	return "", true
}

// ensureIsolationNftChain creates the bridge maclaw prerouting table/chain
// when the nft ARP backend is selected and is safe to call on every reconcile
// pass: an existing chain is left alone.
func (s *Service) ensureIsolationNftChain(ctx context.Context) error {
	if _, err := s.hostCommand(ctx, "nft", "list", "chain", "bridge", IsolationNftTable, IsolationNftChain); err == nil {
		return nil
	}
	for _, argv := range IsolationNftCreateArgs() {
		if _, err := s.hostCommand(ctx, argv...); err != nil && !isolationRuleExists(err) {
			return err
		}
	}
	if _, err := s.hostCommand(ctx, "nft", "list", "chain", "bridge", IsolationNftTable, IsolationNftChain); err != nil {
		return err
	}
	return nil
}

// prepareARPBackend is the enable-time probe: it creates the nft bridge
// table/chain when nft is chosen and falls back to the other backend when
// that setup fails.
func (s *Service) prepareARPBackend(ctx context.Context) (backend string, missing bool) {
	for _, candidate := range s.arpBackendOrder() {
		if s.arpBackendReady(ctx, candidate) != nil {
			continue
		}
		if candidate == "nft" {
			if err := s.ensureIsolationNftChain(ctx); err != nil {
				log.Printf("[desktopd] isolation nft bridge backend unavailable: %v", err)
				continue
			}
		}
		return candidate, false
	}
	return "", true
}

func (s *Service) startIsolationProxy(ctx context.Context, opt IsolationProxyStart) error {
	legacyURL := strings.TrimSpace(opt.CanonicalURL)
	if legacyURL == "" {
		legacyURL = "http://" + opt.LegacyBind
	}
	gwL, gwR := s.isolationGateways()
	linuxURL, err := IsolationProxyURL(legacyURL, gwL)
	if err != nil {
		return err
	}
	redroidURL, err := IsolationProxyURL(legacyURL, gwR)
	if err != nil {
		return err
	}
	linuxBind, err := isolationURLBind(linuxURL)
	if err != nil {
		return err
	}
	redroidBind, err := isolationURLBind(redroidURL)
	if err != nil {
		return err
	}
	addrs := uniqueBinds(opt.LegacyBind, linuxBind, redroidBind)
	for _, addr := range addrs {
		host, _, splitErr := net.SplitHostPort(addr)
		if splitErr != nil || host == "" || host == "0.0.0.0" || host == "::" {
			return fmt.Errorf("isolation proxy bind %q is not a single private address", addr)
		}
	}
	proxy := NewForwardProxy(ProxyConfig{
		Addrs:          addrs,
		Token:          opt.Token,
		Anonymous:      true,
		Upstreams:      opt.Upstreams,
		DirectSuffixes: opt.DirectSuffixes,
		Modes:          s.ProxyModes,
	})
	if err := proxy.Start(ctx); err != nil {
		return err
	}
	s.isolationMu.Lock()
	s.isolationProxy = proxy
	s.isolationLegacyAddr = opt.LegacyBind
	s.isolationLegacyOpen = true
	s.isolationMu.Unlock()
	s.SetEgressProxy(proxy)
	log.Printf("[desktopd] isolation proxy %s -> %s %s legacy listener open", proxyHostPort(legacyURL), linuxBind, redroidBind)
	return nil
}

func proxyHostPort(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return strings.TrimSpace(raw)
	}
	return u.Host
}

func isolationURLBind(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.Port() == "" {
		return "", fmt.Errorf("isolation proxy URL %q has no host:port", raw)
	}
	return net.JoinHostPort(u.Hostname(), u.Port()), nil
}

func uniqueBinds(addrs ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, addr := range addrs {
		addr = strings.TrimSpace(addr)
		if addr == "" || seen[addr] {
			continue
		}
		seen[addr] = true
		out = append(out, addr)
	}
	return out
}

type isolationQuery struct {
	bin, table, chain string
}

func isolationObserveQueries(bin string) []isolationQuery {
	if bin == "" {
		bin = "iptables"
	}
	return []isolationQuery{
		{bin, "filter", IsolationChainInput},
		{bin, "filter", IsolationChainFilter},
		{"ip6tables", "filter", IsolationChainIP6},
		{bin, "filter", "INPUT"},
		{bin, "filter", "DOCKER-USER"},
		{bin, "raw", "PREROUTING"},
		{"ip6tables", "filter", "FORWARD"},
		{"ip6tables", "filter", "DOCKER-USER"},
	}
}

// IsolationDesiredChunk is one chain's desired iptables -S text.
// Jump chains are the single jump line. Owned chains start with -N.
func IsolationDesiredChunk(bin, table, chain, gwL, gwR, port string) string {
	brL, brR := IsolationDevDesktops, IsolationDevRedroid
	switch {
	case chain == IsolationChainInput:
		return joinDesired("-N "+chain, IsolationRuleText(IsolationInputRules(brL, brR, gwL, gwR, port)))
	case chain == IsolationChainFilter:
		return joinDesired("-N "+chain, IsolationRuleText(IsolationFilterRules(brL, brR, "", "", "")))
	case chain == IsolationChainIP6:
		return joinDesired("-N "+chain, IsolationRuleText(IsolationIP6DropRules(brL, brR)))
	case chain == "INPUT":
		return "-A INPUT -j " + IsolationChainInput
	case chain == "DOCKER-USER" && bin == "ip6tables":
		return "-A DOCKER-USER -j " + IsolationChainIP6
	case chain == "DOCKER-USER":
		return "-A DOCKER-USER -j " + IsolationChainFilter
	case chain == "PREROUTING":
		return "-A PREROUTING -j " + IsolationChainRaw
	case chain == "FORWARD":
		return "-A FORWARD -j DOCKER-USER"
	default:
		return ""
	}
}

func joinDesired(head, body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return head
	}
	return head + "\n" + body
}

// IsolationDesiredObservation is the joined per-chain text reconcile compares
// with the live iptables -S dumps. A checksum of this text alone does not
// notice an external iptables -D.
func IsolationDesiredObservation(bin, gwL, gwR, port string) string {
	var parts []string
	for _, query := range isolationObserveQueries(bin) {
		parts = append(parts, IsolationDesiredChunk(query.bin, query.table, query.chain, gwL, gwR, port))
	}
	return strings.Join(parts, "\n")
}

// StartIsolationReconciler reinstalls jumps when the live rules drift.
// The first pass runs immediately. The same pass repairs veths dockerd
// replaced. It does not start a stopped phone and it does not write a proxy.
func (s *Service) StartIsolationReconciler(ctx context.Context, interval time.Duration) {
	if s == nil {
		return
	}
	if interval <= 0 {
		interval = 20 * time.Second
	}
	go func() {
		s.reconcileIsolation(ctx)
		timer := time.NewTimer(interval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				s.reconcileIsolation(ctx)
				timer.Reset(interval)
			}
		}
	}()
}

func (s *Service) reconcileIsolation(ctx context.Context) {
	if s == nil || !s.userIsolation() {
		return
	}
	// A prefill or sweep listing that failed left the legacy listener open.
	// Retry the full sweep from the periodic reconciler until a listing
	// succeeds and clears the uncertainty.
	s.isolationMu.Lock()
	needSweep := s.isolationPreseedUncertain && !s.isolationSweepActive
	s.isolationMu.Unlock()
	if needSweep {
		s.startIsolationSweep(ctx)
	}
	// Reassert the legacy listener on every pass. A reopen that failed
	// transiently (port briefly busy, proxy restart) has no other periodic
	// caller, and syncLegacyListener recomputes the pending state inside its
	// own lock, so this is idempotent in the steady state.
	s.isolationMu.Lock()
	proxy := s.isolationProxy
	legacy := s.isolationLegacyAddr
	s.isolationMu.Unlock()
	s.syncLegacyListener(proxy, legacy)
	defer s.logPendingRound()
	if s.IsolationManageHostFiles {
		s.noteIsolationKernelBaselineError(s.ensureIsolationKernelBaseline(ctx))
	}
	if s.isolationARP == "nft" {
		err := s.ensureIsolationNftChain(ctx)
		if err != nil {
			err = fmt.Errorf("isolation nft bridge chain: %w", err)
		}
		s.noteIsolationNftChainError(err)
	}
	// A drift rebuild whose create failed leaves the bridge gone and its
	// containers offline until the next Enable. The periodic pass is the
	// natural retry point; ensureIsolationBridgeTracked is idempotent, so a
	// healthy bridge is only inspected here.
	for _, b := range []struct{ name, device string }{
		{IsolationBridgeDesktops, IsolationDevDesktops},
		{IsolationBridgeRedroid, IsolationDevRedroid},
	} {
		if _, _, _, err := s.ensureIsolationBridgeTracked(ctx, b.name, b.device); err != nil {
			log.Printf("[desktopd] isolation reconcile bridge %s: %v", b.name, err)
		}
	}
	gwL, gwR := s.isolationGateways()
	port := s.listenPort()
	bin := s.iptablesBin()
	desired := IsolationDesiredObservation(bin, gwL, gwR, port)
	s.isolationMu.Lock()
	stored := s.isolationRuleSum
	s.isolationMu.Unlock()
	// iptables -C compares the inserted rule, so -S spelling (host /32,
	// implied -m tcp, ctstate print order) is not drift. A missing rule
	// refills only its chain. A missing jump is inserted and does not flush.
	refilled, failed := s.refillAbsentIsolationChains(ctx, bin, gwL, gwR, port)
	inserted, err := s.ensureIsolationJumps(ctx)
	if err != nil {
		log.Printf("[desktopd] isolation reinstall: exit=%s %v", hostExitCode(err), err)
	}
	if failed {
		log.Printf("[desktopd] isolation reinstall: chain refill failed")
	}
	// A wiped ip6 chain must not skip the IPv4 jumps or veth repair.
	// The checksum stays stale so the next pass tries the failed write again.
	if err != nil || failed {
		s.repairIsolationVeths(ctx)
		return
	}
	if refilled == 0 && !inserted {
		if !IsolationShouldReinstall(desired, desired, stored) {
			s.repairIsolationVeths(ctx)
			return
		}
		sum := IsolationRuleChecksum(desired)
		s.isolationMu.Lock()
		s.isolationRuleSum = sum
		s.isolationMu.Unlock()
		log.Printf("[desktopd] isolation rule checksum updated")
		s.repairIsolationVeths(ctx)
		return
	}
	sum := IsolationRuleChecksum(desired)
	s.isolationMu.Lock()
	changed := s.isolationRuleSum != sum
	s.isolationRuleSum = sum
	s.isolationMu.Unlock()
	if changed {
		log.Printf("[desktopd] isolation rules reinstalled count=%d", isolationDesiredRuleCount(desired))
	}
	s.repairIsolationVeths(ctx)
}

func (s *Service) logPendingRound() {
	st := s.IsolationStatus()
	if st.Pending == 0 {
		return
	}
	log.Printf("[desktopd] isolation pending=%d rollback_pending=%d legacy_listener=%t", st.Pending, st.RollbackPending, st.LegacyListener)
}

func (s *Service) logSweepUser(user string) {
	user = strings.TrimSpace(user)
	if s == nil || user == "" {
		return
	}
	st := s.IsolationStatus()
	log.Printf("[desktopd] isolation sweep user %s done pending=%d rollback_pending=%d legacy_listener=%t", user, st.Pending, st.RollbackPending, st.LegacyListener)
}

func isolationDesiredRuleCount(text string) int {
	n := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(strings.TrimSpace(line), "-j ") {
			n++
		}
	}
	return n
}

func hostExitCode(err error) string {
	if err == nil {
		return "0"
	}
	const mark = "exit status "
	text := err.Error()
	i := strings.LastIndex(text, mark)
	if i < 0 {
		return ""
	}
	rest := strings.TrimSpace(text[i+len(mark):])
	if rest == "" {
		return ""
	}
	return strings.Fields(rest)[0]
}

// isolationChainSpec is one chain reconcile checks with iptables -C.
type isolationChainSpec struct {
	bin, table, chain string
	rules             [][]string
}

// isolationOwnedChains are the chains whose rules are fully ours.
// MACLAW-ISOLATION-RAW is omitted: its physdev pins are not in this list,
// and flushing it while PREROUTING still jumps there drops those pins.
func isolationOwnedChains(bin, gwL, gwR, port string) []isolationChainSpec {
	if bin == "" {
		bin = "iptables"
	}
	brL, brR := IsolationDevDesktops, IsolationDevRedroid
	return []isolationChainSpec{
		{bin, "filter", IsolationChainInput, IsolationInputRules(brL, brR, gwL, gwR, port)},
		{bin, "filter", IsolationChainFilter, IsolationFilterRules(brL, brR, "", "", "")},
		{"ip6tables", "filter", IsolationChainIP6, IsolationIP6DropRules(brL, brR)},
	}
}

// isolationCheckArgv is the insert argv with -A swapped for -C.
// The address, protocol, and --ctstate text are otherwise unchanged.
func isolationCheckArgv(bin, table string, rule []string) []string {
	out := make([]string, 0, len(rule)+3)
	out = append(out, bin, "-t", table)
	if len(rule) > 0 && rule[0] == "-A" {
		out = append(out, "-C")
		out = append(out, rule[1:]...)
		return out
	}
	out = append(out, rule...)
	return out
}

// refillAbsentIsolationChains runs iptables -C for every owned rule.
// A non-zero status means that rule is absent and refills only its chain.
// It does not stop the pass, so a later chain is still checked.
func (s *Service) refillAbsentIsolationChains(ctx context.Context, bin, gwL, gwR, port string) (refilled int, failed bool) {
	for _, owned := range isolationOwnedChains(bin, gwL, gwR, port) {
		absent := false
		for _, rule := range owned.rules {
			if _, err := s.hostCommand(ctx, isolationCheckArgv(owned.bin, owned.table, rule)...); err != nil {
				absent = true
				break
			}
		}
		if !absent {
			continue
		}
		if err := s.fillChain(ctx, owned.bin, owned.table, owned.chain, owned.rules); err != nil {
			log.Printf("[desktopd] isolation reinstall %s: %v", owned.chain, err)
			failed = true
			continue
		}
		refilled++
	}
	return refilled, failed
}

func (s *Service) isolationJumpsPresent(ctx context.Context) bool {
	bin := s.iptablesBin()
	checks := []struct{ bin, table, chain, target string }{
		{"ip6tables", "filter", "FORWARD", "DOCKER-USER"},
		{"ip6tables", "filter", "DOCKER-USER", IsolationChainIP6},
		{bin, "filter", "INPUT", IsolationChainInput},
		{bin, "filter", "DOCKER-USER", IsolationChainFilter},
		{bin, "raw", "PREROUTING", IsolationChainRaw},
	}
	for _, c := range checks {
		dump, err := s.hostCommand(ctx, c.bin, "-t", c.table, "-S", c.chain)
		if err != nil || !strings.Contains(dump, "-j "+c.target) {
			return false
		}
	}
	return true
}

// ensureIsolationJumps inserts a missing jump. The chain body is left
// alone: a deleted jump is not a reason to flush MACLAW-INPUT.
// ip6tables DOCKER-USER is created first. One failed insert does not
// skip the remaining jumps, including the IPv4 INPUT and raw jumps.
func (s *Service) ensureIsolationJumps(ctx context.Context) (bool, error) {
	missing := !s.isolationJumpsPresent(ctx)
	bin := s.iptablesBin()
	var jumpErr error
	note := func(err error) {
		if err != nil && jumpErr == nil {
			jumpErr = err
		}
	}
	for _, argv := range IsolationIPv6Prelude() {
		if len(argv) < 2 || argv[0] != "ip6tables" {
			continue
		}
		switch argv[1] {
		case "-N":
			note(s.runHostIgnoreExists(ctx, argv))
		case "-I":
			if err := s.insertJumpIfMissing(ctx, argv); err != nil {
				note(fmt.Errorf("ip6tables: %w", err))
			}
		}
	}
	for _, jump := range IsolationJumpRules() {
		note(s.insertJumpIfMissing(ctx, append([]string{bin}, jump...)))
	}
	return missing, jumpErr
}

func (s *Service) installIsolationRules(ctx context.Context) error {
	brL, brR := IsolationDevDesktops, IsolationDevRedroid
	// The IPv6 jumps are deferred until MACLAW-ISOLATION6 exists below:
	// iptables refuses a jump to a chain that has not been created yet, so
	// inserting DOCKER-USER -> MACLAW-ISOLATION6 first would make every
	// fresh enable fail with "No chain/target/match by that name".
	var ip6Jumps [][]string
	for _, argv := range IsolationIPv6Prelude() {
		switch {
		case len(argv) >= 2 && argv[0] == "ip6tables" && argv[1] == "-N":
			if err := s.runHostIgnoreExists(ctx, argv); err != nil {
				return fmt.Errorf("ip6tables: %w", err)
			}
		case len(argv) >= 2 && argv[0] == "ip6tables" && argv[1] == "-I":
			ip6Jumps = append(ip6Jumps, argv)
		case len(argv) > 0 && argv[0] == "modprobe":
			if _, err := s.hostCommand(ctx, argv...); err != nil {
				return fmt.Errorf("br_netfilter: %w", err)
			}
		default:
			if _, err := s.hostCommand(ctx, argv...); err != nil {
				return fmt.Errorf("ip6tables: %w", err)
			}
		}
	}
	for _, dev := range []string{IsolationDevDesktops, IsolationDevRedroid} {
		if _, err := s.hostCommand(ctx, IsolationBridgeSysctlArgs(dev)...); err != nil {
			return fmt.Errorf("sysctl %s: %w", dev, err)
		}
	}
	bin := s.iptablesBin()
	gwL, gwR := s.isolationGateways()
	port := s.listenPort()
	if err := s.fillChain(ctx, bin, "filter", IsolationChainInput, IsolationInputRules(brL, brR, gwL, gwR, port)); err != nil {
		return err
	}
	if err := s.fillChain(ctx, bin, "filter", IsolationChainFilter, IsolationFilterRules(brL, brR, "", "", "")); err != nil {
		return err
	}
	if err := s.fillChain(ctx, bin, "raw", IsolationChainRaw, nil); err != nil {
		return err
	}
	if err := s.fillChain(ctx, "ip6tables", "filter", IsolationChainIP6, IsolationIP6DropRules(brL, brR)); err != nil {
		return fmt.Errorf("ip6tables: %w", err)
	}
	for _, argv := range ip6Jumps {
		if err := s.insertJumpIfMissing(ctx, argv); err != nil {
			return fmt.Errorf("ip6tables: %w", err)
		}
	}
	for _, jump := range IsolationJumpRules() {
		if err := s.insertJumpIfMissing(ctx, append([]string{bin}, jump...)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) fillChain(ctx context.Context, bin, table, chain string, rules [][]string) error {
	if err := s.runHostIgnoreExists(ctx, []string{bin, "-t", table, "-N", chain}); err != nil {
		return err
	}
	// Source pins live only in MACLAW-ISOLATION-RAW. Flushing that chain
	// while PREROUTING still jumps to it drops every physdev pin.
	if chain == IsolationChainRaw && s.rawJumpPresent(ctx, bin, table) {
		return nil
	}
	if _, err := s.hostCommand(ctx, bin, "-t", table, "-F", chain); err != nil {
		return err
	}
	for _, rule := range rules {
		argv := append([]string{bin, "-t", table}, rule...)
		if _, err := s.hostCommand(ctx, argv...); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) rawJumpPresent(ctx context.Context, bin, table string) bool {
	dump, err := s.hostCommand(ctx, bin, "-t", table, "-S", "PREROUTING")
	if err != nil {
		return false
	}
	return strings.Contains(dump, "-j "+IsolationChainRaw)
}

func (s *Service) insertJumpIfMissing(ctx context.Context, argv []string) error {
	bin, table, chain, target, ok := parseJumpArgv(argv)
	if ok {
		dump, err := s.hostCommand(ctx, bin, "-t", table, "-S", chain)
		if err == nil && strings.Contains(dump, "-j "+target) {
			return nil
		}
	}
	_, err := s.hostCommand(ctx, argv...)
	return err
}

func parseJumpArgv(argv []string) (bin, table, chain, target string, ok bool) {
	if len(argv) < 5 {
		return "", "", "", "", false
	}
	bin = argv[0]
	table = "filter"
	rest := argv[1:]
	if rest[0] == "-t" && len(rest) > 2 {
		table = rest[1]
		rest = rest[2:]
	}
	if len(rest) < 4 || rest[0] != "-I" {
		return "", "", "", "", false
	}
	chain = rest[1]
	for i := 0; i < len(rest)-1; i++ {
		if rest[i] == "-j" {
			return bin, table, chain, rest[i+1], true
		}
	}
	return "", "", "", "", false
}

// repairIsolationVeths re-pins veths dockerd replaced. A lock failure marks
// the container pending. A successful lock does not clear pending: a phone
// whose proxy fact failed stays pending. An empty docker ps is a no-op.
func (s *Service) repairIsolationVeths(ctx context.Context) {
	if s == nil || !s.userIsolation() {
		return
	}
	s.pruneStaleIsolationRules(ctx)
	s.repairOneClass(ctx, "name=^maclaw-desktop-", isolationDesktopPSFormat, false)
	s.repairOneClass(ctx, "name=^"+workspacePrefix, isolationWorkspacePSFormat, false)
	s.repairOneClass(ctx, "name=^maclaw-redroid-", isolationRedroidPSFormat, true)
}

func (s *Service) repairOneClass(ctx context.Context, filter, format string, redroid bool) {
	text, err := s.docker(ctx, "ps", "--filter", filter, "--format", format)
	if err != nil || strings.TrimSpace(text) == "" {
		return
	}
	for _, fields := range isolationPSRows(text) {
		if len(fields) == 0 || fields[0] == "" {
			continue
		}
		name := fields[0]
		var networks []string
		var lockErr error
		targetNet := IsolationBridgeDesktops
		if redroid {
			targetNet = IsolationBridgeRedroid
			networks, lockErr = s.lockVethDetail(ctx, name, IsolationBridgeRedroid, IsolationDevRedroid, true)
		} else {
			networks, lockErr = s.lockVethDetail(ctx, name, IsolationBridgeDesktops, IsolationDevDesktops, false)
		}
		if lockErr != nil {
			// A container that is still on bridge or dual-homed cannot be
			// pinned on the right device; say so instead of overwriting the
			// reason with a veth lock failure. The retry worker moves it.
			if len(networks) > 0 && !networkExact(networks, targetNet) {
				s.noteIsolationPendingReason(name, true, "not on "+targetNet)
				continue
			}
			log.Printf("[desktopd] isolation veth %s: %v", name, lockErr)
			s.noteIsolationPendingReason(name, true, "veth lock failed")
			continue
		}
		// A desktop or workspace is complete only when it is also on exactly
		// the target network. Redroid stays pending until its four facts and
		// proxy write succeed in placeRunningRedroid.
		if !redroid && len(networks) > 0 && networkExact(networks, IsolationBridgeDesktops) {
			s.noteIsolationPending(name, false)
		}
	}
}

// pruneStaleIsolationRules removes source-pin and ARP rules whose host veth
// no longer exists. Docker removes a veth when its container stops or is
// removed; the raw/ebtables rule would otherwise keep pointing at a name that
// a later container could reuse. A rule whose veth is present is left alone.
func (s *Service) pruneStaleIsolationRules(ctx context.Context) {
	s.isolationVethMu.Lock()
	defer s.isolationVethMu.Unlock()
	nics, err := readHostNICs()
	if err != nil {
		return
	}
	present := make(map[string]bool, len(nics))
	for _, n := range nics {
		present[n.Name] = true
	}
	bin := s.iptablesBin()
	if out, err := s.hostCommand(ctx, bin, "-t", "raw", "-S", IsolationChainRaw); err == nil {
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) < 3 || fields[0] != "-A" || fields[1] != IsolationChainRaw {
				continue
			}
			veth := ""
			for i := 0; i+1 < len(fields); i++ {
				if fields[i] == "--physdev-in" {
					veth = fields[i+1]
					break
				}
			}
			if veth == "" || present[veth] {
				continue
			}
			del := append([]string{bin, "-t", "raw", "-D", IsolationChainRaw}, fields[2:]...)
			if _, err := s.hostCommand(ctx, del...); err != nil {
				log.Printf("[desktopd] isolation prune raw veth=%s: %v", veth, err)
			}
		}
	}
	if out, err := s.hostCommand(ctx, "ebtables", "-t", "nat", "-L", "PREROUTING", "--Lx"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 || fields[0] != "-A" || !ebtablesOwnARPDrop(fields) {
				continue
			}
			veth := ""
			for i := 0; i+1 < len(fields); i++ {
				if fields[i] == "-i" {
					veth = fields[i+1]
					break
				}
			}
			if veth == "" || present[veth] {
				continue
			}
			swapped := append([]string(nil), fields...)
			swapped[0] = "-D"
			del := append([]string{"ebtables", "-t", "nat"}, swapped...)
			if _, err := s.hostCommand(ctx, del...); err != nil {
				log.Printf("[desktopd] isolation prune arp veth=%s: %v", veth, err)
			}
		}
	}
	if s.isolationARP == "nft" {
		if out, err := s.hostCommand(ctx, "nft", "-a", "list", "chain", "bridge", "maclaw", "prerouting"); err == nil {
			for _, line := range strings.Split(out, "\n") {
				handle, ok := nftOwnARPHandle(line)
				if !ok {
					continue
				}
				veth := nftLineIface(line)
				if veth == "" || present[veth] {
					continue
				}
				_, _ = s.hostCommand(ctx, "nft", "delete", "rule", "bridge", "maclaw", "prerouting", "handle", handle)
			}
		}
	}
}

func nftLineIface(line string) string {
	fields := strings.Fields(line)
	for i := 0; i+1 < len(fields); i++ {
		if fields[i] == "iifname" {
			return strings.Trim(fields[i+1], "\"'")
		}
	}
	return ""
}
