package guiapp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// ---- helper subprocess (acts as an ACP stdio agent) ----

func localACPHelperExe(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	abs, err := filepath.Abs(exe)
	if err != nil {
		t.Fatalf("filepath.Abs: %v", err)
	}
	return abs
}

var localACPHelperArgs = []string{"-test.run=^TestLocalACPAgentHelperProcess$"}

func localACPHelperEnv(extra map[string]string) map[string]string {
	env := map[string]string{"GO_WANT_LOCAL_ACP_HELPER": "1"}
	for k, v := range extra {
		env[k] = v
	}
	return env
}

func localACPHelperString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func localACPHelperBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	switch v := m[key].(type) {
	case bool:
		return v
	case string:
		s := strings.TrimSpace(v)
		return s == "1" || strings.EqualFold(s, "true")
	}
	return false
}

// TestLocalACPAgentHelperProcess is not a real test: when the helper env is
// set it impersonates an ACP stdio agent (NDJSON on stdin/stdout) and exits
// before the test framework prints anything.
func TestLocalACPAgentHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_LOCAL_ACP_HELPER") != "1" {
		return
	}
	mode := strings.TrimSpace(os.Getenv("LOCAL_ACP_HELPER_MODE"))
	if mode == "tree-child" {
		heartbeat := strings.TrimSpace(os.Getenv("LOCAL_ACP_TREE_HEARTBEAT"))
		for {
			if heartbeat != "" {
				_ = os.WriteFile(heartbeat, []byte(strconv.FormatInt(time.Now().UnixNano(), 10)), 0o600)
			}
			time.Sleep(80 * time.Millisecond)
		}
	}
	if mode == "tree" {
		heartbeat := strings.TrimSpace(os.Getenv("LOCAL_ACP_TREE_HEARTBEAT"))
		child := exec.Command(os.Args[0], "-test.run=^TestLocalACPAgentHelperProcess$")
		child.Env = append(os.Environ(),
			"GO_WANT_LOCAL_ACP_HELPER=1",
			"LOCAL_ACP_HELPER_MODE=tree-child",
			"LOCAL_ACP_TREE_HEARTBEAT="+heartbeat,
		)
		child.Stdout = io.Discard
		child.Stderr = io.Discard
		_ = child.Start()
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}

	if prelude := os.Getenv("LOCAL_ACP_HELPER_PRELUDE"); prelude != "" {
		fmt.Fprint(os.Stdout, prelude)
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	pendingPerm := map[string]string{}
	pendingCount := map[string]int{}
	pendingResp := map[string][]map[string]any{}
	nextID := 100
	writeLine := func(v any) {
		raw, err := json.Marshal(v)
		if err != nil {
			return
		}
		fmt.Fprint(os.Stdout, string(raw)+"\n")
	}
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg map[string]json.RawMessage
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		method := ""
		if raw, ok := msg["method"]; ok {
			_ = json.Unmarshal(raw, &method)
		}
		idRaw, hasID := msg["id"]
		if method == "" && hasID {
			id := strings.TrimSpace(string(idRaw))
			testID, ok := pendingPerm[id]
			if !ok {
				continue
			}
			var resp struct {
				Result struct {
					Outcome struct {
						Outcome  string `json:"outcome"`
						OptionID string `json:"optionId"`
					} `json:"outcome"`
				} `json:"result"`
			}
			_ = json.Unmarshal([]byte(line), &resp)
			pendingResp[testID] = append(pendingResp[testID], map[string]any{
				"id":        id,
				"outcome":   resp.Result.Outcome.Outcome,
				"option_id": resp.Result.Outcome.OptionID,
			})
			pendingCount[testID]--
			if pendingCount[testID] <= 0 {
				responses := pendingResp[testID]
				first := map[string]any{}
				if len(responses) > 0 {
					first = responses[0]
				}
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"method":  "test/permission_result",
					"params": map[string]any{
						"test_id":   testID,
						"count":     len(responses),
						"outcome":   first["outcome"],
						"option_id": first["option_id"],
						"responses": responses,
					},
				})
			}
			continue
		}
		if !hasID {
			continue
		}
		var params map[string]any
		if raw, ok := msg["params"]; ok {
			_ = json.Unmarshal(raw, &params)
		}
		switch method {
		case "initialize":
			// Extra spacing is intentional: the gate must forward bytes unchanged.
			fmt.Fprint(os.Stdout, "{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":1,  \"agentCapabilities\":{}}}\n")
		case "test/raw":
			rawLine := ""
			if s, ok := params["line"].(string); ok {
				rawLine = s
			}
			fmt.Fprint(os.Stdout, rawLine)
		case "test/ask_permission":
			testID := localACPHelperString(params, "test_id")
			sessionID := localACPHelperString(params, "session_id")
			if sessionID == "" {
				sessionID = "s1"
			}
			toolCallID := localACPHelperString(params, "tool_call_id")
			if toolCallID == "" {
				toolCallID = "tc-" + testID
			}
			toolName := localACPHelperString(params, "tool_name")
			if toolName == "" {
				toolName = "Terminal"
			}
			kinds := []string{"allow_once", "reject_once"}
			if rawKinds, ok := params["option_kinds"].([]any); ok && len(rawKinds) > 0 {
				kinds = kinds[:0]
				for _, k := range rawKinds {
					if s, ok := k.(string); ok && strings.TrimSpace(s) != "" {
						kinds = append(kinds, strings.TrimSpace(s))
					}
				}
			}
			count := 1
			if localACPHelperBool(params, "duplicate") {
				count = 2
			}
			pendingCount[testID] = count
			for i := 0; i < count; i++ {
				pid := nextID
				nextID++
				pendingPerm[strconv.Itoa(pid)] = testID
				options := make([]map[string]any, 0, len(kinds))
				for _, k := range kinds {
					options = append(options, map[string]any{"optionId": k, "name": k, "kind": k})
				}
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      pid,
					"method":  "session/request_permission",
					"params": map[string]any{
						"sessionId": sessionID,
						"toolCall": map[string]any{
							"toolCallId": toolCallID,
							"title":      toolName,
							"kind":       "execute",
							"rawInput":   map[string]any{"command": "echo test-" + testID},
						},
						"options": options,
					},
				})
			}
		case "session/new":
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      json.RawMessage(idRaw),
				"result":  map[string]any{"sessionId": "s1", "cwd": localACPHelperString(params, "cwd")},
			})
		default:
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      json.RawMessage(idRaw),
				"result":  map[string]any{},
			})
		}
	}
	os.Exit(0)
}

// ---- test helpers ----

type acpLineReader struct {
	ch   chan string
	done chan struct{}
	mu   sync.Mutex
	err  error
}

func newACPLineReader(conn net.Conn) *acpLineReader {
	lr := &acpLineReader{ch: make(chan string, 64), done: make(chan struct{})}
	go func() {
		defer close(lr.ch)
		defer close(lr.done)
		br := bufio.NewReader(conn)
		for {
			line, err := br.ReadString('\n')
			if line != "" {
				lr.ch <- line
			}
			if err != nil {
				lr.mu.Lock()
				lr.err = err
				lr.mu.Unlock()
				return
			}
		}
	}()
	return lr
}

