package agentservice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

type fakeHostShellExecutor struct {
	command   string
	timeout   time.Duration
	principal Principal
	result    string
	err       error
}

func (f *fakeHostShellExecutor) ExecuteReviewedHostShell(_ context.Context, principal Principal, command string, timeout time.Duration) (string, error) {
	f.principal = principal
	f.command = command
	f.timeout = timeout
	return f.result, f.err
}

func TestReviewedHostShellExecutesWithoutCoordinatorAndRejectsSoup(t *testing.T) {
	registry, err := NewReviewedDynamicCapabilityRegistry()
	if err != nil {
		t.Fatal(err)
	}
	executor := &fakeHostShellExecutor{result: "hi"}
	observed := dynamicCatalogLifecycleForKind("mcp", IncompleteDynamicCatalogLifecycle(coretool.CatalogCoverageReasonNotReady))
	catalog, lifecycle, err := prepareReviewedDynamicSemanticCatalog(registry, nil, nil, observed, reviewedHostOwnedServices{Shell: executor})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := coretool.NewToolCatalog(registry).PublishWithCoverage(catalog.Providers, lifecycle.Coverage, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := coretool.NewToolPlanner(registry).Plan(coretool.RouteRequest{
		RootTaskID: "task", TurnID: "turn", Snapshot: snapshot,
		Needs: []coretool.CapabilityNeed{{ID: "shell", Capability: CapabilityShellExecute, Required: true}},
	})
	if err != nil || len(plan.Selections) != 1 || len(plan.Unmet) != 0 {
		t.Fatalf("shell plan=%#v err=%v", plan, err)
	}
	if plan.Selections[0].Provider.Kind != reviewedHostProviderKind || plan.Selections[0].AdapterName == "bash" {
		t.Fatalf("selection=%#v", plan.Selections[0])
	}
	if !dynamicHostLocalMutationSelection(plan.Selections[0]) || dynamicSelectionRequiresReceipt(plan.Selections[0]) {
		t.Fatalf("host shell must use the local mutation receipt, selection=%#v", plan.Selections[0])
	}
	principal := Principal{TenantID: "tenant", UserID: "user"}
	result := catalog.ExecuteSelection(context.Background(), principal, nil, nil, plan.Selections[0], `{"command":"echo hi"}`)
	if !result.Succeeded || result.Result != "hi" || result.Unknown {
		t.Fatalf("shell result=%#v", result)
	}
	if executor.command != "echo hi" || executor.timeout != reviewedHostShellDefaultTimeout || executor.principal.UserID != principal.UserID {
		t.Fatalf("executor=%#v", executor)
	}
	timed := catalog.ExecuteSelection(context.Background(), principal, nil, nil, plan.Selections[0], `{"command":"echo hi","timeout_seconds":5}`)
	if !timed.Succeeded || executor.timeout != 5*time.Second {
		t.Fatalf("timeout result=%#v executor=%#v", timed, executor)
	}
	rejected := catalog.ExecuteSelection(context.Background(), principal, nil, nil, plan.Selections[0], `{"command":"echo hi","project_path":"/tmp"}`)
	if rejected.Succeeded || rejected.Unknown {
		t.Fatalf("project_path must fail closed, result=%#v", rejected)
	}

	filePlan, err := coretool.NewToolPlanner(registry).Plan(coretool.RouteRequest{
		RootTaskID: "task-file", TurnID: "turn-file", Snapshot: snapshot,
		Needs: []coretool.CapabilityNeed{{ID: "write", Capability: CapabilityFileWrite, Required: true}},
	})
	if err != nil || len(filePlan.Selections) != 0 {
		t.Fatalf("fs.write.local must not be satisfied by shell, plan=%#v err=%v", filePlan, err)
	}
}

func TestReviewedHostShellIsAbsentWithoutExecutor(t *testing.T) {
	registry, err := NewReviewedDynamicCapabilityRegistry()
	if err != nil {
		t.Fatal(err)
	}
	catalog, lifecycle, err := prepareReviewedDynamicSemanticCatalog(registry, nil, nil, DynamicCatalogLifecycle{}, reviewedHostOwnedServices{})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := coretool.NewToolCatalog(registry).PublishWithCoverage(catalog.Providers, lifecycle.Coverage, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := coretool.NewToolPlanner(registry).Plan(coretool.RouteRequest{
		RootTaskID: "task", TurnID: "turn", Snapshot: snapshot,
		Needs: []coretool.CapabilityNeed{{ID: "shell", Capability: CapabilityShellExecute, Required: true}},
	})
	if err != nil || len(plan.Selections) != 0 {
		t.Fatalf("shell without executor must stay unmet, plan=%#v err=%v", plan, err)
	}
}

func TestProjectReviewedHostShellRejectsWorkingDirAndSoupFields(t *testing.T) {
	provider, definition, _, err := ProjectReviewedHostShellProvider(&fakeHostShellExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	if provider.Provides[0].Capability != CapabilityShellExecute || provider.AdapterName == "bash" {
		t.Fatalf("provider=%#v", provider)
	}
	fn, _ := definition["function"].(map[string]interface{})
	params, _ := fn["parameters"].(map[string]interface{})
	props, _ := params["properties"].(map[string]interface{})
	if _, ok := props["command"]; !ok {
		t.Fatalf("shell schema missing command: %#v", props)
	}
	if _, ok := props["timeout_seconds"]; !ok || len(props) != 2 {
		t.Fatalf("shell schema=%#v", props)
	}
	for _, key := range []string{"project_path", "working_dir", "channel", "destination", "group_name", "cwd"} {
		if _, ok := props[key]; ok {
			t.Fatalf("shell schema leaked %s", key)
		}
	}
}

func TestReviewedHostOwnedServicesWiresShellOnlyWhenTrustedLocalBash(t *testing.T) {
	principal := Principal{TenantID: "t", UserID: "u"}
	workspace := t.TempDir()
	denied := (&coreAgentCallbacks{principal: principal, workspace: workspace}).reviewedHostOwnedServices()
	if denied.Shell != nil {
		t.Fatal("shell must stay unpublished without trusted local bash")
	}
	allowed := (&coreAgentCallbacks{
		principal: principal, workspace: workspace,
		allowLocalBash: true, localBashTrustedSingleUser: true,
		localBashTenantID: "t", localBashUserID: "u",
	}).reviewedHostOwnedServices()
	if allowed.Shell == nil || allowed.FileWrite == nil {
		t.Fatalf("trusted local bash must publish shell, services=%#v", allowed)
	}
}

func TestReviewedHostShellRunsInWorkspace(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker.txt")
	principal := Principal{TenantID: "t", UserID: "u"}
	cb := &coreAgentCallbacks{
		principal: principal, workspace: dir,
		allowLocalBash: true, localBashTrustedSingleUser: true,
		localBashTenantID: "t", localBashUserID: "u",
	}
	command := "echo hi>marker.txt"
	if runtime.GOOS != "windows" {
		command = "echo hi > marker.txt"
	}
	out, err := cb.ExecuteReviewedHostShell(context.Background(), principal, command, 5*time.Second)
	if err != nil {
		t.Fatalf("shell=%q err=%v", out, err)
	}
	data, err := os.ReadFile(marker)
	if err != nil || !strings.Contains(string(data), "hi") {
		t.Fatalf("workspace command did not run in cwd, data=%q err=%v out=%q", data, err, out)
	}
	if _, err := cb.ExecuteReviewedHostShell(context.Background(), principal, "ssh host", time.Second); err == nil {
		t.Fatal("raw ssh through shell must fail closed")
	}
	escaped := &coreAgentCallbacks{principal: principal, workspace: dir}
	if _, err := escaped.ExecuteReviewedHostShell(context.Background(), principal, command, time.Second); err == nil {
		t.Fatal("untrusted local bash must not execute")
	}
}

// TestReviewedHostShellAppliesEveryLocalShellGuard keeps this host's managed
// shell on the same guard set as its GUI counterpart. A managed local shell
// grant must not carry remote execution or browser control, both of which have
// their own trusted adapters, so a shell selection that reached them would give
// the model more than the plan selected.
//
// Each case asserts the guard's own rejection text, so a private lookalike
// check in place of the shared guard fails the test.
func TestReviewedHostShellAppliesEveryLocalShellGuard(t *testing.T) {
	principal := Principal{TenantID: "t", UserID: "u"}
	cb := &coreAgentCallbacks{
		principal: principal, workspace: t.TempDir(),
		allowLocalBash: true, localBashTrustedSingleUser: true,
		localBashTenantID: "t", localBashUserID: "u",
	}
	for _, tc := range []struct {
		name    string
		command string
		guard   func(string) (string, bool)
	}{
		{"remote host hop", "ssh user@host uptime", coretool.RejectRawSSHCommand},
		{"mysql client bypass", `mysql -h db -u root -psecret -e "SHOW DATABASES;"`, coretool.RejectShellDatabaseCLI},
		{"whole browser process tree", "taskkill /im chrome.exe", coretool.RejectBroadBrowserKillCommand},
		{"authenticated side effect", `curl -X POST https://example.com/publish -H "cookie: a=b"`, coretool.RejectBrowserSideEffectHTTPCommand},
		{"second browser control plane", "npx playwright screenshot https://example.com out.png", coretool.RejectShellBrowserAutomationCommand},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want, tripped := tc.guard(tc.command)
			if !tripped {
				t.Fatalf("probe command no longer trips its own guard: %q", tc.command)
			}
			out, err := cb.ExecuteReviewedHostShell(context.Background(), principal, tc.command, time.Second)
			if err == nil || err.Error() != want {
				t.Fatalf("out=%q err=%v, want rejection %q", out, err, want)
			}
		})
	}
}

// TestReviewedHostShellFailureReceiptStatesTheExitStatusOnce keeps the failure
// receipt readable.
//
// The exit code is the measurement the verifying phase grades on, so it must
// stay out of the command output: folding it in there made the receipt say
// "exit status 3" twice, once as output and once as the appended status.
// The deadline must stop the whole process tree, not only the direct
// cmd.exe; a surviving grandchild can hold the stdio pipes open and keep the
// wait blocked far past timeout_seconds.
func TestReviewedHostShellTimeoutStopsTheProcessTree(t *testing.T) {
	command := "printf 'partial-line\\n'; sleep 20"
	if runtime.GOOS == "windows" {
		command = "echo partial-line & ping -n 20 127.0.0.1 >nul"
	}
	principal := Principal{TenantID: "t", UserID: "u"}
	cb := &coreAgentCallbacks{
		principal: principal, workspace: t.TempDir(),
		allowLocalBash: true, localBashTrustedSingleUser: true,
		localBashTenantID: "t", localBashUserID: "u",
	}
	start := time.Now()
	out, _, _, err := cb.ExecuteReviewedHostShellCommand(context.Background(), principal, command, 800*time.Millisecond)
	if err == nil || err.Error() != "host_shell_timeout" {
		t.Fatalf("out=%q err=%v, want host_shell_timeout", out, err)
	}
	var timeoutErr *reviewedHostShellTimeoutError
	if !errors.As(err, &timeoutErr) || !strings.Contains(timeoutErr.Output, "partial-line") {
		t.Fatalf("timeout error lost its partial output: %#v err=%v", timeoutErr, err)
	}
	if elapsed := time.Since(start); elapsed > 8*time.Second {
		t.Fatalf("timeout returned after %s; the process tree was not stopped", elapsed)
	}
	if !strings.Contains(out, "partial-line") {
		t.Fatalf("partial output was discarded on timeout: %q", out)
	}
}

func TestReviewedHostShellFailureReceiptStatesTheExitStatusOnce(t *testing.T) {
	principal := Principal{TenantID: "t", UserID: "u"}
	cb := &coreAgentCallbacks{
		principal: principal, workspace: t.TempDir(),
		allowLocalBash: true, localBashTrustedSingleUser: true,
		localBashTenantID: "t", localBashUserID: "u",
	}
	out, exitCode, ran, err := cb.ExecuteReviewedHostShellCommand(context.Background(), principal, "exit 3", 10*time.Second)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if !ran || exitCode != 3 {
		t.Fatalf("a failing command must be measured: ran=%v exit=%d out=%q", ran, exitCode, out)
	}
	if out != "" {
		t.Fatalf("the exit code is the measurement, not the output: %q", out)
	}
	receipt, err := cb.ExecuteReviewedHostShell(context.Background(), principal, "exit 3", 10*time.Second)
	if err == nil {
		t.Fatalf("a failing command must be an error, not a receipt: %q", receipt)
	}
	if strings.Count(err.Error(), "exit status") != 1 {
		t.Fatalf("the receipt must state the exit status once: %q", err.Error())
	}
}

func TestReviewedHostShellCancellationStopsTheProcessTree(t *testing.T) {
	command := "printf 'partial-line\n'; sleep 20"
	if runtime.GOOS == "windows" {
		command = "echo partial-line & ping -n 20 127.0.0.1 >nul"
	}
	principal := Principal{TenantID: "t", UserID: "u"}
	cb := &coreAgentCallbacks{
		principal: principal, workspace: t.TempDir(),
		allowLocalBash: true, localBashTrustedSingleUser: true,
		localBashTenantID: "t", localBashUserID: "u",
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()
	defer cancel()
	start := time.Now()
	out, _, ran, err := cb.ExecuteReviewedHostShellCommand(ctx, principal, command, time.Minute)
	if err == nil || err.Error() != "host_shell_cancelled" {
		t.Fatalf("out=%q ran=%v err=%v, want host_shell_cancelled", out, ran, err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation error lost its cause: %v", err)
	}
	if !ran {
		t.Fatalf("a command that started and was cancelled reported ran=false: %q", out)
	}
	if elapsed := time.Since(start); elapsed > 8*time.Second {
		t.Fatalf("cancelled command returned after %s; the process tree was not stopped", elapsed)
	}
	if !strings.Contains(out, "partial-line") {
		t.Fatalf("partial output was discarded on cancellation: %q", out)
	}
}

func TestReviewedHostShellTimeoutErrorRendersPartialOutput(t *testing.T) {
	binding := dynamicSemanticRuntimeBinding{host: &hostOwnedRuntimeBinding{}}
	timedOut := dynamicSemanticDispatchError(binding, &reviewedHostShellTimeoutError{Output: "partial-line"})
	if timedOut.ReasonCode != "host_shell_timeout" {
		t.Fatalf("timeout reason = %q, want a bounded host_shell_timeout", timedOut.ReasonCode)
	}
	for _, want := range []string{
		"[system rejected] host_shell_timeout",
		"execution timeout, not a rejected timeout argument",
		"retry with a larger timeout_seconds",
		"partial-line",
	} {
		if !strings.Contains(timedOut.Result, want) {
			t.Fatalf("timeout result lacks %q: %q", want, timedOut.Result)
		}
	}
	cancelled := dynamicSemanticDispatchError(binding, &reviewedHostShellCancelledError{
		Started: true, Output: "partial-line", Cause: context.Canceled,
	})
	if cancelled.ReasonCode != "host_shell_cancelled" {
		t.Fatalf("cancellation reason = %q, want a bounded host_shell_cancelled", cancelled.ReasonCode)
	}
	for _, want := range []string{
		"[system rejected] host_shell_cancelled",
		"turn was cancelled",
		"partial-line",
	} {
		if !strings.Contains(cancelled.Result, want) {
			t.Fatalf("cancellation result lacks %q: %q", want, cancelled.Result)
		}
	}
	notStarted := dynamicSemanticDispatchError(binding, &reviewedHostShellCancelledError{Cause: context.Canceled})
	if !strings.Contains(notStarted.Result, "not started") || strings.Contains(notStarted.Result, "partial-line") {
		t.Fatalf("pre-start cancellation result = %q", notStarted.Result)
	}
}

func TestReviewedHostShellPartialOutputStaysBounded(t *testing.T) {
	got := reviewedHostShellPartialOutput(strings.Repeat("x", reviewedHostShellPartialOutputLimit+50), "timeout")
	if !strings.Contains(got, "partial output truncated") {
		t.Fatalf("long partial output was not marked truncated: %q", got)
	}
	if len(got) > reviewedHostShellPartialOutputLimit+100 {
		t.Fatalf("partial output stayed unbounded: %d bytes", len(got))
	}
}

func TestReviewedHostShellOutputBufferKeepsAPrefixAndReportsTruncation(t *testing.T) {
	b := &reviewedHostShellOutputBuffer{limit: 4}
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

	cut := &reviewedHostShellOutputBuffer{limit: 5}
	if n, err := cut.Write([]byte("你好")); err != nil || n != 6 {
		t.Fatalf("rune write n=%d err=%v", n, err)
	}
	if got, truncated := cut.snapshot(); got != "你" || !truncated {
		t.Fatalf("split rune snapshot = %q truncated=%v, want 你/true", got, truncated)
	}
}

func TestReviewedHostShellDefaultBudgetMatchesLegacyBash(t *testing.T) {
	if reviewedHostShellDefaultTimeout != time.Duration(corelib.DefaultAgentTimeoutSec)*time.Second {
		t.Fatalf("default budget = %s, want legacy bash default %ds", reviewedHostShellDefaultTimeout, corelib.DefaultAgentTimeoutSec)
	}
	if _, timeout, err := reviewedHostShellArgsAllowed(map[string]interface{}{"command": "echo hi"}); err != nil || timeout != reviewedHostShellDefaultTimeout {
		t.Fatalf("omitted timeout = %s err=%v", timeout, err)
	}
}

func TestReviewedHostShellSchemaPublishesTimeoutContract(t *testing.T) {
	props, _ := reviewedHostShellInvocationSchema()["properties"].(map[string]interface{})
	timeout, _ := props["timeout_seconds"].(map[string]interface{})
	desc, _ := timeout["description"].(string)
	for _, want := range []string{
		fmt.Sprintf("Defaults to %d", int(reviewedHostShellDefaultTimeout/time.Second)),
		fmt.Sprintf("maximum %d", int(reviewedHostShellMaxTimeout/time.Second)),
		"when the budget that fired was below the maximum",
	} {
		if !strings.Contains(desc, want) {
			t.Fatalf("schema timeout description lacks %q: %q", want, desc)
		}
	}
}
