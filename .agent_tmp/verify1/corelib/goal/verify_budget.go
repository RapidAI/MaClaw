package goal

import "time"

// The verification time budget.
//
// The verifying phase runs the plan's commands inside one host turn, so the
// run needs a deadline: a command that never returns must not hold the turn
// open forever.
//
// The budget is shared on purpose. Every host runs the same plan against the
// same rules, so the time it gets must be the same too: a host that graded a
// plan on five minutes while another gave it fifteen would report the very
// same work as verified in one place and unmeasured in the other, and the
// difference would look like a work difference instead of a budget one.

// VerificationCommandTimeout bounds one host-run verification command.
const VerificationCommandTimeout = 120 * time.Second

// VerificationBudgetSlack is the time one whole run keeps for bookkeeping
// after the last command's own budget.
const VerificationBudgetSlack = 60 * time.Second

// VerificationMaxTotalTimeout caps one whole verification run.
const VerificationMaxTotalTimeout = 15 * time.Minute

// VerificationTotalTimeout is the budget for one whole verification run.
//
// It scales with the number of declared checks: a flat budget silently cut
// off a plan with several slow commands, and the checks that never ran looked
// like "unmeasured" with no reason. The unit matters -- an untyped constant
// here would be nanoseconds, and the deadline would expire before the first
// command started.
func VerificationTotalTimeout(plan []VerificationCheck) time.Duration {
	checks := len(plan)
	if checks == 0 {
		checks = 1
	}
	total := VerificationBudgetSlack + time.Duration(checks)*VerificationCommandTimeout
	if total > VerificationMaxTotalTimeout {
		total = VerificationMaxTotalTimeout
	}
	return total
}
