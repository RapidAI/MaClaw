package plugin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDecideLaunchSkipsCompileWhenHashMatches(t *testing.T) {
	in := LaunchInput{
		Enabled:      true,
		TrustedHash:  "abc",
		SourceHash:   "abc",
		BinaryExists: true,
		BinaryHash:   "bin",
		Record:       BuildRecord{Success: true, SourceSHA256: "abc", BinarySHA256: "bin"},
	}
	if got := DecideLaunch(in); got != ActionStart {
		t.Fatalf("DecideLaunch = %s, want start", got)
	}
	in.ForceCompile = true
	if got := DecideLaunch(in); got != ActionCompile {
		t.Fatalf("force = %s, want compile", got)
	}
	in.ForceCompile = false
	in.TrustedHash = "other"
	if got := DecideLaunch(in); got != StatusUntrusted {
		t.Fatalf("hash mismatch = %s, want untrusted", got)
	}
	in.TrustedHash = "abc"
	in.Enabled = false
	if got := DecideLaunch(in); got != StatusDisabled {
		t.Fatalf("disabled = %s", got)
	}
}

func TestSourceHashSkipsRootRecordsAndKeepsNestedOnes(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "main.go"), "package main\n")
	mustWrite(t, filepath.Join(root, "build-record.json"), "root")
	mustWrite(t, filepath.Join(root, "state.json"), "root")
	mustWrite(t, filepath.Join(root, "bin", "plugin.exe"), "bin")
	mustWrite(t, filepath.Join(root, "nested", "build-record.json"), "nested")
	sum, err := SourceSHA256(root)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "build-record.json"), "changed-root")
	mustWrite(t, filepath.Join(root, "bin", "plugin.exe"), "changed-bin")
	again, err := SourceSHA256(root)
	if err != nil {
		t.Fatal(err)
	}
	if sum != again {
		t.Fatal("root build-record and bin/ must not change the source hash")
	}
	mustWrite(t, filepath.Join(root, "nested", "build-record.json"), "changed-nested")
	changed, err := SourceSHA256(root)
	if err != nil {
		t.Fatal(err)
	}
	if changed == sum {
		t.Fatal("a nested build-record.json must change the source hash")
	}
}

func TestCompileRejectsBeforeBuild(t *testing.T) {
	cases := []struct {
		name string
		file string
		body string
		mod  string
		want string
	}{
		{"cgo", "main.go", "package main\nimport \"C\"\nfunc main() {}\n", "module example.com/hello\n\ngo 1.22\n", "import \"C\""},
		{"third-party", "main.go", "package main\nimport \"github.com/foo/bar\"\nfunc main() {}\n", "module example.com/hello\n\ngo 1.22\n", "not allowed"},
		{"c-file", "main.go", "package main\nfunc main() {}\n", "module example.com/hello\n\ngo 1.22\n", ".c"},
		{"replace", "main.go", "package main\nfunc main() {}\n", "module example.com/hello\n\ngo 1.22\n\nreplace example.com/other => ../other\n", "replace"},
		{"newer-go", "main.go", "package main\nfunc main() {}\n", "module example.com/hello\n\ngo 1.99\n", "newer"},
		{"build-tag-cgo", "hidden.go", "//go:build ignore\n\npackage main\nimport \"C\"\nfunc main() {}\n", "module example.com/hello\n\ngo 1.22\n", "import \"C\""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeModule(t, tc.mod, tc.file, tc.body)
			if tc.name == "c-file" {
				mustWrite(t, filepath.Join(root, "extra.c"), "int x;\n")
			}
			if tc.name == "build-tag-cgo" {
				mustWrite(t, filepath.Join(root, "main.go"), "package main\nfunc main() {}\n")
			}
			fake := &fakeGo{version: "go version go1.26.0 windows/amd64"}
			_, err := Compile(context.Background(), CompileOptions{
				Root: root,
				Spec: &GoModuleSpec{Module: "example.com/hello", Entry: ".", Go: "1.22"},
				Runner: fake,
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want substring %q", err, tc.want)
			}
			if fake.builds != 0 {
				t.Fatalf("go build ran %d times", fake.builds)
			}
		})
	}
}

