package desktopd

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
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

// refuseCancelledLookup makes a cancelled listing fail before it counts.
// A reload that still updates the map has detached from the caller.
func refuseCancelledLookup(store *ProxyModeStore) {
	inner := store.resolver
	store.resolver = func(ctx context.Context) (map[string]string, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return inner(ctx)
	}
}

func countingProxyModes(owner string) (*ProxyModeStore, *int, func(string)) {
	n := 0
	var mapped string
	store := NewProxyModeStore("", func(context.Context) (map[string]string, error) {
		n++
		if mapped == "" {
			return map[string]string{}, nil
		}
		return map[string]string{"172.18.0.2": mapped}, nil
	})
	store.modes[owner] = ProxyModeDirect
	store.ips = map[string]string{"172.18.0.2": owner}
	// A seeded map is a listing that just finished. A zero lastRefresh or
	// appliedAt is older than the gap, so modeForIP would reload it or
	// refuse to trust it.
	store.lastRefresh = time.Now()
	store.appliedAt = store.lastRefresh
	return store, &n, func(next string) { mapped = next }
}

func TestIsolationSweepRefreshFollowsDesktopMove(t *testing.T) {
	alice := containerName("tenant", "alice")
	bob := containerName("tenant", "bob")
	modes, n, setMapped := countingProxyModes(alice)
	setMapped(bob)
	calls := desktopSweep(t, true, "bridge", modes)
	if *n != 3 {
		t.Fatalf("desktop move refreshes = %d, calls=%d", *n, len(calls))
	}
	if !desktopReleaseOrder(t, calls) {
		t.Fatalf("desktop release order: %v", calls)
	}
	if modes.modeForIP("172.18.0.2") != DefaultProxyMode {
		t.Fatalf("recycled address kept %s", modes.modeForIP("172.18.0.2"))
	}
	if *n != 3 {
		t.Fatalf("mode lookup refreshed again: %d", *n)
	}
	modes.mu.Lock()
	got := modes.ips["172.18.0.2"]
	modes.mu.Unlock()
	if got != bob {
		t.Fatalf("map owner = %q", got)
	}
}

func TestIsolationRefreshSurvivesCancelledCaller(t *testing.T) {
	alice := containerName("tenant", "alice")
	bob := containerName("tenant", "bob")
	modes, n, setMapped := countingProxyModes(alice)
	setMapped(bob)
	refuseCancelledLookup(modes)
	svc := &Service{ProxyModes: modes}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	svc.refreshIsolationProxyModes(ctx)
	if *n != 1 {
		t.Fatalf("cancelled refresh count = %d", *n)
	}
	modes.mu.Lock()
	got := modes.ips["172.18.0.2"]
	modes.mu.Unlock()
	if got != bob {
		t.Fatalf("map owner = %q", got)
	}
}

func TestIsolationSetRefreshSurvivesCancelledCaller(t *testing.T) {
	alice := containerName("tenant", "alice")
	bob := containerName("tenant", "bob")
	modes, n, setMapped := countingProxyModes(alice)
	setMapped(bob)
	refuseCancelledLookup(modes)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	changed, err := modes.Set(ctx, "tenant", "alice", ProxyModeProxy)
	if err != nil || !changed || *n != 1 {
		t.Fatalf("set err=%v changed=%v refreshes=%d", err, changed, *n)
	}
	modes.mu.Lock()
	got := modes.ips["172.18.0.2"]
	modes.mu.Unlock()
	if got != bob {
		t.Fatalf("map owner = %q", got)
	}
	if modes.modeForIP("172.18.0.2") != DefaultProxyMode || *n != 1 {
		t.Fatalf("recycled address kept alice's new mode, n=%d", *n)
	}
}

func TestIsolationFailedLookupKeepsAFreshListing(t *testing.T) {
	alice := containerName("tenant", "alice")
	modes, n, _ := countingProxyModes(alice)
	modes.resolver = func(context.Context) (map[string]string, error) {
		*n++
		return nil, errors.New("docker down")
	}
	modes.refresh(context.Background(), true)
	if *n != 1 {
		t.Fatalf("forced refresh count = %d", *n)
	}
	if modes.modeForIP("172.18.0.2") != ProxyModeDirect || *n != 1 {
		t.Fatalf("fresh listing was dropped after a failed reload, n=%d", *n)
	}
}

func TestIsolationFailedLookupDoesNotTrustStaleAddress(t *testing.T) {
	alice := containerName("tenant", "alice")
	bob := containerName("tenant", "bob")
	modes, n, _ := countingProxyModes(alice)
	modes.resolver = func(context.Context) (map[string]string, error) {
		*n++
		return nil, errors.New("docker down")
	}
	modes.mu.Lock()
	aged := modes.now().Add(-proxyModeRefreshGap - time.Second)
	modes.lastRefresh = aged
	modes.appliedAt = aged
	modes.mu.Unlock()
	if modes.modeForIP("172.18.0.2") != DefaultProxyMode {
		t.Fatal("stale address kept alice after a failed recheck")
	}
	if *n != 1 {
		t.Fatalf("failed recheck count = %d", *n)
	}
	if modes.modeForIP("172.18.0.2") != DefaultProxyMode || *n != 1 {
		t.Fatalf("second lookup inside the throttle refreshed: n=%d", *n)
	}
	modes.modes[bob] = ProxyModeProxy
	modes.resolver = func(context.Context) (map[string]string, error) {
		*n++
		return map[string]string{"172.18.0.2": bob}, nil
	}
	modes.mu.Lock()
	modes.lastRefresh = modes.now().Add(-proxyModeRefreshGap - time.Second)
	modes.mu.Unlock()
	if modes.modeForIP("172.18.0.2") != ProxyModeProxy || *n != 2 {
		t.Fatalf("recovered address mode=%s n=%d", modes.modeForIP("172.18.0.2"), *n)
	}
}

func TestIsolationSetSkipsTunnelCloseWhenListingFails(t *testing.T) {
	alice := containerName("tenant", "alice")
	modes, n, _ := countingProxyModes(alice)
	modes.resolver = func(context.Context) (map[string]string, error) {
		*n++
		return nil, errors.New("docker down")
	}
	modes.mu.Lock()
	aged := modes.now().Add(-proxyModeRefreshGap - time.Second)
	modes.lastRefresh = aged
	modes.appliedAt = aged
	modes.mu.Unlock()
	p := NewForwardProxy(ProxyConfig{Modes: modes})
	client, remote := net.Pipe()
	defer remote.Close()
	defer client.Close()
	p.mu.Lock()
	p.tunnel[client] = tunnelPeer{IP: "172.18.0.2"}
	p.mu.Unlock()
	changed, err := modes.Set(context.Background(), "tenant", "alice", ProxyModeProxy)
	if err != nil || !changed || *n != 1 {
		t.Fatalf("set err=%v changed=%v refreshes=%d", err, changed, *n)
	}
	if connClosed(client) {
		t.Fatal("stale map closed a tunnel after a failed listing")
	}
	if modes.modeForIP("172.18.0.2") != DefaultProxyMode || *n != 1 {
		t.Fatalf("stale address stayed trusted, n=%d", *n)
	}
}

func TestIsolationRemoveRuntimeContainerRefreshesOnlyWhenTheCallerCancels(t *testing.T) {
	alice := containerName("tenant", "alice")
	bob := containerName("tenant", "bob")
	ownerOf := func(modes *ProxyModeStore) string {
		modes.mu.Lock()
		defer modes.mu.Unlock()
		return modes.ips["172.18.0.2"]
	}
	newSvc := func(run func(context.Context, ...string) (string, error)) (*Service, *ProxyModeStore, *int) {
		modes, n, setMapped := countingProxyModes(alice)
		setMapped(bob)
		refuseCancelledLookup(modes)
		return &Service{ProxyModes: modes, Run: run}, modes, n
	}

	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		svc, modes, n := newSvc(func(context.Context, ...string) (string, error) {
			cancel()
			return "", context.Canceled
		})
		err := svc.removeRuntimeContainer(ctx, alice)
		if !errors.Is(err, context.Canceled) || *n != 1 || ownerOf(modes) != bob {
			t.Fatalf("err=%v n=%d owner=%s", err, *n, ownerOf(modes))
		}
	})
	t.Run("docker error", func(t *testing.T) {
		svc, modes, n := newSvc(func(context.Context, ...string) (string, error) {
			return "", errors.New("busy")
		})
		err := svc.removeRuntimeContainer(context.Background(), alice)
		if err == nil || *n != 0 || ownerOf(modes) != alice {
			t.Fatalf("err=%v n=%d owner=%s", err, *n, ownerOf(modes))
		}
	})
	t.Run("removed", func(t *testing.T) {
		svc, modes, n := newSvc(func(context.Context, ...string) (string, error) {
			return "", nil
		})
		err := svc.removeRuntimeContainer(context.Background(), alice)
		if err != nil || *n != 0 || ownerOf(modes) != alice {
			t.Fatalf("err=%v n=%d owner=%s", err, *n, ownerOf(modes))
		}
	})
}

