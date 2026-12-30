package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
)

// ErrTopicNotRegistered is returned when a remote node invokes an unknown TopicRelay topic.
var ErrTopicNotRegistered = errors.New("relay topic not registered")

// RelayRequest is the envelope carried over /api/internal/cluster/relay/rpc.
type RelayRequest struct {
	Topic          string `json:"topic"`
	OriginNodeID   string `json:"origin_node_id"`
	RequestID      string `json:"request_id,omitempty"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	FencingToken   int64  `json:"fencing_token,omitempty"`
	TenantID       string `json:"tenant_id,omitempty"`
	Payload        []byte `json:"payload,omitempty"`
}

// RelayResponse is the reply from a TopicRelay handler.
type RelayResponse struct {
	OK      bool   `json:"ok"`
	Payload []byte `json:"payload,omitempty"`
	Error   string `json:"error,omitempty"`
}

// RPCHandler processes one named topic RPC on the receiving node.
type RPCHandler func(ctx context.Context, req RelayRequest) ([]byte, error)

type cachedIdempResult struct {
	resp        RelayResponse
	expiresMono int64
}

// TopicRelay is the pluggable inter-node RPC bus supporting:
//   - Named topic registration (zero core changes for future Hub/HubCenter features)
//   - Origin-Tag request ID helpers (for IM -> Desktop -> origin return path)
//   - Bounded idempotency cache for L3 leader write retries (prevents double-charge/double-redeem)
type TopicRelay struct {
	selfNodeID string
	transport  wire.Transport
	clock      wire.Clock
	idempTTLMs int64

	mu       sync.RWMutex
	handlers map[string]RPCHandler

	idempMu       sync.Mutex
	idempCache    map[string]cachedIdempResult
	idempInFlight map[string]chan struct{}
}

// NewTopicRelay creates a TopicRelay bus.
func NewTopicRelay(selfNodeID string, tr wire.Transport, clk wire.Clock) *TopicRelay {
	if clk == nil {
		clk = wire.NewRealClock()
	}
	return &TopicRelay{
		selfNodeID:    selfNodeID,
		transport:     tr,
		clock:         clk,
		idempTTLMs:    (5 * time.Minute).Milliseconds(),
		handlers:      make(map[string]RPCHandler),
		idempCache:    make(map[string]cachedIdempResult),
		idempInFlight: make(map[string]chan struct{}),
	}
}

// HandleRPC registers a handler for topic.
func (r *TopicRelay) HandleRPC(topic string, fn RPCHandler) {
	topic = strings.TrimSpace(topic)
	if topic == "" || fn == nil {
		return
	}
	r.mu.Lock()
	r.handlers[topic] = fn
	r.mu.Unlock()
}

// CallNode invokes topic on peerID via Transport (inheriting V2 signing & Per-Peer CircuitBreaker).
func (r *TopicRelay) CallNode(ctx context.Context, peerID, advertiseURL string, req RelayRequest) ([]byte, error) {
	peerID = strings.TrimSpace(peerID)
	if peerID == "" {
		return nil, errors.New("relay peer_id is required")
	}
	if req.OriginNodeID == "" {
		req.OriginNodeID = r.selfNodeID
	}
	if peerID == r.selfNodeID {
		resp := r.dispatchLocal(ctx, req)
		if !resp.OK {
			return nil, errors.New(resp.Error)
		}
		return resp.Payload, nil
	}
	if r.transport == nil {
		return nil, errors.New("relay transport not configured")
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	httpResp, err := r.transport.Do(ctx, peerID, advertiseURL, http.MethodPost, "/api/internal/cluster/relay/rpc", body, "application/json")
	if err != nil {
		return nil, err
	}
	if httpResp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(httpResp.Body))
		if len(msg) > 256 {
			msg = msg[:256]
		}
		return nil, fmt.Errorf("relay http status %d: %s", httpResp.StatusCode, msg)
	}
	var rr RelayResponse
	if err := json.Unmarshal(httpResp.Body, &rr); err != nil {
		return nil, fmt.Errorf("decode relay response (status %d): %w", httpResp.StatusCode, err)
	}
	if !rr.OK {
		return nil, errors.New(rr.Error)
	}
	return rr.Payload, nil
}

func (r *TopicRelay) dispatchLocal(ctx context.Context, req RelayRequest) RelayResponse {
	req.Topic = strings.TrimSpace(req.Topic)
	// Idempotency deduplication with in-flight singleflight coalescing for L3 retries
	// so concurrent retries with the same (topic, idempotency_key) never double-execute.
	cacheKey := ""
	var ownFlight chan struct{}
	if req.IdempotencyKey != "" {
		cacheKey = req.Topic + "\x00" + req.IdempotencyKey
		for {
			nowMono := r.clock.MonoMilli()
			r.idempMu.Lock()
			if cached, ok := r.idempCache[cacheKey]; ok && nowMono < cached.expiresMono {
				respCopy := cached.resp
				if len(cached.resp.Payload) > 0 {
					respCopy.Payload = append([]byte(nil), cached.resp.Payload...)
				}
				r.idempMu.Unlock()
				return respCopy
			}
			if waitCh, busy := r.idempInFlight[cacheKey]; busy {
				r.idempMu.Unlock()
				select {
				case <-waitCh:
					continue
				case <-ctx.Done():
					return RelayResponse{OK: false, Error: ctx.Err().Error()}
				}
			}
			ownFlight = make(chan struct{})
			r.idempInFlight[cacheKey] = ownFlight
			r.idempMu.Unlock()
			break
		}
		defer func() {
			r.idempMu.Lock()
			if r.idempInFlight[cacheKey] == ownFlight {
				delete(r.idempInFlight, cacheKey)
			}
			r.idempMu.Unlock()
			close(ownFlight)
		}()
	}

	r.mu.RLock()
	fn := r.handlers[req.Topic]
	r.mu.RUnlock()
	if fn == nil {
		return RelayResponse{OK: false, Error: fmt.Sprintf("%s: %s", ErrTopicNotRegistered, req.Topic)}
	}

	payload, err := fn(ctx, req)
	var resp RelayResponse
	if err != nil {
		resp = RelayResponse{OK: false, Error: err.Error()}
	} else {
		resp = RelayResponse{OK: true, Payload: payload}
	}

	if cacheKey != "" && resp.OK {
		stored := resp
		if len(resp.Payload) > 0 {
			stored.Payload = append([]byte(nil), resp.Payload...)
		}
		nowMono := r.clock.MonoMilli()
		r.idempMu.Lock()
		const maxIdempEntries = 16384
		if len(r.idempCache) >= maxIdempEntries {
			for k, v := range r.idempCache {
				if nowMono >= v.expiresMono {
					delete(r.idempCache, k)
				}
			}
			if len(r.idempCache) >= maxIdempEntries {
				removed := 0
				target := maxIdempEntries / 8
				for k := range r.idempCache {
					delete(r.idempCache, k)
					removed++
					if removed >= target {
						break
					}
				}
			}
		}
		r.idempCache[cacheKey] = cachedIdempResult{
			resp:        stored,
			expiresMono: nowMono + r.idempTTLMs,
		}
		r.idempMu.Unlock()
	}
	return resp
}

// HandleHTTP serves POST /api/internal/cluster/relay/rpc (peer auth handled by middleware).
func (r *TopicRelay) HandleHTTP(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var rr RelayRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 16<<20)).Decode(&rr); err != nil {
		http.Error(w, "invalid relay request", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(rr.OriginNodeID) == "" {
		rr.OriginNodeID = strings.TrimSpace(req.Header.Get(wire.HeaderNodeID))
	}
	resp := r.dispatchLocal(req.Context(), rr)
	w.Header().Set("Content-Type", "application/json")
	// Always return HTTP 200 for structured RelayResponse envelopes (both OK and
	// application-level errors such as ErrMachineOffline). Returning 5xx for normal
	// business errors would falsely trip the Per-Peer Transport CircuitBreaker.
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}

// TagRequestID embeds originNodeID into a request ID so responses returning on
// another Hub node (e.g. Desktop WS connected to Node B answering Node A's IM request)
// route deterministically back to originNodeID.
func TagRequestID(originNodeID, rawID string) string {
	if originNodeID == "" || strings.HasPrefix(rawID, "cn:") {
		return rawID
	}
	return "cn:" + originNodeID + ":" + rawID
}

// ParseOriginNode extracts (originNodeID, rawID, ok) from a tagged request ID.
func ParseOriginNode(tagged string) (originNodeID, rawID string, ok bool) {
	if !strings.HasPrefix(tagged, "cn:") {
		return "", tagged, false
	}
	rest := strings.TrimPrefix(tagged, "cn:")
	idx := strings.IndexByte(rest, ':')
	if idx <= 0 {
		return "", tagged, false
	}
	return rest[:idx], rest[idx+1:], true
}
