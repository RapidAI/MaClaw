package localrelay

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// attachAgent joins one computer to the broker under its machine name and
// returns a channel that is closed when the link ends.
func attachAgent(t *testing.T, br *Broker, key, machine, home string, s Settings, ask func(context.Context, Prompt) Answer) (ended chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	agent := &Agent{Home: home, Load: func() Settings { return s }}
	agent.Ask = ask
	server, client := net.Pipe()
	go agent.ServeGUI(ctx, server)
	ended = make(chan struct{})
	go func() {
		defer close(ended)
		br.Attach(ctx, key, machine, client)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if ok, m, _ := br.Online(key); ok && m == machine {
			return ended
		}
		if time.Now().After(deadline) {
			t.Fatalf("link %s never came up", machine)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Two computers of one person must not fight over the link. This is the
// case that broke file transfers: every new link closed the older one, so
// each computer dropped the other about half a minute apart and every
// running tunnel died with the link.
func TestBrokerKeepsEveryLinkOfOnePerson(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	first := attachAgent(t, br, key, "m1", t.TempDir(), Settings{}, nil)
	second := attachAgent(t, br, key, "m2", t.TempDir(), Settings{}, nil)
	select {
	case <-first:
		t.Fatal("the first computer was dropped when the second one connected")
	case <-second:
		t.Fatal("the second computer dropped its own link")
	case <-time.After(300 * time.Millisecond):
	}
	if online, _, _ := br.Online(key); !online {
		t.Fatal("the person is offline")
	}
	if got := br.Machines(key); len(got) != 2 {
		t.Fatalf("online machines = %v, want both computers", got)
	}
}

func TestBrokerAnswersOnTheNewestLink(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	attachAgent(t, br, key, "m1", t.TempDir(), Settings{}, nil)
	attachAgent(t, br, key, "m2", t.TempDir(), Settings{}, nil)
	resp, err := br.Call(context.Background(), key, Request{Op: OpPing})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Machine != "m2" {
		t.Fatalf("answered by %q, want the newest link", resp.Machine)
	}
}

func TestBrokerFallsBackWhenTheNewestLinkIsGone(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	attachAgent(t, br, key, "m1", t.TempDir(), Settings{}, nil)
	attachAgent(t, br, key, "m2", t.TempDir(), Settings{}, nil)
	br.mu.Lock()
	var newest *hubLink
	for _, l := range br.links[key] {
		if l.machine == "m2" {
			newest = l
		}
	}
	br.mu.Unlock()
	if newest == nil {
		t.Fatal("no link for m2")
	}
	newest.sess.Close()
	resp, err := br.Call(context.Background(), key, Request{Op: OpPing})
	if err != nil {
		t.Fatalf("the other computer could have answered: %v", err)
	}
	if resp.Machine != "m1" {
		t.Fatalf("answered by %q, want the computer that is still online", resp.Machine)
	}
}

// One computer may have a smaller file cap than another. That limit belongs
// to that computer alone, so the other one may serve the request.
func TestBrokerFallsBackWhenOneComputerHasTooSmallACap(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	dir := t.TempDir()
	big := filepath.Join(dir, "big.bin")
	if err := os.WriteFile(big, make([]byte, 2<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	small := Settings{FilesEnabled: true, Permission: PermissionFull, Roots: []Root{{Path: dir}}, MaxTransferMB: 1}
	large := Settings{FilesEnabled: true, Permission: PermissionFull, Roots: []Root{{Path: dir}}, MaxTransferMB: 50}
	attachAgent(t, br, key, "m1", dir, large, nil)
	attachAgent(t, br, key, "m2", dir, small, nil)
	resp, err := br.Call(context.Background(), key, Request{Op: OpCheckRead, BotID: "b1", Path: big})
	if err != nil {
		t.Fatalf("the other computer could have served it: %v", err)
	}
	if resp.Machine != "m1" {
		t.Fatalf("answered by %q, want the computer with the larger cap", resp.Machine)
	}
}

// A refusal by the person is the answer. It must not be answered by
// another computer of the same account.
func TestBrokerDoesNotTryAnotherComputerAfterThePersonDeclines(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	allowed := t.TempDir()
	other := t.TempDir()
	file := filepath.Join(other, "secret.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ask := Settings{FilesEnabled: true, Permission: PermissionAsk, ConfirmSeconds: 1, Roots: []Root{{Path: allowed}}}
	full := Settings{FilesEnabled: true, Permission: PermissionFull, Roots: []Root{{Path: other}}}
	attachAgent(t, br, key, "m1", other, full, nil)
	attachAgent(t, br, key, "m2", allowed, ask, func(context.Context, Prompt) Answer { return AnswerDeny })
	_, err := br.Call(context.Background(), key, Request{Op: OpCheckRead, BotID: "b1", Path: file})
	if CodeOf(err) != CodeDenied {
		t.Fatalf("error = %v, want the person's refusal", err)
	}
}

// Nobody answered the question on one computer. The other computer of the
// same person may still answer.
func TestBrokerFallsBackWhenOneComputerHasNobodyToAnswer(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The second computer does not have the file on its shared list,
	// so it asks and nobody answers there.
	ask := Settings{FilesEnabled: true, Permission: PermissionAsk, ConfirmSeconds: 1, Roots: []Root{{Path: t.TempDir()}}}
	full := Settings{FilesEnabled: true, Permission: PermissionFull, Roots: []Root{{Path: dir}}}
	attachAgent(t, br, key, "m1", dir, full, nil)
	attachAgent(t, br, key, "m2", dir, ask, func(ctx context.Context, p Prompt) Answer {
		<-ctx.Done()
		return AnswerDeny
	})
	resp, err := br.Call(context.Background(), key, Request{Op: OpCheckRead, BotID: "b1", Path: file})
	if err != nil {
		t.Fatalf("the other computer could have answered: %v", err)
	}
	if resp.Machine != "m1" {
		t.Fatalf("answered by %q, want the computer that answers", resp.Machine)
	}
}

// The bytes of one grant follow the approval that granted them.
func TestBrokerGrantFollowsTheApprovingComputer(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	attachAgent(t, br, key, "m1", t.TempDir(), Settings{}, nil)
	attachAgent(t, br, key, "m2", t.TempDir(), Settings{}, nil)
	conn, resp, err := br.OpenOn(context.Background(), key, "m1", Request{Op: OpPing})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Machine != "m1" {
		t.Fatalf("answered by %q, want the computer that approved the grant", resp.Machine)
	}
	conn.Close()
}

func TestBrokerCloseUserClosesEveryLink(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	first := attachAgent(t, br, key, "m1", t.TempDir(), Settings{}, nil)
	second := attachAgent(t, br, key, "m2", t.TempDir(), Settings{}, nil)
	br.CloseUser(key)
	for i, ended := range []chan struct{}{first, second} {
		select {
		case <-ended:
		case <-time.After(3 * time.Second):
			t.Fatalf("link %d stayed open after the person was revoked", i+1)
		}
	}
	if online, _, _ := br.Online(key); online {
		t.Fatal("the person is still online after the revocation")
	}
}
