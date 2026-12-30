package hubbus

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

// RegisterRoutes mounts all HubCenter bus HTTP routes onto mux.
func RegisterRoutes(mux *http.ServeMux, svc *Service) {
	if mux == nil || svc == nil {
		return
	}
	mux.HandleFunc("POST /api/v1/hub-bus/send", svc.handleSend)
	mux.HandleFunc("POST /api/v1/hub-bus/pull", svc.handlePull)
	mux.HandleFunc("POST /api/v1/hub-bus/ack", svc.handleAck)
	mux.HandleFunc("POST /api/v1/hub-bus/request", svc.handleRequest)
	mux.HandleFunc("POST /api/v1/hub-bus/reply", svc.handleReply)
	mux.HandleFunc("GET /api/v1/hub-bus/data/{grant_id}", svc.handleDataDownload)
	mux.HandleFunc("POST /api/v1/hub-bus/data/{grant_id}/upload", svc.handleDataUpload)
	mux.HandleFunc("GET /api/v1/hub-bus/sync-state", svc.handleSyncState)
	mux.HandleFunc("GET /api/v1/hub-bus/policies", svc.handlePolicies)
}

func (s *Service) authenticateHub(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	hubID := strings.TrimSpace(r.Header.Get("X-Hub-ID"))
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	token := ""
	if strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
		token = strings.TrimSpace(authHdr[7:])
	}
	if hubID == "" || token == "" {
		writeBusJSON(w, http.StatusUnauthorized, map[string]any{"code": cb.ErrCodeUnauthorized, "message": "missing X-Hub-ID or Bearer token"})
		return "", "", false
	}
	if s.auth != nil {
		if err := s.auth.VerifyHubSecret(r.Context(), hubID, token); err != nil {
			writeBusJSON(w, http.StatusUnauthorized, map[string]any{"code": cb.ErrCodeUnauthorized, "message": "invalid hub credentials"})
			return "", "", false
		}
	}
	nodeID := strings.TrimSpace(r.Header.Get("X-Hub-Node-ID"))
	return hubID, nodeID, true
}

