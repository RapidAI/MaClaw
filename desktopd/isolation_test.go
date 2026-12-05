package desktopd

import (
	"errors"
	"strings"
	"testing"
)

func joinRules(rules [][]string) string {
	return IsolationRuleText(rules)
}

func TestIsolationFlagOffIsNoop(t *testing.T) {
	if IsolationEnabled("") || IsolationEnabled("ON") || IsolationEnabled("yes") || IsolationEnabled("1") {
		t.Fatal("isolation enabled for a value other than on")
	}
	if !IsolationEnabled("on") || !IsolationEnabled("  on  ") {
		t.Fatal("on did not enable isolation")
	}
	if got := IsolationNetworkReason(false, []string{"bridge"}); got != "" {
		t.Fatalf("flag off and only bridge = %q", got)
	}
	if got := IsolationNetworkReason(false, nil); got != "" {
		t.Fatalf("flag off and empty networks = %q", got)
	}
	if args := LinuxIsolationRunArgs(false); args != nil {
		t.Fatalf("flag off linux args = %v", args)
	}
	joined := strings.Join(LinuxIsolationRunArgs(true), " ")
	for _, want := range []string{
		"--network " + IsolationBridgeDesktops,
		"--cap-drop NET_RAW",
		"--pids-limit " + IsolationPidsLimit,
		"net.ipv6.conf.all.disable_ipv6=1",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("flag on args missing %q: %s", want, joined)
		}
	}
	for _, banned := range []string{"--userns", "no-new-privileges", "--privileged", "--cap-drop NET_ADMIN", "--cap-drop SYS_ADMIN"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("flag on args contain %q: %s", banned, joined)
		}
	}
}

func TestIsolationNetworkReasonsAreExclusive(t *testing.T) {
	offExact := IsolationNetworkReason(false, []string{IsolationBridgeDesktops})
	if offExact != IsolationReasonLeaveDesktops || strings.Contains(offExact, IsolationReasonNotOnDesktops) {
		t.Fatalf("flag off exact = %q", offExact)
	}
	offDual := IsolationNetworkReason(false, []string{IsolationBridgeDesktops, "bridge"})
	if offDual != IsolationReasonLeaveDesktops {
		t.Fatalf("flag off dual-homed = %q", offDual)
	}
	if IsolationNetworkReason(false, []string{"bridge"}) != "" {
		t.Fatal("flag off default bridge yielded a network reason")
	}
	for _, nets := range [][]string{nil, {"bridge"}, {IsolationBridgeDesktops, IsolationBridgeRedroid}, {IsolationBridgeDesktops, IsolationBridgeDesktops, "bridge"}} {
		got := IsolationNetworkReason(true, nets)
		if got != IsolationReasonNotOnDesktops {
			t.Fatalf("flag on %v = %q", nets, got)
		}
		if strings.Contains(got, IsolationReasonLeaveDesktops) {
			t.Fatalf("flag on also returned the rollback sentence: %q", got)
		}
	}
	if got := IsolationNetworkReason(true, []string{IsolationBridgeDesktops, IsolationBridgeDesktops}); got != "" {
		t.Fatalf("flag on exact with a duplicate = %q", got)
	}
	if got := IsolationNetworkReason(true, []string{IsolationBridgeDesktops}); got != "" {
		t.Fatalf("flag on exact = %q", got)
	}
}

