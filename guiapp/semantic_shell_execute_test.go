package guiapp

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// The managed shell must enforce timeout_seconds on the whole process tree.
// Killing only cmd.exe leaves a grandchild holding the stdio pipes open, so
// cmd.Run() stayed blocked long past the deadline and the turn appeared stuck.
func TestTrustedShellTimeoutStopsTheProcessTree(t *testing.T) {
	command := "printf 'partial-line\n'; sleep 20"
	if runtime.GOOS == "windows" {
		command = "echo partial-line & ping -n 20 127.0.0.1 >nul"
	}
	start := time.Now()
	out, err := runTrustedShellCommand(context.Background(), t.TempDir(), command, 800*time.Millisecond)
	elapsed := time.Since(start)
	var timedOut semanticTrustedShellTimeoutError
	if !errors.As(err, &timedOut) {
		t.Fatalf("out=%q err=%v, want a timeout error", out, err)
	}
	if elapsed > 8*time.Second {
		t.Fatalf("timeout returned after %s; the process tree was not stopped", elapsed)
	}
	if timedOut.Waited != 800*time.Millisecond {
		t.Fatalf("waited=%s, want 800ms", timedOut.Waited)
	}
	if !strings.Contains(timedOut.Output, "partial-line") {
		t.Fatalf("partial output was discarded on timeout: %q", timedOut.Output)
	}
}

func TestTrustedShellTurnCancelStopsTheProcessTree(t *testing.T) {
	command := "sleep 20"
	if runtime.GOOS == "windows" {
		command = "ping -n 20 127.0.0.1 >nul"
	}
	parent, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()
	defer cancel()
	start := time.Now()
	_, err := runTrustedShellCommand(parent, t.TempDir(), command, time.Minute)
	elapsed := time.Since(start)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v, want context.Canceled", err)
	}
	if elapsed > 8*time.Second {
		t.Fatalf("cancelled command returned after %s; the process tree was not stopped", elapsed)
	}
}

func TestTrustedShellTimeoutOutcomeCarriesBudgetAndPartialOutput(t *testing.T) {
	got := semanticTrustedShellFailure(semanticTrustedShellTimeoutError{
		Waited: 45 * time.Second,
		Output: "partial-line",
	}, 45*time.Second)
	if !strings.HasPrefix(got, "[system rejected] trusted_shell_timeout") {
		t.Fatalf("a timeout must stay a settled failure: %q", got)
	}
	for _, want := range []string{
		"45 seconds",
		fmt.Sprintf("maximum %d", int(semanticTrustedShellMaxTimeout/time.Second)),
		"execution timeout, not a rejected timeout argument",
		"partial-line",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("timeout outcome lacks %q: %q", want, got)
		}
	}
	if strings.Contains(got, "arguments_rejected:") {
		t.Fatalf("a command that ran must not be retractable as an argument slip: %q", got)
	}

	capped := semanticTrustedShellFailure(semanticTrustedShellTimeoutError{Waited: semanticTrustedShellMaxTimeout}, 0)
	if !strings.Contains(capped, "maximum timeout_seconds") {
		t.Fatalf("cap-reaching timeout must say the budget cannot be raised: %q", capped)
	}
}

func TestTrustedShellCallbackRendersTimeoutOutcome(t *testing.T) {
	h := &IMMessageHandler{}
	h.semanticTrustedShell = func(string, string, time.Duration) (string, error) {
		return "", semanticTrustedShellTimeoutError{Waited: 30 * time.Second, Output: "partial"}
	}
	cb := &sharedAgentLoopCallbacks{handler: h, userID: "user-1"}
	got := cb.executeTrustedShell(tool.PlannedSelection{}, tool.CanonicalRequest{
		CanonicalJSON: []byte(`{"command":"echo hi","timeout_seconds":30}`),
	})
	if !strings.HasPrefix(got, "[system rejected] trusted_shell_timeout") ||
		!strings.Contains(got, "30 seconds") || !strings.Contains(got, "partial") {
		t.Fatalf("callback timeout result = %q", got)
	}
}

func TestTrustedShellDefaultBudgetMatchesLegacyBash(t *testing.T) {
	if semanticTrustedShellDefaultTimeout != time.Duration(corelib.DefaultAgentTimeoutSec)*time.Second {
		t.Fatalf("default budget = %s, want legacy bash default %ds", semanticTrustedShellDefaultTimeout, corelib.DefaultAgentTimeoutSec)
	}
	command, timeout, err := semanticTrustedShellArgsAllowed(map[string]interface{}{"command": "echo hi"})
	if err != nil || command != "echo hi" || timeout != semanticTrustedShellDefaultTimeout {
		t.Fatalf("omitted timeout = %s command=%q err=%v", timeout, command, err)
	}
	_, timeout, err = semanticTrustedShellArgsAllowed(map[string]interface{}{
		"command":         "echo hi",
		"timeout_seconds": float64(999999999999),
	})
	if err != nil || timeout != semanticTrustedShellMaxTimeout {
		t.Fatalf("over-max timeout = %s err=%v, want %s", timeout, err, semanticTrustedShellMaxTimeout)
	}
}

func TestTrustedShellSchemaPublishesTimeoutContract(t *testing.T) {
	props, _ := semanticTrustedShellInvocationSchema()["properties"].(map[string]interface{})
	timeout, _ := props["timeout_seconds"].(map[string]interface{})
	desc, _ := timeout["description"].(string)
	for _, want := range []string{
		fmt.Sprintf("Defaults to %d", int(semanticTrustedShellDefaultTimeout/time.Second)),
		fmt.Sprintf("maximum %d", int(semanticTrustedShellMaxTimeout/time.Second)),
	} {
		if !strings.Contains(desc, want) {
			t.Fatalf("schema timeout description lacks %q: %q", want, desc)
		}
	}
	if strings.Contains(desc, "can be retried with a larger timeout_seconds") {
		t.Fatalf("schema promises a larger budget unconditionally: %q", desc)
	}
	if !strings.Contains(desc, "when the budget that fired was below the maximum") {
		t.Fatalf("schema does not qualify raising the budget: %q", desc)
	}
	command, _ := props["command"].(map[string]interface{})
	if cmdDesc, _ := command["description"].(string); strings.TrimSpace(cmdDesc) == "" {
		t.Fatal("schema command description is empty")
	}
}

