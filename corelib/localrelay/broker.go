package localrelay

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
)

// Grant kinds.
const (
	KindToCloud = "to_cloud" // a local file into the cloud desktop
	KindToLocal = "to_local" // a cloud file onto the person's computer
	KindForward = "forward"  // container 127.0.0.1:port -> one LAN host:port
	KindSocks   = "socks"    // container SOCKS5 -> any approved LAN host:port
	KindACP     = "acp"      // the cloud bot -> the local ACP host on the person's computer
)

// ConnectPath is where the container helper connects with a grant token.
const ConnectPath = "/api/v1/desktop-services/relay/connect"

// TransferGrantTTL is how long a transfer token waits for the container.
const TransferGrantTTL = 15 * time.Minute

// TunnelMaxLife caps one tunnel even when it is busy.
const TunnelMaxLife = 24 * time.Hour

// UserKey names one person's link: tenant and owner user id.
func UserKey(tenant, user string) string {
	return strings.TrimSpace(tenant) + "\x00" + strings.TrimSpace(user)
}

// Grant is one token the cloud desktop may present to Hub.
type Grant struct {
	Token   string `json:"-"`
	ID      string `json:"id"`
	Key     string `json:"-"`
	BotID   string `json:"bot_id"`
	BotName string `json:"bot_name,omitempty"`
	// Caller is the kind of caller the grant was minted for. It rides the
	// grant because the connect path carries only a token: the person's
	// computer must know who is asking.
	Caller string `json:"caller,omitempty"`
	RunID  string `json:"run_id,omitempty"`
	Kind   string `json:"kind"`
	// ACPTarget is the local ACP target id an ACP grant was minted for.
	// Empty means the built-in default target (maclaw).
	ACPTarget string `json:"acp_target,omitempty"`
	LocalPath string `json:"local_path,omitempty"`
	Name      string `json:"name,omitempty"`
	Remote    string `json:"remote,omitempty"`
	Size      int64  `json:"size,omitempty"`
	MaxSize   int64  `json:"max_size,omitempty"`
	Host      string `json:"host,omitempty"`
	Port      int    `json:"port,omitempty"`
	// Machine is the computer that approved this grant. The bytes follow
	// to that same computer, not to whichever one answers next.
	Machine    string    `json:"machine,omitempty"`
	Created    time.Time `json:"created"`
	Expires    time.Time `json:"expires"`
	LastUsed   time.Time `json:"last_used"`
	Idle       time.Duration
	IdleMin    int    `json:"idle_minutes,omitempty"`
	Uses       int    `json:"uses"`
	MaxUses    int    `json:"-"`
	Active     int    `json:"active"`
	BytesUp    int64  `json:"bytes_to_lan"`
	BytesDown  int64  `json:"bytes_from_lan"`
	LastTarget string `json:"last_target,omitempty"`
	// seq is the order the grant was minted in. Two grants minted in the
	// same clock tick share their timestamp, and sorting by time alone
	// then leaves their order to the sort, so the same two tunnels
	// changed places from one listing to the next.
	seq uint64
}

type hubLink struct {
	sess    *yamux.Session
	machine string
	since   time.Time
}

// Broker is Hub's side: the person's links and the grants minted for their
// bots. Everything is in memory; a Hub restart drops grants, and the bot is
// told to open the tunnel again.
type Broker struct {
	mu sync.Mutex
	// links holds every live link of one person, oldest first. A person
	// may have more than one computer online at the same time.
	links  map[string][]*hubLink
	grants map[string]*Grant
	// nextSeq numbers the grants in the order they are minted.
	nextSeq uint64
	// Now is replaced by tests.
	Now func() time.Time
	// OpenTimeout bounds waiting for the GUI's first answer, which includes
	// the person reading a question. Default 10 minutes.
	OpenTimeout time.Duration
}

func (b *Broker) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