func TestIsolationFirewallText(t *testing.T) {
	filter := IsolationFilterRules(IsolationDevDesktops, IsolationDevRedroid, "172.18.0.1", "172.19.0.1", "18083")
	text := joinRules(filter)
	for _, want := range []string{
		"169.254.0.0/16",
		"100.64.0.0/10",
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"-i br-maclaw -o br-redroid -j DROP",
		"-i br-redroid -o br-maclaw -j DROP",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("filter missing %q:\n%s", want, text)
		}
	}
	last := filter[len(filter)-1]
	if strings.Join(last, " ") != "-A MACLAW-ISOLATION -j RETURN" {
		t.Fatalf("filter does not end in RETURN: %v", last)
	}
	for _, rule := range filter {
		joined := strings.Join(rule, " ")
		if !strings.Contains(joined, "-j DROP") {
			continue
		}
		if !strings.Contains(joined, " -d ") && !strings.Contains(joined, " -o ") {
			t.Fatalf("filter drop has no destination: %s", joined)
		}
	}
	if strings.Contains(text, "--dport") {
		t.Fatal("filter opened the proxy port; that exception belongs on INPUT")
	}

	noPort := joinRules(IsolationInputRules(IsolationDevDesktops, IsolationDevRedroid, "172.18.0.1", "172.19.0.1", ""))
	if strings.Contains(noPort, "--dport") {
		t.Fatal("empty proxy port still wrote an INPUT exception")
	}
	withPort := IsolationInputRules(IsolationDevDesktops, IsolationDevRedroid, "172.18.0.1", "172.19.0.1", "18083")
	inText := joinRules(withPort)
	for _, want := range []string{
		"-i br-maclaw -d 172.18.0.1 -p tcp --dport 18083 -j RETURN",
		"-i br-redroid -d 172.19.0.1 -p tcp --dport 18083 -j RETURN",
		"-i br-maclaw -j DROP",
		"-i br-redroid -j DROP",
		"-i docker0 -d 172.18.0.1 -j DROP",
		"-i docker0 -d 172.19.0.1 -j DROP",
		"-A MACLAW-INPUT -j RETURN",
	} {
		if !strings.Contains(inText, want) {
			t.Fatalf("input missing %q:\n%s", want, inText)
		}
	}
	if strings.Join(withPort[len(withPort)-1], " ") != "-A MACLAW-INPUT -j RETURN" {
		t.Fatal("input does not end in RETURN")
	}
}

func TestIsolationIPv6JumpText(t *testing.T) {
	text := joinRules(append(IsolationIPv6Prelude(), IsolationIP6DropRules(IsolationDevDesktops, IsolationDevRedroid)...))
	for _, want := range []string{
		"modprobe br_netfilter",
		"net.bridge.bridge-nf-call-ip6tables=1",
		"ip6tables -N DOCKER-USER",
		"ip6tables -I FORWARD 1 -j DOCKER-USER",
		"ip6tables -I DOCKER-USER 1 -j MACLAW-ISOLATION6",
		"-A MACLAW-ISOLATION6 -i br-maclaw -j DROP",
		"-A MACLAW-ISOLATION6 -i br-redroid -j DROP",
		"-A MACLAW-ISOLATION6 -j RETURN",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("ipv6 text missing %q:\n%s", want, text)
		}
	}
	jumps := joinRules(IsolationJumpRules())
	for _, want := range []string{
		"-I INPUT 1 -j MACLAW-INPUT",
		"-I DOCKER-USER 1 -j MACLAW-ISOLATION",
		"-t raw -I PREROUTING 1 -j MACLAW-ISOLATION-RAW",
	} {
		if !strings.Contains(jumps, want) {
			t.Fatalf("jump missing %q: %s", want, jumps)
		}
	}
}

func healthyEnable() IsolationEnableCheck {
	return IsolationEnableCheck{
		GatewayLinux:   "172.18.0.1",
		GatewayRedroid: "172.19.0.1",
	}
}

