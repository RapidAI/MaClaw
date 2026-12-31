package hubbus

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// CenterCreds supplies the active HubCenter URL and this Hub's registered credentials.
type CenterCreds interface {
	ActiveCenterURL() string
	HubID() string
	HubSecret() string
	NodeID() string
}

// HTTPTransport implements RemoteTransport and drives OutboxWorker + PullWorker
// reusing corelib/remote.NewHubHTTPClient() and existing X-Hub-ID + Bearer auth.
type HTTPTransport struct {
	creds  CenterCreds
	client *http.Client
}

// NewHTTPTransport constructs a HubCenter HTTP transport.
func NewHTTPTransport(creds CenterCreds) *HTTPTransport {
	c := remote.NewHubHTTPClient()
	c.Timeout = 35 * time.Second
	return &HTTPTransport{creds: creds, client: c}
}

func (t *HTTPTransport) newReq(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	base := strings.TrimRight(strings.TrimSpace(t.creds.ActiveCenterURL()), "/")
	if base == "" {
		return nil, cb.NewBusError(cb.ErrCodeTargetOffline, "hubcenter URL not configured")
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hub-ID", t.creds.HubID())
	req.Header.Set("Authorization", "Bearer "+t.creds.HubSecret())
	if nid := strings.TrimSpace(t.creds.NodeID()); nid != "" {
		req.Header.Set("X-Hub-Node-ID", nid)
	}
	return req, nil
}

// SendBatch sends a micro-batch of envelopes to HubCenter /api/v1/hub-bus/send.
func (t *HTTPTransport) SendBatch(ctx context.Context, envs []cb.BusEnvelope) ([]cb.EnvelopeResult, error) {
	wire := make([]cb.WireEnvelope, 0, len(envs))
	for _, e := range envs {
		we, err := cb.MarshalWire(e)
		if err != nil {
			return nil, err
		}
		wire = append(wire, we)
	}
	raw, err := json.Marshal(map[string]any{"envelopes": wire})
	if err != nil {
		return nil, err
	}
	payloadBytes, compressed := cb.MaybeCompressZstd(raw)
	req, err := t.newReq(ctx, http.MethodPost, "/api/v1/hub-bus/send", bytes.NewReader(payloadBytes))
	if err != nil {
		return nil, err
	}
	if compressed {
		req.Header.Set("Content-Encoding", "zstd")
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("hub-bus send status %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var out struct {
		Results []cb.EnvelopeResult `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

// Request executes a synchronous RPC via HubCenter /api/v1/hub-bus/request.
func (t *HTTPTransport) Request(ctx context.Context, env cb.BusEnvelope, timeout time.Duration) (cb.BusResponse, error) {
	we, err := cb.MarshalWire(env)
	if err != nil {
		return cb.BusResponse{}, err
	}
	sec := int(timeout.Seconds())
	if sec <= 0 {
		sec = 15
	}
	raw, err := json.Marshal(map[string]any{"envelope": we, "timeout_sec": sec})
	if err != nil {
		return cb.BusResponse{}, err
	}
	req, err := t.newReq(ctx, http.MethodPost, "/api/v1/hub-bus/request", bytes.NewReader(raw))
	if err != nil {
		return cb.BusResponse{}, err
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return cb.BusResponse{}, err
	}
	defer resp.Body.Close()
	var out struct {
		OK        bool            `json:"ok"`
		ErrorCode string          `json:"error_code"`
		ErrorMsg  string          `json:"error_msg"`
		Payload   json.RawMessage `json:"payload"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return cb.BusResponse{}, err
	}
	p, _ := cb.DecodePayload(env.Topic, env.Kind, out.Payload)
	return cb.BusResponse{OK: out.OK, ErrorCode: out.ErrorCode, ErrorMsg: out.ErrorMsg, Payload: p}, nil
}

// PullOnce performs one long-poll pull and returns envelopes, sync requests, and server state versions.
func (t *HTTPTransport) PullOnce(ctx context.Context, limit, waitSec int) ([]cb.BusEnvelope, []cb.BusEnvelope, int64, int64, error) {
	raw, _ := json.Marshal(map[string]any{"limit": limit, "wait_sec": waitSec})
	req, err := t.newReq(ctx, http.MethodPost, "/api/v1/hub-bus/pull", bytes.NewReader(raw))
	if err != nil {
		return nil, nil, 0, 0, err
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, nil, 0, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil, nil, 0, 0, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, 0, 0, fmt.Errorf("hub-bus pull status %d", resp.StatusCode)
	}
	pVer, _ := strconv.ParseInt(resp.Header.Get("X-Bus-Policy-Version"), 10, 64)
	sVer, _ := strconv.ParseInt(resp.Header.Get("X-Bus-Scope-Version"), 10, 64)
	var out struct {
		Envelopes []cb.WireEnvelope `json:"envelopes"`
		Requests  []cb.WireEnvelope `json:"requests"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, nil, 0, 0, err
	}
	var envs, reqs []cb.BusEnvelope
	for _, we := range out.Envelopes {
		if e, err := cb.UnmarshalWire(we); err == nil {
			envs = append(envs, e)
		}
	}
	for _, we := range out.Requests {
		if e, err := cb.UnmarshalWire(we); err == nil {
			reqs = append(reqs, e)
		}
	}
	return envs, reqs, pVer, sVer, nil
}

// AckBatch acknowledges pulled async envelopes to HubCenter.
func (t *HTTPTransport) AckBatch(ctx context.Context, acks []cb.AckItem) error {
	if len(acks) == 0 {
		return nil
	}
	raw, _ := json.Marshal(map[string]any{"acks": acks})
	req, err := t.newReq(ctx, http.MethodPost, "/api/v1/hub-bus/ack", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("hub-bus ack status %d", resp.StatusCode)
	}
	return nil
}

// Reply sends a synchronous RPC response back to HubCenter /api/v1/hub-bus/reply.
func (t *HTTPTransport) Reply(ctx context.Context, env cb.BusEnvelope, br cb.BusResponse) error {
	var payloadRaw json.RawMessage
	if br.Payload != nil {
		payloadRaw, _ = json.Marshal(br.Payload)
	}
	raw, _ := json.Marshal(map[string]any{
		"reply_to":   env.EnvelopeID,
		"topic":      env.Topic,
		"kind":       env.Kind,
		"ok":         br.OK,
		"error_code": br.ErrorCode,
		"error_msg":  br.ErrorMsg,
		"payload":    payloadRaw,
	})
	req, err := t.newReq(ctx, http.MethodPost, "/api/v1/hub-bus/reply", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("hub-bus reply status %d", resp.StatusCode)
	}
	return nil
}

// SyncState fetches the authoritative policy & scope snapshot from HubCenter.
func (t *HTTPTransport) SyncState(ctx context.Context) (int64, int64, []cb.PolicyRule, []cb.ScopeRecord, []cb.ScopeMember, error) {
	req, err := t.newReq(ctx, http.MethodGet, "/api/v1/hub-bus/sync-state", nil)
	if err != nil {
		return 0, 0, nil, nil, nil, err
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return 0, 0, nil, nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return 0, 0, nil, nil, nil, fmt.Errorf("hub-bus sync-state status %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var out struct {
		PolicyVersion int64            `json:"policy_version"`
		ScopeVersion  int64            `json:"scope_version"`
		Policies      []cb.PolicyRule  `json:"policies"`
		Scopes        []cb.ScopeRecord `json:"scopes"`
		Members       []cb.ScopeMember `json:"members"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, 0, nil, nil, nil, err
	}
	return out.PolicyVersion, out.ScopeVersion, out.Policies, out.Scopes, out.Members, nil
}

// FlushOutboxOnce flushes up to DefaultBatchSize pending outbox envelopes to HubCenter.
func FlushOutboxOnce(ctx context.Context, bus *LocalBus, t *HTTPTransport) error {
	envs, err := bus.store.FetchPendingOutbox(ctx, cb.DefaultBatchSize, bus.now())
	if err != nil || len(envs) == 0 {
		return err
	}
	results, err := t.SendBatch(ctx, envs)
	if err != nil {
		ids := make([]string, len(envs))
		for i, e := range envs {
			ids[i] = e.EnvelopeID
		}
		_ = bus.store.MarkOutboxRetry(ctx, ids, err.Error(), bus.now())
		return err
	}
	return bus.store.MarkOutboxResults(ctx, results, bus.now())
}

// PullAndProcessOnce performs one long-poll cycle, handles anti-entropy sync-state if
// HubCenter versions are ahead, executes inbound events/RPCs, and acks/replies.
func PullAndProcessOnce(ctx context.Context, bus *LocalBus, t *HTTPTransport, waitSec int) error {
	envs, reqs, pVer, sVer, err := t.PullOnce(ctx, cb.DefaultBatchSize, waitSec)
	if err != nil {
		return err
	}
	snap := bus.policy.Snapshot()
	if pVer > snap.PolicyVersion || sVer > snap.ScopeVersion {
		if pv, sv, rules, scopes, members, serr := t.SyncState(ctx); serr == nil {
			_ = bus.store.ReplaceSnapshot(ctx, pv, sv, rules, scopes, members, bus.now())
			_ = bus.ReloadSnapshot(ctx)
		}
	}
	if len(envs) > 0 {
		acks := make([]cb.AckItem, 0, len(envs))
		for _, env := range envs {
			acks = append(acks, bus.DispatchInbound(ctx, env))
		}
		_ = t.AckBatch(ctx, acks)
	}
	for _, r := range reqs {
		br := bus.DispatchInboundRequest(ctx, r)
		_ = t.Reply(ctx, r, br)
	}
	return nil
}
