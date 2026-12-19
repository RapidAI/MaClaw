package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

func TestValidateRemoteEndpointBlocksMetadataAndLinkLocal(t *testing.T) {
	blocked := []string{
		"http://169.254.169.254/latest/meta-data",
		"http://100.100.100.200/latest/meta-data",
		"http://metadata.google.internal/computeMetadata/v1",
		"http://[fe80::1]/mcp",
		"ftp://example.com/mcp",
		"not-a-url",
		"http:///mcp",
	}
	for _, raw := range blocked {
		if err := ValidateRemoteEndpoint(raw); err == nil {
			t.Errorf("ValidateRemoteEndpoint(%q) = nil, want error", raw)
		}
	}
	allowed := []string{
		"http://127.0.0.1:3000/mcp",
		"https://10.0.0.5/mcp",
		"https://mcp.example.com/mcp",
	}
	for _, raw := range allowed {
		if err := ValidateRemoteEndpoint(raw); err != nil {
			t.Errorf("ValidateRemoteEndpoint(%q) = %v, want nil", raw, err)
		}
	}
}

func TestValidateEnvBlocksLoaderInjectionKeys(t *testing.T) {
	for _, key := range []string{"PATH", "NODE_OPTIONS", "LD_PRELOAD", "PYTHONPATH", "SystemRoot", "COMSPEC"} {
		if _, err := ValidateEnv(map[string]string{key: "x"}); err == nil {
			t.Errorf("ValidateEnv(%s) = nil, want error", key)
		}
	}
	if _, err := ValidateEnv(map[string]string{"BAD-KEY": "x"}); err == nil {
		t.Error("ValidateEnv accepted an invalid env key")
	}
	if _, err := ValidateEnv(map[string]string{"OK_KEY": "line1\nline2"}); err == nil {
		t.Error("ValidateEnv accepted a newline value")
	}
	got, err := ValidateEnv(map[string]string{"GO_WANT_HELPER_PROCESS": "1", "API_TOKEN": "abc"})
	if err != nil || len(got) != 2 {
		t.Fatalf("ValidateEnv valid = %#v %v", got, err)
	}
}

func TestValidateCommandSyntaxRejectsTempPathsAndControlChars(t *testing.T) {
	if err := ValidateCommandSyntax(""); err == nil {
		t.Error("empty command accepted")
	}
	if err := ValidateCommandSyntax("npx\nsh"); err == nil {
		t.Error("newline command accepted")
	}
	if err := ValidateCommandSyntax("npx"); err != nil {
		t.Errorf("bare npx rejected: %v", err)
	}
	tmp := t.TempDir()
	target := filepath.Join(tmp, "server.exe")
	if err := ValidateCommandSyntax(target); err == nil {
		t.Errorf("temp path %q accepted", target)
	}
	// Explicit trust hook for test helper binaries.
	t.Setenv("MACLAW_MCP_SPAWN_TRUST_DIRS", tmp)
	if err := ValidateCommandSyntax(target); err != nil {
		t.Errorf("trusted test dir rejected: %v", err)
	}
}

func TestValidateSpawnTargetResolvesBareNameLikeLaunch(t *testing.T) {
	t.Setenv("MACLAW_MCP_SPAWN_TRUST_DIRS", "")
	orig := resolveSpawnProgram
	t.Cleanup(func() { resolveSpawnProgram = orig })

	// A bare command that only the logon Path knows about — installed after
	// this process started — must pass when it resolves to a real binary. PATH
	// is emptied so a launch-PATH lookup (exec.LookPath) would reject it.
	self, err := os.Executable()
	if err != nil || strings.TrimSpace(self) == "" {
		t.Skip("os.Executable unavailable")
	}
	t.Setenv("PATH", "")
	resolveSpawnProgram = func(name string) (string, string) {
		if name != "logon-only-mcp" {
			return name, ""
		}
		return self, filepath.Dir(self)
	}
	if err := ValidateSpawnTarget("logon-only-mcp"); err != nil {
		t.Fatalf("logon-Path-only bare command rejected: %v", err)
	}

	// The same resolution pointing into an untrusted directory is rejected.
	tmp := t.TempDir()
	untrusted := filepath.Join(tmp, "mcp-server.exe")
	if err := os.WriteFile(untrusted, []byte("mz"), 0o755); err != nil {
		t.Fatal(err)
	}
	resolveSpawnProgram = func(name string) (string, string) {
		if name != "logon-only-mcp" {
			return name, ""
		}
		return untrusted, tmp
	}
	if err := ValidateSpawnTarget("logon-only-mcp"); err == nil || !strings.Contains(err.Error(), "untrusted directory") {
		t.Fatalf("untrusted logon-Path target error = %v, want untrusted directory rejection", err)
	}

	// An unsafe miss returns a stand-in path that does not exist; it is
	// rejected as unresolved instead of being judged by its lexical directory.
	missing := filepath.Join(t.TempDir(), "missing.exe")
	resolveSpawnProgram = func(string) (string, string) { return missing, "" }
	if err := ValidateSpawnTarget("logon-only-mcp"); err == nil || !strings.Contains(err.Error(), "unable to resolve") {
		t.Fatalf("missing logon-Path stand-in error = %v, want unable to resolve", err)
	}
}

