package guiapp

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func testLocalRelaySSHKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// lan_copy pins the first SSH host key seen for a host and refuses a changed
// key until the person removes that entry from the host key file.
func TestRememberLocalRelayHostKeyPinsFirstKeyAndRefusesAChange(t *testing.T) {
	withLocalRelayDataDir(t)
	first := testLocalRelaySSHKey(t)
	second := testLocalRelaySSHKey(t)
	if err := rememberLocalRelayHostKey("GPU.Lab:22", first); err != nil {
		t.Fatal(err)
	}
	if err := rememberLocalRelayHostKey("gpu.lab:22", first); err != nil {
		t.Fatalf("the same key was refused: %v", err)
	}
	if _, err := os.Stat(localRelayHostKeysPath()); err != nil {
		t.Fatalf("the pinned key was not saved: %v", err)
	}
	err := rememberLocalRelayHostKey("gpu.lab:22", second)
	if err == nil || !strings.Contains(err.Error(), "主机密钥") {
		t.Fatalf("a changed host key was accepted: %v", err)
	}
	// Another host is pinned independently.
	if err := rememberLocalRelayHostKey("nas.lan:2222", second); err != nil {
		t.Fatalf("another host: %v", err)
	}
}