func TestIsolationStopContainerRefreshesWhenTheAddressCanBeFree(t *testing.T) {
	alice := containerName("tenant", "alice")
	bob := containerName("tenant", "bob")
	ownerOf := func(modes *ProxyModeStore) string {
		modes.mu.Lock()
		defer modes.mu.Unlock()
		return modes.ips["172.18.0.2"]
	}
	newSvc := func(run func(context.Context, ...string) (string, error)) (*Service, *ProxyModeStore, *int) {
		modes, n, setMapped := countingProxyModes(alice)
		setMapped(bob)
		refuseCancelledLookup(modes)
		return &Service{ProxyModes: modes, Run: run}, modes, n
	}
	t.Run("stopped", func(t *testing.T) {
		svc, modes, n := newSvc(func(context.Context, ...string) (string, error) {
			return "", nil
		})
		err := svc.stopContainer(context.Background(), alice)
		if err != nil || *n != 1 || ownerOf(modes) != bob {
			t.Fatalf("err=%v n=%d owner=%s", err, *n, ownerOf(modes))
		}
	})
	t.Run("missing", func(t *testing.T) {
		svc, modes, n := newSvc(func(context.Context, ...string) (string, error) {
			return "", errors.New("Error: No such container: " + alice)
		})
		err := svc.stopContainer(context.Background(), alice)
		if err != nil || *n != 1 || ownerOf(modes) != bob {
			t.Fatalf("err=%v n=%d owner=%s", err, *n, ownerOf(modes))
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		svc, modes, n := newSvc(func(context.Context, ...string) (string, error) {
			cancel()
			return "", context.Canceled
		})
		err := svc.stopContainer(ctx, alice)
		if !errors.Is(err, context.Canceled) || *n != 1 || ownerOf(modes) != bob {
			t.Fatalf("err=%v n=%d owner=%s", err, *n, ownerOf(modes))
		}
	})
	t.Run("docker error", func(t *testing.T) {
		svc, modes, n := newSvc(func(context.Context, ...string) (string, error) {
			return "", errors.New("busy")
		})
		err := svc.stopContainer(context.Background(), alice)
		if err == nil || *n != 0 || ownerOf(modes) != alice {
			t.Fatalf("err=%v n=%d owner=%s", err, *n, ownerOf(modes))
		}
	})
}

func TestIsolationStopForgetsReleasedAddressWhenListingFails(t *testing.T) {
	alice := containerName("tenant", "alice")
	work := workspaceName("tenant", "alice")
	modes, n, _ := countingProxyModes(alice)
	modes.mu.Lock()
	modes.ips["172.18.0.3"] = alice
	modes.holders = map[string]string{
		"172.18.0.2": alice,
		"172.18.0.3": work,
	}
	modes.mu.Unlock()
	modes.resolver = func(context.Context) (map[string]string, error) {
		*n++
		return nil, errors.New("docker down")
	}
	svc := &Service{ProxyModes: modes, Run: func(context.Context, ...string) (string, error) {
		return "", nil
	}}
	if err := svc.stopContainer(context.Background(), alice); err != nil {
		t.Fatal(err)
	}
	if *n != 1 {
		t.Fatalf("refresh count = %d", *n)
	}
	if modes.modeForIP("172.18.0.2") != DefaultProxyMode {
		t.Fatal("released desktop address kept alice")
	}
	if modes.modeForIP("172.18.0.3") != ProxyModeDirect {
		t.Fatal("workspace that shares the owner was unmapped")
	}
	if *n != 1 {
		t.Fatalf("second lookup refreshed: %d", *n)
	}
}

func TestIsolationStaleListingDoesNotRestoreForgottenAddress(t *testing.T) {
	alice := containerName("tenant", "alice")
	bob := containerName("tenant", "bob")
	modes, _, _ := countingProxyModes(alice)
	started := make(chan struct{})
	release := make(chan struct{})
	calls := 0
	modes.resolver = func(context.Context) (map[string]string, error) {
		calls++
		if calls == 1 {
			close(started)
			<-release
			return map[string]string{"172.18.0.2": alice}, nil
		}
		return map[string]string{"172.18.0.2": bob}, nil
	}
	modes.mu.Lock()
	modes.holders = map[string]string{"172.18.0.2": alice}
	now := modes.now()
	modes.appliedAt = now
	modes.lastRefresh = now
	modes.modes[alice] = ProxyModeDirect
	modes.mu.Unlock()
	done := make(chan struct{})
	go func() {
		modes.refresh(context.Background(), true)
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("resolver did not start")
	}
	modes.forgetHolder(alice)
	modes.mu.Lock()
	_, still := modes.ips["172.18.0.2"]
	modes.mu.Unlock()
	if still {
		close(release)
		<-done
		t.Fatal("forget left the released address")
	}
	close(release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not return")
	}
	modes.mu.Lock()
	_, restored := modes.ips["172.18.0.2"]
	modes.mu.Unlock()
	if restored {
		t.Fatal("stale listing restored the forgotten address")
	}
	modes.refresh(context.Background(), true)
	modes.mu.Lock()
	got := modes.ips["172.18.0.2"]
	modes.mu.Unlock()
	if got != bob {
		t.Fatalf("later listing owner = %q", got)
	}
}

func TestIsolationContainerIPHoldersStayWithTheContainer(t *testing.T) {
	owner := containerName("tenant", "alice")
	text := "/maclaw-work-abc|| 172.18.0.3\n" +
		"/maclaw-redroid-phone|tenant|alice 172.19.0.8\n" +
		"/maclaw-desktop-abc|tenant|alice 172.18.0.2\n"
	owners, holders, _ := parseContainerIPRecords(text)
	if owners["172.18.0.3"] != "maclaw-desktop-abc" || holders["172.18.0.3"] != "maclaw-work-abc" {
		t.Fatalf("workspace owner=%q holder=%q", owners["172.18.0.3"], holders["172.18.0.3"])
	}
	if owners["172.19.0.8"] != owner || holders["172.19.0.8"] != "maclaw-redroid-phone" {
		t.Fatalf("redroid owner=%q holder=%q", owners["172.19.0.8"], holders["172.19.0.8"])
	}
	if owners["172.18.0.2"] != "maclaw-desktop-abc" || holders["172.18.0.2"] != "maclaw-desktop-abc" {
		t.Fatalf("desktop owner=%q holder=%q", owners["172.18.0.2"], holders["172.18.0.2"])
	}
	got := parseContainerIPs(text)
	if got["172.18.0.3"] != "maclaw-desktop-abc" || got["172.19.0.8"] != owner || got["172.18.0.2"] != "maclaw-desktop-abc" {
		t.Fatalf("owners-only parse = %v", got)
	}
}

func TestIsolationSweepRefreshSkipsExactDesktop(t *testing.T) {
	alice := containerName("tenant", "alice")
	modes, n, _ := countingProxyModes(alice)
	calls := desktopSweep(t, true, IsolationBridgeDesktops, modes)
	if *n != 0 {
		t.Fatalf("exact desktop refreshes = %d", *n)
	}
	for _, c := range calls {
		if c[0] == "rm" || (c[0] == "run" && hasToken(c, "-d") && !hasToken(c, "--rm")) {
			t.Fatalf("exact desktop was recreated: %s", strings.Join(c, " "))
		}
	}
	if modes.modeForIP("172.18.0.2") != ProxyModeDirect {
		t.Fatalf("untouched address mode = %s", modes.modeForIP("172.18.0.2"))
	}
}

func TestIsolationKnownIPRechecksAfterGap(t *testing.T) {
	alice := containerName("tenant", "alice")
	bob := containerName("tenant", "bob")
	modes, n, setMapped := countingProxyModes(alice)
	setMapped(bob)
	modes.modes[bob] = ProxyModeProxy
	if modes.modeForIP("172.18.0.2") != ProxyModeDirect {
		t.Fatal("fresh mapping was not trusted")
	}
	if *n != 0 {
		t.Fatalf("in-gap lookup refreshed: %d", *n)
	}
	modes.mu.Lock()
	aged := modes.now().Add(-proxyModeRefreshGap - time.Second)
	modes.lastRefresh = aged
	modes.appliedAt = aged
	modes.mu.Unlock()
	if modes.modeForIP("172.18.0.2") != ProxyModeProxy {
		t.Fatalf("stale address mode = %s", modes.modeForIP("172.18.0.2"))
	}
	if *n != 1 {
		t.Fatalf("stale lookup refreshes = %d", *n)
	}
	modes.mu.Lock()
	got := modes.ips["172.18.0.2"]
	modes.mu.Unlock()
	if got != bob {
		t.Fatalf("map owner = %q", got)
	}
	if modes.modeForIP("172.18.0.2") != ProxyModeProxy || *n != 1 {
		t.Fatalf("second lookup refreshed again: n=%d", *n)
	}
}

func TestIsolationReaperAlreadyStoppedDropsProxyAddress(t *testing.T) {
	const name = "maclaw-desktop-k1"
	modes, n, _ := countingProxyModes(name)
	docker := &reaperDocker{running: map[string]bool{name: false, "maclaw-desktop-k2": true}}
	svc := newReaperService(docker)
	svc.ProxyModes = modes
	(&reaper{maxIdle: time.Hour}).once(context.Background(), svc)
	if docker.count("stop --time") != 0 {
		t.Fatalf("docker stop ran against an already-stopped container: %#v", docker.calls)
	}
	if *n != 1 {
		t.Fatalf("already-stopped refresh count = %d", *n)
	}
	if modes.modeForIP("172.18.0.2") != DefaultProxyMode {
		t.Fatalf("released address mode = %s", modes.modeForIP("172.18.0.2"))
	}
	if *n != 1 {
		t.Fatalf("mode lookup refreshed again: %d", *n)
	}
}

func TestIsolationReaperBusyDisplayKeepsProxyAddress(t *testing.T) {
	const name = "maclaw-desktop-k1"
	modes, n, _ := countingProxyModes(name)
	docker := &reaperDocker{busy: "bot-1", sessionAfterStop: false}
	svc := newReaperService(docker)
	svc.ProxyModes = modes
	(&reaper{maxIdle: time.Hour}).once(context.Background(), svc)
	if docker.count("stop --time") != 0 {
		t.Fatalf("docker stop ran while a bot display was busy: %#v", docker.calls)
	}
	if *n != 0 {
		t.Fatalf("busy display refreshed the map: %d", *n)
	}
	if modes.modeForIP("172.18.0.2") != ProxyModeDirect {
		t.Fatalf("live address mode = %s", modes.modeForIP("172.18.0.2"))
	}
	if *n != 0 {
		t.Fatalf("mode lookup refreshed: %d", *n)
	}
}

func TestIsolationWorkspaceReapDropsProxyAddress(t *testing.T) {
	work := workspaceName("tenant", "alice")
	owner := containerName("tenant", "alice")
	ps := work + "\ttenant\talice"
	reap := func(t *testing.T, stopErr error) (*ProxyModeStore, *int, []string) {
		t.Helper()
		modes, n, _ := countingProxyModes(owner)
		var calls []string
		svc := &Service{
			ProxyModes: modes,
			Run: func(_ context.Context, args ...string) (string, error) {
				calls = append(calls, strings.Join(args, " "))
				switch args[0] {
				case "ps":
					return ps, nil
				case "stop":
					if !hasToken(args, workspaceStopGrace) || hasToken(args, desktopStopGrace) {
						return "", errors.New("workspace stop used the desktop grace")
					}
					return "", stopErr
				default:
					return "", errors.New("unexpected " + strings.Join(args, " "))
				}
			},
		}
		svc.workspaceUse.Store(work, time.Now().Add(-2*time.Hour))
		svc.reapWorkspaces(context.Background(), time.Hour)
		return modes, n, calls
	}
	t.Run("stopped", func(t *testing.T) {
		modes, n, calls := reap(t, nil)
		if *n != 1 {
			t.Fatalf("workspace stop refreshes = %d calls=%v", *n, calls)
		}
		if modes.modeForIP("172.18.0.2") != DefaultProxyMode || *n != 1 {
			t.Fatalf("released address refreshed again: n=%d mode=%s", *n, modes.modeForIP("172.18.0.2"))
		}
	})
	t.Run("docker error", func(t *testing.T) {
		modes, n, calls := reap(t, errors.New("busy"))
		if *n != 0 {
			t.Fatalf("failed workspace stop refreshed: n=%d calls=%v", *n, calls)
		}
		if modes.modeForIP("172.18.0.2") != ProxyModeDirect || *n != 0 {
			t.Fatalf("live address mode = %s n=%d", modes.modeForIP("172.18.0.2"), *n)
		}
	})
}

func TestIsolationSweepRefreshFollowsWorkspaceMove(t *testing.T) {
	modes, n, _ := countingProxyModes(containerName("tenant", "alice"))
	removed, _, seq := workspaceSweep(t, true, "bridge", modes)
	if !removed || *n != 2 {
		t.Fatalf("removed=%v refreshes=%d seq=%v", removed, *n, seq)
	}
	rmAt := callIndex(seq, "rm -f")
	first := callIndex(seq, "refresh-proxy-modes")
	seed := callIndexAfter(seq, "run --rm", first)
	named := callIndexAfter(seq, "--name ", seed)
	second := callIndexAfter(seq, "refresh-proxy-modes", first)
	if rmAt < 0 || first < 0 || seed < 0 || named < 0 || second < 0 || !(rmAt < first && first < seed && seed < named && named < second) {
		t.Fatalf("order rm=%d refresh=%d seed=%d run=%d refresh2=%d seq=%v", rmAt, first, seed, named, second, seq)
	}
	if callIndexAfter(seq, "refresh-proxy-modes", second) >= 0 {
		t.Fatalf("extra workspace refresh: %v", seq)
	}
}

func TestIsolationSweepRefreshFollowsWorkspaceRollback(t *testing.T) {
	modes, n, _ := countingProxyModes(containerName("tenant", "alice"))
	removed, run, _ := workspaceSweep(t, false, IsolationBridgeDesktops, modes)
	if !removed || run == nil || *n != 2 {
		t.Fatalf("removed=%v run=%v refreshes=%d", removed, run != nil, *n)
	}
	if hasToken(run, "--network") || hasPair(run, "--cap-drop", "NET_RAW") {
		t.Fatalf("rollback workspace run: %s", strings.Join(run, " "))
	}
}

func TestIsolationSweepRefreshSkipsFlagOffWorkspace(t *testing.T) {
	modes, n, _ := countingProxyModes(containerName("tenant", "alice"))
	removed, run, _ := workspaceSweep(t, false, "bridge", modes)
	if removed || run != nil || *n != 0 {
		t.Fatalf("removed=%v run=%v refreshes=%d", removed, run != nil, *n)
	}
}

func TestIsolationSweepRefreshFollowsRedroidMove(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{"bridge"}
	script.portText = "5555/tcp -> 127.0.0.1:1234"
	script.factConnectOK = true
	script.psText = "phone-1\trunning\ttenant\talice\t1234\tphone\tportrait"
	modes, n, setMapped := countingProxyModes(containerName("tenant", "alice"))
	setMapped(containerName("tenant", "bob"))
	orig := modes.resolver
	modes.resolver = func(ctx context.Context) (map[string]string, error) {
		script.calls = append(script.calls, "refresh-proxy-modes")
		return orig(ctx)
	}
	script.svc.ProxyModes = modes
	script.svc.sweepRunningRedroids(context.Background())
	if *n != 1 {
		t.Fatalf("redroid move refreshes = %d calls=%v", *n, script.calls)
	}
	disc := callIndex(script.calls, "docker network disconnect ")
	refresh := callIndex(script.calls, "refresh-proxy-modes")
	adb := callIndex(script.calls, "host adb ")
	if disc < 0 || refresh < 0 || adb < 0 || !(disc < refresh && refresh < adb) {
		t.Fatalf("order disc=%d refresh=%d adb=%d calls=%v", disc, refresh, adb, script.calls)
	}
	if callIndexAfter(script.calls, "refresh-proxy-modes", refresh) >= 0 {
		t.Fatalf("second redroid refresh: %v", script.calls)
	}
	if modes.modeForIP("172.18.0.2") != DefaultProxyMode {
		t.Fatalf("recycled address kept %s", modes.modeForIP("172.18.0.2"))
	}
}

func TestIsolationSweepRefreshSkipsExactPhone(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{IsolationBridgeRedroid}
	script.portText = "5555/tcp -> 127.0.0.1:1234"
	script.factConnectOK = true
	script.psText = "phone-1\trunning\ttenant\talice\t1234\tphone\tportrait"
	modes, n, _ := countingProxyModes(containerName("tenant", "alice"))
	script.svc.ProxyModes = modes
	script.svc.sweepRunningRedroids(context.Background())
	if *n != 0 {
		t.Fatalf("exact phone refreshes = %d", *n)
	}
	if callIndex(script.calls, "docker network connect ") >= 0 || callIndex(script.calls, "docker network disconnect ") >= 0 {
		t.Fatalf("exact phone changed networks: %v", script.calls)
	}
}

func TestIsolationSweepRefreshConnectMiss(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{"bridge"}
	modes, n, _ := countingProxyModes(containerName("tenant", "alice"))
	script.svc.ProxyModes = modes
	inner := script.svc.Run
	script.svc.Run = func(ctx context.Context, args ...string) (string, error) {
		if len(args) >= 2 && args[0] == "network" && args[1] == "connect" {
			return "", errors.New("connect refused")
		}
		return inner(ctx, args...)
	}
	err := script.svc.placeRunningRedroid(context.Background(), "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, true, "", "")
	if err == nil || *n != 0 {
		t.Fatalf("err=%v refreshes=%d", err, *n)
	}
}

func TestIsolationSweepRefreshAfterRemovedDesktop(t *testing.T) {
	modes, n, _ := countingProxyModes(containerName("tenant", "alice"))
	calls := desktopSweepRun(t, true, "bridge", modes, errors.New("run failed"))
	sawRM := false
	for _, c := range calls {
		if c[0] == "rm" {
			sawRM = true
		}
	}
	if !sawRM || *n != 3 || !desktopReleaseOrder(t, calls) {
		t.Fatalf("removed=%v refreshes=%d calls=%v", sawRM, *n, calls)
	}
}

// desktopReleaseOrder is stop, reload, rm, reload, run, reload. The stop
// frees the bridge address before the commit; the rm frees it when the
// stop did not; the last reload records the replacement container.
func desktopReleaseOrder(t *testing.T, calls [][]string) bool {
	t.Helper()
	stopAt := argvIndex(calls, "stop")
	rmAt := argvIndex(calls, "rm")
	first := argvIndex(calls, "refresh-proxy-modes")
	second := argvIndexAfter(calls, "refresh-proxy-modes", first)
	runAt := argvIndexMatch(calls, func(c []string) bool {
		return len(c) > 0 && c[0] == "run" && hasToken(c, "-d") && !hasToken(c, "--rm")
	})
	third := argvIndexAfter(calls, "refresh-proxy-modes", second)
	if stopAt < 0 || rmAt < 0 || first < 0 || second < 0 || runAt < 0 || third < 0 ||
		!(stopAt < first && first < rmAt && rmAt < second && second < runAt && runAt < third) {
		return false
	}
	return argvIndexAfter(calls, "refresh-proxy-modes", third) < 0
}

func TestIsolationSweepRefreshSkipsWakeDenial(t *testing.T) {
	prev := panelResources.Load()
	panelResources.Store(nil)
	t.Cleanup(func() { panelResources.Store(prev) })
	modes, n, _ := countingProxyModes(containerName("tenant", "alice"))
	svc := &Service{
		EnforceWakeReason: true,
		UserIsolation:     true,
		ProxyModes:        modes,
		Run: func(_ context.Context, args ...string) (string, error) {
			if len(args) > 0 && (args[0] == "rm" || args[0] == "run") {
				t.Errorf("wake denial ran %s", strings.Join(args, " "))
			}
			if len(args) > 0 && args[0] == "inspect" {
				return inspectLine(t, true, "tenant", "alice") + "|bridge", nil
			}
			return "", nil
		},
	}
	_, err := svc.createUnlocked(context.Background(), Spec{
		TenantID: "tenant", UserID: "alice", Image: "maclaw-gui:2",
		Memory: "3g", CPUs: "1.5", ShmSize: "1g",
	})
	if !errors.Is(err, ErrWakeDenied) || *n != 0 {
		t.Fatalf("err=%v refreshes=%d", err, *n)
	}
}

func TestIsolationSweepRefreshCancelledRedroidDisconnect(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{"bridge", IsolationBridgeRedroid}
	alice := containerName("tenant", "alice")
	bob := containerName("tenant", "bob")
	modes, n, setMapped := countingProxyModes(alice)
	setMapped(bob)
	refuseCancelledLookup(modes)
	origResolve := modes.resolver
	modes.resolver = func(ctx context.Context) (map[string]string, error) {
		script.calls = append(script.calls, "refresh-proxy-modes")
		return origResolve(ctx)
	}
	script.svc.ProxyModes = modes
	ctx, cancel := context.WithCancel(context.Background())
	inner := script.svc.Run
	script.svc.Run = func(runCtx context.Context, args ...string) (string, error) {
		out, err := inner(runCtx, args...)
		if err == nil && len(args) >= 2 && args[0] == "network" && args[1] == "disconnect" {
			cancel()
			return out, context.Canceled
		}
		return out, err
	}
	err := script.svc.placeRunningRedroid(ctx, "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, true, "", "")
	if !errors.Is(err, context.Canceled) || *n != 1 {
		t.Fatalf("err=%v refreshes=%d calls=%v", err, *n, script.calls)
	}
	if callIndex(script.calls, "docker network connect ") >= 0 {
		t.Fatalf("already on the target network reconnected: %v", script.calls)
	}
	modes.mu.Lock()
	got := modes.ips["172.18.0.2"]
	modes.mu.Unlock()
	if got != bob {
		t.Fatalf("map owner = %q", got)
	}
}

func TestIsolationSweepRefreshPartialRedroid(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{"bridge"}
	script.disconnectErr = errors.New("busy")
	modes, n, _ := countingProxyModes(containerName("tenant", "alice"))
	script.svc.ProxyModes = modes
	err := script.svc.placeRunningRedroid(context.Background(), "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, true, "", "")
	if err == nil || *n != 1 {
		t.Fatalf("err=%v refreshes=%d calls=%v", err, *n, script.calls)
	}
}

func TestIsolationSweepRefreshFollowsRedroidRestart(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{IsolationBridgeRedroid}
	script.portText = "5555/tcp -> 0.0.0.0:1234"
	script.factConnectOK = true
	alice := containerName("tenant", "alice")
	bob := containerName("tenant", "bob")
	modes, n, setMapped := countingProxyModes(alice)
	setMapped(bob)
	orig := modes.resolver
	modes.resolver = func(ctx context.Context) (map[string]string, error) {
		script.calls = append(script.calls, "refresh-proxy-modes")
		return orig(ctx)
	}
	script.svc.ProxyModes = modes
	err := script.svc.placeRunningRedroid(context.Background(), "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, true, "", "")
	if err != nil || *n != 1 {
		t.Fatalf("err=%v refreshes=%d calls=%v", err, *n, script.calls)
	}
	restartAt := callIndex(script.calls, "docker restart ")
	refresh := callIndex(script.calls, "refresh-proxy-modes")
	adb := callIndex(script.calls, "host adb ")
	if restartAt < 0 || refresh < 0 || adb < 0 || !(restartAt < refresh && refresh < adb) {
		t.Fatalf("order restart=%d refresh=%d adb=%d calls=%v", restartAt, refresh, adb, script.calls)
	}
	if callIndexAfter(script.calls, "refresh-proxy-modes", refresh) >= 0 {
		t.Fatalf("second restart refresh: %v", script.calls)
	}
	if callIndex(script.calls, "docker network connect ") >= 0 || callIndex(script.calls, "docker network disconnect ") >= 0 {
		t.Fatalf("exact network changed: %v", script.calls)
	}
	if modes.modeForIP("172.18.0.2") != DefaultProxyMode {
		t.Fatal("freed address kept the old mode")
	}
	if *n != 1 {
		t.Fatalf("mode lookup refreshed again: %d", *n)
	}
	modes.mu.Lock()
	got := modes.ips["172.18.0.2"]
	modes.mu.Unlock()
	if got != bob {
		t.Fatalf("map owner = %q", got)
	}
}

func TestIsolationSweepRefreshRedroidRestartError(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{IsolationBridgeRedroid}
	script.portText = "5555/tcp -> 0.0.0.0:1234"
	alice := containerName("tenant", "alice")
	modes, n, _ := countingProxyModes(alice)
	orig := modes.resolver
	modes.resolver = func(ctx context.Context) (map[string]string, error) {
		script.calls = append(script.calls, "refresh-proxy-modes")
		return orig(ctx)
	}
	script.svc.ProxyModes = modes
	inner := script.svc.Run
	script.svc.Run = func(ctx context.Context, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "restart" {
			return "", errors.New("busy")
		}
		return inner(ctx, args...)
	}
	err := script.svc.placeRunningRedroid(context.Background(), "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, true, "", "")
	if err == nil || *n != 1 {
		t.Fatalf("err=%v refreshes=%d calls=%v", err, *n, script.calls)
	}
	if callIndex(script.calls, "host adb ") >= 0 {
		t.Fatalf("restart error still booted: %v", script.calls)
	}
	if modes.modeForIP("172.18.0.2") != DefaultProxyMode {
		t.Fatal("restart error kept the old address")
	}
	if *n != 1 {
		t.Fatalf("mode lookup refreshed again: %d", *n)
	}
}

func TestIsolationSweepRefreshCancelledRedroidRestart(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{IsolationBridgeRedroid}
	script.portText = "5555/tcp -> 0.0.0.0:1234"
	alice := containerName("tenant", "alice")
	bob := containerName("tenant", "bob")
	modes, n, setMapped := countingProxyModes(alice)
	setMapped(bob)
	refuseCancelledLookup(modes)
	orig := modes.resolver
	modes.resolver = func(ctx context.Context) (map[string]string, error) {
		script.calls = append(script.calls, "refresh-proxy-modes")
		return orig(ctx)
	}
	script.svc.ProxyModes = modes
	ctx, cancel := context.WithCancel(context.Background())
	inner := script.svc.Run
	script.svc.Run = func(runCtx context.Context, args ...string) (string, error) {
		out, err := inner(runCtx, args...)
		if err == nil && len(args) > 0 && args[0] == "restart" {
			cancel()
			return out, context.Canceled
		}
		return out, err
	}
	err := script.svc.placeRunningRedroid(ctx, "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, true, "", "")
	if !errors.Is(err, context.Canceled) || *n != 1 {
		t.Fatalf("err=%v refreshes=%d calls=%v", err, *n, script.calls)
	}
	if callIndex(script.calls, "host adb ") >= 0 {
		t.Fatalf("cancelled restart still booted: %v", script.calls)
	}
	modes.mu.Lock()
	got := modes.ips["172.18.0.2"]
	modes.mu.Unlock()
	if got != bob {
		t.Fatalf("map owner = %q", got)
	}
}

func TestIsolationFailedDisconnectKeepsHeldAddress(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{"bridge"}
	script.disconnectErr = errors.New("busy")
	alice := containerName("tenant", "alice")
	modes, n, _ := countingProxyModes(alice)
	modes.mu.Lock()
	modes.ips["172.19.0.8"] = alice
	modes.holders = map[string]string{
		"172.18.0.2": alice,
		"172.19.0.8": "phone-1",
	}
	modes.mu.Unlock()
	modes.resolver = func(context.Context) (map[string]string, error) {
		*n++
		return nil, errors.New("docker down")
	}
	script.svc.ProxyModes = modes
	err := script.svc.placeRunningRedroid(context.Background(), "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, true, "", "")
	if err == nil || *n != 1 {
		t.Fatalf("err=%v refreshes=%d", err, *n)
	}
	if modes.modeForIP("172.19.0.8") != ProxyModeDirect || modes.modeForIP("172.18.0.2") != ProxyModeDirect {
		t.Fatal("failed disconnect dropped an address the phone still holds")
	}
	if *n != 1 {
		t.Fatalf("second lookup refreshed: %d", *n)
	}
}

func TestIsolationRedroidRestartHoldsReleasedAddress(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{IsolationBridgeRedroid}
	script.portText = "5555/tcp -> 0.0.0.0:1234"
	script.factConnectOK = true
	alice := containerName("tenant", "alice")
	modes, n, _ := countingProxyModes(alice)
	modes.mu.Lock()
	modes.ips["172.19.0.8"] = alice
	modes.holders = map[string]string{
		"172.18.0.2": alice,
		"172.19.0.8": "phone-1",
	}
	modes.mu.Unlock()
	failListing := false
	modes.resolver = func(context.Context) (map[string]string, error) {
		if !failListing {
			return map[string]string{"172.19.0.8": alice + "\x00" + "phone-1"}, nil
		}
		*n++
		return nil, errors.New("docker down")
	}
	script.svc.ProxyModes = modes
	started := make(chan struct{})
	release := make(chan struct{})
	closed := false
	unblock := func() {
		if !closed {
			closed = true
			close(release)
		}
	}
	defer unblock()
	inner := script.svc.Run
	script.svc.Run = func(ctx context.Context, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "restart" {
			select {
			case <-started:
			default:
				close(started)
			}
			<-release
		}
		return inner(ctx, args...)
	}
	done := make(chan error, 1)
	go func() {
		done <- script.svc.placeRunningRedroid(context.Background(), "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, true, "", "")
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("restart did not start")
	}
	if modes.modeForIP("172.19.0.8") != DefaultProxyMode {
		t.Fatal("phone address stayed mapped during restart")
	}
	if modes.modeForIP("172.18.0.2") != ProxyModeDirect {
		t.Fatal("desktop address was dropped with the phone")
	}
	modes.refresh(context.Background(), true)
	if modes.modeForIP("172.19.0.8") != DefaultProxyMode {
		t.Fatal("listing during restart restored the phone address")
	}
	failListing = true
	unblock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("restart did not finish")
	}
	if *n != 1 || modes.modeForIP("172.19.0.8") != DefaultProxyMode || modes.modeForIP("172.18.0.2") != ProxyModeDirect {
		t.Fatalf("after failed reload n=%d phone=%s desktop=%s", *n, modes.modeForIP("172.19.0.8"), modes.modeForIP("172.18.0.2"))
	}
	if *n != 1 {
		t.Fatalf("second lookup refreshed: %d", *n)
	}
}

func TestIsolationRedroidDisconnectHoldsReleasedAddress(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{"bridge", IsolationBridgeRedroid}
	script.portText = "5555/tcp -> 127.0.0.1:1234"
	script.factConnectOK = true
	alice := containerName("tenant", "alice")
	modes, n, _ := countingProxyModes(alice)
	modes.mu.Lock()
	modes.ips["172.19.0.8"] = alice
	modes.holders = map[string]string{
		"172.18.0.2": alice,
		"172.19.0.8": "phone-1",
	}
	modes.mu.Unlock()
	failListing := false
	modes.resolver = func(context.Context) (map[string]string, error) {
		if !failListing {
			return map[string]string{"172.19.0.8": alice + "\x00" + "phone-1"}, nil
		}
		*n++
		return nil, errors.New("docker down")
	}
	script.svc.ProxyModes = modes
	started := make(chan struct{})
	release := make(chan struct{})
	closed := false
	unblock := func() {
		if !closed {
			closed = true
			close(release)
		}
	}
	defer unblock()
	inner := script.svc.Run
	blocked := false
	script.svc.Run = func(ctx context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		if !blocked && len(args) > 0 && args[0] == "inspect" && strings.Contains(line, ".State.Pid") {
			blocked = true
			close(started)
			<-release
		}
		return inner(ctx, args...)
	}
	done := make(chan error, 1)
	go func() {
		done <- script.svc.placeRunningRedroid(context.Background(), "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, true, "", "")
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("lock did not start")
	}
	if modes.modeForIP("172.19.0.8") != DefaultProxyMode {
		t.Fatal("phone address stayed mapped after disconnect")
	}
	if modes.modeForIP("172.18.0.2") != ProxyModeDirect {
		t.Fatal("desktop address was dropped with the phone")
	}
	modes.refresh(context.Background(), true)
	if modes.modeForIP("172.19.0.8") != DefaultProxyMode {
		t.Fatal("listing after disconnect restored the phone address")
	}
	failListing = true
	unblock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("disconnect move did not finish")
	}
	if *n != 1 || modes.modeForIP("172.19.0.8") != DefaultProxyMode || modes.modeForIP("172.18.0.2") != ProxyModeDirect {
		t.Fatalf("after failed reload n=%d phone=%s desktop=%s", *n, modes.modeForIP("172.19.0.8"), modes.modeForIP("172.18.0.2"))
	}
	if *n != 1 {
		t.Fatalf("second lookup refreshed: %d", *n)
	}
}

func TestIsolationResetReleasesProxyAddress(t *testing.T) {
	f := newFakeComputer(t)
	alice := containerName("tenant", "alice")
	modes, n, _ := countingProxyModes(alice)
	refreshAt := -1
	orig := modes.resolver
	modes.resolver = func(ctx context.Context) (map[string]string, error) {
		f.mu.Lock()
		refreshAt = len(f.calls)
		f.mu.Unlock()
		return orig(ctx)
	}
	svc := &Service{Run: f.run, ComputerDir: t.TempDir(), ProxyModes: modes}
	if _, err := svc.Reset(context.Background(), Spec{TenantID: "tenant", UserID: "alice"}, false); err != nil {
		t.Fatal(err)
	}
	if *n != 2 {
		t.Fatalf("reset refreshes = %d", *n)
	}
	if refreshAt < 0 || refreshAt >= len(f.calls) || !strings.HasPrefix(f.calls[refreshAt], "volume inspect ") {
		t.Fatalf("refresh at %d, calls=%v", refreshAt, f.calls)
	}
	if stopAt := f.has("stop "); stopAt < 0 || stopAt >= refreshAt {
		t.Fatalf("stop at %d, last refresh at %d, calls=%v", stopAt, refreshAt, f.calls)
	}
	sawDesk, sawWork := false, false
	work := workspaceName("tenant", "alice")
	for _, call := range f.calls[:refreshAt] {
		if call == "rm -f "+alice {
			sawDesk = true
		}
		if call == "rm -f "+work {
			sawWork = true
		}
	}
	if !sawDesk || !sawWork {
		t.Fatalf("desktop=%v workspace=%v before refresh, calls=%v", sawDesk, sawWork, f.calls[:refreshAt])
	}
	if modes.modeForIP("172.18.0.2") != DefaultProxyMode {
		t.Fatal("freed address kept the old mode")
	}
	if *n != 2 {
		t.Fatalf("mode lookup refreshed again: %d", *n)
	}
}

func TestIsolationResetRmFailureStillDropsStoppedAddress(t *testing.T) {
	f := newFakeComputer(t)
	alice := containerName("tenant", "alice")
	modes, n, _ := countingProxyModes(alice)
	svc := &Service{
		ComputerDir: t.TempDir(),
		ProxyModes:  modes,
		Run: func(ctx context.Context, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "rm" {
				return "", errors.New("rm failed")
			}
			return f.run(ctx, args...)
		},
	}
	if _, err := svc.Reset(context.Background(), Spec{TenantID: "tenant", UserID: "alice"}, false); err == nil {
		t.Fatal("expected rm error")
	}
	if *n != 1 {
		t.Fatalf("stopped desktop refreshes = %d", *n)
	}
	if modes.modeForIP("172.18.0.2") != DefaultProxyMode {
		t.Fatal("stopped address kept the old mode")
	}
	if *n != 1 {
		t.Fatalf("mode lookup refreshed again: %d", *n)
	}
	if f.has("stop ") < 0 {
		t.Fatalf("desktop was not stopped: %v", f.calls)
	}
	if f.has("volume inspect ") >= 0 || f.has("rm -f "+alice) >= 0 {
		t.Fatalf("rm failure still released the container: %v", f.calls)
	}
}

func TestIsolationRestartDropsReleasedProxyAddress(t *testing.T) {
	f := newFakeComputer(t)
	modes, n, _ := countingProxyModes(containerName("tenant", "alice"))
	svc := &Service{Run: f.run, ComputerDir: t.TempDir(), ProxyModes: modes}
	if _, err := svc.Restart(context.Background(), Spec{TenantID: "tenant", UserID: "alice"}, false); err != nil {
		t.Fatal(err)
	}
	stopAt, startAt := f.has("stop "), f.has("start ")
	if *n != 1 || stopAt < 0 || startAt < stopAt {
		t.Fatalf("refreshes=%d stop=%d start=%d calls=%v", *n, stopAt, startAt, f.calls)
	}
	if modes.modeForIP("172.18.0.2") != DefaultProxyMode {
		t.Fatal("released address kept the old mode")
	}
	if *n != 1 {
		t.Fatalf("mode lookup refreshed again: %d", *n)
	}
	if f.has("rm ") >= 0 {
		t.Fatalf("restart removed the container: %v", f.calls)
	}
}

func TestIsolationRedroidRecreateReleasesProxyAddress(t *testing.T) {
	for _, rmErr := range []error{nil, errors.New("Error: No such container: phone")} {
		n, seq, err := openRecreatedRedroid(t, rmErr)
		if err != nil {
			t.Fatalf("rm %v: %v seq=%v", rmErr, err, seq)
		}
		if *n != 2 {
			t.Fatalf("rm %v refreshes = %d seq=%v", rmErr, *n, seq)
		}
		stopAt, rmAt, firstRefresh, refreshAt, runAt := -1, -1, -1, -1, -1
		refreshes := 0
		for i, line := range seq {
			switch {
			case stopAt < 0 && strings.HasPrefix(line, "stop "):
				stopAt = i
			case rmAt < 0 && strings.HasPrefix(line, "rm -f "):
				rmAt = i
			case line == "refresh":
				refreshes++
				if firstRefresh < 0 {
					firstRefresh = i
				}
				refreshAt = i
			case runAt < 0 && strings.HasPrefix(line, "run -d "):
				runAt = i
			}
		}
		if refreshes != 2 || !(stopAt >= 0 && stopAt < firstRefresh && firstRefresh < rmAt && rmAt < refreshAt && refreshAt < runAt) {
			t.Fatalf("rm %v order stop=%d refresh=%d rm=%d refresh2=%d run=%d seq=%v", rmErr, stopAt, firstRefresh, rmAt, refreshAt, runAt, seq)
		}
	}
	n, seq, err := openRecreatedRedroid(t, errors.New("rm failed"))
	if err == nil || *n != 1 {
		t.Fatalf("err=%v refreshes=%d seq=%v", err, *n, seq)
	}
	if callIndex(seq, "stop ") < 0 || callIndex(seq, "run -d ") >= 0 {
		t.Fatalf("failed rm sequence: %v", seq)
	}
}

func TestIsolationRedroidReuseKeepsProxyAddress(t *testing.T) {
	n, seq, err := openRecreatedRedroid(t, errRedroidReuse)
	if err != nil {
		t.Fatal(err)
	}
	if *n != 0 {
		t.Fatalf("reuse refreshed: %d seq=%v", *n, seq)
	}
	for _, line := range seq {
		if strings.HasPrefix(line, "rm ") || strings.HasPrefix(line, "run -d ") {
			t.Fatalf("reuse recreated: %v", seq)
		}
	}
}

// errRedroidReuse tells openRecreatedRedroid to inspect a container that
// already matches, so the open path must not delete it.
var errRedroidReuse = errors.New("reuse")

func openRecreatedRedroid(t *testing.T, rmErr error) (*int, []string, error) {
	t.Helper()
	spec := Spec{
		TenantID: "tenant", UserID: "alice", BotID: "bot_1",
		DesktopType: desktop.BotDesktopTypeAndroidTablet,
		Orientation: "portrait",
	}
	resolved, err := desktop.NormalizeRedroidSpec(redroidSpecOf(spec))
	if err != nil {
		t.Fatal(err)
	}
	modes, n, _ := countingProxyModes(containerName("tenant", "alice"))
	withBinderMount(t)
	var seq []string
	orig := modes.resolver
	modes.resolver = func(ctx context.Context) (map[string]string, error) {
		seq = append(seq, "refresh")
		return orig(ctx)
	}
	reuse := errors.Is(rmErr, errRedroidReuse)
	image := "old-image"
	if reuse {
		image = resolved.Spec.Image
		rmErr = nil
	}
	svc := &Service{
		AdvertiseHost:   "docker.example",
		PublishBind:     "127.0.0.1",
		DesktopProxyURL: "http://172.17.0.1:18083",
		redroidGPU:      redroidGPUGuestProbe(),
		ProxyModes:      modes,
		fdroidHook:      func(int) {},
		adbKeyboardHook: func(int) {},
		browserHook:     func(int) {},
		Run: func(_ context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			seq = append(seq, line)
			switch {
			case args[0] == "inspect" && args[len(args)-1] == resolved.Container:
				return "true|" + image + "|" + string(resolved.Kind) + "|" + string(resolved.Orient) + "|" + strconv.Itoa(resolved.ADBPort), nil
			case args[0] == "image":
				return "sha256:redroid", nil
			case args[0] == "rm":
				return "", rmErr
			case args[0] == "volume":
				return "vol", nil
			default:
				return "", nil
			}
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			if len(args) >= 2 && args[0] == "adb" && args[1] == "connect" {
				return "connected to " + args[2], nil
			}
			return "", nil
		},
	}
	_, err = svc.openRedroidUnlocked(context.Background(), spec, resolved)
	return n, seq, err
}

func TestIsolationStoppedRedroidIsNotRestarted(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{"bridge"}
	script.portText = "5555/tcp -> 0.0.0.0:1234"
	err := script.svc.placeRunningRedroid(context.Background(), "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, false, "", "")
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
	err := script.svc.placeRunningRedroid(context.Background(), "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, true, "", "")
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
	err := script.svc.placeRunningRedroid(context.Background(), "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, true, "", "")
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
	err := script.svc.placeRunningRedroid(context.Background(), "phone-1", "1234", "127.0.0.1", IsolationBridgeRedroid, "172.19.0.1", true, true, "", "")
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
	buf := captureDesktopLog(t)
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
	text := buf.String()
	if strings.Count(text, "[desktopd] isolation proxy legacy listener closed") != 1 {
		t.Fatalf("close log: %s", text)
	}
	if strings.Count(text, "[desktopd] isolation proxy legacy listener open pending=1") != 1 {
		t.Fatalf("reopen log: %s", text)
	}
}

func TestIsolationReconcileRestoresIPv4JumpsWhenIP6InsertFails(t *testing.T) {
	var host [][]string
	var docker [][]string
	svc := &Service{
		UserIsolation: true,
		Run: func(_ context.Context, args ...string) (string, error) {
			docker = append(docker, append([]string(nil), args...))
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			host = append(host, append([]string(nil), args...))
			if len(args) > 0 && args[0] == "ip6tables" {
				for _, tok := range args {
					if tok == "-I" {
						return "", errors.New("No chain/target/match by that name")
					}
				}
			}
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
	created, inserted := -1, -1
	for i, args := range host {
		if len(args) == 0 || args[0] != "ip6tables" {
			continue
		}
		hasN, hasUser, hasI := false, false, false
		for _, tok := range args {
			switch tok {
			case "-N":
				hasN = true
			case "DOCKER-USER":
				hasUser = true
			case "-I":
				hasI = true
			}
		}
		if hasN && hasUser && created < 0 {
			created = i
		}
		if hasI && inserted < 0 {
			inserted = i
		}
	}
	if created < 0 || inserted < 0 || created > inserted {
		t.Fatalf("ip6tables -N DOCKER-USER did not run before -I: %v", host)
	}
	if !isolationInserted(host, "INPUT", IsolationChainInput) {
		t.Fatal("IPv4 INPUT jump was not restored after the ip6 insert failed")
	}
	if !isolationInsertedOnBin(host, "iptables", "DOCKER-USER", IsolationChainFilter) {
		t.Fatal("IPv4 DOCKER-USER jump was not restored")
	}
	if !isolationInserted(host, "PREROUTING", IsolationChainRaw) {
		t.Fatal("raw PREROUTING jump was not restored")
	}
	if !sawCommand(docker, "ps") {
		t.Fatal("veth repair did not run after the ip6 insert failed")
	}
}

func isolationInsertedOnBin(host [][]string, bin, chain, target string) bool {
	for _, args := range host {
		if len(args) == 0 || args[0] != bin {
			continue
		}
		if isolationInserted([][]string{args}, chain, target) {
			return true
		}
	}
	return false
}

func sawCommand(calls [][]string, name string) bool {
	for _, args := range calls {
		if len(args) > 0 && args[0] == name {
			return true
		}
	}
	return false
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

func TestIsolationReconcileIgnoresDockerOwnedRules(t *testing.T) {
	gwL, gwR := "172.18.0.1", "172.19.0.1"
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
			bin, _, chain, listing := isolationHostChain(args)
			if !listing {
				return "", nil
			}
			chunk := IsolationDesiredChunk(bin, "", chain, gwL, gwR, "")
			return iptablesDump(chain, chunk, true), nil
		},
	}
	svc.setIsolationGateways(gwL, gwR)
	svc.reconcileIsolation(context.Background())
	if n := countToken(host, "-I"); n != 0 {
		t.Fatalf("docker-owned rules forced %d inserts", n)
	}
	if isolationFlushedRaw(host) {
		t.Fatal("flushed MACLAW-ISOLATION-RAW while the jump was still present")
	}
}

func TestIsolationReconcileKeepsSourcePinsWhenJumpRemains(t *testing.T) {
	gwL, gwR := "172.18.0.1", "172.19.0.1"
	var host [][]string
	svc := &Service{
		UserIsolation:     true,
		isolationIPTables: "iptables",
		Run: func(context.Context, ...string) (string, error) {
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			host = append(host, append([]string(nil), args...))
			bin, _, chain, listing := isolationHostChain(args)
			if !listing {
				return "", nil
			}
			chunk := IsolationDesiredChunk(bin, "", chain, gwL, gwR, "")
			keep := chain != "INPUT"
			return iptablesDump(chain, chunk, keep), nil
		},
	}
	svc.setIsolationGateways(gwL, gwR)
	svc.reconcileIsolation(context.Background())
	if isolationFlushedRaw(host) {
		t.Fatal("flushed source pins while PREROUTING still jumped to MACLAW-ISOLATION-RAW")
	}
	if !isolationInserted(host, "INPUT", IsolationChainInput) {
		t.Fatal("missing INPUT jump was not restored")
	}
	if isolationInserted(host, "PREROUTING", IsolationChainRaw) {
		t.Fatal("reinserted a PREROUTING jump that was still present")
	}
}

func TestIsolationReconcileDoesNotDuplicateNftARP(t *testing.T) {
	restoreHostNICs(t)
	readHostNICs = func() ([]HostNIC, error) {
		return []HostNIC{{Name: "vethred", IfIndex: 30, IfLink: 12, Master: IsolationDevRedroid}}, nil
	}
	gwL, gwR := "172.18.0.1", "172.19.0.1"
	desired := IsolationDesiredObservation("iptables", gwL, gwR, "")
	var rules []string
	adds := 0
	svc := &Service{
		UserIsolation:     true,
		isolationARP:      "nft",
		isolationIPTables: "iptables",
		isolationRuleSum:  IsolationRuleChecksum(desired),
		Run: func(_ context.Context, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "ps" {
				return "phone-1\trunning\ttenant\talice\t1234\tphone\tportrait", nil
			}
			if len(args) > 0 && args[0] == "inspect" {
				return "99|172.19.0.2|02:42:ac:13:00:02", nil
			}
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			if len(args) >= 2 && args[0] == "nft" && args[1] == "list" {
				var b strings.Builder
				for _, rule := range rules {
					b.WriteString(strings.Replace(rule, "iifname vethred", `iifname "vethred"`, 1))
					b.WriteByte('\n')
				}
				return b.String(), nil
			}
			if len(args) >= 3 && args[0] == "nft" && args[1] == "add" && args[2] == "rule" {
				adds++
				rules = append(rules, strings.Join(args[6:], " "))
				return "", nil
			}
			bin, _, chain, listing := isolationHostChain(args)
			if listing {
				chunk := IsolationDesiredChunk(bin, "", chain, gwL, gwR, "")
				return iptablesDump(chain, chunk, true), nil
			}
			if len(args) > 0 && args[0] == "nsenter" {
				return "12", nil
			}
			return "", nil
		},
	}
	svc.setIsolationGateways(gwL, gwR)
	svc.reconcileIsolation(context.Background())
	svc.reconcileIsolation(context.Background())
	if adds != 2 {
		t.Fatalf("nft add count=%d rules=%v", adds, rules)
	}
}

func TestIsolationCheckArgvKeepsInsertShape(t *testing.T) {
	gw, port := "172.18.0.1", "18083"
	rules := IsolationInputRules(IsolationDevDesktops, IsolationDevRedroid, gw, "172.19.0.1", port)
	var conntrack, dport []string
	for _, rule := range rules {
		text := strings.Join(rule, " ")
		if conntrack == nil && strings.Contains(text, "--ctstate ESTABLISHED,RELATED") && strings.Contains(text, IsolationDevDesktops) {
			conntrack = rule
		}
		if dport == nil && strings.Contains(text, "--dport "+port) && strings.Contains(text, "-d "+gw) {
			dport = rule
		}
	}
	if conntrack == nil || dport == nil {
		t.Fatalf("rows conntrack=%v dport=%v", conntrack, dport)
	}
	gotC := strings.Join(isolationCheckArgv("iptables", "filter", conntrack), " ")
	wantC := "iptables -t filter -C " + strings.Join(conntrack[1:], " ")
	if gotC != wantC || strings.Contains(gotC, "RELATED,ESTABLISHED") {
		t.Fatalf("conntrack check %s", gotC)
	}
	gotD := strings.Join(isolationCheckArgv("iptables", "filter", dport), " ")
	wantD := "iptables -t filter -C " + strings.Join(dport[1:], " ")
	if gotD != wantD || strings.Contains(gotD, "/32") || strings.Contains(gotD, "-m tcp") {
		t.Fatalf("dport check %s", gotD)
	}
}

func TestIsolationReconcileAcceptsIptablesSaveForm(t *testing.T) {
	gwL, gwR, port := "172.18.0.1", "172.19.0.1", "18083"
	bin := "iptables"
	desired := IsolationDesiredObservation(bin, gwL, gwR, port)
	want := map[string]struct{}{}
	conntrack := 0
	for _, owned := range isolationOwnedChains(bin, gwL, gwR, port) {
		for _, rule := range owned.rules {
			argv := isolationCheckArgv(owned.bin, owned.table, rule)
			want[strings.Join(argv, "\x00")] = struct{}{}
			if strings.Contains(strings.Join(argv, " "), "--ctstate ESTABLISHED,RELATED") {
				conntrack++
			}
		}
	}
	if conntrack != 3 {
		t.Fatalf("conntrack checks = %d", conntrack)
	}
	var host [][]string
	checked := map[string]struct{}{}
	svc := newIsolationCheckService(&host, gwL, gwR, port, desired, func(args []string) error {
		key := strings.Join(args, "\x00")
		if _, ok := want[key]; !ok {
			return errors.New("absent")
		}
		checked[key] = struct{}{}
		return nil
	})
	svc.reconcileIsolation(context.Background())
	if n := countToken(host, "-I"); n != 0 {
		t.Fatalf("present rules forced %d inserts", n)
	}
	for _, chain := range []string{IsolationChainInput, IsolationChainFilter, IsolationChainIP6} {
		if isolationFlushedChain(host, chain) {
			t.Fatalf("flushed %s while every -C matched the insert argv", chain)
		}
	}
	if len(checked) != len(want) {
		t.Fatalf("checked %d of %d rules", len(checked), len(want))
	}

	host = nil
	var later bool
	var failed bool
	svc = newIsolationCheckService(&host, gwL, gwR, port, desired, func(args []string) error {
		if !failed && isolationCheckIsInputConntrack(args) {
			failed = true
			return errors.New("absent")
		}
		if failed {
			later = true
		}
		key := strings.Join(args, "\x00")
		if _, ok := want[key]; !ok {
			return errors.New("absent")
		}
		return nil
	})
	svc.reconcileIsolation(context.Background())
	if !failed || !later {
		t.Fatal("a missing conntrack rule aborted the pass")
	}
	if !isolationFlushedChain(host, IsolationChainInput) {
		t.Fatal("missing conntrack rule did not refill MACLAW-INPUT")
	}
	if isolationFlushedChain(host, IsolationChainFilter) || isolationFlushedChain(host, IsolationChainIP6) {
		t.Fatal("a missing INPUT rule flushed another chain")
	}
}

func isolationCheckIsInputConntrack(args []string) bool {
	hasChain, hasState, hasDev := false, false, false
	for _, arg := range args {
		switch arg {
		case IsolationChainInput:
			hasChain = true
		case "ESTABLISHED,RELATED":
			hasState = true
		case IsolationDevDesktops:
			hasDev = true
		}
	}
	return hasChain && hasState && hasDev
}

func newIsolationCheckService(host *[][]string, gwL, gwR, port, desired string, onCheck func([]string) error) *Service {
	svc := &Service{
		UserIsolation:       true,
		isolationIPTables:   "iptables",
		isolationListenPort: port,
		isolationRuleSum:    IsolationRuleChecksum(desired),
		Run: func(context.Context, ...string) (string, error) {
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			*host = append(*host, append([]string(nil), args...))
			for _, arg := range args {
				if arg == "-C" {
					if err := onCheck(args); err != nil {
						return "", err
					}
					return "", nil
				}
			}
			b, _, chain, listing := isolationHostChain(args)
			if listing {
				return IsolationDesiredChunk(b, "", chain, gwL, gwR, port), nil
			}
			return "", nil
		},
	}
	svc.setIsolationGateways(gwL, gwR)
	return svc
}

func TestIsolationSweepKeepsPhonePortrait(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{IsolationBridgeRedroid}
	script.portText = "5555/tcp -> 127.0.0.1:1234"
	script.factConnectOK = true
	script.psText = "phone-1\trunning\ttenant\talice\t1234\tphone\tportrait"
	script.svc.sweepRunningRedroids(context.Background())
	if callIndex(script.calls, "docker ps -a ") < 0 {
		t.Fatalf("sweep did not list stopped phones: %v", script.calls)
	}
	host := strings.Join(script.calls, "\n")
	if !strings.Contains(host, "wm size 1080x2400") || !strings.Contains(host, "wm density 420") || !strings.Contains(host, "user_rotation 0") {
		t.Fatalf("phone portrait:\n%s", host)
	}
	if strings.Contains(host, "2400x1080") || strings.Contains(host, "user_rotation 1") {
		t.Fatalf("portrait phone was rotated:\n%s", host)
	}
}

func TestIsolationSweepMovesStoppedRedroidWithoutStarting(t *testing.T) {
	script := newRedroidScript(t)
	script.nets = []string{"bridge"}
	script.psText = "phone-1\texited\ttenant\talice\t1234\tphone\tportrait\nghost\tdead\ttenant\talice\t1234\tphone\tportrait"
	script.svc.sweepRunningRedroids(context.Background())
	connectAt := callIndex(script.calls, "docker network connect "+IsolationBridgeRedroid+" ")
	disconnectAt := callIndex(script.calls, "docker network disconnect ")
	if connectAt < 0 || disconnectAt < 0 || connectAt > disconnectAt {
		t.Fatalf("stopped order: %v", script.calls)
	}
	if script.restarts != 0 || script.sawADB || script.svc.isolationContains("phone-1") {
		t.Fatalf("restarts=%d adb=%v pending=%v", script.restarts, script.sawADB, script.svc.isolationContains("phone-1"))
	}
	for _, c := range script.calls {
		if strings.Contains(c, "ghost") || strings.Contains(c, "docker restart ") || strings.Contains(c, "docker start ") {
			t.Fatalf("stopped sweep started or touched a dead phone: %s", c)
		}
	}
}

func TestIsolationOpenLocksVethBeforeADB(t *testing.T) {
	resolved := testTabletResolved(t)
	calls, err := openIsolatedRedroid(t, resolved, false)
	if err != nil {
		t.Fatal(err)
	}
	lockAt := callIndex(calls, "nsenter ")
	bridgeAt := callIndex(calls, "bridge link ")
	adbAt := callIndex(calls, "adb ")
	runAt := callIndex(calls, "docker run ")
	if runAt < 0 || lockAt < runAt || bridgeAt < lockAt || adbAt < bridgeAt {
		t.Fatalf("order run=%d lock=%d bridge=%d adb=%d calls=%v", runAt, lockAt, bridgeAt, adbAt, calls)
	}
	host := strings.Join(calls, "\n")
	if !strings.Contains(host, "wm size 1920x1200") || !strings.Contains(host, "wm density 240") || !strings.Contains(host, "user_rotation 0") {
		t.Fatalf("tablet landscape:\n%s", host)
	}
	if strings.Contains(host, "2400x1080") || strings.Contains(host, "user_rotation 1") || strings.Contains(host, "wm density 420") {
		t.Fatalf("tablet was rewritten as a rotated phone:\n%s", host)
	}
	if !strings.Contains(host, "--network "+IsolationBridgeRedroid) || strings.Contains(host, "--cap-drop") {
		t.Fatalf("redroid run args:\n%s", host)
	}
	// Isolation does not call connectRedroidADB. The freezer puts still have
	// to land, and only after boot_completed: that wait is the one path both
	// opens share. A put that ran earlier would race a system server that
	// has not published settings yet, and the next refresh would freeze again.
	bootAt := strings.Index(host, "boot_completed")
	freezerAt := strings.Index(host, "settings put global cached_apps_freezer disabled")
	deviceAt := strings.Index(host, "device_config put activity_manager use_freezer false")
	if bootAt < 0 || freezerAt < bootAt || deviceAt < freezerAt {
		t.Fatalf("isolation open did not disable the freezer after boot_completed:\n%s", host)
	}
}

func TestIsolationOpenLockFailureSkipsADB(t *testing.T) {
	resolved := testTabletResolved(t)
	calls, err := openIsolatedRedroid(t, resolved, true)
	if err == nil {
		t.Fatal("lock failure returned nil")
	}
	if callIndex(calls, "adb ") >= 0 {
		t.Fatalf("adb ran after a failed lock: %v", calls)
	}
	if callIndex(calls, "nsenter ") < 0 || callIndex(calls, "docker run ") < 0 {
		t.Fatalf("create did not reach the lock: %v", calls)
	}
}

func testTabletResolved(t *testing.T) desktop.RedroidResolved {
	t.Helper()
	user := desktop.BotDesktopUser("alice", "bot1")
	resolved, err := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
		TenantID:    "tenant",
		DesktopUser: user,
		DesktopType: desktop.BotDesktopTypeAndroidTablet,
		Orientation: string(desktop.RedroidLandscape),
	})
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func openIsolatedRedroid(t *testing.T, resolved desktop.RedroidResolved, lockFails bool) ([]string, error) {
	t.Helper()
	restoreHostNICs(t)
	readHostNICs = func() ([]HostNIC, error) {
		return []HostNIC{{Name: "vethred", IfIndex: 30, IfLink: 12, Master: IsolationDevRedroid}}, nil
	}
	created := false
	withBinderMount(t)
	var calls []string
	svc := &Service{
		UserIsolation:   true,
		PublishBind:     "127.0.0.1",
		DesktopProxyURL: "http://172.17.0.1:18083",
		redroidGPU:      redroidGPUGuestProbe(),
		isolationARP:    "ebtables",
		fdroidHook:      func(int) {},
		adbKeyboardHook: func(int) {},
		browserHook:     func(int) {},
		Run: func(_ context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			calls = append(calls, "docker "+line)
			switch {
			case args[0] == "image":
				return "sha256:base", nil
			case args[0] == "volume":
				return "vol", nil
			case args[0] == "inspect" && strings.Contains(line, ".State.Pid"):
				return "99|172.19.0.2|02:42:ac:13:00:02", nil
			case args[0] == "inspect" && strings.Contains(line, "range $k"):
				return IsolationBridgeRedroid, nil
			case args[0] == "inspect" && strings.Contains(line, ".State.Running"):
				if !created {
					return "", errors.New("no such container")
				}
				return "true", nil
			case args[0] == "run":
				created = true
				return "id", nil
			case args[0] == "port":
				return "5555/tcp -> 127.0.0.1:" + strconv.Itoa(resolved.ADBPort), nil
			default:
				return "", nil
			}
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			calls = append(calls, "host "+line)
			if lockFails && args[0] == "nsenter" {
				return "", errors.New("nsenter failed")
			}
			if args[0] == "nsenter" {
				return "12", nil
			}
			if len(args) >= 2 && args[0] == "adb" && args[1] == "connect" {
				return "connected to " + args[2], nil
			}
			if strings.Contains(line, "ip route") {
				return "default via 172.19.0.1 dev eth0", nil
			}
			return "", nil
		},
	}
	svc.setIsolationGateways("172.18.0.1", "172.19.0.1")
	spec := Spec{TenantID: "tenant", UserID: "alice", BotID: "bot1"}
	_, err := svc.openRedroidUnlocked(context.Background(), spec, resolved)
	if lockFails && err != nil && !svc.isolationContains(resolved.Container) {
		t.Fatal("lock failure did not keep the phone pending")
	}
	return calls, err
}

func isolationHostChain(args []string) (bin, table, chain string, listing bool) {
	if len(args) == 0 {
		return "", "", "", false
	}
	bin = args[0]
	table = "filter"
	for i := 0; i < len(args); i++ {
		if args[i] == "-t" && i+1 < len(args) {
			table = args[i+1]
		}
		if args[i] == "-S" && i+1 < len(args) {
			chain = args[i+1]
			listing = true
		}
	}
	return bin, table, chain, listing
}

func iptablesDump(chain, chunk string, keepOwned bool) string {
	var b strings.Builder
	b.WriteString("-P " + chain + " ACCEPT\n")
	if keepOwned && chunk != "" {
		b.WriteString(chunk)
		b.WriteByte('\n')
	}
	b.WriteString("-A " + chain + " -j DOCKER")
	return b.String()
}

func isolationFlushedChain(host [][]string, chain string) bool {
	for _, args := range host {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "-F" && args[i+1] == chain {
				return true
			}
		}
	}
	return false
}

func isolationFlushedRaw(host [][]string) bool {
	for _, args := range host {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "-F" && args[i+1] == IsolationChainRaw {
				return true
			}
		}
	}
	return false
}

func isolationInserted(host [][]string, chain, target string) bool {
	for _, args := range host {
		sawI, sawChain, sawTarget := false, false, false
		for i := 0; i < len(args); i++ {
			if args[i] == "-I" {
				sawI = true
			}
			if args[i] == chain {
				sawChain = true
			}
			if args[i] == "-j" && i+1 < len(args) && args[i+1] == target {
				sawTarget = true
			}
		}
		if sawI && sawChain && sawTarget {
			return true
		}
	}
	return false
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
	if got := none.IsolationStatus(); got.Enabled || got.Pending != 0 || got.RollbackPending != 0 || got.LegacyListener || got.Phase != "" || got.PendingDetail != nil {
		t.Fatalf("nil status %+v", got)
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

// TestIsolationRedroidIPMapsToTheBotOfItsOwn checks that the address of
// a phone is the address of the bot that drives it: the route stored for
// that bot is the route the phone uses. A phone of a desktop that is not a
// bot keeps the owner's key.
func TestIsolationRedroidIPMapsToTheBotOfItsOwn(t *testing.T) {
	owner := containerName("tenant", "alice")
	user := desktop.BotDesktopUser("alice", "bot1")
	ipUser := "10.9.8.7"
	text := "/maclaw-redroid-abc|tenant|" + user + " 172.19.0.8\n" +
		"/maclaw-redroid-empty|tenant|<no value> 172.19.0.9\n" +
		"/maclaw-redroid-blank|tenant| 172.19.0.10\n" +
		"/maclaw-redroid-ip|tenant|" + ipUser + " 172.19.0.20\n" +
		"/maclaw-desktop-abc 172.17.0.2\n" +
		"/maclaw-desktop-abc|tenant|alice 172.17.0.21\n" +
		"/maclaw-desktop-ip|tenant|" + ipUser + " 172.17.0.30\n" +
		"/maclaw-work-abc|| 172.17.0.8 172.18.0.9\n" +
		"/maclaw-work-abc|<no value>|<no value> 172.17.0.11\n"
	got := parseContainerIPs(text)
	if got["172.19.0.8"] != containerName("tenant", user) {
		t.Fatalf("redroid map = %q want %s (%v)", got["172.19.0.8"], containerName("tenant", user), got)
	}
	if _, ok := got[owner]; ok {
		t.Fatalf("the phone was mapped to the account: %v", got)
	}
	if _, ok := got["172.19.0.9"]; ok {
		t.Fatalf("empty user was mapped: %v", got)
	}
	if _, ok := got["172.19.0.10"]; ok {
		t.Fatalf("blank user was mapped: %v", got)
	}
	if got["172.19.0.20"] != containerName("tenant", ipUser) {
		t.Fatalf("ip-like user map = %q (%v)", got["172.19.0.20"], got)
	}
	if _, ok := got[ipUser]; ok {
		t.Fatalf("user token stored as an address: %v", got)
	}
	if got["172.17.0.2"] != "maclaw-desktop-abc" || got["172.17.0.21"] != "maclaw-desktop-abc" || got["172.17.0.30"] != "maclaw-desktop-ip" {
		t.Fatalf("desktop lines = %v", got)
	}
	if got["172.17.0.8"] != "maclaw-desktop-abc" || got["172.18.0.9"] != "maclaw-desktop-abc" || got["172.17.0.11"] != "maclaw-desktop-abc" {
		t.Fatalf("workspace lines = %v", got)
	}
}

func runDesktopSweep(t *testing.T, isolation bool, nets string) [][]string {
	t.Helper()
	return desktopSweep(t, isolation, nets, nil)
}

func desktopSweep(t *testing.T, isolation bool, nets string, modes *ProxyModeStore) [][]string {
	t.Helper()
	return desktopSweepRun(t, isolation, nets, modes, nil)
}

func desktopSweepRun(t *testing.T, isolation bool, nets string, modes *ProxyModeStore, runErr error) [][]string {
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
			case runErr != nil && args[0] == "run" && hasToken(args, "-d") && !hasToken(args, "--rm"):
				return "", runErr
			default:
				return "", nil
			}
		},
		RunHost: func(context.Context, ...string) (string, error) {
			return "12", nil
		},
		ProxyModes: modes,
	}
	if modes != nil && modes.resolver != nil {
		orig := modes.resolver
		modes.resolver = func(ctx context.Context) (map[string]string, error) {
			calls = append(calls, []string{"refresh-proxy-modes"})
			return orig(ctx)
		}
	}
	svc.sweepRunningDesktops(context.Background())
	return calls
}

func runWorkspaceSweep(t *testing.T, isolation bool, nets string) (bool, []string) {
	t.Helper()
	removed, created, _ := workspaceSweep(t, isolation, nets, nil)
	return removed, created
}

func workspaceSweep(t *testing.T, isolation bool, nets string, modes *ProxyModeStore) (bool, []string, []string) {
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
	var seq []string
	svc := &Service{
		UserIsolation: isolation,
		Run: func(_ context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			seq = append(seq, line)
			switch {
			case args[0] == "ps":
				return work + "\ttenant\talice\t" + image, nil
			case args[0] == "inspect" && strings.Contains(line, "maclaw.work.image"):
				// running|image|mounts|proxy|shm|networks. The shared
				// memory is left empty: this fake is about the network,
				// and an unknown size is not a reason to rebuild.
				return "true|" + image + "|" + mountText.String() + "|||" + nets, nil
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
		ProxyModes: modes,
	}
	if modes != nil && modes.resolver != nil {
		orig := modes.resolver
		modes.resolver = func(ctx context.Context) (map[string]string, error) {
			seq = append(seq, "refresh-proxy-modes")
			return orig(ctx)
		}
	}
	svc.sweepRunningWorkspaces(context.Background())
	return removed, created, seq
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
	psText         string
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
		UserIsolation:   true,
		DesktopProxyURL: "http://172.17.0.1:18083",
		isolationARP:    "ebtables",
		PublishBind:     "127.0.0.1",
		Run:             script.docker,
		RunHost:         script.host,
	}
	script.svc.setIsolationGateways("172.18.0.1", "172.19.0.1")
	return script
}

func (r *redroidScript) docker(_ context.Context, args ...string) (string, error) {
	line := strings.Join(args, " ")
	r.calls = append(r.calls, "docker "+line)
	switch {
	case args[0] == "ps":
		return r.psText, nil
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

func argvIndex(calls [][]string, first string) int {
	return argvIndexAfter(calls, first, -1)
}

func argvIndexAfter(calls [][]string, first string, after int) int {
	for i := after + 1; i < len(calls); i++ {
		if len(calls[i]) > 0 && calls[i][0] == first {
			return i
		}
	}
	return -1
}

func argvIndexMatch(calls [][]string, match func([]string) bool) int {
	for i, args := range calls {
		if match(args) {
			return i
		}
	}
	return -1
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

func captureDesktopLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })
	return &buf
}

func TestIsolationFlagOffLogsOnce(t *testing.T) {
	buf := captureDesktopLog(t)
	missing := func(context.Context, ...string) (string, error) {
		return "", errors.New("executable file not found")
	}
	refuseHost := func(context.Context, ...string) (string, error) {
		t.Fatal("rollback touched iptables while docker was missing")
		return "", nil
	}
	svc := &Service{Run: missing, RunHost: refuseHost}
	svc.SweepIsolationRollback(context.Background())
	on := &Service{UserIsolation: true, Run: missing, RunHost: refuseHost}
	on.SweepIsolationRollback(context.Background())
	if strings.Count(buf.String(), "[desktopd] user isolation off") != 1 {
		t.Fatalf("off log: %s", buf.String())
	}
}

func TestIsolationBridgeLog(t *testing.T) {
	buf := captureDesktopLog(t)
	svc := &Service{
		Run: func(_ context.Context, args ...string) (string, error) {
			if len(args) >= 2 && args[0] == "network" && args[1] == "inspect" {
				return "br-maclaw|false|true|false|" + IsolationGatewayDesktops + "|abc123|" + IsolationSubnetDesktops, nil
			}
			return "", nil
		},
	}
	gw, drift, err := svc.ensureIsolationBridge(context.Background(), IsolationBridgeDesktops, IsolationDevDesktops)
	if err != nil || drift || gw != IsolationGatewayDesktops {
		t.Fatalf("gw=%s drift=%v err=%v", gw, drift, err)
	}
	want := "[desktopd] isolation bridge name=maclaw-desktops id=abc123 gateway=" + IsolationGatewayDesktops + " subnet=" + IsolationSubnetDesktops + " icc=false ipv6=false"
	if !strings.Contains(buf.String(), want) {
		t.Fatalf("bridge log: %s", buf.String())
	}
}

func TestIsolationReconcileLogsPendingUntilClear(t *testing.T) {
	buf := captureDesktopLog(t)
	gwL, gwR := "172.18.0.1", "172.19.0.1"
	jumps := "-j DOCKER-USER\n-j " + IsolationChainIP6 + "\n-j " + IsolationChainInput + "\n-j " + IsolationChainFilter + "\n-j " + IsolationChainRaw + "\n"
	svc := &Service{
		UserIsolation: true,
		Run: func(context.Context, ...string) (string, error) {
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			for _, tok := range args {
				if tok == "-S" {
					return jumps, nil
				}
			}
			return "", nil
		},
	}
	svc.setIsolationGateways(gwL, gwR)
	svc.noteIsolationPending("phone-1", true)
	svc.reconcileIsolation(context.Background())
	st := svc.IsolationStatus()
	line := "[desktopd] isolation pending=1 rollback_pending=0 legacy_listener=false"
	text := buf.String()
	if st.Pending != 1 || st.RollbackPending != 0 || st.LegacyListener || !strings.Contains(text, line) {
		t.Fatalf("status %+v log %s", st, text)
	}
	if strings.Count(text, "isolation pending=") != 1 {
		t.Fatalf("pending lines: %s", text)
	}
	if strings.Contains(text, "ESTABLISHED") || strings.Contains(text, "-A "+IsolationChainInput) {
		t.Fatalf("rule table leaked into the log: %s", text)
	}
	svc.noteIsolationPending("phone-1", false)
	buf.Reset()
	svc.reconcileIsolation(context.Background())
	if strings.Contains(buf.String(), "isolation pending=") {
		t.Fatalf("quiet pass logged pending: %s", buf.String())
	}
	if svc.IsolationStatus().Pending != 0 {
		t.Fatalf("pending left %+v", svc.IsolationStatus())
	}
}

func TestIsolationVethSignatureLogsOnce(t *testing.T) {
	restoreHostNICs(t)
	readHostNICs = func() ([]HostNIC, error) {
		return []HostNIC{{Name: "vethred", IfIndex: 30, IfLink: 12, Master: IsolationDevRedroid}}, nil
	}
	buf := captureDesktopLog(t)
	svc := &Service{
		isolationARP: "ebtables",
		Run: func(_ context.Context, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "inspect" {
				return "99|172.19.0.2|02:42:ac:13:00:02", nil
			}
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "nsenter" {
				return "12", nil
			}
			return "", nil
		},
	}
	if err := svc.lockRedroidVeth(context.Background(), "phone-1"); err != nil {
		t.Fatal(err)
	}
	if err := svc.lockRedroidVeth(context.Background(), "phone-1"); err != nil {
		t.Fatal(err)
	}
	want := "[desktopd] isolation veth container=phone-1 veth=vethred ip=172.19.0.2 mac=02:42:ac:13:00:02"
	if strings.Count(buf.String(), want) != 1 {
		t.Fatalf("veth log: %s", buf.String())
	}
}

func TestIsolationSweepLogsStart(t *testing.T) {
	buf := captureDesktopLog(t)
	svc := &Service{
		UserIsolation: true,
		Run: func(context.Context, ...string) (string, error) {
			return "", nil
		},
	}
	svc.sweepIsolation(context.Background())
	text := buf.String()
	if strings.Count(text, "[desktopd] isolation sweep start") != 1 {
		t.Fatalf("sweep start: %s", text)
	}
	if strings.Contains(text, "isolation sweep user") {
		t.Fatalf("empty ps logged a user: %s", text)
	}
}

func TestIsolationRecreateLogsNetworkReason(t *testing.T) {
	buf := captureDesktopLog(t)
	runDesktopSweep(t, true, "bridge")
	_, _ = runWorkspaceSweep(t, true, "bridge")
	text := buf.String()
	if strings.Count(text, "not on maclaw-desktops") < 2 {
		t.Fatalf("recreate reasons: %s", text)
	}
	if !strings.Contains(text, "private volumes are kept") || !strings.Contains(text, "recreating workspace") {
		t.Fatalf("recreate sentences: %s", text)
	}
	if strings.Count(text, "[desktopd] isolation sweep user alice done") < 2 {
		t.Fatalf("sweep users: %s", text)
	}
}

func TestIsolationEnableLogsBackendAndRuleCount(t *testing.T) {
	buf := captureDesktopLog(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inspect := func(name string) string {
		if name == IsolationBridgeDesktops {
			return "br-maclaw|false|true|false|" + IsolationGatewayDesktops + "|idL|" + IsolationSubnetDesktops
		}
		return "br-redroid|false|true|false|" + IsolationGatewayRedroid + "|idR|" + IsolationSubnetRedroid
	}
	svc := &Service{
		UserIsolation: true,
		Run: func(_ context.Context, args ...string) (string, error) {
			if len(args) >= 2 && args[0] == "network" && args[1] == "inspect" {
				return inspect(args[len(args)-1]), nil
			}
			return "", nil
		},
		RunHost: func(context.Context, ...string) (string, error) {
			return "", nil
		},
	}
	if err := svc.EnableUserIsolation(ctx, IsolationProxyStart{}); err != nil {
		t.Fatal(err)
	}
	svc.WaitIsolationSweep()
	cancel()
	time.Sleep(100 * time.Millisecond)
	wantCount := isolationDesiredRuleCount(IsolationDesiredObservation("iptables", IsolationGatewayDesktops, IsolationGatewayRedroid, ""))
	text := buf.String()
	for _, want := range []string{
		"[desktopd] isolation bridge name=maclaw-desktops id=idL gateway=" + IsolationGatewayDesktops + " subnet=" + IsolationSubnetDesktops + " icc=false ipv6=false",
		"[desktopd] isolation bridge name=maclaw-redroid id=idR gateway=" + IsolationGatewayRedroid + " subnet=" + IsolationSubnetRedroid + " icc=false ipv6=false",
		"[desktopd] isolation backend iptables DOCKER-USER visible",
		"[desktopd] isolation rules installed count=" + strconv.Itoa(wantCount),
		"[desktopd] isolation sweep start",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %s in %s", want, text)
		}
	}
	if strings.Contains(text, "ESTABLISHED") {
		t.Fatalf("rule table leaked: %s", text)
	}
}

func TestIsolationRuleInstallLogsExit(t *testing.T) {
	buf := captureDesktopLog(t)
	svc := &Service{
		UserIsolation: true,
		Run: func(_ context.Context, args ...string) (string, error) {
			if len(args) >= 2 && args[0] == "network" && args[1] == "inspect" {
				if args[len(args)-1] == IsolationBridgeDesktops {
					return "br-maclaw|false|true|false|" + IsolationGatewayDesktops + "|idL|" + IsolationSubnetDesktops, nil
				}
				return "br-redroid|false|true|false|" + IsolationGatewayRedroid + "|idR|" + IsolationSubnetRedroid, nil
			}
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			if hasToken(args, "-F") {
				return "", errors.New("iptables: exit status 2")
			}
			return "", nil
		},
	}
	err := svc.EnableUserIsolation(context.Background(), IsolationProxyStart{})
	if err == nil || !strings.Contains(err.Error(), "user isolation refused") || !strings.Contains(err.Error(), "rule install") {
		t.Fatalf("err=%v", err)
	}
	text := buf.String()
	if !strings.Contains(text, "[desktopd] isolation rules install failed exit=2") {
		t.Fatalf("exit log: %s", text)
	}
	if strings.Contains(text, "isolation rules installed count=") || strings.Contains(text, "ESTABLISHED") {
		t.Fatalf("failed install logged success or the table: %s", text)
	}
}

const isolationRollbackEbtables = "" +
	"-P PREROUTING ACCEPT\n" +
	"-A PREROUTING -i docker0 -j ACCEPT\n" +
	"-A PREROUTING -i veth0 ! --arp-ip-src 172.19.0.2 -j DROP\n" +
	"-A PREROUTING -i veth0 ! --arp-mac-src 02:42:ac:13:00:02 -j DROP\n"

const isolationRollbackNft = "" +
	"table bridge maclaw {\n" +
	"\tchain prerouting {\n" +
	"\t\tiifname \"veth0\" arp saddr ip != 172.19.0.2 drop # handle 5\n" +
	"\t\tiifname \"veth0\" arp saddr ether != 02:42:ac:13:00:02 drop # handle 6\n" +
	"\t\tiifname \"docker0\" accept # handle 7\n" +
	"\t}\n" +
	"}\n"

func TestIsolationRollbackKeepsDockerIP6Forward(t *testing.T) {
	buf, host := runIsolationRollback(t, "-N DOCKER-USER\n-A DOCKER-USER -j "+IsolationChainIP6+"\n-A DOCKER-USER -j RETURN\n", false)
	if hostArgv(host, "ip6tables", "-D", "FORWARD", "-j", "DOCKER-USER") {
		t.Fatalf("FORWARD jump deleted: %v", host)
	}
	assertIsolationRollbackCommon(t, host, buf, false, 4)
}

func TestIsolationRollbackDropsOwnIP6Forward(t *testing.T) {
	buf, host := runIsolationRollback(t, "-P DOCKER-USER ACCEPT\n-A DOCKER-USER -j "+IsolationChainIP6+"\n", false)
	if !hostArgv(host, "ip6tables", "-D", "FORWARD", "-j", "DOCKER-USER") {
		t.Fatalf("FORWARD jump kept: %v", host)
	}
	assertIsolationRollbackCommon(t, host, buf, true, 4)
}

func TestIsolationRollbackListFailureKeepsForwardAndARP(t *testing.T) {
	buf, host := runIsolationRollback(t, "", true)
	if hostArgv(host, "ip6tables", "-D", "FORWARD", "-j", "DOCKER-USER") {
		t.Fatalf("list failure deleted FORWARD: %v", host)
	}
	for _, args := range host {
		if len(args) > 0 && args[0] == "ebtables" && hasToken(args, "-D") {
			t.Fatalf("ebtables list failure still deleted: %v", args)
		}
		if len(args) > 0 && args[0] == "nft" && hasToken(args, "delete") {
			t.Fatalf("nft list failure still deleted: %v", args)
		}
	}
	if !hostArgv(host, "iptables", "-t", "raw", "-F", IsolationChainRaw) {
		t.Fatal("list failure skipped the source-pin flush")
	}
	text := buf.String()
	if !strings.Contains(text, "[desktopd] isolation rollback rules forward_jump_removed=false arp_deleted=0") {
		t.Fatalf("rollback log: %s", text)
	}
	if strings.Contains(text, "--arp-ip-src") || strings.Contains(text, "handle 5") || strings.Contains(text, "DOCKER-USER -j RETURN") {
		t.Fatalf("rollback log dumped a table: %s", text)
	}
}

func runIsolationRollback(t *testing.T, ip6Dump string, listFail bool) (*bytes.Buffer, [][]string) {
	t.Helper()
	buf := captureDesktopLog(t)
	var host [][]string
	svc := &Service{
		Run: func(_ context.Context, args ...string) (string, error) {
			if len(args) == 0 {
				return "", nil
			}
			switch args[0] {
			case "network", "ps":
				return "", nil
			default:
				t.Fatalf("rollback sweep ran %v", args)
				return "", nil
			}
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			host = append(host, append([]string(nil), args...))
			line := strings.Join(args, " ")
			if listFail {
				switch line {
				case "ip6tables -S DOCKER-USER",
					"ebtables -t nat -L PREROUTING --Lx",
					"nft -a list chain bridge maclaw prerouting":
					return "", errors.New("executable file not found")
				}
				return "", nil
			}
			switch line {
			case "ip6tables -S DOCKER-USER":
				return ip6Dump, nil
			case "ebtables -t nat -L PREROUTING --Lx":
				return isolationRollbackEbtables, nil
			case "nft -a list chain bridge maclaw prerouting":
				return isolationRollbackNft, nil
			default:
				return "", nil
			}
		},
	}
	svc.SweepIsolationRollback(context.Background())
	if !hostArgv(host, "ip6tables", "-S", "DOCKER-USER") {
		t.Fatal("rollback did not list ip6tables DOCKER-USER")
	}
	listAt := hostArgvIndex(host, "ip6tables", "-S", "DOCKER-USER")
	deleteAt := hostArgvIndex(host, "ip6tables", "-D", "DOCKER-USER", "-j", IsolationChainIP6)
	if listAt < 0 || deleteAt < 0 || listAt > deleteAt {
		t.Fatalf("list did not precede delete: list=%d delete=%d %v", listAt, deleteAt, host)
	}
	return buf, host
}

func assertIsolationRollbackCommon(t *testing.T, host [][]string, buf *bytes.Buffer, dropForward bool, arpDeleted int) {
	t.Helper()
	if !hostArgv(host, "ip6tables", "-D", "DOCKER-USER", "-j", IsolationChainIP6) {
		t.Fatal("MACLAW-ISOLATION6 jump was not deleted")
	}
	if !hostArgv(host, "iptables", "-t", "raw", "-F", IsolationChainRaw) || !hostArgv(host, "iptables", "-t", "raw", "-X", IsolationChainRaw) {
		t.Fatalf("source pin chain was not removed: %v", host)
	}
	if flushedDockerUser(host) {
		t.Fatalf("DOCKER-USER was flushed: %v", host)
	}
	if !hostArgv(host, "ebtables", "-t", "nat", "-D", "PREROUTING", "-i", "veth0", "!", "--arp-ip-src", "172.19.0.2", "-j", "DROP") {
		t.Fatal("arp ip rule was not deleted")
	}
	if !hostArgv(host, "ebtables", "-t", "nat", "-D", "PREROUTING", "-i", "veth0", "!", "--arp-mac-src", "02:42:ac:13:00:02", "-j", "DROP") {
		t.Fatal("arp mac rule was not deleted")
	}
	if hostArgv(host, "ebtables", "-t", "nat", "-D", "PREROUTING", "-i", "docker0", "-j", "ACCEPT") {
		t.Fatal("unrelated ebtables rule was deleted")
	}
	if !hostArgv(host, "nft", "delete", "rule", "bridge", "maclaw", "prerouting", "handle", "5") ||
		!hostArgv(host, "nft", "delete", "rule", "bridge", "maclaw", "prerouting", "handle", "6") {
		t.Fatal("nft arp handles were not deleted")
	}
	if hostArgv(host, "nft", "delete", "rule", "bridge", "maclaw", "prerouting", "handle", "7") {
		t.Fatal("unrelated nft handle was deleted")
	}
	ebtList := hostArgvIndex(host, "ebtables", "-t", "nat", "-L", "PREROUTING", "--Lx")
	ebtDel := hostArgvIndex(host, "ebtables", "-t", "nat", "-D", "PREROUTING", "-i", "veth0", "!", "--arp-ip-src", "172.19.0.2", "-j", "DROP")
	if ebtList < 0 || ebtDel < 0 || ebtList > ebtDel {
		t.Fatalf("ebtables list did not precede delete: %v", host)
	}
	text := buf.String()
	want := "[desktopd] isolation rollback rules forward_jump_removed=" + strconv.FormatBool(dropForward) + " arp_deleted=" + strconv.Itoa(arpDeleted)
	if !strings.Contains(text, want) {
		t.Fatalf("rollback log: %s", text)
	}
	if strings.Contains(text, "--arp-ip-src") || strings.Contains(text, "handle 5") || strings.Contains(text, "DOCKER-USER -j RETURN") {
		t.Fatalf("rollback log dumped a table: %s", text)
	}
}

func hostArgv(calls [][]string, want ...string) bool {
	return hostArgvIndex(calls, want...) >= 0
}

func hostArgvIndex(calls [][]string, want ...string) int {
	for n, args := range calls {
		if len(args) != len(want) {
			continue
		}
		match := true
		for i := range want {
			if args[i] != want[i] {
				match = false
				break
			}
		}
		if match {
			return n
		}
	}
	return -1
}