func (s *Service) handleSend(w http.ResponseWriter, r *http.Request) {
	hubID, _, ok := s.authenticateHub(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, cb.MaxBatchRequestBytes)
	var bodyReader io.Reader = r.Body
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "zstd") {
		dec, err := cb.DecompressZstdReader(r.Body)
		if err != nil {
			code := cb.ErrorCodeOf(err)
			if code == "" {
				code = cb.ErrCodeInvalidInput
			}
			writeBusJSON(w, cb.HTTPStatusForCode(code), map[string]any{"code": code, "message": err.Error()})
			return
		}
		bodyReader = dec
	}
	var req struct {
		Envelopes []cb.WireEnvelope `json:"envelopes"`
	}
	if err := json.NewDecoder(bodyReader).Decode(&req); err != nil {
		writeBusJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"code": cb.ErrCodePayloadTooLarge, "message": err.Error()})
		return
	}
	envs := make([]cb.BusEnvelope, 0, len(req.Envelopes))
	for _, we := range req.Envelopes {
		env, err := cb.UnmarshalWire(we)
		if err != nil {
			code := cb.ErrorCodeOf(err)
			if code == "" {
				code = cb.ErrCodeInvalidInput
			}
			writeBusJSON(w, cb.HTTPStatusForCode(code), map[string]any{"code": code, "message": err.Error()})
			return
		}
		envs = append(envs, env)
	}
	results, err := s.SendBatch(r.Context(), hubID, envs)
	if err != nil {
		writeBusJSON(w, http.StatusInternalServerError, map[string]any{"code": "INTERNAL", "message": err.Error()})
		return
	}
	writeBusJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Service) handlePull(w http.ResponseWriter, r *http.Request) {
	hubID, nodeID, ok := s.authenticateHub(w, r)
	if !ok {
		return
	}
	var req struct {
		Limit   int `json:"limit"`
		WaitSec int `json:"wait_sec"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	waitDur := time.Duration(req.WaitSec) * time.Second
	if req.WaitSec <= 0 {
		waitDur = 5 * time.Second
	}
	envs, reqs, err := s.Pull(r.Context(), hubID, nodeID, req.Limit, waitDur)
	if err != nil {
		if r.Context().Err() != nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeBusJSON(w, http.StatusInternalServerError, map[string]any{"code": "INTERNAL", "message": err.Error()})
		return
	}
	wireEnvs := make([]cb.WireEnvelope, 0, len(envs))
	for _, e := range envs {
		if we, merr := cb.MarshalWire(e); merr == nil {
			wireEnvs = append(wireEnvs, we)
		}
	}
	wireReqs := make([]cb.WireEnvelope, 0, len(reqs))
	for _, e := range reqs {
		if we, merr := cb.MarshalWire(e); merr == nil {
			wireReqs = append(wireReqs, we)
		}
	}
	snap := s.policy.Snapshot()
	w.Header().Set("X-Bus-Policy-Version", strconv.FormatInt(snap.PolicyVersion, 10))
	w.Header().Set("X-Bus-Scope-Version", strconv.FormatInt(snap.ScopeVersion, 10))
	writeBusJSON(w, http.StatusOK, map[string]any{"envelopes": wireEnvs, "requests": wireReqs})
}

func (s *Service) handleAck(w http.ResponseWriter, r *http.Request) {
	hubID, _, ok := s.authenticateHub(w, r)
	if !ok {
		return
	}
	var req struct {
		Acks []cb.AckItem `json:"acks"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, cb.MaxBatchRequestBytes)).Decode(&req); err != nil {
		writeBusJSON(w, http.StatusBadRequest, map[string]any{"code": cb.ErrCodeInvalidInput, "message": err.Error()})
		return
	}
	if err := s.AckBatch(r.Context(), hubID, req.Acks); err != nil {
		writeBusJSON(w, http.StatusInternalServerError, map[string]any{"code": "INTERNAL", "message": err.Error()})
		return
	}
	writeBusJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleRequest(w http.ResponseWriter, r *http.Request) {
	hubID, _, ok := s.authenticateHub(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, cb.MaxEnvelopePayloadBytes+8192)
	var req struct {
		Envelope   cb.WireEnvelope `json:"envelope"`
		TimeoutSec int             `json:"timeout_sec"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBusJSON(w, http.StatusBadRequest, map[string]any{"code": cb.ErrCodeInvalidInput, "message": err.Error()})
		return
	}
	env, err := cb.UnmarshalWire(req.Envelope)
	if err != nil {
		writeBusJSON(w, http.StatusBadRequest, map[string]any{"code": cb.ErrCodeInvalidInput, "message": err.Error()})
		return
	}
	timeout := time.Duration(req.TimeoutSec) * time.Second
	resp, err := s.Request(r.Context(), hubID, env, timeout)
	if err != nil {
		code := cb.ErrorCodeOf(err)
		if code == "" {
			code = cb.ErrCodeTargetOffline
		}
		writeBusJSON(w, cb.HTTPStatusForCode(code), map[string]any{"code": code, "message": err.Error()})
		return
	}
	var payloadRaw json.RawMessage
	if resp.Payload != nil {
		payloadRaw, _ = json.Marshal(resp.Payload)
	}
	status := http.StatusOK
	if !resp.OK && resp.ErrorCode != "" {
		status = cb.HTTPStatusForCode(resp.ErrorCode)
	}
	writeBusJSON(w, status, map[string]any{
		"ok":         resp.OK,
		"error_code": resp.ErrorCode,
		"error_msg":  resp.ErrorMsg,
		"payload":    payloadRaw,
	})
}

func (s *Service) handleReply(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.authenticateHub(w, r); !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, cb.MaxEnvelopePayloadBytes+8192)
	var req struct {
		ReplyTo   string          `json:"reply_to"`
		Topic     cb.Topic        `json:"topic"`
		Kind      string          `json:"kind"`
		OK        bool            `json:"ok"`
		ErrorCode string          `json:"error_code"`
		ErrorMsg  string          `json:"error_msg"`
		Payload   json.RawMessage `json:"payload"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBusJSON(w, http.StatusBadRequest, map[string]any{"code": cb.ErrCodeInvalidInput, "message": err.Error()})
		return
	}
	p, _ := cb.DecodePayload(req.Topic, req.Kind, req.Payload)
	delivered := s.Reply(req.ReplyTo, cb.BusResponse{
		OK:        req.OK,
		ErrorCode: req.ErrorCode,
		ErrorMsg:  req.ErrorMsg,
		Payload:   p,
	})
	writeBusJSON(w, http.StatusOK, map[string]any{"delivered": delivered})
}

