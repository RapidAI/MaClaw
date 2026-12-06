package desktopd

import (
	"net/http"
	"testing"
)

// The pinned APKs come from f-droid.org. A host that cannot reach that
// host directly must still install them: the ADBKeyBoard IME is what
// carries Chinese text into an Android bot, and without it the text
// channel stays closed.
func TestAPKHTTPClientUsesTheEgressUpstreamProxy(t *testing.T) {
	upstream := "http://docker:secret@proxy.example:18082"
	svc := &Service{Egress: NewEgressSource("", EgressConfig{Upstream: upstream})}
	client := svc.apkHTTPClient()
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatal("the client has no transport")
	}
	req, err := http.NewRequest(http.MethodGet, "https://f-droid.org/repo/com.android.adbkeyboard_2.apk", nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := transport.Proxy(req)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("the pinned APK download did not use the egress proxy")
	}
	if got.Host != "proxy.example:18082" {
		t.Fatalf("proxy host %s", got.Host)
	}
	if got.User == nil || got.User.Username() != "docker" {
		t.Fatal("the proxy key did not reach the client")
	}
}

// The panel's egress file wins over the environment fallback, and the
// fallback is used while no panel file exists.
func TestAPKHTTPClientPrefersThePanelEgressOverTheFallback(t *testing.T) {
	dir := t.TempDir()
	src := NewEgressSource(dir, EgressConfig{Upstream: "http://fallback.example:1"})
	if err := src.Set(EgressConfig{Upstream: "http://panel.example:2"}); err != nil {
		t.Fatal(err)
	}
	svc := &Service{Egress: src}
	if got := svc.egressUpstreamProxy(); got != "http://panel.example:2" {
		t.Fatalf("upstream %s", got)
	}
}

func TestAPKHTTPClientFallsBackToTheEnvironmentUpstream(t *testing.T) {
	src := NewEgressSource("", EgressConfig{Upstream: "http://env.example:1"})
	svc := &Service{Egress: src}
	if got := svc.egressUpstreamProxy(); got != "http://env.example:1" {
		t.Fatalf("upstream %s", got)
	}
}

// Without an egress source there is nothing to chain to: the download goes
// the way every other outbound request on this host goes.
func TestAPKHTTPClientGoesDirectWithoutAnEgressSource(t *testing.T) {
	svc := &Service{}
	if got := svc.egressUpstreamProxy(); got != "" {
		t.Fatalf("upstream %s", got)
	}
}

// One client means one connection pool: the two pinned APK downloads share
// it. A panel change must still take effect on the next download.
func TestAPKHTTPClientIsReusedUntilTheUpstreamChanges(t *testing.T) {
	src := NewEgressSource(t.TempDir(), EgressConfig{Upstream: "http://proxy.example:1"})
	svc := &Service{Egress: src}
	first := svc.apkHTTPClient()
	if second := svc.apkHTTPClient(); second != first {
		t.Fatal("the client was rebuilt for the same upstream")
	}
	if err := src.Set(EgressConfig{Upstream: "http://proxy.example:2"}); err != nil {
		t.Fatal(err)
	}
	if third := svc.apkHTTPClient(); third == first {
		t.Fatal("the client was not rebuilt for a new upstream")
	}
}
