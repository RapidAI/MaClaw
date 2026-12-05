package desktopd

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestIsolationRecreateReasons(t *testing.T) {
	spec := Spec{TenantID: "tenant", UserID: "alice", Image: "maclaw-gui:2", Memory: "3g", CPUs: "1.5", ShmSize: "1g"}
	line := func(nets string) containerState {
		return parseInspect(inspectLine(t, true, "tenant", "alice") + "|" + nets)
	}
	off := &Service{}
	if got := off.recreateReason(line("bridge"), spec); got != "" {
		t.Fatalf("flag off bridge: %q", got)
	}
	if got := off.recreateReason(line(""), spec); got != "" {
		t.Fatalf("flag off empty: %q", got)
	}
	got := off.recreateReason(line("maclaw-desktops"), spec)
	if got != IsolationReasonLeaveDesktops || strings.Contains(got, IsolationReasonNotOnDesktops) {
		t.Fatalf("leave reason: %q", got)
	}
	if got := off.recreateReason(line("bridge maclaw-desktops"), spec); got != IsolationReasonLeaveDesktops {
		t.Fatalf("dual leave reason: %q", got)
	}
	on := &Service{UserIsolation: true}
	if got := on.recreateReason(line("bridge"), spec); got != IsolationReasonNotOnDesktops {
		t.Fatalf("flag on bridge: %q", got)
	}
	if got := on.recreateReason(line(""), spec); got != IsolationReasonNotOnDesktops {
		t.Fatalf("flag on empty: %q", got)
	}
	if got := on.recreateReason(line("maclaw-desktops"), spec); got != "" {
		t.Fatalf("flag on exact: %q", got)
	}
	if got := on.recreateReason(line("maclaw-desktops maclaw-desktops"), spec); got != "" {
		t.Fatalf("flag on duplicates: %q", got)
	}
}

func TestIsolationFlagOffBridgeIsNotRecreated(t *testing.T) {
	calls := runDesktopSweep(t, false, "bridge")
	for _, c := range calls {
		if c[0] == "rm" || c[0] == "start" {
			t.Fatalf("flag off bridge ran %s", strings.Join(c, " "))
		}
	}
}

func TestIsolationFlagOnNotOnDesktops(t *testing.T) {
	svc := &Service{UserIsolation: true}
	spec := Spec{TenantID: "tenant", UserID: "alice", Image: "maclaw-gui:2", Memory: "3g", CPUs: "1.5", ShmSize: "1g"}
	for _, nets := range []string{"bridge", "", "bridge maclaw-desktops"} {
		got := svc.recreateReason(parseInspect(inspectLine(t, true, "tenant", "alice")+"|"+nets), spec)
		if got != IsolationReasonNotOnDesktops {
			t.Fatalf("networks %q reason %q", nets, got)
		}
	}
}

func TestIsolationFlagOffLeavesDesktopsBridge(t *testing.T) {
	calls := runDesktopSweep(t, false, "maclaw-desktops")
	run := desktopCreateRun(t, calls)
	if hasPair(run, "--network", IsolationBridgeDesktops) || hasToken(run, "--network") {
		t.Fatalf("rollback run kept a network: %s", strings.Join(run, " "))
	}
	if hasPair(run, "--cap-drop", "NET_RAW") || hasPair(run, "--pids-limit", "4096") {
		t.Fatalf("rollback run changed caps: %s", strings.Join(run, " "))
	}
}

