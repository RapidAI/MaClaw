package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

// TestRetiredSSHFamilySurvivesSurfaceSuccession pins the fact that a surface
// succession does not erase this turn's retirements.
//
// The succession publishes a new scope (the child's plan id and turn id
// differ) and the execution record is keyed by scope. Before the fix, the
// next surface of the same turn knew nothing about the command it had spent:
// the session family read as a missing capability (the page then prescribed
// craft_tool), and — worse — the hold on a command whose outcome nobody can
// vouch for was lost, so the live ssh tool could be handed out while the
// first command was still running on the remote host.
//
// The unsettled case is the safety case. The settled case is the truth case:
// the family continues, so the row must not say "本轮授权已用尽".
func TestRetiredSSHFamilySurvivesSurfaceSuccession(t *testing.T) {
	const spentID = "selection:need:shell.execute.remote_host:succession01"
	for _, tc := range []struct {
		name      string
		state     tool.PlanExecutionState
		unsettled bool
	}{
		{name: "the outcome is unsettled", state: tool.PlanExecutionUnknown, unsettled: true},
		{name: "the outcome is settled", state: tool.PlanExecutionFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discovery := intent.ModelDiscoveryClassification()
			_, _, cb := turnDirectoryPlannedSurface(t, "更新桌面docker到最新版本", discovery)
			cb.userID = "user-ssh-succession"
			parentScope := tool.InvocationScope{RootTaskID: "root-ssh", PlanID: "plan-parent", SessionID: "session", TurnID: "turn", PrincipalID: "principal"}
			cb.semanticSurface.scope = parentScope
			cb.semanticSurface.executor = planExecutorWithState(t, parentScope, spentID, tc.state)
			cb.semanticSurface.retiredGrants = map[string]tool.InvocationGrant{}
			cb.semanticSurface.retiredGrants["ssh"] = tool.InvocationGrant{AdapterName: semanticTrustedSSHAdapter, SelectionID: spentID}
			noteRetiredGrantFacts(cb.semanticSurface, parentScope, nil)
			// The succession publishes a new plan that no longer holds the
			// spent selection.
			cb.semanticSurface.plan.Selections = nil

			child := &semanticCallSurface{
				plan: cb.semanticSurface.plan,
				scope: tool.InvocationScope{
					RootTaskID: "root-ssh", PlanID: "plan-child", SessionID: "session", TurnID: "turn-2", PrincipalID: "principal",
				},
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

			// The retirement is still a retirement of this turn.
			if _, ok := semanticRetiredGrantForName(child, "ssh"); !ok {
				t.Fatal("the retirement must survive the succession")
			}
			if !semanticRetiredSessionFamily(child, "ssh") {
				t.Fatal("the session family must survive the succession")
			}
			if got := semanticRetiredOutcomeUnsettled(child, "ssh"); got != tc.unsettled {
				t.Fatalf("unsettled = %v, want %v", got, tc.unsettled)
			}
			// The record is read under the scope it was written under: the
			// child's scope has no record of its own.
			if _, _, ok := semanticRetiredGrantAndScope(child, "ssh"); !ok {
				t.Fatal("the retired grant must be found")
			}

			state := semanticRetiredRepeatState(child, "ssh")
			if tc.unsettled {
				if state != retiredRepeatUnsettled {
					t.Fatalf("retired state = %v, want unsettled", state)
				}
				granted, message := cb.PetitionToolCall("ssh")
				if granted {
					t.Fatalf("an unsettled outcome must not hand out the live ssh tool: %q", message)
				}
				if !strings.Contains(message, "结果未定") {
					t.Fatalf("the refusal must state that the outcome is unsettled: %q", message)
				}
				notes, admitted, _, _ := cb.admitDiscoverySearchNeeds([]string{"ssh"})
				if admitted {
					t.Fatalf("an unsettled outcome must not hand out the live ssh tool: %q", notes)
				}
				if strings.Contains(notes, "未装载") {
					t.Fatalf("an unsettled outcome is not a catalog miss: %q", notes)
				}
				if status := semanticToolsSearchStatus(cb, "ssh"); status != "[结果未定：不要再次调用]" {
					t.Fatalf("the retired ssh status must stay unsettled: %q", status)
				}
				denial := cb.ToolDenialMessage("ssh")
				if !strings.Contains(denial, "结果未定") || strings.Contains(denial, "already ran successfully") {
					t.Fatalf("the tool denial must state that the outcome is unsettled, got %q", denial)
				}
				if unsettledDenial := cb.UnsettledToolDenial("ssh"); unsettledDenial != denial {
					t.Fatalf("UnsettledToolDenial must match ToolDenialMessage: got %q want %q", unsettledDenial, denial)
				}
				return
			}
			// The command finished: the family continues through the petition
			// gate, so the row must not say that the authorization is gone.
			if state != retiredRepeatContinue {
				t.Fatalf("retired state = %v, want continue", state)
			}
			if status := semanticToolsSearchStatus(cb, "ssh"); !strings.Contains(status, "接着当前会话") {
				t.Fatalf("the retired ssh status must say the family continues: %q", status)
			}
			granted, message := cb.PetitionToolCall("ssh")
			if !granted {
				t.Fatalf("a settled session family must stay reachable: %q", message)
			}
			if !strings.Contains(message, "[ssh-rescue:legacy_overlay]") {
				t.Fatalf("the continuation must go through the governed live tool: %q", message)
			}
		})
	}
}
