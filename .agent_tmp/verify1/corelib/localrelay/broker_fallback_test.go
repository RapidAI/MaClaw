package localrelay

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

// fakeMachine is one scripted computer. It answers every stream with the
// reply the test gives it and records what it was asked, so a test can see
// which computer answered and under which request id.
type fakeMachine struct {
	machine string
	// reply answers one request. ok=false means the machine stays silent:
	// the stream is kept open and no answer is written.
	reply func(req Request) (Response, bool)

	mu   sync.Mutex
	seen []Request
}

func (f *fakeMachine) requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Request, len(f.seen))
	copy(out, f.seen)
	return out
}

// attachFake joins one scripted computer to the broker.
func attachFake(t *testing.T, br *Broker, key string, f *fakeMachine) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	server, client := net.Pipe()
	sess, err := yamux.Server(server, YamuxConfig())
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			st, err := sess.AcceptStream()
			if err != nil {
				return
			}
			go func(st net.Conn) {
				defer st.Close()
				var req Request
				if err := ReadLine(st, &req); err != nil {
					return
				}
				f.mu.Lock()
				f.seen = append(f.seen, req)
				f.mu.Unlock()
				resp, ok := f.reply(req)
				if !ok {
					// Stay silent until the test ends.
					<-ctx.Done()
					return
				}
				_ = WriteLine(st, resp)
			}(st)
		}
	}()
	go br.Attach(ctx, key, f.machine, client)
	deadline := time.Now().Add(3 * time.Second)
	for {
		if ok, m, _ := br.Online(key); ok && m == f.machine {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("link %s never came up", f.machine)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// One logical request keeps one id, whichever computer answers it.
func TestBrokerOneRequestIDAcrossFallback(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	older := &fakeMachine{machine: "m1", reply: func(Request) (Response, bool) {
		return Response{OK: true}, true
	}}
	newer := &fakeMachine{machine: "m2", reply: func(Request) (Response, bool) {
		return Response{Code: CodeTooLarge, Error: "too big here"}, true
	}}
	attachFake(t, br, key, older)
	attachFake(t, br, key, newer)
	resp, err := br.Call(context.Background(), key, Request{Op: OpCheckDial, Host: "192.168.1.155", Port: 22})
	if err != nil {
		t.Fatalf("the other computer could have answered: %v", err)
	}
	if resp.Machine != "m1" {
		t.Fatalf("answered by %q, want the computer that could serve it", resp.Machine)
	}
	oldSeen, newSeen := older.requests(), newer.requests()
	if len(oldSeen) != 1 || len(newSeen) != 1 {
		t.Fatalf("requests seen: m1=%d m2=%d, want one each", len(oldSeen), len(newSeen))
	}
	if oldSeen[0].ID == "" {
		t.Fatal("the request carried no id")
	}
	if oldSeen[0].ID != newSeen[0].ID {
		t.Fatalf("one request got two ids: %q and %q", oldSeen[0].ID, newSeen[0].ID)
	}
}

// The bytes of a file belong to one computer. Another computer of the same
// person holds other files, so it must not answer for it.
func TestBrokerFileBytesStayOnTheirComputer(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	older := &fakeMachine{machine: "m1", reply: func(Request) (Response, bool) {
		return Response{OK: true, Size: 7}, true
	}}
	newer := &fakeMachine{machine: "m2", reply: func(Request) (Response, bool) {
		return Response{Code: CodeFailed, Error: "cannot open"}, true
	}}
	attachFake(t, br, key, older)
	attachFake(t, br, key, newer)
	_, err := br.Call(context.Background(), key, Request{Op: OpRead, Path: "C:\\report.pdf"})
	if err == nil {
		t.Fatal("the read was answered by another computer")
	}
	if CodeOf(err) != CodeFailed {
		t.Fatalf("error = %v, want the refusal of the computer that was asked", err)
	}
	if n := len(older.requests()); n != 0 {
		t.Fatalf("the other computer was asked %d times for someone else's file", n)
	}
}

// A read that belongs to one computer stays there even when that computer
// is gone: the other one has other files.
func TestBrokerPinnedFileDoesNotMoveToAnotherComputer(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	older := &fakeMachine{machine: "m1", reply: func(Request) (Response, bool) {
		return Response{OK: true, Size: 7}, true
	}}
	newer := &fakeMachine{machine: "m2", reply: func(Request) (Response, bool) {
		return Response{OK: true, Size: 7}, true
	}}
	attachFake(t, br, key, older)
	attachFake(t, br, key, newer)
	// m1 is gone; the grant that named it must not be served by m2.
	br.mu.Lock()
	for _, l := range br.links[key] {
		if l.machine == "m1" {
			l.sess.Close()
		}
	}
	br.mu.Unlock()
	_, _, err := br.OpenOn(context.Background(), key, "m1", Request{Op: OpRead, Path: "C:\\report.pdf"})
	if err == nil {
		t.Fatal("the file was served by a computer that does not hold it")
	}
	if n := len(newer.requests()); n != 0 {
		t.Fatalf("the other computer was asked %d times for someone else's file", n)
	}
}

// Every attempt shares one deadline, so a second computer does not get a
// second full wait.
func TestBrokerFallbackSharesOneDeadline(t *testing.T) {
	br := &Broker{OpenTimeout: 400 * time.Millisecond}
	key := UserKey("t1", "u1")
	older := &fakeMachine{machine: "m1", reply: func(Request) (Response, bool) {
		return Response{OK: true}, true
	}}
	silent := &fakeMachine{machine: "m2", reply: func(Request) (Response, bool) {
		return Response{}, false
	}}
	attachFake(t, br, key, older)
	attachFake(t, br, key, silent)
	started := time.Now()
	_, err := br.Call(context.Background(), key, Request{Op: OpCheckDial, Host: "192.168.1.155", Port: 22})
	elapsed := time.Since(started)
	if CodeOf(err) != CodeTimeout {
		t.Fatalf("error = %v, want a timeout", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("the request waited %s, want the one deadline", elapsed)
	}
	if n := len(older.requests()); n != 0 {
		t.Fatalf("a second attempt started after the deadline (%d requests)", n)
	}
}

// A computer that cannot reach the host is passed over: the other computer
// of the same person may reach it.
func TestBrokerDialRefusalFallsBackToAnotherComputer(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	older := &fakeMachine{machine: "m1", reply: func(Request) (Response, bool) {
		return Response{OK: true, Addr: "192.168.1.155:22"}, true
	}}
	newer := &fakeMachine{machine: "m2", reply: func(Request) (Response, bool) {
		return Response{Code: CodeFailed, Error: "host unreachable from here"}, true
	}}
	attachFake(t, br, key, older)
	attachFake(t, br, key, newer)
	resp, err := br.Call(context.Background(), key, Request{Op: OpDial, Host: "192.168.1.155", Port: 22})
	if err != nil {
		t.Fatalf("the other computer could have answered: %v", err)
	}
	if resp.Machine != "m1" {
		t.Fatalf("answered by %q, want the computer that can reach the host", resp.Machine)
	}
}
