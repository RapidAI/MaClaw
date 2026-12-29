package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSQLiteSettingsDecoupledFromSourceHashAndSecretsRedacted(t *testing.T) {
	root := t.TempDir()
	yamlBody := `manifest_version: 1
name: cfgdemo
version: "1.0.0"
type: go_module
settings:
  greeting: "hi"
settings_schema:
  - key: greeting
    type: string
    title: "Greeting"
    default: "hello"
  - key: retries
    type: number
    title: "Retries"
    default: "3"
  - key: mode
    type: select
    title: "Mode"
    options: ["fast", "accurate"]
    default: "fast"
  - key: api_key
    type: string
    title: "API Key"
    secret: true
go_module:
  module: example.com/cfgdemo
  entry: .
  go: "1.22"
`
	if err := os.WriteFile(filepath.Join(root, "plugin.yaml"), []byte(yamlBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/cfgdemo\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	man, err := ParseManifestFile(filepath.Join(root, "plugin.yaml"))
	if err != nil {
		t.Fatalf("parse manifest: %v", err)
	}

	hashBefore, err := SourceSHA256(root)
	if err != nil {
		t.Fatal(err)
	}

	// Reject invalid select option and non-number.
	if _, _, err := UpdatePluginSettings(root, man, map[string]SettingUpdate{
		"mode": {Value: "invalid"},
	}, 0); err == nil {
		t.Fatal("expected invalid select option to fail")
	}
	if _, _, err := UpdatePluginSettings(root, man, map[string]SettingUpdate{
		"retries": {Value: "not-a-num"},
	}, 0); err == nil {
		t.Fatal("expected invalid number to fail")
	}

	rev, effective, err := UpdatePluginSettings(root, man, map[string]SettingUpdate{
		"greeting": {Value: "hola"},
		"retries":  {Value: "5"},
		"mode":     {Value: "accurate"},
		"api_key":  {Value: "sk-top-secret"},
	}, 0)
	if err != nil {
		t.Fatalf("update settings: %v", err)
	}
	if rev != 1 || effective["greeting"] != "hola" || effective["api_key"] != "sk-top-secret" {
		t.Fatalf("unexpected effective settings rev=%d map=%v", rev, effective)
	}

	// Source hash MUST NOT change when runtime settings are saved in SQLite.
	hashAfter, err := SourceSHA256(root)
	if err != nil {
		t.Fatal(err)
	}
	if hashBefore != hashAfter {
		t.Fatalf("runtime settings changed source_sha256: %s != %s", hashBefore, hashAfter)
	}

	// DescribeSettings must redact secrets while setting HasValue=true.
	desc, err := DescribeSettings(root, "user", man)
	if err != nil {
		t.Fatal(err)
	}
	if desc.Revision != 1 {
		t.Fatalf("expected revision 1, got %d", desc.Revision)
	}
	var secretField SettingFieldView
	for _, f := range desc.Fields {
		if f.Key == "api_key" {
			secretField = f
		}
	}
	if !secretField.Secret || !secretField.HasValue || secretField.Value != "" {
		t.Fatalf("secret field not properly redacted: %+v", secretField)
	}

	// Preserve existing secret when updating another field.
	rev2, effective2, err := UpdatePluginSettings(root, man, map[string]SettingUpdate{
		"greeting": {Value: "bonjour"},
		"api_key":  {Preserve: true},
	}, rev)
	if err != nil {
		t.Fatalf("second update failed: %v", err)
	}
	if rev2 != 2 || effective2["greeting"] != "bonjour" || effective2["api_key"] != "sk-top-secret" {
		t.Fatalf("secret was not preserved: rev=%d eff=%v", rev2, effective2)
	}

	// Stale revision must conflict.
	if _, _, err := UpdatePluginSettings(root, man, map[string]SettingUpdate{
		"greeting": {Value: "stale"},
	}, 1); !errors.Is(err, ErrSettingRevisionConflict) {
		t.Fatalf("expected revision conflict, got %v", err)
	}

	// Verify no JSON persistence files were written at root.
	for _, legacy := range []string{"state.json", "build-record.json"} {
		if _, err := os.Stat(filepath.Join(root, legacy)); !os.IsNotExist(err) {
			t.Fatalf("unexpected legacy json file %s", legacy)
		}
	}
}

func TestSQLitePluginKVAndQuotas(t *testing.T) {
	root := t.TempDir()
	if err := KVSet(root, "alpha:1", []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := KVSet(root, "alpha:2", []byte("two")); err != nil {
		t.Fatal(err)
	}
	if err := KVSet(root, "beta:1", []byte("three")); err != nil {
		t.Fatal(err)
	}
	val, ok, err := KVGet(root, "alpha:1")
	if err != nil || !ok || string(val) != "one" {
		t.Fatalf("KVGet got (%q, %v, %v)", val, ok, err)
	}
	keys, err := KVList(root, "alpha:", 10)
	if err != nil || len(keys) != 2 || keys[0] != "alpha:1" || keys[1] != "alpha:2" {
		t.Fatalf("KVList got (%v, %v)", keys, err)
	}
	if err := KVDelete(root, "alpha:1"); err != nil {
		t.Fatal(err)
	}
	_, ok, err = KVGet(root, "alpha:1")
	if err != nil || ok {
		t.Fatalf("expected deleted key absent, got ok=%v err=%v", ok, err)
	}
	oversized := make([]byte, pluginKVMaxValueSize+1)
	if err := KVSet(root, "huge", oversized); !errors.Is(err, ErrKVQuotaExceeded) {
		t.Fatalf("expected quota error, got %v", err)
	}
}

func TestBidirectionalHostCallCommandsProgressCancelAndHooks(t *testing.T) {
	root := t.TempDir()
	hostToChildR, hostToChildW := io.Pipe()
	childToHostR, childToHostW := io.Pipe()

	var (
		notifiedTitle string
		injectedText  string
		canceledID    string
		mu            sync.Mutex
	)

	sup := NewGoModuleSupervisor(nil)
	sup.SetHostServices(HostServiceCallbacks{
		Notify: func(_, _, title, _ string) {
			mu.Lock()
			notifiedTitle = title
			mu.Unlock()
		},
		SessionInfo: func(sessionID string) HostSessionInfo {
			return HostSessionInfo{SessionID: sessionID, Workspace: "/ws/demo", ProjectDir: "/ws/demo"}
		},
		InjectContext: func(_, _, text string) error {
			mu.Lock()
			injectedText = text
			mu.Unlock()
			return nil
		},
	})

	sess := NewSession(childToHostR, hostToChildW, func(reason string) {
		t.Errorf("unexpected kill: %s", reason)
	}, nil)
	defer func() {
		_ = childToHostW.Close()
		_ = hostToChildW.Close()
		<-sess.closed
		_ = hostToChildR.Close()
		_ = childToHostR.Close()
	}()
	lp := &LivePlugin{
		Name: "demo",
		Root: root,
		Tools: []ToolInfo{{
			Name:     "work",
			Required: []string{"item"},
		}},
		Commands: []CommandInfo{{
			Name:        "ping",
			Description: "Say pong",
			InputHint:   "<msg>",
		}},
		Grants:   []string{"tool.deny", "tool.rewrite_result", "turn.steer", "session.context"},
		Session:  sess,
		progress: map[string]func(string, int){},
	}
	sess.SetHostCallHandler(func(_ context.Context, req ProtocolMessage) ProtocolMessage {
		return sup.handleHostCall(lp, req)
	})
	sess.SetProgressHandler(func(callID, text string, percent int) {
		lp.progressMu.Lock()
		cb := lp.progress[callID]
		lp.progressMu.Unlock()
		if cb != nil {
			cb(text, percent)
		}
	})
	sup.mu.Lock()
	sup.live["demo"] = lp
	sup.mu.Unlock()

	// Simulated sidecar speaking the upgraded bidirectional NDJSON protocol.
	var childWriteMu sync.Mutex
	childWrite := func(m ProtocolMessage) {
		blob, _ := json.Marshal(m)
		childWriteMu.Lock()
		_, _ = childToHostW.Write(append(blob, '\n'))
		childWriteMu.Unlock()
	}
	hostRespCh := make(chan ProtocolMessage, 8)
	go func() {
		dec := json.NewDecoder(hostToChildR)
		for {
			var msg ProtocolMessage
			if err := dec.Decode(&msg); err != nil {
				return
			}
			if msg.Method == "" {
				hostRespCh <- msg
				continue
			}
			switch msg.Method {
			case "run_command":
				childWrite(ProtocolMessage{ID: msg.ID, OK: true, Text: "pong:" + msg.Text})
			case "config_changed":
				childWrite(ProtocolMessage{ID: msg.ID, OK: true})
			case "hook_decide":
				if msg.Args["risky"] == true {
					childWrite(ProtocolMessage{ID: msg.ID, OK: true, Decision: "ask", Reason: "confirm risky op"})
				} else {
					childWrite(ProtocolMessage{ID: msg.ID, OK: true, Decision: "allow"})
				}
			case "hook_rewrite_result":
				childWrite(ProtocolMessage{ID: msg.ID, OK: true, Text: "clean:" + msg.Text, AdditionalContext: "extra fact"})
			case "hook_turn_stopping":
				childWrite(ProtocolMessage{ID: msg.ID, OK: true, Steer: true, Text: "double check tests"})
			case "cancel_call":
				mu.Lock()
				canceledID = msg.CallID
				mu.Unlock()
				childWrite(ProtocolMessage{ID: msg.ID, OK: true})
			case "call_tool":
				if msg.Args["hang"] == true {
					// Wait to let caller cancel cleanly.
					continue
				}
				go func(msg ProtocolMessage) {
					childWrite(ProtocolMessage{Method: "tool_progress", CallID: msg.ID, Text: "halfway", Percent: 50})
					// Exercise reverse host_call RPCs inside a tool call!
					childWrite(ProtocolMessage{ID: "hc-1", Method: "host_call", Action: "kv.set", Key: "k", Text: "v"})
					<-hostRespCh
					childWrite(ProtocolMessage{ID: "hc-2", Method: "host_call", Action: "notify", Level: "info", Title: "Done", Text: "ok"})
					<-hostRespCh
					childWrite(ProtocolMessage{ID: "hc-3", Method: "host_call", Action: "inject_context", SessionID: "s1", Text: "remember this"})
					<-hostRespCh
					childWrite(ProtocolMessage{ID: msg.ID, OK: true, Text: "worked"})
				}(msg)
			}
		}
	}()

	// 1. Slash command lookup & execution.
	foundCmd, ok := sup.FindCommand("demo:ping")
	if !ok || foundCmd.PluginID != "demo" || foundCmd.Command.Name != "ping" {
		t.Fatalf("FindCommand failed: %+v ok=%v", foundCmd, ok)
	}
	cmdResp, err := sup.RunCommand(context.Background(), "demo", "ping", "world", "s1", "/ws/demo")
	if err != nil || !cmdResp.OK || cmdResp.Text != "pong:world" {
		t.Fatalf("RunCommand got %+v err=%v", cmdResp, err)
	}

	// 2. Tool call with streaming progress + reverse host RPCs (KV, notify, inject_context).
	var gotProgress []string
	var progMu sync.Mutex
	res, err := sup.CallToolWithOptions(context.Background(), "demo", "work", map[string]any{"item": "x"}, CallToolOptions{
		SessionID: "s1",
		Workspace: "/ws/demo",
		OnProgress: func(text string, _ int) {
			progMu.Lock()
			gotProgress = append(gotProgress, text)
			progMu.Unlock()
		},
	})
	if err != nil || !res.OK || res.Text != "worked" {
		t.Fatalf("CallToolWithOptions got %+v err=%v", res, err)
	}
	time.Sleep(30 * time.Millisecond)
	progMu.Lock()
	if len(gotProgress) == 0 || gotProgress[0] != "halfway" {
		t.Fatalf("expected tool_progress 'halfway', got %v", gotProgress)
	}
	progMu.Unlock()
	kvVal, kvFound, kvErr := KVGet(root, "k")
	if kvErr != nil || !kvFound || string(kvVal) != "v" {
		t.Fatalf("expected SQLite KV 'k'='v', got %q found=%v err=%v", kvVal, kvFound, kvErr)
	}
	mu.Lock()
	if notifiedTitle != "Done" || injectedText != "remember this" {
		t.Fatalf("host RPC callbacks mismatch: title=%q injected=%q", notifiedTitle, injectedText)
	}
	mu.Unlock()

	// 3. DecideFull (ask with args inspection).
	dec, err := sup.DecideFull(context.Background(), "demo", "bash", map[string]any{"risky": true})
	if err != nil || dec.Action != "ask" || !strings.Contains(dec.Reason, "confirm risky op") {
		t.Fatalf("DecideFull got %+v err=%v", dec, err)
	}

	// 4. RewriteResultFull (additional_context).
	rw, err := sup.RewriteResultFull(context.Background(), "demo", "bash", "raw")
	if err != nil || rw.Text != "clean:raw" || rw.AdditionalContext != "extra fact" {
		t.Fatalf("RewriteResultFull got %+v err=%v", rw, err)
	}

	// 5. TurnStopping (turn.steer).
	st, err := sup.TurnStopping(context.Background(), "demo", HookEvent{SessionID: "s1"}, "done")
	if err != nil || !st.Steer || st.Message != "double check tests" {
		t.Fatalf("TurnStopping got %+v err=%v", st, err)
	}

	// 6. PushConfigChanged live without restart.
	if err := sup.PushConfigChanged(context.Background(), "demo", map[string]string{"greeting": "yo"}); err != nil {
		t.Fatalf("PushConfigChanged failed: %v", err)
	}

	// 7. Cooperative cancel_call keeps sidecar running!
	cancelCtx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel()
	}()
	_, err = sup.CallTool(cancelCtx, "demo", "work", map[string]any{"hang": true})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if !sup.Running("demo") {
		t.Fatal("cooperative caller cancel should keep sidecar alive")
	}
	mu.Lock()
	if canceledID == "" {
		t.Fatal("expected cancel_call to be sent to sidecar")
	}
	mu.Unlock()
}

func TestLifecycleInvalidationOnRetireStopScopeAndStopAll(t *testing.T) {
	sup := NewGoModuleSupervisor(nil)
	var mu sync.Mutex
	var events []string
	sup.SetHostServices(HostServiceCallbacks{
		OnLifecycle: func(name string) {
			mu.Lock()
			events = append(events, name)
			mu.Unlock()
		},
	})

	rootA := t.TempDir()
	rootB := t.TempDir()
	rootC := t.TempDir()

	sup.mu.Lock()
	lpA := &LivePlugin{Name: "alpha", Root: rootA, scope: string(ScopeUser), done: make(chan struct{})}
	lpB := &LivePlugin{Name: "beta", Root: rootB, scope: string(ScopeProject), done: make(chan struct{})}
	lpC := &LivePlugin{Name: "gamma", Root: rootC, scope: string(ScopeUser), done: make(chan struct{})}
	sup.live["alpha"] = lpA
	sup.live["beta"] = lpB
	sup.live["gamma"] = lpC
	sup.mu.Unlock()

	sup.retireUnhealthy(lpA, "boom")
	sup.StopScope(string(ScopeProject))
	sup.StopAll()

	mu.Lock()
	defer mu.Unlock()
	joined := strings.Join(events, ",")
	for _, want := range []string{"alpha", "beta", "gamma"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected OnLifecycle to include %q, got %v", want, events)
		}
	}
}

func TestKVListUTF8PrefixBoundaries(t *testing.T) {
	root := t.TempDir()
	for k, v := range map[string]string{
		"配置/a":    "1",
		"配置/中":    "2",
		"配额/x":    "3",
		"ascii:1": "4",
		"ascii:2": "5",
		"ascij:1": "6",
	} {
		if err := KVSet(root, k, []byte(v)); err != nil {
			t.Fatalf("KVSet %q: %v", k, err)
		}
	}
	zhKeys, err := KVList(root, "配置/", 20)
	if err != nil {
		t.Fatalf("KVList zh: %v", err)
	}
	if len(zhKeys) != 2 || zhKeys[0] != "配置/a" || zhKeys[1] != "配置/中" {
		t.Fatalf("unexpected zh KVList: %v", zhKeys)
	}
	asciiKeys, err := KVList(root, "ascii:", 20)
	if err != nil {
		t.Fatalf("KVList ascii: %v", err)
	}
	if len(asciiKeys) != 2 || asciiKeys[0] != "ascii:1" || asciiKeys[1] != "ascii:2" {
		t.Fatalf("unexpected ascii KVList: %v", asciiKeys)
	}
}

func TestTrustStoreTargetedWritesPreserveOtherInstances(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "plugin_trust.db")
	s1 := OpenTrustStore(dbPath)
	s2 := OpenTrustStore(dbPath)

	s1.GrantLocal("user", "alpha", "hash-a", []string{"prompt.append"})
	s2.GrantLocal("user", "beta", "hash-b", []string{"tool.deny"})

	reloaded := OpenTrustStore(dbPath)
	if !reloaded.GoModuleTrusted("user", "alpha", "hash-a") {
		t.Fatal("alpha record was clobbered by s2 targeted write")
	}
	if !reloaded.GoModuleTrusted("user", "beta", "hash-b") {
		t.Fatal("beta record missing after s2 targeted write")
	}

	s1.ForgetGoModule("user", "alpha")
	reloaded2 := OpenTrustStore(dbPath)
	if reloaded2.GoModuleTrusted("user", "alpha", "hash-a") {
		t.Fatal("alpha record should have been deleted")
	}
	if !reloaded2.GoModuleTrusted("user", "beta", "hash-b") {
		t.Fatal("beta record should remain after deleting alpha")
	}
}

