package edgenode

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/edgelink"
	"github.com/hashicorp/yamux"
)

// A dial that is cancelled while the node cannot open a stream must not
// take the hub down.
//
// yamux returns a nil *Stream when it cannot open one. Boxing that pointer
// into a net.Conn makes the interface look alive, so the cleanup path
// closed a nil receiver: yamux dereferenced it and the panic killed the
// whole process. On hub.mypapers.top that restarted the hub 14 times on
// 2026-12-13, every time an offline edge node was probed.
func TestDialCancelOnADeadSessionDoesNotKillTheHub(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	reg := NewRegistry(&memSettings{})
	code, err := reg.IssueCode(context.Background(), "tenant-a", "lab")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(context.Background(), code.Code, "desk-key", "", "v1", true, false, "")
	if err != nil {
		t.Fatal(err)
	}
	node, err := reg.Authenticate(context.Background(), enrolled.NodeID, enrolled.NodeSecret)
	if err != nil {
		t.Fatal(err)
	}
	left, right := net.Pipe()
	defer left.Close()
	go func() {
		sess, serveErr := yamux.Server(left, edgelink.YamuxConfig())
		if serveErr != nil {
			return
		}
		_ = sess
	}()
	sess, err := yamux.Client(right, edgelink.YamuxConfig())
	if err != nil {
		t.Fatal(err)
	}
	// The session is gone: every OpenStream on it fails with a nil stream.
	sess.Close()

	broker := NewBroker(reg)
	broker.mu.Lock()
	broker.sessions[node.ID] = sess
	broker.nodes[node.ID] = node
	broker.mu.Unlock()

	// The dial is cancelled before it starts, so the cleanup path runs: it
	// waits for an open that cannot succeed and closes whatever came back.
	// The select between the two ready cases is random, so the loop runs
	// enough times to hit the cleanup path every time.
	for i := 0; i < 50; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := broker.Dial(ctx, "tenant-a", node.ID, edgelink.TargetDesktopd); err == nil {
			t.Fatal("dial on a dead session succeeded")
		}
		cancel()
	}
	// The cleanup goroutine runs after Dial returns. A panic there takes
	// the test binary down with it, which is exactly the regression.
	time.Sleep(500 * time.Millisecond)
}
