package remotecontrol

import "testing"

func TestWriteFileRequiresOperate(t *testing.T) {
	if !allowedOp(OpWriteFile) {
		t.Fatal("write_file must be an allowed remote-control op")
	}
	if permissionAllows(PermView, OpWriteFile) {
		t.Fatal("a view-only grant must not write a task attachment")
	}
	if !permissionAllows(PermOperate, OpWriteFile) {
		t.Fatal("an operate grant must be able to write a task attachment")
	}
}