func (lr *acpLineReader) next(t *testing.T, timeout time.Duration) string {
	t.Helper()
	select {
	case line, ok := <-lr.ch:
		if !ok {
			t.Fatal("ACP connection closed while waiting for a line")
		}
		return line
	case <-time.After(timeout):
		t.Fatal("timed out waiting for an ACP line")
		return ""
	}
}

func (lr *acpLineReader) expectNoLine(t *testing.T, wait time.Duration) {
	t.Helper()
	select {
	case line, ok := <-lr.ch:
		if ok {
			t.Fatalf("unexpected line: %q", line)
		}
	case <-time.After(wait):
	}
}

func (lr *acpLineReader) expectClosed(t *testing.T, timeout time.Duration) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case line, ok := <-lr.ch:
			if !ok {
				return
			}
			t.Fatalf("line was forwarded after fail-closed: %q", line)
		case <-deadline:
			t.Fatal("connection did not close after fail-closed")
		}
	}
}

func acpJSONLine(t *testing.T, line string) map[string]any {
	t.Helper()
	var msg map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &msg); err != nil {
		t.Fatalf("invalid JSON line %q: %v", line, err)
	}
	return msg
}

func waitACPPermissionResult(t *testing.T, lr *acpLineReader, testID string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		line := lr.next(t, time.Until(deadline))
		msg := acpJSONLine(t, line)
		if msg["method"] != "test/permission_result" {
			continue
		}
		params, _ := msg["params"].(map[string]any)
		if params["test_id"] == testID {
			return params
		}
	}
	t.Fatalf("permission result %q did not arrive", testID)
	return nil
}

type testACPAskQueue struct {
	prompts chan LocalACPPermissionPrompt
	answers chan LocalACPPermissionDecision
	asks    atomic.Int32
}

func newTestACPAskQueue() *testACPAskQueue {
	return &testACPAskQueue{
		prompts: make(chan LocalACPPermissionPrompt, 16),
		answers: make(chan LocalACPPermissionDecision, 16),
	}
}

func (q *testACPAskQueue) ask(ctx context.Context, p LocalACPPermissionPrompt) LocalACPPermissionDecision {
	q.asks.Add(1)
	select {
	case q.prompts <- p:
	case <-ctx.Done():
		return acpContextRefusal(ctx)
	}
	select {
	case d := <-q.answers:
		return d
	case <-ctx.Done():
		return acpContextRefusal(ctx)
	}
}

func (q *testACPAskQueue) nextPrompt(t *testing.T, timeout time.Duration) LocalACPPermissionPrompt {
	t.Helper()
	select {
	case p := <-q.prompts:
		return p
	case <-time.After(timeout):
		t.Fatal("timed out waiting for local ACP permission prompt")
		return LocalACPPermissionPrompt{}
	}
}

func acpContextRefusal(ctx context.Context) LocalACPPermissionDecision {
	reason := "closed"
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		reason = "timeout"
	}
	return LocalACPPermissionDecision{Cancelled: true, Reason: reason}
}

type testACPAuditLog struct {
	mu     sync.Mutex
	events []localrelay.AuditEvent
}

func (l *testACPAuditLog) add(ev localrelay.AuditEvent) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, ev)
}

func (l *testACPAuditLog) has(op, result string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, ev := range l.events {
		if ev.Op == op && ev.Result == result {
			return true
		}
	}
	return false
}

func writeACPConnLine(t *testing.T, conn net.Conn, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	raw = append(raw, '\n')
	if _, err := conn.Write(raw); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// ---- registry tests ----

func TestLocalACPTargetsRegistryValidateAndSave(t *testing.T) {
	withLocalRelayDataDir(t)
	targets := loadLocalACPTargets()
	if len(targets) == 0 || targets[0].ID != localrelay.ACPTargetDefault {
		t.Fatalf("default registry = %+v, want built-in maclaw target", targets)
	}
	builtin := targets[0]
	if !builtin.Builtin || !builtin.Enabled || builtin.Kind != "host" || !builtin.AllowCloudBots {
		t.Fatalf("built-in target = %+v", builtin)
	}

	exe := filepath.Join(t.TempDir(), "fake-agent.exe")
	if err := os.WriteFile(exe, []byte("stub"), 0o700); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	bad := [][]LocalACPTarget{
		{{ID: "Bad ID", Kind: "stdio", Command: exe}},
		{{ID: "relative", Kind: "stdio", Command: "relative.exe"}},
		{{ID: "missing", Kind: "stdio", Command: filepath.Join(t.TempDir(), "missing.exe")}},
		{{ID: "tcp", Kind: "tcp", Command: exe}},
		{{ID: "dup", Kind: "stdio", Command: exe}, {ID: "dup", Kind: "stdio", Command: exe}},
		{{ID: "nocommand", Kind: "stdio"}},
	}
	for i, list := range bad {
		if _, err := saveLocalACPTargets(list); err == nil {
			t.Fatalf("bad target set %d was accepted: %+v", i, list)
		}
	}

	saved, err := saveLocalACPTargets([]LocalACPTarget{
		{
			ID: "antigravity", Name: "Antigravity", Kind: "stdio", Enabled: true,
			Command: exe, Args: []string{"acp"}, AllowCloudBots: true,
			AllowedRoots: []string{"  " + root + "  "},
		},
		{ID: "quiet", Name: "Quiet", Kind: "stdio", Enabled: true, Command: exe},
	})
	if err != nil {
		t.Fatalf("saveLocalACPTargets: %v", err)
	}
	if len(saved) != 3 || saved[0].ID != localrelay.ACPTargetDefault {
		t.Fatalf("saved targets = %+v", saved)
	}
	loaded := loadLocalACPTargets()
	if len(loaded) != 3 {
		t.Fatalf("loaded targets = %+v", loaded)
	}
	var ag, quiet *LocalACPTarget
	for i := range loaded {
		switch loaded[i].ID {
		case "antigravity":
			ag = &loaded[i]
		case "quiet":
			quiet = &loaded[i]
		}
	}
	if ag == nil || !ag.Enabled || !ag.AllowCloudBots || len(ag.Args) != 1 || ag.Args[0] != "acp" {
		t.Fatalf("antigravity target = %+v", ag)
	}
	if len(ag.AllowedRoots) != 1 || ag.AllowedRoots[0] != filepath.Clean(root) {
		t.Fatalf("antigravity allowed_roots = %+v", ag.AllowedRoots)
	}
	if quiet == nil || quiet.AllowCloudBots || quiet.AutoApprove {
		t.Fatalf("quiet target defaults = %+v", quiet)
	}
	raw, err := os.ReadFile(localACPTargetsPath())
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Version int              `json:"version"`
		Targets []LocalACPTarget `json:"targets"`
	}
	if err := json.Unmarshal(raw, &file); err != nil || file.Version != 1 {
		t.Fatalf("registry file = %s (err=%v)", raw, err)
	}

	// Disabling the built-in target is persisted.
	for i := range loaded {
		if loaded[i].ID == localrelay.ACPTargetDefault {
			loaded[i].Enabled = false
		}
	}
	if _, err := saveLocalACPTargets(loaded); err != nil {
		t.Fatal(err)
	}
	after := loadLocalACPTargets()
	if after[0].ID != localrelay.ACPTargetDefault || after[0].Enabled || !after[0].Builtin {
		t.Fatalf("disabled builtin = %+v", after[0])
	}
}

