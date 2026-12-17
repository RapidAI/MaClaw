package desktopd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsolationNftBridgeBackendCreatesOwnChain(t *testing.T) {
	chainReady := false
	var calls [][]string
	svc := &Service{RunHost: func(_ context.Context, args ...string) (string, error) {
		calls = append(calls, append([]string(nil), args...))
		line := strings.Join(args, " ")
		switch {
		case strings.HasPrefix(line, "ebtables "):
			return "", errors.New("kernel does not support nat")
		case line == "nft list ruleset":
			return "", nil
		case line == "nft list chain bridge maclaw prerouting":
			if chainReady {
				return "", nil
			}
			return "", errors.New("No such file or directory")
		case line == "nft add table bridge maclaw":
			return "", nil
		case strings.HasPrefix(line, "nft add chain bridge maclaw prerouting "):
			chainReady = true
			return "", nil
		default:
			return "", errors.New("unexpected host command: " + line)
		}
	}}
	backend, missing := svc.prepareARPBackend(context.Background())
	if backend != "nft" || missing {
		t.Fatalf("backend=%q missing=%v calls=%v", backend, missing, calls)
	}
	if !hostArgv(calls, "nft", "add", "table", "bridge", "maclaw") {
		t.Fatalf("nft table was not created: %v", calls)
	}
	tableAt, chainAt := -1, -1
	for i, c := range calls {
		if len(c) >= 7 && c[0] == "nft" && c[1] == "add" && c[2] == "chain" && c[3] == "bridge" && c[4] == "maclaw" && c[5] == "prerouting" {
			chainAt = i
		}
		if len(c) >= 5 && c[0] == "nft" && c[1] == "add" && c[2] == "table" && c[3] == "bridge" && c[4] == "maclaw" {
			tableAt = i
		}
	}
	if chainAt < 0 || tableAt < 0 || tableAt > chainAt {
		t.Fatalf("nft table/chain create order: table=%d chain=%d calls=%v", tableAt, chainAt, calls)
	}
	before := len(calls)
	if b, m := svc.prepareARPBackend(context.Background()); b != "nft" || m {
		t.Fatalf("second backend=%q missing=%v", b, m)
	}
	for _, c := range calls[before:] {
		if len(c) >= 2 && c[0] == "nft" && c[1] == "add" {
			t.Fatalf("existing nft chain re-added: %v", c)
		}
	}
}

func TestIsolationNftBridgeBackendFallsBackWhenCreateFails(t *testing.T) {
	svc := &Service{
		isolationIPTables: "iptables-nft",
		RunHost: func(_ context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			switch {
			case line == "nft list ruleset":
				return "", nil
			case line == "nft list chain bridge maclaw prerouting":
				return "", errors.New("no chain")
			case strings.HasPrefix(line, "nft add "):
				return "", errors.New("Operation not permitted")
			case strings.HasPrefix(line, "ebtables -t nat "):
				return "", nil
			default:
				return "", errors.New("unexpected host command: " + line)
			}
		},
	}
	backend, missing := svc.prepareARPBackend(context.Background())
	if backend != "ebtables" || missing {
		t.Fatalf("fallback backend=%q missing=%v", backend, missing)
	}
}

func TestIsolationReconcileRecreatesDeletedNftChain(t *testing.T) {
	gwL, gwR := "172.18.0.1", "172.19.0.1"
	chainReady := false
	var calls [][]string
	svc := &Service{
		UserIsolation:     true,
		isolationARP:      "nft",
		isolationIPTables: "iptables",
		Run: func(context.Context, ...string) (string, error) {
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			calls = append(calls, append([]string(nil), args...))
			line := strings.Join(args, " ")
			switch {
			case line == "nft list chain bridge maclaw prerouting":
				if chainReady {
					return "", nil
				}
				return "", errors.New("no chain")
			case line == "nft add table bridge maclaw":
				return "", nil
			case strings.HasPrefix(line, "nft add chain bridge maclaw prerouting "):
				chainReady = true
				return "", nil
			}
			bin, _, chain, listing := isolationHostChain(args)
			if listing {
				chunk := IsolationDesiredChunk(bin, "", chain, gwL, gwR, "")
				return iptablesDump(chain, chunk, true), nil
			}
			return "", nil
		},
	}
	svc.setIsolationGateways(gwL, gwR)
	svc.reconcileIsolation(context.Background())
	if !chainReady {
		t.Fatalf("reconcile did not recreate the nft bridge chain: %v", calls)
	}
	if !hostArgv(calls, "nft", "add", "table", "bridge", "maclaw") {
		t.Fatalf("nft table not recreated: %v", calls)
	}
}

