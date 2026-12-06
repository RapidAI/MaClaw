package botmgmt

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"time"
)

type handoffView struct {
	origin string
	// base is the upstream directory in front of vnc.html. Empty means the
	// page is at the origin root, which is the historical host:port URL.
	// A tunnel URL keeps /v1/desktops/tunnel/<key>/vnc so websockify is not
	// requested from the API root.
	base  string
	until time.Time
	// bearer is the Docker-side noVNC gate token taken from the raw URL's
	// userinfo. The proxy attaches it so the published port can require it.
	bearer string
	// desktopKey is the desktop user this token was issued for. A container
	// restart changes the gate bearer but the browser still holds this token,
	// so a later live address can retarget the same view.
	desktopKey string
}

// gateDesktopHandoff hides the Docker host's noVNC port behind Hub.
// The GUI loads this path on Hub. The dockerd domain keeps proxying only the API.
// The token means the person is looking at the screen for two hours. Looking
// it up does not extend that time, does not refresh last_used, and does not
// stop or start the container. Sleep stays on the idle path.
func (s *Service) gateDesktopHandoff(raw, desktopKey string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return ""
	}
	if !HandoffOriginDialable(parsed.Host) {
		log.Printf("[botmgmt] desktop handoff refused undialable origin %q", parsed.Host)
		return ""
	}
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return ""
	}
	token := hex.EncodeToString(buf[:])
	bearer := ""
	if parsed.User != nil {
		bearer, _ = parsed.User.Password()
	}
	base, ok := handoffBase(parsed.Path)
	if !ok {
		return ""
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handoff == nil {
		s.handoff = map[string]handoffView{}
	}
	for key, view := range s.handoff {
		if !now.Before(view.until) {
			delete(s.handoff, key)
		}
	}
	s.handoff[token] = handoffView{origin: parsed.Scheme + "://" + parsed.Host, base: base, until: now.Add(2 * time.Hour), bearer: bearer, desktopKey: desktopKey}
	// A page that is not a noVNC page - a computer that shows its own screen
	// as a picture - keeps its own name. The viewer asks for the H.264
	// stream of a noVNC page, and a picture page has no stream to ask for.
	if page := handoffPageName(parsed.Path); page != "vnc.html" {
		return "/api/v1/desktop-handoff/" + token + "/" + page
	}
	socketPath := "api/v1/desktop-handoff/" + token + "/websockify"
	return "/api/v1/desktop-handoff/" + token + "/vnc.html?autoconnect=1&resize=scale&reconnect=1&reconnect_delay=1000&path=" + url.QueryEscape(socketPath)
}

// refreshDesktopHandoff retargets tokens already handed to the browser when
// the same desktop user's live address changes its gate bearer. A container
// restart keeps the viewer path but replaces the token inside the container;
// leaving the old bearer on an issued token makes the tunnel answer 502.
func (s *Service) refreshDesktopHandoff(desktopKey, raw string) {
	if s == nil || strings.TrimSpace(desktopKey) == "" {
		return
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return
	}
	// A token already handed out keeps its last dialable origin: retargeting
	// it to an address Hub cannot reach turns a working viewer into a 502.
	if !HandoffOriginDialable(parsed.Host) {
		log.Printf("[botmgmt] desktop handoff retarget refused undialable origin %q", parsed.Host)
		return
	}
	base, ok := handoffBase(parsed.Path)
	if !ok {
		return
	}
	bearer := ""
	if parsed.User != nil {
		bearer, _ = parsed.User.Password()
	}
	origin := parsed.Scheme + "://" + parsed.Host
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for token, view := range s.handoff {
		if view.desktopKey != desktopKey {
			continue
		}
		if !now.Before(view.until) {
			delete(s.handoff, token)
			continue
		}
		view.origin = origin
		view.base = base
		view.bearer = bearer
		s.handoff[token] = view
	}
}

// handoffTokenAliveLocked reports whether an issued handoff token still maps
// to a live origin. Callers hold s.mu. A gated URL whose token aged out (or
// was never re-seeded after a restart) is dead: serving it paints a black
// frame that nothing repairs because rememberDesktopView's raw comparison
// never remints.
func (s *Service) handoffTokenAliveLocked(token string) bool {
	view, ok := s.handoff[token]
	return ok && s.now().Before(view.until)
}

// HandoffOriginDialable is the dial check a published desktop origin must
// pass before a handoff token may point at it. Tests stub it because their
// fake upstreams listen on loopback.
var HandoffOriginDialable = dialableHandoffHost

// dialableHandoffHost reports whether a published desktop origin can be
// dialed from Hub. Loopback, unspecified, and localhost literally mean "the
// dialer itself": an intranet desktopd publishes such an address on purpose
// and expects Hub to rewrite it onto the node tunnel first. Handing the raw
// address out makes the proxy dial Hub's own port — another desktopd that
// answers 502 for every key it does not host.
func dialableHandoffHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	host = strings.ToLower(strings.TrimSpace(strings.Trim(host, "[]")))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return true
	}
	return !ip.IsLoopback() && !ip.IsUnspecified()
}

