package desktopd

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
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
// process still reports it, with enabled false.
type IsolationHealth struct {
	Enabled         bool `json:"enabled"`
	Pending         int  `json:"pending"`
	RollbackPending int  `json:"rollback_pending"`
	LegacyListener  bool `json:"legacy_listener"`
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
func (s *Service) noteIsolationPending(name string, pending bool) {
	if s == nil || name == "" {
		return
	}
	s.isolationMu.Lock()
	if s.isolationPending == nil {
		s.isolationPending = map[string]struct{}{}
	}
	if pending {
		s.isolationPending[name] = struct{}{}
	} else {
		delete(s.isolationPending, name)
	}
	n := len(s.isolationPending)
	proxy := s.isolationProxy
	legacy := s.isolationLegacyAddr
	s.isolationMu.Unlock()
	s.syncLegacyListener(proxy, legacy, n)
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
func (s *Service) syncLegacyListener(proxy *ForwardProxy, legacy string, pending int) {
	if s == nil || proxy == nil || legacy == "" {
		return
	}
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
func (s *Service) IsolationStatus() IsolationHealth {
	if s == nil {
		return IsolationHealth{}
	}
	s.isolationMu.Lock()
	defer s.isolationMu.Unlock()
	return IsolationHealth{
		Enabled:         s.UserIsolation,
		Pending:         len(s.isolationPending),
		RollbackPending: len(s.isolationRollback),
		LegacyListener:  s.isolationLegacyOpen,
	}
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

func isolationVethInspectFormat(network string) string {
	return `{{.State.Pid}}|{{(index .NetworkSettings.Networks "` + network + `").IPAddress}}|{{(index .NetworkSettings.Networks "` + network + `").MacAddress}}`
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
	out, err := s.docker(ctx, "inspect", "--format", isolationVethInspectFormat(network), name)
	if err != nil {
		return err
	}
	parts := strings.Split(strings.TrimSpace(out), "|")
	if len(parts) < 3 {
		return fmt.Errorf("veth inspect: %s", strings.TrimSpace(out))
	}
	pid, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || pid <= 0 {
		return fmt.Errorf("veth inspect: pid %q", parts[0])
	}
	ip := strings.TrimSpace(parts[1])
	mac := strings.TrimSpace(parts[2])
	if ip == "" || (redroid && mac == "") {
		return fmt.Errorf("veth inspect: missing address")
	}
	ifIndexText, err := s.hostCommand(ctx, "nsenter", "-t", strconv.Itoa(pid), "-n", "cat", "/sys/class/net/eth0/ifindex")
	if err != nil {
		return err
	}
	ifIndex, err := strconv.Atoi(strings.TrimSpace(ifIndexText))
	if err != nil {
		return fmt.Errorf("veth ifindex: %w", err)
	}
	nics, err := readHostNICs()
	if err != nil {
		return err
	}
	veth, err := planUniqueVeth(nics, ifIndex, bridgeDev)
	if err != nil {
		return err
	}
	if redroid {
		for _, argv := range IsolationRedroidLinkArgs(veth, mac) {
			if _, err := s.hostCommand(ctx, argv...); err != nil {
				return err
			}
		}
		arp := IsolationARPRules(s.isolationARP, veth, ip, mac)
		if len(arp) == 0 {
			return fmt.Errorf("arp backend %q has no rules", s.isolationARP)
		}
		for _, argv := range arp {
			if err := s.runHostRule(ctx, argv); err != nil {
				return err
			}
		}
	}
	for _, rule := range IsolationSourcePinRules(veth, ip) {
		if err := s.runHostRule(ctx, append([]string{s.iptablesBin()}, rule...)); err != nil {
			return err
		}
	}
	if s.rememberVethSignature(name, veth+" "+ip+" "+mac) {
		log.Printf("[desktopd] isolation veth container=%s veth=%s ip=%s mac=%s", name, veth, ip, mac)
	}
	return nil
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
					s.noteMovePending(name, true)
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
						s.noteMovePending(name, true)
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
				s.noteMovePending(name, true)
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
				s.noteMovePending(name, true)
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
				s.noteMovePending(name, true)
				return err
			}
			obs.BootDone = true
		case "check-facts":
			s.readRedroidFacts(ctx, name, port, obs.Target, gateway, &obs)
		case "write-proxy":
			if err := s.applyRedroidProxy(ctx, port); err != nil {
				log.Printf("[desktopd] isolation redroid %s applyRedroidProxy: %v", name, err)
				s.noteMovePending(name, true)
				return err
			}
			log.Printf("[desktopd] isolation redroid %s applyRedroidProxy ok", name)
			obs.ProxyWritten = true
		case "pending":
			s.noteMovePending(name, true)
			return fmt.Errorf("%w: isolation pending %s", ErrDocker, name)
		case "clear-pending":
			s.noteMovePending(name, false)
			return nil
		default:
			s.noteMovePending(name, true)
			return fmt.Errorf("%w: isolation pending %s", ErrDocker, name)
		}
	}
	s.noteMovePending(name, true)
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
	s.sweepRunningDesktops(ctx)
	s.sweepRunningWorkspaces(ctx)
	s.sweepRunningRedroids(ctx)
	if !s.userIsolation() {
		return
	}
	s.isolationMu.Lock()
	n := len(s.isolationPending)
	proxy := s.isolationProxy
	legacy := s.isolationLegacyAddr
	s.isolationMu.Unlock()
	if n == 0 {
		s.syncLegacyListener(proxy, legacy, 0)
	}
}

func (s *Service) sweepRunningDesktops(ctx context.Context) {
	text, err := s.docker(ctx, "ps", "--filter", "name=^maclaw-desktop-", "--format", isolationDesktopPSFormat)
	if err != nil {
		log.Printf("[desktopd] isolation desktop sweep: %v", err)
		return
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
				s.noteIsolationPending(name, true)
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
		s.noteMovePending(name, true)
		return
	}
	// createUnlocked already refreshed when it removed the old container.
	if !s.userIsolation() {
		s.noteRollbackPending(name, false)
	}
}

func (s *Service) sweepRunningWorkspaces(ctx context.Context) {
	text, err := s.docker(ctx, "ps", "--filter", "name=^"+workspacePrefix, "--format", isolationWorkspacePSFormat)
	if err != nil {
		log.Printf("[desktopd] isolation workspace sweep: %v", err)
		return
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
			s.noteMovePending(name, true)
			s.logSweepUser(user)
			continue
		}
		if !s.userIsolation() {
			s.noteRollbackPending(name, false)
		}
		s.logSweepUser(user)
	}
}