// Attach runs one GUI link until it ends. One person may have several
// computers online at the same time, so a new link does NOT close an older
// one. Closing it made two computers of the same account fight over the
// key: every new link dropped the other one, and every tunnel that was
// running died with it about half a minute later.
func (b *Broker) Attach(ctx context.Context, key, machine string, conn net.Conn) error {
	sess, err := yamux.Client(conn, YamuxConfig())
	if err != nil {
		conn.Close()
		return err
	}
	link := &hubLink{sess: sess, machine: machine, since: b.now()}
	b.mu.Lock()
	if b.links == nil {
		b.links = map[string][]*hubLink{}
	}
	b.links[key] = append(b.links[key], link)
	b.mu.Unlock()
	select {
	case <-ctx.Done():
	case <-sess.CloseChan():
	}
	sess.Close()
	b.mu.Lock()
	if list := b.links[key]; list != nil {
		for i, l := range list {
			if l == link {
				b.links[key] = append(list[:i:i], list[i+1:]...)
				break
			}
		}
		if len(b.links[key]) == 0 {
			delete(b.links, key)
		}
	}
	b.mu.Unlock()
	return nil
}

// CloseUser closes one person's relay link and revokes every grant minted for them.
func (b *Broker) CloseUser(key string) {
	b.closeKeyPrefix(key, true)
}

// CloseTenant closes every relay link and grant in one tenant.
func (b *Broker) CloseTenant(tenantID string) {
	b.closeKeyPrefix(strings.TrimSpace(tenantID)+"\x00", false)
}

func (b *Broker) closeKeyPrefix(prefix string, exact bool) {
	b.mu.Lock()
	var sessions []*yamux.Session
	for key, list := range b.links {
		if (exact && key == prefix) || (!exact && strings.HasPrefix(key, prefix)) {
			for _, link := range list {
				sessions = append(sessions, link.sess)
			}
			delete(b.links, key)
		}
	}
	for token, grant := range b.grants {
		if (exact && grant.Key == prefix) || (!exact && strings.HasPrefix(grant.Key, prefix)) {
			delete(b.grants, token)
		}
	}
	b.mu.Unlock()
	for _, sess := range sessions {
		_ = sess.Close()
	}
}

// Online reports the person's link: the newest one that is still up.
func (b *Broker) Online(key string) (bool, string, time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	list := b.links[key]
	for i := len(list) - 1; i >= 0; i-- {
		l := list[i]
		if l.sess == nil || l.sess.IsClosed() {
			continue
		}
		return true, l.machine, l.since
	}
	return false, "", time.Time{}
}

// Machines lists the computers of one person that are online right now,
// newest first. A computer that reconnected appears once: the caller picks
// a computer by id, so a repeat would only make the list harder to read.
func (b *Broker) Machines(key string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	seen := map[string]bool{}
	list := b.links[key]
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].sess == nil || list[i].sess.IsClosed() {
			continue
		}
		if seen[list[i].machine] {
			continue
		}
		seen[list[i].machine] = true
		out = append(out, list[i].machine)
	}
	return out
}

// ErrOffline is returned while the person's MaClaw app is not connected.
var ErrOffline = &Err{Code: CodeOffline, Message: "the MaClaw app on the person's computer is not connected to the server right now (closed, asleep, offline, or an older version without the local relay), so nothing on that computer can be reached; ask the person to open MaClaw on that computer"}

// Open sends req on a new stream and waits for the GUI's answer. On success
// the stream is returned for the bytes that follow.
func (b *Broker) Open(ctx context.Context, key string, req Request) (net.Conn, Response, error) {
	return b.OpenOn(ctx, key, "", req)
}

// OpenOn is Open on a named computer. A computer the caller named is
// authoritative: it serves the request or nobody does. Another computer of
// the same person holds other files and reaches other hosts, so answering
// in its place would silently move the work (a tunnel to 192.168.1.155 on
// another network may reach a different machine with that address). This
// is also what Grant.Machine promises: the bytes follow the approval that
// granted them.
func (b *Broker) OpenOn(ctx context.Context, key, machine string, req Request) (net.Conn, Response, error) {
	return b.OpenOnWithPayload(ctx, key, machine, req, nil)
}

// maxInlinePipelineBytes is the payload size threshold below which the request
// header line and payload are concatenated into a single yamux write (well
// below yamux's 1 MiB initial stream window, eliminating a full Hub<->GUI RTT).
const maxInlinePipelineBytes = 512 << 10

