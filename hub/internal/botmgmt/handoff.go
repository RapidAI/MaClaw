package botmgmt

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// handoffConnTracker tracks every active upgraded net.Conn and streaming
// response body served under one collaboration handoff ticket. Calling
// CloseAll() closes every tracked closer immediately so Go's ReverseProxy
// io.Copy terminates in <1ms for both direct containers and viaNode tunnels.
type handoffConnTracker struct {
	mu     sync.Mutex
	closed bool
	conns  map[io.Closer]struct{}
}

func newHandoffConnTracker() *handoffConnTracker {
	return &handoffConnTracker{conns: make(map[io.Closer]struct{})}
}

func (t *handoffConnTracker) IsClosed() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closed
}

func (t *handoffConnTracker) Track(c io.Closer) (untrack func(), ok bool) {
	if t == nil || c == nil {
		return func() {}, true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return func() {}, false
	}
	if t.conns == nil {
		t.conns = make(map[io.Closer]struct{})
	}
	t.conns[c] = struct{}{}
	return func() {
		t.mu.Lock()
		delete(t.conns, c)
		t.mu.Unlock()
	}, true
}

func (t *handoffConnTracker) CloseAll() {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	closers := make([]io.Closer, 0, len(t.conns))
	for c := range t.conns {
		closers = append(closers, c)
	}
	t.conns = nil
	t.mu.Unlock()
	for _, c := range closers {
		_ = c.Close()
	}
}

type trackedConn struct {
	net.Conn
	untrack func()
	once    sync.Once
}

func (c *trackedConn) Close() error {
	c.once.Do(func() {
		if c.untrack != nil {
			c.untrack()
		}
	})
	return c.Conn.Close()
}

type trackedReadCloser struct {
	io.ReadCloser
	untrack func()
	once    sync.Once
}

func (r *trackedReadCloser) Close() error {
	r.once.Do(func() {
		if r.untrack != nil {
			r.untrack()
		}
	})
	return r.ReadCloser.Close()
}

type trackingResponseWriter struct {
	http.ResponseWriter
	tracker *handoffConnTracker
}

func (w *trackingResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *trackingResponseWriter) Flush() {
	if fl, ok := w.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (w *trackingResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("response writer does not support hijack")
	}
	conn, brw, err := hj.Hijack()
	if err != nil {
		return nil, nil, err
	}
	untrack, ok := w.tracker.Track(conn)
	if !ok {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("collab desktop handoff revoked")
	}
	return &trackedConn{Conn: conn, untrack: untrack}, brw, nil
}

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

	// Collaboration-scoped desktop fields. Empty collabID means this is an
	// owner handoff token (original 2h behavior, completely isolated from
	// collaborator token reuse).
	tenantID      string
	collabID      string
	guestBotID    string
	viewerUserID  string
	viewerContact string
	readOnly      bool
	issuedAt      time.Time
	maxUntil      time.Time
	tracker       *handoffConnTracker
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
	bearer := ""
	if parsed.User != nil {
		bearer, _ = parsed.User.Password()
	}
	base, ok := handoffBase(parsed.Path)
	if !ok {
		return ""
	}
	origin := parsed.Scheme + "://" + parsed.Host
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handoff == nil {
		s.handoff = map[string]handoffView{}
	}
	token := ""
	for key, view := range s.handoff {
		if !now.Before(view.until) {
			if view.tracker != nil {
				view.tracker.CloseAll()
			}
			delete(s.handoff, key)
			continue
		}
		// Never reuse a collaboration token for an owner session (or vice versa).
		if view.collabID != "" {
			continue
		}
		// Reuse an existing live token for the exact same upstream target so
		// repeated session/view polls never churn the handoff URL and reload
		// the viewer iframe (which causes 0.5Hz flickering).
		if token == "" && view.origin == origin && view.base == base && view.bearer == bearer && view.desktopKey == desktopKey {
			token = key
			view.until = now.Add(2 * time.Hour)
			s.handoff[key] = view
		}
	}
	if token == "" {
		var buf [32]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return ""
		}
		token = hex.EncodeToString(buf[:])
		s.handoff[token] = handoffView{origin: origin, base: base, until: now.Add(2 * time.Hour), bearer: bearer, desktopKey: desktopKey}
	}
	// A page that is not a noVNC page - a computer that shows its own screen
	// as a picture - keeps its own name. The viewer asks for the H.264
	// stream of a noVNC page, and a picture page has no stream to ask for.
	if page := handoffPageName(parsed.Path); page != "vnc.html" {
		return "/api/v1/desktop-handoff/" + token + "/" + page
	}
	socketPath := "api/v1/desktop-handoff/" + token + "/websockify"
	return "/api/v1/desktop-handoff/" + token + "/vnc.html?autoconnect=1&resize=scale&reconnect=1&reconnect_delay=1000&path=" + url.QueryEscape(socketPath)
}