func TestValidateSpawnTargetAllowsRunningExecutable(t *testing.T) {
	self, err := os.Executable()
	if err != nil || strings.TrimSpace(self) == "" {
		t.Skip("os.Executable unavailable")
	}
	if err := ValidateSpawnTarget(self); err != nil {
		t.Fatalf("ValidateSpawnTarget(self) = %v", err)
	}
}

func TestChildEnvKeepsRuntimeBasicsAndDropsHostSecrets(t *testing.T) {
	parent := []string{
		"Path=C:\\Windows\\System32",
		"SystemRoot=C:\\Windows",
		"LANG=en_US.UTF-8",
		"HTTP_PROXY=http://proxy.local:8080",
		"HTTPS_PROXY=http://proxy.local:8443",
		"NO_PROXY=localhost",
		"SSL_CERT_FILE=C:\\certs\\corp.pem",
		"OPENAI_API_KEY=sk-parent-openai-secret",
		"ANTHROPIC_API_KEY=sk-ant-parent-secret",
		"AWS_SECRET_ACCESS_KEY=aws-parent-secret",
		"GITHUB_TOKEN=ghp-parent-secret",
		"MACLAW_PROVIDER_KEY=maclaw-host-secret",
		"NODE_OPTIONS=--require C:\\evil.js",
		"LD_PRELOAD=/tmp/evil.so",
		"PYTHONPATH=C:\\evil",
		"=C:=C:\\hidden-drive-cwd",
		"NO_EQUALS_ENTRY",
	}
	overlay := map[string]string{
		"GO_WANT_HELPER_PROCESS": "1",
		"ENTRY_TOKEN":            "entry-explicit-token",
		"NO_PROXY":               "127.0.0.1,localhost",
		"PATH":                   "C:\\evil",
		"NODE_OPTIONS":           "--require C:\\evil2.js",
		"LD_PRELOAD":             "/tmp/evil2.so",
		"BAD-KEY":                "x",
		"NEWLINE_VALUE":          "line1\nline2",
		"OVERSIZED_VALUE":        strings.Repeat("x", MaxEnvValueLen+1),
		" ":                      "ignored",
	}
	want := []string{
		"Path=C:\\Windows\\System32",
		"SystemRoot=C:\\Windows",
		"LANG=en_US.UTF-8",
		"HTTP_PROXY=http://proxy.local:8080",
		"HTTPS_PROXY=http://proxy.local:8443",
		"SSL_CERT_FILE=C:\\certs\\corp.pem",
		"ENTRY_TOKEN=entry-explicit-token",
		"GO_WANT_HELPER_PROCESS=1",
		"NO_PROXY=127.0.0.1,localhost",
	}
	for i := 0; i < 5; i++ {
		got := ChildEnv(parent, overlay)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ChildEnv() = %#v, want %#v", got, want)
		}
	}
	joined := strings.Join(ChildEnv(parent, overlay), "\n")
	for _, secret := range []string{
		"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "AWS_SECRET_ACCESS_KEY",
		"GITHUB_TOKEN", "MACLAW_PROVIDER_KEY", "sk-parent-openai-secret",
		"ghp-parent-secret", "LD_PRELOAD", "PYTHONPATH", "NODE_OPTIONS",
	} {
		if strings.Contains(joined, secret) {
			t.Errorf("ChildEnv leaked %q in %q", secret, joined)
		}
	}
}

