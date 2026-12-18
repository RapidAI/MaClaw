package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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

func TestValidateSpawnTargetAllowsRunningExecutable(t *testing.T) {
	self, err := os.Executable()
	if err != nil || strings.TrimSpace(self) == "" {
		t.Skip("os.Executable unavailable")
	}
	if err := ValidateSpawnTarget(self); err != nil {
		t.Fatalf("ValidateSpawnTarget(self) = %v", err)
	}
}