// OpenOnWithPayload opens a stream on the named computer like OpenOn, and when
// payload is non-empty pipelines it immediately after the JSON request line
// without waiting for the peer's ready response line first. This saves a full
// WAN round-trip for latency-sensitive streaming ops (e.g. OpAgentShareChat)
// while remaining 100% wire-compatible with older agents.
func (b *Broker) OpenOnWithPayload(ctx context.Context, key, machine string, req Request, payload []byte) (net.Conn, Response, error) {
	if machine == "" {
		// The caller may name the computer in the request itself.
		machine = strings.TrimSpace(req.Machine)
	}
	links := b.liveLinks(key)
	if len(links) == 0 {
		return nil, Response{}, ErrOffline
	}
	candidates := b.candidates(links, machine)
	if len(candidates) == 0 {
		if machine != "" {
			return nil, Response{}, &Err{Code: CodeOffline, Message: "the computer named in this request (" + machine + ") is not online right now; ask for status to see which computers are online"}
		}
		// The computer that approved this is gone.
		return nil, Response{}, ErrOffline
	}
	if req.ID == "" {
		// One logical request keeps one id, whichever computer answers it.
		req.ID = newID()
	}
	deadline := b.requestDeadline(ctx)
	var last error
	for _, l := range candidates {
		if time.Now().After(deadline) {
			break
		}
		st, resp, err := b.openOn(ctx, req, payload, l, deadline)
		if err == nil {
			return st, resp, nil
		}
		if ctx.Err() != nil {
			// The whole request ran out of time; another computer would
			// not have had one either.
			return nil, resp, err
		}
		if !tryAnotherLink(err, req, machine) {
			return nil, resp, err
		}
		last = err
	}
	if last == nil {
		if time.Now().After(deadline) {
			return nil, Response{}, &Err{Code: CodeTimeout, Message: "the person's computer did not answer in time"}
		}
		last = ErrOffline
	}
	return nil, Response{}, last
}

// candidates are the links that may serve this request, best first.
func (b *Broker) candidates(links []*hubLink, machine string) []*hubLink {
	if machine == "" {
		return links
	}
	// The caller named one computer: it answers or nobody does. The
	// newest of that computer's links serves the request, so a reconnect
	// does not hide it.
	for _, l := range links {
		if l.machine == machine {
			return []*hubLink{l}
		}
	}
	return nil
}

// opCarriesMachineFiles reports whether the bytes of this op come from or go
// to the files of one specific computer.
func opCarriesMachineFiles(op string) bool {
	switch op {
	case OpRead, OpWrite, OpACP:
		return true
	}
	return false
}

// requestDeadline is the moment the whole request gives up. Every attempt
// shares it, so a request that is tried on a second computer does not get a
// second full wait.
func (b *Broker) requestDeadline(ctx context.Context) time.Time {
	wait := b.OpenTimeout
	if wait <= 0 {
		wait = 10 * time.Minute
	}
	deadline := time.Now().Add(wait)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	return deadline
}

var brokerRespBufReaderPool = sync.Pool{
	New: func() any { return bufio.NewReaderSize(nil, 4<<10) },
}

