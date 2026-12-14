package guiapp

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

// TestRetiredSSHFamilyContinuesWhenTheChildKeepsTheSelection pins the
// production shape of a surface succession.
//
// A re-plan or a petition expansion keeps the parent's selection in the
// child plan (the selection id is derived from the need id, which does not
// change), so the child looks the selection UP instead of missing it. The
// record of that selection was written under the parent's scope, so the
// child has to read it there: reading it under its own scope finds no
// record, and a missing record reads as "not spent" — the directory then
// says "本轮授权已用尽，不要调用。" and the model goes looking for a script.
func TestRetiredSSHFamilyContinuesWhenTheChildKeepsTheSelection(t *testing.T) {
	const spentID = "selection:need:shell.execute.remote_host:succession02"
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, "更新桌面docker到最新版本", discovery)
	cb.userID = "user-ssh-succession-shape"
	parentScope := tool.InvocationScope{RootTaskID: "root-ssh", PlanID: "plan-parent", SessionID: "session", TurnID: "turn", PrincipalID: "principal"}
	// The command finished with a failure: the command itself is settled, so
	// the family may continue on the same session.
	cb.semanticSurface.executor = planExecutorWithState(t, parentScope, spentID, tool.PlanExecutionFailed)
	cb.semanticSurface.scope = parentScope
	cb.semanticSurface.plan = tool.ToolPlan{
		ID: "plan-parent",
		Selections: []tool.PlannedSelection{{
			ID:          spentID,
			NeedID:      "need:shell.execute.remote_host:succession02",
			AdapterName: "ssh",
			FitProof:    tool.FitProof{MatchedCapability: tool.CapabilityShellExecuteRemoteHost},
		}},
	}
	cb.semanticSurface.retiredGrants = map[string]tool.InvocationGrant{}
	cb.semanticSurface.retiredGrants["ssh"] = tool.InvocationGrant{AdapterName: semanticTrustedSSHAdapter, SelectionID: spentID}
	noteRetiredGrantFacts(cb.semanticSurface, parentScope, nil)

	// The succession publishes a new scope and KEEPS the parent's selection.
	child := &semanticCallSurface{
		plan:          cb.semanticSurface.plan,
		scope:         tool.InvocationScope{RootTaskID: "root-ssh", PlanID: "plan-child", SessionID: "session", TurnID: "turn-2", PrincipalID: "principal"},
		scopePlan:     cb.semanticSurface.scopePlan,
		registry:      cb.semanticSurface.registry,
		executor:      cb.semanticSurface.executor,
		issuer:        cb.semanticSurface.issuer,
		tenantID:      cb.semanticSurface.tenantID,
		grants:        map[string]tool.InvocationGrant{},
		retiredGrants: map[string]tool.InvocationGrant{},
		completed:     map[string]bool{},
		materialized:  map[string]bool{},
		rendered:      map[string]bool{},
		schemas:       cb.semanticSurface.schemas,
	}
	inheritRetiredFacts(cb.semanticSurface, child)
	cb.semanticSurface = child

	if state := semanticRetiredRepeatState(child, "ssh"); state != retiredRepeatContinue {
		t.Fatalf("retired state = %v, want continue: the settled command must let the family continue", state)
	}
	if status := semanticToolsSearchStatus(cb, "ssh"); !strings.Contains(status, "接着当前会话") {
		t.Fatalf("the retired ssh status must say the family continues: %q", status)
	}
	granted, message := cb.PetitionToolCall("ssh")
	if !granted {
		t.Fatalf("a settled session family must stay reachable: %q", message)
	}
}

