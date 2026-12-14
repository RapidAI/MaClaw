package guiapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// withIsolatedCredentialSecrets gives a test its own secret registry so the
// cases do not depend on each other and a registry that another test filled
// does not change what this one sees.
func withIsolatedCredentialSecrets(t *testing.T) {
	t.Helper()
	credentialSecretMu.Lock()
	savedSecrets := credentialSecrets
	savedOrder := credentialSecretOrder
	credentialSecrets = map[string]bool{}
	credentialSecretOrder = nil
	credentialSecretMu.Unlock()
	t.Cleanup(func() {
		credentialSecretMu.Lock()
		credentialSecrets = savedSecrets
		credentialSecretOrder = savedOrder
		credentialSecretMu.Unlock()
	})
}

// A password must not reach a log line or a trajectory. The diagnostics
// bundle is exported, so a password in the trajectory is a password that
// left the machine (production 2026-12-14: the goal of the ssh turn carried
// the password of the target host).
func TestRedactCredentialTextMasksLabelledCredentials(t *testing.T) {
	withIsolatedCredentialSecrets(t)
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
	withIsolatedCredentialSecrets(t)
	rememberCredentialSecret("SUnion321sunio321!!")
	got := redactCredentialText("更新 10.58.34.75 mayong SUnion321sunio321!! 上的maclawsrv及desktopd")
	if strings.Contains(got, "SUnion321sunio321") {
		t.Fatalf("the password survived the redaction: %q", got)
	}
	if !strings.Contains(got, "更新 10.58.34.75 mayong") || !strings.Contains(got, "上的maclawsrv") {
		t.Fatalf("the redaction must keep the rest of the text: %q", got)
	}
}

// The value is not known when a turn starts, so the label cannot mark it.
// The request text names the host, the user, and the password in a row, and
// that position is the only shape the first line of a turn can carry.
func TestRedactCredentialTextMasksCredentialNextToTargetHost(t *testing.T) {
	withIsolatedCredentialSecrets(t)
	got := redactCredentialText("更新 10.58.34.75 mayong SUnion321sunio321!! 上的maclawsrv及desktopd")
	if strings.Contains(got, "SUnion321sunio321") {
		t.Fatalf("the password next to the target host survived: %q", got)
	}
	if !strings.Contains(got, "10.58.34.75 mayong") {
		t.Fatalf("the host and the user must stay readable: %q", got)
	}
}

// The tool arguments are a JSON string, so the credential arrives in the
// JSON shape. Masking it must keep the arguments parseable.
func TestRedactCredentialTextMasksJSONShapedCredentials(t *testing.T) {
	withIsolatedCredentialSecrets(t)
	args := `{"host":"10.58.34.75","user":"mayong","password":"SUnion321sunio321!!","command":"df -h"}`
	got := redactCredentialText(args)
	if strings.Contains(got, "SUnion321sunio321") {
		t.Fatalf("the password in the JSON arguments survived: %q", got)
	}
	if !json.Valid([]byte(got)) {
		t.Fatalf("the redacted arguments are no longer valid JSON: %q", got)
	}
	if !strings.Contains(got, `"host":"10.58.34.75"`) {
		t.Fatalf("the redacted arguments must keep their shape: %q", got)
	}
}

// A password that contains a character the JSON encoder escapes survives a
// text-level mask in its escaped form, so the masking has to happen before
// the encoding.
func TestRedactCredentialTextMasksSecretsBeforeTheyAreEscaped(t *testing.T) {
	withIsolatedCredentialSecrets(t)
	rememberCredentialSecret(`p@ss&word`)
	got := redactCredentialText(`value p@ss&word here`)
	if strings.Contains(got, "p@ss&word") {
		t.Fatalf("the password survived the redaction: %q", got)
	}
}