func TestIsolationStoppedDesktopKeepsWakeEnforcement(t *testing.T) {
	prev := panelResources.Load()
	panelResources.Store(nil)
	t.Cleanup(func() { panelResources.Store(prev) })

	var calls [][]string
	svc := &Service{
		EnforceWakeReason: true,
		UserIsolation:     true,
		Run: func(_ context.Context, args ...string) (string, error) {
			calls = append(calls, append([]string(nil), args...))
			if args[0] == "inspect" {
				return inspectLine(t, true, "tenant", "alice") + "|bridge", nil
			}
			return "", nil
		},
	}
	_, err := svc.createUnlocked(context.Background(), Spec{
		TenantID: "tenant", UserID: "alice", Image: "maclaw-gui:2",
		Memory: "3g", CPUs: "1.5", ShmSize: "1g",
	})
	if !errors.Is(err, ErrWakeDenied) {
		t.Fatalf("want ErrWakeDenied, got %v", err)
	}
	for _, c := range calls {
		if c[0] == "rm" || c[0] == "start" {
			t.Fatalf("wake denial ran %s", strings.Join(c, " "))
		}
	}

	calls = nil
	svc.Run = func(_ context.Context, args ...string) (string, error) {
		calls = append(calls, append([]string(nil), args...))
		if len(args) > 0 && args[0] == "inspect" {
			return inspectLine(t, false, "tenant", "alice") + "|bridge", nil
		}
		return "", nil
	}
	name := containerName("tenant", "alice")
	svc.sweepRecreateRunningDesktop(context.Background(), name, Spec{
		TenantID: "tenant", UserID: "alice", Image: "maclaw-gui:2",
		Memory: "3g", CPUs: "1.5", ShmSize: "1g",
	})
	for _, c := range calls {
		if c[0] == "rm" || c[0] == "start" || (c[0] == "run" && hasToken(c, "-d")) {
			t.Fatalf("stopped desktop ran %s", strings.Join(c, " "))
		}
	}
}

func TestIsolationSweepRecreatesRunningDesktop(t *testing.T) {
	calls := runDesktopSweep(t, true, "bridge")
	commitAt, rmAt, runAt := -1, -1, -1
	for i, c := range calls {
		switch {
		case c[0] == "commit" && commitAt < 0:
			commitAt = i
		case c[0] == "rm" && rmAt < 0:
			rmAt = i
		case c[0] == "run" && hasToken(c, "-d") && !hasToken(c, "--rm") && runAt < 0:
			runAt = i
		case c[0] == "start":
			t.Fatalf("sweep started a container: %s", strings.Join(c, " "))
		}
	}
	if commitAt < 0 || rmAt < 0 || runAt < 0 || !(commitAt < rmAt && rmAt < runAt) {
		t.Fatalf("order commit=%d rm=%d run=%d", commitAt, rmAt, runAt)
	}
	run := calls[runAt]
	if !hasPair(run, "--network", IsolationBridgeDesktops) || !hasPair(run, "--cap-drop", "NET_RAW") || !hasPair(run, "--pids-limit", "4096") {
		t.Fatalf("run args: %s", strings.Join(run, " "))
	}
}

func TestIsolationWorkspaceFlagOffBridgeStays(t *testing.T) {
	if removed, run := runWorkspaceSweep(t, false, "bridge"); removed || run != nil {
		t.Fatalf("flag off bridge removed=%v run=%v", removed, run)
	}
	removed, run := runWorkspaceSweep(t, false, "maclaw-desktops")
	if !removed || run == nil {
		t.Fatal("flag off maclaw-desktops was not recreated")
	}
	if hasToken(run, "--network") || hasPair(run, "--cap-drop", "NET_RAW") {
		t.Fatalf("rollback workspace run: %s", strings.Join(run, " "))
	}
}

func TestIsolationWorkspaceFlagOnMovesNetwork(t *testing.T) {
	removed, run := runWorkspaceSweep(t, true, "bridge")
	if !removed || run == nil {
		t.Fatal("flag on workspace was not recreated")
	}
	if !hasPair(run, "--network", IsolationBridgeDesktops) || !hasPair(run, "--cap-drop", "NET_RAW") || !hasPair(run, "--pids-limit", "4096") {
		t.Fatalf("workspace run: %s", strings.Join(run, " "))
	}
	for _, arg := range run {
		if strings.Contains(arg, "maclaw.tenant=") {
			t.Fatalf("workspace gained maclaw.tenant: %s", arg)
		}
	}
}

