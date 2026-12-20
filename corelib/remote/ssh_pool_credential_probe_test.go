package remote

import (
	"crypto/rand"
	"crypto/rsa"
	"net"
	"strconv"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"
)

func probeSigner(t *testing.T) ssh.Signer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func probeAddr(t *testing.T, addr string) (string, int) {
	t.Helper()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	p, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return host, p
}

// TestProbeWrongPasswordReusesPooledClient checks whether a second Acquire
// with a WRONG password is handed the first connection without a new dial.
func TestProbeWrongPasswordReusesPooledClient(t *testing.T) {
	var dials int32
	addr := startTestPasswordSSHServerCounted(t, probeSigner(t), "znsoft", "correct-pw", &dials)
	host, port := probeAddr(t, addr)
	pool := NewSSHPool()
	good := SSHHostConfig{Host: host, Port: port, User: "znsoft", Password: "correct-pw", AuthMethod: "password"}
	if _, err := pool.Acquire(good); err != nil {
		t.Fatalf("good acquire: %v", err)
	}
	if got := atomic.LoadInt32(&dials); got != 1 {
		t.Fatalf("dials after good acquire = %d, want 1", got)
	}
	bad := SSHHostConfig{Host: host, Port: port, User: "znsoft", Password: "wrong-pw", AuthMethod: "password"}
	client, err := pool.Acquire(bad)
	if err != nil {
		t.Logf("bad acquire ERRORED (credentials validated): %v", err)
		t.Logf("dials = %d", atomic.LoadInt32(&dials))
		return
	}
	defer client.Close()
	t.Logf("bad acquire SUCCEEDED without validating password; dials = %d (1 means pooled client borrowed)", atomic.LoadInt32(&dials))
}
