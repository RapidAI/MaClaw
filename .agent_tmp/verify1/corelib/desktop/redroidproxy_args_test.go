package desktop

import (
	"strings"
	"testing"
)

// joinADB flattens the ordered argv list into one string per command for
// substring assertions.
func joinADB(cmds [][]string) []string {
	out := make([]string, len(cmds))
	for i, c := range cmds {
		out[i] = strings.Join(c, " ")
	}
	return out
}

func TestRedroidSetProxyADBArgsWritesHostPort(t *testing.T) {
	cmds := RedroidSetProxyADBArgs(23456, "172.17.0.1:18083")
	if len(cmds) != 2 {
		t.Fatalf("want 2 cmds, got %d", len(cmds))
	}
	joined := joinADB(cmds)
	for i, j := range joined {
		if !strings.HasPrefix(j, "adb -s 127.0.0.1:23456 ") {
			t.Fatalf("cmd %d missing serial prefix: %q", i, j)
		}
	}
	if !strings.Contains(joined[0], "settings put global http_proxy 172.17.0.1:18083") {
		t.Fatalf("proxy write cmd %q", joined[0])
	}
	want := "settings put global global_http_proxy_exclusion_list " + RedroidProxyNoProxy
	if !strings.Contains(joined[1], want) {
		t.Fatalf("exclusion cmd %q, want it to contain %q", joined[1], want)
	}
}

func TestRedroidSetProxyADBArgsClearsWithColonZero(t *testing.T) {
	for _, in := range []string{"", "   "} {
		cmds := RedroidSetProxyADBArgs(23456, in)
		joined := joinADB(cmds)
		if !strings.Contains(joined[0], "settings put global http_proxy :0") {
			t.Fatalf("empty input %q must clear with :0, got %q", in, joined[0])
		}
		// The exclusion list is written even on the clearing path so a stale
		// bypass never survives a reconfigure.
		if !strings.Contains(joined[1], "global_http_proxy_exclusion_list") {
			t.Fatalf("clearing path must still write exclusion list: %q", joined[1])
		}
	}
}

func TestRedroidSetProxyADBArgsTrimsWhitespace(t *testing.T) {
	cmds := RedroidSetProxyADBArgs(23456, "  10.0.0.5:8080  ")
	joined := joinADB(cmds)
	if !strings.Contains(joined[0], "http_proxy 10.0.0.5:8080") {
		t.Fatalf("whitespace must be trimmed: %q", joined[0])
	}
}

func TestRedroidSetProxyADBArgsNoUserinfoPassthrough(t *testing.T) {
	// The constructor takes hostport verbatim — it never invents a scheme or
	// credentials. Anything smuggled in would land in the argv, so this test
	// pins that the happy path contains exactly the given host:port and the
	// serial comes only from hostPort.
	cmds := RedroidSetProxyADBArgs(23456, "10.0.0.5:8080")
	joined := strings.Join(joinADB(cmds), "\n")
	if strings.Contains(joined, "http://") || strings.Contains(joined, "https://") || strings.Contains(joined, "@") {
		t.Fatalf("constructor must not introduce scheme/userinfo:\n%s", joined)
	}
}

func TestRedroidProxyNoProxyMatchesLinuxContract(t *testing.T) {
	if RedroidProxyNoProxy != "localhost,127.0.0.1,::1" {
		t.Fatalf("exclusion list drifted from the Linux desktopProxyNoProxy contract: %q", RedroidProxyNoProxy)
	}
}
