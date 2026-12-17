package desktopd

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"text/template"
	"time"
)

func isolationEnableTestService(t *testing.T, run func(context.Context, ...string) (string, error), host func(context.Context, ...string) (string, error)) *Service {
	t.Helper()
	if run == nil {
		run = func(_ context.Context, args ...string) (string, error) {
			if len(args) >= 2 && args[0] == "network" && args[1] == "inspect" {
				if args[len(args)-1] == IsolationBridgeDesktops {
					return "br-maclaw|false|true|false|" + IsolationGatewayDesktops + "|idL|" + IsolationSubnetDesktops, nil
				}
				return "br-redroid|false|true|false|" + IsolationGatewayRedroid + "|idR|" + IsolationSubnetRedroid, nil
			}
			return "", nil
		}
	}
	if host == nil {
		host = func(context.Context, ...string) (string, error) { return "", nil }
	}
	return &Service{UserIsolation: true, PublishBind: "127.0.0.1", Run: run, RunHost: host}
}

func TestIsolationPreseedKeepsLegacyListenerUntilAllClear(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	proxy := NewForwardProxy(ProxyConfig{Addrs: []string{"127.0.0.1:0", "127.0.0.1:0"}, Anonymous: true})
	if err := proxy.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proxy.Stop() })
	if len(proxy.listeners) < 2 {
		t.Fatalf("listeners=%d", len(proxy.listeners))
	}
	legacy := proxy.listeners[0].Addr().String()
	other := proxy.listeners[1].Addr().String()
	svc := &Service{
		UserIsolation:       true,
		isolationProxy:      proxy,
		isolationLegacyAddr: legacy,
		isolationLegacyOpen: true,
	}
	svc.Run = func(_ context.Context, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "ps" {
			line := strings.Join(args, " ")
			switch {
			case strings.Contains(line, "name=^maclaw-desktop-"):
				return "maclaw-desktop-a\n", nil
			case strings.Contains(line, "name=^maclaw-work-"):
				return "maclaw-work-b\n", nil
			default:
				return "maclaw-redroid-c\n", nil
			}
		}
		return "", nil
	}
	if seeded := svc.preseedIsolationPending(ctx); seeded != 3 {
		t.Fatalf("seeded=%d", seeded)
	}
	st := svc.IsolationStatus()
	if st.Pending != 3 || st.Phase != "migrating" || st.PendingDetail["maclaw-desktop-a"] != "migrating" {
		t.Fatalf("preseed status %+v", st)
	}
	if !dialOnce(legacy) {
		t.Fatal("legacy listener closed right after preseed")
	}
	// An early create/start success for one container must not close the
	// legacy listener while the other two are still migrated.
	svc.noteIsolationPending("maclaw-desktop-a", false)
	if !dialOnce(legacy) {
		t.Fatal("legacy closed after one container cleared while others pending")
	}
	svc.noteIsolationPending("maclaw-work-b", false)
	svc.noteIsolationPending("maclaw-redroid-c", false)
	if dialOnce(legacy) {
		t.Fatal("legacy stayed open after the preseeded set emptied")
	}
	if !dialOnce(other) {
		t.Fatal("bridge listener closed with the legacy one")
	}
	if got := svc.IsolationStatus(); got.Pending != 0 || got.Phase != "ready" {
		t.Fatalf("final status %+v", got)
	}
}

