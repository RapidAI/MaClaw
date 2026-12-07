package localrelay

import (
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// Every crossing of the bridge leaves a readable record on the person's
// computer. A tunnel the cloud agent opened names the caller and the host
// it reached, so the person can see what happened on their machine.
func TestATunnelLeavesAReadableRecordOnTheComputer(t *testing.T) {
	r := newRig(t, Settings{}, nil)
	var mu sync.Mutex
	var events []TransferEvent
	r.agent.Notify = func(ev TransferEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}
	// The cloud agent may reach the network without a question here.
	r.agent.Load = func() Settings {
		return Settings{
			NetworkEnabled: true,
			Callers: map[string]CallerAccess{
				string(CallerCloudAgent): {Network: AccessModeFull},
			},
		}
	}
	// The target is a local echo server, so the test does not depend on
	// the computer's real network.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 64)
				for {
					n, err := c.Read(buf)
					if n > 0 {
						_, _ = c.Write([]byte("pong"))
					}
					if err != nil {
						return
					}
				}
			}(c)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st, resp, err := r.broker.Open(ctx, r.key, Request{
		Op:      OpDial,
		Caller:  string(CallerCloudAgent),
		BotID:   "cag_night",
		BotName: "夜间巡检",
		Host:    "127.0.0.1",
		Port:    port,
	})
	if err != nil {
		t.Fatalf("tunnel: %v", err)
	}
	if !resp.OK {
		st.Close()
		t.Fatalf("the tunnel was refused: %+v", resp)
	}
	defer st.Close()
	// The bytes travel through the bridge.
	_ = st.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := st.Write([]byte("ping")); err != nil {
		t.Fatalf("write through the tunnel: %v", err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(st, buf); err != nil {
		t.Fatalf("read through the tunnel: %v", err)
	}
	if string(buf) != "pong" {
		t.Fatalf("the tunnel carried %q", string(buf))
	}

	// The computer keeps a readable record of the tunnel.
	deadline := time.Now().Add(5 * time.Second)
	var tunnel TransferEvent
	var found bool
	for time.Now().Before(deadline) && !found {
		mu.Lock()
		for _, ev := range events {
			if ev.Direction == "tunnel" {
				tunnel = ev
				found = true
			}
		}
		mu.Unlock()
		if !found {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if !found {
		t.Fatalf("the tunnel left no record on the computer")
	}
	if want := fmt.Sprintf("127.0.0.1:%d", port); tunnel.Target != want {
		t.Fatalf("the record names %q, want %q", tunnel.Target, want)
	}
	if tunnel.BotID != "cag_night" || tunnel.BotName != "夜间巡检" {
		t.Fatalf("the record does not name the caller: %+v", tunnel)
	}
	if tunnel.ID == "" {
		t.Fatalf("the record has no id: %+v", tunnel)
	}
	if tunnel.State != "running" && tunnel.State != "closed" {
		t.Fatalf("the record has no state: %+v", tunnel)
	}
	if n := r.prompts.Load(); n != 0 {
		t.Fatalf("the tunnel asked %d questions even though the caller has full network access", n)
	}
}
