package remote

import (
	"sync/atomic"
	"testing"
)

// TestSSHPoolDoesNotBorrowAcrossSuppliedCredentials is the regression test
// for the 2026-12-20 incident: a connect that supplied a password was handed
// a pooled client authenticated by an earlier call, so the supplied
// password was never tested, the connect "worked", and every later fresh dial
// failed with an authentication error. A caller that supplies a password must
// get a connection authenticated with that password; a different password
// must dial (and fail) rather than borrow.
func TestSSHPoolDoesNotBorrowAcrossSuppliedCredentials(t *testing.T) {
	var dials int32
	addr := startTestPasswordSSHServerCounted(t, testSSHSigner(t), "znsoft", "correct-pw", &dials)
	host, port := testSSHHostPort(t, addr)
	pool := NewSSHPool()
	good := SSHHostConfig{Host: host, Port: port, User: "znsoft", Password: "correct-pw", AuthMethod: "password"}
	if _, err := pool.Acquire(good); err != nil {
		t.Fatalf("good acquire: %v", err)
	}
	if got := atomic.LoadInt32(&dials); got != 1 {
		t.Fatalf("dials after good acquire = %d, want 1", got)
	}
	// The same password reuses the pooled client.
	if _, err := pool.Acquire(good); err != nil {
		t.Fatalf("repeat good acquire: %v", err)
	}
	if got := atomic.LoadInt32(&dials); got != 1 {
		t.Fatalf("dials after repeat good acquire = %d, want 1 (pooled client reused)", got)
	}
	// A different password must dial and fail, not borrow the good client.
	bad := SSHHostConfig{Host: host, Port: port, User: "znsoft", Password: "wrong-pw", AuthMethod: "password"}
	if _, err := pool.Acquire(bad); err == nil {
		t.Fatal("wrong-password acquire succeeded by borrowing the pooled client")
	}
	if got := atomic.LoadInt32(&dials); got != 2 {
		t.Fatalf("dials after wrong-password acquire = %d, want 2 (fresh dial attempted)", got)
	}
}
