package plugin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
				Root:   root,
				Spec:   &GoModuleSpec{Module: "example.com/hello", Entry: ".", Go: "1.22"},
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
	fp := filepath.Join(t.TempDir(), "plugin_trust.db")
	ts := &TrustStore{trusted: map[string]bool{"hello": true}, filePath: fp}
	ts.GrantLocal("project", "hello", "hash-a", []string{"tool.deny"})
	if ts.GoModuleTrusted("project", "hello", "hash-b") {
		t.Fatal("different hash must not be trusted")
	}
	if !ts.GoModuleTrusted("project", "hello", "hash-a") {
		t.Fatal("matching hash must be trusted")
	}
	reloaded := OpenTrustStore(fp)
	rec, ok := reloaded.Record("project", "hello", "hash-a")
	if !ok || rec.Channel != "local" {
		t.Fatalf("reloaded local record %+v ok=%v", rec, ok)
	}
	if _, ok := reloaded.NamedRecord("user", "paid"); ok {
		t.Fatal("local grant wrote catalog")
	}
	ts.GrantCatalog("user", "paid", "hash-c", []string{"prompt.append"})
	reloaded2 := OpenTrustStore(fp)
	catRec, ok := reloaded2.Record("user", "paid", "hash-c")
	if !ok || catRec.Channel != "catalog" {
		t.Fatalf("catalog grant missing: %+v ok=%v", catRec, ok)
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

func TestUIReadyRefusalLogsProtocolErrorAndStaysUp(t *testing.T) {
	root := t.TempDir()
	logs := t.TempDir()
	pluginLogDirOverride = logs
	pluginLogForce = true
	t.Cleanup(func() {
		pluginLogForce = false
		pluginLogDirOverride = ""
	})

	var pluginWrite io.WriteCloser
	var hostWrite io.WriteCloser
	t.Cleanup(func() {
		if hostWrite != nil {
			_ = hostWrite.Close()
		}
		if pluginWrite != nil {
			_ = pluginWrite.Close()
		}
	})
	sup := NewGoModuleSupervisor(nil)
	var noteMu sync.Mutex
	var notedPorts []int
	sup.SetUIPortNotify(func(name, scope string, port int) {
		_, _, got, ok := sup.LiveProcess(name)
		if !ok || got != port || name != "hello" || scope != "user" {
			t.Errorf("notify name=%s scope=%s port=%d live=%d ok=%v", name, scope, port, got, ok)
		}
		noteMu.Lock()
		notedPorts = append(notedPorts, port)
		noteMu.Unlock()
	})
	sup.spawn = func(_ context.Context, _, _ string, _ []string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, error) {
		hostRead, pluginOut := io.Pipe()
		pluginRead, toPlugin := io.Pipe()
		pluginWrite = pluginOut
		hostWrite = toPlugin
		go func() {
			for _, line := range []string{
				`{"id":"ui-url","method":"ui_ready","port":9,"url":"http://evil.example"}`,
				`{"id":"ui-url-again","method":"ui_ready","port":9,"url":"http://evil.example/again"}`,
				`{"id":"ui-port","method":"ui_ready","port":0}`,
				`{"id":"ui-addr","method":"ui_ready","port":80,"addr":"10.1.2.3"}`,
				`{"id":"ui-bad","method":"ui_ready","port":"nope","url":{"h":"evil.example"}}`,
				`{"id":"ui-bad-again","method":"ui_ready","port":true}`,
				`{"id":"ui-ok","method":"ui_ready","port":43123}`,
				`{"id":"ui-late","method":"ui_ready","port":70000}`,
			} {
				if _, err := io.WriteString(pluginOut, line+"\n"); err != nil {
					return
				}
			}
			sc := bufio.NewScanner(pluginRead)
			for sc.Scan() {
				var msg ProtocolMessage
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					return
				}
				writeMsg(t, pluginOut, ProtocolMessage{ID: msg.ID, OK: true, Tools: []ToolInfo{{Name: "echo"}}, Status: "healthy"})
			}
		}()
		return nil, toPlugin, hostRead, nil
	}

	lp, err := sup.spawnBinary(context.Background(), root, "user", &PluginManifest{Name: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if lp != nil && lp.kill != nil {
			lp.kill()
		}
	})
	if lp.Session == nil || lp.Session.Closed() {
		t.Fatal("refused ui_ready closed the session")
	}
	if lp.UIPort != 43123 {
		t.Fatalf("mounted port %d", lp.UIPort)
	}
	noteMu.Lock()
	if len(notedPorts) != 0 {
		t.Fatalf("ui_ready before publish notified %#v", notedPorts)
	}
	noteMu.Unlock()
	sup.mu.Lock()
	sup.live["hello"] = lp
	sup.mu.Unlock()
	stopRead := make(chan struct{})
	var stopOnce sync.Once
	stop := func() { stopOnce.Do(func() { close(stopRead) }) }
	t.Cleanup(stop)
	go func() {
		for {
			select {
			case <-stopRead:
				return
			default:
				sup.LiveProcess("hello")
				runtime.Gosched()
			}
		}
	}()
	if _, err := io.WriteString(pluginWrite, `{"method":"ui_ready","port":43124}`+"\n"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		noteMu.Lock()
		n := len(notedPorts)
		noteMu.Unlock()
		_, _, got, ok := sup.LiveProcess("hello")
		if n == 1 && ok && got == 43124 {
			break
		}
		if time.Now().After(deadline) {
			noteMu.Lock()
			gotNotes := append([]int(nil), notedPorts...)
			noteMu.Unlock()
			t.Fatalf("live port %d ok %v notes %v", got, ok, gotNotes)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := io.WriteString(pluginWrite, `{"method":"ui_ready","port":43124}`+"\n"); err != nil {
		t.Fatal(err)
	}
	stop()
	st, err := ReadModuleState(root)
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != "" || st.LastError != "" {
		t.Fatalf("refusal rewrote state: %+v", st)
	}
	resp, err := lp.Session.Request(context.Background(), ProtocolMessage{ID: "h", Method: "health"})
	if err != nil || !resp.OK || lp.Session.Closed() {
		t.Fatalf("session died after refused ui_ready: %+v err %v closed %v", resp, err, lp.Session.Closed())
	}
	noteMu.Lock()
	gotNotes := append([]int(nil), notedPorts...)
	noteMu.Unlock()
	if len(gotNotes) != 1 || gotNotes[0] != 43124 {
		t.Fatalf("port notify %#v", gotNotes)
	}

	detail := mustReadLog(t, filepath.Join(root, "logs", "sidecar.log"))
	host := mustReadLog(t, filepath.Join(logs, "plugins", "user-hello.log"))
	for _, body := range []string{detail, host} {
		if strings.Count(body, "ui_ready refused: url or addr") != 1 {
			t.Fatalf("url/addr protocol lines: %s", body)
		}
		if strings.Count(body, "ui_ready refused: port") != 1 {
			t.Fatalf("port protocol line: %s", body)
		}
		if strings.Count(body, uiReadyRefusedMalformed) != 1 {
			t.Fatalf("malformed protocol line: %s", body)
		}
		for _, hidden := range []string{"evil.example", "10.1.2.3"} {
			if strings.Contains(body, hidden) {
				t.Fatalf("protocol line echoed %s: %s", hidden, body)
			}
		}
	}
	if tail := TailLog(root); !strings.Contains(tail, "ui_ready refused: port") {
		t.Fatalf("tail %q", tail)
	}
}

func TestUIReadyMalformedStaysUpOtherDecodeKills(t *testing.T) {
	hostRead, pluginWrite := io.Pipe()
	killed := make(chan string, 1)
	var notes []string
	var port int
	NewSession(hostRead, io.Discard, func(reason string) { killed <- reason }, func(p int) { port = p }, func(reason string) {
		notes = append(notes, reason)
	})
	go func() {
		for _, line := range []string{
			`{"method":"ui_ready","port":"nope","url":{"h":"secret.example"}}`,
			`{"method":"ui_ready","port":43123}`,
			`{"method":"health","ok":"no"}`,
		} {
			if _, err := io.WriteString(pluginWrite, line+"\n"); err != nil {
				return
			}
		}
	}()
	select {
	case reason := <-killed:
		if !strings.Contains(reason, "JSON decode") {
			t.Fatal(reason)
		}
		if strings.Contains(reason, "secret.example") {
			t.Fatal(reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("non-ui_ready decode error did not kill the session")
	}
	if port != 43123 {
		t.Fatalf("port %d", port)
	}
	if len(notes) != 1 || notes[0] != uiReadyRefusedMalformed || strings.Contains(notes[0], "secret.example") {
		t.Fatalf("notes %v", notes)
	}
}

func TestUIReadyNotifiesAfterPublish(t *testing.T) {
	root, trust, fake := installTrustedHello(t)
	sup := NewGoModuleSupervisor(trust)
	sup.SetGoRunner(fake)
	var noteMu sync.Mutex
	var noted []int
	sup.SetUIPortNotify(func(name, scope string, port int) {
		// A publish notify (port != 0) names a live plugin with the
		// announced port. A drop notify (port == 0) fires after the plugin
		// left the live map — StopAll's cleanup does exactly that, so
		// ok=false is the expected shape there, not an error.
		if port != 0 {
			_, _, got, ok := sup.LiveProcess(name)
			if !ok || got != port || name != "hello" || scope != "user" {
				t.Errorf("notify name=%s scope=%s port=%d live=%d ok=%v", name, scope, port, got, ok)
			}
		}
		noteMu.Lock()
		noted = append(noted, port)
		noteMu.Unlock()
	})
	sup.spawn = func(_ context.Context, _, _ string, _ []string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, error) {
		hostRead, pluginWrite := io.Pipe()
		pluginRead, hostWrite := io.Pipe()
		go func() {
			if _, err := io.WriteString(pluginWrite, `{"method":"ui_ready","port":43123}`+"\n"); err != nil {
				return
			}
			sc := bufio.NewScanner(pluginRead)
			for sc.Scan() {
				var msg ProtocolMessage
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					return
				}
				writeMsg(t, pluginWrite, ProtocolMessage{ID: msg.ID, OK: true, Tools: []ToolInfo{{Name: "echo"}}, Status: "healthy"})
			}
		}()
		return nil, hostWrite, hostRead, nil
	}
	res, err := sup.Ensure(context.Background(), root, "user")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sup.StopAll)
	if res.Status != StatusRunning {
		t.Fatalf("status %s", res.Status)
	}
	_, _, port, ok := sup.LiveProcess("hello")
	if !ok || port != 43123 {
		t.Fatalf("live port %d ok %v", port, ok)
	}
	noteMu.Lock()
	got := append([]int(nil), noted...)
	noteMu.Unlock()
	if len(got) != 1 || got[0] != 43123 {
		t.Fatalf("publish notify %#v", got)
	}
}

func TestUIReadySpawnFailureDropsPreview(t *testing.T) {
	root, trust, fake := installTrustedHello(t)
	sup := NewGoModuleSupervisor(trust)
	sup.SetGoRunner(fake)
	var noteMu sync.Mutex
	var noted []int
	sup.SetUIPortNotify(func(name, scope string, port int) {
		if _, _, _, ok := sup.LiveProcess(name); ok || port != 0 || name != "hello" || scope != "user" {
			t.Errorf("notify name=%s scope=%s port=%d", name, scope, port)
		}
		noteMu.Lock()
		noted = append(noted, port)
		noteMu.Unlock()
	})
	sup.spawn = func(context.Context, string, string, []string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, error) {
		return nil, nil, nil, os.ErrInvalid
	}
	if _, err := sup.Ensure(context.Background(), root, "user"); err == nil {
		t.Fatal("spawn failure was ignored")
	}
	if sup.Running("hello") {
		t.Fatal("failed spawn stayed live")
	}
	noteMu.Lock()
	got := append([]int(nil), noted...)
	noteMu.Unlock()
	if len(got) != 1 || got[0] != 0 {
		t.Fatalf("drop notify %#v", got)
	}
}

func TestUIReadyHealthStopDropsPreview(t *testing.T) {
	root, sup, _, _ := startTrustedHello(t)
	t.Cleanup(sup.StopAll)
	lp := livePlugin(sup, "hello")
	if lp == nil {
		t.Fatal("missing process")
	}
	var noteMu sync.Mutex
	var noted []int
	sup.SetUIPortNotify(func(name, scope string, port int) {
		if _, _, _, ok := sup.LiveProcess(name); ok || port != 0 || name != "hello" || scope != "user" {
			t.Errorf("notify name=%s scope=%s port=%d", name, scope, port)
		}
		noteMu.Lock()
		noted = append(noted, port)
		noteMu.Unlock()
	})
	sup.retireUnhealthy(lp, "health failed")
	if sup.Running("hello") {
		t.Fatal("unhealthy process stayed live")
	}
	st, err := ReadModuleState(root)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.Status != StatusUnhealthy || st.LastError != "health failed" {
		t.Fatalf("state %+v", st)
	}
	noteMu.Lock()
	got := append([]int(nil), noted...)
	noteMu.Unlock()
	if len(got) != 1 || got[0] != 0 {
		t.Fatalf("health notify %#v", got)
	}
	sup.retireUnhealthy(lp, "health failed")
	noteMu.Lock()
	got = append([]int(nil), noted...)
	noteMu.Unlock()
	if len(got) != 1 {
		t.Fatalf("second retire notified %#v", got)
	}
}

func TestUIReadyHealthStopLeavesReplacement(t *testing.T) {
	root, sup, _, _ := startTrustedHello(t)
	old := livePlugin(sup, "hello")
	if old == nil {
		t.Fatal("missing process")
	}
	t.Cleanup(func() {
		if old.kill != nil {
			old.kill()
		}
		sup.StopAll()
	})
	newer := &LivePlugin{Name: "hello", scope: "user", Root: root}
	sup.mu.Lock()
	sup.live["hello"] = newer
	sup.mu.Unlock()
	var noted []int
	sup.SetUIPortNotify(func(name, scope string, port int) {
		noted = append(noted, port)
	})
	sup.retireUnhealthy(old, "health failed")
	if livePlugin(sup, "hello") != newer || !sup.Running("hello") {
		t.Fatal("replacement was removed")
	}
	select {
	case <-old.done:
	default:
		t.Fatal("replaced process kept running")
	}
	st, err := ReadModuleState(root)
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != StatusRunning || st.LastError != "" {
		t.Fatalf("replacement state %+v", st)
	}
	if len(noted) != 0 {
		t.Fatalf("replacement notified %#v", noted)
	}
}

func TestUIReadyProtocolKillDropsPreview(t *testing.T) {
	root, trust, fake := installTrustedHello(t)
	sup := NewGoModuleSupervisor(trust)
	sup.SetGoRunner(fake)
	var pluginWrite io.WriteCloser
	t.Cleanup(func() {
		if pluginWrite != nil {
			_ = pluginWrite.Close()
		}
	})
	sup.spawn = func(_ context.Context, _, _ string, _ []string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, error) {
		hostRead, pluginOut := io.Pipe()
		pluginRead, hostWrite := io.Pipe()
		pluginWrite = pluginOut
		go func() {
			sc := bufio.NewScanner(pluginRead)
			for sc.Scan() {
				var msg ProtocolMessage
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					return
				}
				writeMsg(t, pluginOut, ProtocolMessage{ID: msg.ID, OK: true, Tools: []ToolInfo{{Name: "echo"}}, Status: "healthy"})
			}
		}()
		return nil, hostWrite, hostRead, nil
	}
	if _, err := sup.Ensure(context.Background(), root, "user"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sup.StopAll)
	var noteMu sync.Mutex
	var noted []int
	sup.SetUIPortNotify(func(name, scope string, port int) {
		if _, _, _, ok := sup.LiveProcess(name); ok || port != 0 || name != "hello" || scope != "user" {
			t.Errorf("notify name=%s scope=%s port=%d", name, scope, port)
		}
		noteMu.Lock()
		noted = append(noted, port)
		noteMu.Unlock()
	})
	if _, err := io.WriteString(pluginWrite, "not json\n"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for sup.Running("hello") {
		if time.Now().After(deadline) {
			t.Fatal("protocol kill left the process live")
		}
		time.Sleep(5 * time.Millisecond)
	}
	st, err := ReadModuleState(root)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.Status != StatusUnhealthy || st.LastError != "stdout line is not JSON" {
		t.Fatalf("state %+v", st)
	}
	if tools := sup.Tools("hello"); len(tools) != 0 {
		t.Fatalf("dead process kept tools %#v", tools)
	}
	noteMu.Lock()
	got := append([]int(nil), noted...)
	noteMu.Unlock()
	if len(got) != 1 || got[0] != 0 {
		t.Fatalf("protocol notify %#v", got)
	}
}

func TestUIReadyPoisonStdoutAfterListLeavesUnhealthy(t *testing.T) {
	root, trust, fake := installTrustedHello(t)
	sup := NewGoModuleSupervisor(trust)
	sup.SetGoRunner(fake)
	var noteMu sync.Mutex
	var noted []int
	sup.SetUIPortNotify(func(name, scope string, port int) {
		if _, _, _, ok := sup.LiveProcess(name); ok || port != 0 || name != "hello" || scope != "user" {
			t.Errorf("notify name=%s scope=%s port=%d", name, scope, port)
		}
		noteMu.Lock()
		noted = append(noted, port)
		noteMu.Unlock()
	})
	sup.spawn = func(_ context.Context, _, _ string, _ []string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, error) {
		hostRead, pluginWrite := io.Pipe()
		pluginRead, hostWrite := io.Pipe()
		go func() {
			sc := bufio.NewScanner(pluginRead)
			for sc.Scan() {
				var msg ProtocolMessage
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					return
				}
				writeMsg(t, pluginWrite, ProtocolMessage{ID: msg.ID, OK: true, Tools: []ToolInfo{{Name: "echo"}}})
				if msg.Method == "list_tools" {
					_, _ = io.WriteString(pluginWrite, "not json\n")
				}
			}
		}()
		return nil, hostWrite, hostRead, nil
	}
	_, _ = sup.Ensure(context.Background(), root, "user")
	t.Cleanup(sup.StopAll)
	deadline := time.Now().Add(2 * time.Second)
	for {
		st, err := ReadModuleState(root)
		noteMu.Lock()
		got := append([]int(nil), noted...)
		noteMu.Unlock()
		if err == nil && !sup.Running("hello") && st.Enabled && st.Status == StatusUnhealthy &&
			st.LastError == "stdout line is not JSON" && len(got) == 1 && got[0] == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("running=%v state=%+v notify=%v err=%v", sup.Running("hello"), st, got, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestUIReadyCallTimeoutDropsPreview(t *testing.T) {
	root, trust, fake := installTrustedHello(t)
	sup := NewGoModuleSupervisor(trust)
	sup.SetGoRunner(fake)
	sup.spawn = func(_ context.Context, _, _ string, _ []string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, error) {
		hostRead, pluginWrite := io.Pipe()
		pluginRead, hostWrite := io.Pipe()
		go func() {
			sc := bufio.NewScanner(pluginRead)
			for sc.Scan() {
				var msg ProtocolMessage
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					return
				}
				if msg.Method == "call_tool" {
					continue
				}
				writeMsg(t, pluginWrite, ProtocolMessage{ID: msg.ID, OK: true, Tools: []ToolInfo{{Name: "echo"}}, Status: "healthy"})
			}
		}()
		return nil, hostWrite, hostRead, nil
	}
	if _, err := sup.Ensure(context.Background(), root, "user"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sup.StopAll)
	var noteMu sync.Mutex
	var noted []int
	sup.SetUIPortNotify(func(name, scope string, port int) {
		if _, _, _, ok := sup.LiveProcess(name); ok || port != 0 || name != "hello" || scope != "user" {
			t.Errorf("notify name=%s scope=%s port=%d", name, scope, port)
		}
		noteMu.Lock()
		noted = append(noted, port)
		noteMu.Unlock()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := sup.CallTool(ctx, "hello", "echo", nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout err %v", err)
	}
	if sup.Running("hello") {
		t.Fatal("timed out process stayed live")
	}
	st, err := ReadModuleState(root)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.Status != StatusUnhealthy || st.LastError != callTimedOutError {
		t.Fatalf("state %+v", st)
	}
	noteMu.Lock()
	got := append([]int(nil), noted...)
	noteMu.Unlock()
	if len(got) != 1 || got[0] != 0 {
		t.Fatalf("timeout notify %#v", got)
	}
}

func TestUIReadyCrashRestartDropsStalePort(t *testing.T) {
	root, trust, fake := installTrustedHello(t)
	sup := NewGoModuleSupervisor(trust)
	sup.SetGoRunner(fake)
	var noteMu sync.Mutex
	var noted []int
	sup.SetUIPortNotify(func(name, scope string, port int) {
		_, _, got, ok := sup.LiveProcess(name)
		if name != "hello" || scope != "user" || (port == 0 && ok) || (port != 0 && (!ok || got != port)) {
			t.Errorf("notify name=%s scope=%s port=%d live=%d ok=%v", name, scope, port, got, ok)
		}
		noteMu.Lock()
		noted = append(noted, port)
		noteMu.Unlock()
	})
	var spawns int
	sup.spawn = func(_ context.Context, _, _ string, _ []string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, error) {
		spawns++
		port := 43123
		if spawns > 1 {
			port = 43124
		}
		hostRead, pluginWrite := io.Pipe()
		pluginRead, hostWrite := io.Pipe()
		go func() {
			line := `{"method":"ui_ready","port":43123}`
			if port == 43124 {
				line = `{"method":"ui_ready","port":43124}`
			}
			if _, err := io.WriteString(pluginWrite, line+"\n"); err != nil {
				return
			}
			sc := bufio.NewScanner(pluginRead)
			for sc.Scan() {
				var msg ProtocolMessage
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					return
				}
				writeMsg(t, pluginWrite, ProtocolMessage{ID: msg.ID, OK: true, Tools: []ToolInfo{{Name: "echo"}}, Status: "healthy"})
			}
		}()
		return nil, hostWrite, hostRead, nil
	}
	if _, err := sup.Ensure(context.Background(), root, "user"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sup.StopAll)
	lp := livePlugin(sup, "hello")
	if lp == nil || lp.UIPort != 43123 {
		t.Fatalf("first port %+v", lp)
	}
	sup.onProcessExit(lp)
	if spawns != 2 || !sup.Running("hello") {
		t.Fatalf("restart spawns=%d running=%v", spawns, sup.Running("hello"))
	}
	_, _, port, ok := sup.LiveProcess("hello")
	if !ok || port != 43124 {
		t.Fatalf("restart port %d ok %v", port, ok)
	}
	st, err := ReadModuleState(root)
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != StatusRunning || st.LastError != "" {
		t.Fatalf("restart state %+v", st)
	}
	noteMu.Lock()
	got := append([]int(nil), noted...)
	noteMu.Unlock()
	if len(got) != 3 || got[0] != 43123 || got[1] != 0 || got[2] != 43124 {
		t.Fatalf("restart notify %#v", got)
	}
}

func TestUIReadyCrashLatchDropsPreview(t *testing.T) {
	root, sup, peer, _ := startTrustedHello(t)
	t.Cleanup(sup.StopAll)
	var noteMu sync.Mutex
	var noted []int
	sup.SetUIPortNotify(func(name, scope string, port int) {
		if _, _, _, ok := sup.LiveProcess(name); ok || port != 0 || name != "hello" || scope != "user" {
			t.Errorf("notify name=%s scope=%s port=%d live=%v", name, scope, port, ok)
		}
		noteMu.Lock()
		noted = append(noted, port)
		noteMu.Unlock()
	})
	for i := 0; i < crashRestartLimit; i++ {
		lp := livePlugin(sup, "hello")
		if lp == nil {
			t.Fatalf("restart %d has no process", i+1)
		}
		sup.onProcessExit(lp)
	}
	noteMu.Lock()
	if len(noted) != 0 {
		t.Fatalf("restart without a port notified %#v", noted)
	}
	noteMu.Unlock()
	sup.onProcessExit(livePlugin(sup, "hello"))
	if sup.Running("hello") || peer.spawns != 1+crashRestartLimit {
		t.Fatalf("latch spawns=%d running=%v", peer.spawns, sup.Running("hello"))
	}
	st, err := ReadModuleState(root)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.Status != StatusUnhealthy || st.LastError != pluginCrashedError {
		t.Fatalf("state %+v", st)
	}
	noteMu.Lock()
	got := append([]int(nil), noted...)
	noteMu.Unlock()
	if len(got) != 1 || got[0] != 0 {
		t.Fatalf("latch notify %#v", got)
	}
}

func TestHealthyObserversSkipUnsubscribedAndStopped(t *testing.T) {
	sup := NewGoModuleSupervisor(nil)
	sup.AttachSession("sub", &Session{}, nil)
	sup.SetObserverHooks("sub", []string{" pre_tool_call "})
	sup.AttachSession("postonly", &Session{}, nil)
	sup.SetObserverHooks("postonly", []string{"post_tool_call"})
	sup.AttachSession("dead", &Session{}, nil)
	sup.SetObserverHooks("dead", []string{"pre_tool_call"})
	sup.mu.Lock()
	sup.live["dead"].done = make(chan struct{})
	close(sup.live["dead"].done)
	sup.mu.Unlock()
	sup.AttachSession("nosess", nil, []ToolInfo{{Name: "echo"}})
	sup.SetObserverHooks("nosess", []string{"pre_tool_call"})
	got := sup.HealthyObservers("pre_tool_call")
	if len(got) != 1 || got[0] != "sub" {
		t.Fatalf("observers=%v", got)
	}
	if again := sup.HealthyObservers("post_tool_call"); len(again) != 1 || again[0] != "postonly" {
		t.Fatalf("post observers=%v", again)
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
	t      *testing.T
	spawns int
}

func newScriptedSidecar(t *testing.T) *scriptedSidecar { return &scriptedSidecar{t: t} }

func (s *scriptedSidecar) spawn(_ context.Context, _, _ string, _ []string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, error) {
	s.spawns++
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

func TestGoModuleCrashRestartBudget(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	sup := NewGoModuleSupervisor(nil)
	sup.clock = func() time.Time { return now }

	sup.mu.Lock()
	if !sup.takeCrashRestartLocked("slide") || !sup.takeCrashRestartLocked("slide") {
		t.Fatal("spaced crashes were refused")
	}
	now = now.Add(crashRestartWindow + time.Nanosecond)
	if !sup.takeCrashRestartLocked("slide") {
		t.Fatal("crashes older than 10 minutes still counted")
	}
	if len(sup.crashes["slide"]) != 1 {
		t.Fatalf("aged window = %d stamps", len(sup.crashes["slide"]))
	}
	sup.mu.Unlock()

	sup.clearCrashRecovery("slide")
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	now = base
	sup.mu.Lock()
	for i := 0; i < crashRestartLimit; i++ {
		if !sup.takeCrashRestartLocked("hello") {
			t.Fatalf("restart %d refused", i+1)
		}
	}
	now = base.Add(crashRestartWindow)
	if sup.takeCrashRestartLocked("hello") {
		t.Fatal("a crash at exactly 10 minutes restarted past the limit")
	}
	if !sup.crashHold["hello"] {
		t.Fatal("the refused restart did not latch")
	}
	now = base.Add(2 * crashRestartWindow)
	if sup.takeCrashRestartLocked("hello") {
		t.Fatal("the latch expired without an enable or rebuild")
	}
	sup.mu.Unlock()

	sup.clearCrashRecovery("hello")
	sup.mu.Lock()
	if !sup.takeCrashRestartLocked("hello") {
		t.Fatal("enable or rebuild did not clear the latch")
	}
	sup.mu.Unlock()
}

func TestGoModuleCrashRestartStopsAfterThree(t *testing.T) {
	root, sup, peer, fake := startTrustedHello(t)
	if peer.spawns != 1 || fake.builds != 0 {
		t.Fatalf("spawns=%d builds=%d", peer.spawns, fake.builds)
	}
	stopped := livePlugin(sup, "hello")
	sup.Stop("hello")
	sup.onProcessExit(stopped)
	if peer.spawns != 1 || sup.Running("hello") {
		t.Fatalf("stop restarted the plugin, spawns=%d running=%v", peer.spawns, sup.Running("hello"))
	}
	if _, err := sup.Ensure(context.Background(), root, "user"); err != nil {
		t.Fatal(err)
	}
	if peer.spawns != 2 {
		t.Fatalf("enable spawns=%d", peer.spawns)
	}
	for i := 0; i < crashRestartLimit; i++ {
		lp := livePlugin(sup, "hello")
		if lp == nil {
			t.Fatalf("restart %d has no process", i+1)
		}
		sup.onProcessExit(lp)
		if !sup.Running("hello") || peer.spawns != 3+i {
			t.Fatalf("restart %d running=%v spawns=%d", i+1, sup.Running("hello"), peer.spawns)
		}
	}
	if fake.builds != 0 {
		t.Fatal("crash restart compiled")
	}
	lp := livePlugin(sup, "hello")
	sup.onProcessExit(lp)
	if peer.spawns != 2+crashRestartLimit || sup.Running("hello") {
		t.Fatalf("fourth crash spawns=%d running=%v", peer.spawns, sup.Running("hello"))
	}
	st, err := ReadModuleState(root)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.Status != StatusUnhealthy || st.LastError != pluginCrashedError {
		t.Fatalf("state %+v", st)
	}
	res, err := sup.Ensure(context.Background(), root, "user")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusRunning || peer.spawns != 3+crashRestartLimit {
		t.Fatalf("enable after latch: %+v spawns=%d", res, peer.spawns)
	}
	sup.onProcessExit(livePlugin(sup, "hello"))
	if !sup.Running("hello") || peer.spawns != 4+crashRestartLimit {
		t.Fatalf("restart after enable running=%v spawns=%d", sup.Running("hello"), peer.spawns)
	}
	sup.StopAll()
}

func livePlugin(s *GoModuleSupervisor, name string) *LivePlugin {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.live[name]
}

func installTrustedHello(t *testing.T) (string, *TrustStore, *fakeGo) {
	t.Helper()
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
	if err := writeBuildRecord(root, BuildRecord{Success: true, SourceSHA256: hash, BinarySHA256: binHash, SDKAPI: "v1"}); err != nil {
		t.Fatal(err)
	}
	if err := WriteModuleState(root, ModuleState{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	trust := &TrustStore{trusted: map[string]bool{}, filePath: filepath.Join(t.TempDir(), "trusted.json")}
	trust.GrantLocal("user", "hello", hash, nil)
	fake := &fakeGo{version: "go version go1.26.0 windows/amd64"}
	return root, trust, fake
}

func startTrustedHello(t *testing.T) (string, *GoModuleSupervisor, *scriptedSidecar, *fakeGo) {
	t.Helper()
	root, trust, fake := installTrustedHello(t)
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
	return root, sup, peer, fake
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