// TestRetiredHoldSurvivesANameRetiredAgain pins the hold.
//
// The parent retires ssh with an outcome nobody can vouch for. The child
// inherits that fact and then spends its own ssh invocation, which replaces
// the retired table entry for that name. The older fact must survive it:
// losing it would hand out the live ssh tool while the first command is
// still running on the remote host.
func TestRetiredHoldSurvivesANameRetiredAgain(t *testing.T) {
	const parentSel = "selection:need:shell.execute.remote_host:hold01"
	const childSel = "selection:need:shell.execute.remote_host:hold02"
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, "更新桌面docker到最新版本", discovery)
	cb.userID = "user-ssh-hold"
	parentScope := tool.InvocationScope{RootTaskID: "root-ssh", PlanID: "plan-parent", SessionID: "session", TurnID: "turn", PrincipalID: "principal"}
	childScope := tool.InvocationScope{RootTaskID: "root-ssh", PlanID: "plan-child", SessionID: "session", TurnID: "turn-2", PrincipalID: "principal"}

	// The parent's command may still be running; the child's own command
	// finished. Only the first one holds.
	executor := planExecutorWithScopedStates(t, []scopedExecutionState{
		{scope: parentScope, selectionID: parentSel, state: tool.PlanExecutionUnknown},
		{scope: childScope, selectionID: childSel, state: tool.PlanExecutionFailed},
	})
	cb.semanticSurface.executor = executor
	cb.semanticSurface.scope = parentScope
	cb.semanticSurface.retiredGrants = map[string]tool.InvocationGrant{}
	cb.semanticSurface.retiredGrants["ssh"] = tool.InvocationGrant{AdapterName: semanticTrustedSSHAdapter, SelectionID: parentSel}
	noteRetiredGrantFacts(cb.semanticSurface, parentScope, nil)

	child := &semanticCallSurface{
		scope:         childScope,
		scopePlan:     cb.semanticSurface.scopePlan,
		registry:      cb.semanticSurface.registry,
		executor:      executor,
		issuer:        cb.semanticSurface.issuer,
		tenantID:      cb.semanticSurface.tenantID,
		grants:        map[string]tool.InvocationGrant{},
		retiredGrants: map[string]tool.InvocationGrant{},
		completed:     map[string]bool{},
		materialized:  map[string]bool{},
		rendered:      map[string]bool{},
		schemas:       cb.semanticSurface.schemas,
	}
	inheritRetiredFacts(cb.semanticSurface, child)

	// The child spends its own ssh invocation: the retired table entry for
	// that name is replaced by the new grant.
	before := snapshotSemanticRetiredGrants(child)
	child.retiredGrants["ssh"] = tool.InvocationGrant{AdapterName: semanticTrustedSSHAdapter, SelectionID: childSel}
	noteRetiredGrantFacts(child, childScope, before)
	cb.semanticSurface = child

	if !semanticRetiredOutcomeUnsettled(child, "ssh") {
		t.Fatal("the older retirement still holds: its outcome is unsettled")
	}
	if state := semanticRetiredRepeatState(child, "ssh"); state != retiredRepeatUnsettled {
		t.Fatalf("retired state = %v, want unsettled", state)
	}
	granted, message := cb.PetitionToolCall("ssh")
	if granted {
		t.Fatalf("an unsettled outcome must not hand out the live ssh tool: %q", message)
	}
	if !strings.Contains(message, "结果未定") {
		t.Fatalf("the refusal must state that the outcome is unsettled: %q", message)
	}
}

// TestMailboxAwaitingReceiptSurvivesTheSuccession pins the mailbox side of
// the inheritance. A frozen draft waits for a receipt or a confirmation; the
// record is written under the parent's scope, so the child has to read it
// there. Reading it under the child's own scope finds nothing, and the
// draft then disappears from the turn.
func TestMailboxAwaitingReceiptSurvivesTheSuccession(t *testing.T) {
	const selID = "selection:need:mailbox.send:awaiting01"
	parentScope := tool.InvocationScope{RootTaskID: "root-mail", PlanID: "plan-parent", SessionID: "session", TurnID: "turn", PrincipalID: "principal"}
	childScope := tool.InvocationScope{RootTaskID: "root-mail", PlanID: "plan-child", SessionID: "session", TurnID: "turn-2", PrincipalID: "principal"}
	executor := planExecutorWithState(t, parentScope, selID, tool.PlanExecutionAwaitingReceipt)

	parent := &semanticCallSurface{
		scope:         parentScope,
		executor:      executor,
		grants:        map[string]tool.InvocationGrant{},
		retiredGrants: map[string]tool.InvocationGrant{},
		completed:     map[string]bool{},
	}
	parent.retiredGrants["send_file"] = tool.InvocationGrant{AdapterName: "send_file", SelectionID: selID}
	noteRetiredGrantFacts(parent, parentScope, nil)

	child := &semanticCallSurface{
		scope:         childScope,
		executor:      executor,
		grants:        map[string]tool.InvocationGrant{},
		retiredGrants: map[string]tool.InvocationGrant{},
		completed:     map[string]bool{},
	}
	inheritRetiredFacts(parent, child)

	awaiting, _ := semanticRetiredAwaitingReceipt(child, selID)
	if !awaiting {
		t.Fatal("the awaiting receipt must survive the succession")
	}
	confirm, receipt := semanticSurfaceAwaitingNames(child)
	if !receipt["send_file"] {
		t.Fatalf("the frozen draft must stay in the receipt rows: confirm=%v receipt=%v", confirm, receipt)
	}
	if confirm["send_file"] {
		t.Fatalf("an awaiting receipt is not an awaiting confirmation: confirm=%v receipt=%v", confirm, receipt)
	}
}

