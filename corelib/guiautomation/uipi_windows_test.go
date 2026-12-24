//go:build windows

package guiautomation

import "testing"

func TestUIPIOwnIntegrityReadsToken(t *testing.T) {
	rid, err := uipiOwnIntegrity()
	if err != nil {
		t.Fatalf("uipiOwnIntegrity failed: %v", err)
	}
	if rid < uipiIntegrityLow {
		t.Fatalf("unexpected own integrity RID: 0x%x", rid)
	}
}
