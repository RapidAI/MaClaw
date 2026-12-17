package desktopd

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Phase 1 isolates accounts with two Docker bridges and host firewall
// rules. It does not chown volumes, does not enable userns-remap, and does
// not add no-new-privileges. The flag defaults off. Dropping NET_RAW does
// not stop IP_FREEBIND: a process can still bind a non-local IPv4, and
// same-subnet rp_filter does not drop that on-link spoof. The raw
// PREROUTING physdev source pin is what drops it.

const (
	IsolationBridgeDesktops = "maclaw-desktops"
	IsolationBridgeRedroid  = "maclaw-redroid"
	IsolationDevDesktops    = "br-maclaw"
	IsolationDevRedroid     = "br-redroid"
	IsolationDefaultBridge  = "bridge"
	IsolationChainInput     = "MACLAW-INPUT"
	IsolationChainFilter    = "MACLAW-ISOLATION"
	IsolationChainIP6       = "MACLAW-ISOLATION6"
	IsolationChainRaw       = "MACLAW-ISOLATION-RAW"
	IsolationPidsLimit      = "4096"
	// IsolationReasonNotOnDesktops is the flag-on recreate sentence.
	// IsolationReasonLeaveDesktops is the flag-off rollback sentence.
	// A container must never receive both.
	IsolationReasonNotOnDesktops = "not on maclaw-desktops"
	IsolationReasonLeaveDesktops = "不在默认桥"
	isolationLinkLocalCIDR       = "169.254.0.0/16"
	isolationDockerBridge        = "docker0"
	// Fixed bridge subnets and gateways. The isolation proxy listener and
	// the host firewall rules are derived from these, so a bridge created
	// on a random Docker subnet would move the listener and rules behind
	// the operator's back. Subnets avoid Docker's default 172.17.0.0/16
	// and the host LAN range used on the production host (172.21.0.0/20).
	IsolationSubnetDesktops  = "172.30.0.0/24"
	IsolationGatewayDesktops = "172.30.0.1"
	IsolationSubnetRedroid   = "172.31.0.0/24"
	IsolationGatewayRedroid  = "172.31.0.1"
)

// IsolationBotProxyPorts is the range of host ports a bot's own proxy
// entry may take, derived from botproxy.go's port range so the firewall
// exception and the proxy allocator cannot drift apart. A bot that shares
// its owner's container needs a port of its own: the proxy listens on it
// and routes that bot's traffic by the port instead of by the address it
// comes from.
var IsolationBotProxyPorts = strconv.Itoa(botProxyPortMin) + ":" + strconv.Itoa(botProxyPortMax)

var isolationPrivateCIDRs = []string{
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"100.64.0.0/10",
}

// IsolationEnabled is true only for the string "on" (surrounding space
// ignored). "ON", "yes", and "1" stay off.
func IsolationEnabled(raw string) bool {
	return strings.TrimSpace(raw) == "on"
}

// IsolationProxyURL rewrites a configured http URL onto a private IPv4
// gateway, keeping scheme and port. An empty configured URL is direct
// egress. 0.0.0.0, IPv6, and loopback are refused: Go's IsPrivate is false
// for loopback, and an unspecified address would publish the anonymous
// proxy on every interface.
func IsolationProxyURL(configured, gateway string) (string, error) {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return "", nil
	}
	u, err := url.Parse(configured)
	if err != nil || u.Scheme != "http" || u.Hostname() == "" || u.Port() == "" {
		return "", fmt.Errorf("isolation proxy URL: configured URL is not an http URL with a port")
	}
	if !IsolationGatewayPrivate(gateway) {
		return "", fmt.Errorf("isolation proxy URL: gateway %q is not a private IPv4 address", gateway)
	}
	gw := net.ParseIP(strings.TrimSpace(gateway)).To4()
	u.Host = net.JoinHostPort(gw.String(), u.Port())
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

// IsolationGatewayPrivate reports a To4 private address that is not 0.0.0.0.
func IsolationGatewayPrivate(raw string) bool {
	ip := net.ParseIP(strings.TrimSpace(raw))
	return ip != nil && ip.To4() != nil && ip.IsPrivate() && !ip.IsUnspecified()
}

// IsolationPublishLoopback is the enable-time check. Empty means the
// default 127.0.0.1. RFC1918 still parses, and is not loopback.
func IsolationPublishLoopback(raw string) bool {
	bind, err := ParsePublishBind(raw)
	if err != nil {
		return false
	}
	ip := net.ParseIP(bind)
	return ip != nil && ip.To4() != nil && ip.IsLoopback()
}

