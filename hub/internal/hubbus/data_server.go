package hubbus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

// AssetOpener resolves a granted (assetKind, assetID) to a readable byte stream
// and metadata (name, mime, size, sha256).
type AssetOpener func(ctx context.Context, assetKind, assetID string) (io.ReadSeekCloser, AssetMeta, error)

// AssetMeta describes an opened asset for data-plane transfer.
type AssetMeta struct {
	Name      string
	MIME      string
	SizeBytes int64
	SHA256    string
}

type issuedGrant struct {
	ticket  cb.DataGrantTicket
	revoked bool
}

// DataServer serves authorized direct-download requests (zero HubCenter bandwidth)
// and fulfills NAT data.stream_open instructions by pushing bytes out to HubCenter.
type DataServer struct {
	selfHubID    string
	directBase   string
	opener       AssetOpener
	store        *Store
	mu           sync.RWMutex
	grants       map[string]*issuedGrant
	nowFn        func() time.Time
}

// NewDataServer constructs a Hub-side data-plane server.
func NewDataServer(selfHubID, directBase string, store *Store, opener AssetOpener) *DataServer {
	return &DataServer{
		selfHubID:  strings.TrimSpace(selfHubID),
		directBase: strings.TrimRight(strings.TrimSpace(directBase), "/"),
		opener:     opener,
		store:      store,
		grants:     map[string]*issuedGrant{},
		nowFn:      func() time.Time { return time.Now().UTC() },
	}
}

func (d *DataServer) now() time.Time {
	if d.nowFn != nil {
		return d.nowFn()
	}
	return time.Now().UTC()
}

// IssueGrant mints a short-lived DataGrantTicket bound to dstHubID/dstUserID/scopeID/asset.
func (d *DataServer) IssueGrant(ctx context.Context, dstHubID, dstUserID, scopeID, assetKind, assetID string, ttl time.Duration) (cb.DataGrantTicket, error) {
	if d.opener == nil {
		return cb.DataGrantTicket{}, cb.NewBusError(cb.ErrCodeNoExecutor, "asset opener unavailable")
	}
	rc, meta, err := d.opener(ctx, assetKind, assetID)
	if err != nil {
		return cb.DataGrantTicket{}, err
	}
	defer rc.Close()

	shaHex := strings.TrimSpace(strings.ToLower(meta.SHA256))
	size := meta.SizeBytes
	if shaHex == "" || size <= 0 {
		h := sha256.New()
		n, cerr := io.Copy(h, rc)
		if cerr != nil {
			return cb.DataGrantTicket{}, cerr
		}
		shaHex = hex.EncodeToString(h.Sum(nil))
		size = n
	}
	if ttl <= 0 {
		ttl = cb.DefaultDataGrantTTL
	}
	grantID := cb.NewID("grt_")
	token := cb.NewID("dtk_")
	exp := d.now().Add(ttl).Format(time.RFC3339Nano)
	var directURLs []string
	if d.directBase != "" {
		directURLs = []string{d.directBase + "/api/v1/hub-bus/direct-data/" + grantID}
	}
	ticket := cb.DataGrantTicket{
		GrantID:     grantID,
		TicketToken: token,
		SrcHubID:    d.selfHubID,
		DstHubID:    strings.TrimSpace(dstHubID),
		DstUserID:   strings.TrimSpace(dstUserID),
		ScopeID:     strings.TrimSpace(scopeID),
		AssetKind:   assetKind,
		AssetID:     assetID,
		Name:        meta.Name,
		MIME:        meta.MIME,
		SHA256:      shaHex,
		SizeBytes:   size,
		ExpiresAt:   exp,
		DirectURLs:  directURLs,
		RelayURL:    "/api/v1/hub-bus/data/" + grantID + "?src_hub_id=" + d.selfHubID,
	}
	now := d.now()
	d.mu.Lock()
	if len(d.grants) > 1024 {
		for id, g := range d.grants {
			if g.revoked {
				delete(d.grants, id)
				continue
			}
			if exp, perr := time.Parse(time.RFC3339Nano, g.ticket.ExpiresAt); perr == nil && !exp.After(now) {
				delete(d.grants, id)
			}
		}
	}
	d.grants[grantID] = &issuedGrant{ticket: ticket}
	d.mu.Unlock()
	return ticket, nil
}