func TestIsolationEnableFatalTable(t *testing.T) {
	if err := IsolationEnableFatal(healthyEnable()); err != nil {
		t.Fatal(err)
	}
	bind, err := ParsePublishBind("10.1.1.1")
	if err != nil || bind != "10.1.1.1" {
		t.Fatalf("ParsePublishBind(10.1.1.1) = %q %v", bind, err)
	}
	cases := []struct {
		name string
		mut  func(*IsolationEnableCheck)
	}{
		{"rfc1918 publish", func(c *IsolationEnableCheck) { c.PublishBind = "10.1.1.1" }},
		{"ipv6 publish", func(c *IsolationEnableCheck) { c.PublishBind = "::1" }},
		{"empty linux gateway", func(c *IsolationEnableCheck) { c.GatewayLinux = "" }},
		{"unspecified gateway", func(c *IsolationEnableCheck) { c.GatewayLinux = "0.0.0.0" }},
		{"link-local gateway", func(c *IsolationEnableCheck) { c.GatewayRedroid = "fe80::1" }},
		{"arp backends", func(c *IsolationEnableCheck) { c.ARPBackendsMissing = true }},
		{"ip6 jump", func(c *IsolationEnableCheck) { c.IP6JumpErr = errors.New("no chain") }},
		{"listener while proxy set", func(c *IsolationEnableCheck) {
			c.ProxyURLSet = true
			c.ListenerErr = errors.New("bind")
		}},
		{"bridge drift", func(c *IsolationEnableCheck) { c.BridgeOptionDrift = true }},
		{"backend mismatch", func(c *IsolationEnableCheck) { c.IPv4BackendMismatch = true }},
		{"br_netfilter", func(c *IsolationEnableCheck) { c.BRNetfilterErr = errors.New("modprobe") }},
		{"bridge sysctl", func(c *IsolationEnableCheck) { c.BridgeSysctlErr = errors.New("write") }},
		{"rule install", func(c *IsolationEnableCheck) { c.RuleInstallErr = errors.New("iptables") }},
		{"bridge create", func(c *IsolationEnableCheck) { c.BridgeCreateErr = errors.New("create") }},
	}
	for _, tc := range cases {
		in := healthyEnable()
		tc.mut(&in)
		err := IsolationEnableFatal(in)
		if err == nil || !strings.HasPrefix(err.Error(), "user isolation refused:") {
			t.Fatalf("%s: got %v", tc.name, err)
		}
	}
	unset := healthyEnable()
	unset.ListenerErr = errors.New("bind")
	if err := IsolationEnableFatal(unset); err != nil {
		t.Fatalf("unset proxy URL must not refuse startup: %v", err)
	}
	if IsolationPublishLoopback("") != true {
		t.Fatal("empty publish bind is the default loopback")
	}
}

func TestIsolationProxyURLRejectsOpenBinds(t *testing.T) {
	if got, err := IsolationProxyURL("", "172.18.0.1"); err != nil || got != "" {
		t.Fatalf("empty configured = %q %v", got, err)
	}
	got, err := IsolationProxyURL("http://172.17.0.1:18083", "172.18.0.1")
	if err != nil || got != "http://172.18.0.1:18083" {
		t.Fatalf("rewrite = %q %v", got, err)
	}
	for _, gw := range []string{"0.0.0.0", "fe80::1", "127.0.0.1", "8.8.8.8", ""} {
		if _, err := IsolationProxyURL("http://172.17.0.1:18083", gw); err == nil {
			t.Fatalf("gateway %q was accepted", gw)
		}
	}
	if isolationLiveProxyPortRejected("http://172.17.0.1:18083", "http://172.18.0.1:18083") {
		t.Fatal("host-only change was rejected")
	}
	if !isolationLiveProxyPortRejected("http://172.17.0.1:18083", "http://172.18.0.1:18084") {
		t.Fatal("port change was allowed")
	}
	if !isolationLiveProxyPortRejected("http://172.17.0.1:18083", "") {
		t.Fatal("clearing the URL was allowed")
	}
}

func TestIsolationReconcileNoticesADeletedJump(t *testing.T) {
	desired := IsolationRuleText(IsolationJumpRules())
	sum := IsolationRuleChecksum(desired)
	if !IsolationShouldReinstall("stale", desired, sum) {
		t.Fatal("stale live rules were treated as current")
	}
	if !IsolationShouldReinstall("", desired, sum) {
		t.Fatal("a deleted jump was not repaired")
	}
	if IsolationShouldReinstall(desired, desired, sum) {
		t.Fatal("matching live rules asked for another install")
	}
	if !IsolationShouldReinstall(desired, desired, "old") {
		t.Fatal("a checksum change with matching text was ignored")
	}
}