// openOn is one attempt on one link.
func (b *Broker) openOn(ctx context.Context, req Request, payload []byte, l *hubLink, deadline time.Time) (net.Conn, Response, error) {
	if l == nil || l.sess == nil || l.sess.IsClosed() {
		return nil, Response{}, &linkError{err: ErrOffline}
	}
	st, err := l.sess.OpenStream()
	if err != nil {
		return nil, Response{}, &linkError{err: &Err{Code: CodeFailed, Message: "the link to the person's computer broke: " + err.Error()}}
	}
	_ = st.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { st.Close() })
	defer stop()

	var writeErrCh chan error
	if len(payload) == 0 {
		if err := WriteLine(st, req); err != nil {
			st.Close()
			return nil, Response{}, &linkError{err: &Err{Code: CodeFailed, Message: "the link to the person's computer broke: " + err.Error()}}
		}
	} else {
		hdr, merr := json.Marshal(req)
		if merr != nil {
			st.Close()
			return nil, Response{}, merr
		}
		if len(hdr)+1 > MaxLine {
			st.Close()
			return nil, Response{}, fmt.Errorf("localrelay: header line is too long")
		}
		if len(payload) <= maxInlinePipelineBytes {
			// Single combined write: header line + payload go out in one yamux DATA frame
			// and one WebSocket binary message, saving an entire WAN round-trip.
			combined := make([]byte, len(hdr)+1+len(payload))
			copy(combined, hdr)
			combined[len(hdr)] = '\n'
			copy(combined[len(hdr)+1:], payload)
			if _, err := st.Write(combined); err != nil {
				st.Close()
				return nil, Response{}, &linkError{err: &Err{Code: CodeFailed, Message: "the link to the person's computer broke: " + err.Error()}}
			}
		} else {
			// Large payload exceeds safe single-window inline limit: stream concurrently
			// while awaiting the peer's ready line so an early peer error can never deadlock.
			hdr = append(hdr, '\n')
			if _, err := st.Write(hdr); err != nil {
				st.Close()
				return nil, Response{}, &linkError{err: &Err{Code: CodeFailed, Message: "the link to the person's computer broke: " + err.Error()}}
			}
			writeErrCh = make(chan error, 1)
			go func() {
				_, werr := st.Write(payload)
				writeErrCh <- werr
			}()
		}
	}

	br := brokerRespBufReaderPool.Get().(*bufio.Reader)
	br.Reset(st)
	var resp Response
	if err := ReadLineBuffered(br, &resp); err != nil {
		st.Close()
		br.Reset(nil)
		brokerRespBufReaderPool.Put(br)
		if writeErrCh != nil {
			<-writeErrCh
		}
		if ctx.Err() != nil || isTimeout(err) {
			return nil, Response{}, &Err{Code: CodeTimeout, Message: "the person's computer did not answer in time"}
		}
		return nil, Response{}, &linkError{err: &Err{Code: CodeFailed, Message: "the link to the person's computer broke before it answered"}}
	}
	resp.Machine = l.machine
	if err := resp.AsErr(); err != nil {
		st.Close()
		br.Reset(nil)
		brokerRespBufReaderPool.Put(br)
		if writeErrCh != nil {
			<-writeErrCh
		}
		return nil, resp, err
	}
	// Handshake succeeded: clear the handshake deadline before awaiting a large
	// pipelined body write so slow WAN uploads of multi-MB prompts don't trip
	// the 30s handshake timeout (ctx cancellation still closes st immediately).
	_ = st.SetDeadline(time.Time{})
	var prefetched []byte
	if n := br.Buffered(); n > 0 {
		prefetched = make([]byte, n)
		_, _ = io.ReadFull(br, prefetched)
	}
	br.Reset(nil)
	brokerRespBufReaderPool.Put(br)

	if writeErrCh != nil {
		if werr := <-writeErrCh; werr != nil {
			st.Close()
			return nil, Response{}, &linkError{err: &Err{Code: CodeFailed, Message: "the link to the person's computer broke: " + werr.Error()}}
		}
	}
	if len(prefetched) > 0 {
		// Preserve bytes already sent right behind the response line (e.g. RelayRespHeader)
		// without keeping a second bufio.Reader layer for the rest of the stream.
		return &bufConn{Conn: st, buf: prefetched}, resp, nil
	}
	return st, resp, nil
}

// liveLinks returns the person's live links, newest first.
func (b *Broker) liveLinks(key string) []*hubLink {
	b.mu.Lock()
	defer b.mu.Unlock()
	list := b.links[key]
	out := make([]*hubLink, 0, len(list))
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].sess != nil && !list[i].sess.IsClosed() {
			out = append(out, list[i])
		}
	}
	return out
}

// linkError marks a failure of the link itself instead of an answer of the
// computer, so that another of the person's computers may be tried.
type linkError struct{ err error }

func (e *linkError) Error() string { return e.err.Error() }

func (e *linkError) Unwrap() error { return e.err }