// LinuxIsolationRunArgs is nil while isolation is off, so today's docker
// run argv is unchanged. When on, the desktop and the workspace join
// maclaw-desktops, drop only NET_RAW, and take a pid limit. Redroid does
// not use this helper. Userns and no-new-privileges are never added.
func LinuxIsolationRunArgs(enabled bool) []string {
	if !enabled {
		return nil
	}
	return []string{
		"--network", IsolationBridgeDesktops,
		"--cap-drop", "NET_RAW",
		"--pids-limit", IsolationPidsLimit,
		"--sysctl", "net.ipv6.conf.all.disable_ipv6=1",
		"--sysctl", "net.ipv6.conf.default.disable_ipv6=1",
	}
}

// IsolationFixedAddress returns the fixed subnet and gateway for one
// isolation bridge. Unknown names return empty strings.
func IsolationFixedAddress(network string) (subnet, gateway string) {
	switch network {
	case IsolationBridgeDesktops:
		return IsolationSubnetDesktops, IsolationGatewayDesktops
	case IsolationBridgeRedroid:
		return IsolationSubnetRedroid, IsolationGatewayRedroid
	default:
		return "", ""
	}
}

// IsolationNetworkCreateArgs is the docker network create argv for one
// isolation bridge. icc is off, masquerade stays on, IPv6 is off, and the
// subnet and gateway are fixed so the proxy listener and firewall rules
// have a stable address across restarts.
func IsolationNetworkCreateArgs(name, device string) []string {
	args := []string{
		"network", "create",
		"--driver", "bridge",
	}
	if subnet, gateway := IsolationFixedAddress(name); subnet != "" {
		args = append(args, "--subnet", subnet, "--gateway", gateway)
	}
	return append(args,
		"--opt", "com.docker.network.bridge.name="+device,
		"--opt", "com.docker.network.bridge.enable_icc=false",
		"--opt", "com.docker.network.bridge.enable_ip_masquerade=true",
		"--ipv6=false",
		name,
	)
}

// IsolationBridgeAddressDrift reports whether an existing bridge has a
// subnet or gateway other than the fixed one. The inspect line is
// name|icc|masquerade|ipv6|gateway|id|subnet; an older six-field line
// leaves subnet empty and is not drift here (the gateway check still is).
func IsolationBridgeAddressDrift(name, inspected string) bool {
	wantSubnet, wantGateway := IsolationFixedAddress(name)
	if wantGateway == "" {
		return false
	}
	parts := strings.Split(strings.TrimSpace(inspected), "|")
	gateway, subnet := "", ""
	if len(parts) > 4 {
		gateway = strings.TrimSpace(parts[4])
	}
	if len(parts) > 6 {
		subnet = strings.TrimSpace(parts[6])
	}
	if gateway != wantGateway {
		return true
	}
	if subnet != "" && subnet != wantSubnet {
		return true
	}
	return false
}

// IsolationRequiredModules are the kernel modules the host firewall needs.
// Enable loads and persists them automatically; the reconciler reloads a
// module that disappeared and re-asserts the bridge sysctls.
var IsolationRequiredModules = []string{
	"iptable_raw",
	"ip6table_filter",
	"ebtable_filter",
	"ebtable_nat",
	"br_netfilter",
}

// IsolationBridgeOptionsDrift reads the inspect line
// name|icc|masquerade|ipv6|gateway. Fields after the gateway (id, subnet)
// are log-only and are ignored here. Absent icc is drift (Docker's default
// is on). Absent or false IPv6 is fine. Masquerade "false" is drift.
// The returned gateway is not validated here.
func IsolationBridgeOptionsDrift(wantDevice, inspected string) (gateway string, drift bool) {
	parts := strings.Split(strings.TrimSpace(inspected), "|")
	name, icc, masq, ipv6 := "", "", "", ""
	if len(parts) > 0 {
		name = strings.TrimSpace(parts[0])
	}
	if len(parts) > 1 {
		icc = strings.TrimSpace(parts[1])
	}
	if len(parts) > 2 {
		masq = strings.TrimSpace(parts[2])
	}
	if len(parts) > 3 {
		ipv6 = strings.TrimSpace(parts[3])
	}
	if len(parts) > 4 {
		gateway = strings.TrimSpace(parts[4])
	}
	drift = name != wantDevice || icc != "false" || strings.EqualFold(masq, "false") || strings.EqualFold(ipv6, "true")
	return gateway, drift
}

