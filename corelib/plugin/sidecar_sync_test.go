package plugin

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestSyncInstalledLoadsUserAndOnlyTheCurrentProject(t *testing.T) {
	trust := &TrustStore{trusted: map[string]bool{}, filePath: filepath.Join(t.TempDir(), "trusted.json")}
	user := t.TempDir()
	projA := t.TempDir()
	projB := t.TempDir()
	decoy := t.TempDir()
	placeReadyModule(t, user, "hello", string(ScopeUser), trust, true, true)
	placeReadyModule(t, user, "alpha", string(ScopeUser), trust, true, true)
	placeReadyModule(t, user, "off", string(ScopeUser), trust, false, true)
	placeReadyModule(t, user, "stranger", string(ScopeUser), trust, true, false)
	placeReadyModule(t, projA, "alpha", string(ScopeProject), trust, true, true)
	placeReadyModule(t, projB, "beta", string(ScopeProject), trust, true, true)
	placeReadyModule(t, decoy, "decoy", string(ScopeProject), trust, true, true)

	peer := newScriptedSidecar(t)
	sup := NewGoModuleSupervisor(trust)
	sup.spawn = peer.spawn
	t.Cleanup(sup.StopAll)
	sup.SyncInstalled(context.Background(), user, projA)
	if peer.spawns != 2 || !sup.Running("hello") || !sup.Running("alpha") {
		t.Fatalf("spawns=%d hello=%v alpha=%v", peer.spawns, sup.Running("hello"), sup.Running("alpha"))
	}
	if sup.Running("off") || sup.Running("stranger") || sup.Running("beta") || sup.Running("decoy") {
		t.Fatal("disabled, untrusted, other project, or decoy plugin started")
	}
	if root, scope := liveRootScope(sup, "alpha"); root != filepath.Join(projA, "alpha") || scope != string(ScopeProject) {
		t.Fatalf("project alpha root=%s scope=%s", root, scope)
	}

	sup.SyncInstalled(context.Background(), user, projA)
	if peer.spawns != 2 {
		t.Fatalf("same project restarted, spawns=%d", peer.spawns)
	}

	sup.SyncInstalled(context.Background(), user, projB)
	if peer.spawns != 4 || !sup.Running("hello") || !sup.Running("beta") || !sup.Running("alpha") {
		t.Fatalf("after switch spawns=%d hello=%v beta=%v alpha=%v", peer.spawns, sup.Running("hello"), sup.Running("beta"), sup.Running("alpha"))
	}
	if root, scope := liveRootScope(sup, "hello"); root != filepath.Join(user, "hello") || scope != string(ScopeUser) {
		t.Fatalf("user hello was replaced: root=%s scope=%s", root, scope)
	}
	if root, scope := liveRootScope(sup, "alpha"); root != filepath.Join(user, "alpha") || scope != string(ScopeUser) {
		t.Fatalf("shadowed user alpha did not return: root=%s scope=%s", root, scope)
	}
	if root, scope := liveRootScope(sup, "beta"); root != filepath.Join(projB, "beta") || scope != string(ScopeProject) {
		t.Fatalf("beta root=%s scope=%s", root, scope)
	}

	sup.SyncInstalled(context.Background(), user, "")
	if peer.spawns != 4 || sup.Running("beta") || !sup.Running("hello") || !sup.Running("alpha") {
		t.Fatalf("clearing the project stopped a user plugin or left beta: spawns=%d beta=%v", peer.spawns, sup.Running("beta"))
	}
}