// RevokeGrant immediately invalidates a previously issued DataGrantTicket.
func (d *DataServer) RevokeGrant(grantID string) {
	d.mu.Lock()
	if g, ok := d.grants[strings.TrimSpace(grantID)]; ok {
		g.revoked = true
	}
	d.mu.Unlock()
}

func (d *DataServer) verifyGrant(grantID, dstHubID, ticketToken string) (cb.DataGrantTicket, error) {
	d.mu.RLock()
	g, ok := d.grants[strings.TrimSpace(grantID)]
	if !ok {
		d.mu.RUnlock()
		return cb.DataGrantTicket{}, cb.NewBusError(cb.ErrCodeTargetUnknown, "grant not found")
	}
	revoked := g.revoked
	ticket := g.ticket
	d.mu.RUnlock()
	if revoked {
		return cb.DataGrantTicket{}, cb.NewBusError(cb.ErrCodeScopeRevoked, "grant revoked")
	}
	if ticketToken != "" && ticket.TicketToken != ticketToken {
		return cb.DataGrantTicket{}, cb.NewBusError(cb.ErrCodeAuthzDenied, "invalid data ticket")
	}
	if dstHubID != "" && ticket.DstHubID != "" && ticket.DstHubID != dstHubID {
		return cb.DataGrantTicket{}, cb.NewBusError(cb.ErrCodeAuthzDenied, "grant bound to another hub")
	}
	if exp, err := time.Parse(time.RFC3339Nano, ticket.ExpiresAt); err == nil && !exp.After(d.now()) {
		return cb.DataGrantTicket{}, cb.NewBusError(cb.ErrCodeTTLExpired, "grant expired")
	}
	return ticket, nil
}

// RegisterDirectRoutes mounts the direct-download endpoint on Hub's HTTP mux.
func (d *DataServer) RegisterDirectRoutes(mux *http.ServeMux) {
	if mux == nil || d == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/hub-bus/direct-data/{grant_id}", d.handleDirectDownload)
}

func (d *DataServer) handleDirectDownload(w http.ResponseWriter, r *http.Request) {
	grantID := strings.TrimSpace(r.PathValue("grant_id"))
	dstHubID := strings.TrimSpace(r.Header.Get("X-Hub-ID"))
	token := strings.TrimSpace(r.Header.Get("X-Data-Ticket"))
	if token == "" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ticket, err := d.verifyGrant(grantID, dstHubID, token)
	if err != nil {
		w.WriteHeader(cb.HTTPStatusForCode(cb.ErrorCodeOf(err)))
		return
	}
	rc, meta, err := d.opener(r.Context(), ticket.AssetKind, ticket.AssetID)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	defer rc.Close()

	if meta.MIME != "" {
		w.Header().Set("Content-Type", meta.MIME)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	if ticket.SHA256 != "" {
		w.Header().Set("X-Content-SHA256", ticket.SHA256)
	}
	if rng := strings.TrimSpace(r.Header.Get("Range")); rng != "" {
		serveByteRange(w, rc, ticket.SizeBytes, rng)
		return
	}
	if ticket.SizeBytes > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(ticket.SizeBytes, 10))
	}
	_, _ = io.Copy(w, rc)
}

// HandleStreamOpen fulfills a HubCenter data.stream_open instruction by actively
// pushing the requested byte range to HubCenter's /upload endpoint.
func (d *DataServer) HandleStreamOpen(ctx context.Context, t *HTTPTransport, p cb.DataStreamOpenPayload) error {
	if t == nil {
		return cb.NewBusError(cb.ErrCodeTargetOffline, "transport unavailable")
	}
	ticket, err := d.verifyGrant(p.GrantID, "", "")
	if err != nil {
		return err
	}
	rc, _, err := d.opener(ctx, ticket.AssetKind, ticket.AssetID)
	if err != nil {
		return err
	}
	defer rc.Close()

	var body io.Reader = rc
	if rng := strings.TrimSpace(p.Range); rng != "" {
		if start, end, ok := parseSimpleRange(rng); ok {
			if start > 0 {
				if _, err := rc.Seek(start, io.SeekStart); err != nil {
					return err
				}
			}
			if end >= start {
				body = io.LimitReader(rc, end-start+1)
			}
		}
	}
	uploadPath := strings.TrimSpace(p.UploadURL)
	if uploadPath == "" {
		uploadPath = "/api/v1/hub-bus/data/" + p.GrantID + "/upload"
	}
	req, err := t.newReq(ctx, http.MethodPost, uploadPath, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Stream-Session-ID", p.StreamSessionID)
	req.Header.Set("X-Upload-Token", p.UploadToken)
	resp, err := t.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("hub-bus upload status %d", resp.StatusCode)
	}
	return nil
}

