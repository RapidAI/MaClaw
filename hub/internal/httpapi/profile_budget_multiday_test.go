package httpapi

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
)

func TestProfileBudgetMultiDayDoesNotResetAcrossTimezones(t *testing.T) {
	baseDir := t.TempDir()
	principal := &auth.ViewerPrincipal{TenantID: "t1", Email: "user@example.com"}

	today := time.Now().UTC().Format("2006-01-02")
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")

	// Device A claims 3 calls on today.
	if view, err := claimProfileModelCallsForDay(baseDir, principal, 3, today); err != nil || view.Used != 3 {
		t.Fatalf("day A claim: view=%+v err=%v", view, err)
	}
	// Device B (different timezone) claims 2 calls on yesterday.
	if view, err := claimProfileModelCallsForDay(baseDir, principal, 2, yesterday); err != nil || view.Used != 2 {
		t.Fatalf("day B claim: view=%+v err=%v", view, err)
	}
	// Device A's count for today must NOT have been wiped to 0 by Device B.
	if got := profileModelCallsUsedForDay(baseDir, principal, today); got != 3 {
		t.Fatalf("day A count after day B claim = %d, want 3", got)
	}
	if got := profileModelCallsUsedForDay(baseDir, principal, yesterday); got != 2 {
		t.Fatalf("day B count = %d, want 2", got)
	}
}