func TestNextRedroidStepOrder(t *testing.T) {
	obs := RedroidObs{Target: IsolationBridgeRedroid, Networks: []string{"bridge"}, Running: true, WantLock: true}
	if got := NextRedroidStep(obs); got != "connect-target" {
		t.Fatalf("first step = %q", got)
	}
	obs.Networks = []string{"bridge", IsolationBridgeRedroid}
	if got := NextRedroidStep(obs); got != "disconnect-other" {
		t.Fatalf("dual-homed = %q", got)
	}
	obs.Networks = []string{IsolationBridgeRedroid}
	obs.Running = false
	obs.MappingStale = true
	obs.FactsChecked = true
	if got := NextRedroidStep(obs); got != "stopped-done" {
		t.Fatalf("stopped = %q", got)
	}
	obs.Running = true
	if got := NextRedroidStep(obs); got != "lock-veth" {
		t.Fatalf("exact but unlocked = %q", got)
	}
	obs.VethChecked = true
	obs.VethOK = false
	if got := NextRedroidStep(obs); got != "pending" {
		t.Fatalf("lock failed = %q", got)
	}
	obs.VethOK = true
	obs.FactsChecked = true
	obs.BootDone = false
	if got := NextRedroidStep(obs); got != "check-mapping" {
		t.Fatalf("before mapping check = %q", got)
	}
	obs.RestartChecked = true
	obs.MappingStale = true
	if got := NextRedroidStep(obs); got != "docker-restart" {
		t.Fatalf("stale mapping = %q", got)
	}
	obs.Restarted = true
	if got := NextRedroidStep(obs); got != "wait-boot" {
		t.Fatalf("facts before boot = %q", got)
	}
	obs.BootDone = true
	obs.FactsChecked = false
	if got := NextRedroidStep(obs); got != "check-facts" {
		t.Fatalf("after boot = %q", got)
	}
	obs.FactsChecked = true
	obs.FactNetwork, obs.FactPort, obs.FactConnect, obs.FactRoute = true, true, true, true
	obs.ProxyWritten = true
	if got := NextRedroidStep(obs); got != "clear-pending" {
		t.Fatalf("done = %q", got)
	}
	obs.Networks = []string{"bridge", IsolationBridgeRedroid}
	if got := NextRedroidStep(obs); got != "disconnect-other" {
		t.Fatalf("dual-homed with proxy already written = %q", got)
	}
	if got := NextRedroidStep(RedroidObs{}); got != "pending" {
		t.Fatalf("empty target = %q", got)
	}
	if mappingStale("5555/tcp -> 0.0.0.0:1234", "127.0.0.1", false) {
		t.Fatal("a stopped phone was treated as a stale mapping")
	}
	if mappingStale("", "127.0.0.1", true) {
		t.Fatal("empty docker port restarted a running phone")
	}
	if !mappingStale("5555/tcp -> 0.0.0.0:1234", "127.0.0.1", true) {
		t.Fatal("0.0.0.0 publish was not stale")
	}
	if !portShowsADB("5555/tcp -> 127.0.0.1:1234") || portShowsADB("") {
		t.Fatal("port fact mismatched")
	}
	veth, err := planUniqueVeth([]HostNIC{{Name: "veth1", IfLink: 12, Master: IsolationDevRedroid}}, 12, IsolationDevRedroid)
	if err != nil || veth != "veth1" {
		t.Fatalf("unique veth = %q %v", veth, err)
	}
	if _, err := planUniqueVeth([]HostNIC{
		{Name: "a", IfLink: 12, Master: IsolationDevRedroid},
		{Name: "b", IfLink: 12, Master: IsolationDevRedroid},
	}, 12, IsolationDevRedroid); err == nil {
		t.Fatal("two veths were accepted")
	}
}