func TestIsolationEnableSweepsAsyncAndHealthStaysReachable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	release := make(chan struct{})
	started := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	psCalls := 0
	svc := isolationEnableTestService(t, func(c context.Context, args ...string) (string, error) {
		if len(args) >= 2 && args[0] == "network" && args[1] == "inspect" {
			if args[len(args)-1] == IsolationBridgeDesktops {
				return "br-maclaw|false|true|false|" + IsolationGatewayDesktops + "|idL|" + IsolationSubnetDesktops, nil
			}
			return "br-redroid|false|true|false|" + IsolationGatewayRedroid + "|idR|" + IsolationSubnetRedroid, nil
		}
		if len(args) > 0 && args[0] == "ps" {
			mu.Lock()
			psCalls++
			n := psCalls
			mu.Unlock()
			if n > 3 {
				once.Do(func() { close(started) })
				select {
				case <-release:
				case <-c.Done():
					return "", c.Err()
				}
			}
		}
		return "", nil
	}, nil)
	if err := svc.EnableUserIsolation(ctx, IsolationProxyStart{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("background sweep did not start")
	}
	// While the sweep is blocked in docker ps, the health handler must answer.
	h := Handler(svc, "tok", "", nil, nil)
	type result struct {
		code int
		body string
	}
	done := make(chan result, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/v1/health", nil)
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		done <- result{rec.Code, rec.Body.String()}
	}()
	select {
	case res := <-done:
		if res.code != http.StatusOK {
			t.Fatalf("health status %d", res.code)
		}
		for _, want := range []string{`"enabled":true`, `"phase":"migrating"`, `"redroid_privileged":true`, `"binderfs_ok":`} {
			if !strings.Contains(res.body, want) {
				t.Fatalf("health missing %s: %s", want, res.body)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("health handler blocked while sweep was running")
	}
	close(release)
	svc.WaitIsolationSweep()
	if st := svc.IsolationStatus(); st.Phase != "ready" || st.Pending != 0 {
		t.Fatalf("status after sweep %+v", st)
	}
}

func TestIsolationProbeARPRequiresNatTable(t *testing.T) {
	var calls [][]string
	svc := &Service{RunHost: func(_ context.Context, args ...string) (string, error) {
		calls = append(calls, append([]string(nil), args...))
		if len(args) >= 3 && args[0] == "ebtables" && args[1] == "-t" && args[2] == "nat" {
			return "", nil
		}
		return "", errors.New("kernel doesn't support filter table")
	}}
	backend, missing := svc.probeARPBackend(context.Background())
	if backend != "ebtables" || missing {
		t.Fatalf("backend=%q missing=%v", backend, missing)
	}
	if !hostArgv(calls, "ebtables", "-t", "nat", "-L", "PREROUTING", "--Lx") {
		t.Fatalf("probe did not list the nat table: %v", calls)
	}
	for _, c := range calls {
		if len(c) >= 2 && c[0] == "ebtables" && c[1] != "-t" {
			t.Fatalf("probe used a non-nat ebtables call: %v", c)
		}
	}

	nft := &Service{RunHost: func(_ context.Context, args ...string) (string, error) {
		if len(args) >= 4 && args[0] == "nft" && args[1] == "list" && args[2] == "chain" {
			return "", nil
		}
		return "", errors.New("no")
	}}
	if b, m := nft.probeARPBackend(context.Background()); b != "nft" || m {
		t.Fatalf("nft fallback backend=%q missing=%v", b, m)
	}
	none := &Service{RunHost: func(context.Context, ...string) (string, error) { return "", errors.New("no") }}
	if b, m := none.probeARPBackend(context.Background()); b != "" || !m {
		t.Fatalf("missing backend=%q missing=%v", b, m)
	}
}

func TestIsolationProbeIPv4RequiresRawTable(t *testing.T) {
	svc := &Service{RunHost: func(_ context.Context, args ...string) (string, error) {
		if len(args) >= 4 && args[0] == "iptables" && args[1] == "-t" && args[2] == "raw" {
			return "", errors.New("no raw table")
		}
		if len(args) >= 3 && args[0] == "iptables" && args[1] == "-t" && args[2] == "filter" {
			return "", nil
		}
		return "", errors.New("missing")
	}}
	bin, missing, mismatch := svc.probeIPv4Backend(context.Background())
	if bin != "iptables" || !missing || mismatch {
		t.Fatalf("bin=%q missing=%v mismatch=%v", bin, missing, mismatch)
	}
}

func TestIsolationPreflightAndBoot(t *testing.T) {
	var calls [][]string
	svc := &Service{RunHost: func(_ context.Context, args ...string) (string, error) {
		calls = append(calls, append([]string(nil), args...))
		line := strings.Join(args, " ")
		switch {
		case strings.HasPrefix(line, "modprobe -n "):
			return "", nil
		case line == "sysctl -n net.bridge.bridge-nf-call-ip6tables":
			return "1", nil
		case line == "uname -r":
			return "4.15.0-213-generic", nil
		case line == "ip -4 route show":
			return "172.30.0.0/24 dev " + IsolationDevDesktops + " proto kernel scope link src " + IsolationGatewayDesktops, nil
		default:
			return "", nil
		}
	}}
	report := svc.CheckIsolationPreflight(context.Background())
	if !report.OK {
		t.Fatalf("preflight failed: %+v", report)
	}
	kernelFound := false
	for _, c := range report.Checks {
		if c.Name == "kernel" {
			kernelFound = true
			if c.Required || c.OK {
				t.Fatalf("kernel 4.15 should be a non-fatal risk: %+v", c)
			}
		}
	}
	if !kernelFound {
		t.Fatal("preflight omitted the kernel risk check")
	}
	if !hostArgv(calls, "ebtables", "-t", "nat", "-L", "PREROUTING", "--Lx") {
		t.Fatalf("preflight did not check ebtables nat: %v", calls)
	}

	bad := &Service{RunHost: func(_ context.Context, args ...string) (string, error) {
		if strings.Join(args, " ") == "sysctl -n net.bridge.bridge-nf-call-ip6tables" {
			return "0", nil
		}
		if strings.Join(args, " ") == "uname -r" {
			return "5.4.0", nil
		}
		return "", nil
	}}
	if rep := bad.CheckIsolationPreflight(context.Background()); rep.OK {
		t.Fatalf("sysctl 0 preflight passed: %+v", rep)
	}
	conflict := &Service{RunHost: func(_ context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		switch {
		case line == "sysctl -n net.bridge.bridge-nf-call-ip6tables":
			return "1", nil
		case line == "ip -4 route show":
			return "172.30.0.0/24 dev br-other proto kernel scope link", nil
		case line == "uname -r":
			return "5.4.0", nil
		default:
			return "", nil
		}
	}}
	if rep := conflict.CheckIsolationPreflight(context.Background()); rep.OK {
		t.Fatalf("subnet conflict preflight passed: %+v", rep)
	}

	var bootCalls [][]string
	boot := &Service{RunHost: func(_ context.Context, args ...string) (string, error) {
		bootCalls = append(bootCalls, append([]string(nil), args...))
		return "", nil
	}}
	if err := boot.ApplyIsolationBoot(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, mod := range IsolationRequiredModules {
		if !hostArgv(bootCalls, "modprobe", mod) {
			t.Fatalf("boot did not load %s: %v", mod, bootCalls)
		}
	}
	if !hostArgv(bootCalls, "sysctl", "-w", "net.bridge.bridge-nf-call-ip6tables=1") {
		t.Fatalf("boot did not set the bridge sysctl: %v", bootCalls)
	}
	failing := &Service{RunHost: func(_ context.Context, args ...string) (string, error) {
		if len(args) >= 2 && args[0] == "modprobe" && args[1] == "ebtable_nat" {
			return "", errors.New("module missing")
		}
		return "", nil
	}}
	if err := failing.ApplyIsolationBoot(context.Background()); err == nil || !strings.Contains(err.Error(), "ebtable_nat") {
		t.Fatalf("boot missing module err=%v", err)
	}
}

func TestIsolationFixedBridgeArgsAndOwnershipCleanup(t *testing.T) {
	joined := strings.Join(IsolationNetworkCreateArgs(IsolationBridgeDesktops, IsolationDevDesktops), " ")
	for _, want := range []string{"--subnet " + IsolationSubnetDesktops, "--gateway " + IsolationGatewayDesktops, "bridge.name=" + IsolationDevDesktops} {
		if !strings.Contains(joined, want) {
			t.Fatalf("desktop create missing %q: %s", want, joined)
		}
	}
	redroid := strings.Join(IsolationNetworkCreateArgs(IsolationBridgeRedroid, IsolationDevRedroid), " ")
	for _, want := range []string{"--subnet " + IsolationSubnetRedroid, "--gateway " + IsolationGatewayRedroid} {
		if !strings.Contains(redroid, want) {
			t.Fatalf("redroid create missing %q: %s", want, redroid)
		}
	}
	healthy := "br-maclaw|false|true|false|" + IsolationGatewayDesktops + "|id|" + IsolationSubnetDesktops
	if IsolationBridgeAddressDrift(IsolationBridgeDesktops, healthy) {
		t.Fatal("fixed gateway reported as drift")
	}
	if !IsolationBridgeAddressDrift(IsolationBridgeDesktops, strings.Replace(healthy, IsolationGatewayDesktops, "172.18.0.1", 1)) {
		t.Fatal("old gateway was not drift")
	}
	if !IsolationBridgeAddressDrift(IsolationBridgeDesktops, strings.Replace(healthy, IsolationSubnetDesktops, "172.18.0.0/16", 1)) {
		t.Fatal("old subnet was not drift")
	}

	var calls [][]string
	created := false
	svc := &Service{UserIsolation: true, PublishBind: "10.0.0.5", Run: func(_ context.Context, args ...string) (string, error) {
		calls = append(calls, append([]string(nil), args...))
		if len(args) >= 2 && args[0] == "network" && args[1] == "inspect" {
			if args[len(args)-1] == IsolationBridgeDesktops {
				if !created {
					return "", errors.New("Error: No such network: maclaw-desktops")
				}
				return healthy, nil
			}
			return "br-redroid|false|true|false|" + IsolationGatewayRedroid + "|idR|" + IsolationSubnetRedroid, nil
		}
		if len(args) >= 2 && args[0] == "network" && args[1] == "create" {
			if args[len(args)-1] == IsolationBridgeDesktops {
				created = true
			}
			return "id", nil
		}
		return "", nil
	}, RunHost: func(context.Context, ...string) (string, error) { return "", nil }}
	err := svc.EnableUserIsolation(context.Background(), IsolationProxyStart{})
	if err == nil || !strings.Contains(err.Error(), "publish bind") {
		t.Fatalf("err=%v", err)
	}
	createAt := -1
	rmAt := -1
	for i, c := range calls {
		if len(c) >= 3 && c[0] == "network" && c[1] == "create" {
			line := strings.Join(c, " ")
			if strings.Contains(line, IsolationBridgeDesktops) && strings.Contains(line, "--subnet "+IsolationSubnetDesktops) && strings.Contains(line, "--gateway "+IsolationGatewayDesktops) {
				createAt = i
			}
		}
		if len(c) >= 3 && c[0] == "network" && c[1] == "rm" && c[2] == IsolationBridgeDesktops {
			rmAt = i
		}
		if len(c) >= 3 && c[0] == "network" && c[1] == "rm" && c[2] == IsolationBridgeRedroid {
			t.Fatalf("removed a pre-existing bridge: %v", c)
		}
	}
	if createAt < 0 || rmAt < 0 || rmAt < createAt {
		t.Fatalf("created bridge not cleaned: create=%d rm=%d %v", createAt, rmAt, calls)
	}
}

func TestIsolationRollbackCleansResidualRulesWithoutBridges(t *testing.T) {
	var host [][]string
	svc := &Service{
		Run: func(_ context.Context, args ...string) (string, error) {
			if len(args) >= 2 && args[0] == "network" && args[1] == "inspect" {
				return "", errors.New("Error: No such network")
			}
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			host = append(host, append([]string(nil), args...))
			line := strings.Join(args, " ")
			switch line {
			case "iptables -t filter -S " + IsolationChainInput:
				return "-N " + IsolationChainInput, nil
			case "ip6tables -S DOCKER-USER", "ebtables -t nat -L PREROUTING --Lx", "nft -a list chain bridge maclaw prerouting":
				return "", errors.New("no table")
			default:
				if strings.Contains(line, " -S ") {
					return "", errors.New("no chain")
				}
				return "", nil
			}
		},
	}
	svc.SweepIsolationRollback(context.Background())
	if !hostArgv(host, "iptables", "-D", "INPUT", "-j", IsolationChainInput) {
		t.Fatalf("residual jump was not removed: %v", host)
	}
	if !hostArgv(host, "iptables", "-t", "filter", "-X", IsolationChainInput) {
		t.Fatalf("residual chain was not removed: %v", host)
	}

	var cleanHost [][]string
	clean := &Service{
		Run: func(_ context.Context, args ...string) (string, error) {
			return "", errors.New("Error: No such network")
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			cleanHost = append(cleanHost, append([]string(nil), args...))
			return "", errors.New("no chain")
		},
	}
	clean.SweepIsolationRollback(context.Background())
	for _, c := range cleanHost {
		if hasToken(c, "-D") || hasToken(c, "-F") || hasToken(c, "-X") {
			t.Fatalf("clean host was touched: %v", c)
		}
	}
}

func TestIsolationPruneStaleVethRules(t *testing.T) {
	restoreHostNICs(t)
	readHostNICs = func() ([]HostNIC, error) {
		return []HostNIC{{Name: "vethkeep", IfIndex: 1}}, nil
	}
	var host [][]string
	svc := &Service{RunHost: func(_ context.Context, args ...string) (string, error) {
		host = append(host, append([]string(nil), args...))
		line := strings.Join(args, " ")
		switch line {
		case "iptables -t raw -S " + IsolationChainRaw:
			return "-A " + IsolationChainRaw + " -m physdev --physdev-in vethkeep ! -s 172.30.0.2 -j DROP\n" +
				"-A " + IsolationChainRaw + " -m physdev --physdev-in vethgone ! -s 172.30.0.3 -j DROP\n", nil
		case "ebtables -t nat -L PREROUTING --Lx":
			return "-A PREROUTING -i vethkeep ! --arp-ip-src 172.31.0.2 -j DROP\n" +
				"-A PREROUTING -i vethgone ! --arp-ip-src 172.31.0.3 -j DROP\n", nil
		}
		return "", errors.New("no")
	}}
	svc.pruneStaleIsolationRules(context.Background())
	if !hostArgv(host, "iptables", "-t", "raw", "-D", IsolationChainRaw, "-m", "physdev", "--physdev-in", "vethgone", "!", "-s", "172.30.0.3", "-j", "DROP") {
		t.Fatalf("stale raw rule not deleted: %v", host)
	}
	if hostArgv(host, "iptables", "-t", "raw", "-D", IsolationChainRaw, "-m", "physdev", "--physdev-in", "vethkeep", "!", "-s", "172.30.0.2", "-j", "DROP") {
		t.Fatalf("live raw rule was deleted: %v", host)
	}
	if !hostArgv(host, "ebtables", "-t", "nat", "-D", "PREROUTING", "-i", "vethgone", "!", "--arp-ip-src", "172.31.0.3", "-j", "DROP") {
		t.Fatalf("stale arp rule not deleted: %v", host)
	}
	if hostArgv(host, "ebtables", "-t", "nat", "-D", "PREROUTING", "-i", "vethkeep", "!", "--arp-ip-src", "172.31.0.2", "-j", "DROP") {
		t.Fatalf("live arp rule was deleted: %v", host)
	}
}

func TestIsolationPendingRetryBacksOffAndClears(t *testing.T) {
	var mu sync.Mutex
	badAttempts := 0
	svc := &Service{
		UserIsolation:          true,
		isolationPending:       map[string]struct{}{"maclaw-desktop-gone": {}, "maclaw-desktop-bad": {}},
		isolationPendingDetail: map[string]string{"maclaw-desktop-gone": "migrating", "maclaw-desktop-bad": "veth lock failed"},
	}
	svc.Run = func(_ context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		switch {
		case strings.Contains(line, "name=^maclaw-desktop-gone"):
			return "", nil
		case strings.Contains(line, "name=^maclaw-desktop-bad"):
			mu.Lock()
			badAttempts++
			mu.Unlock()
			return "", errors.New("docker down")
		}
		return "", nil
	}
	svc.retryIsolationPending(context.Background())
	if svc.isolationContains("maclaw-desktop-gone") {
		t.Fatal("gone desktop stayed pending")
	}
	if !svc.isolationContains("maclaw-desktop-bad") {
		t.Fatal("failed retry cleared pending")
	}
	mu.Lock()
	first := badAttempts
	mu.Unlock()
	if first != 1 {
		t.Fatalf("attempts=%d", first)
	}
	svc.retryIsolationPending(context.Background())
	mu.Lock()
	second := badAttempts
	mu.Unlock()
	if second != 1 {
		t.Fatalf("backoff did not skip the failing container: attempts=%d", second)
	}
	st := svc.IsolationStatus()
	if st.Pending != 1 || st.PendingDetail["maclaw-desktop-bad"] != "veth lock failed" {
		t.Fatalf("status %+v", st)
	}
	svc.noteIsolationPending("maclaw-desktop-bad", false)
	if svc.pendingCount() != 0 {
		t.Fatalf("pending left: %v", svc.pendingNames())
	}
}

func TestIsolationLinuxLockClearsPendingOnlyWhenExact(t *testing.T) {
	restoreHostNICs(t)
	readHostNICs = func() ([]HostNIC, error) {
		return []HostNIC{{Name: "veth10", IfIndex: 5, IfLink: 12, Master: IsolationDevDesktops}}, nil
	}
	var host [][]string
	svc := &Service{
		UserIsolation:     true,
		isolationIPTables: "iptables",
		Run: func(_ context.Context, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "inspect" {
				return "99|172.30.0.2|02:42:ac:1e:00:02|maclaw-desktops", nil
			}
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			host = append(host, append([]string(nil), args...))
			if len(args) > 0 && args[0] == "nsenter" {
				return "12", nil
			}
			return "", nil
		},
	}
	svc.noteIsolationPendingReason("maclaw-desktop-a", true, "migrating")
	svc.ensureLinuxIsolationLocked(context.Background(), "maclaw-desktop-a", []string{IsolationBridgeDesktops}, "desktopd:")
	if svc.isolationContains("maclaw-desktop-a") {
		t.Fatalf("exact lock did not clear pending: %+v", svc.IsolationStatus())
	}
	if !hostArgv(host, "nsenter", "-t", "99", "-n", "cat", "/sys/class/net/eth0/ifindex") {
		t.Fatalf("veth lock did not inspect the container netns: %v", host)
	}
	svc.noteIsolationPendingReason("maclaw-desktop-b", true, "migrating")
	svc.ensureLinuxIsolationLocked(context.Background(), "maclaw-desktop-b", []string{IsolationBridgeDesktops, "bridge"}, "desktopd:")
	st := svc.IsolationStatus()
	if !svc.isolationContains("maclaw-desktop-b") || st.PendingDetail["maclaw-desktop-b"] != "not on maclaw-desktops" {
		t.Fatalf("wrong-network desktop status %+v", st)
	}
}

func TestIsolationHealthReportsPhaseAndDetail(t *testing.T) {
	svc := &Service{
		UserIsolation:          true,
		isolationPending:       map[string]struct{}{"maclaw-redroid-x": {}},
		isolationPendingDetail: map[string]string{"maclaw-redroid-x": "proxy write failed"},
	}
	h := Handler(svc, "tok", "", nil, nil)
	req := httptest.NewRequest(http.MethodGet, "/v1/health", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`"enabled":true`,
		`"phase":"migrating"`,
		`"pending":1`,
		`"pending_detail":{"maclaw-redroid-x":"proxy write failed"}`,
		`"redroid_privileged":true`,
		`"binderfs_ok":`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %s: %s", want, body)
		}
	}
}

func TestIsolationCreateStartLocksVethImmediately(t *testing.T) {
	restoreHostNICs(t)
	readHostNICs = func() ([]HostNIC, error) {
		return []HostNIC{{Name: "veth10", IfIndex: 5, IfLink: 12, Master: IsolationDevDesktops}}, nil
	}
	var mu sync.Mutex
	var calls [][]string
	svc := &Service{
		UserIsolation:     true,
		isolationIPTables: "iptables",
		Run: func(_ context.Context, args ...string) (string, error) {
			mu.Lock()
			calls = append(calls, append([]string(nil), args...))
			mu.Unlock()
			if len(args) >= 3 && args[0] == "inspect" {
				if strings.Contains(args[2], "State.Pid") {
					return "99|172.30.0.2|02:42:ac:1e:00:02|maclaw-desktops", nil
				}
				return inspectLine(t, false, "tenant", "alice") + "|maclaw-desktops", nil
			}
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			mu.Lock()
			calls = append(calls, append([]string(nil), args...))
			mu.Unlock()
			if len(args) > 0 && args[0] == "nsenter" {
				return "12", nil
			}
			return "", nil
		},
	}
	if _, err := svc.createUnlocked(context.Background(), Spec{
		TenantID: "tenant", UserID: "alice", Image: "maclaw-gui:2",
		Memory: "3g", CPUs: "1.5", ShmSize: "1g",
	}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	startAt, lockAt := -1, -1
	for i, c := range calls {
		if len(c) > 0 && c[0] == "start" {
			startAt = i
		}
		if len(c) > 0 && c[0] == "nsenter" {
			lockAt = i
		}
	}
	if startAt < 0 || lockAt < 0 || lockAt < startAt {
		t.Fatalf("start=%d lock=%d calls=%v", startAt, lockAt, calls)
	}
}

func TestIsolationEnableKeepsPreexistingFirewallOnInstallFailure(t *testing.T) {
	var host [][]string
	svc := isolationEnableTestService(t, nil, func(_ context.Context, args ...string) (string, error) {
		host = append(host, append([]string(nil), args...))
		line := strings.Join(args, " ")
		if line == "iptables -t filter -S "+IsolationChainInput {
			return "-N " + IsolationChainInput, nil
		}
		if hasToken(args, "-F") {
			return "", errors.New("iptables: exit status 2")
		}
		return "", nil
	})
	err := svc.EnableUserIsolation(context.Background(), IsolationProxyStart{})
	if err == nil || !strings.Contains(err.Error(), "rule install") {
		t.Fatalf("err=%v", err)
	}
	for _, c := range host {
		if len(c) > 0 && (c[0] == "iptables" || c[0] == "ip6tables") && (hasToken(c, "-D") || hasToken(c, "-X")) {
			t.Fatalf("preexisting firewall rolled back on failed restart: %v", c)
		}
	}
}

func TestIsolationRollbackIgnoresEmptyFirewallListings(t *testing.T) {
	var host [][]string
	svc := &Service{
		Run: func(_ context.Context, args ...string) (string, error) {
			return "", errors.New("Error: No such network")
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			host = append(host, append([]string(nil), args...))
			return "", nil
		},
	}
	svc.SweepIsolationRollback(context.Background())
	for _, c := range host {
		if hasToken(c, "-D") || hasToken(c, "-F") || hasToken(c, "-X") {
			t.Fatalf("empty listings caused cleanup: %v", c)
		}
	}
}

func TestIsolationPendingRetryDropsDeadRedroid(t *testing.T) {
	svc := &Service{
		UserIsolation:          true,
		isolationPending:       map[string]struct{}{"maclaw-redroid-dead": {}},
		isolationPendingDetail: map[string]string{"maclaw-redroid-dead": "redroid facts incomplete"},
	}
	svc.Run = func(_ context.Context, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "ps" {
			return "maclaw-redroid-dead\tdead\ttenant\tuser\t1234\t\t\n", nil
		}
		return "", nil
	}
	svc.retryIsolationPending(context.Background())
	if svc.isolationContains("maclaw-redroid-dead") {
		t.Fatal("dead redroid stayed pending")
	}
}

func TestIsolationVethInspectFormatToleratesMissingNetwork(t *testing.T) {
	tmpl, err := template.New("inspect").Parse(isolationVethInspectFormat(IsolationBridgeDesktops))
	if err != nil {
		t.Fatal(err)
	}
	type endpoint struct {
		IPAddress  string
		MacAddress string
	}
	type state struct{ Pid int }
	type settings struct{ Networks map[string]*endpoint }
	data := struct {
		State           state
		NetworkSettings settings
	}{
		State: state{Pid: 99},
		NetworkSettings: settings{Networks: map[string]*endpoint{
			IsolationBridgeDesktops: {IPAddress: "172.30.0.2", MacAddress: "02:42:ac:1e:00:02"},
		}},
	}
	var out strings.Builder
	if err := tmpl.Execute(&out, data); err != nil {
		t.Fatalf("template failed with network present: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != "99|172.30.0.2|02:42:ac:1e:00:02|maclaw-desktops" {
		t.Fatalf("present output %q", got)
	}
	out.Reset()
	data.NetworkSettings.Networks = map[string]*endpoint{"bridge": {IPAddress: "172.17.0.2", MacAddress: "02:42:ac:11:00:02"}}
	if err := tmpl.Execute(&out, data); err != nil {
		t.Fatalf("template failed with network missing: %v", err)
	}
	got := strings.TrimSpace(out.String())
	parts := strings.Split(got, "|")
	if len(parts) != 4 || parts[0] != "99" || parts[1] != "" || parts[2] != "" || !strings.Contains(parts[3], "bridge") {
		t.Fatalf("missing-network output %q", got)
	}
}

func TestIsolationRepairOneClassKeepsOffNetworkReason(t *testing.T) {
	cases := []struct {
		name     string
		redroid  bool
		filter   string
		psLine   string
		wantText string
	}{
		{
			name:     "redroid on default bridge",
			redroid:  true,
			filter:   "name=^maclaw-redroid-",
			psLine:   "maclaw-redroid-a\trunning\tt\tu\t5555\t\t\n",
			wantText: "not on " + IsolationBridgeRedroid,
		},
		{
			name:     "desktop dual homed",
			redroid:  false,
			filter:   "name=^maclaw-desktop-",
			psLine:   "maclaw-desktop-a\tt\tu\t3g\t1\t1g\tmaclaw-gui:2\n",
			wantText: "not on " + IsolationBridgeDesktops,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantName := strings.Split(tc.psLine, "\t")[0]
			svc := &Service{
				UserIsolation:     true,
				isolationIPTables: "iptables",
				Run: func(_ context.Context, args ...string) (string, error) {
					switch {
					case len(args) > 0 && args[0] == "ps":
						return tc.psLine, nil
					case len(args) > 0 && args[0] == "inspect":
						return "99|||bridge maclaw-redroid ", nil
					}
					return "", nil
				},
				RunHost: func(context.Context, ...string) (string, error) {
					t.Fatal("container off its target network must not be locked")
					return "", nil
				},
			}
			if tc.redroid {
				svc.repairOneClass(context.Background(), tc.filter, isolationRedroidPSFormat, true)
			} else {
				svc.repairOneClass(context.Background(), tc.filter, isolationDesktopPSFormat, false)
			}
			st := svc.IsolationStatus()
			if st.Pending != 1 || st.PendingDetail[wantName] != tc.wantText {
				t.Fatalf("status %+v", st)
			}
		})
	}
}

func TestIsolationEnableRollbackUsesLiveContextOnCanceledCall(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	created := false
	rmLive := false
	svc := &Service{
		UserIsolation: true,
		PublishBind:   "10.0.0.5", // forces the fatal check after the bridges exist
		Run: func(c context.Context, args ...string) (string, error) {
			if len(args) >= 2 && args[0] == "network" && args[1] == "inspect" {
				if args[len(args)-1] == IsolationBridgeDesktops {
					if !created {
						return "", errors.New("Error: No such network: maclaw-desktops")
					}
					return "br-maclaw|false|true|false|" + IsolationGatewayDesktops + "|idL|" + IsolationSubnetDesktops, nil
				}
				return "br-redroid|false|true|false|" + IsolationGatewayRedroid + "|idR|" + IsolationSubnetRedroid, nil
			}
			if len(args) >= 2 && args[0] == "network" && args[1] == "create" {
				if args[len(args)-1] == IsolationBridgeDesktops {
					created = true
					cancel() // the caller's context dies mid-enable
				}
				return "id", nil
			}
			if len(args) >= 3 && args[0] == "network" && args[1] == "rm" && args[2] == IsolationBridgeDesktops {
				rmLive = c.Err() == nil
				return "", nil
			}
			return "", nil
		},
		RunHost: func(context.Context, ...string) (string, error) { return "", nil },
	}
	err := svc.EnableUserIsolation(ctx, IsolationProxyStart{})
	if err == nil || !strings.Contains(err.Error(), "publish bind") {
		t.Fatalf("err=%v", err)
	}
	if !rmLive {
		t.Fatal("created bridge rollback ran on a cancelled context")
	}
}

func TestIsolationPreflightRejectsRawBackendMissing(t *testing.T) {
	svc := &Service{RunHost: func(_ context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		switch {
		case strings.HasPrefix(line, "modprobe -n "):
			return "", nil
		case line == "sysctl -n net.bridge.bridge-nf-call-ip6tables":
			return "1", nil
		case line == "uname -r":
			return "5.4.0", nil
		case line == "ip -4 route show":
			return "", nil
		case strings.HasPrefix(line, "iptables ") || strings.HasPrefix(line, "iptables-nft ") || strings.HasPrefix(line, "iptables-legacy "):
			if strings.Contains(line, "raw") {
				return "", errors.New("iptables: cannot open raw table")
			}
			if strings.HasPrefix(line, "iptables ") {
				return "-N DOCKER-USER", nil
			}
			return "", errors.New("not found")
		default:
			return "", nil
		}
	}}
	report := svc.CheckIsolationPreflight(context.Background())
	if report.OK {
		t.Fatalf("preflight passed without a readable raw table: %+v", report)
	}
	found := false
	for _, c := range report.Checks {
		if c.Name == "iptables:filter+raw" {
			found = true
			if c.OK || !c.Required {
				t.Fatalf("check %+v", c)
			}
		}
	}
	if !found {
		t.Fatalf("preflight omitted the combined backend check: %+v", report.Checks)
	}
}

func TestIsolationRouteConflictDetectsOverlaps(t *testing.T) {
	cases := []struct {
		name   string
		routes string
		want   bool
	}{
		{name: "default route ignored", routes: "default via 172.21.0.1 dev eth0\n", want: false},
		{name: "docker0 and production lan do not overlap", routes: "172.17.0.0/16 dev docker0\n172.21.0.0/20 dev eth0\n", want: false},
		{name: "exact own bridges allowed", routes: "172.30.0.0/24 dev br-maclaw proto kernel scope link src 172.30.0.1\n172.31.0.0/24 dev br-redroid\n", want: false},
		{name: "exact subnet on foreign device", routes: "172.30.0.0/24 dev br-other\n", want: true},
		{name: "supernet on eth0", routes: "172.16.0.0/12 dev eth0\n", want: true},
		{name: "sub-prefix on docker0", routes: "172.31.0.0/25 dev docker0\n", want: true},
		{name: "blackhole route covering subnet", routes: "blackhole 172.30.0.0/24\n", want: true},
		{name: "unreachable type on foreign route", routes: "unreachable 172.31.0.0/24 dev eth0\n", want: true},
		{name: "unicast type on own bridge allowed", routes: "unicast 172.30.0.0/24 dev br-maclaw\n", want: false},
		{name: "explicit zero prefix ignored", routes: "0.0.0.0/0 via 172.21.0.1 dev eth0\n", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := isolationRouteConflict(tc.routes) != ""
			if got != tc.want {
				t.Fatalf("conflict=%v for %q", got, tc.routes)
			}
		})
	}
}

func TestIsolationPreflightARPMirrorsEnableProbe(t *testing.T) {
	base := func(ebtablesErr, nftErr error) *Service {
		return &Service{RunHost: func(_ context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			switch {
			case strings.HasPrefix(line, "modprobe -n "):
				return "", nil
			case line == "sysctl -n net.bridge.bridge-nf-call-ip6tables":
				return "1", nil
			case line == "uname -r":
				return "5.4.0", nil
			case line == "ip -4 route show":
				return "", nil
			case strings.HasPrefix(line, "ebtables -t nat "):
				return "", ebtablesErr
			case strings.HasPrefix(line, "nft list chain bridge maclaw prerouting"):
				return "", nftErr
			default:
				return "", nil
			}
		}}
	}
	nftOnly := base(errors.New("kernel doesn't support nat"), nil)
	report := nftOnly.CheckIsolationPreflight(context.Background())
	if !report.OK {
		t.Fatalf("prebuilt nft chain preflight failed: %+v", report)
	}
	arpFound := false
	for _, c := range report.Checks {
		if c.Name == "arp-backend" {
			arpFound = true
			if !c.OK || !c.Required || c.Detail != "nft" {
				t.Fatalf("arp check %+v", c)
			}
		}
	}
	if !arpFound {
		t.Fatalf("preflight omitted arp-backend: %+v", report.Checks)
	}
	none := base(errors.New("no ebtables"), errors.New("no nft chain"))
	report = none.CheckIsolationPreflight(context.Background())
	if report.OK {
		t.Fatalf("preflight passed without any ARP backend: %+v", report)
	}
	for _, c := range report.Checks {
		if c.Name == "arp-backend" && (c.OK || !c.Required) {
			t.Fatalf("arp check %+v", c)
		}
	}
}

func TestIsolationLegacyListenerSyncConcurrent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	proxy := NewForwardProxy(ProxyConfig{Addrs: []string{"127.0.0.1:0", "127.0.0.1:0"}, Anonymous: true})
	if err := proxy.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proxy.Stop() })
	if len(proxy.listeners) < 2 {
		t.Fatalf("listeners=%d", len(proxy.listeners))
	}
	legacy := proxy.listeners[0].Addr().String()
	svc := &Service{
		UserIsolation:       true,
		isolationProxy:      proxy,
		isolationLegacyAddr: legacy,
		isolationLegacyOpen: true,
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := "maclaw-desktop-race-" + strconv.Itoa(i)
			for j := 0; j < 50; j++ {
				svc.noteIsolationPendingReason(name, true, "migrating")
				svc.noteIsolationPendingReason(name, false, "")
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 200; j++ {
			svc.syncLegacyListener(proxy, legacy)
		}
	}()
	wg.Wait()
	if st := svc.IsolationStatus(); st.Pending != 0 || st.LegacyListener {
		t.Fatalf("after concurrent toggles status %+v", st)
	}
	if dialOnce(legacy) {
		t.Fatal("legacy listener stayed open with no pending container")
	}
	svc.noteIsolationPendingReason("maclaw-desktop-race-0", true, "migrating")
	if !dialOnce(legacy) {
		t.Fatal("legacy listener did not reopen for a pending container")
	}
	svc.noteIsolationPendingReason("maclaw-desktop-race-0", false, "")
	if dialOnce(legacy) {
		t.Fatal("legacy listener stayed open after pending cleared")
	}
	if st := svc.IsolationStatus(); st.Phase != "ready" {
		t.Fatalf("phase after clear %+v", st)
	}
}