const isolationBridgeInspectFormat = `{{index .Options "com.docker.network.bridge.name"}}|{{index .Options "com.docker.network.bridge.enable_icc"}}|{{index .Options "com.docker.network.bridge.enable_ip_masquerade"}}|{{index .Options "com.docker.network.enable_ipv6"}}|{{range .IPAM.Config}}{{.Gateway}}{{end}}|{{.Id}}|{{range .IPAM.Config}}{{.Subnet}}{{end}}`

// IsolationNetworkReason picks one recreate sentence.
//
// Flag off and the set contains maclaw-desktops (exactly that bridge, or a
// dual-homed leftover): "不在默认桥". Anything else, including empty and
// only "bridge", is empty. The flag-on sentence is never returned.
//
// Flag on and the set is not exactly {maclaw-desktops}, including empty:
// "not on maclaw-desktops". An exact set, ignoring order and duplicates,
// is empty.
func IsolationNetworkReason(enabled bool, networks []string) string {
	set := isolationNetworkSet(networks)
	_, onDesktops := set[IsolationBridgeDesktops]
	if !enabled {
		if onDesktops {
			return IsolationReasonLeaveDesktops
		}
		return ""
	}
	if len(set) == 1 && onDesktops {
		return ""
	}
	return IsolationReasonNotOnDesktops
}

func isolationNetworkSet(networks []string) map[string]struct{} {
	set := map[string]struct{}{}
	for _, name := range networks {
		name = strings.TrimSpace(name)
		if name == "" || name == "<no value>" {
			continue
		}
		set[name] = struct{}{}
	}
	return set
}

func networkContains(networks []string, target string) bool {
	_, ok := isolationNetworkSet(networks)[target]
	return ok
}

func networkExact(networks []string, target string) bool {
	set := isolationNetworkSet(networks)
	_, ok := set[target]
	return ok && len(set) == 1
}

