package relayservice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// fakeClient records what the shared service asked Hub for.
type fakeClient struct {
	mu     sync.Mutex
	ops    []string
	bodies []map[string]any
	reply  localrelay.Reply
	err    error
}

func (f *fakeClient) Post(_ context.Context, op string, body map[string]any) (localrelay.Reply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops = append(f.ops, op)
	f.bodies = append(f.bodies, body)
	if f.err != nil {
		return localrelay.Reply{}, f.err
	}
	return f.reply, nil
}

func (f *fakeClient) lastOp() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.ops) == 0 {
		return ""
	}
	return f.ops[len(f.ops)-1]
}

func (f *fakeClient) lastBody() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.bodies) == 0 {
		return nil
	}
	return f.bodies[len(f.bodies)-1]
}

// The tunnel state machine: granted, open, closed, forgotten.
func TestTunnelStateMachine(t *testing.T) {
	svc := New(&fakeClient{}, "http://hub", "")
	svc.Put(&Tunnel{ID: "t1", Kind: localrelay.KindForward, Host: "10.1.2.3", Port: 22, State: TunnelGranted})
	got, ok := svc.Get("t1")
	if !ok || got.State != TunnelGranted || got.Target() != "10.1.2.3:22" {
		t.Fatalf("put = %+v %v", got, ok)
	}
	svc.Open("t1", 34567)
	got, ok = svc.Get("t1")
	if !ok || got.State != TunnelOpen || got.LocalPort != 34567 {
		t.Fatalf("open = %+v %v", got, ok)
	}
	svc.Close("t1")
	got, _ = svc.Get("t1")
	if got.State != TunnelClosed {
		t.Fatalf("close = %+v", got)
	}
	svc.Drop("t1")
	if _, ok := svc.Get("t1"); ok {
		t.Fatal("the tunnel was not forgotten")
	}
	if len(svc.List()) != 0 {
		t.Fatalf("list = %+v", svc.List())
	}
}

// The state survives a restart of the process: a tunnel that was open is
// still known afterwards.
func TestTunnelStateSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	svc := New(&fakeClient{}, "http://hub", dir)
	svc.Put(&Tunnel{ID: "t1", Kind: localrelay.KindForward, Host: "10.1.2.3", Port: 22, State: TunnelOpen, LocalPort: 34567, Token: "tok"})
	if _, err := os.Stat(filepath.Join(dir, "relay-tunnels.json")); err != nil {
		t.Fatalf("the state file was not written: %v", err)
	}
	again := New(&fakeClient{}, "http://hub", dir)
	got, ok := again.Get("t1")
	if !ok || got.State != TunnelOpen || got.LocalPort != 34567 || got.Token != "tok" {
		t.Fatalf("the tunnel did not survive the restart: %+v %v", got, ok)
	}
}

// A restart re-mints the grant and starts the listener again: Hub forgot
// the grant together with the process that made it.
func TestRestoreRemintsTheGrantAndStartsTheTunnel(t *testing.T) {
	client := &fakeClient{reply: localrelay.Reply{OK: true, ID: "g2", Token: "tok2", Machine: "m2"}}
	svc := New(client, "http://hub", "")
	svc.Put(&Tunnel{ID: "t1", Kind: localrelay.KindForward, Host: "10.1.2.3", Port: 22, State: TunnelOpen, GrantID: "g1", Token: "tok1"})
	var started []Tunnel
	svc.Restore(context.Background(), func(*Tunnel) (localrelay.Identity, error) {
		return localrelay.StaticIdentity{Kind: localrelay.CallerCloudAgent, ID: "cag_1"}, nil
	}, func(_ context.Context, tunnel *Tunnel) error {
		started = append(started, *tunnel)
		return nil
	})
	if client.lastOp() != "grant_forward" {
		t.Fatalf("the grant was not re-minted: %q", client.lastOp())
	}
	body := client.lastBody()
	if body["host"] != "10.1.2.3" || body["port"] != 22 {
		t.Fatalf("the re-mint named another target: %+v", body)
	}
	if body["bot_id"] != "cag_1" {
		t.Fatalf("the re-mint lost the instance: %+v", body)
	}
	got, _ := svc.Get("t1")
	if got.GrantID != "g2" || got.Token != "tok2" || got.Machine != "m2" {
		t.Fatalf("the tunnel kept the old grant: %+v", got)
	}
	if len(started) != 1 || started[0].ID != "t1" {
		t.Fatalf("the listener was not started: %+v", started)
	}
}

// A tunnel that cannot start again is closed: a stale listener is worse
// than none.
func TestRestoreClosesATunnelThatCannotStart(t *testing.T) {
	client := &fakeClient{reply: localrelay.Reply{OK: true, ID: "g2", Token: "tok2"}}
	svc := New(client, "http://hub", "")
	svc.Put(&Tunnel{ID: "t1", Kind: localrelay.KindForward, Host: "10.1.2.3", Port: 22, State: TunnelOpen})
	svc.Restore(context.Background(), func(*Tunnel) (localrelay.Identity, error) {
		return localrelay.StaticIdentity{Kind: localrelay.CallerCloudAgent}, nil
	}, func(context.Context, *Tunnel) error {
		return errors.New("the port is taken")
	})
	got, _ := svc.Get("t1")
	if got.State != TunnelClosed {
		t.Fatalf("the tunnel stayed open: %+v", got)
	}
}

// A tunnel whose instance is gone cannot be re-minted: it is closed
// instead of being left open in the state file.
func TestRestoreClosesATunnelWithoutAnInstance(t *testing.T) {
	client := &fakeClient{reply: localrelay.Reply{OK: true, ID: "g2", Token: "tok2"}}
	svc := New(client, "http://hub", "")
	svc.Put(&Tunnel{ID: "t1", Kind: localrelay.KindForward, Host: "10.1.2.3", Port: 22, State: TunnelOpen, BotID: "cag_gone"})
	svc.Restore(context.Background(), func(*Tunnel) (localrelay.Identity, error) {
		return nil, errors.New("the instance is gone")
	}, func(context.Context, *Tunnel) error {
		t.Fatal("a tunnel without an instance must not start a listener")
		return nil
	})
	got, _ := svc.Get("t1")
	if got.State != TunnelClosed {
		t.Fatalf("the tunnel stayed open: %+v", got)
	}
	if client.lastOp() != "" {
		t.Fatalf("a grant was minted for a tunnel without an instance: %q", client.lastOp())
	}
}

// A refusal comes back as an error the caller can read, not as a silent
// empty answer.
func TestARefusalIsAnError(t *testing.T) {
	client := &fakeClient{reply: localrelay.Reply{OK: false, Code: localrelay.CodeDenied, Error: "the person declined this"}}
	svc := New(client, "http://hub", "")
	_, err := svc.Post(context.Background(), localrelay.StaticIdentity{Kind: localrelay.CallerCloudAgent}, "status", nil)
	if err == nil || localrelay.CodeOf(err) != localrelay.CodeDenied {
		t.Fatalf("the refusal was not an error: %v", err)
	}
}