func TestIsolationLegacyListenerFollowsPendingCount(t *testing.T) {
	if !IsolationLegacyListenerOpen(1) || IsolationLegacyListenerOpen(0) {
		t.Fatal("legacy listener lifetime did not follow the pending count")
	}
	arp := joinRules(IsolationARPRules("ebtables", "veth0", "172.19.0.2", "02:42:ac:13:00:02"))
	if !strings.Contains(arp, "--arp-ip-src") || !strings.Contains(arp, "--arp-mac-src") {
		t.Fatalf("arp rules = %s", arp)
	}
	if IsolationARPRules("missing", "veth0", "172.19.0.2", "02:42:ac:13:00:02") != nil {
		t.Fatal("unknown arp backend produced rules")
	}
	pin := joinRules(IsolationSourcePinRules("veth0", "172.18.0.2"))
	if !strings.Contains(pin, "--physdev-in veth0") || !strings.Contains(pin, "! -s 172.18.0.2") {
		t.Fatalf("source pin = %s", pin)
	}
	create := strings.Join(IsolationNetworkCreateArgs(IsolationBridgeDesktops, IsolationDevDesktops), " ")
	for _, want := range []string{"enable_icc=false", "enable_ip_masquerade=true", "--ipv6=false", "bridge.name=br-maclaw", IsolationBridgeDesktops} {
		if !strings.Contains(create, want) {
			t.Fatalf("network create missing %q: %s", want, create)
		}
	}
	gw, drift := IsolationBridgeOptionsDrift(IsolationDevDesktops, "br-maclaw|false|true|false|172.18.0.1")
	if drift || gw != "172.18.0.1" {
		t.Fatalf("healthy bridge drift=%v gw=%s", drift, gw)
	}
	if _, drift := IsolationBridgeOptionsDrift(IsolationDevDesktops, "br-maclaw||true||172.18.0.1"); !drift {
		t.Fatal("absent icc was not drift")
	}
}

func TestIsolationIP6ForwardJumpDrop(t *testing.T) {
	own := "-N DOCKER-USER\n-P DOCKER-USER ACCEPT\n-A DOCKER-USER -j " + IsolationChainIP6 + "\n"
	if !isolationIP6ForwardJumpShouldDrop("") || !isolationIP6ForwardJumpShouldDrop("-N DOCKER-USER\n-P DOCKER-USER ACCEPT\n") {
		t.Fatal("an empty DOCKER-USER kept the FORWARD jump")
	}
	if !isolationIP6ForwardJumpShouldDrop(own) {
		t.Fatal("our jump alone kept the FORWARD jump")
	}
	if !isolationIP6ForwardJumpShouldDrop("-I DOCKER-USER 1 -j " + IsolationChainIP6 + "\n") {
		t.Fatal("the inserted form of our jump kept the FORWARD jump")
	}
	withReturn := own + "-A DOCKER-USER -j RETURN\n"
	if isolationIP6ForwardJumpShouldDrop(withReturn) {
		t.Fatal("Docker RETURN was treated as our rule")
	}
	if isolationIP6ForwardJumpShouldDrop("-A DOCKER-USER -j RETURN\n") {
		t.Fatal("a Docker-only chain dropped FORWARD")
	}
	if isolationIP6ForwardJumpShouldDrop("-A DOCKER-USER -p ipv6-icmp -j " + IsolationChainIP6 + "\n") {
		t.Fatal("a matched jump to our chain dropped FORWARD")
	}
}