func TestSyncInstalledDropsProjectPreviewOnSwitch(t *testing.T) {
	trust := &TrustStore{trusted: map[string]bool{}, filePath: filepath.Join(t.TempDir(), "trusted.json")}
	user := t.TempDir()
	projA := t.TempDir()
	projB := t.TempDir()
	placeReadyModule(t, user, "hello", string(ScopeUser), trust, true, true)
	placeReadyModule(t, projA, "alpha", string(ScopeProject), trust, true, true)
	placeReadyModule(t, projA, "side", string(ScopeProject), trust, true, true)
	placeReadyModule(t, projB, "beta", string(ScopeProject), trust, true, true)

	peer := newScriptedSidecar(t)
	sup := NewGoModuleSupervisor(trust)
	sup.spawn = peer.spawn
	var mu sync.Mutex
	noted := map[string]int{}
	sawSettled := false
	sup.SetUIPortNotify(func(name, scope string, port int) {
		settled := sup.Running("beta")
		mu.Lock()
		noted[name+"/"+scope] = port
		if settled {
			sawSettled = true
		}
		mu.Unlock()
	})
	t.Cleanup(sup.StopAll)

	sup.SyncInstalled(context.Background(), user, projA)
	sup.SetUIPort("alpha", 43123)
	sup.SetUIPort("hello", 43124)
	sup.SyncInstalled(context.Background(), user, projB)

	mu.Lock()
	defer mu.Unlock()
	if len(noted) != 2 || noted["alpha/project"] != 0 || noted["side/project"] != 0 {
		t.Fatalf("notes %+v", noted)
	}
	if !sawSettled {
		t.Fatal("refresh landed before the new project plugin was running")
	}
	if _, _, port, ok := sup.LiveProcess("hello"); !ok || port != 43124 {
		t.Fatalf("user preview port=%d ok=%v", port, ok)
	}
	if sup.Running("alpha") || sup.Running("side") || !sup.Running("beta") {
		t.Fatalf("alpha=%v side=%v beta=%v", sup.Running("alpha"), sup.Running("side"), sup.Running("beta"))
	}
}

func TestReleaseInstalledStopsSidecarsAndReloadsByHash(t *testing.T) {
	trust := &TrustStore{trusted: map[string]bool{}, filePath: filepath.Join(t.TempDir(), "trusted.json")}
	user := t.TempDir()
	root := placeReadyModule(t, user, "hello", string(ScopeUser), trust, true, true)
	fake := &fakeGo{version: "go version go1.26.0 windows/amd64"}
	peer := newScriptedSidecar(t)
	sup := NewGoModuleSupervisor(trust)
	sup.SetGoRunner(fake)
	sup.spawn = peer.spawn
	t.Cleanup(sup.StopAll)

	sup.SyncInstalled(context.Background(), user, "")
	if peer.spawns != 1 || fake.builds != 0 || !sup.Running("hello") {
		t.Fatalf("start spawns=%d builds=%d running=%v", peer.spawns, fake.builds, sup.Running("hello"))
	}
	sup.ReleaseInstalled()
	if sup.Running("hello") {
		t.Fatal("release left the sidecar running")
	}
	if _, err := os.Stat(filepath.Join(root, "plugin.yaml")); err != nil {
		t.Fatalf("install dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "bin", SidecarBinaryName())); err != nil {
		t.Fatalf("binary: %v", err)
	}
	sup.SyncInstalled(context.Background(), user, "")
	if peer.spawns != 2 || fake.builds != 0 || !sup.Running("hello") {
		t.Fatalf("reload spawns=%d builds=%d running=%v", peer.spawns, fake.builds, sup.Running("hello"))
	}
	sup.SyncInstalled(context.Background(), user, "")
	if peer.spawns != 2 {
		t.Fatalf("same root restarted, spawns=%d", peer.spawns)
	}
}

func liveRootScope(s *GoModuleSupervisor, name string) (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lp := s.live[name]
	if lp == nil {
		return "", ""
	}
	return lp.Root, lp.scope
}

func placeReadyModule(t *testing.T, parent, name, scope string, trust *TrustStore, enabled, grant bool) string {
	t.Helper()
	root := filepath.Join(parent, name)
	mustWrite(t, filepath.Join(root, "go.mod"), "module example.com/hello\n\ngo 1.22\n")
	mustWrite(t, filepath.Join(root, "main.go"), "package main\nfunc main() {}\n")
	mustWrite(t, filepath.Join(root, "plugin.yaml"), goModuleYAML(name))
	hash, err := SourceSHA256(root)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin", SidecarBinaryName())
	mustWrite(t, bin, "sidecar-bytes")
	binHash, err := FileSHA256(bin)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeBuildRecord(root, BuildRecord{Success: true, SourceSHA256: hash, BinarySHA256: binHash, SDKAPI: "v1"}); err != nil {
		t.Fatal(err)
	}
	if err := WriteModuleState(root, ModuleState{Enabled: enabled}); err != nil {
		t.Fatal(err)
	}
	if grant {
		trust.GrantLocal(scope, name, hash, nil)
	}
	return root
}
