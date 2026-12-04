package localrelay

import (
	"context"
	"testing"
)

// The caller may name the computer that should serve the request. That
// computer answers even when another one of the same person is newer.
func TestBrokerPinnedMachineAnswersBeforeTheNewerLink(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	pinned := &fakeMachine{machine: "m1", reply: func(Request) (Response, bool) {
		return Response{OK: true, Addr: "192.168.1.155:22"}, true
	}}
	newer := &fakeMachine{machine: "m2", reply: func(Request) (Response, bool) {
		return Response{OK: true, Addr: "10.0.0.9:22"}, true
	}}
	attachFake(t, br, key, pinned)
	attachFake(t, br, key, newer)
	resp, err := br.Call(context.Background(), key, Request{Op: OpCheckDial, Host: "192.168.1.155", Port: 22, Machine: "m1"})
	if err != nil {
		t.Fatalf("the named computer could not answer: %v", err)
	}
	if resp.Machine != "m1" {
		t.Fatalf("answered by %q, want the computer the caller named", resp.Machine)
	}
	if n := len(newer.requests()); n != 0 {
		t.Fatalf("the other computer was asked %d times although one was named", n)
	}
}

// A refusal by the person is never tried on another computer, not even
// when the caller named one.
func TestBrokerPinnedMachineDeniedDoesNotFallBack(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	pinned := &fakeMachine{machine: "m1", reply: func(Request) (Response, bool) {
		return Response{Code: CodeDenied, Error: "the person said no"}, true
	}}
	other := &fakeMachine{machine: "m2", reply: func(Request) (Response, bool) {
		return Response{OK: true}, true
	}}
	attachFake(t, br, key, pinned)
	attachFake(t, br, key, other)
	_, err := br.Call(context.Background(), key, Request{Op: OpCheckDial, Host: "192.168.1.155", Port: 22, Machine: "m1"})
	if err == nil {
		t.Fatal("the refusal was answered by another computer")
	}
	if CodeOf(err) != CodeDenied {
		t.Fatalf("error = %v, want the refusal of the person", err)
	}
	if n := len(other.requests()); n != 0 {
		t.Fatalf("the other computer was asked %d times after a refusal", n)
	}
}

// A named computer that is not online is passed over: another computer of
// the same person may serve the request.
func TestBrokerPinnedMachineGoneFallsBackToAnotherComputer(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	only := &fakeMachine{machine: "m2", reply: func(Request) (Response, bool) {
		return Response{OK: true, Addr: "192.168.1.155:22"}, true
	}}
	attachFake(t, br, key, only)
	resp, err := br.Call(context.Background(), key, Request{Op: OpCheckDial, Host: "192.168.1.155", Port: 22, Machine: "m1"})
	if err != nil {
		t.Fatalf("no computer could answer: %v", err)
	}
	if resp.Machine != "m2" {
		t.Fatalf("answered by %q, want the computer that is online", resp.Machine)
	}
}

// The bytes of a file belong to one computer. Naming that computer keeps
// the bytes there.
func TestBrokerPinnedMachineKeepsTheFileBytes(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	owner := &fakeMachine{machine: "m1", reply: func(Request) (Response, bool) {
		return Response{OK: true, Size: 7}, true
	}}
	other := &fakeMachine{machine: "m2", reply: func(Request) (Response, bool) {
		return Response{OK: true, Size: 7}, true
	}}
	attachFake(t, br, key, owner)
	attachFake(t, br, key, other)
	resp, err := br.Call(context.Background(), key, Request{Op: OpRead, Path: "C:\\report.pdf", Machine: "m1"})
	if err != nil {
		t.Fatalf("the computer that holds the file could not answer: %v", err)
	}
	if resp.Machine != "m1" {
		t.Fatalf("answered by %q, want the computer that holds the file", resp.Machine)
	}
	if n := len(other.requests()); n != 0 {
		t.Fatalf("the other computer was asked %d times for someone else's file", n)
	}
}

// Without a name the newest live computer answers, as before.
func TestBrokerWithoutPinnedMachineKeepsTheNewestLink(t *testing.T) {
	br := &Broker{}
	key := UserKey("t1", "u1")
	older := &fakeMachine{machine: "m1", reply: func(Request) (Response, bool) {
		return Response{OK: true}, true
	}}
	newer := &fakeMachine{machine: "m2", reply: func(Request) (Response, bool) {
		return Response{OK: true}, true
	}}
	attachFake(t, br, key, older)
	attachFake(t, br, key, newer)
	resp, err := br.Call(context.Background(), key, Request{Op: OpCheckDial, Host: "192.168.1.155", Port: 22})
	if err != nil {
		t.Fatalf("no computer could answer: %v", err)
	}
	if resp.Machine != "m2" {
		t.Fatalf("answered by %q, want the newest live computer", resp.Machine)
	}
}