func TestIsolationStoppedRedroidIsNotRestarted(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{"bridge"}
	script.portText = "5555/tcp -> 0.0.0.0:1234"
	err := script.svc.placeRunningRedroid(context.Background(), "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if script.restarts != 0 || script.sawADB || script.svc.isolationContains("phone-1") {
		t.Fatalf("restarts=%d adb=%v pending=%v calls=%v", script.restarts, script.sawADB, script.svc.isolationContains("phone-1"), script.calls)
	}
	connectAt := callIndex(script.calls, "docker network connect ")
	disconnectAt := callIndex(script.calls, "docker network disconnect ")
	if connectAt < 0 || disconnectAt < 0 || connectAt > disconnectAt {
		t.Fatalf("stopped order: %v", script.calls)
	}
}

func TestIsolationRedroidProxyAfterFacts(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{"bridge"}
	script.portText = "5555/tcp -> 0.0.0.0:1234"
	script.factConnectOK = true
	err := script.svc.placeRunningRedroid(context.Background(), "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, true)
	if err != nil {
		t.Fatal(err)
	}
	if script.restarts != 1 {
		t.Fatalf("restarts=%d calls=%v", script.restarts, script.calls)
	}
	if script.svc.isolationContains("phone-1") {
		t.Fatal("pending was not cleared")
	}
	connectAt := callIndex(script.calls, "docker network connect ")
	disconnectAt := callIndex(script.calls, "docker network disconnect ")
	restartAt := callIndex(script.calls, "docker restart ")
	adbAt := callIndex(script.calls, "host adb connect ")
	waitAt := callIndex(script.calls, "wait-for-device")
	factAt := callIndexAfter(script.calls, "host adb connect ", waitAt)
	routeAt := callIndexAfter(script.calls, "ip route", factAt)
	proxyAt := callIndexAfter(script.calls, "http_proxy", routeAt)
	if !(connectAt < disconnectAt && disconnectAt < restartAt && restartAt < adbAt && adbAt < waitAt && waitAt < factAt && factAt < routeAt && routeAt < proxyAt) {
		t.Fatalf("order connect=%d disconnect=%d restart=%d adb=%d wait=%d fact=%d route=%d proxy=%d calls=%v",
			connectAt, disconnectAt, restartAt, adbAt, waitAt, factAt, routeAt, proxyAt, script.calls)
	}
	if !strings.Contains(script.calls[proxyAt], "172.19.0.1:18083") {
		t.Fatalf("proxy call: %s", script.calls[proxyAt])
	}
}

func TestIsolationRedroidSecondPassStaysPending(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{IsolationBridgeRedroid}
	script.portText = "5555/tcp -> 127.0.0.1:1234"
	script.factConnectOK = false
	err := script.svc.placeRunningRedroid(context.Background(), "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, true)
	if err == nil {
		t.Fatal("fact failure returned nil")
	}
	if script.restarts != 0 || script.svc.isolationContains("phone-1") == false {
		t.Fatalf("restarts=%d pending=%v", script.restarts, script.svc.isolationContains("phone-1"))
	}
	for _, c := range script.calls {
		if strings.Contains(c, "http_proxy") {
			t.Fatalf("proxy written: %s", c)
		}
	}
	waitAt := callIndex(script.calls, "wait-for-device")
	bootAt := callIndex(script.calls, "host adb connect ")
	factAt := callIndexAfter(script.calls, "host adb connect ", waitAt)
	if bootAt < 0 || waitAt < bootAt || factAt < waitAt {
		t.Fatalf("second pass order boot=%d wait=%d fact=%d calls=%v", bootAt, waitAt, factAt, script.calls)
	}
}

func TestIsolationDualHomedRedroidStaysPending(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{"bridge", IsolationBridgeRedroid}
	script.disconnectErr = errors.New("disconnect refused")
	err := script.svc.placeRunningRedroid(context.Background(), "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, true)
	if err == nil {
		t.Fatal("disconnect failure returned nil")
	}
	if script.disconnectErrs != 1 || !script.svc.isolationContains("phone-1") {
		t.Fatalf("disconnects=%d pending=%v", script.disconnectErrs, script.svc.isolationContains("phone-1"))
	}
	for _, c := range script.calls {
		if strings.Contains(c, "settings put") || strings.Contains(c, "http_proxy") {
			t.Fatalf("wrote settings: %s", c)
		}
	}
}

func TestIsolationLegacyListenerFollowsPending(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	proxy := NewForwardProxy(ProxyConfig{Addrs: []string{"127.0.0.1:0", "127.0.0.1:0"}, Anonymous: true})
	if err := proxy.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proxy.Stop() })
	legacy := proxy.listeners[0].Addr().String()
	other := proxy.listeners[1].Addr().String()
	svc := &Service{UserIsolation: true, isolationProxy: proxy, isolationLegacyAddr: legacy, isolationLegacyOpen: true}
	if !dialEventually(legacy) || !dialEventually(other) {
		t.Fatal("listeners did not accept")
	}
	svc.noteIsolationPending("x", true)
	if !dialOnce(legacy) {
		t.Fatal("legacy closed while a container was pending")
	}
	svc.noteIsolationPending("x", false)
	if dialOnce(legacy) {
		t.Fatal("legacy stayed open after the pending set emptied")
	}
	if !dialOnce(other) {
		t.Fatal("bridge listener closed with the legacy one")
	}
	if svc.IsolationStatus().LegacyListener {
		t.Fatal("health still reports the legacy listener")
	}
	svc.noteIsolationPending("y", true)
	if !dialEventually(legacy) {
		t.Fatal("legacy did not return when the pending set filled again")
	}
	if !svc.IsolationStatus().LegacyListener || svc.IsolationStatus().Pending != 1 {
		t.Fatalf("status %+v", svc.IsolationStatus())
	}
}

func TestIsolationReconcileReinstallsDeletedJump(t *testing.T) {
	var host [][]string
	svc := &Service{
		UserIsolation: true,
		Run: func(context.Context, ...string) (string, error) {
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			host = append(host, append([]string(nil), args...))
			for _, tok := range args {
				if tok == "-S" {
					return "stale", nil
				}
			}
			return "", nil
		},
	}
	svc.setIsolationGateways("172.18.0.1", "172.19.0.1")
	svc.reconcileIsolation(context.Background())
	if n := countToken(host, "-I"); n != 5 {
		t.Fatalf("-I count=%d argv=%v", n, host)
	}
}

func TestIsolationReconcileQuietWhenLiveMatches(t *testing.T) {
	gwL, gwR := "172.18.0.1", "172.19.0.1"
	if got := IsolationDesiredChunk("ip6tables", "filter", "FORWARD", gwL, gwR, ""); got != "-A FORWARD -j DOCKER-USER" {
		t.Fatalf("FORWARD chunk: %q", got)
	}
	if got := IsolationDesiredChunk("ip6tables", "filter", "DOCKER-USER", gwL, gwR, ""); got != "-A DOCKER-USER -j "+IsolationChainIP6 {
		t.Fatalf("ip6 DOCKER-USER chunk: %q", got)
	}
	if got := IsolationDesiredChunk("iptables", "filter", "DOCKER-USER", gwL, gwR, ""); got != "-A DOCKER-USER -j "+IsolationChainFilter {
		t.Fatalf("DOCKER-USER chunk: %q", got)
	}
	desired := IsolationDesiredObservation("iptables", gwL, gwR, "")
	var host [][]string
	svc := &Service{
		UserIsolation:     true,
		isolationIPTables: "iptables",
		isolationRuleSum:  IsolationRuleChecksum(desired),
		Run: func(context.Context, ...string) (string, error) {
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			host = append(host, append([]string(nil), args...))
			bin, table, chain := args[0], "", ""
			for i := 0; i < len(args); i++ {
				if args[i] == "-t" && i+1 < len(args) {
					table = args[i+1]
				}
				if args[i] == "-S" && i+1 < len(args) {
					chain = args[i+1]
				}
			}
			return IsolationDesiredChunk(bin, table, chain, gwL, gwR, ""), nil
		},
	}
	svc.setIsolationGateways(gwL, gwR)
	svc.reconcileIsolation(context.Background())
	if n := countToken(host, "-I"); n != 0 {
		t.Fatalf("quiet pass inserted %d jumps", n)
	}
	host = nil
	svc.isolationRuleSum = "nope"
	svc.reconcileIsolation(context.Background())
	if n := countToken(host, "-I"); n != 0 {
		t.Fatalf("checksum-only pass inserted %d jumps", n)
	}
	if svc.isolationRuleSum != IsolationRuleChecksum(desired) {
		t.Fatalf("sum %q", svc.isolationRuleSum)
	}
}

func TestIsolationEnableRefusesNonLoopback(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var ran bool
	var host [][]string
	svc := &Service{
		UserIsolation: true,
		PublishBind:   "10.0.0.5",
		Run: func(_ context.Context, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "run" {
				ran = true
			}
			if len(args) >= 2 && args[0] == "network" && args[1] == "inspect" {
				if args[len(args)-1] == IsolationBridgeDesktops {
					return "br-maclaw|false|true|false|172.18.0.1", nil
				}
				return "br-redroid|false|true|false|172.19.0.1", nil
			}
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			host = append(host, append([]string(nil), args...))
			return "", nil
		},
	}
	err := svc.EnableUserIsolation(ctx, IsolationProxyStart{})
	if err == nil || !strings.Contains(err.Error(), "user isolation refused") || !strings.Contains(err.Error(), "publish bind") {
		t.Fatalf("err=%v", err)
	}
	if ran || countToken(host, "-I") != 0 {
		t.Fatalf("ran=%v host=%v", ran, host)
	}
}

func TestIsolationRollbackSkipsWhenDockerIsMissing(t *testing.T) {
	svc := &Service{
		Run: func(context.Context, ...string) (string, error) {
			return "", errors.New("executable file not found")
		},
		RunHost: func(context.Context, ...string) (string, error) {
			t.Fatal("rollback touched iptables while docker was missing")
			return "", nil
		},
	}
	svc.SweepIsolationRollback(context.Background())
}

func TestIsolationHealthIncludesFlagOff(t *testing.T) {
	var none *Service
	if none.IsolationStatus() != (IsolationHealth{}) {
		t.Fatalf("nil status %+v", none.IsolationStatus())
	}
	svc := &Service{}
	svc.NoteLegacyListener(true)
	h := Handler(svc, "primary-token", "", nil, nil)
	req := httptest.NewRequest(http.MethodGet, "/v1/health", nil)
	req.Header.Set("Authorization", "Bearer primary-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{`"enabled":false`, `"pending":0`, `"rollback_pending":0`, `"legacy_listener":true`} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %s: %s", want, body)
		}
	}
}