func (s *Service) handleDataDownload(w http.ResponseWriter, r *http.Request) {
	dstHubID, _, ok := s.authenticateHub(w, r)
	if !ok {
		return
	}
	grantID := strings.TrimSpace(r.PathValue("grant_id"))
	srcHubID := strings.TrimSpace(r.URL.Query().Get("src_hub_id"))
	if grantID == "" || srcHubID == "" {
		writeBusJSON(w, http.StatusBadRequest, map[string]any{"code": cb.ErrCodeInvalidInput, "message": "grant_id and src_hub_id required"})
		return
	}
	if strings.TrimSpace(r.Header.Get("X-Data-Ticket")) == "" {
		writeBusJSON(w, http.StatusForbidden, map[string]any{"code": cb.ErrCodeAuthzDenied, "message": "X-Data-Ticket required"})
		return
	}
	sess, err := s.OpenRelayStream(r.Context(), dstHubID, grantID, srcHubID, r.Header.Get("Range"), "/api/v1/hub-bus/data/"+grantID+"/upload")
	if err != nil {
		code := cb.ErrorCodeOf(err)
		if code == "" {
			code = "INTERNAL"
		}
		writeBusJSON(w, cb.HTTPStatusForCode(code), map[string]any{"code": code, "message": err.Error()})
		return
	}
	defer s.closeRelayStream(sess)

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Stream-Session-ID", sess.streamSessionID)
	_, _ = io.Copy(w, sess.pr)
}

func (s *Service) handleDataUpload(w http.ResponseWriter, r *http.Request) {
	srcHubID, _, ok := s.authenticateHub(w, r)
	if !ok {
		return
	}
	grantID := strings.TrimSpace(r.PathValue("grant_id"))
	sessID := strings.TrimSpace(r.Header.Get("X-Stream-Session-ID"))
	token := strings.TrimSpace(r.Header.Get("X-Upload-Token"))
	sess, err := s.ConsumeUploadStream(sessID, grantID, srcHubID, token)
	if err != nil {
		code := cb.ErrorCodeOf(err)
		if code == "" {
			code = cb.ErrCodeAuthzDenied
		}
		writeBusJSON(w, cb.HTTPStatusForCode(code), map[string]any{"code": code, "message": err.Error()})
		return
	}
	_, err = io.Copy(sess.pw, r.Body)
	if err != nil {
		_ = sess.pw.CloseWithError(err)
		writeBusJSON(w, http.StatusBadGateway, map[string]any{"code": "STREAM_BROKEN", "message": err.Error()})
		return
	}
	_ = sess.pw.Close()
	writeBusJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleSyncState(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.authenticateHub(w, r); !ok {
		return
	}
	snap, err := s.store.LoadSnapshot(r.Context())
	if err != nil {
		writeBusJSON(w, http.StatusInternalServerError, map[string]any{"code": "INTERNAL", "message": err.Error()})
		return
	}
	s.policy.Swap(snap)
	rules, _ := s.store.ListPolicies(r.Context())
	scopes, _ := s.store.ListScopes(r.Context())
	members, _ := s.store.ListScopeMembers(r.Context(), "")
	writeBusJSON(w, http.StatusOK, map[string]any{
		"policy_version": snap.PolicyVersion,
		"scope_version":  snap.ScopeVersion,
		"policies":       rules,
		"scopes":         scopes,
		"members":        members,
	})
}

func (s *Service) handlePolicies(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.authenticateHub(w, r); !ok {
		return
	}
	rules, err := s.store.ListPolicies(r.Context())
	if err != nil {
		writeBusJSON(w, http.StatusInternalServerError, map[string]any{"code": "INTERNAL", "message": err.Error()})
		return
	}
	writeBusJSON(w, http.StatusOK, map[string]any{
		"policy_version": s.policy.Snapshot().PolicyVersion,
		"policies":       rules,
	})
}

func writeBusJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
