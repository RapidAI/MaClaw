package desktopd

import (
	"context"
	"strings"
	"testing"
)

// The resolvers are named by the operator, not guessed.
func TestRedroidDNSServersReadsTheEnvironment(t *testing.T) {
	t.Setenv("DESKTOPD_DNS_SERVERS", "223.5.5.5, 119.29.29.29")
	svc := &Service{}
	got := svc.redroidDNSServers()
	if len(got) != 2 || got[0] != "223.5.5.5" || got[1] != "119.29.29.29" {
		t.Fatalf("servers=%v", got)
	}
}

// An address that is not an ipv4 address cannot be a resolver, and one that
// carries a port would change the docker argv.
func TestRedroidDNSServersSkipsWhatIsNotAnAddress(t *testing.T) {
	t.Setenv("DESKTOPD_DNS_SERVERS", "223.5.5.5, 8.8.8.8:53, nonsense, ::1")
	svc := &Service{}
	got := svc.redroidDNSServers()
	if len(got) != 1 || got[0] != "223.5.5.5" {
		t.Fatalf("servers=%v", got)
	}
}

// An unset environment leaves the container alone.
func TestRedroidDNSServersIsEmptyWithoutTheEnvironment(t *testing.T) {
	t.Setenv("DESKTOPD_DNS_SERVERS", "")
	svc := &Service{}
	if got := svc.redroidDNSServers(); len(got) != 0 {
		t.Fatalf("servers=%v", got)
	}
}

// A container that was created before the resolvers were configured has no
// /etc/resolv.conf at all. The running container is repaired in place.
func TestApplyRedroidDNSWritesTheResolver(t *testing.T) {
	var seen []string
	svc := &Service{Run: func(_ context.Context, args ...string) (string, error) {
		seen = args
		return "", nil
	}}
	if err := svc.applyRedroidDNS(context.Background(), "maclaw-redroid-abc", []string{"223.5.5.5", "119.29.29.29"}); err != nil {
		t.Fatal(err)
	}
	if len(seen) == 0 {
		t.Fatal("docker was not called")
	}
	line := strings.Join(seen, " ")
	if !strings.Contains(line, "exec maclaw-redroid-abc sh -c") {
		t.Fatalf("argv=%v", seen)
	}
	if !strings.Contains(line, "nameserver 223.5.5.5") || !strings.Contains(line, "nameserver 119.29.29.29") {
		t.Fatalf("argv=%v", seen)
	}
	if !strings.Contains(line, "> /etc/resolv.conf") {
		t.Fatalf("argv=%v", seen)
	}
}

// Without a container or a resolver list there is nothing to write.
func TestApplyRedroidDNSDoesNothingWithoutServers(t *testing.T) {
	called := false
	svc := &Service{Run: func(context.Context, ...string) (string, error) {
		called = true
		return "", nil
	}}
	if err := svc.applyRedroidDNS(context.Background(), "maclaw-redroid-abc", nil); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("docker was called without a resolver list")
	}
}