// tryAnotherLink reports whether one of the person's other computers may
// serve this request instead. A broken link is tried elsewhere, and so is a
// refusal that belongs to one computer only: its own file cap, its own
// switch, a host it cannot reach, or a question nobody answered on it. A
// refusal by the person is never tried elsewhere, and neither is a request
// that was not understood. The bytes of a file are never taken from another
// computer of the same person: it holds other files. A computer the caller
// named is never replaced by another one: the request belongs to it.
func tryAnotherLink(err error, req Request, machine string) bool {
	if machine != "" {
		return false
	}
	if opCarriesMachineFiles(req.Op) {
		return false
	}
	var le *linkError
	if errors.As(err, &le) {
		return true
	}
	switch CodeOf(err) {
	case CodeFailed, CodeTooLarge, CodeDisabled, CodeTimeout:
		return true
	}
	return false
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

// Call is Open for requests without a body.
func (b *Broker) Call(ctx context.Context, key string, req Request) (Response, error) {
	st, resp, err := b.Open(ctx, key, req)
	if st != nil {
		st.Close()
	}
	return resp, err
}

func newToken() string {
	var raw [32]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

// Mint stores g with a fresh token and id and returns it (Token set).
func (b *Broker) Mint(g Grant) Grant {
	now := b.now()
	g.Token = newToken()
	g.ID = "lr_" + newID()[:10]
	g.Created, g.LastUsed = now, now
	switch g.Kind {
	case KindToCloud, KindToLocal:
		g.MaxUses = 1
		if g.Expires.IsZero() {
			g.Expires = now.Add(TransferGrantTTL)
		}
	default:
		if g.Idle <= 0 {
			g.Idle = time.Duration(DefaultTunnelIdleMinutes) * time.Minute
		}
		g.IdleMin = int(g.Idle / time.Minute)
		if g.Expires.IsZero() {
			g.Expires = now.Add(TunnelMaxLife)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweepLocked(now)
	if b.grants == nil {
		b.grants = map[string]*Grant{}
	}
	b.nextSeq++
	g.seq = b.nextSeq
	cp := g
	b.grants[g.Token] = &cp
	return g
}

func (b *Broker) sweepLocked(now time.Time) {
	for tok, g := range b.grants {
		if g.Active == 0 && b.deadLocked(g, now) != "" {
			delete(b.grants, tok)
		}
	}
}

func (b *Broker) deadLocked(g *Grant, now time.Time) string {
	if now.After(g.Expires) {
		return "expired"
	}
	if g.MaxUses > 0 && g.Uses >= g.MaxUses {
		return "used"
	}
	if g.Idle > 0 && g.Active == 0 && now.Sub(g.LastUsed) > g.Idle {
		return "idle"
	}
	return ""
}

// use claims one connection on a grant.
func (b *Broker) use(token string) (Grant, error) {
	token = strings.TrimSpace(token)
	now := b.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	g := b.grants[token]
	if g == nil || token == "" || subtle.ConstantTimeCompare([]byte(g.Token), []byte(token)) != 1 {
		return Grant{}, &Err{Code: CodeExpired, Message: "relay token is unknown or was closed (the server may have restarted); open it again"}
	}
	if why := b.deadLocked(g, now); why != "" {
		delete(b.grants, g.Token)
		return Grant{}, &Err{Code: CodeExpired, Message: "relay token is " + why + "; open it again"}
	}
	g.Uses++
	g.Active++
	g.LastUsed = now
	return *g, nil
}

func (b *Broker) release(token string, up, down int64, target string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if g := b.grants[token]; g != nil {
		g.Active--
		if g.Active < 0 {
			g.Active = 0
		}
		g.BytesUp += up
		g.BytesDown += down
		g.LastUsed = b.now()
		if target != "" {
			g.LastTarget = target
		}
		if g.MaxUses > 0 && g.Uses >= g.MaxUses && g.Active == 0 {
			delete(b.grants, token)
		}
	}
}

// Revoke drops one grant of this person by id (or token). It reports
// whether one was found. It is the owner's panel closing a grant, so any bot
// of this person is matched.
func (b *Broker) Revoke(key, id string) bool {
	return b.revoke(key, "", id)
}

// RevokeForBot drops one grant of this person only when it belongs to botID.
// A caller only lists its own grants (List is filtered by bot id), and closing
// follows the same boundary: one bot of the account must not end another
// bot's or a cloud agent's tunnel by naming its id.
func (b *Broker) RevokeForBot(key, botID, id string) bool {
	if strings.TrimSpace(botID) == "" {
		return false
	}
	return b.revoke(key, botID, id)
}

func (b *Broker) revoke(key, botID, id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for tok, g := range b.grants {
		if g.Key != key {
			continue
		}
		if botID != "" && g.BotID != botID {
			continue
		}
		if g.ID == id || tok == id {
			delete(b.grants, tok)
			return true
		}
	}
	return false
}

// List returns this person's live grants (one bot when botID is set).
func (b *Broker) List(key, botID string) []Grant {
	now := b.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweepLocked(now)
	var out []Grant
	for _, g := range b.grants {
		if g.Key != key || (botID != "" && g.BotID != botID) {
			continue
		}
		cp := *g
		cp.Token = ""
		out = append(out, cp)
	}
	// The order the grants were minted in, not the order the map
	// happens to walk: two grants minted in the same clock tick have the
	// same timestamp, and the caller reads this list as "first tunnel
	// first".
	sort.Slice(out, func(i, j int) bool { return out[i].seq < out[j].seq })
	return out
}

type connectErr struct {
	Code  string `json:"code"`
	Error string `json:"error"`
}

func writeConnectErr(w http.ResponseWriter, err error) {
	code := CodeOf(err)
	status := http.StatusBadGateway
	switch code {
	case CodeExpired:
		status = http.StatusGone
	case CodeDenied, CodeDisabled:
		status = http.StatusForbidden
	case CodeInvalid, CodeTooLarge:
		status = http.StatusBadRequest
	case CodeNotFound:
		status = http.StatusNotFound
	case CodeTimeout:
		status = http.StatusGatewayTimeout
	case CodeOffline:
		status = http.StatusServiceUnavailable
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(connectErr{Code: code, Error: err.Error()})
}

type bufConn struct {
	net.Conn
	r   io.Reader
	buf []byte
}

func (c *bufConn) Read(p []byte) (int, error) {
	if len(c.buf) > 0 {
		n := copy(p, c.buf)
		c.buf = c.buf[n:]
		if len(c.buf) == 0 {
			c.buf = nil
		}
		return n, nil
	}
	if c.r != nil {
		return c.r.Read(p)
	}
	return c.Conn.Read(p)
}

func (c *bufConn) CloseWrite() error {
	if hc, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return hc.CloseWrite()
	}
	return nil
}

// ServeConnect is the container helper's endpoint. The request carries
// X-Relay-Token (and X-Relay-Target for SOCKS, X-Relay-Size for a file sent
// to the person's computer) and asks to upgrade to "maclaw-relay". After the
// GUI accepts, Hub answers 101 with X-Relay-Info (base64 JSON Response) and
// the connection carries the bytes.
func (b *Broker) ServeConnect(w http.ResponseWriter, r *http.Request) {
	g, err := b.use(r.Header.Get("X-Relay-Token"))
	if err != nil {
		writeConnectErr(w, err)
		return
	}
	var up, down int64
	target := ""
	defer func() { b.release(g.Token, up, down, target) }()
	req := Request{BotID: g.BotID, BotName: g.BotName, RunID: g.RunID, Remote: g.Remote, Caller: g.Caller}
	switch g.Kind {
	case KindToCloud:
		req.Op, req.Path = OpRead, g.LocalPath
	case KindToLocal:
		size, perr := strconv.ParseInt(strings.TrimSpace(r.Header.Get("X-Relay-Size")), 10, 64)
		if perr != nil || size < 0 {
			writeConnectErr(w, &Err{Code: CodeInvalid, Message: "X-Relay-Size is required"})
			return
		}
		if g.MaxSize > 0 && size > g.MaxSize {
			writeConnectErr(w, &Err{Code: CodeTooLarge, Message: fmt.Sprintf("the file is %s, above the %s limit", HumanSize(size), HumanSize(g.MaxSize))})
			return
		}
		req.Op, req.Path, req.Name, req.Size = OpWrite, g.LocalPath, g.Name, size
	case KindForward:
		req.Op, req.Host, req.Port = OpDial, g.Host, g.Port
	case KindSocks:
		host, portText, serr := net.SplitHostPort(strings.TrimSpace(r.Header.Get("X-Relay-Target")))
		port, perr := strconv.Atoi(portText)
		if serr != nil || perr != nil {
			writeConnectErr(w, &Err{Code: CodeInvalid, Message: "X-Relay-Target host:port is required"})
			return
		}
		req.Op, req.Host, req.Port = OpDial, host, port
	case KindACP:
		req.Op, req.ACPTarget = OpACP, g.ACPTarget
	default:
		writeConnectErr(w, &Err{Code: CodeInvalid, Message: "unknown grant"})
		return
	}
	if req.Host != "" {
		target = net.JoinHostPort(req.Host, strconv.Itoa(req.Port))
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		writeConnectErr(w, &Err{Code: CodeFailed, Message: "this server cannot upgrade the connection"})
		return
	}
	st, resp, err := b.OpenOn(r.Context(), g.Key, g.Machine, req)
	if err != nil {
		writeConnectErr(w, err)
		return
	}
	defer st.Close()
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Time{})
	info, _ := json.Marshal(resp)
	head := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: maclaw-relay\r\nConnection: Upgrade\r\nX-Relay-Info: " + base64.StdEncoding.EncodeToString(info) + "\r\n\r\n"
	if _, err := io.WriteString(conn, head); err != nil {
		return
	}
	client := &bufConn{Conn: conn, r: rw.Reader}
	switch req.Op {
	case OpRead:
		down, _ = io.CopyN(client, st, resp.Size)
	case OpWrite:
		up, _ = io.CopyN(st, client, req.Size)
		// FIN tells the GUI the bytes ended, short or not; reads stay open.
		closeWrite(st)
		var final Response
		_ = st.SetReadDeadline(time.Now().Add(2 * time.Minute))
		if err := ReadLine(st, &final); err != nil {
			final = Response{Code: CodeFailed, Error: "the person's computer did not confirm the saved file"}
		}
		_ = WriteLine(client, final)
	case OpDial, OpACP:
		up, down = Pipe(client, st)
	}
}

// Fetch asks the person's computer to download a stored file (OpFetch).
// It waits up to wait for the download to finish; after that the answer is
// State "running" with the folder, and the computer carries on.
func (b *Broker) Fetch(ctx context.Context, key string, req Request, wait time.Duration) (Response, error) {
	req.Op = OpFetch
	return b.progressiveCall(ctx, key, req, wait, "the link to the person's computer broke during the download; it resumes when the bot asks again")
}

// LanCopy asks the person's computer to pull one file directly from an SSH
// host on its own network. Only headers cross Hub; the bytes never do.
func (b *Broker) LanCopy(ctx context.Context, key string, req Request, wait time.Duration) (Response, error) {
	req.Op = OpLanCopy
	return b.progressiveCall(ctx, key, req, wait, "the link to the person's computer broke during the LAN copy")
}

func (b *Broker) progressiveCall(ctx context.Context, key string, req Request, wait time.Duration, broken string) (Response, error) {
	st, first, err := b.Open(ctx, key, req)
	if err != nil {
		return first, err
	}
	defer st.Close()
	if wait <= 0 {
		wait = 10 * time.Minute
	}
	_ = st.SetReadDeadline(time.Now().Add(wait))
	var final Response
	if err := ReadLine(st, &final); err != nil {
		if ctx.Err() == nil && isTimeout(err) {
			first.State = "running"
			return first, nil
		}
		if ctx.Err() != nil {
			first.State = "running"
			return first, nil
		}
		return Response{}, &Err{Code: CodeFailed, Message: broken}
	}
	if err := final.AsErr(); err != nil {
		return final, err
	}
	return final, nil
}
