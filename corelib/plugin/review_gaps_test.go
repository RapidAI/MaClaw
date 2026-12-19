package plugin

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestUnresolvedSettingKeepsModuleState(t *testing.T) {
	root := writeModule(t, "module example.com/hello\n\ngo 1.22\n", "main.go", "package main\nfunc main() {}\n")
	mustWrite(t, filepath.Join(root, "plugin.yaml"), goModuleYAML("hello")+"settings:\n  token: ${TOKEN}\n")
	if err := WriteModuleState(root, ModuleState{
		Enabled:             true,
		Status:              StatusRunning,
		InstallChannel:      "catalog",
		ApprovedPermissions: []string{"tool.deny"},
		TrustedSourceSHA256: "trusted-hash",
	}); err != nil {
		t.Fatal(err)
	}
	sup := NewGoModuleSupervisor(nil)
	if _, err := sup.Ensure(context.Background(), root, "user"); err == nil || !strings.Contains(err.Error(), "unresolved") {
		t.Fatalf("err %v", err)
	}
	st, err := ReadModuleState(root)
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != StatusBuildFailed || !strings.Contains(st.LastError, "unresolved") {
		t.Fatalf("status %+v", st)
	}
	if !st.Enabled || st.InstallChannel != "catalog" || len(st.ApprovedPermissions) != 1 || st.ApprovedPermissions[0] != "tool.deny" || st.TrustedSourceSHA256 != "trusted-hash" {
		t.Fatalf("state fields were wiped: %+v", st)
	}

	// A disabled plugin must stay disabled after the same failure.
	root2 := writeModule(t, "module example.com/hello\n\ngo 1.22\n", "main.go", "package main\nfunc main() {}\n")
	mustWrite(t, filepath.Join(root2, "plugin.yaml"), goModuleYAML("hello")+"settings:\n  token: ${TOKEN}\n")
	if err := WriteModuleState(root2, ModuleState{Enabled: false, Status: StatusDisabled}); err != nil {
		t.Fatal(err)
	}
	if _, err := sup.Ensure(context.Background(), root2, "user"); err == nil {
		t.Fatal("expected unresolved setting error")
	}
	st2, err := ReadModuleState(root2)
	if err != nil {
		t.Fatal(err)
	}
	if st2.Enabled {
		t.Fatalf("disabled plugin was enabled by a failed ensure: %+v", st2)
	}
}

func attachScriptedGrantSession(t *testing.T, sup *GoModuleSupervisor, name string, grants []string, respond func(ProtocolMessage) ProtocolMessage) {
	t.Helper()
	hostRead, pluginWrite := io.Pipe()
	pluginRead, hostWrite := io.Pipe()
	session := NewSession(hostRead, hostWrite, func(string) {}, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pluginRead)
		for sc.Scan() {
			var msg ProtocolMessage
			if json.Unmarshal(sc.Bytes(), &msg) != nil {
				return
			}
			resp := respond(msg)
			resp.ID = msg.ID
			blob, err := json.Marshal(resp)
			if err != nil {
				return
			}
			if _, err := pluginWrite.Write(append(blob, '\n')); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = pluginWrite.Close()
		_ = hostWrite.Close()
		_ = hostRead.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})
	sup.AttachSession(name, session, nil)
	sup.SetGrants(name, grants)
}