// gateCollabDesktopHandoff mints or reuses a collaboration-scoped handoff
// token strictly isolated from owner tokens and separated by readOnly mode
// (T_view vs T_ctrl).
func (s *Service) gateCollabDesktopHandoff(raw, desktopKey, tenantID, collabID, guestBotID, viewerUserID, viewerContact string, readOnly bool, ttl, maxTTL time.Duration) (gatedURL, token string, mintedNew bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", "", false
	}
	if !HandoffOriginDialable(parsed.Host) {
		log.Printf("[botmgmt] collab desktop handoff refused undialable origin %q", parsed.Host)
		return "", "", false
	}
	bearer := ""
	if parsed.User != nil {
		bearer, _ = parsed.User.Password()
	}
	base, ok := handoffBase(parsed.Path)
	if !ok {
		return "", "", false
	}
	origin := parsed.Scheme + "://" + parsed.Host
	now := s.now()
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	if maxTTL < ttl {
		maxTTL = ttl
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handoff == nil {
		s.handoff = map[string]handoffView{}
	}
	for key, view := range s.handoff {
		if !now.Before(view.until) || (view.tracker != nil && view.tracker.IsClosed()) {
			if view.tracker != nil {
				view.tracker.CloseAll()
			}
			delete(s.handoff, key)
			continue
		}
		if token == "" &&
			view.tenantID == tenantID &&
			view.collabID == collabID &&
			view.guestBotID == guestBotID &&
			view.viewerUserID == viewerUserID &&
			view.readOnly == readOnly &&
			view.origin == origin &&
			view.base == base &&
			view.bearer == bearer &&
			view.desktopKey == desktopKey {
			token = key
			nextUntil := now.Add(ttl)
			if !view.maxUntil.IsZero() && nextUntil.After(view.maxUntil) {
				nextUntil = view.maxUntil
			}
			if nextUntil.After(view.until) {
				view.until = nextUntil
				s.handoff[key] = view
			}
		}
	}
	if token == "" {
		var buf [32]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return "", "", false
		}
		token = hex.EncodeToString(buf[:])
		s.handoff[token] = handoffView{
			origin:        origin,
			base:          base,
			until:         now.Add(ttl),
			bearer:        bearer,
			desktopKey:    desktopKey,
			tenantID:      tenantID,
			collabID:      collabID,
			guestBotID:    guestBotID,
			viewerUserID:  viewerUserID,
			viewerContact: viewerContact,
			readOnly:      readOnly,
			issuedAt:      now,
			maxUntil:      now.Add(maxTTL),
			tracker:       newHandoffConnTracker(),
		}
		mintedNew = true
	}
	page := handoffPageName(parsed.Path)
	if page != "vnc.html" {
		if readOnly {
			return "/api/v1/desktop-handoff/" + token + "/" + page + "?view_only=1", token, mintedNew
		}
		return "/api/v1/desktop-handoff/" + token + "/" + page + "?view_only=0", token, mintedNew
	}
	if readOnly {
		// Fail-closed read-only: use native H.264 stream page with view_only=1
		// (websockify upgrades are refused at the proxy for readOnly tickets).
		return "/api/v1/desktop-handoff/" + token + "/h264.html?view_only=1", token, mintedNew
	}
	socketPath := "api/v1/desktop-handoff/" + token + "/websockify"
	return "/api/v1/desktop-handoff/" + token + "/vnc.html?autoconnect=1&resize=scale&reconnect=1&reconnect_delay=1000&path=" + url.QueryEscape(socketPath), token, mintedNew
}

// revokeCollabHandoffsLocked closes and deletes matching collaboration handoff
// tokens. When controlOnly is true, only readOnly==false (T_ctrl) tokens are
// revoked so read-only viewers (T_view) smoothly stay connected.
// Callers hold s.mu.
func (s *Service) revokeCollabHandoffsLocked(tenantID, collabID, guestBotID string, controlOnly bool) int {
	revoked := 0
	for tok, view := range s.handoff {
		if view.collabID == "" {
			continue
		}
		if tenantID != "" && view.tenantID != "" && view.tenantID != tenantID {
			continue
		}
		if collabID != "" && view.collabID != collabID {
			continue
		}
		if guestBotID != "" && view.guestBotID != guestBotID {
			continue
		}
		if controlOnly && view.readOnly {
			continue
		}
		if view.tracker != nil {
			view.tracker.CloseAll()
		}
		delete(s.handoff, tok)
		revoked++
	}
	return revoked
}