// The command-line shapes are the ones a local shell tool writes.
func TestRedactCredentialTextMasksCommandLineCredentials(t *testing.T) {
	withIsolatedCredentialSecrets(t)
	for _, text := range []string{
		"ssh --password SUnion321sunio321 root@10.58.34.75",
		"sshpass -p SUnion321sunio321 ssh root@10.58.34.75",
		"--password=SUnion321sunio321",
	} {
		got := redactCredentialText(text)
		if strings.Contains(got, "SUnion321sunio321") {
			t.Fatalf("the password survived the redaction of %q: %q", text, got)
		}
	}
}

// The redaction must not eat ordinary text.
func TestRedactCredentialTextKeepsOrdinaryText(t *testing.T) {
	withIsolatedCredentialSecrets(t)
	text := "更新桌面docker到最新版本"
	if got := redactCredentialText(text); got != text {
		t.Fatalf("ordinary text changed: %q", got)
	}
}

// Ordinary words that sit next to a label word are not credentials.
func TestRedactCredentialTextKeepsOrdinaryWordsNearLabels(t *testing.T) {
	withIsolatedCredentialSecrets(t)
	for _, text := range []string{
		"+ pwd: /home/user/project",
		"token budget 5",
		"the password is expired",
		"密码学 是 有意思的",
		"update 10.58.34.75 uptime 3",
	} {
		if got := redactCredentialText(text); got != text {
			t.Fatalf("ordinary text changed: %q -> %q", text, got)
		}
	}
}

// The registry is bounded. When it is full the oldest entry goes, not the
// new one: a password that is not registered is a password that lands in
// clear, and the loss must not be silent.
func TestCredentialSecretRegistryDropsTheOldestEntry(t *testing.T) {
	withIsolatedCredentialSecrets(t)
	for i := 0; i < credentialSecretLimit; i++ {
		rememberCredentialSecret(fmt.Sprintf("FillerSecret%03d", i))
	}
	late := "LateRegisteredSecret"
	rememberCredentialSecret(late)
	if got := redactCredentialText("value " + late); strings.Contains(got, late) {
		t.Fatalf("a new password was dropped instead of the oldest one: %q", got)
	}
}

// The ssh adapter registers the password it receives.
func TestSemanticSSHInvocationArgsRemembersThePassword(t *testing.T) {
	withIsolatedCredentialSecrets(t)
	args := `{"host":"10.58.34.75","user":"mayong","password":"SUnion321sunio321!!"}`
	if _, err := semanticSSHInvocationArgs(args, true, false); err != nil {
		t.Fatalf("args wash failed: %v", err)
	}
	if got := redactCredentialText("mayong SUnion321sunio321!!"); strings.Contains(got, "SUnion321sunio321") {
		t.Fatalf("the ssh password was not registered: %q", got)
	}
}

// Every ssh mode carries the password in the arguments the model wrote, so
// every mode has to register it. A mode that forgets it leaves the
// password in clear in the trajectory.
func TestSSHCredentialIsRegisteredOnEveryMode(t *testing.T) {
	withIsolatedCredentialSecrets(t)
	for i, mode := range []string{"select", "connect", "exec_released", "exec_matched", "exec"} {
		password := fmt.Sprintf("ModeSecret%02dPass", i)
		args := fmt.Sprintf(`{"host":"10.58.34.75","user":"mayong","password":"%s","command":"df -h"}`, password)
		// The wash may refuse the call; the registration happens before the
		// refusal, which is the point of the case.
		_, _ = semanticSSHInvocationArgsMode(args, mode)
		if got := redactCredentialText("value " + password); strings.Contains(got, password) {
			t.Fatalf("the %s mode did not register the password: %q", mode, got)
		}
	}
}