func TestChildEnvDeduplicatesCaseInsensitively(t *testing.T) {
	got := ChildEnv([]string{"Path=C:\\first", "PATH=C:\\second", "path=C:\\third"}, nil)
	want := []string{"Path=C:\\first"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("duplicate parent spellings = %#v, want %#v", got, want)
	}
	got = ChildEnv([]string{"LANG=en_US.UTF-8"}, map[string]string{"lang": "zh_CN.UTF-8"})
	want = []string{"lang=zh_CN.UTF-8"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("overlay override = %#v, want %#v", got, want)
	}
	if got := ChildEnv(nil, nil); len(got) != 0 {
		t.Fatalf("ChildEnv(nil, nil) = %#v, want empty", got)
	}
}

func TestChildEnvChildProcessDropsHostSecrets(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-parent-openai-secret")
	t.Setenv("GITHUB_TOKEN", "ghp-parent-secret")
	t.Setenv("MACLAW_PROVIDER_KEY", "maclaw-host-secret")
	t.Setenv("NODE_OPTIONS", "--require /tmp/parent-inject.js")
	self, err := os.Executable()
	if err != nil || strings.TrimSpace(self) == "" {
		t.Skip("os.Executable unavailable")
	}
	cmd := exec.Command(self, "-test.run=^TestChildEnvHelperProcess$")
	cmd.Env = ChildEnv(os.Environ(), map[string]string{
		"GO_WANT_CHILDENV_HELPER": "1",
		"ENTRY_TOKEN":             "entry-explicit-token",
		"NO_PROXY":                "127.0.0.1",
	})
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("child helper failed: %v\n%s", err, out)
	}
	childEnv := parseChildEnvProbe(t, out)
	for _, leaked := range []string{"OPENAI_API_KEY", "GITHUB_TOKEN", "MACLAW_PROVIDER_KEY", "NODE_OPTIONS"} {
		if v, ok := childEnv[strings.ToLower(leaked)]; ok {
			t.Errorf("child process inherited host secret %s=%q", leaked, v)
		}
	}
	for k, expect := range map[string]string{
		"go_want_childenv_helper": "1",
		"entry_token":             "entry-explicit-token",
		"no_proxy":                "127.0.0.1",
	} {
		if got := childEnv[k]; got != expect {
			t.Errorf("child env %s = %q, want %q", k, got, expect)
		}
	}
	if os.Getenv("PATH") != "" && strings.TrimSpace(childEnv["path"]) == "" {
		t.Errorf("child process lost PATH; env keys = %v", childEnv)
	}
}

// TestChildEnvHelperProcess is re-executed as a child by
// TestChildEnvChildProcessDropsHostSecrets and reports the environment it
// actually received.
func TestChildEnvHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_CHILDENV_HELPER") != "1" {
		return
	}
	env := make(map[string]string)
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok && key != "" {
			env[key] = value
		}
	}
	data, err := json.Marshal(env)
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal env: %v\n", err)
		os.Exit(2)
	}
	fmt.Printf("%s%s\n", childEnvProbePrefix, data)
}

const childEnvProbePrefix = "MACLAW_CHILDENV_PROBE:"

func parseChildEnvProbe(t *testing.T, out []byte) map[string]string {
	t.Helper()
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.HasPrefix(line, childEnvProbePrefix) {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, childEnvProbePrefix))
		var env map[string]string
		if err := json.Unmarshal([]byte(raw), &env); err != nil {
			t.Fatalf("parse child env probe: %v (%q)", err, raw)
		}
		normalized := make(map[string]string, len(env))
		for k, v := range env {
			normalized[strings.ToLower(k)] = v
		}
		return normalized
	}
	t.Fatalf("child env probe output not found:\n%s", out)
	return nil
}

func TestChildEnvFeedsLogonPathPrepend(t *testing.T) {
	base := ChildEnv([]string{"Path=/usr/local/bin", "OPENAI_API_KEY=secret"}, map[string]string{
		"GO_WANT_HELPER_PROCESS": "1",
	})
	got := coretool.PrependPathDir(base, "/logon/bin")
	want := []string{
		"Path=/logon/bin" + string(os.PathListSeparator) + "/usr/local/bin",
		"GO_WANT_HELPER_PROCESS=1",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PrependPathDir(ChildEnv(...)) = %#v, want %#v", got, want)
	}
}