func TestIsolationRollbackFirewallArgs(t *testing.T) {
	ebt := "" +
		"-P PREROUTING ACCEPT\n" +
		"-A PREROUTING -i docker0 -j ACCEPT\n" +
		"-A PREROUTING -i veth0 ! --arp-ip-src 172.19.0.2 -j DROP\n" +
		"-A PREROUTING -i veth0 ! --arp-mac-src 02:42:ac:13:00:02 -j DROP\n" +
		"-A PREROUTING -i veth0 --arp-ip-src 172.19.0.2 -j ACCEPT\n"
	nft := "" +
		"iifname \"veth0\" arp saddr ip != 172.19.0.2 drop # handle 5\n" +
		"iifname \"veth0\" arp saddr ether != 02:42:ac:13:00:02 drop # handle 6\n" +
		"iifname \"docker0\" accept # handle 7\n" +
		"arp saddr ip != 172.19.0.9 drop\n"
	kept := isolationRollbackFirewallArgs("iptables", false, ebt, nft)
	if ruleArgv(kept, "ip6tables", "-D", "FORWARD", "-j", "DOCKER-USER") {
		t.Fatal("Docker-owned DOCKER-USER still deleted FORWARD")
	}
	if !ruleArgv(kept, "ip6tables", "-D", "DOCKER-USER", "-j", IsolationChainIP6) {
		t.Fatal("MACLAW-ISOLATION6 jump was not deleted")
	}
	if !ruleArgv(kept, "iptables", "-t", "raw", "-F", IsolationChainRaw) || !ruleArgv(kept, "iptables", "-t", "raw", "-X", IsolationChainRaw) {
		t.Fatalf("source pin chain was not removed: %v", kept)
	}
	if flushedDockerUser(kept) {
		t.Fatalf("DOCKER-USER was flushed: %v", kept)
	}
	if !ruleArgv(kept, "ebtables", "-t", "nat", "-D", "PREROUTING", "-i", "veth0", "!", "--arp-ip-src", "172.19.0.2", "-j", "DROP") {
		t.Fatal("arp ip drop was not deleted")
	}
	if !ruleArgv(kept, "ebtables", "-t", "nat", "-D", "PREROUTING", "-i", "veth0", "!", "--arp-mac-src", "02:42:ac:13:00:02", "-j", "DROP") {
		t.Fatal("arp mac drop was not deleted")
	}
	if ruleArgv(kept, "ebtables", "-t", "nat", "-D", "PREROUTING", "-i", "docker0", "-j", "ACCEPT") {
		t.Fatal("unrelated ebtables ACCEPT was deleted")
	}
	if ruleArgv(kept, "ebtables", "-t", "nat", "-D", "PREROUTING", "-i", "veth0", "--arp-ip-src", "172.19.0.2", "-j", "ACCEPT") {
		t.Fatal("arp ACCEPT was deleted")
	}
	if !ruleArgv(kept, "nft", "delete", "rule", "bridge", "maclaw", "prerouting", "handle", "5") ||
		!ruleArgv(kept, "nft", "delete", "rule", "bridge", "maclaw", "prerouting", "handle", "6") {
		t.Fatal("nft arp handles were not deleted")
	}
	if ruleArgv(kept, "nft", "delete", "rule", "bridge", "maclaw", "prerouting", "handle", "7") {
		t.Fatal("unrelated nft handle was deleted")
	}
	dropped := isolationRollbackFirewallArgs("iptables", true, "", "")
	if !ruleArgv(dropped, "ip6tables", "-D", "FORWARD", "-j", "DOCKER-USER") {
		t.Fatal("our FORWARD jump was kept when DOCKER-USER had no other rule")
	}
	if flushedDockerUser(dropped) {
		t.Fatal("empty DOCKER-USER was flushed")
	}
	for _, argv := range dropped {
		if len(argv) > 0 && (argv[0] == "ebtables" || argv[0] == "nft") {
			t.Fatalf("empty ARP listings still deleted: %v", argv)
		}
	}
	if args := isolationRollbackFirewallArgs("", false, "", ""); !ruleArgv(args, "iptables", "-D", "INPUT", "-j", IsolationChainInput) {
		t.Fatal("empty iptables bin did not default")
	}
}

func ruleArgv(rules [][]string, want ...string) bool {
	for _, rule := range rules {
		if len(rule) != len(want) {
			continue
		}
		match := true
		for i := range want {
			if rule[i] != want[i] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func flushedDockerUser(rules [][]string) bool {
	for _, rule := range rules {
		for i := 0; i+1 < len(rule); i++ {
			if (rule[i] == "-F" || rule[i] == "-X") && rule[i+1] == "DOCKER-USER" {
				return true
			}
		}
	}
	return false
}