func TestIsolationProxyPortChangeRejected(t *testing.T) {
	dir := t.TempDir()
	egress := NewEgressSource(dir, EgressConfig{DesktopProxyURL: "http://172.17.0.1:18083"})
	svc := &Service{UserIsolation: true, DesktopProxyURL: "http://172.17.0.1:18083", Egress: egress, Run: func(context.Context, ...string) (string, error) {
		return "", nil
	}}
	admin := &adminServer{svc: svc, egress: egress}
	post := func(raw string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/admin/api/egress-proxy", strings.NewReader(raw))
		rec := httptest.NewRecorder()
		admin.handleEgressProxy(rec, req)
		return rec
	}
	if rec := post(`{"desktop_proxy_url":"http://172.18.0.1:18083"}`); rec.Code != http.StatusOK {
		t.Fatalf("host-only = %d %s", rec.Code, rec.Body.String())
	}
	if rec := post(`{"desktop_proxy_url":"http://172.18.0.1:18084"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "isolation proxy port cannot change while listeners are bound") {
		t.Fatalf("port change = %d %s", rec.Code, rec.Body.String())
	}
	req := httptest.NewRequest(http.MethodDelete, "/admin/api/egress-proxy", nil)
	rec := httptest.NewRecorder()
	admin.handleEgressProxy(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "isolation proxy port cannot change while listeners are bound") {
		t.Fatalf("clear = %d %s", rec.Code, rec.Body.String())
	}
}

func TestIsolationRedroidIPMapsToOwner(t *testing.T) {
	owner := containerName("tenant", "alice")
	user := desktop.BotDesktopUser("alice", "bot1")
	text := "/maclaw-redroid-abc|tenant|" + user + " 172.19.0.8\n" +
		"/maclaw-redroid-empty|tenant|<no value> 172.19.0.9\n" +
		"/maclaw-desktop-abc 172.17.0.2\n"
	got := parseContainerIPs(text)
	if got["172.19.0.8"] != owner {
		t.Fatalf("redroid map = %q want %s (%v)", got["172.19.0.8"], owner, got)
	}
	if _, ok := got["172.19.0.9"]; ok {
		t.Fatalf("empty user was mapped: %v", got)
	}
	if got["172.17.0.2"] != "maclaw-desktop-abc" {
		t.Fatalf("old line = %v", got)
	}
}

func runDesktopSweep(t *testing.T, isolation bool, nets string) [][]string {
	t.Helper()
	prev := panelResources.Load()
	panelResources.Store(nil)
	t.Cleanup(func() { panelResources.Store(prev) })
	restoreHostNICs(t)
	readHostNICs = func() ([]HostNIC, error) {
		return []HostNIC{{Name: "veth0", IfIndex: 20, IfLink: 12, Master: IsolationDevDesktops}}, nil
	}
	name := containerName("tenant", "alice")
	var calls [][]string
	svc := &Service{
		UserIsolation: isolation,
		Run: func(_ context.Context, args ...string) (string, error) {
			calls = append(calls, append([]string(nil), args...))
			line := strings.Join(args, " ")
			switch {
			case args[0] == "ps":
				return name + "\ttenant\talice\t3g\t1.5\t1g\tmaclaw-gui:2", nil
			case args[0] == "inspect" && strings.Contains(line, ".State.Pid"):
				return "99|172.18.0.2|02:42:ac:12:00:02", nil
			case args[0] == "inspect" && strings.Contains(line, "maclaw.shm"):
				return inspectLine(t, true, "tenant", "alice") + "|" + nets, nil
			case args[0] == "image" && strings.Contains(args[len(args)-1], ":state"):
				return "", errors.New("no such image")
			case args[0] == "image":
				return "sha256:base", nil
			case args[0] == "run" && strings.Contains(line, "echo EMPTY"):
				return "USED", nil
			default:
				return "", nil
			}
		},
		RunHost: func(context.Context, ...string) (string, error) {
			return "12", nil
		},
	}
	svc.sweepRunningDesktops(context.Background())
	return calls
}

func runWorkspaceSweep(t *testing.T, isolation bool, nets string) (bool, []string) {
	t.Helper()
	mounts, err := desktop.UserMounts("tenant", "alice")
	if err != nil {
		t.Fatal(err)
	}
	var mountText strings.Builder
	for _, mount := range mounts {
		mountText.WriteString(mount.Volume + "=" + mount.Target + " ")
	}
	work := workspaceName("tenant", "alice")
	image := "maclaw-gui:2"
	removed := false
	var created []string
	svc := &Service{
		UserIsolation: isolation,
		Run: func(_ context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			switch {
			case args[0] == "ps":
				return work + "\ttenant\talice\t" + image, nil
			case args[0] == "inspect" && strings.Contains(line, "maclaw.work.image"):
				return "true|" + image + "|" + mountText.String() + "||" + nets, nil
			case args[0] == "inspect" && strings.Contains(line, "{{.Image}}"):
				return image + "|" + image, nil
			case args[0] == "inspect" && strings.Contains(line, "range $k"):
				return nets, nil
			case args[0] == "rm":
				removed = true
				return "", nil
			case args[0] == "run" && strings.Contains(line, "echo EMPTY"):
				return "USED", nil
			case args[0] == "run" && strings.Contains(line, "--name "+work):
				created = append([]string(nil), args...)
				return "id", nil
			default:
				return "", nil
			}
		},
	}
	svc.sweepRunningWorkspaces(context.Background())
	return removed, created
}

type redroidScript struct {
	svc            *Service
	nets           []string
	portText       string
	factConnectOK  bool
	disconnectErr  error
	restarts       int
	disconnectErrs int
	seenWait       bool
	sawADB         bool
	calls          []string
}

func newRedroidScript(t *testing.T) *redroidScript {
	t.Helper()
	restoreHostNICs(t)
	readHostNICs = func() ([]HostNIC, error) {
		return []HostNIC{{Name: "vethred", IfIndex: 30, IfLink: 12, Master: IsolationDevRedroid}}, nil
	}
	script := &redroidScript{}
	script.svc = &Service{
		UserIsolation:    true,
		DesktopProxyURL:  "http://172.17.0.1:18083",
		isolationARP:     "ebtables",
		PublishBind:      "127.0.0.1",
		Run:              script.docker,
		RunHost:          script.host,
	}
	script.svc.setIsolationGateways("172.18.0.1", "172.19.0.1")
	return script
}

func (r *redroidScript) docker(_ context.Context, args ...string) (string, error) {
	line := strings.Join(args, " ")
	r.calls = append(r.calls, "docker "+line)
	switch {
	case args[0] == "inspect" && strings.Contains(line, ".State.Pid"):
		return "99|172.19.0.2|02:42:ac:13:00:02", nil
	case args[0] == "inspect" && strings.Contains(line, "range $k"):
		return strings.Join(r.nets, " "), nil
	case args[0] == "network" && args[1] == "connect":
		if !networkContains(r.nets, args[2]) {
			r.nets = append(r.nets, args[2])
		}
		return "", nil
	case args[0] == "network" && args[1] == "disconnect":
		if r.disconnectErr != nil {
			r.disconnectErrs++
			return "", r.disconnectErr
		}
		var next []string
		for _, name := range r.nets {
			if name != args[2] {
				next = append(next, name)
			}
		}
		r.nets = next
		return "", nil
	case args[0] == "port":
		return r.portText, nil
	case args[0] == "restart":
		r.restarts++
		return "", nil
	default:
		return "", nil
	}
}

func (r *redroidScript) host(_ context.Context, args ...string) (string, error) {
	line := strings.Join(args, " ")
	r.calls = append(r.calls, "host "+line)
	if strings.HasPrefix(line, "adb ") {
		r.sawADB = true
	}
	if strings.Contains(line, "wait-for-device") {
		r.seenWait = true
		return "", nil
	}
	if len(args) >= 2 && args[0] == "adb" && args[1] == "connect" {
		if r.seenWait && !r.factConnectOK {
			return "", errors.New("connect refused")
		}
		return "connected to " + args[2], nil
	}
	if strings.Contains(line, "ip route") {
		return "default via 172.19.0.1 dev eth0", nil
	}
	if strings.Contains(line, "nsenter") {
		return "12", nil
	}
	return "", nil
}

func restoreHostNICs(t *testing.T) {
	t.Helper()
	prev := readHostNICs
	t.Cleanup(func() { readHostNICs = prev })
}

func desktopCreateRun(t *testing.T, calls [][]string) []string {
	t.Helper()
	for _, c := range calls {
		if c[0] == "run" && hasToken(c, "-d") && !hasToken(c, "--rm") {
			return c
		}
	}
	t.Fatal("no create run")
	return nil
}

func hasToken(args []string, tok string) bool {
	for _, arg := range args {
		if arg == tok {
			return true
		}
	}
	return false
}

func hasPair(args []string, a, b string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == a && args[i+1] == b {
			return true
		}
	}
	return false
}

func callIndex(calls []string, sub string) int {
	return callIndexAfter(calls, sub, -1)
}

func callIndexAfter(calls []string, sub string, after int) int {
	for i := after + 1; i < len(calls); i++ {
		if strings.Contains(calls[i], sub) {
			return i
		}
	}
	return -1
}

func countToken(calls [][]string, tok string) int {
	n := 0
	for _, args := range calls {
		for _, arg := range args {
			if arg == tok {
				n++
			}
		}
	}
	return n
}

func dialOnce(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func dialEventually(addr string) bool {
	deadline := time.Now().Add(time.Second)
	for {
		if dialOnce(addr) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}