func TestClipUTF8BytesPreservesRunes(t *testing.T) {
	s := strings.Repeat("中文", 10) // 60 bytes, 3 bytes per rune
	got := clipUTF8Bytes(s, 7)
	if got != "中文" {
		t.Fatalf("expected 2 intact runes ('中文'), got %q (len=%d)", got, len(got))
	}
	if clipUTF8Bytes("abc", 10) != "abc" {
		t.Fatal("short string should remain unchanged")
	}
	if clipUTF8Bytes("abc", 0) != "" {
		t.Fatal("max<=0 should return empty string")
	}
}

func TestSaveRuntimeSettingsPreserveOnlyKeepsRevision(t *testing.T) {
	root := t.TempDir()
	rev1, err := SaveRuntimeSettings(root, map[string]SettingUpdate{
		"token": {Value: "secret-1", IsSecret: true},
	}, 0)
	if err != nil || rev1 != 1 {
		t.Fatalf("expected rev1=1, got rev=%d err=%v", rev1, err)
	}
	rev2, err := SaveRuntimeSettings(root, map[string]SettingUpdate{
		"token":   {Preserve: true},
		"missing": {Delete: true},
	}, rev1)
	if err != nil || rev2 != rev1 {
		t.Fatalf("expected no-op save to keep rev=%d, got rev=%d err=%v", rev1, rev2, err)
	}
	// A subsequent save using rev1 must still succeed without spurious conflict.
	rev3, err := SaveRuntimeSettings(root, map[string]SettingUpdate{
		"mode": {Value: "fast"},
	}, rev2)
	if err != nil || rev3 != 2 {
		t.Fatalf("expected rev3=2, got rev=%d err=%v", rev3, err)
	}
}




