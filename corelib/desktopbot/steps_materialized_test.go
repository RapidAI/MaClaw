package desktopbot

import "testing"

// A delivery is materialized on the reply that is published. It stays in the
// journal, so a recovery brief can name the file, but a committed row never
// replays it.
func TestMaterializedEffectIsADelivery(t *testing.T) {
	if !MaterializedEffect("deliver") {
		t.Fatal("a delivery is materialized on the published reply")
	}
	if MaterializedEffect("install") || MaterializedEffect("send_to_user") || MaterializedEffect("email") {
		t.Fatal("only a delivery is materialized")
	}
	if !SideEffect("deliver", "") {
		t.Fatal("a delivery stays journaled for the recovery brief")
	}
}