// splitNetworkNames reads the space-separated network field of an inspect
// line. Docker network names cannot contain "|".
func splitNetworkNames(field string) []string {
	var out []string
	seen := map[string]bool{}
	for _, name := range strings.Fields(field) {
		name = strings.TrimSpace(name)
		if name == "" || name == "<no value>" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// IsolationFilterRules is the IPv4 DOCKER-USER chain. Public egress
// RETURNs. New forwards between the two bridges, to link-local, and to
// the private and CGNAT ranges are dropped. Gateway-bound packets are
// INPUT, not FORWARD, so the proxy port is not opened here. The last
// rule RETURNs; this chain does not drop every forward from a bridge.
// gw and port are unused: they belong to IsolationInputRules.
func IsolationFilterRules(brLinux, brRedroid, _, _, _ string) [][]string {
	rules := [][]string{
		{"-A", IsolationChainFilter, "-m", "conntrack", "--ctstate", "ESTABLISHED,RELATED", "-j", "RETURN"},
		{"-A", IsolationChainFilter, "-i", brLinux, "-o", brRedroid, "-j", "DROP"},
		{"-A", IsolationChainFilter, "-i", brRedroid, "-o", brLinux, "-j", "DROP"},
	}
	for _, br := range []string{brLinux, brRedroid} {
		rules = append(rules, []string{"-A", IsolationChainFilter, "-i", br, "-d", isolationLinkLocalCIDR, "-j", "DROP"})
	}
	for _, br := range []string{brLinux, brRedroid} {
		for _, cidr := range isolationPrivateCIDRs {
			rules = append(rules, []string{"-A", IsolationChainFilter, "-i", br, "-d", cidr, "-j", "DROP"})
		}
	}
	rules = append(rules, []string{"-A", IsolationChainFilter, "-j", "RETURN"})
	return rules
}

// IsolationInputRules is MACLAW-INPUT. Established flows and the proxy
// port on each gateway return. Other new connections from either bridge
// to the host drop. docker0 may not reach either gateway. An empty port
// omits the proxy exception. An empty gateway omits that gateway's rules.
func IsolationInputRules(brLinux, brRedroid, gwLinux, gwRedroid, port string) [][]string {
	rules := [][]string{
		{"-A", IsolationChainInput, "-i", brLinux, "-m", "conntrack", "--ctstate", "ESTABLISHED,RELATED", "-j", "RETURN"},
		{"-A", IsolationChainInput, "-i", brRedroid, "-m", "conntrack", "--ctstate", "ESTABLISHED,RELATED", "-j", "RETURN"},
	}
	port = strings.TrimSpace(port)
	if port != "" {
		if gw := strings.TrimSpace(gwLinux); gw != "" {
			rules = append(rules, []string{"-A", IsolationChainInput, "-i", brLinux, "-d", gw, "-p", "tcp", "--dport", port, "-j", "RETURN"})
		}
		if gw := strings.TrimSpace(gwRedroid); gw != "" {
			rules = append(rules, []string{"-A", IsolationChainInput, "-i", brRedroid, "-d", gw, "-p", "tcp", "--dport", port, "-j", "RETURN"})
		}
		// A bot's own proxy entry listens on a port of its own on the
		// desktops-bridge gateway. The bot's traffic arrives there from
		// that bridge and has to reach the proxy, or the bot cannot
		// leave the machine by its own route.
		if gw := strings.TrimSpace(gwLinux); gw != "" {
			rules = append(rules, []string{"-A", IsolationChainInput, "-i", brLinux, "-d", gw, "-p", "tcp", "--dport", IsolationBotProxyPorts, "-j", "RETURN"})
		}
	}
	rules = append(rules,
		[]string{"-A", IsolationChainInput, "-i", brLinux, "-j", "DROP"},
		[]string{"-A", IsolationChainInput, "-i", brRedroid, "-j", "DROP"},
	)
	if gw := strings.TrimSpace(gwLinux); gw != "" {
		rules = append(rules, []string{"-A", IsolationChainInput, "-i", isolationDockerBridge, "-d", gw, "-j", "DROP"})
	}
	if gw := strings.TrimSpace(gwRedroid); gw != "" {
		rules = append(rules, []string{"-A", IsolationChainInput, "-i", isolationDockerBridge, "-d", gw, "-j", "DROP"})
	}
	rules = append(rules, []string{"-A", IsolationChainInput, "-j", "RETURN"})
	return rules
}

// IsolationIP6DropRules drops every IPv6 frame that enters either bridge.
// There is no public IPv6 exception. The chain is reached only through
// IsolationIPv6Prelude's DOCKER-USER jump.
func IsolationIP6DropRules(brLinux, brRedroid string) [][]string {
	return [][]string{
		{"-A", IsolationChainIP6, "-i", brLinux, "-j", "DROP"},
		{"-A", IsolationChainIP6, "-i", brRedroid, "-j", "DROP"},
		{"-A", IsolationChainIP6, "-j", "RETURN"},
	}
}

// IsolationIPv6Prelude loads br_netfilter, turns bridge ip6tables on, and
// jumps FORWARD into DOCKER-USER before MACLAW-ISOLATION6. Creating
// DOCKER-USER is in the text because --ipv6=false often leaves that chain
// missing. A failed write of any of these exits; the container sysctl is
// not a substitute.
func IsolationIPv6Prelude() [][]string {
	return [][]string{
		{"modprobe", "br_netfilter"},
		{"sysctl", "-w", "net.bridge.bridge-nf-call-ip6tables=1"},
		{"ip6tables", "-N", "DOCKER-USER"},
		{"ip6tables", "-I", "FORWARD", "1", "-j", "DOCKER-USER"},
		{"ip6tables", "-I", "DOCKER-USER", "1", "-j", IsolationChainIP6},
	}
}

// IsolationJumpRules inserts the IPv4 jumps at the front of INPUT,
// DOCKER-USER, and raw PREROUTING.
func IsolationJumpRules() [][]string {
	return [][]string{
		{"-I", "INPUT", "1", "-j", IsolationChainInput},
		{"-I", "DOCKER-USER", "1", "-j", IsolationChainFilter},
		{"-t", "raw", "-I", "PREROUTING", "1", "-j", IsolationChainRaw},
	}
}

// IsolationBridgeSysctlArgs disables IPv6 on one bridge device. A failed
// write refuses to enable isolation.
func IsolationBridgeSysctlArgs(device string) []string {
	return []string{"sysctl", "-w", "net.ipv6.conf." + device + ".disable_ipv6=1"}
}

// IsolationSourcePinRules drops an IPv4 frame whose source is not the
// address Docker assigned to this veth. It lives in raw PREROUTING because
// packets to the gateway are local delivery, not FORWARD.
func IsolationSourcePinRules(veth, ip string) [][]string {
	if strings.TrimSpace(veth) == "" || strings.TrimSpace(ip) == "" {
		return nil
	}
	return [][]string{{
		"-t", "raw", "-A", IsolationChainRaw,
		"-m", "physdev", "--physdev-in", veth,
		"!", "-s", ip, "-j", "DROP",
	}}
}

// IsolationRedroidLinkArgs isolates a redroid veth and pins its FDB.
// Linux veths do not use this: they have no ARP lock and no isolated bit.
func IsolationRedroidLinkArgs(veth, mac string) [][]string {
	return [][]string{
		{"bridge", "link", "set", "dev", veth, "isolated", "on", "learning", "off"},
		{"bridge", "fdb", "replace", mac, "dev", veth, "master", "static"},
	}
}

// IsolationNftTable and IsolationNftChain hold the nft bridge-family ARP
// lock. desktopd creates them itself when nft is the ARP backend, so an
// operator never has to pre-create the table or chain.
const (
	IsolationNftTable = "maclaw"
	IsolationNftChain = "prerouting"
)

// IsolationNftCreateArgs creates the bridge table and prerouting chain. A
// second pass ignores "File exists"; a successful chain listing skips these
// calls entirely. The chain itself drops nothing: policy accept, only the
// per-veth ARP rules are added.
func IsolationNftCreateArgs() [][]string {
	return [][]string{
		{"nft", "add", "table", "bridge", IsolationNftTable},
		{"nft", "add", "chain", "bridge", IsolationNftTable, IsolationNftChain, "{ type filter hook prerouting priority 0; policy accept; }"},
	}
}

// IsolationARPRules is the redroid ARP lock. backend is "ebtables" or
// "nft". Any other backend returns nil; the enable check refuses to start
// when both are missing.
func IsolationARPRules(backend, veth, ip, mac string) [][]string {
	switch backend {
	case "ebtables":
		return [][]string{
			{"ebtables", "-t", "nat", "-A", "PREROUTING", "-i", veth, "!", "--arp-ip-src", ip, "-j", "DROP"},
			{"ebtables", "-t", "nat", "-A", "PREROUTING", "-i", veth, "!", "--arp-mac-src", mac, "-j", "DROP"},
		}
	case "nft":
		return [][]string{
			{"nft", "add", "rule", "bridge", IsolationNftTable, IsolationNftChain, "iifname", veth, "arp", "saddr", "ip", "!=", ip, "drop"},
			{"nft", "add", "rule", "bridge", IsolationNftTable, IsolationNftChain, "iifname", veth, "arp", "saddr", "ether", "!=", mac, "drop"},
		}
	default:
		return nil
	}
}

// isolationIP6ForwardJumpShouldDrop reports whether rollback may delete
// `ip6tables -D FORWARD -j DOCKER-USER`. dump is a successful
// `ip6tables -S DOCKER-USER`. A list error is not a dump: the caller keeps
// the jump. -N and -P lines, and our own `-j MACLAW-ISOLATION6`, are
// ignored. Any other -A or -I rule belongs to Docker, so the FORWARD jump
// stays. Rollback never flushes DOCKER-USER.
func isolationIP6ForwardJumpShouldDrop(dump string) bool {
	for _, line := range strings.Split(dump, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || (fields[0] != "-A" && fields[0] != "-I") {
			continue
		}
		if isolationIP6OwnJump(fields) {
			continue
		}
		return false
	}
	return true
}

// isolationIP6OwnJump is the single rule IsolationIPv6Prelude inserts into
// DOCKER-USER. A match in front of -j is Docker's rule, even when the
// target is our chain.
func isolationIP6OwnJump(fields []string) bool {
	if len(fields) < 4 || fields[1] != "DOCKER-USER" {
		return false
	}
	jumpAt := -1
	for i := 2; i+1 < len(fields); i++ {
		if fields[i] == "-j" {
			jumpAt = i
			break
		}
	}
	if jumpAt < 0 || fields[jumpAt+1] != IsolationChainIP6 || jumpAt+2 != len(fields) {
		return false
	}
	switch fields[0] {
	case "-A":
		return jumpAt == 2
	case "-I":
		if jumpAt != 3 {
			return false
		}
		for _, r := range fields[2] {
			if r < '0' || r > '9' {
				return false
			}
		}
		return fields[2] != ""
	default:
		return false
	}
}

// isolationRollbackFirewallArgs is the flag-off teardown after every
// running container has left the isolation bridges. dropIP6Forward is the
// caller's decision from a successful ip6tables -S. ebtablesListing and
// nftListing are successful listings; an empty string (including a failed
// list) deletes nothing from that ARP backend. Source pins leave with
// MACLAW-ISOLATION-RAW. DOCKER-USER itself is never flushed.
func isolationRollbackFirewallArgs(bin string, dropIP6Forward bool, ebtablesListing, nftListing string) [][]string {
	if strings.TrimSpace(bin) == "" {
		bin = "iptables"
	}
	commands := [][]string{
		{bin, "-D", "INPUT", "-j", IsolationChainInput},
		{bin, "-D", "DOCKER-USER", "-j", IsolationChainFilter},
		{bin, "-t", "raw", "-D", "PREROUTING", "-j", IsolationChainRaw},
	}
	if dropIP6Forward {
		commands = append(commands, []string{"ip6tables", "-D", "FORWARD", "-j", "DOCKER-USER"})
	}
	commands = append(commands,
		[]string{"ip6tables", "-D", "DOCKER-USER", "-j", IsolationChainIP6},
		[]string{bin, "-t", "filter", "-F", IsolationChainInput},
		[]string{bin, "-t", "filter", "-X", IsolationChainInput},
		[]string{bin, "-t", "filter", "-F", IsolationChainFilter},
		[]string{bin, "-t", "filter", "-X", IsolationChainFilter},
		[]string{bin, "-t", "raw", "-F", IsolationChainRaw},
		[]string{bin, "-t", "raw", "-X", IsolationChainRaw},
		[]string{"ip6tables", "-F", IsolationChainIP6},
		[]string{"ip6tables", "-X", IsolationChainIP6},
	)
	commands = append(commands, isolationEbtablesRollbackArgs(ebtablesListing)...)
	commands = append(commands, isolationNftRollbackArgs(nftListing)...)
	return commands
}

// isolationEbtablesRollbackArgs deletes only ARP drops. --Lx lines that
// are not `--arp-ip-src` / `--arp-mac-src` plus `-j DROP` stay, including
// an unrelated ACCEPT. The first -A becomes -D.
func isolationEbtablesRollbackArgs(listing string) [][]string {
	var out [][]string
	for _, line := range strings.Split(listing, "\n") {
		fields := strings.Fields(line)
		if !ebtablesOwnARPDrop(fields) {
			continue
		}
		swapped := false
		for i, field := range fields {
			if field == "-A" {
				fields[i] = "-D"
				swapped = true
				break
			}
		}
		if !swapped {
			continue
		}
		argv := make([]string, 0, len(fields)+3)
		argv = append(argv, "ebtables", "-t", "nat")
		argv = append(argv, fields...)
		out = append(out, argv)
	}
	return out
}

func ebtablesOwnARPDrop(fields []string) bool {
	arp := false
	drop := false
	for i, field := range fields {
		if field == "--arp-ip-src" || field == "--arp-mac-src" {
			arp = true
		}
		if field == "-j" && i+1 < len(fields) && fields[i+1] == "DROP" {
			drop = true
		}
	}
	return arp && drop
}

// isolationNftRollbackArgs deletes bridge maclaw prerouting rules that
// match the redroid ARP lock and carry `# handle N`. An accept on another
// interface, or a rule with no handle, is left in place.
func isolationNftRollbackArgs(listing string) [][]string {
	var out [][]string
	for _, line := range strings.Split(listing, "\n") {
		handle, ok := nftOwnARPHandle(line)
		if !ok {
			continue
		}
		out = append(out, []string{"nft", "delete", "rule", "bridge", IsolationNftTable, IsolationNftChain, "handle", handle})
	}
	return out
}

func nftOwnARPHandle(line string) (string, bool) {
	fields := strings.Fields(line)
	has := map[string]bool{}
	handle := ""
	for i, field := range fields {
		has[strings.Trim(field, `"'`)] = true
		if field == "#" && i+2 < len(fields) && fields[i+1] == "handle" && nftHandleDigits(fields[i+2]) {
			handle = fields[i+2]
		}
	}
	if handle == "" || !has["arp"] || !has["saddr"] || !has["!="] || !has["drop"] {
		return "", false
	}
	if !has["ip"] && !has["ether"] {
		return "", false
	}
	return handle, true
}

func nftHandleDigits(raw string) bool {
	if raw == "" {
		return false
	}
	for _, r := range raw {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// IsolationRuleText joins argv with spaces and rules with newlines. The
// checksum is the sha256 hex of that text.
func IsolationRuleText(rules [][]string) string {
	lines := make([]string, 0, len(rules))
	for _, rule := range rules {
		lines = append(lines, strings.Join(rule, " "))
	}
	return strings.Join(lines, "\n")
}

func IsolationRuleChecksum(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// IsolationShouldReinstall is true when the live iptables dump differs
// from the desired text. A checksum of the desired rules alone does not
// notice an external iptables -D. When the live dump matches and the
// stored checksum matches, nothing is installed and nothing is logged.
func IsolationShouldReinstall(live, desired, storedSum string) bool {
	if live != desired {
		return true
	}
	return storedSum != IsolationRuleChecksum(desired)
}

// IsolationLegacyListenerOpen keeps the old docker0 gateway listener while
// any running container is still unmigrated. Zero pending closes it.
func IsolationLegacyListenerOpen(pending int) bool {
	return pending > 0
}

// isolationLiveProxyPortRejected reports a port change, a cleared URL, or
// a newly set URL. A host-only change keeps the port and is allowed: the
// isolation listener rewrites the host from the bridge gateway.
func isolationLiveProxyPortRejected(current, next string) bool {
	if strings.TrimSpace(current) == "" && strings.TrimSpace(next) == "" {
		return false
	}
	cp, cok := configuredProxyPort(current)
	np, nok := configuredProxyPort(next)
	if !cok || !nok {
		return true
	}
	return cp != np
}

func configuredProxyPort(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Port() == "" {
		return "", false
	}
	return u.Port(), true
}

// IsolationEnableCheck is the fatal-enable table. An unset proxy URL is
// not fatal. A listener error is fatal only when that URL is set. One
// container that fails the sweep is not in this table.
type IsolationEnableCheck struct {
	BridgeMissing       bool
	BridgeCreateErr     error
	BridgeOptionDrift   bool
	IPv4BackendMissing  bool
	IPv4BackendMismatch bool
	ModulesErr          error
	BRNetfilterErr      error
	BridgeSysctlErr     error
	IP6JumpErr          error
	ARPBackendsMissing  bool
	PublishBind         string
	GatewayLinux        string
	GatewayRedroid      string
	RuleInstallErr      error
	ProxyURLSet         bool
	ListenerErr         error
}

// IsolationEnableFatal returns nil when isolation may continue. Otherwise
// the error starts with "user isolation refused:".
func IsolationEnableFatal(in IsolationEnableCheck) error {
	var problems []string
	if in.BridgeMissing || in.BridgeCreateErr != nil {
		msg := "bridge missing or could not be created"
		if in.BridgeCreateErr != nil {
			msg += ": " + in.BridgeCreateErr.Error()
		}
		problems = append(problems, msg)
	}
	if in.BridgeOptionDrift {
		problems = append(problems, "bridge options drifted")
	}
	if in.IPv4BackendMissing {
		problems = append(problems, "IPv4 backend cannot see DOCKER-USER or raw table")
	}
	if in.IPv4BackendMismatch {
		problems = append(problems, "IPv4 backends disagree")
	}
	if in.ModulesErr != nil {
		problems = append(problems, "kernel modules: "+in.ModulesErr.Error())
	}
	if in.BRNetfilterErr != nil {
		problems = append(problems, "br_netfilter: "+in.BRNetfilterErr.Error())
	}
	if in.BridgeSysctlErr != nil {
		problems = append(problems, "bridge sysctl: "+in.BridgeSysctlErr.Error())
	}
	if in.IP6JumpErr != nil {
		problems = append(problems, "ip6tables jump: "+in.IP6JumpErr.Error())
	}
	if in.ARPBackendsMissing {
		problems = append(problems, "ebtables nat and nft ARP backends are both unavailable")
	}
	if !IsolationPublishLoopback(in.PublishBind) {
		problems = append(problems, "publish bind is not an IPv4 loopback")
	}
	if !IsolationGatewayPrivate(in.GatewayLinux) {
		problems = append(problems, "linux gateway is not a private IPv4 address")
	}
	if !IsolationGatewayPrivate(in.GatewayRedroid) {
		problems = append(problems, "redroid gateway is not a private IPv4 address")
	}
	if in.RuleInstallErr != nil {
		problems = append(problems, "rule install: "+in.RuleInstallErr.Error())
	}
	if in.ProxyURLSet && in.ListenerErr != nil {
		problems = append(problems, "proxy listener: "+in.ListenerErr.Error())
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("user isolation refused: %s", strings.Join(problems, "; "))
}

// HostNIC is one host interface as read from /sys. planUniqueVeth matches
// iflink to the container's ifindex and master to the bridge device.
type HostNIC struct {
	Name    string
	IfIndex int
	IfLink  int
	Master  string
	Address string
}

// planUniqueVeth returns the single host veth whose iflink equals the
// container ifindex and whose master is the bridge device. Zero or several
// matches is an error: the caller keeps the container pending and does not
// guess.
func planUniqueVeth(nics []HostNIC, containerIfIndex int, bridgeDev string) (string, error) {
	if containerIfIndex <= 0 || strings.TrimSpace(bridgeDev) == "" {
		return "", fmt.Errorf("veth match: missing ifindex or bridge")
	}
	found := ""
	n := 0
	for _, nic := range nics {
		if nic.IfLink == containerIfIndex && nic.Master == bridgeDev && nic.Name != "" {
			n++
			found = nic.Name
		}
	}
	if n != 1 {
		return "", fmt.Errorf("veth match: %d interfaces with iflink %d master %s", n, containerIfIndex, bridgeDev)
	}
	return found, nil
}

// RedroidObs is what the redroid mover has observed. NextRedroidStep does
// not talk to Docker. Target empty is pending. A fact flag set before the
// boot wait does not skip that wait.
type RedroidObs struct {
	Networks       []string
	Target         string
	Running        bool
	WantLock       bool
	VethChecked    bool
	VethOK         bool
	RestartChecked bool
	MappingStale   bool
	Restarted      bool
	BootDone       bool
	FactsChecked   bool
	FactNetwork    bool
	FactPort       bool
	FactConnect    bool
	FactRoute      bool
	ProxyWritten   bool
}

// NextRedroidStep is the move order. Connect the target before any other
// network is disconnected. A stopped container returns before the lock and
// before a restart. The proxy write is only after all four facts.
func NextRedroidStep(o RedroidObs) string {
	if strings.TrimSpace(o.Target) == "" {
		return "pending"
	}
	if !networkContains(o.Networks, o.Target) {
		return "connect-target"
	}
	if !networkExact(o.Networks, o.Target) {
		return "disconnect-other"
	}
	if !o.Running {
		return "stopped-done"
	}
	if o.WantLock && !o.VethChecked {
		return "lock-veth"
	}
	if o.WantLock && !o.VethOK {
		return "pending"
	}
	if !o.RestartChecked {
		return "check-mapping"
	}
	if o.Running && o.MappingStale && !o.Restarted {
		return "docker-restart"
	}
	if !o.BootDone {
		return "wait-boot"
	}
	if !o.FactsChecked {
		return "check-facts"
	}
	if !(o.FactNetwork && o.FactPort && o.FactConnect && o.FactRoute) {
		return "pending"
	}
	if !o.ProxyWritten {
		return "write-proxy"
	}
	return "clear-pending"
}

// publishedHost is the host IP in a "docker port" line such as
// "5555/tcp -> 127.0.0.1:1234". Empty output has no host.
func publishedHost(portText string) string {
	for _, line := range strings.Split(portText, "\n") {
		line = strings.TrimSpace(line)
		idx := strings.Index(line, "->")
		if idx < 0 {
			continue
		}
		rhs := strings.TrimSpace(line[idx+2:])
		host, _, err := net.SplitHostPort(rhs)
		if err != nil {
			if ip := net.ParseIP(rhs); ip != nil {
				return ip.String()
			}
			continue
		}
		if ip := net.ParseIP(host); ip != nil {
			return ip.String()
		}
		return host
	}
	return ""
}

// portShowsADB is the "docker port still shows adb" fact. Empty output
// fails it. A stored mapping on a stopped phone still matches this fact;
// mappingStale is what refuses to restart that phone.
func portShowsADB(portText string) bool {
	text := strings.TrimSpace(portText)
	if text == "" {
		return false
	}
	return strings.Contains(text, "5555") || publishedHost(text) != ""
}

// mappingStale is true only for a running phone whose published host IP is
// not the desired bind. Empty output is not stale: do not docker restart,
// and let the port fact fail instead. A stopped phone is never stale.
func mappingStale(portText, wantBind string, running bool) bool {
	if !running {
		return false
	}
	host := publishedHost(portText)
	if host == "" {
		return false
	}
	return host != strings.TrimSpace(wantBind)
}