func TestLocalACPTargetDiscoveryDoesNotExecuteCandidate(t *testing.T) {
	tmp := t.TempDir()
	localAppData := filepath.Join(tmp, "localappdata")
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(filepath.Join(localAppData, "agy", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(tmp, "executed.marker")
	fake := filepath.Join(localAppData, "agy", "bin", "agy.exe")
	script := "@echo ran>" + marker + "\r\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALAPPDATA", localAppData)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("PATH", filepath.Join(tmp, "empty-path"))

	candidates := localACPTargetDiscoveryCandidates()
	var agy, gemini *LocalACPTargetCandidate
	for i := range candidates {
		switch candidates[i].ID {
		case "antigravity":
			agy = &candidates[i]
		case "gemini":
			gemini = &candidates[i]
		}
	}
	if agy == nil || !agy.Exists || agy.Command != fake {
		t.Fatalf("antigravity candidate = %+v", agy)
	}
	if len(agy.Args) != 1 || agy.Args[0] != "acp" || agy.Verified {
		t.Fatalf("antigravity args/verified = %+v", agy)
	}
	if gemini == nil || gemini.Exists {
		t.Fatalf("gemini candidate = %+v, want not found", gemini)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("discovery executed the candidate: marker err=%v", err)
	}
}

func TestLocalACPTargetsAutoDiscoversAntigravityAndRespectsOverrides(t *testing.T) {
	withLocalRelayDataDir(t)
	tmp := t.TempDir()
	localAppData := filepath.Join(tmp, "localappdata")
	home := filepath.Join(tmp, "home")
	pathDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(filepath.Join(localAppData, "agy", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".gemini", "antigravity-cli", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pathDir, 0o755); err != nil {
		t.Fatal(err)
	}
	agyExe := filepath.Join(localAppData, "agy", "bin", "agy.exe")
	if err := os.WriteFile(agyExe, []byte("stub"), 0o700); err != nil {
		t.Fatal(err)
	}
	// agentapi.bat is not an ACP server and must not be auto-registered.
	agentapiBat := filepath.Join(home, ".gemini", "antigravity-cli", "bin", "agentapi.bat")
	if err := os.WriteFile(agentapiBat, []byte("@echo off\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALAPPDATA", localAppData)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("PATH", pathDir)

	// Without local_acp_targets.json, maclaw and antigravity are both visible
	// and advertised to cloud bots, with AutoApprove off.
	loaded := loadLocalACPTargets()
	byID := map[string]LocalACPTarget{}
	for _, item := range loaded {
		byID[item.ID] = item
	}
	ag, ok := byID["antigravity"]
	if !ok {
		t.Fatalf("expected auto-discovered antigravity target, got %+v", loaded)
	}
	if !ag.Enabled || !ag.AllowCloudBots || ag.AutoApprove || ag.Command != agyExe || len(ag.Args) != 1 || ag.Args[0] != "acp" {
		t.Fatalf("auto-discovered antigravity = %+v", ag)
	}
	if _, leaked := byID["antigravity-cli"]; leaked {
		t.Fatalf("agentapi wrapper must not be auto-registered: %+v", loaded)
	}

	// localRelaySettingsWithACPTargets exposes antigravity as available.
	app := &App{testHomeDir: home}
	relaySettings := localRelaySettingsWithACPTargets(app, localrelay.Settings{FilesEnabled: true})
	foundRelayAG := false
	for _, rt := range relaySettings.ACPTargets {
		if rt.ID == "antigravity" {
			foundRelayAG = true
			if !rt.Enabled || !rt.AllowCloudBots || !rt.Available {
				t.Fatalf("relay antigravity target = %+v, want enabled+allow_cloud_bots+available", rt)
			}
		}
	}
	if !foundRelayAG {
		t.Fatalf("relay ACPTargets missing antigravity: %+v", relaySettings.ACPTargets)
	}

	// Explicit opt-out (disabled or allow_cloud_bots=false) is preserved.
	ag.AllowCloudBots = false
	if _, err := saveLocalACPTargets([]LocalACPTarget{builtinLocalACPTarget(), ag}); err != nil {
		t.Fatalf("saveLocalACPTargets override: %v", err)
	}
	afterOverride, ok := localACPTargetByID("antigravity")
	if !ok || afterOverride.AllowCloudBots {
		t.Fatalf("override not preserved: ok=%v target=%+v", ok, afterOverride)
	}

	// Explicit deletion records antigravity in dismissed_ids so it stays gone.
	if _, err := saveLocalACPTargets([]LocalACPTarget{builtinLocalACPTarget()}); err != nil {
		t.Fatalf("saveLocalACPTargets dismiss: %v", err)
	}
	if _, stillThere := localACPTargetByID("antigravity"); stillThere {
		t.Fatalf("dismissed antigravity target reappeared")
	}

	// Installing a new CLI later (gemini on PATH) is auto-discovered even when
	// local_acp_targets.json already exists with another target dismissed.
	geminiBin := filepath.Join(pathDir, "gemini.exe")
	if runtime.GOOS != "windows" {
		geminiBin = filepath.Join(pathDir, "gemini")
	}
	if err := os.WriteFile(geminiBin, []byte("stub"), 0o700); err != nil {
		t.Fatal(err)
	}
	invalidateLocalACPDiscoveryCache()
	geminiTarget, ok := localACPTargetByID("gemini")
	if !ok || !geminiTarget.Enabled || !geminiTarget.AllowCloudBots || geminiTarget.Command != geminiBin {
		t.Fatalf("newly installed gemini target = ok:%v %+v", ok, geminiTarget)
	}
	if _, stillDismissed := localACPTargetByID("antigravity"); stillDismissed {
		t.Fatalf("dismissed antigravity target should stay dismissed when gemini appears")
	}

	// Re-adding antigravity clears it from dismissed_ids.
	ag.AllowCloudBots = true
	if _, err := saveLocalACPTargets([]LocalACPTarget{builtinLocalACPTarget(), ag}); err != nil {
		t.Fatalf("saveLocalACPTargets re-add: %v", err)
	}
	reAdded, ok := localACPTargetByID("antigravity")
	if !ok || !reAdded.AllowCloudBots {
		t.Fatalf("re-added antigravity = ok:%v %+v", ok, reAdded)
	}
}

func TestLocalACPAutoDiscoverySkipsSameCommandUnderCustomID(t *testing.T) {
	withLocalRelayDataDir(t)
	tmp := t.TempDir()
	localAppData := filepath.Join(tmp, "localappdata")
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(filepath.Join(localAppData, "agy", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	agyExe := filepath.Join(localAppData, "agy", "bin", "agy.exe")
	if err := os.WriteFile(agyExe, []byte("stub"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALAPPDATA", localAppData)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("PATH", filepath.Join(tmp, "empty-path"))
	invalidateLocalACPDiscoveryCache()

	// Manually write a pre-existing registry file (no dismissed_ids) where the
	// user registered agy.exe acp under a custom ID with AllowCloudBots=false.
	raw, err := json.Marshal(localACPTargetsFile{
		Version: 1,
		Targets: []LocalACPTarget{
			builtinLocalACPTarget(),
			{
				ID: "my-agy", Name: "My Antigravity", Kind: "stdio",
				Enabled: true, Command: agyExe, Args: []string{"acp"},
				AllowCloudBots: false,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeLocalRelayFileAtomic(localACPTargetsPath(), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	loaded := loadLocalACPTargets()
	for _, item := range loaded {
		if item.ID == "antigravity" {
			t.Fatalf("auto-discovery duplicated agy.exe acp already configured under my-agy: %+v", loaded)
		}
	}
}

func TestLookPathNoExecSkipsRelativeAndNonLaunchableEntries(t *testing.T) {
	tmp := t.TempDir()
	realDir := filepath.Join(tmp, "real-bin")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if err := os.WriteFile(filepath.Join(realDir, "gemini.js"), []byte("console.log(1)"), 0o644); err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(realDir, "gemini.cmd")
		if err := os.WriteFile(want, []byte("@echo off\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATHEXT", ".JS;.CMD;.EXE")
		t.Setenv("PATH", ".;relative\\dir;"+realDir)
		if got := lookPathNoExec("gemini"); got != want {
			t.Fatalf("lookPathNoExec = %q, want %q", got, want)
		}
	} else {
		nonExecDir := filepath.Join(tmp, "non-exec")
		if err := os.MkdirAll(nonExecDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(nonExecDir, "gemini"), []byte("#!/bin/sh\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(realDir, "gemini")
		if err := os.WriteFile(want, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", ".:relative/dir:"+nonExecDir+":"+realDir)
		if got := lookPathNoExec("gemini"); got != want {
			t.Fatalf("lookPathNoExec = %q, want %q", got, want)
		}
	}
}

func TestProbeLocalACPTargetHandshake(t *testing.T) {
	exe := localACPHelperExe(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := probeLocalACPTarget(ctx, exe, localACPHelperArgs, t.TempDir(), localACPHelperEnv(nil))
	if err != nil {
		t.Fatalf("probeLocalACPTarget: %v", err)
	}
	if res["ok"] != true {
		t.Fatalf("probe result = %+v", res)
	}
	if pv, ok := res["protocol_version"]; !ok || fmt.Sprint(pv) != "1" {
		t.Fatalf("probe protocol_version = %v", res["protocol_version"])
	}
}

func TestProbeLocalACPTargetToleratesNonJSONPrelude(t *testing.T) {
	exe := localACPHelperExe(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	env := localACPHelperEnv(map[string]string{"LOCAL_ACP_HELPER_PRELUDE": "warning: not json\n{\"jsonrpc\":\"2.0\",\"method\":\"agent/notice\",\"params\":{}}\n"})
	res, err := probeLocalACPTarget(ctx, exe, localACPHelperArgs, t.TempDir(), env)
	if err != nil {
		t.Fatalf("probeLocalACPTarget with non-JSON prelude: %v", err)
	}
	if res["ok"] != true {
		t.Fatalf("probe result = %+v", res)
	}
}

func TestLocalACPTargetAvailabilityChecksCwd(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "fake-agent.exe")
	if err := os.WriteFile(exe, []byte("stub"), 0o700); err != nil {
		t.Fatal(err)
	}
	app := &App{}
	ok, detail := app.localACPTargetAvailability(LocalACPTarget{
		ID: "agent", Kind: "stdio", Enabled: true, Command: exe,
		Cwd: filepath.Join(t.TempDir(), "missing-cwd"),
	})
	if ok || !strings.Contains(detail, "工作目录") {
		t.Fatalf("missing cwd availability = %v %q, want unavailable naming the working directory", ok, detail)
	}
	ok, detail = app.localACPTargetAvailability(LocalACPTarget{
		ID: "agent", Kind: "stdio", Enabled: true, Command: exe, Cwd: t.TempDir(),
	})
	if !ok {
		t.Fatalf("valid cwd availability = false: %s", detail)
	}
}

func TestLocalACPAgentProcessTreeKilledOnClose(t *testing.T) {
	exe := localACPHelperExe(t)
	heartbeat := filepath.Join(t.TempDir(), "heartbeat.txt")
	env := localACPHelperEnv(map[string]string{
		"LOCAL_ACP_HELPER_MODE":    "tree",
		"LOCAL_ACP_TREE_HEARTBEAT": heartbeat,
	})
	proc, err := startLocalACPAgentProcess(exe, localACPHelperArgs, t.TempDir(), env)
	if err != nil {
		t.Fatalf("startLocalACPAgentProcess: %v", err)
	}
	readBeat := func() string {
		raw, _ := os.ReadFile(heartbeat)
		return string(raw)
	}
	deadline := time.Now().Add(5 * time.Second)
	first := ""
	for time.Now().Before(deadline) {
		if v := readBeat(); v != "" {
			if first == "" {
				first = v
			} else if v != first {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if first == "" {
		_ = proc.Close()
		t.Fatal("grandchild heartbeat never appeared")
	}
	if err := proc.Close(); err != nil {
		t.Fatalf("proc.Close: %v", err)
	}
	// Give the kill a moment to reach the whole tree, then take a stable
	// snapshot and require that the grandchild stops updating it.
	time.Sleep(300 * time.Millisecond)
	stable := readBeat()
	for i := 0; i < 5; i++ {
		time.Sleep(160 * time.Millisecond)
		if now := readBeat(); now != stable {
			t.Fatalf("grandchild is still running after Close: heartbeat %q -> %q", stable, now)
		}
	}
	select {
	case <-proc.waitCh:
	case <-time.After(3 * time.Second):
		t.Fatal("root process did not exit after Close")
	}
}

func TestLocalRelayACPFastFailsWhenLocalLLMUnreachable(t *testing.T) {
	withLocalRelayDataDir(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".maclaw"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{
		"maclaw_llm_url":   "http://" + addr + "/v1",
		"maclaw_llm_key":   "test-key",
		"maclaw_llm_model": "test-model",
	}
	raw, _ := json.Marshal(cfg)
	if err := os.WriteFile(filepath.Join(home, ".maclaw", "config.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	app := &App{testHomeDir: home}
	start := time.Now()
	_, err = app.localRelayACP(context.Background())
	if err == nil {
		t.Fatal("localRelayACP succeeded despite an unreachable local model endpoint")
	}
	var le *localrelay.Err
	if !errors.As(err, &le) || le.Code != localrelay.CodeFailed {
		t.Fatalf("error = %v, want CodeFailed", err)
	}
	if !strings.Contains(le.Message, "不可达") {
		t.Fatalf("fast-fail message = %q, want a clear local-model-unreachable reason", le.Message)
	}
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("fast-fail took %s, want well under 10s", elapsed)
	}
}

func TestLocalRelayACPTargetRegistryGates(t *testing.T) {
	withLocalRelayDataDir(t)
	exe := filepath.Join(t.TempDir(), "fake-agent.exe")
	if err := os.WriteFile(exe, []byte("stub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := saveLocalACPTargets([]LocalACPTarget{
		builtinLocalACPTarget(),
		{ID: "disabled", Name: "Disabled", Kind: "stdio", Command: exe, Enabled: false, AllowCloudBots: true},
		{ID: "no-cloud", Name: "NoCloud", Kind: "stdio", Command: exe, Enabled: true, AllowCloudBots: false},
	}); err != nil {
		t.Fatal(err)
	}
	app := &App{}
	ctx := context.Background()
	cases := []struct {
		target string
		code   string
	}{
		{"unknown", localrelay.CodeNotFound},
		{"disabled", localrelay.CodeDisabled},
		{"no-cloud", localrelay.CodeDisabled},
	}
	for _, tc := range cases {
		_, err := app.localRelayACPTarget(ctx, localrelay.ACPOpenRequest{Target: tc.target, Kind: "stdio"})
		var le *localrelay.Err
		if !errors.As(err, &le) || le.Code != tc.code {
			t.Fatalf("target %q: error = %v, want %s", tc.target, err, tc.code)
		}
	}
}

// ---- permission gate tests ----

func TestLocalRelayACPPermissionGate(t *testing.T) {
	exe := localACPHelperExe(t)
	proc, err := startLocalACPAgentProcess(exe, localACPHelperArgs, t.TempDir(), localACPHelperEnv(nil))
	if err != nil {
		t.Fatalf("start helper: %v", err)
	}
	queue := newTestACPAskQueue()
	audit := &testACPAuditLog{}
	conn := newLocalACPProcessConn(proc, localACPPermissionConfig{
		TargetID:   "helper-target",
		TargetName: "Helper",
		BotName:    "MBot",
		Caller:     "mbot",
		Timeout:    300 * time.Millisecond,
		Ask:        queue.ask,
		Audit:      audit.add,
	}, nil)
	defer conn.Close()
	lr := newACPLineReader(conn)

	// Non-permission messages pass through byte-for-byte.
	initLine := "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"foo\":\"bar\"}}\n"
	if _, err := conn.Write([]byte(initLine)); err != nil {
		t.Fatalf("write initialize: %v", err)
	}
	wantInit := "{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":1,  \"agentCapabilities\":{}}}\n"
	if got := lr.next(t, 3*time.Second); got != wantInit {
		t.Fatalf("initialize response = %q, want %q", got, wantInit)
	}

	trigger := func(reqID int, params map[string]any) {
		writeACPConnLine(t, conn, map[string]any{
			"jsonrpc": "2.0", "id": reqID, "method": "test/ask_permission", "params": params,
		})
	}

	// allow
	trigger(10, map[string]any{"test_id": "t1", "tool_name": "Terminal", "tool_call_id": "tc1", "option_kinds": []string{"allow_once", "reject_once"}})
	p := queue.nextPrompt(t, 3*time.Second)
	if p.TargetID != "helper-target" || p.TargetName != "Helper" || p.ToolName != "Terminal" || p.BotName != "MBot" {
		t.Fatalf("prompt = %+v", p)
	}
	if len(p.Options) != 2 || p.Options[0].OptionID != "allow_once" || p.Options[0].Kind != "allow_once" {
		t.Fatalf("prompt options = %+v", p.Options)
	}
	if !strings.Contains(p.Summary, "echo test-t1") || !strings.Contains(p.Summary, "Terminal") {
		t.Fatalf("prompt summary = %q", p.Summary)
	}
	queue.answers <- LocalACPPermissionDecision{OptionID: "allow_once", Reason: "user"}
	res := waitACPPermissionResult(t, lr, "t1")
	if res["outcome"] != "selected" || res["option_id"] != "allow_once" {
		t.Fatalf("allow result = %+v", res)
	}

	// deny (reject option is offered, so it is selected)
	trigger(11, map[string]any{"test_id": "t2", "option_kinds": []string{"allow_once", "reject_once"}})
	_ = queue.nextPrompt(t, 3*time.Second)
	queue.answers <- LocalACPPermissionDecision{Cancelled: true, Reason: "cancelled"}
	res = waitACPPermissionResult(t, lr, "t2")
	if res["outcome"] != "selected" || res["option_id"] != "reject_once" {
		t.Fatalf("deny result = %+v", res)
	}

	// deny without any reject option -> cancelled outcome
	trigger(12, map[string]any{"test_id": "t4", "option_kinds": []string{"allow_once"}})
	_ = queue.nextPrompt(t, 3*time.Second)
	queue.answers <- LocalACPPermissionDecision{Cancelled: true, Reason: "cancelled"}
	res = waitACPPermissionResult(t, lr, "t4")
	if res["outcome"] != "cancelled" || res["option_id"] != "" {
		t.Fatalf("deny-without-reject result = %+v", res)
	}

	// timeout -> refused, never allowed
	trigger(13, map[string]any{"test_id": "t3", "option_kinds": []string{"allow_once", "reject_once"}})
	_ = queue.nextPrompt(t, 3*time.Second)
	res = waitACPPermissionResult(t, lr, "t3")
	if res["outcome"] != "selected" || res["option_id"] != "reject_once" {
		t.Fatalf("timeout result = %+v", res)
	}

	// parallel requests: each pops its own prompt
	trigger(14, map[string]any{"test_id": "t6", "session_id": "s-par", "tool_call_id": "tc-a"})
	trigger(15, map[string]any{"test_id": "t7", "session_id": "s-par", "tool_call_id": "tc-b"})
	pA := queue.nextPrompt(t, 3*time.Second)
	pB := queue.nextPrompt(t, 3*time.Second)
	if pA.ID == pB.ID || pA.ToolCallID == pB.ToolCallID {
		t.Fatalf("parallel prompts were not distinct: %+v / %+v", pA, pB)
	}
	queue.answers <- LocalACPPermissionDecision{OptionID: "allow_once", Reason: "user"}
	queue.answers <- LocalACPPermissionDecision{Cancelled: true, Reason: "cancelled"}
	parallel := map[string]map[string]any{}
	deadline := time.Now().Add(5 * time.Second)
	for len(parallel) < 2 && time.Now().Before(deadline) {
		line := lr.next(t, time.Until(deadline))
		msg := acpJSONLine(t, line)
		if msg["method"] != "test/permission_result" {
			continue
		}
		params, _ := msg["params"].(map[string]any)
		if id, _ := params["test_id"].(string); id != "" {
			parallel[id] = params
		}
	}
	if len(parallel) != 2 {
		t.Fatalf("parallel results = %+v", parallel)
	}
	allowed, denied := 0, 0
	for _, params := range parallel {
		if params["outcome"] == "selected" && params["option_id"] == "allow_once" {
			allowed++
		}
		if params["outcome"] == "selected" && params["option_id"] == "reject_once" {
			denied++
		}
	}
	if allowed != 1 || denied != 1 {
		t.Fatalf("parallel results allowed=%d denied=%d: %+v", allowed, denied, parallel)
	}

	// duplicate (sessionId, toolCallId) asks one question and answers every id
	trigger(16, map[string]any{"test_id": "t8", "session_id": "s-dup", "tool_call_id": "tc-dup", "duplicate": "1"})
	_ = queue.nextPrompt(t, 3*time.Second)
	select {
	case extra := <-queue.prompts:
		t.Fatalf("duplicate permission request popped a second prompt: %+v", extra)
	case <-time.After(200 * time.Millisecond):
	}
	queue.answers <- LocalACPPermissionDecision{OptionID: "allow_once", Reason: "user"}
	res = waitACPPermissionResult(t, lr, "t8")
	if fmt.Sprint(res["count"]) != "2" {
		t.Fatalf("duplicate result count = %v, want 2 (%+v)", res["count"], res)
	}
	responses, _ := res["responses"].([]any)
	if len(responses) != 2 {
		t.Fatalf("duplicate responses = %+v", res)
	}
	for _, item := range responses {
		m, _ := item.(map[string]any)
		if m["outcome"] != "selected" || m["option_id"] != "allow_once" {
			t.Fatalf("duplicate response = %+v", m)
		}
	}

	for _, want := range []string{"allow", "deny", "timeout"} {
		if !audit.has("acp_permission", want) {
			t.Fatalf("audit is missing acp_permission/%s: %+v", want, audit.events)
		}
	}
}

func TestLocalRelayACPPermissionGateAutoApprove(t *testing.T) {
	exe := localACPHelperExe(t)
	proc, err := startLocalACPAgentProcess(exe, localACPHelperArgs, t.TempDir(), localACPHelperEnv(nil))
	if err != nil {
		t.Fatalf("start helper: %v", err)
	}
	queue := newTestACPAskQueue()
	audit := &testACPAuditLog{}
	conn := newLocalACPProcessConn(proc, localACPPermissionConfig{
		TargetID: "auto-target", TargetName: "Auto", AutoApprove: true,
		Timeout: 2 * time.Second, Ask: queue.ask, Audit: audit.add,
	}, nil)
	defer conn.Close()
	lr := newACPLineReader(conn)
	writeACPConnLine(t, conn, map[string]any{
		"jsonrpc": "2.0", "id": 20, "method": "test/ask_permission",
		"params": map[string]any{"test_id": "auto1", "option_kinds": []string{"allow_once", "reject_once"}},
	})
	res := waitACPPermissionResult(t, lr, "auto1")
	if res["outcome"] != "selected" || res["option_id"] != "allow_once" {
		t.Fatalf("auto-approve result = %+v", res)
	}
	if queue.asks.Load() != 0 {
		t.Fatalf("auto-approve still asked the person %d times", queue.asks.Load())
	}
	if !audit.has("acp_permission", "auto_approve") {
		t.Fatalf("audit missing auto_approve: %+v", audit.events)
	}
}

func TestLocalRelayACPPermissionGateParseFailureFailsClosed(t *testing.T) {
	exe := localACPHelperExe(t)
	proc, err := startLocalACPAgentProcess(exe, localACPHelperArgs, t.TempDir(), localACPHelperEnv(nil))
	if err != nil {
		t.Fatalf("start helper: %v", err)
	}
	audit := &testACPAuditLog{}
	conn := newLocalACPProcessConn(proc, localACPPermissionConfig{
		TargetID: "parse-target", TargetName: "Parse",
		Timeout: time.Second, Ask: newTestACPAskQueue().ask, Audit: audit.add,
	}, nil)
	defer conn.Close()
	lr := newACPLineReader(conn)
	writeACPConnLine(t, conn, map[string]any{
		"jsonrpc": "2.0", "id": 30, "method": "test/raw",
		"params": map[string]any{"line": "not json\n"},
	})
	lr.expectClosed(t, 4*time.Second)
	if !audit.has("acp_protocol", "failed") {
		t.Fatalf("audit missing acp_protocol/failed: %+v", audit.events)
	}
}

func TestLocalRelayACPPermissionGateSessionNewCwd(t *testing.T) {
	exe := localACPHelperExe(t)
	root := t.TempDir()
	inside := filepath.Join(root, "proj")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	audit := &testACPAuditLog{}
	proc, err := startLocalACPAgentProcess(exe, localACPHelperArgs, t.TempDir(), localACPHelperEnv(nil))
	if err != nil {
		t.Fatalf("start helper: %v", err)
	}
	conn := newLocalACPProcessConn(proc, localACPPermissionConfig{
		TargetID: "cwd-target", TargetName: "Cwd", AllowedRoots: []string{root},
		TargetCwd: root, Timeout: time.Second, Ask: newTestACPAskQueue().ask, Audit: audit.add,
	}, nil)
	defer conn.Close()
	lr := newACPLineReader(conn)

	writeACPConnLine(t, conn, map[string]any{
		"jsonrpc": "2.0", "id": 40, "method": "session/new",
		"params": map[string]any{"cwd": outside},
	})
	line := lr.next(t, 3*time.Second)
	msg := acpJSONLine(t, line)
	if fmt.Sprint(msg["id"]) != "40" {
		t.Fatalf("out-of-root response id = %v (%s)", msg["id"], line)
	}
	errObj, ok := msg["error"].(map[string]any)
	if !ok || !strings.Contains(fmt.Sprint(errObj["message"]), "允许的根目录") {
		t.Fatalf("out-of-root response = %s, want a JSON-RPC error naming allowed_roots", line)
	}
	if !audit.has("acp_cwd_denied", "denied") {
		t.Fatalf("audit missing acp_cwd_denied: %+v", audit.events)
	}

	writeACPConnLine(t, conn, map[string]any{
		"jsonrpc": "2.0", "id": 41, "method": "session/new",
		"params": map[string]any{"cwd": inside},
	})
	line = lr.next(t, 3*time.Second)
	msg = acpJSONLine(t, line)
	result, _ := msg["result"].(map[string]any)
	if fmt.Sprint(msg["id"]) != "41" || result == nil || result["cwd"] != inside {
		t.Fatalf("in-root session/new response = %s", line)
	}

	// Without allowed_roots the cwd is forwarded unchanged.
	proc2, err := startLocalACPAgentProcess(exe, localACPHelperArgs, t.TempDir(), localACPHelperEnv(nil))
	if err != nil {
		t.Fatalf("start helper 2: %v", err)
	}
	conn2 := newLocalACPProcessConn(proc2, localACPPermissionConfig{
		TargetID: "free-target", TargetName: "Free", Timeout: time.Second,
		Ask: newTestACPAskQueue().ask, Audit: audit.add,
	}, nil)
	defer conn2.Close()
	lr2 := newACPLineReader(conn2)
	writeACPConnLine(t, conn2, map[string]any{
		"jsonrpc": "2.0", "id": 42, "method": "session/new",
		"params": map[string]any{"cwd": outside},
	})
	line = lr2.next(t, 3*time.Second)
	msg = acpJSONLine(t, line)
	result, _ = msg["result"].(map[string]any)
	if result == nil || result["cwd"] != outside {
		t.Fatalf("unrestricted session/new response = %s", line)
	}
}

func TestLocalRelayACPTargetOpensStdioBehindPermissionGate(t *testing.T) {
	withLocalRelayDataDir(t)
	exe := localACPHelperExe(t)
	root := t.TempDir()
	if _, err := saveLocalACPTargets([]LocalACPTarget{
		builtinLocalACPTarget(),
		{
			ID: "helper", Name: "Helper Agent", Kind: "stdio", Enabled: true, AllowCloudBots: true,
			Command: exe, Args: append([]string(nil), localACPHelperArgs...), Env: localACPHelperEnv(nil),
			AllowedRoots: []string{root},
		},
	}); err != nil {
		t.Fatalf("saveLocalACPTargets: %v", err)
	}
	app := &App{}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req := localrelay.ACPOpenRequest{Target: "helper", Kind: "stdio", BotID: "b1", BotName: "MBot", RunID: "r1", Caller: "mbot"}
	conn, err := app.localRelayACPTarget(ctx, req)
	if err != nil {
		t.Fatalf("localRelayACPTarget: %v", err)
	}
	defer conn.Close()
	lr := newACPLineReader(conn)

	// A second stream for the same target is refused while the first is open.
	if _, err := app.localRelayACPTarget(ctx, req); err == nil {
		t.Fatal("second stream to the same stdio target was allowed")
	} else {
		var le *localrelay.Err
		if !errors.As(err, &le) || le.Code != localrelay.CodeFailed || !strings.Contains(le.Message, "正在处理另一个会话") {
			t.Fatalf("busy error = %v", err)
		}
	}

	writeACPConnLine(t, conn, map[string]any{
		"jsonrpc": "2.0", "id": 50, "method": "test/ask_permission",
		"params": map[string]any{"test_id": "app1", "option_kinds": []string{"allow_once", "reject_once"}},
	})
	var pending []LocalACPPermissionPrompt
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		pending = app.GetPendingLocalACPPermissions()
		if len(pending) > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(pending) == 0 {
		t.Fatal("permission question never appeared in GetPendingLocalACPPermissions")
	}
	if pending[0].TargetID != "helper" || pending[0].TargetName != "Helper Agent" || pending[0].BotName != "MBot" {
		t.Fatalf("pending permission = %+v", pending[0])
	}
	if err := app.AnswerLocalACPPermission(pending[0].ID, "not-offered", false); err == nil {
		t.Fatal("AnswerLocalACPPermission accepted an option the agent did not offer")
	}
	if len(app.GetPendingLocalACPPermissions()) != 1 {
		t.Fatal("rejected invalid answer removed the pending permission question")
	}
	if err := app.AnswerLocalACPPermission(pending[0].ID, "allow_once", false); err != nil {
		t.Fatalf("AnswerLocalACPPermission: %v", err)
	}
	res := waitACPPermissionResult(t, lr, "app1")
	if res["outcome"] != "selected" || res["option_id"] != "allow_once" {
		t.Fatalf("permission result = %+v", res)
	}
	if len(app.GetPendingLocalACPPermissions()) != 0 {
		t.Fatal("answered permission question stayed pending")
	}

	_ = conn.Close()
	// Once closed the slot is released.
	reopened := false
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		c2, err := app.localRelayACPTarget(ctx, req)
		if err == nil {
			_ = c2.Close()
			reopened = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !reopened {
		t.Fatal("stdio target slot was not released after Close")
	}

	audit := listLocalRelayAudit(50)
	var sawOpen, sawPermission bool
	for _, item := range audit {
		if item.ACPTarget != "helper" {
			continue
		}
		if item.Op == "acp_open" && item.Result == "opened" {
			sawOpen = true
		}
		if item.Op == "acp_permission" && item.Result == "allow" {
			sawPermission = true
		}
	}
	if !sawOpen || !sawPermission {
		t.Fatalf("local audit missing acp_open/acp_permission: %+v", audit)
	}
}

func TestLocalRelayACPPermissionGateInvalidOptionFallsBackToReject(t *testing.T) {
	exe := localACPHelperExe(t)
	proc, err := startLocalACPAgentProcess(exe, localACPHelperArgs, t.TempDir(), localACPHelperEnv(nil))
	if err != nil {
		t.Fatalf("start helper: %v", err)
	}
	queue := newTestACPAskQueue()
	audit := &testACPAuditLog{}
	conn := newLocalACPProcessConn(proc, localACPPermissionConfig{
		TargetID: "invalid-option-target", TargetName: "Invalid",
		Timeout: 2 * time.Second, Ask: queue.ask, Audit: audit.add,
	}, nil)
	defer conn.Close()
	lr := newACPLineReader(conn)
	writeACPConnLine(t, conn, map[string]any{
		"jsonrpc": "2.0", "id": 70, "method": "test/ask_permission",
		"params": map[string]any{"test_id": "bad-option", "option_kinds": []string{"allow_once", "reject_once"}},
	})
	_ = queue.nextPrompt(t, 3*time.Second)
	queue.answers <- LocalACPPermissionDecision{OptionID: "made-up-option", Reason: "user"}
	res := waitACPPermissionResult(t, lr, "bad-option")
	if res["outcome"] != "selected" || res["option_id"] != "reject_once" {
		t.Fatalf("invalid option result = %+v, want reject_once", res)
	}
	if audit.has("acp_permission", "allow") {
		t.Fatalf("invalid option was audited as allow: %+v", audit.events)
	}
	if !audit.has("acp_permission", "deny") {
		t.Fatalf("audit missing deny for invalid option: %+v", audit.events)
	}
}

func TestLocalRelayACPSessionNewMissingParamsUsesTargetCwd(t *testing.T) {
	root := t.TempDir()
	conn := &localACPProcessConn{cfg: localACPPermissionConfig{
		AllowedRoots: []string{root}, TargetCwd: root,
	}}
	msg := map[string]json.RawMessage{
		"id":     json.RawMessage("1"),
		"method": json.RawMessage("\"session/new\""),
	}
	rewritten, err := conn.checkSessionNew(msg, []byte("{\"id\":1,\"method\":\"session/new\"}\n"))
	if err != nil {
		t.Fatalf("checkSessionNew: %v", err)
	}
	if rewritten == nil {
		t.Fatal("checkSessionNew dropped session/new with missing params")
	}
	var out struct {
		Params struct {
			Cwd string `json:"cwd"`
		} `json:"params"`
	}
	if err := json.Unmarshal(rewritten, &out); err != nil {
		t.Fatalf("rewritten session/new is not JSON: %v", err)
	}
	if out.Params.Cwd != root {
		t.Fatalf("rewritten cwd = %q, want %q", out.Params.Cwd, root)
	}
}

func TestLocalRelayCwdAllowedResolvesSymlinkedAncestor(t *testing.T) {
	root := t.TempDir()
	resolvedRoot := resolveLocalPathSymlinks(root)
	missing := filepath.Join(root, "proj", "new-dir")
	if got, want := resolveLocalPathSymlinks(missing), filepath.Join(resolvedRoot, "proj", "new-dir"); got != want {
		t.Fatalf("resolveLocalPathSymlinks(%q) = %q, want %q", missing, got, want)
	}
	outside := t.TempDir()
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unavailable on this platform: %v", err)
	}
	if localRelayCwdAllowed(filepath.Join(link, "not-yet-created"), []string{root}) {
		t.Fatal("path through a symlinked ancestor escaping allowed_roots was allowed")
	}
	if !localRelayCwdAllowed(filepath.Join(root, "proj", "new-dir"), []string{root}) {
		t.Fatal("path inside allowed_roots was rejected")
	}
}

func TestLocalRelayACPSessionFullControlAutoApprovesCurrentAndSubsequent(t *testing.T) {
	exe := localACPHelperExe(t)
	proc, err := startLocalACPAgentProcess(exe, localACPHelperArgs, t.TempDir(), localACPHelperEnv(nil))
	if err != nil {
		t.Fatalf("start helper: %v", err)
	}
	app := &App{}
	audit := &testACPAuditLog{}
	var askCount atomic.Int32
	conn := newLocalACPProcessConn(proc, localACPPermissionConfig{
		TargetID: "session-full-target", TargetName: "Antigravity",
		BotID: "b9", BotName: "Bot 9", Caller: string(localrelay.CallerMBot),
		Timeout: 4 * time.Second,
		Ask: func(ctx context.Context, p LocalACPPermissionPrompt) LocalACPPermissionDecision {
			askCount.Add(1)
			return app.askLocalACPPermission(ctx, p)
		},
		Audit: audit.add,
	}, nil)
	defer conn.Close()
	lr := newACPLineReader(conn)

	// First request pops a permission prompt.
	writeACPConnLine(t, conn, map[string]any{
		"jsonrpc": "2.0", "id": 80, "method": "test/ask_permission",
		"params": map[string]any{"test_id": "sf1", "option_kinds": []string{"allow_once", "reject_once"}},
	})
	var pending []LocalACPPermissionPrompt
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		pending = app.GetPendingLocalACPPermissions()
		if len(pending) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(pending) == 0 {
		t.Fatal("first permission question never appeared")
	}

	// Switch the current session to full control right from the prompt.
	if err := app.AllowLocalACPSessionFullControl(pending[0].ID); err != nil {
		t.Fatalf("AllowLocalACPSessionFullControl: %v", err)
	}
	res := waitACPPermissionResult(t, lr, "sf1")
	if res["outcome"] != "selected" || res["option_id"] != "allow_once" {
		t.Fatalf("first result = %+v, want allow_once", res)
	}

	// Second request on the same session must auto-approve without asking again.
	writeACPConnLine(t, conn, map[string]any{
		"jsonrpc": "2.0", "id": 81, "method": "test/ask_permission",
		"params": map[string]any{"test_id": "sf2", "option_kinds": []string{"allow_once", "reject_once"}},
	})
	res2 := waitACPPermissionResult(t, lr, "sf2")
	if res2["outcome"] != "selected" || res2["option_id"] != "allow_once" {
		t.Fatalf("second result = %+v, want allow_once", res2)
	}
	if got := askCount.Load(); got != 1 {
		t.Fatalf("askCount = %d, want 1 (second request should auto-approve)", got)
	}
	if !audit.has("acp_session_full_control", "enabled") {
		t.Fatalf("audit missing acp_session_full_control/enabled: %+v", audit.events)
	}
	if !audit.has("acp_permission", "auto_approve") {
		t.Fatalf("audit missing acp_permission/auto_approve: %+v", audit.events)
	}
}

func TestLocalRelayACPLivePolicySwitchRevokesFullControlAndDenies(t *testing.T) {
	exe := localACPHelperExe(t)
	proc, err := startLocalACPAgentProcess(exe, localACPHelperArgs, t.TempDir(), localACPHelperEnv(nil))
	if err != nil {
		t.Fatalf("start helper: %v", err)
	}
	var modeMu sync.Mutex
	mode := localrelay.AccessModeFull
	getMode := func() localrelay.AccessMode {
		modeMu.Lock()
		defer modeMu.Unlock()
		return mode
	}
	setMode := func(m localrelay.AccessMode) {
		modeMu.Lock()
		mode = m
		modeMu.Unlock()
	}

	queue := newTestACPAskQueue()
	audit := &testACPAuditLog{}
	conn := newLocalACPProcessConn(proc, localACPPermissionConfig{
		TargetID: "live-policy-target", TargetName: "Antigravity",
		AutoApprove: true, AccessMode: getMode,
		Timeout: 3 * time.Second, Ask: queue.ask, Audit: audit.add,
	}, nil)
	defer conn.Close()
	lr := newACPLineReader(conn)

	// 1. Starts in full control: auto-approves without asking.
	writeACPConnLine(t, conn, map[string]any{
		"jsonrpc": "2.0", "id": 90, "method": "test/ask_permission",
		"params": map[string]any{"test_id": "lp1", "option_kinds": []string{"allow_once", "reject_once"}},
	})
	res := waitACPPermissionResult(t, lr, "lp1")
	if res["outcome"] != "selected" || res["option_id"] != "allow_once" {
		t.Fatalf("full mode result = %+v, want allow_once", res)
	}
	if queue.asks.Load() != 0 {
		t.Fatalf("full mode asked %d times, want 0", queue.asks.Load())
	}

	// 2. Switching back to ask restores prompting on the live session.
	setMode(localrelay.AccessModeAsk)
	writeACPConnLine(t, conn, map[string]any{
		"jsonrpc": "2.0", "id": 91, "method": "test/ask_permission",
		"params": map[string]any{"test_id": "lp2", "option_kinds": []string{"allow_once", "reject_once"}},
	})
	_ = queue.nextPrompt(t, 3*time.Second)
	queue.answers <- LocalACPPermissionDecision{OptionID: "allow_once", Reason: "user"}
	res = waitACPPermissionResult(t, lr, "lp2")
	if res["outcome"] != "selected" || res["option_id"] != "allow_once" {
		t.Fatalf("ask mode result = %+v, want allow_once", res)
	}

	// 3. Even after session full control is enabled, switching policy to denied refuses immediately.
	conn.enableSessionFullControl()
	setMode(localrelay.AccessModeDenied)
	writeACPConnLine(t, conn, map[string]any{
		"jsonrpc": "2.0", "id": 92, "method": "test/ask_permission",
		"params": map[string]any{"test_id": "lp3", "option_kinds": []string{"allow_once", "reject_once"}},
	})
	res = waitACPPermissionResult(t, lr, "lp3")
	if res["outcome"] != "selected" || res["option_id"] != "reject_once" {
		t.Fatalf("denied mode result = %+v, want reject_once", res)
	}
	if queue.asks.Load() != 1 {
		t.Fatalf("denied mode asked again: asks=%d, want 1", queue.asks.Load())
	}
}