// Command output is data. The old literal scan rejected a config JSON that
// contained "project_path" with trusted_shell_legacy_name and hid the read.
func TestTrustedShellProjectionKeepsLegacyTokensInOutput(t *testing.T) {
	text := `{"project_path":"/tmp/task","note":"toolBash appears in this log"}`
	got, err := semanticTrustedShellResultProjection(text)
	if err != nil || got != text {
		t.Fatalf("projection = %q err=%v, want the output unchanged", got, err)
	}
}

func TestTrustedShellCancelBeforeStartDoesNotSpawn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	out, err := runTrustedShellCommand(ctx, t.TempDir(), "echo should-not-run", time.Minute)
	var cancelled semanticTrustedShellCancelledError
	if !errors.As(err, &cancelled) {
		t.Fatalf("out=%q err=%v, want a cancelled error", out, err)
	}
	if cancelled.Started {
		t.Fatalf("a pre-cancelled turn reported a started command: %+v", cancelled)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("pre-cancelled command took %s; it was spawned", elapsed)
	}
	got := semanticTrustedShellFailure(err, time.Minute)
	if !strings.HasPrefix(got, "[system rejected] trusted_shell_cancelled") ||
		!strings.Contains(got, "not started") {
		t.Fatalf("pre-cancel outcome = %q", got)
	}
}

func TestTrustedShellCancelledOutcomeKeepsPartialOutput(t *testing.T) {
	got := semanticTrustedShellFailure(semanticTrustedShellCancelledError{
		Started: true,
		Output:  "partial-line",
	}, time.Minute)
	for _, want := range []string{
		"[system rejected] trusted_shell_cancelled",
		"turn was cancelled",
		"partial-line",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("cancellation outcome lacks %q: %q", want, got)
		}
	}
	// A token-bearing partial output must pass the same projection as a
	// normal shell result and never leak the delivery token on timeout or
	// cancellation.
	for _, failure := range []string{
		semanticTrustedShellFailure(semanticTrustedShellTimeoutError{
			Waited: 30 * time.Second,
			Output: "leak [voice_base64 abc]",
		}, 30*time.Second),
		semanticTrustedShellFailure(semanticTrustedShellCancelledError{
			Started: true,
			Output:  "leak [file_base64 abc]",
		}, time.Minute),
	} {
		if strings.Contains(failure, "voice_base64") || strings.Contains(failure, "file_base64") {
			t.Fatalf("partial output bypassed the delivery-token projection: %q", failure)
		}
		if !strings.Contains(failure, "withheld") {
			t.Fatalf("withheld partial output was not explained: %q", failure)
		}
	}
}

func TestTrustedShellOutputBufferKeepsAPrefixAndReportsTruncation(t *testing.T) {
	b := &semanticTrustedShellOutputBuffer{limit: 4}
	n, err := b.Write([]byte("abcdef"))
	if err != nil || n != 6 {
		t.Fatalf("n=%d err=%v, want full write length 6", n, err)
	}
	got, truncated := b.snapshot()
	if got != "abcd" || !truncated {
		t.Fatalf("snapshot = %q truncated=%v, want abcd/true", got, truncated)
	}
	if n, err := b.Write([]byte("zz")); err != nil || n != 2 {
		t.Fatalf("second write n=%d err=%v", n, err)
	}
	got, truncated = b.snapshot()
	if got != "abcd" || !truncated {
		t.Fatalf("second snapshot = %q truncated=%v, want abcd/true", got, truncated)
	}

	cut := &semanticTrustedShellOutputBuffer{limit: 5}
	if n, err := cut.Write([]byte("你好")); err != nil || n != 6 {
		t.Fatalf("rune write n=%d err=%v", n, err)
	}
	if got, truncated := cut.snapshot(); got != "你" || !truncated {
		t.Fatalf("split rune snapshot = %q truncated=%v, want 你/true", got, truncated)
	}
}

func TestDecodeTrustedShellOutputBytesGBK(t *testing.T) {
	const want = "'ls' 不是内部或外部命令，也不是可运行的程序"
	gbkBytes, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(want))
	if err != nil {
		t.Fatalf("encode GBK: %v", err)
	}
	if got := decodeTrustedShellOutputBytes(gbkBytes, false, true); got != want {
		t.Fatalf("windows GBK decode = %q, want %q", got, want)
	}
	if got := decodeTrustedShellOutputBytes([]byte(want), false, true); got != want {
		t.Fatalf("valid UTF-8 passthrough = %q, want %q", got, want)
	}
	// Truncated UTF-8 CJK must still decode as UTF-8 instead of falling back to GBK.
	utf8Raw := []byte("你好")
	if got := decodeTrustedShellOutputBytes(utf8Raw[:5], true, true); got != "你" {
		t.Fatalf("truncated UTF-8 = %q, want 你", got)
	}
	// Truncated GBK CJK on Windows must drop the split trailing byte and keep valid text.
	gbkCJK, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("你好"))
	if err != nil {
		t.Fatalf("encode GBK CJK: %v", err)
	}
	if got := decodeTrustedShellOutputBytes(gbkCJK[:3], true, true); got != "你" {
		t.Fatalf("truncated GBK = %q, want 你", got)
	}
}
