package plugin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginLogRedactsSecretsAndKeepsCompileTail(t *testing.T) {
	root := t.TempDir()
	logs := t.TempDir()
	pluginLogDirOverride = logs
	pluginLogForce = true
	t.Cleanup(func() {
		pluginLogForce = false
		pluginLogDirOverride = ""
	})

	opt := CompileOptions{Root: root, Scope: "user", Name: "hello"}
	output := "START" + strings.Repeat("A", pluginCompileFailTail+80) +
		"ENDMARKER secret=https://secret.example token=hunter2 Authorization: Bearer super-secret-token api_key=abcd1234"
	notePluginBuild(opt, output, true, 42, "build_failed")

	summary := mustReadLog(t, filepath.Join(logs, "maclaw.log"))
	for _, want := range []string{"name=hello", "scope=user", "phase=build", "duration_ms=42", "status=build_failed"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %s: %s", want, summary)
		}
	}
	for _, hidden := range []string{"ENDMARKER", "secret.example", "hunter2", "super-secret-token", "abcd1234", "START", "GOPROXY"} {
		if strings.Contains(summary, hidden) {
			t.Fatalf("summary leaked %s: %s", hidden, summary)
		}
	}

	detail := mustReadLog(t, filepath.Join(root, "logs", "sidecar.log"))
	host := mustReadLog(t, filepath.Join(logs, "plugins", "user-hello.log"))
	for _, body := range []string{detail, host} {
		if !strings.Contains(body, "ENDMARKER") || strings.Contains(body, "START") {
			t.Fatalf("compile tail was not the last 2 KiB: %s", body[:min(80, len(body))])
		}
		for _, hidden := range []string{"secret.example", "hunter2", "super-secret-token", "abcd1234"} {
			if strings.Contains(body, hidden) {
				t.Fatalf("detail leaked %s", hidden)
			}
		}
	}

	escaped := pluginLog{root: root, scope: "../etc", name: `..\hello`}
	escaped.protocol("stdout line is not JSON")
	hostPath := escaped.hostPath()
	rel, err := filepath.Rel(logs, hostPath)
	if err != nil || strings.HasPrefix(rel, "..") || strings.Contains(rel, `..`) {
		t.Fatalf("log path escaped: %s", hostPath)
	}
	if !strings.Contains(mustReadLog(t, hostPath), "not JSON") {
		t.Fatal("protocol error missing from host log")
	}
	if !strings.Contains(TailLog(root), "not JSON") {
		t.Fatal("protocol error missing from tail")
	}

	big := "HEAD" + strings.Repeat("B", pluginLogTailBytes) + "TAIL"
	if err := os.WriteFile(filepath.Join(root, "logs", "sidecar.log"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	tail := TailLog(root)
	if len(tail) != pluginLogTailBytes || strings.Contains(tail, "HEAD") || !strings.Contains(tail, "TAIL") {
		t.Fatalf("tail len=%d", len(tail))
	}

	if err := os.Remove(filepath.Join(root, "logs", "sidecar.log")); err != nil {
		t.Fatal(err)
	}
	if err := WriteModuleState(root, ModuleState{Enabled: true, LastError: "plugin crashed"}); err != nil {
		t.Fatal(err)
	}
	if TailLog(root) != "plugin crashed" {
		t.Fatalf("fallback %q", TailLog(root))
	}
}

func TestPluginLogCallOmitsArguments(t *testing.T) {
	logs := t.TempDir()
	pluginLogDirOverride = logs
	pluginLogForce = true
	t.Cleanup(func() {
		pluginLogForce = false
		pluginLogDirOverride = ""
	})
	root, sup, _, _ := startTrustedHello(t)
	t.Cleanup(sup.StopAll)
	resp, err := sup.CallTool(context.Background(), "hello", "echo", map[string]any{
		"password": "hunter2",
		"token":    "call-secret-value",
	})
	if err != nil || !resp.OK {
		t.Fatalf("call %+v err %v", resp, err)
	}
	_, err = sup.HookEvent(context.Background(), "hello", HookEvent{Name: "pre_tool_call", Phase: "pre", Tool: "echo"})
	if err != nil {
		t.Fatal(err)
	}
	summary := mustReadLog(t, filepath.Join(logs, "maclaw.log"))
	if !strings.Contains(summary, "phase=call") || !strings.Contains(summary, "phase=hook") {
		t.Fatalf("summary %s", summary)
	}
	for _, hidden := range []string{"hunter2", "call-secret-value", "password"} {
		if strings.Contains(summary, hidden) || strings.Contains(TailLog(root), hidden) {
			t.Fatalf("log leaked %s\nsummary=%s\ntail=%s", hidden, summary, TailLog(root))
		}
	}
}

func TestPluginLogRotatesAtOneMiB(t *testing.T) {
	logs := t.TempDir()
	pluginLogDirOverride = logs
	pluginLogForce = true
	t.Cleanup(func() {
		pluginLogForce = false
		pluginLogDirOverride = ""
	})
	p := pluginLog{root: t.TempDir(), scope: "user", name: "hello"}
	if err := appendPluginLog(p.sidecarPath(), strings.Repeat("x", pluginLogRotateAt)); err != nil {
		t.Fatal(err)
	}
	if err := appendPluginLog(p.sidecarPath(), "SECOND"); err != nil {
		t.Fatal(err)
	}
	rolled := mustReadLog(t, p.sidecarPath()+".1")
	if !strings.Contains(rolled, "xxx") {
		t.Fatal("rolled log missing the previous body")
	}
	current := mustReadLog(t, p.sidecarPath())
	if !strings.Contains(current, "SECOND") || strings.Contains(current, "xxx") {
		t.Fatalf("current log %q", current)
	}
}

func mustReadLog(t *testing.T, path string) string {
	t.Helper()
	blob, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(blob)
}