func TestIsolationInstallCreatesIP6ChainBeforeJump(t *testing.T) {
	chainReady := false
	var calls []string
	svc := &Service{
		UserIsolation: true,
		PublishBind:   "127.0.0.1",
		RunHost: func(_ context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			calls = append(calls, line)
			if strings.Contains(line, "-N "+IsolationChainIP6) || strings.Contains(line, "-F "+IsolationChainIP6) {
				chainReady = true
				return "", nil
			}
			if strings.Contains(line, "-j "+IsolationChainIP6) && !chainReady {
				return "", errors.New("ip6tables: No chain/target/match by that name")
			}
			return "", nil
		},
	}
	if err := svc.installIsolationRules(context.Background()); err != nil {
		t.Fatalf("fresh install failed before the IPv6 chain existed: %v (calls=%v)", err, calls)
	}
	jumpAt, chainAt := -1, -1
	for i, c := range calls {
		if strings.Contains(c, "-j "+IsolationChainIP6) && jumpAt < 0 {
			jumpAt = i
		}
		if strings.Contains(c, "-N "+IsolationChainIP6) && chainAt < 0 {
			chainAt = i
		}
	}
	if chainAt < 0 || jumpAt < 0 || chainAt > jumpAt {
		t.Fatalf("chain=%d jump=%d calls=%v", chainAt, jumpAt, calls)
	}
}