func TestCompileEnvIsOfflineWhitelist(t *testing.T) {
	t.Setenv("GOPROXY", "https://secret.example")
	t.Setenv("MACLAW_HUB_TOKEN", "hub-secret")
	t.Setenv("GOSUMDB", "off")
	root := t.TempDir()
	env := CompileEnvForTest(root)
	joined := strings.Join(env, "\n")
	for _, want := range []string{"GOPROXY=off", "GOTOOLCHAIN=local", "CGO_ENABLED=0", "GO111MODULE=on", "GOMAXPROCS=1"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %s in %s", want, joined)
		}
	}
	if strings.Contains(joined, "secret.example") || strings.Contains(joined, "hub-secret") || strings.Contains(joined, "GOSUMDB=off") {
		t.Fatalf("compile env leaked host settings: %s", joined)
	}
	rt := RuntimeEnvForTest(nil)
	if strings.Contains(strings.Join(rt, "\n"), "hub-secret") {
		t.Fatal("runtime env inherited MACLAW_HUB_TOKEN")
	}
}

func TestEnsureDoesNotRebuildUnchangedHash(t *testing.T) {
	root := writeModule(t, "module example.com/hello\n\ngo 1.22\n", "main.go", "package main\nfunc main() {}\n")
	mustWrite(t, filepath.Join(root, "plugin.yaml"), goModuleYAML("hello"))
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
	rec := BuildRecord{Success: true, SourceSHA256: hash, BinarySHA256: binHash, SDKAPI: "v1"}
	if err := writeBuildRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	if err := WriteModuleState(root, ModuleState{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	trust := &TrustStore{trusted: map[string]bool{}, filePath: filepath.Join(t.TempDir(), "trusted.json")}
	trust.GrantLocal("user", "hello", hash, nil)
	fake := &fakeGo{version: "go version go1.26.0 windows/amd64"}
	sup := NewGoModuleSupervisor(trust)
	sup.SetGoRunner(fake)
	peer := newScriptedSidecar(t)
	sup.spawn = peer.spawn
	res, err := sup.Ensure(context.Background(), root, "user")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusRunning || res.Action != ActionStart {
		t.Fatalf("result %+v", res)
	}
	if fake.builds != 0 {
		t.Fatal("unchanged hash rebuilt")
	}
	if len(res.Tools) != 1 || res.Tools[0].Name != "echo" {
		t.Fatalf("tools %+v", res.Tools)
	}
	sup.StopAll()
}

func TestEnsureUntrustedDoesNotCompile(t *testing.T) {
	root := writeModule(t, "module example.com/hello\n\ngo 1.22\n", "main.go", "package main\nfunc main() {}\n")
	mustWrite(t, filepath.Join(root, "plugin.yaml"), goModuleYAML("hello"))
	if err := WriteModuleState(root, ModuleState{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// Legacy name-only trust must not authorize a go_module hash.
	store := &TrustStore{trusted: map[string]bool{"hello": true}, filePath: filepath.Join(t.TempDir(), "trusted.json")}
	fake := &fakeGo{}
	sup := NewGoModuleSupervisor(store)
	sup.SetGoRunner(fake)
	res, err := sup.Ensure(context.Background(), root, "user")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusUntrusted {
		t.Fatalf("status %s", res.Status)
	}
	if fake.builds != 0 || fake.looks != 0 {
		t.Fatal("untrusted plugin called the toolchain")
	}
}

func TestGrantLocalBindsHashAndChannel(t *testing.T) {
	fp := filepath.Join(t.TempDir(), "trusted_plugins.json")
	ts := &TrustStore{trusted: map[string]bool{"hello": true}, filePath: fp}
	ts.GrantLocal("project", "hello", "hash-a", []string{"tool.deny"})
	if ts.GoModuleTrusted("project", "hello", "hash-b") {
		t.Fatal("different hash must not be trusted")
	}
	if !ts.GoModuleTrusted("project", "hello", "hash-a") {
		t.Fatal("matching hash must be trusted")
	}
	blob, err := os.ReadFile(fp)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(blob, []byte(`"channel": "local"`)) {
		t.Fatalf("payload %s", blob)
	}
	if bytes.Contains(blob, []byte(`"channel": "catalog"`)) {
		t.Fatal("local grant wrote catalog")
	}
	ts.GrantCatalog("user", "paid", "hash-c", []string{"prompt.append"})
	blob, _ = os.ReadFile(fp)
	if !bytes.Contains(blob, []byte(`"channel": "catalog"`)) {
		t.Fatalf("catalog grant missing: %s", blob)
	}
}

func TestCreateAdapterGoModuleReturnsNil(t *testing.T) {
	var buf bytes.Buffer
	// CreateAdapter logs and returns nil so LoadAndStart cannot half-start it.
	p := CreateAdapter(PluginManifest{Name: "hello", Type: PluginTypeGoModule})
	if p != nil {
		t.Fatal("go_module adapter must be nil")
	}
	if CreateAdapter(PluginManifest{Name: "n", Type: PluginTypeNative}) != nil {
		t.Fatal("native adapter must stay nil")
	}
	_ = buf
}

func TestSessionHealthDuringCallTool(t *testing.T) {
	hostRead, pluginWrite := io.Pipe()
	pluginRead, hostWrite := io.Pipe()
	var killed string
	sess := NewSession(hostRead, hostWrite, func(reason string) { killed = reason }, nil)
	go func() {
		sc := bufio.NewScanner(pluginRead)
		var callID string
		for sc.Scan() {
			var msg ProtocolMessage
			if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
				return
			}
			if msg.Method == "call_tool" {
				callID = msg.ID
				continue
			}
			if msg.Method == "health" && callID != "" {
				writeMsg(t, pluginWrite, ProtocolMessage{ID: msg.ID, OK: true, Status: "healthy"})
				writeMsg(t, pluginWrite, ProtocolMessage{ID: callID, OK: true, Text: "done"})
			}
		}
	}()
	callDone := make(chan ProtocolMessage, 1)
	go func() {
		resp, err := sess.Request(context.Background(), ProtocolMessage{ID: "c1", Method: "call_tool", Name: "echo"})
		if err != nil {
			t.Errorf("call: %v", err)
			callDone <- ProtocolMessage{}
			return
		}
		callDone <- resp
	}()
	time.Sleep(20 * time.Millisecond)
	health, err := sess.Request(context.Background(), ProtocolMessage{ID: "h1", Method: "health"})
	if err != nil {
		t.Fatal(err)
	}
	if !health.OK || health.Status != "healthy" {
		t.Fatalf("health %+v", health)
	}
	call := <-callDone
	if call.Text != "done" || !call.OK {
		t.Fatalf("call %+v", call)
	}
	if killed != "" || sess.Closed() {
		t.Fatalf("session killed: %s", killed)
	}
}

func TestNonJSONStdoutKillsSession(t *testing.T) {
	hostRead, pluginWrite := io.Pipe()
	killed := make(chan string, 1)
	NewSession(hostRead, io.Discard, func(reason string) { killed <- reason }, nil)
	if _, err := io.WriteString(pluginWrite, "this is not json\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case reason := <-killed:
		if !strings.Contains(reason, "not JSON") {
			t.Fatal(reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("non-JSON stdout did not kill the session")
	}
}

func TestUIReadyDoesNotKillAndRejectsURL(t *testing.T) {
	hostRead, pluginWrite := io.Pipe()
	pluginRead, hostWrite := io.Pipe()
	var gotPort int
	killed := make(chan string, 1)
	sess := NewSession(hostRead, hostWrite, func(reason string) { killed <- reason }, func(port int) { gotPort = port })
	go func() {
		sc := bufio.NewScanner(pluginRead)
		for sc.Scan() {
			var msg ProtocolMessage
			_ = json.Unmarshal(sc.Bytes(), &msg)
			writeMsg(t, pluginWrite, ProtocolMessage{ID: msg.ID, OK: true, Status: "healthy"})
		}
	}()
	io.WriteString(pluginWrite, `{"id":"ui-1","method":"ui_ready","port":9,"url":"http://evil"}`+"\n")
	io.WriteString(pluginWrite, `{"id":"ui-2","method":"ui_ready","port":43123}`+"\n")
	resp, err := sess.Request(context.Background(), ProtocolMessage{ID: "h", Method: "health"})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.OK {
		t.Fatalf("session died after ui_ready: %+v", resp)
	}
	select {
	case reason := <-killed:
		t.Fatal(reason)
	default:
	}
	if gotPort != 43123 {
		t.Fatalf("port %d", gotPort)
	}
	if UIReadyAccepted(ProtocolMessage{Method: "ui_ready", Port: 43123, URL: "http://x"}) {
		t.Fatal("url must not be accepted")
	}
	if UIReadyAccepted(ProtocolMessage{Method: "ui_ready", Port: 0}) {
		t.Fatal("port 0 must not be accepted")
	}
}

func TestObserverMutationIsReportedNotApplied(t *testing.T) {
	msg := ProtocolMessage{OK: true, Deny: boolPtr(true), Text: "nope"}
	if !ObserverMutated(msg) {
		t.Fatal("mutation fields must be visible to the host")
	}
	clean := ProtocolMessage{OK: true}
	if ObserverMutated(clean) {
		t.Fatal("plain ack is not a mutation")
	}
	hostRead, pluginWrite := io.Pipe()
	pluginRead, hostWrite := io.Pipe()
	sess := NewSession(hostRead, hostWrite, func(string) {}, nil)
	go func() {
		sc := bufio.NewScanner(pluginRead)
		for sc.Scan() {
			var in ProtocolMessage
			_ = json.Unmarshal(sc.Bytes(), &in)
			deny := true
			writeMsg(t, pluginWrite, ProtocolMessage{ID: in.ID, OK: true, Deny: &deny, Text: "changed"})
		}
	}()
	sup := NewGoModuleSupervisor(nil)
	sup.AttachSession("hello", sess, nil)
	mutated, err := sup.HookEvent(context.Background(), "hello", HookEvent{Name: "pre_tool_call", Phase: "pre", Tool: "read_file"})
	if err != nil {
		t.Fatal(err)
	}
	if !mutated {
		t.Fatal("host must report discarded mutation fields")
	}
}

func TestParsedToolFailureIsNotAnError(t *testing.T) {
	hostRead, pluginWrite := io.Pipe()
	pluginRead, hostWrite := io.Pipe()
	sess := NewSession(hostRead, hostWrite, func(string) {}, nil)
	go func() {
		sc := bufio.NewScanner(pluginRead)
		for sc.Scan() {
			var in ProtocolMessage
			_ = json.Unmarshal(sc.Bytes(), &in)
			writeMsg(t, pluginWrite, ProtocolMessage{ID: in.ID, OK: false, Error: "boom"})
		}
	}()
	sup := NewGoModuleSupervisor(nil)
	sup.AttachSession("hello", sess, nil)
	resp, err := sup.CallTool(context.Background(), "hello", "echo", map[string]any{"text": "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.OK || resp.Error != "boom" {
		t.Fatalf("%+v", resp)
	}
}

func TestExtractSDKWritesModule(t *testing.T) {
	dir, err := ExtractSDK(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	blob, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(blob, []byte("module github.com/RapidAI/maclaw-plugin-sdk\n")) {
		t.Fatalf("go.mod %s", blob)
	}
	src, err := os.ReadFile(filepath.Join(dir, "plugin", "serve.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(src, []byte("func Serve(")) {
		t.Fatal("extracted SDK missing Serve")
	}
}

func TestManifestGoModuleRules(t *testing.T) {
	if _, err := ParseManifestBytes([]byte("name: hello\ntype: go_module\n")); err == nil {
		t.Fatal("missing manifest_version must fail")
	}
	bad := "name: hello\nmanifest_version: 1\ntype: go_module\npermissions: [root]\ngo_module: {}\n"
	if _, err := ParseManifestBytes([]byte(bad)); err == nil {
		t.Fatal("unknown permission must fail")
	}
	ok, err := ParseManifestBytes([]byte(goModuleYAML("hello")))
	if err != nil {
		t.Fatal(err)
	}
	if ok.SDKAPI != "v1" || ok.GoModule == nil || ok.GoModule.ToolTimeoutSec != 30 {
		t.Fatalf("%+v %+v", ok, ok.GoModule)
	}
}

func TestUnresolvedSettingFailsClosed(t *testing.T) {
	root := writeModule(t, "module example.com/hello\n\ngo 1.22\n", "main.go", "package main\nfunc main() {}\n")
	yaml := goModuleYAML("hello") + "settings:\n  token: ${TOKEN}\n"
	mustWrite(t, filepath.Join(root, "plugin.yaml"), yaml)
	if err := WriteModuleState(root, ModuleState{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	fake := &fakeGo{}
	sup := NewGoModuleSupervisor(&TrustStore{filePath: filepath.Join(t.TempDir(), "t.json"), trusted: map[string]bool{}})
	sup.SetGoRunner(fake)
	res, err := sup.Ensure(context.Background(), root, "user")
	if err == nil || !strings.Contains(err.Error(), "unresolved") {
		t.Fatalf("err %v status %s", err, res.Status)
	}
	if fake.looks != 0 || fake.builds != 0 {
		t.Fatal("unresolved setting reached the toolchain")
	}
}

type fakeGo struct {
	builds  int
	looks   int
	version string
	env     []string
}

func (f *fakeGo) LookPath() (string, error) {
	f.looks++
	return "go", nil
}

func (f *fakeGo) Version(context.Context) (string, error) {
	if f.version == "" {
		return "go version go1.26.0 windows/amd64", nil
	}
	return f.version, nil
}

func (f *fakeGo) Build(_ context.Context, req BuildRequest) error {
	f.builds++
	f.env = append([]string(nil), req.Env...)
	return os.WriteFile(req.Out, []byte("built"), 0o755)
}

func writeModule(t *testing.T, mod, name, body string) string {
	t.Helper()
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "go.mod"), mod)
	mustWrite(t, filepath.Join(root, name), body)
	return root
}

func goModuleYAML(name string) string {
	return "name: " + name + "\nmanifest_version: 1\ntype: go_module\ngo_module:\n  module: example.com/hello\n  entry: .\n  go: \"1.22\"\n"
}

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeMsg(t *testing.T, w io.Writer, msg ProtocolMessage) {
	t.Helper()
	blob, err := json.Marshal(msg)
	if err != nil {
		t.Error(err)
		return
	}
	if _, err := w.Write(append(blob, '\n')); err != nil {
		t.Error(err)
	}
}

func boolPtr(v bool) *bool { return &v }

type scriptedSidecar struct {
	t *testing.T
}

func newScriptedSidecar(t *testing.T) *scriptedSidecar { return &scriptedSidecar{t: t} }

func (s *scriptedSidecar) spawn(_ context.Context, _, _ string, _ []string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, error) {
	hostRead, pluginWrite := io.Pipe()
	pluginRead, hostWrite := io.Pipe()
	go func() {
		sc := bufio.NewScanner(pluginRead)
		for sc.Scan() {
			var msg ProtocolMessage
			if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
				return
			}
			switch msg.Method {
			case "list_tools":
				writeMsg(s.t, pluginWrite, ProtocolMessage{ID: msg.ID, OK: true, Tools: []ToolInfo{{Name: "echo", Description: "echo"}}})
			case "health":
				writeMsg(s.t, pluginWrite, ProtocolMessage{ID: msg.ID, OK: true, Status: "healthy"})
			default:
				writeMsg(s.t, pluginWrite, ProtocolMessage{ID: msg.ID, OK: true})
			}
		}
	}()
	return nil, hostWrite, hostRead, nil
}

func TestLiveToolsKeepsPluginOrder(t *testing.T) {
	supervisor := NewGoModuleSupervisor(nil)
	supervisor.live["zeta"] = &LivePlugin{Name: "zeta", Tools: []ToolInfo{{Name: "echo"}}}
	supervisor.live["alpha"] = &LivePlugin{Name: "alpha", Tools: []ToolInfo{{Name: "ping"}, {Name: "pong"}}}
	got := supervisor.LiveTools()
	if len(got) != 3 || got[0].PluginID != "alpha" || got[0].Tool.Name != "ping" || got[1].Tool.Name != "pong" || got[2].PluginID != "zeta" {
		t.Fatalf("live tools=%#v", got)
	}
}

// silence unused import if a platform drops sync
var _ = sync.Mutex{}
