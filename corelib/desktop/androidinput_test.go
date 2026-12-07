package desktop

import (
	"sort"
	"testing"
)

// The published key list is the table: every name the model may write is
// in it, and the order does not depend on the map iteration.
func TestAndroidKeyNamesListsTheWholeTable(t *testing.T) {
	names := AndroidKeyNames()
	if len(names) != len(AndroidKeyEventCodes) {
		t.Fatalf("names=%v", names)
	}
	if !sort.StringsAreSorted(names) {
		t.Fatalf("the names are not sorted: %v", names)
	}
	for _, name := range names {
		if _, ok := AndroidKeyEventCodes[name]; !ok {
			t.Fatalf("name %q is not in the table", name)
		}
	}
}

// A key name is written in any case and with spaces around it, and an
// unknown name is refused instead of guessing a code.
func TestAndroidKeyEventCode(t *testing.T) {
	code, ok := AndroidKeyEventCode("  BACK ")
	if !ok || code != 4 {
		t.Fatalf("back=%d %v", code, ok)
	}
	if _, ok := AndroidKeyEventCode("no-such-key"); ok {
		t.Fatal("an unknown key name was accepted")
	}
}
