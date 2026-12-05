package agentservice

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/goal"
)

func cloudVerificationCallbacks(t *testing.T, dir string) (*coreAgentCallbacks, Principal) {
	t.Helper()
	principal := Principal{TenantID: "tenant", UserID: "user"}
	cb := &coreAgentCallbacks{
		principal:                  principal,
		goals:                      goal.NewStore(""),
		workspace:                  dir,
		allowLocalBash:             true,
		localBashTrustedSingleUser: true,
		localBashTenantID:          principal.TenantID,
		localBashUserID:            principal.UserID,
	}
	return cb, principal
}

// TestCloudGoalVerificationHostMeasuresTheDeclaredCheck pins the cloud's
// measurement: the host reads the exit code it observed, and a failed check
// is a measurement rather than an absence.
func TestCloudGoalVerificationHostMeasuresTheDeclaredCheck(t *testing.T) {
	cb, _ := cloudVerificationCallbacks(t, t.TempDir())
	host := cb.cloudGoalVerificationHostFor()
	if host == nil {
		t.Fatal("a host with a workspace and the local bash capability must offer a verification seam")
	}
	failed, err := host.RunVerificationCommand(context.Background(), "exit 1", "")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if !failed.Measured || failed.ExitCode == 0 {
		t.Fatalf("a failing command must be measured: %#v", failed)
	}
	passed, err := host.RunVerificationCommand(context.Background(), "exit 0", "")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if !passed.Measured || passed.ExitCode != 0 {
		t.Fatalf("a passing command must be measured: %#v", passed)
	}
}

// TestCloudGoalVerificationHostRefusesCommandsOutsideTheCapability keeps the
// cloud boundary the same as every other host shell surface: a command the
// host will not run is unmeasured, and it is refused at plan time.
func TestCloudGoalVerificationHostRefusesCommandsOutsideTheCapability(t *testing.T) {
	cb, _ := cloudVerificationCallbacks(t, t.TempDir())
	host := cb.cloudGoalVerificationHostFor()
	if host == nil {
		t.Fatal("no verification seam")
	}
	if rejection := host.RejectVerificationCommand("ssh user@host uptime"); rejection == "" {
		t.Fatal("a raw ssh command must be refused by the policy")
	}
	result, err := host.RunVerificationCommand(context.Background(), "ssh user@host uptime", "")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if result.Measured {
		t.Fatalf("a refused command must not be a measurement: %#v", result)
	}
	if !strings.Contains(result.Err, "安全策略拒绝") {
		t.Fatalf("the reason must name the policy: %#v", result)
	}
}

// TestCloudGoalVerificationBudgetExhaustionIsNotAFailure keeps the cloud
// honest about its own limits, in the same words the desktop uses: the
// budget running out is not the work failing, and the reason has to say so.
func TestCloudGoalVerificationBudgetExhaustionIsNotAFailure(t *testing.T) {
	cb, _ := cloudVerificationCallbacks(t, t.TempDir())
	host := cb.cloudGoalVerificationHostFor()
	if host == nil {
		t.Fatal("no verification seam")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err := host.RunVerificationCommand(ctx, "exit 0", "")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if result.Measured {
		t.Fatalf("an expired budget must not be a measurement: %#v", result)
	}
	if !strings.Contains(result.Err, "时间预算用尽") {
		t.Fatalf("the reason must name the budget, not the work: %#v", result)
	}
}

// TestCloudGoalVerificationHostIsAbsentWithoutTheCapability keeps the
// fallback honest: a host that cannot run commands grades the goal on the
// deliverable alone, exactly as the cloud did before.
func TestCloudGoalVerificationHostIsAbsentWithoutTheCapability(t *testing.T) {
	cb := &coreAgentCallbacks{principal: Principal{TenantID: "tenant", UserID: "user"}, goals: goal.NewStore("")}
	if host := cb.cloudGoalVerificationHostFor(); host != nil {
		t.Fatal("a host without the local bash capability must not offer a verification seam")
	}
}