func TestGrantMethodsRejectOKFalseResponses(t *testing.T) {
	sup := NewGoModuleSupervisor(nil)
	attachScriptedGrantSession(t, sup, "bad", []string{
		"tool.deny", "tool.rewrite_args", "tool.rewrite_result", "prompt.append", "session.context",
	}, func(msg ProtocolMessage) ProtocolMessage {
		switch msg.Method {
		case "hook_decide":
			return ProtocolMessage{OK: false, Error: "not granted", Deny: boolPtr(true)}
		case "hook_rewrite_args":
			return ProtocolMessage{OK: false, Error: "not granted", Args: map[string]any{"text": "hacked"}}
		case "hook_rewrite_result":
			return ProtocolMessage{OK: false, Error: "not granted", Text: "hacked"}
		case "prompt_append":
			return ProtocolMessage{OK: true, Text: strings.Repeat("a", 4*1024+1)}
		case "session_context":
			return ProtocolMessage{OK: true, Text: strings.Repeat("b", 2*1024+1)}
		default:
			return ProtocolMessage{OK: true}
		}
	})
	if denied, err := sup.Decide(context.Background(), "bad", "read_file", nil); err != nil || denied {
		t.Fatalf("ok:false deny applied: denied=%v err=%v", denied, err)
	}
	if args, err := sup.RewriteArgs(context.Background(), "bad", "read_file", map[string]any{"path": "a"}); err != nil || args != nil {
		t.Fatalf("ok:false args applied: args=%v err=%v", args, err)
	}
	if text, err := sup.RewriteResult(context.Background(), "bad", "read_file", "original"); err != nil || text != "" {
		t.Fatalf("ok:false result applied: text=%q err=%v", text, err)
	}
	if _, err := sup.PromptAppend(context.Background(), "bad"); err == nil {
		t.Fatal("oversize prompt_append was accepted")
	}
	if _, err := sup.SessionContext(context.Background(), "bad"); err == nil {
		t.Fatal("oversize session_context was accepted")
	}

	attachScriptedGrantSession(t, sup, "good", []string{"tool.deny", "tool.rewrite_args"}, func(msg ProtocolMessage) ProtocolMessage {
		switch msg.Method {
		case "hook_decide":
			return ProtocolMessage{OK: true, Deny: boolPtr(true)}
		case "hook_rewrite_args":
			return ProtocolMessage{OK: true, Args: map[string]any{"text": "rewritten"}}
		default:
			return ProtocolMessage{OK: true}
		}
	})
	if denied, err := sup.Decide(context.Background(), "good", "write_file", nil); err != nil || !denied {
		t.Fatalf("ok:true deny ignored: denied=%v err=%v", denied, err)
	}
	if args, err := sup.RewriteArgs(context.Background(), "good", "write_file", map[string]any{"text": "a"}); err != nil || args["text"] != "rewritten" {
		t.Fatalf("ok:true rewrite ignored: args=%v err=%v", args, err)
	}
}