// The trajectory is what the diagnostics bundle carries. The password must
// not be in the file, and the file must stay parseable.
func TestTrajectoryFlushMasksCredentialsOnDisk(t *testing.T) {
	withIsolatedCredentialSecrets(t)
	base := t.TempDir()
	recorder := NewTrajectoryRecorderForBaseDir(base)
	recorder.StartSession("sess-redaction", "provider", "model", "protocol", "user", "platform", nil)
	goal := "更新 10.58.34.75 mayong SUnion321sunio321!! 上的maclawsrv及desktopd"
	recorder.Record("user", goal, nil, "", "")
	recorder.SetHopRun(&HopRunSnapshot{Goal: goal})
	rememberCredentialSecret("SUnion321sunio321!!")
	recorder.Flush()
	files, err := filepath.Glob(filepath.Join(base, "trajectories", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("the trajectory was not written: %v", err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatalf("read the trajectory: %v", err)
	}
	if strings.Contains(string(data), "SUnion321sunio321") {
		t.Fatalf("the password reached the trajectory file: %s", data)
	}
	if !json.Valid(data) {
		t.Fatalf("the trajectory file is no longer valid JSON: %s", data)
	}
}

// The assistant rows of the trajectory carry the tool call the model
// wrote, and the arguments are where the password is. This is the incident's
// own shape: the goal was masked, the tool call was not.
func TestTrajectoryFlushMasksCredentialsInAssistantToolCalls(t *testing.T) {
	withIsolatedCredentialSecrets(t)
	base := t.TempDir()
	recorder := NewTrajectoryRecorderForBaseDir(base)
	recorder.StartSession("sess-redaction-toolcalls", "provider", "model", "protocol", "user", "platform", nil)
	calls := []llm.ToolCall{{
		ID:   "call-1",
		Type: "function",
		Function: llm.ToolCallFunction{
			Name:      "ssh",
			Arguments: `{"host":"10.58.34.75","user":"mayong","password":"SUnion321sunio321!!","command":"df -h"}`,
		},
	}}
	recorder.Record("assistant", "connecting", calls, "", "")
	rememberCredentialSecret("SUnion321sunio321!!")
	recorder.Flush()
	files, err := filepath.Glob(filepath.Join(base, "trajectories", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("the trajectory was not written: %v", err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatalf("read the trajectory: %v", err)
	}
	if strings.Contains(string(data), "SUnion321sunio321") {
		t.Fatalf("the password reached the trajectory file through the tool call: %s", data)
	}
	if !json.Valid(data) {
		t.Fatalf("the trajectory file is no longer valid JSON: %s", data)
	}
}

// A registered value that happens to be a part of a label word must not
// defeat the labelled rule: the value the label marks would survive.
func TestRedactCredentialTextKeepsLabelledValuesMaskedWhenARegisteredValueIsPartOfTheLabel(t *testing.T) {
	withIsolatedCredentialSecrets(t)
	rememberCredentialSecret("pass")
	got := redactCredentialText("password=hunter22")
	if strings.Contains(got, "hunter22") {
		t.Fatalf("the labelled value survived: %q", got)
	}
}

// A number is a legal password, and an unquoted value in a JSON payload is
// a number. Masking it must not turn the arguments into something no parser
// accepts.
func TestRedactCredentialTextKeepsJSONValidForAnUnquotedValue(t *testing.T) {
	withIsolatedCredentialSecrets(t)
	args := `{"host":"10.58.34.75","password":12345}`
	got := redactCredentialText(args)
	if strings.Contains(got, "12345") {
		t.Fatalf("the numeric password survived: %q", got)
	}
	if !json.Valid([]byte(got)) {
		t.Fatalf("the redacted arguments are no longer valid JSON: %q", got)
	}
}

// The turn log carries the task text. The password in it must not.
func TestSafeTaskForLogMasksTheTaskText(t *testing.T) {
	withIsolatedCredentialSecrets(t)
	got := safeTaskForLog("更新 10.58.34.75 mayong SUnion321sunio321!! 上的maclawsrv", 80)
	if strings.Contains(got, "SUnion321sunio321") {
		t.Fatalf("the password reached the turn log: %q", got)
	}
	if !strings.Contains(got, "10.58.34.75") {
		t.Fatalf("the task text must stay readable: %q", got)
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
