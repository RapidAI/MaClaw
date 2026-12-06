package desktopd

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"strings"
)

// apkproxy.go gives this process's own outbound HTTP the same egress proxy
// the desktops chain to.
//
// The two pinned APKs come from f-droid.org. A host that cannot reach that
// host directly — a mainland desktopd — must still be able to install them,
// because the ADBKeyBoard IME is what carries Chinese text into an Android
// bot. Without the proxy the download times out, the IME never lands, and
// the text channel stays closed.
//
// The proxy is resolved per download instead of being baked into a client:
// the admin panel edits the egress file, and the next download must use the
// new upstream without a restart.

// egressUpstreamProxy returns the proxy URL this process chains its own
// downloads through: the admin panel's egress file when it is the source,
// otherwise the DESKTOPD_UPSTREAM_PROXY fallback the source was built with.
// Empty means direct egress.
func (s *Service) egressUpstreamProxy() string {
	if s == nil || s.Egress == nil {
		return ""
	}
	cfg, _, err := s.Egress.Get()
	if err != nil {
		// The panel file is malformed. The reason can carry the proxy
		// key, so it is not repeated here; the panel says the same
		// thing with the key redacted.
		log.Printf("[desktopd] apk download: the egress config is unusable; this download goes direct")
		return ""
	}
	return strings.TrimSpace(cfg.Upstream)
}

// apkHTTPClient builds the client the pinned APK downloads use.
//
// The transport keeps the environment proxy (HTTP_PROXY / HTTPS_PROXY) when
// no egress upstream is configured, so a deployment that only sets the
// environment keeps working. The redirect policy stays the official-host
// one: a compromised redirect must not leave f-droid.org.
//
// The client is kept per service and rebuilt only when the upstream
// changes. One transport means one connection pool: the ADBKeyBoard and the
// F-Droid downloads share it instead of every download leaving a pool of
// idle connections behind.
func (s *Service) apkHTTPClient() *http.Client {
	upstream := s.egressUpstreamProxy()
	s.apkHTTPMu.Lock()
	defer s.apkHTTPMu.Unlock()
	if s.apkHTTP != nil && s.apkHTTPUpstream == upstream {
		return s.apkHTTP
	}
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		base = &http.Transport{Proxy: http.ProxyFromEnvironment}
	}
	transport := base.Clone()
	if upstream != "" {
		u, err := url.Parse(upstream)
		if err != nil || u == nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			// The URL carries the proxy key as userinfo, so the reason
			// is logged without the URL itself.
			log.Printf("[desktopd] apk download: the egress upstream is not a usable proxy URL; this download goes direct")
		} else {
			transport.Proxy = http.ProxyURL(u)
		}
	}
	s.apkHTTP = &http.Client{
		Transport:     transport,
		CheckRedirect: officialHostCheckRedirect,
	}
	s.apkHTTPUpstream = upstream
	return s.apkHTTP
}

// apkHTTPGet is the GET of one pinned APK, through the egress proxy.
func (s *Service) apkHTTPGet(ctx context.Context, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	return s.apkHTTPClient().Do(req)
}