// extendCollabControlHandoffLocked advances T_ctrl.until on heartbeat without
// exceeding view.maxUntil. Callers hold s.mu.
func (s *Service) extendCollabControlHandoffLocked(tenantID, collabID, guestBotID, viewerUserID string, newUntil time.Time) {
	for tok, view := range s.handoff {
		if view.collabID != collabID || view.guestBotID != guestBotID || view.viewerUserID != viewerUserID || view.readOnly {
			continue
		}
		if tenantID != "" && view.tenantID != "" && view.tenantID != tenantID {
			continue
		}
		if view.tracker != nil && view.tracker.IsClosed() {
			delete(s.handoff, tok)
			continue
		}
		target := newUntil
		if !view.maxUntil.IsZero() && target.After(view.maxUntil) {
			target = view.maxUntil
		}
		if target.After(view.until) {
			view.until = target
			s.handoff[tok] = view
		}
	}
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
		if !now.Before(view.until) || (view.tracker != nil && view.tracker.IsClosed()) {
			if view.tracker != nil {
				view.tracker.CloseAll()
			}
			delete(s.handoff, token)
			continue
		}
		// Preserve collabID/guestBotID/viewerUserID/readOnly/tracker and NEVER
		// extend view.until on refresh.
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
	if !ok || !s.now().Before(view.until) {
		return false
	}
	if view.tracker != nil && view.tracker.IsClosed() {
		return false
	}
	return true
}

// HandoffOriginDialable is the dial check a published desktop origin must
// pass before a handoff token may point at it. Tests stub it because their
// fake upstreams listen on loopback.
var HandoffOriginDialable = dialableHandoffHost

// dialableHandoffHost reports whether a published desktop origin can be
// dialed from Hub. The rule is shared with the admin page's diagnosis, so
// the panel and this gate always agree about one address.
func dialableHandoffHost(hostport string) bool {
	return desktop.DialableOrigin(hostport)
}

func (s *Service) handoffOrigin(token string) string {
	if s == nil || !validHandoffToken(token) {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	view, ok := s.handoff[token]
	if !ok || !s.now().Before(view.until) || (view.tracker != nil && view.tracker.IsClosed()) {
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
	if !ok || !s.now().Before(view.until) || (view.tracker != nil && view.tracker.IsClosed()) {
		if ok && view.tracker != nil {
			view.tracker.CloseAll()
		}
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

// ProxyDesktopHandoff serves noVNC / H.264 / host viewer through Hub for one issued token.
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
	if view.collabID != "" {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
	}
	if view.readOnly {
		// Fail-closed protocol-level read-only enforcement:
		// 1. Strict HTTP method allowlist (GET / HEAD only).
		// 2. Refuse websockify upgrades outright (no RFB write-frame bypass).
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"COLLAB_VIEW_ONLY","error":"read-only collaboration desktop ticket"}`))
			return
		}
		if strings.EqualFold(path.Base(rest), "websockify") {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"COLLAB_VIEW_ONLY","error":"websockify is forbidden on read-only collaboration ticket"}`))
			return
		}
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
	rewrittenQuery := r.URL.RawQuery
	if view.readOnly {
		q := r.URL.Query()
		q.Del("input")
		q.Set("view_only", "1")
		rewrittenQuery = q.Encode()
	}
	outW := w
	if view.tracker != nil {
		if view.tracker.IsClosed() {
			http.NotFound(w, r)
			return
		}
		outW = &trackingResponseWriter{ResponseWriter: w, tracker: view.tracker}
	}
	proxy := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = upstreamPath
			pr.Out.URL.RawPath = ""
			pr.Out.URL.RawQuery = rewrittenQuery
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
			// websockify's 404.
			if resp.StatusCode == http.StatusNotFound && path.Base(rest) == "h264.html" {
				if view.readOnly {
					// Do not redirect read-only collab viewers to vnc.html
					// (which would loop against blocked websockify).
					_ = resp.Body.Close()
					msg := `{"code":"DESKTOP_READONLY_STREAM_UNSUPPORTED","error":"该桌面容器版本过旧，暂不支持只读观看"}`
					resp.StatusCode = http.StatusNotImplemented
					resp.Status = "501 Not Implemented"
					resp.Header.Set("Content-Type", "application/json; charset=utf-8")
					resp.Header.Set("Cache-Control", "no-store")
					resp.Header.Del("Location")
					resp.Body = io.NopCloser(strings.NewReader(msg))
					resp.ContentLength = int64(len(msg))
				} else if location := h264FallbackLocation(r.URL.Query().Get("vnc")); location != "" {
					resp.StatusCode = http.StatusFound
					resp.Status = "302 Found"
					resp.Header.Set("Location", location)
					resp.Header.Set("Cache-Control", "no-store")
				}
			}
			if view.collabID != "" {
				resp.Header.Set("Cache-Control", "no-store")
				resp.Header.Set("Referrer-Policy", "no-referrer")
			}
			if view.tracker != nil && resp.Body != nil {
				untrack, ok := view.tracker.Track(resp.Body)
				if !ok {
					_ = resp.Body.Close()
					return fmt.Errorf("collab desktop handoff revoked")
				}
				resp.Body = &trackedReadCloser{ReadCloser: resp.Body, untrack: untrack}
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
	proxy.ServeHTTP(outW, r)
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