// TestSpentOneShotFamilyStillGoesToTheCatalogMissAfterSuccession pins the
// one-shot contract across a succession: a spent one-shot family is a
// catalog miss, not a missing capability. Inheriting the retirement facts
// must not turn it into a wait that sends the model back to web_search.
func TestSpentOneShotFamilyStillGoesToTheCatalogMissAfterSuccession(t *testing.T) {
	cb := discoveryScheduledGenerateAdapter(t, "写一份说明", false, "host_document_generate_file")
	if cb.semanticSurface.retiredGrants == nil {
		cb.semanticSurface.retiredGrants = map[string]tool.InvocationGrant{}
	}
	cb.semanticSurface.retiredGrants["host_document_generate_file"] = tool.InvocationGrant{
		AdapterName: "host_document_generate_file",
		SelectionID: "pdf",
	}
	noteRetiredGrantFacts(cb.semanticSurface, cb.semanticSurface.scope, nil)

	child := &semanticCallSurface{
		plan:          cb.semanticSurface.plan,
		scope:         cb.semanticSurface.scope,
		scopePlan:     cb.semanticSurface.scopePlan,
		registry:      cb.semanticSurface.registry,
		executor:      cb.semanticSurface.executor,
		issuer:        cb.semanticSurface.issuer,
		tenantID:      cb.semanticSurface.tenantID,
		grants:        map[string]tool.InvocationGrant{},
		retiredGrants: map[string]tool.InvocationGrant{},
		completed:     map[string]bool{},
		materialized:  map[string]bool{},
		rendered:      map[string]bool{},
		schemas:       cb.semanticSurface.schemas,
	}
	inheritRetiredFacts(cb.semanticSurface, child)
	// A one-shot family has no session to continue: the inherited facts must
	// not turn it into a continuation the model would try to reuse.
	if state := semanticRetiredRepeatState(child, "generate_pdf"); state != retiredRepeatClosed {
		t.Fatalf("retired state = %v, want closed: a one-shot family has no session to continue", state)
	}
	if semanticRetiredOutcomeUnsettled(child, "generate_pdf") {
		t.Fatal("a spent one-shot family is settled, not unsettled")
	}

	got := cb.runSemanticToolsSearch(`{"query":"写一份说明","needs":["generate_pdf"]}`)
	if !cb.discoveryUnmatchedObligation || cb.loopCtx == nil || !cb.loopCtx.discoveryCatalogMiss() {
		t.Fatalf("the spent one-shot family left the turn open:\n%s", got)
	}
	if !strings.Contains(got, "没有加载") || !strings.Contains(got, "本轮授权已用尽") {
		t.Fatalf("the spent one-shot family must read as a catalog miss:\n%s", got)
	}
}

// scopedExecutionState is one execution record the surface can read back.
type scopedExecutionState struct {
	scope       tool.InvocationScope
	selectionID string
	state       tool.PlanExecutionState
}

// planExecutorWithScopedStates is an executor that holds one record per
// scope. A succession reads the parent's record under the parent's scope,
// so both have to exist in the same store.
func planExecutorWithScopedStates(t *testing.T, states []scopedExecutionState) *tool.PlanExecutor {
	t.Helper()
	issuer, err := tool.NewInvocationIssuer(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	store := tool.NewMemoryPlanExecutionStore()
	for _, entry := range states {
		if _, _, err := store.Acquire(tool.PlanExecutionRecord{Scope: entry.scope, SelectionID: entry.selectionID}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Complete(entry.scope, entry.selectionID, entry.state, "digest", string(entry.state), time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	executor, err := tool.NewPlanExecutor(issuer, store)
	if err != nil {
		t.Fatal(err)
	}
	return executor
}