func TestIsolationRowByNameIgnoresPrefixCollisions(t *testing.T) {
	rows := [][]string{
		{"maclaw-desktop-a2", "t", "u", "3g", "1", "1g", "maclaw-gui:2"},
		{"maclaw-desktop-a", "t", "u", "3g", "1", "1g", "maclaw-gui:2"},
	}
	if row := isolationRowByName(rows, "maclaw-desktop-a"); len(row) == 0 || row[0] != "maclaw-desktop-a" {
		t.Fatalf("exact row not selected: %v", row)
	}
	if row := isolationRowByName(rows, "maclaw-desktop-a3"); row != nil {
		t.Fatalf("prefix collision was accepted as the pending container: %v", row)
	}
	if row := isolationRowByName(nil, "maclaw-desktop-a"); row != nil {
		t.Fatalf("nil rows returned %v", row)
	}
}

func TestIsolationReconcileResyncsLegacyListener(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	proxy := NewForwardProxy(ProxyConfig{Addrs: []string{"127.0.0.1:0", "127.0.0.1:0"}, Anonymous: true})
	if err := proxy.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proxy.Stop() })
	if len(proxy.listeners) < 2 {
		t.Fatalf("listeners=%d", len(proxy.listeners))
	}
	legacy := proxy.listeners[0].Addr().String()
	svc := &Service{
		UserIsolation:          true,
		PublishBind:            "127.0.0.1",
		isolationProxy:         proxy,
		isolationLegacyAddr:    legacy,
		isolationLegacyOpen:    false,
		isolationPending:       map[string]struct{}{"maclaw-desktop-a": {}},
		isolationPendingDetail: map[string]string{"maclaw-desktop-a": "migrating"},
		Run:                    func(context.Context, ...string) (string, error) { return "", nil },
		RunHost:                func(context.Context, ...string) (string, error) { return "", nil },
	}
	// Simulate an earlier reopen failure: the socket is missing while the
	// pending set still needs it.
	proxy.DropListener(legacy)
	if dialOnce(legacy) {
		t.Fatal("legacy listener still bound after the drop setup")
	}
	svc.reconcileIsolation(context.Background())
	if !dialOnce(legacy) {
		t.Fatal("reconcile did not reopen the legacy listener for a pending container")
	}
	if st := svc.IsolationStatus(); !st.LegacyListener || st.Pending != 1 {
		t.Fatalf("status after reconcile %+v", st)
	}
}

func TestIsolationPreflightLineStatus(t *testing.T) {
	if got := isolationPreflightLine(IsolationHostCheck{Name: "module:iptable_raw", OK: true, Required: true}); !strings.HasPrefix(got, "[isolation-preflight] ok   required") {
		t.Fatalf("required ok line %q", got)
	}
	if got := isolationPreflightLine(IsolationHostCheck{Name: "module:iptable_raw", Required: true, Detail: "modprobe: not found"}); !strings.HasPrefix(got, "[isolation-preflight] FAIL required") || !strings.HasSuffix(got, ": modprobe: not found") {
		t.Fatalf("required fail line %q", got)
	}
	if got := isolationPreflightLine(IsolationHostCheck{Name: "kernel", Required: false, Detail: "4.15.0-213-generic"}); !strings.HasPrefix(got, "[isolation-preflight] warn risk") || !strings.Contains(got, "kernel: 4.15.0-213-generic") {
		t.Fatalf("optional unmet line %q", got)
	}
	if got := isolationPreflightLine(IsolationHostCheck{Name: "binderfs", OK: true}); !strings.HasPrefix(got, "[isolation-preflight] ok   risk") {
		t.Fatalf("optional met line %q", got)
	}
}
