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
				log.Printf("[desktopd] isolation legacy listener: %v", err)
				return
			}
		}
		s.isolationMu.Lock()
		s.isolationLegacyOpen = true
		s.isolationMu.Unlock()
		return
	}
	proxy.DropListener(legacy)
	s.isolationMu.Lock()
	s.isolationLegacyOpen = false
	s.isolationMu.Unlock()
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
	return nil
}

// runHostRule skips -A when the same argv with -C already matches.
// -N "already exists" is not an error.
func (s *Service) runHostRule(ctx context.Context, argv []string) error {
	if len(argv) == 0 {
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
// four facts.
func (s *Service) placeRunningRedroid(ctx context.Context, name, adbPort, publishBind, target, gateway string, wantLock, running bool) error {
	port, _ := strconv.Atoi(strings.TrimSpace(adbPort))
	obs := RedroidObs{
		Networks: s.containerNetworks(ctx, name),
		Target:   strings.TrimSpace(target),
		Running:  running,
		WantLock: wantLock,
	}
	for step := 0; step < 20; step++ {
		switch NextRedroidStep(obs) {
		case "connect-target":
			if _, err := s.docker(ctx, "network", "connect", obs.Target, name); err != nil {
				if running {
					s.noteMovePending(name, true)
				}
				return err
			}
			obs.Networks = s.containerNetworks(ctx, name)
		case "disconnect-other":
			for _, netName := range append([]string(nil), obs.Networks...) {
				if netName == obs.Target {
					continue
				}
				if _, err := s.docker(ctx, "network", "disconnect", netName, name); err != nil {
					if running {
						s.noteMovePending(name, true)
					}
					return err
				}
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
			if _, err := s.docker(ctx, "restart", name); err != nil {
				s.noteMovePending(name, true)
				return err
			}
			obs.Restarted = true
			obs.VethChecked = false
		case "wait-boot":
			if err := s.waitRedroidBoot(ctx, desktop.RedroidResolved{Container: name, ADBPort: port}); err != nil {
				s.noteMovePending(name, true)
				return err
			}
			obs.BootDone = true
		case "check-facts":
			s.readRedroidFacts(ctx, name, port, obs.Target, gateway, &obs)
		case "write-proxy":
			if err := s.applyRedroidProxy(ctx, port); err != nil {
				s.noteMovePending(name, true)
				return err
			}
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
	if err := s.placeRunningRedroid(ctx, resolved.Container, strconv.Itoa(resolved.ADBPort), bind, IsolationBridgeRedroid, gw, true, true); err != nil {
		return err
	}
	if s.isolationContains(resolved.Container) {
		return fmt.Errorf("%w: redroid isolation still pending", ErrDocker)
	}
	s.scheduleRedroidFDroid(resolved.ADBPort)
	s.scheduleRedroidADBKeyboard(resolved.ADBPort)
	return nil
}

const isolationDesktopPSFormat = `{{.Names}}\t{{.Label "maclaw.tenant"}}\t{{.Label "maclaw.user"}}\t{{.Label "maclaw.memory"}}\t{{.Label "maclaw.cpus"}}\t{{.Label "maclaw.shm"}}\t{{.Label "` + desktop.ImageLabel + `"}}`

const isolationWorkspacePSFormat = `{{.Names}}\t{{.Label "maclaw.work.tenant"}}\t{{.Label "maclaw.work.user"}}\t{{.Label "maclaw.work.image"}}`

const isolationRedroidPSFormat = `{{.Names}}\t{{.Label "maclaw.tenant"}}\t{{.Label "maclaw.user"}}\t{{.Label "` + desktop.RedroidADBPortLabel + `"}}`

func (s *Service) sweepIsolation(ctx context.Context) {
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
			continue
		}
		if !s.userIsolation() {
			s.noteRollbackPending(name, false)
		}
	}
}

func (s *Service) sweepRunningRedroids(ctx context.Context) {
	text, err := s.docker(ctx, "ps", "--filter", "name=^maclaw-redroid-", "--format", isolationRedroidPSFormat)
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
		if len(fields) < 4 {
			continue
		}
		name := fields[0]
		tenant := labelValue(fields[1])
		user := labelValue(fields[2])
		adbPort := labelValue(fields[3])
		if err := s.withUserContext(ctx, tenant, user, func() error {
			return s.placeRunningRedroid(ctx, name, adbPort, bind, target, gateway, wantLock, true)
		}); err != nil {
			log.Printf("[desktopd] isolation redroid %s: %v", name, err)
		}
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
	commands := [][]string{
		{bin, "-D", "INPUT", "-j", IsolationChainInput},
		{bin, "-D", "DOCKER-USER", "-j", IsolationChainFilter},
		{bin, "-t", "raw", "-D", "PREROUTING", "-j", IsolationChainRaw},
		{"ip6tables", "-D", "FORWARD", "-j", "DOCKER-USER"},
		{"ip6tables", "-D", "DOCKER-USER", "-j", IsolationChainIP6},
		{bin, "-t", "filter", "-F", IsolationChainInput},
		{bin, "-t", "filter", "-X", IsolationChainInput},
		{bin, "-t", "filter", "-F", IsolationChainFilter},
		{bin, "-t", "filter", "-X", IsolationChainFilter},
		{bin, "-t", "raw", "-F", IsolationChainRaw},
		{bin, "-t", "raw", "-X", IsolationChainRaw},
		{"ip6tables", "-F", IsolationChainIP6},
		{"ip6tables", "-X", IsolationChainIP6},
	}
	for _, argv := range commands {
		_, _ = s.hostCommand(ctx, argv...)
	}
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
	s.setIsolationGateways(gwL, gwR)
	if opt.ProxyURLSet {
		s.isolationMu.Lock()
		s.isolationListenPort = configuredProxyPortOrEmpty(opt.CanonicalURL)
		s.isolationMu.Unlock()
	}
	if err := s.installIsolationRules(ctx); err != nil {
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
	return gateway, drift, nil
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
	return nil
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

func (s *Service) isolationObserved(ctx context.Context) string {
	var parts []string
	for _, query := range isolationObserveQueries(s.iptablesBin()) {
		out, _ := s.hostCommand(ctx, query.bin, "-t", query.table, "-S", query.chain)
		parts = append(parts, strings.TrimSpace(out))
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
	gwL, gwR := s.isolationGateways()
	desired := IsolationDesiredObservation(s.iptablesBin(), gwL, gwR, s.listenPort())
	live := s.isolationObserved(ctx)
	s.isolationMu.Lock()
	stored := s.isolationRuleSum
	s.isolationMu.Unlock()
	if !IsolationShouldReinstall(live, desired, stored) {
		s.repairIsolationVeths(ctx)
		return
	}
	if live == desired {
		sum := IsolationRuleChecksum(desired)
		s.isolationMu.Lock()
		s.isolationRuleSum = sum
		s.isolationMu.Unlock()
		log.Printf("[desktopd] isolation rule checksum updated")
		s.repairIsolationVeths(ctx)
		return
	}
	if err := s.installIsolationRules(ctx); err != nil {
		log.Printf("[desktopd] isolation reinstall: %v", err)
		return
	}
	sum := IsolationRuleChecksum(desired)
	s.isolationMu.Lock()
	changed := s.isolationRuleSum != sum
	s.isolationRuleSum = sum
	s.isolationMu.Unlock()
	if changed {
		log.Printf("[desktopd] isolation rules reinstalled")
	}
	s.repairIsolationVeths(ctx)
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
