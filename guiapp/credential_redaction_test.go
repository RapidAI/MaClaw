package guiapp

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// A password must not reach a log line or a trajectory. The diagnostics
// bundle is exported, so a password in the trajectory is a password that
// left the machine (production 2026-12-14: the goal of the ssh turn carried
// the password of the target host).
func TestRedactCredentialTextMasksLabelledCredentials(t *testing.T) {
	text := "connect host=10.58.34.75 user=mayong password=SUnion321sunio321!! port=22"
	got := redactCredentialText(text)
	if strings.Contains(got, "SUnion321sunio321") {
		t.Fatalf("the password survived the redaction: %q", got)
	}
	if !strings.Contains(got, "password=***") {
		t.Fatalf("the label must stay and the value must be masked: %q", got)
	}
	if !strings.Contains(got, "host=10.58.34.75") {
		t.Fatalf("the redaction must keep the rest of the text: %q", got)
	}
}

// The production shape: the user pasted the password into the request text,
// so no label marks it. The host knows the value once the ssh adapter
// carries it in an argument.
func TestRedactCredentialTextMasksKnownSecretValues(t *testing.T) {
	rememberCredentialSecret("SUnion321sunio321!!")
	got := redactCredentialText("更新 10.58.34.75 mayong SUnion321sunio321!! 上的maclawsrv及desktopd")
	if strings.Contains(got, "SUnion321sunio321") {
		t.Fatalf("the password survived the redaction: %q", got)
	}
	if !strings.Contains(got, "更新 10.58.34.75 mayong") || !strings.Contains(got, "上的maclawsrv") {
		t.Fatalf("the redaction must keep the rest of the text: %q", got)
	}
}

// The redaction must not eat ordinary text.
func TestRedactCredentialTextKeepsOrdinaryText(t *testing.T) {
	text := "更新桌面docker到最新版本"
	if got := redactCredentialText(text); got != text {
		t.Fatalf("ordinary text changed: %q", got)
	}
}

// The ssh adapter registers the password it receives.
func TestSemanticSSHInvocationArgsRemembersThePassword(t *testing.T) {
	rememberCredentialSecret("")
	args := `{"host":"10.58.34.75","user":"mayong","password":"SUnion321sunio321!!"}`
	if _, err := semanticSSHInvocationArgs(args, true, false); err != nil {
		t.Fatalf("args wash failed: %v", err)
	}
	if got := redactCredentialText("mayong SUnion321sunio321!!"); strings.Contains(got, "SUnion321sunio321") {
		t.Fatalf("the ssh password was not registered: %q", got)
	}
}

// A refused credential is not a missing capability. The wording must say
// what actually happened, or the operator looks in the wrong place.
func TestTrustedSSHAuthFailureHasItsOwnWording(t *testing.T) {
	got := trustedSSHCommandResult("", errors.New("ssh: handshake failed: ssh: no supported methods remain"), 15*time.Second)
	if !strings.Contains(got, "trusted_ssh_auth_failed") {
		t.Fatalf("an auth failure must carry its own code: %q", got)
	}
	if !strings.Contains(got, "认证失败") {
		t.Fatalf("an auth failure must say so: %q", got)
	}
	if strings.Contains(got, "工具不可用") {
		t.Fatalf("an auth failure must not read as a missing capability: %q", got)
	}
	// It is a settled failure: the session is fine and the password is
	// wrong, so the model may act on the diagnosis.
	if semanticSelectionOutcomeUnknown(got) {
		t.Fatalf("an auth failure must read as settled, got %q", got)
	}
}