func TestIsolationBootPersistenceWrittenAndRepaired(t *testing.T) {
	dir := t.TempDir()
	svc := &Service{isolationEtcDir: dir}
	if err := svc.ensureIsolationBootPersistence(); err != nil {
		t.Fatal(err)
	}
	modulesPath := filepath.Join(dir, "modules-load.d", "maclaw-isolation.conf")
	sysctlPath := filepath.Join(dir, "sysctl.d", "99-maclaw-isolation.conf")
	modules, err := os.ReadFile(modulesPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(modules), isolationManagedFileHeader) {
		t.Fatalf("modules file missing managed header: %q", modules)
	}
	for _, mod := range IsolationRequiredModules {
		if !strings.Contains(string(modules), "\n"+mod+"\n") {
			t.Fatalf("modules file missing %s: %q", mod, modules)
		}
	}
	sysctl, err := os.ReadFile(sysctlPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sysctl), isolationBridgeSysctlKey+" = 1") {
		t.Fatalf("sysctl file content: %q", sysctl)
	}
	if err := os.WriteFile(modulesPath, []byte("tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.ensureIsolationBootPersistence(); err != nil {
		t.Fatal(err)
	}
	modules, err = os.ReadFile(modulesPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(modules) != isolationModulesLoadContent() {
		t.Fatalf("boot file was not restored: %q", modules)
	}
}

func TestIsolationKernelBaselineReassertsLostState(t *testing.T) {
	dir := t.TempDir()
	var calls [][]string
	svc := &Service{
		isolationEtcDir:       dir,
		isolationModuleLoaded: func(mod string) bool { return mod != "ebtable_nat" },
		isolationSysctlRead: func(key string) (string, bool) {
			if key == isolationBridgeSysctlKey {
				return "0", true
			}
			return "1", true
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			calls = append(calls, append([]string(nil), args...))
			return "", nil
		},
	}
	if err := svc.ensureIsolationKernelBaseline(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !hostArgv(calls, "modprobe", "ebtable_nat") {
		t.Fatalf("missing module was not reloaded: %v", calls)
	}
	for _, c := range calls {
		if len(c) >= 2 && c[0] == "modprobe" && c[1] != "ebtable_nat" {
			t.Fatalf("loaded a module that is already present: %v", c)
		}
		if len(c) >= 4 && c[0] == "sysctl" && c[2] != isolationBridgeSysctlKey+"=1" {
			t.Fatalf("rewrote an unchanged sysctl: %v", c)
		}
	}
	if !hostArgv(calls, "sysctl", "-w", isolationBridgeSysctlKey+"=1") {
		t.Fatalf("bridge sysctl was not restored: %v", calls)
	}
	if _, err := os.Stat(filepath.Join(dir, "modules-load.d", "maclaw-isolation.conf")); err != nil {
		t.Fatalf("boot persistence not installed: %v", err)
	}

	calls = nil
	healthy := &Service{
		isolationEtcDir:       dir,
		isolationModuleLoaded: func(string) bool { return true },
		isolationSysctlRead:   func(string) (string, bool) { return "1", true },
		RunHost: func(_ context.Context, args ...string) (string, error) {
			calls = append(calls, append([]string(nil), args...))
			return "", nil
		},
	}
	if err := healthy.ensureIsolationKernelBaseline(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 0 {
		t.Fatalf("healthy host still ran host commands: %v", calls)
	}
}

func TestIsolationBridgeDriftIsRecreatedAutomatically(t *testing.T) {
	var calls [][]string
	inspects := 0
	svc := &Service{Run: func(_ context.Context, args ...string) (string, error) {
		calls = append(calls, append([]string(nil), args...))
		if len(args) >= 2 && args[0] == "network" && args[1] == "inspect" {
			if len(args) >= 4 && strings.Contains(args[3], ".Containers") {
				return "/maclaw-desktop-abc\n", nil
			}
			inspects++
			if inspects == 1 {
				return "br-maclaw|true|true|false|172.18.0.1|old|172.18.0.0/16", nil
			}
			return "br-maclaw|false|true|false|" + IsolationGatewayDesktops + "|new|" + IsolationSubnetDesktops, nil
		}
		if len(args) >= 2 && args[0] == "network" && (args[1] == "disconnect" || args[1] == "rm" || args[1] == "create") {
			return "", nil
		}
		return "", errors.New("unexpected docker call: " + strings.Join(args, " "))
	}}
	gw, drift, created, err := svc.ensureIsolationBridgeTracked(context.Background(), IsolationBridgeDesktops, IsolationDevDesktops)
	if err != nil || drift || !created || gw != IsolationGatewayDesktops {
		t.Fatalf("gw=%q drift=%v created=%v err=%v calls=%v", gw, drift, created, err, calls)
	}
	if !dockerArgv(calls, "network", "disconnect", "-f", "maclaw-desktop-abc", IsolationBridgeDesktops) {
		t.Fatalf("container was not detached before bridge removal: %v", calls)
	}
	if !dockerArgv(calls, "network", "rm", IsolationBridgeDesktops) {
		t.Fatalf("drifted bridge was not removed: %v", calls)
	}
	discAt, rmAt, createAt := -1, -1, -1
	for i, c := range calls {
		if len(c) >= 3 && c[0] == "network" && c[1] == "disconnect" {
			discAt = i
		}
		if len(c) >= 2 && c[0] == "network" && c[1] == "rm" {
			rmAt = i
		}
		if len(c) >= 3 && c[0] == "network" && c[1] == "create" && c[len(c)-1] == IsolationBridgeDesktops {
			createAt = i
		}
	}
	if discAt < 0 || rmAt < 0 || createAt < 0 || discAt > rmAt || rmAt > createAt {
		t.Fatalf("bridge recreate order disconnect=%d rm=%d create=%d calls=%v", discAt, rmAt, createAt, calls)
	}
}

func TestIsolationBridgeDriftReconnectsWhenRemoveFails(t *testing.T) {
	var calls [][]string
	svc := &Service{Run: func(_ context.Context, args ...string) (string, error) {
		calls = append(calls, append([]string(nil), args...))
		if len(args) >= 2 && args[0] == "network" && args[1] == "inspect" {
			if len(args) >= 4 && strings.Contains(args[3], ".Containers") {
				return "/maclaw-desktop-abc\n", nil
			}
			return "br-maclaw|true|true|false|172.18.0.1|old|172.18.0.0/16", nil
		}
		switch {
		case len(args) >= 2 && args[0] == "network" && args[1] == "rm":
			return "", errors.New("network has active endpoints")
		default:
			return "", nil
		}
	}}
	gw, drift, created, err := svc.ensureIsolationBridgeTracked(context.Background(), IsolationBridgeDesktops, IsolationDevDesktops)
	if err == nil || !drift || created || gw != "172.18.0.1" {
		t.Fatalf("gw=%q drift=%v created=%v err=%v calls=%v", gw, drift, created, err, calls)
	}
	if !dockerArgv(calls, "network", "connect", IsolationBridgeDesktops, "maclaw-desktop-abc") {
		t.Fatalf("detached container was not reconnected after rm failed: %v", calls)
	}
	for _, c := range calls {
		if len(c) >= 2 && c[0] == "network" && c[1] == "create" {
			t.Fatalf("bridge was recreated after rm failed: %v", calls)
		}
	}
}

func TestIsolationReconcileKernelBaselineRequiresHostManage(t *testing.T) {
	dir := t.TempDir()
	var host [][]string
	newSvc := func(manage bool) *Service {
		return &Service{
			UserIsolation:            true,
			IsolationManageHostFiles: manage,
			isolationEtcDir:          dir,
			isolationModuleLoaded:    func(mod string) bool { return mod != "ebtable_nat" },
			isolationSysctlRead: func(key string) (string, bool) {
				if key == isolationBridgeSysctlKey {
					return "0", true
				}
				return "1", true
			},
			Run: func(context.Context, ...string) (string, error) { return "", nil },
			RunHost: func(_ context.Context, args ...string) (string, error) {
				host = append(host, append([]string(nil), args...))
				return "", nil
			},
		}
	}

	svc := newSvc(false)
	svc.reconcileIsolation(context.Background())
	if hostArgv(host, "modprobe", "ebtable_nat") || hostArgv(host, "sysctl", "-w", isolationBridgeSysctlKey+"=1") {
		t.Fatalf("unmanaged service ran kernel baseline: %v", host)
	}
	if _, err := os.Stat(filepath.Join(dir, "modules-load.d", "maclaw-isolation.conf")); err == nil {
		t.Fatal("unmanaged service wrote host persistence files")
	}

	host = nil
	svc = newSvc(true)
	svc.reconcileIsolation(context.Background())
	if !hostArgv(host, "modprobe", "ebtable_nat") {
		t.Fatalf("managed reconcile did not reload the missing module: %v", host)
	}
	if !hostArgv(host, "sysctl", "-w", isolationBridgeSysctlKey+"=1") {
		t.Fatalf("managed reconcile did not restore the drifted sysctl: %v", host)
	}
	if _, err := os.Stat(filepath.Join(dir, "modules-load.d", "maclaw-isolation.conf")); err != nil {
		t.Fatalf("managed reconcile did not write boot persistence: %v", err)
	}
}

func TestIsolationMaintenanceErrorsLogOnlyOnChange(t *testing.T) {
	buf := captureDesktopLog(t)
	svc := &Service{}
	svc.noteIsolationKernelBaselineError(errors.New("isolation kernel baseline: first"))
	svc.noteIsolationKernelBaselineError(errors.New("isolation kernel baseline: first"))
	svc.noteIsolationKernelBaselineError(errors.New("isolation kernel baseline: second"))
	svc.noteIsolationKernelBaselineError(nil)
	svc.noteIsolationKernelBaselineError(nil)
	svc.noteIsolationNftChainError(errors.New("isolation nft bridge chain: broken"))
	svc.noteIsolationNftChainError(errors.New("isolation nft bridge chain: broken"))
	svc.noteIsolationNftChainError(nil)
	text := buf.String()
	if strings.Count(text, "isolation kernel baseline: first") != 1 || strings.Count(text, "isolation kernel baseline: second") != 1 {
		t.Fatalf("kernel baseline logs: %s", text)
	}
	if strings.Count(text, "isolation kernel baseline restored") != 1 {
		t.Fatalf("kernel baseline restore logs: %s", text)
	}
	if strings.Count(text, "isolation nft bridge chain: broken") != 1 {
		t.Fatalf("nft chain failure logs: %s", text)
	}
	if strings.Count(text, "isolation nft bridge chain restored") != 1 {
		t.Fatalf("nft chain restore logs: %s", text)
	}
}

func dockerArgv(calls [][]string, want ...string) bool {
	for _, c := range calls {
		if len(c) != len(want) {
			continue
		}
		match := true
		for i := range want {
			if c[i] != want[i] {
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

func TestRedroidUsernsHostAutoDetectedFromDaemonJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "daemon.json")
	if err := os.WriteFile(path, []byte(`{"userns-remap":"dockremap","data-root":"/data/docker"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := &Service{daemonJSONPath: path}
	if !svc.redroidUsesHostUserns() {
		t.Fatal("daemon.json userns-remap was not detected")
	}
	if err := os.WriteFile(path, []byte(`{"userns-remap":""}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if svc.redroidUsesHostUserns() {
		t.Fatal("empty userns-remap was treated as active")
	}
	if err := os.WriteFile(path, []byte(`{"data-root":"/data/docker"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if svc.redroidUsesHostUserns() {
		t.Fatal("daemon without userns-remap was treated as active")
	}
	forced := &Service{RedroidUsernsHost: true, daemonJSONPath: filepath.Join(dir, "missing.json")}
	if !forced.redroidUsesHostUserns() {
		t.Fatal("phase-3 migration switch was ignored")
	}
}