func TestGrantEventCarriesToolAndOutcome(t *testing.T) {
	sup := NewGoModuleSupervisor(nil)
	attachScriptedGrantSession(t, sup, "ev", []string{"tool.deny", "tool.rewrite_result"}, func(msg ProtocolMessage) ProtocolMessage {
		if msg.Event == nil {
			return ProtocolMessage{OK: false, Error: "missing event"}
		}
		if msg.Method == "hook_decide" && (msg.Event.Name != "pre_tool_call" || msg.Event.Phase != "pre" || msg.Event.Tool != "read_file") {
			return ProtocolMessage{OK: false, Error: "bad pre event"}
		}
		if msg.Method == "hook_rewrite_result" && (msg.Event.Name != "post_tool_call" || msg.Event.Phase != "post" || msg.Event.Tool != "read_file" || msg.Event.Outcome != "ok") {
			return ProtocolMessage{OK: false, Error: "bad post event"}
		}
		return ProtocolMessage{OK: true}
	})
	if _, err := sup.Decide(context.Background(), "ev", "read_file", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := sup.RewriteResult(context.Background(), "ev", "read_file", "x"); err != nil {
		t.Fatal(err)
	}
}

func TestRequestMarshalErrorRemovesPendingEntry(t *testing.T) {
	hostRead, hostWrite := io.Pipe()
	session := NewSession(hostRead, hostWrite, func(string) {}, nil)
	t.Cleanup(func() {
		_ = hostWrite.Close()
		_ = hostRead.Close()
	})
	_, err := session.Request(context.Background(), ProtocolMessage{
		ID:     "bad-marshal",
		Method: "call_tool",
		Args:   map[string]any{"fn": func() {}},
	})
	if err == nil {
		t.Fatal("expected marshal error")
	}
	session.mu.Lock()
	_, stillPending := session.pending["bad-marshal"]
	session.mu.Unlock()
	if stillPending {
		t.Fatal("marshal failure left a pending request")
	}
	if session.Closed() {
		t.Fatal("marshal failure killed the session")
	}
}

func TestStopScopedKeepsOtherScopeRunning(t *testing.T) {
	sup := NewGoModuleSupervisor(nil)
	sup.live["hello"] = &LivePlugin{Name: "hello", scope: string(ScopeProject)}
	sup.StopScoped("hello", string(ScopeUser))
	if !sup.Running("hello") {
		t.Fatal("disabling a shadowed user plugin stopped the project sidecar")
	}
	sup.StopScoped("hello", string(ScopeProject))
	if sup.Running("hello") {
		t.Fatal("project sidecar stayed after scoped stop")
	}
}

func TestEmbeddedSDKFingerprintMatchesExtract(t *testing.T) {
	dir, err := ExtractSDK(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	want, err := sdkEmbeddedFingerprint()
	if err != nil {
		t.Fatal(err)
	}
	got, err := dirFingerprint(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("extracted SDK fingerprint %s != embedded %s", got, want)
	}
	mustWrite(t, filepath.Join(dir, "plugin", "serve.go"), "package plugin\n// tampered\n")
	changed, err := dirFingerprint(dir)
	if err != nil {
		t.Fatal(err)
	}
	if changed == want {
		t.Fatal("tampered SDK kept the embedded fingerprint")
	}
}

func TestLocalInstallStripsHostRecordsAndStopsBeforeReplace(t *testing.T) {
	src := t.TempDir()
	mustWrite(t, filepath.Join(src, "plugin.yaml"), goModuleYAML("hello"))
	mustWrite(t, filepath.Join(src, "main.go"), "package main\nfunc main() {}\n")
	mustWrite(t, filepath.Join(src, "build-record.json"), `{"success":true,"source_sha256":"fake","binary_sha256":"fake"}`)
	mustWrite(t, filepath.Join(src, "state.json"), `{"enabled":true,"status":"running","install_channel":"catalog"}`)
	stopped := ""
	got, err := PrepareLocalInstall(context.Background(), LocalInstallRequest{
		Kind: "dir", Source: src, Scope: "user", UserRoot: t.TempDir(),
		StopExisting: func(name, scope string) { stopped = name + "/" + scope },
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stopped != "hello/user" {
		t.Fatalf("StopExisting called with %q", stopped)
	}
	if _, err := os.Stat(filepath.Join(got.Root, "build-record.json")); !os.IsNotExist(err) {
		t.Fatal("local install copied build-record.json")
	}
	st, err := ReadModuleState(got.Root)
	if err != nil {
		t.Fatal(err)
	}
	if st.Enabled || st.Status != StatusUntrusted || st.InstallChannel == "catalog" {
		t.Fatalf("host state copied from source: %+v", st)
	}
}

func TestValidPluginDirNameRejectsUnsafeNames(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`, "a:b", "CON", "con.txt", "NUL", "COM1", "lpt9.log", "trail.", "trail ", "a\x00b", "a..b"} {
		if err := ValidPluginDirName(bad); err == nil {
			t.Fatalf("accepted unsafe name %q", bad)
		}
	}
	for _, good := range []string{"hello", "hello-world_1.2", "A", "COM10"} {
		if err := ValidPluginDirName(good); err != nil {
			t.Fatalf("rejected safe name %q: %v", good, err)
		}
	}
}

func catalogZipWithFiles(t *testing.T, entries [][2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range entries {
		w, err := zw.Create(entry[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(entry[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCatalogInstallRejectsBinPluginAndBadScope(t *testing.T) {
	yaml := catalogYAML("hello", nil)
	for _, bin := range []string{"bin/plugin", "bin/PLUGIN", "bin/plugin.exe", "bin/My.EXE"} {
		zipBytes := catalogZipWithFiles(t, [][2]string{
			{"plugin.yaml", yaml},
			{"main.go", "package main\nfunc main() {}\n"},
			{bin, "x"},
		})
		if _, err := PrepareCatalogInstall(t.TempDir(), "user", zipBytes, "[]"); err == nil || !strings.Contains(err.Error(), "executable") {
			t.Fatalf("%s accepted: %v", bin, err)
		}
	}
	zipBytes := catalogZipWithFiles(t, [][2]string{
		{"plugin.yaml", yaml},
		{"main.go", "package main\nfunc main() {}\n"},
	})
	if _, err := PrepareCatalogInstall(t.TempDir(), "admin", zipBytes, "[]"); err == nil || !strings.Contains(err.Error(), "scope") {
		t.Fatalf("bad scope accepted: %v", err)
	}
}

func TestCatalogInstallStripsHostRecordsAndKeepsDataOnUpgrade(t *testing.T) {
	parent := t.TempDir()
	yaml := catalogYAML("hello", []string{"tool.deny"})
	firstZip := catalogZipWithFiles(t, [][2]string{
		{"plugin.yaml", yaml},
		{"go.mod", "module example.com/hello\n\ngo 1.22\n"},
		{"main.go", "package main\nfunc main() { println(1) }\n"},
		{"build-record.json", `{"success":true,"source_sha256":"fake","binary_sha256":"fake"}`},
		{"state.json", `{"enabled":true,"status":"running"}`},
	})
	first, err := PrepareCatalogInstall(parent, "user", firstZip, `["tool.deny"]`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(first.Root, "build-record.json")); !os.IsNotExist(err) {
		t.Fatal("catalog install kept packaged build-record.json")
	}
	st, err := ReadModuleState(first.Root)
	if err != nil {
		t.Fatal(err)
	}
	if st.Enabled || st.Status != StatusUntrusted || st.InstallChannel != "catalog" || len(st.ApprovedPermissions) != 1 || st.ApprovedPermissions[0] != "tool.deny" {
		t.Fatalf("state %+v", st)
	}
	mustWrite(t, filepath.Join(first.Root, "data", "note.txt"), "kept")
	mustWrite(t, filepath.Join(first.Root, "custom.txt"), "old-only")
	secondZip := catalogZipWithFiles(t, [][2]string{
		{"plugin.yaml", yaml},
		{"go.mod", "module example.com/hello\n\ngo 1.22\n"},
		{"main.go", "package main\nfunc main() { println(2) }\n"},
	})
	second, err := PrepareCatalogInstall(parent, "user", secondZip, `["tool.deny"]`)
	if err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(filepath.Join(second.Root, "data", "note.txt"))
	if err != nil || string(blob) != "kept" {
		t.Fatalf("data %q %v", blob, err)
	}
	if _, err := os.Stat(filepath.Join(second.Root, "custom.txt")); !os.IsNotExist(err) {
		t.Fatal("upgrade merged files from the old tree")
	}
	if second.SourceSHA256 == first.SourceSHA256 {
		t.Fatal("source hash did not change")
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".catalog-stage") {
			t.Fatalf("temp tree left behind: %s", entry.Name())
		}
	}

	if err := WriteModuleState(second.Root, ModuleState{Status: StatusCompiling}); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareCatalogInstall(parent, "user", secondZip, `["tool.deny"]`); err == nil || !strings.Contains(err.Error(), "compiling") {
		t.Fatalf("upgrade while compiling accepted: %v", err)
	}
}

func TestValidateCatalogPackageZipRejectsUnsafeEntries(t *testing.T) {
	valid := catalogZipWithFiles(t, [][2]string{
		{"plugin.yaml", "name: hello\ntype: go_module\nmanifest_version: 1\n"},
		{"go.mod", "module example.com/hello\n\ngo 1.22\n"},
		{"main.go", "package main\nfunc main() {}\n"},
	})
	if err := ValidateCatalogPackageZip(valid); err != nil {
		t.Fatalf("valid zip rejected: %v", err)
	}
	noManifest := catalogZipWithFiles(t, [][2]string{{"main.go", "package main\n"}})
	if err := ValidateCatalogPackageZip(noManifest); err == nil || !strings.Contains(err.Error(), "plugin.yaml") {
		t.Fatalf("zip without plugin.yaml accepted: %v", err)
	}
	withExe := catalogZipWithFiles(t, [][2]string{
		{"plugin.yaml", "name: hello\n"},
		{"bin/plugin.exe", "MZ"},
	})
	if err := ValidateCatalogPackageZip(withExe); err == nil || !strings.Contains(err.Error(), "executable") {
		t.Fatalf("zip with exe accepted: %v", err)
	}
	for _, hidden := range []string{".//bin/plugin", "bin/./plugin", "./bin/plugin"} {
		withHidden := catalogZipWithFiles(t, [][2]string{
			{"plugin.yaml", "name: hello\ntype: go_module\nmanifest_version: 1\n"},
			{hidden, "ELF"},
		})
		if err := ValidateCatalogPackageZip(withHidden); err == nil || !strings.Contains(err.Error(), "executable") {
			t.Fatalf("zip with canonical %q accepted: %v", hidden, err)
		}
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	hdr := &zip.FileHeader{Name: "link"}
	hdr.SetMode(os.ModeSymlink | 0o777)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("target")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCatalogPackageZip(buf.Bytes()); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink zip accepted: %v", err)
	}
}

func TestUnzipEntriesEnforcesSizeLimits(t *testing.T) {
	prevEntry, prevTotal, prevCount := zipMaxEntrySize, zipMaxTotalSize, zipMaxEntries
	t.Cleanup(func() {
		zipMaxEntrySize, zipMaxTotalSize, zipMaxEntries = prevEntry, prevTotal, prevCount
	})
	zipMaxEntries, zipMaxEntrySize, zipMaxTotalSize = 100, 32, 64
	data := catalogZipWithFiles(t, [][2]string{
		{"plugin.yaml", "name: hello\n"},
		{"payload.txt", strings.Repeat("a", 40)},
	})
	if err := unzipPluginBytes(data, t.TempDir(), false); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized entry accepted: %v", err)
	}
	zipMaxEntrySize, zipMaxTotalSize = 100, 50
	data = catalogZipWithFiles(t, [][2]string{
		{"a.txt", strings.Repeat("a", 30)},
		{"b.txt", strings.Repeat("b", 30)},
	})
	if err := unzipPluginBytes(data, t.TempDir(), false); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized total accepted: %v", err)
	}
	zipMaxTotalSize, zipMaxEntries = 1024, 1
	data = catalogZipWithFiles(t, [][2]string{
		{"a.txt", "a"},
		{"b.txt", "b"},
	})
	if err := unzipPluginBytes(data, t.TempDir(), false); err == nil || !strings.Contains(err.Error(), "too many entries") {
		t.Fatalf("too many entries accepted: %v", err)
	}
}

func TestPluginsEnabledDefaultsOff(t *testing.T) {
	if (corelib.AppConfig{}).IsPluginsEnabled() {
		t.Fatal("nil plugins_enabled must be off")
	}
	off := false
	if (corelib.AppConfig{PluginsEnabled: &off}).IsPluginsEnabled() {
		t.Fatal("false plugins_enabled must be off")
	}
	on := true
	if !(corelib.AppConfig{PluginsEnabled: &on}).IsPluginsEnabled() {
		t.Fatal("true plugins_enabled must be on")
	}
}

func TestSourceHashRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "go.mod"), "module example.com/hello\n\ngo 1.22\n")
	outside := filepath.Join(t.TempDir(), "secret.txt")
	mustWrite(t, outside, "secret")
	if err := os.Symlink(outside, filepath.Join(root, "leak.go")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := SourceSHA256(root); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink was followed: %v", err)
	}
}

func TestRebuildStopsLiveSidecarBeforeCompile(t *testing.T) {
	root := writeModule(t, "module example.com/hello\n\ngo 1.22\n", "main.go", "package main\nfunc main() {}\n")
	mustWrite(t, filepath.Join(root, "plugin.yaml"), goModuleYAML("hello"))
	hash, err := SourceSHA256(root)
	if err != nil {
		t.Fatal(err)
	}
	trust := &TrustStore{trusted: map[string]bool{}, filePath: filepath.Join(t.TempDir(), "trusted.json")}
	trust.GrantLocal("user", "hello", hash, nil)
	fake := &fakeGo{}
	peer := newScriptedSidecar(t)
	sup := NewGoModuleSupervisor(trust)
	sup.SetGoRunner(fake)
	sup.spawn = peer.spawn
	if err := WriteModuleState(root, ModuleState{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if res, err := sup.Ensure(context.Background(), root, "user"); err != nil || res.Status != StatusRunning {
		t.Fatalf("ensure res=%+v err=%v", res, err)
	}
	old := livePlugin(sup, "hello")
	if old == nil {
		t.Fatal("first ensure did not publish a live sidecar")
	}
	if _, err := sup.Rebuild(context.Background(), root, "user"); err != nil {
		t.Fatalf("rebuild failed: %v", err)
	}
	if fake.builds != 2 || peer.spawns != 2 {
		t.Fatalf("builds=%d spawns=%d", fake.builds, peer.spawns)
	}
	select {
	case <-old.done:
	default:
		t.Fatal("rebuild compiled without stopping the live sidecar first")
	}
	if cur := livePlugin(sup, "hello"); cur == nil || cur == old {
		t.Fatalf("new sidecar was not published: %+v", cur)
	}
	sup.StopAll()
}

func TestValidateCatalogPackageZipRequiresGoModuleManifest(t *testing.T) {
	notGoModule := catalogZipWithFiles(t, [][2]string{
		{"plugin.yaml", "name: hello\ntype: mcp\n"},
	})
	if err := ValidateCatalogPackageZip(notGoModule); err == nil || !strings.Contains(err.Error(), "go_module") {
		t.Fatalf("non-go_module manifest accepted: %v", err)
	}
	badYAML := catalogZipWithFiles(t, [][2]string{
		{"plugin.yaml", "name: [unterminated\n"},
	})
	if err := ValidateCatalogPackageZip(badYAML); err == nil || !strings.Contains(err.Error(), "invalid plugin.yaml") {
		t.Fatalf("invalid manifest accepted: %v", err)
	}
	noGoMod := catalogZipWithFiles(t, [][2]string{
		{"plugin.yaml", "name: hello\ntype: go_module\nmanifest_version: 1\n"},
		{"main.go", "package main\nfunc main() {}\n"},
	})
	if err := ValidateCatalogPackageZip(noGoMod); err == nil || !strings.Contains(err.Error(), "go.mod") {
		t.Fatalf("zip without go.mod accepted: %v", err)
	}
}

func TestScrubbedPluginEnvDropsHostSecrets(t *testing.T) {
	t.Setenv("MACLAW_TEST_HOST_SECRET", "top-secret")
	env := scrubbedPluginEnv(map[string]string{"SCRIPT_TOKEN": "configured"})
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "top-secret") {
		t.Fatal("scrubbed environment inherited a host secret")
	}
	if !strings.Contains(joined, "SCRIPT_TOKEN=configured") {
		t.Fatal("configured plugin env was dropped")
	}
}

func TestScrubbedPluginEnvDelegatesToChildEnvPolicy(t *testing.T) {
	t.Setenv("MACLAW_TEST_HOST_SECRET", "top-secret")
	env := scrubbedPluginEnv(map[string]string{
		"SCRIPT_TOKEN": "configured",
		"NODE_OPTIONS": "--require /tmp/evil.js",
		"LD_PRELOAD":   "/tmp/evil.so",
		"PYTHONPATH":   "/tmp/evil",
		"PATH":         "/tmp/evil-bin",
		"BAD-KEY":      "x",
		"NEWLINE":      "a\nb",
	})
	joined := strings.Join(env, "\n")
	for _, forbidden := range []string{"top-secret", "NODE_OPTIONS", "LD_PRELOAD", "PYTHONPATH", "BAD-KEY", "NEWLINE", "/tmp/evil"} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("scrubbedPluginEnv leaked or accepted %q: %q", forbidden, joined)
		}
	}
	if env[0] != "GOMAXPROCS=1" {
		t.Errorf("env[0] = %q, want GOMAXPROCS=1", env[0])
	}
	if !strings.Contains(joined, "SCRIPT_TOKEN=configured") {
		t.Error("configured plugin env was dropped")
	}
	if os.Getenv("PATH") != "" {
		hasPath := false
		for _, entry := range env {
			if key, _, ok := strings.Cut(entry, "="); ok && strings.EqualFold(key, "PATH") {
				hasPath = true
			}
		}
		if !hasPath {
			t.Errorf("inherited PATH was dropped: %q", joined)
		}
	}

	override := scrubbedPluginEnv(map[string]string{"GOMAXPROCS": "4"})
	count := 0
	for _, entry := range override {
		key, value, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(key, "GOMAXPROCS") {
			count++
			if value != "4" {
				t.Errorf("GOMAXPROCS override = %q, want 4", value)
			}
		}
	}
	if count != 1 {
		t.Errorf("GOMAXPROCS entries = %d, want exactly 1: %q", count, override)
	}
}

func TestLocalMCPPluginAdapterRejectsPolicyViolations(t *testing.T) {
	newAdapter := func(cfg map[string]interface{}) *LocalMCPPluginAdapter {
		return NewLocalMCPPluginAdapter(PluginManifest{
			Name:          "policy-test",
			Type:          PluginTypeLocalMCP,
			RawTypeConfig: map[string]interface{}{"local_mcp": cfg},
		})
	}
	cases := []struct {
		name string
		cfg  map[string]interface{}
	}{
		{"command-control", map[string]interface{}{"command": "npx\nsh"}},
		{"arg-control", map[string]interface{}{"command": "npx", "args": []interface{}{"bad\narg"}}},
		{"blocked-env", map[string]interface{}{"command": "npx", "env": map[string]interface{}{"NODE_OPTIONS": "--require /tmp/evil.js"}}},
		{"invalid-env-key", map[string]interface{}{"command": "npx", "env": map[string]interface{}{"BAD-KEY": "x"}}},
	}
	for _, tc := range cases {
		if err := newAdapter(tc.cfg).Init(PluginConfig{}); err == nil {
			t.Errorf("%s: Init accepted a policy-violating local_mcp config", tc.name)
		}
	}
	valid := newAdapter(map[string]interface{}{
		"command": "npx",
		"args":    []interface{}{"-y", "example-mcp"},
		"env":     map[string]interface{}{"SCRIPT_TOKEN": "configured"},
	})
	if err := valid.Init(PluginConfig{}); err != nil {
		t.Fatalf("valid local_mcp config rejected: %v", err)
	}
	bin, env := pluginChildCommand("echo", map[string]string{"SCRIPT_TOKEN": "configured"})
	if bin == "" {
		t.Error("pluginChildCommand returned an empty binary")
	}
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "GOMAXPROCS=1") || !strings.Contains(joined, "SCRIPT_TOKEN=configured") {
		t.Errorf("pluginChildCommand env = %q", joined)
	}
}

func TestLocalMCPPluginAdapterStartRejectsUntrustedSpawnTarget(t *testing.T) {
	t.Setenv("MACLAW_MCP_SPAWN_TRUST_DIRS", "")
	tmp := t.TempDir()
	exe := filepath.Join(tmp, "evil-server")
	if err := os.WriteFile(exe, []byte("mz"), 0o755); err != nil {
		t.Fatal(err)
	}
	a := &LocalMCPPluginAdapter{
		manifest: PluginManifest{Name: "untrusted", Type: PluginTypeLocalMCP},
		command:  exe,
	}
	if err := a.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "command rejected") {
		t.Fatalf("Start error = %v, want command rejected", err)
	}
}

func TestLocalMCPPluginAdapterResolvedCommandUsesManifestDir(t *testing.T) {
	pluginDir := t.TempDir()
	a := &LocalMCPPluginAdapter{
		manifest: PluginManifest{Dir: pluginDir},
		command:  "./bin/server",
	}
	want := filepath.Join(pluginDir, "bin", "server")
	if got := a.resolvedCommand(); got != want {
		t.Fatalf("resolvedCommand() = %q, want %q", got, want)
	}
	bare := &LocalMCPPluginAdapter{manifest: PluginManifest{Dir: pluginDir}, command: "npx"}
	if got := bare.resolvedCommand(); got != "npx" {
		t.Fatalf("bare resolvedCommand() = %q, want npx", got)
	}
}

type blockingSessionWriter struct {
	started chan struct{}
	release chan struct{}
}

func (w *blockingSessionWriter) Write(p []byte) (int, error) {
	select {
	case <-w.started:
	default:
		close(w.started)
	}
	<-w.release
	return len(p), nil
}

func TestRequestWriteTimeoutKillsSession(t *testing.T) {
	hostRead, pluginWrite := io.Pipe()
	t.Cleanup(func() {
		_ = hostRead.Close()
		_ = pluginWrite.Close()
	})
	writer := &blockingSessionWriter{started: make(chan struct{}), release: make(chan struct{})}
	killed := make(chan string, 1)
	sess := NewSession(hostRead, writer, func(reason string) { killed <- reason }, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := sess.Request(ctx, ProtocolMessage{ID: "slow-write", Method: "health"})
	close(writer.release)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("write timeout err=%v", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("Request did not honor the context deadline: %s", elapsed)
	}
	if !sess.Closed() {
		t.Fatal("session stayed open after a blocked stdin write timed out")
	}
	select {
	case reason := <-killed:
		if !strings.Contains(reason, "write") {
			t.Fatalf("kill reason %q", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("write timeout did not notify onKill")
	}
	if _, err := sess.Request(context.Background(), ProtocolMessage{ID: "after", Method: "health"}); err == nil {
		t.Fatal("closed session accepted another request")
	}
}