func (s *Service) sweepRunningRedroids(ctx context.Context) {
	// ps -a includes stopped phones. A stopped container is moved onto the
	// target network and is not started; docker start stays on the open path,
	// after this connect.
	text, err := s.docker(ctx, "ps", "-a", "--filter", "name=^maclaw-redroid-", "--format", isolationRedroidPSFormat)
	if err != nil {
		log.Printf("[desktopd] isolation redroid sweep: %v", err)
		return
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
		return
	}
	s.sweepIsolation(ctx)
	if s.rollbackCount() == 0 {
		s.removeIsolationFirewall(ctx)
	}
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

// EnableUserIsolation builds the two bridges and the firewall, then sweeps
// only containers that are already running. A probe failure returns before
// any jump is inserted. One container that fails the sweep is logged.
// Phase 1 does not chown and does not add no-new-privileges. Redroid stays
// privileged until binderfs; the network policy holds only before that escape.
func (s *Service) EnableUserIsolation(ctx context.Context, opt IsolationProxyStart) error {
	if s == nil {
		return fmt.Errorf("user isolation refused: nil service")
	}
	check := IsolationEnableCheck{PublishBind: s.PublishBind, ProxyURLSet: opt.ProxyURLSet}
	gwL, driftL, errL := s.ensureIsolationBridge(ctx, IsolationBridgeDesktops, IsolationDevDesktops)
	gwR, driftR, errR := s.ensureIsolationBridge(ctx, IsolationBridgeRedroid, IsolationDevRedroid)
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
	backend, arpMissing := s.probeARPBackend(ctx)
	check.ARPBackendsMissing = arpMissing
	if backend != "" {
		s.isolationARP = backend
	}
	if err := IsolationEnableFatal(check); err != nil {
		return err
	}
	log.Printf("[desktopd] isolation backend %s DOCKER-USER visible", s.iptablesBin())
	s.setIsolationGateways(gwL, gwR)
	if opt.ProxyURLSet {
		s.isolationMu.Lock()
		s.isolationListenPort = configuredProxyPortOrEmpty(opt.CanonicalURL)
		s.isolationMu.Unlock()
	}
	if err := s.installIsolationRules(ctx); err != nil {
		log.Printf("[desktopd] isolation rules install failed exit=%s", hostExitCode(err))
		if strings.Contains(err.Error(), "ip6tables") {
			check.IP6JumpErr = err
		} else if strings.Contains(err.Error(), "sysctl") || strings.Contains(err.Error(), "br_netfilter") {
			check.BridgeSysctlErr = err
		} else {
			check.RuleInstallErr = err
		}
		return IsolationEnableFatal(check)
	}
	desired := IsolationDesiredObservation(s.iptablesBin(), gwL, gwR, s.listenPort())
	s.isolationMu.Lock()
	s.isolationRuleSum = IsolationRuleChecksum(desired)
	s.isolationMu.Unlock()
	log.Printf("[desktopd] isolation rules installed count=%d", isolationDesiredRuleCount(desired))
	if opt.ProxyURLSet {
		if err := s.startIsolationProxy(ctx, opt); err != nil {
			check.ListenerErr = err
			return IsolationEnableFatal(check)
		}
	}
	s.sweepIsolation(ctx)
	s.StartIsolationReconciler(ctx, 20*time.Second)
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
	out, inspectErr := s.docker(ctx, "network", "inspect", "--format", isolationBridgeInspectFormat, name)
	if inspectErr != nil {
		if !missingNetwork(inspectErr) {
			return "", false, inspectErr
		}
		if _, cerr := s.docker(ctx, IsolationNetworkCreateArgs(name, device)...); cerr != nil {
			return "", false, cerr
		}
		out, inspectErr = s.docker(ctx, "network", "inspect", "--format", isolationBridgeInspectFormat, name)
		if inspectErr != nil {
			return "", false, inspectErr
		}
	}
	gateway, drift = IsolationBridgeOptionsDrift(device, out)
	logIsolationBridge(name, out)
	return gateway, drift, nil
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
	return bins[0], false, false
}

func (s *Service) probeARPBackend(ctx context.Context) (backend string, missing bool) {
	order := []string{"ebtables", "nft"}
	switch s.isolationIPTables {
	case "iptables-nft":
		order = []string{"nft", "ebtables"}
	case "iptables-legacy":
		order = []string{"ebtables", "nft"}
	}
	for _, candidate := range order {
		var err error
		if candidate == "ebtables" {
			_, err = s.hostCommand(ctx, "ebtables", "-L")
		} else {
			_, err = s.hostCommand(ctx, "nft", "list", "ruleset")
		}
		if err == nil {
			return candidate, false
		}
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
	defer s.logPendingRound()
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
	for _, argv := range IsolationIPv6Prelude() {
		switch {
		case len(argv) >= 2 && argv[0] == "ip6tables" && argv[1] == "-N":
			if err := s.runHostIgnoreExists(ctx, argv); err != nil {
				return fmt.Errorf("ip6tables: %w", err)
			}
		case len(argv) >= 2 && argv[0] == "ip6tables" && argv[1] == "-I":
			if err := s.insertJumpIfMissing(ctx, argv); err != nil {
				return fmt.Errorf("ip6tables: %w", err)
			}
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
	brL, brR := IsolationDevDesktops, IsolationDevRedroid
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
		return err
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
		var lockErr error
		if redroid {
			lockErr = s.lockRedroidVeth(ctx, fields[0])
		} else {
			lockErr = s.lockBridgeVethSource(ctx, fields[0], IsolationBridgeDesktops, IsolationDevDesktops)
		}
		if lockErr != nil {
			log.Printf("[desktopd] isolation veth %s: %v", fields[0], lockErr)
			s.noteIsolationPending(fields[0], true)
		}
	}
}