func (s *Service) handoffOrigin(token string) string {
	if s == nil || !validHandoffToken(token) {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	view, ok := s.handoff[token]
	if !ok || !s.now().Before(view.until) {
		delete(s.handoff, token)
		return ""
	}
	return view.origin
}

// handoffViewFor returns the full stored view, including the upstream bearer.
func (s *Service) handoffViewFor(token string) (handoffView, bool) {
	if s == nil || !validHandoffToken(token) {
		return handoffView{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	view, ok := s.handoff[token]
	if !ok || !s.now().Before(view.until) {
		delete(s.handoff, token)
		return handoffView{}, false
	}
	return view, true
}

// handoffBaseFromRaw recovers the upstream directory from the saved noVNC
// URL. A restart keeps the token, and the tunnel prefix has to come back
// with it or the picture is requested from the origin root.
func handoffBaseFromRaw(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return ""
	}
	base, ok := handoffBase(parsed.Path)
	if !ok {
		return ""
	}
	return base
}

// handoffPageName is the page a published desktop answer points at. Only a
// file name is kept: anything else is the historical noVNC page.
func handoffPageName(urlPath string) string {
	name := path.Base(urlPath)
	if name == "." || name == "/" || !strings.Contains(name, ".") {
		return "vnc.html"
	}
	return name
}

// handoffBase is the directory of the upstream noVNC page. "/" means the
// historical URL had no prefix, so the proxy keeps requesting /vnc.html.
// A path that climbs out is refused.
func handoffBase(urlPath string) (string, bool) {
	if strings.Contains(urlPath, "..") || strings.Contains(urlPath, `\`) {
		return "", false
	}
	dir := path.Dir(urlPath)
	if dir == "/" || dir == "." || dir == "" {
		return "", true
	}
	return dir, true
}

func validHandoffToken(token string) bool {
	if len(token) != 64 {
		return false
	}
	for _, ch := range token {
		switch {
		case ch >= '0' && ch <= '9', ch >= 'a' && ch <= 'f':
		default:
			return false
		}
	}
	return true
}

// ProxyDesktopHandoff serves noVNC through Hub for one issued token.
func (s *Service) ProxyDesktopHandoff(w http.ResponseWriter, r *http.Request, token, rest string) {
	rest = strings.TrimPrefix(rest, "/")
	if rest == "" || strings.Contains(rest, "..") || strings.Contains(rest, "\\") {
		http.NotFound(w, r)
		return
	}
	view, ok := s.handoffViewFor(token)
	if !ok {
		http.NotFound(w, r)
		return
	}
	target, err := url.Parse(view.origin)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	upstreamPath := "/" + rest
	if view.base != "" {
		upstreamPath = strings.TrimRight(view.base, "/") + "/" + rest
	}
	var transport http.RoundTripper
	viaNode := strings.HasSuffix(strings.ToLower(target.Hostname()), ".node.invalid")
	if viaNode {
		if s.NodeTransport != nil {
			transport = s.NodeTransport(target.Host)
		}
		if transport == nil {
			http.Error(w, "desktop handoff unavailable", http.StatusBadGateway)
			return
		}
	}
	proxy := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = upstreamPath
			pr.Out.URL.RawPath = ""
			pr.Out.URL.RawQuery = r.URL.RawQuery
			pr.Out.Host = target.Host
			if viaNode {
				// The node runs on someone else's machine. Hub cookies
				// are the viewer's Hub session, not the desktop's.
				pr.Out.Header.Del("Cookie")
			}
			// The published noVNC port requires the Docker-side gate token.
			// The person's browser cannot present it; Hub carries it here.
			if view.bearer != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+view.bearer)
			}
		},
		FlushInterval: -1,
		ModifyResponse: func(resp *http.Response) error {
			// A desktop whose supervisor predates the H.264 player (or
			// has it off without the redirect) answers h264.html with
			// websockify's 404. Send the person to the noVNC page the
			// GUI named in ?vnc= instead of a blank frame.
			if resp.StatusCode == http.StatusNotFound && path.Base(rest) == "h264.html" {
				if location := h264FallbackLocation(r.URL.Query().Get("vnc")); location != "" {
					resp.StatusCode = http.StatusFound
					resp.Status = "302 Found"
					resp.Header.Set("Location", location)
					resp.Header.Set("Cache-Control", "no-store")
				}
			}
			resp.Header.Del("X-Frame-Options")
			resp.Header.Set("Content-Security-Policy", "frame-ancestors *")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, "desktop handoff unavailable", http.StatusBadGateway)
			_ = err
		},
	}
	proxy.ServeHTTP(w, r)
}

// ParseHandoffPath splits a gated noVNC URL into the token and the upstream path.
func ParseHandoffPath(raw string) (token, rest string, err error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", "", err
	}
	const prefix = "/api/v1/desktop-handoff/"
	if !strings.HasPrefix(parsed.Path, prefix) {
		return "", "", fmt.Errorf("not a desktop handoff")
	}
	tail := strings.TrimPrefix(parsed.Path, prefix)
	token, rest, ok := strings.Cut(tail, "/")
	if !ok || !validHandoffToken(token) || rest == "" {
		return "", "", fmt.Errorf("not a desktop handoff")
	}
	return token, rest, nil
}

// h264FallbackLocation accepts only a sibling noVNC page ("vnc.html?..."),
// so the H.264 player's fallback is never an open redirect.
func h264FallbackLocation(target string) string {
	if !strings.HasPrefix(target, "vnc.html") || strings.ContainsAny(target, "\r\n\\") || strings.Contains(target, "//") {
		return ""
	}
	return target
}