// NewFileGrantExecutor mounts TopicFile handling both grant creation/revocation
// and NAT data.stream_open outbound uploads.
func NewFileGrantExecutor(ds *DataServer, t *HTTPTransport) cb.Executor {
	return NewFuncExecutor(cb.TopicFile, func(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error) {
		switch env.Kind {
		case cb.KindFileGrantCreate:
			if ds == nil {
				return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeNoExecutor, ErrorMsg: "data server unavailable"}, nil
			}
			p, _ := env.Payload.(cb.FileGrantPayload)
			ticket, err := ds.IssueGrant(ctx, authz.VerifiedActor.HubID, authz.VerifiedActor.UserID, env.ScopeID, p.AssetKind, p.AssetID, cb.DefaultDataGrantTTL)
			if err != nil {
				return cb.BusResponse{OK: false, ErrorCode: cb.ErrorCodeOf(err), ErrorMsg: err.Error()}, nil
			}
			return cb.BusResponse{
				OK: true,
				Payload: cb.FileGrantPayload{
					GrantID:     ticket.GrantID,
					TicketToken: ticket.TicketToken,
					AssetKind:   ticket.AssetKind,
					AssetID:     ticket.AssetID,
					Name:        ticket.Name,
					MIME:        ticket.MIME,
					SHA256:      ticket.SHA256,
					SizeBytes:   ticket.SizeBytes,
					ExpiresAt:   ticket.ExpiresAt,
					DirectURLs:  ticket.DirectURLs,
					RelayURL:    ticket.RelayURL,
				},
			}, nil
		case cb.KindFileGrantRevoke:
			if ds != nil {
				p, _ := env.Payload.(cb.FileGrantPayload)
				ds.RevokeGrant(p.GrantID)
			}
			return cb.BusResponse{OK: true}, nil
		case cb.KindDataStreamOpen:
			if ds == nil {
				return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeNoExecutor, ErrorMsg: "data server unavailable"}, nil
			}
			p, _ := env.Payload.(cb.DataStreamOpenPayload)
			if err := ds.HandleStreamOpen(ctx, t, p); err != nil {
				return cb.BusResponse{OK: false, ErrorCode: cb.ErrorCodeOf(err), ErrorMsg: err.Error()}, nil
			}
			return cb.BusResponse{OK: true}, nil
		default:
			return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeNoExecutor}, nil
		}
	})
}

func parseSimpleRange(rng string) (int64, int64, bool) {
	if !strings.HasPrefix(rng, "bytes=") {
		return 0, -1, false
	}
	spec := strings.TrimPrefix(rng, "bytes=")
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return 0, -1, false
	}
	start, err := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
	if err != nil || start < 0 {
		return 0, -1, false
	}
	end := int64(-1)
	if s := strings.TrimSpace(parts[1]); s != "" {
		e, eerr := strconv.ParseInt(s, 10, 64)
		if eerr != nil || e < start {
			return 0, -1, false
		}
		end = e
	}
	return start, end, true
}

func serveByteRange(w http.ResponseWriter, rc io.ReadSeeker, totalSize int64, rng string) {
	start, end, ok := parseSimpleRange(rng)
	if !ok || (totalSize > 0 && start >= totalSize) {
		if totalSize > 0 {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", totalSize))
		}
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if _, err := rc.Seek(start, io.SeekStart); err != nil {
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if totalSize > 0 && (end < 0 || end >= totalSize) {
		end = totalSize - 1
	}
	if totalSize > 0 && end >= start {
		length := end - start + 1
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, totalSize))
		w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.CopyN(w, rc, length)
		return
	}
	w.WriteHeader(http.StatusPartialContent)
	if end >= start {
		_, _ = io.CopyN(w, rc, end-start+1)
		return
	}
	_, _ = io.Copy(w, rc)
}
