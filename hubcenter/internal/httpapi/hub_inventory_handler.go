package httpapi

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubs"
)

const (
	// hubInventoryChunkBodyLimit bounds one chunk request; chunks carry
	// base64 of at most hubInventoryChunkRawLimit compressed bytes.
	hubInventoryChunkBodyLimit = 4 << 20
	hubInventoryChunkRawLimit  = 512 << 10
	hubInventoryMaxChunks      = 64
	hubInventoryMaxCompressed  = 16 << 20
	hubInventoryMaxRawBytes    = 64 << 20
	hubInventoryStageMaxAge    = 10 * time.Minute
)

// hubInventoryChunkRequest is one chunk of a sharded capability inventory.
// Encoding "gzip" means the concatenated chunk bytes are one gzip stream of
// the canonical capabilities JSON; empty means plain JSON.
type hubInventoryChunkRequest struct {
	HubSecret string `json:"hub_secret"`
	Digest    string `json:"digest"`
	Index     int    `json:"index"`
	Count     int    `json:"count"`
	Encoding  string `json:"encoding,omitempty"`
	Data      string `json:"data"`
}

type hubInventoryUpload struct {
	digest    string
	count     int
	encoding  string
	chunks    [][]byte
	received  []bool
	got       int
	totalSize int
	updatedAt time.Time
}

type hubInventoryStaging struct {
	mu      sync.Mutex
	entries map[string]*hubInventoryUpload
}

func newHubInventoryStaging() *hubInventoryStaging {
	return &hubInventoryStaging{entries: map[string]*hubInventoryUpload{}}
}

func (st *hubInventoryStaging) pruneLocked(now time.Time) {
	for key, entry := range st.entries {
		if entry == nil || now.Sub(entry.updatedAt) > hubInventoryStageMaxAge {
			delete(st.entries, key)
		}
	}
}

func (st *hubInventoryStaging) add(hubID, digest, encoding string, index, count int, data []byte) (received int, complete [][]byte, err error) {
	key := strings.TrimSpace(hubID) + "\x00" + digest
	now := time.Now()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.pruneLocked(now)
	entry := st.entries[key]
	if entry == nil || entry.count != count || entry.encoding != encoding {
		entry = &hubInventoryUpload{
			digest:    digest,
			count:     count,
			encoding:  encoding,
			chunks:    make([][]byte, count),
			received:  make([]bool, count),
			updatedAt: now,
		}
		st.entries[key] = entry
	}
	entry.updatedAt = now
	if !entry.received[index] {
		if entry.totalSize+len(data) > hubInventoryMaxCompressed {
			delete(st.entries, key)
			return 0, nil, errors.New("inventory upload is too large")
		}
		entry.chunks[index] = append([]byte(nil), data...)
		entry.received[index] = true
		entry.got++
		entry.totalSize += len(data)
	}
	if entry.got == entry.count {
		delete(st.entries, key)
		return entry.got, entry.chunks, nil
	}
	return entry.got, nil, nil
}

func HubInventoryHandler(service *hubs.Service) http.HandlerFunc {
	staging := newHubInventoryStaging()
	return func(w http.ResponseWriter, r *http.Request) {
		if service == nil {
			writeError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "Hub inventory endpoint is unavailable")
			return
		}
		hubID := strings.TrimSpace(r.PathValue("id"))
		if hubID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_HUB_ID", "Hub id is required")
			return
		}
		var req hubInventoryChunkRequest
		if err := decodeLimitedJSON(w, r, &req, hubInventoryChunkBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
			return
		}
		req.Digest = strings.TrimSpace(req.Digest)
		req.Encoding = strings.ToLower(strings.TrimSpace(req.Encoding))
		if req.Digest == "" || len(req.Digest) > 128 || req.Count <= 0 || req.Count > hubInventoryMaxChunks ||
			req.Index < 0 || req.Index >= req.Count || req.Data == "" || (req.Encoding != "" && req.Encoding != "gzip") {
			writeError(w, http.StatusBadRequest, "INVALID_INVENTORY_CHUNK", "invalid inventory chunk fields")
			return
		}
		if err := service.VerifyHubSecret(r.Context(), hubID, req.HubSecret); err != nil {
			writeHubInventoryAuthError(w, err)
			return
		}
		data, err := base64.StdEncoding.DecodeString(req.Data)
		if err != nil || len(data) == 0 || len(data) > hubInventoryChunkRawLimit {
			writeError(w, http.StatusBadRequest, "INVALID_INVENTORY_CHUNK", "invalid base64 chunk data")
			return
		}
		received, chunks, err := staging.add(hubID, req.Digest, req.Encoding, req.Index, req.Count, data)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_INVENTORY_CHUNK", err.Error())
			return
		}
		if chunks == nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "received": received, "count": req.Count})
			return
		}
		joined := bytes.Join(chunks, nil)
		raw := joined
		if req.Encoding == "gzip" {
			zr, err := gzip.NewReader(bytes.NewReader(joined))
			if err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_INVENTORY", "invalid gzip inventory payload")
				return
			}
			raw, err = io.ReadAll(io.LimitReader(zr, hubInventoryMaxRawBytes+1))
			_ = zr.Close()
			if err != nil || len(raw) > hubInventoryMaxRawBytes {
				writeError(w, http.StatusBadRequest, "INVALID_INVENTORY", "invalid or oversized gzip inventory payload")
				return
			}
		}
		var capabilities map[string]any
		if err := json.Unmarshal(raw, &capabilities); err != nil || len(capabilities) == 0 {
			writeError(w, http.StatusBadRequest, "INVALID_INVENTORY", "invalid inventory JSON")
			return
		}
		if err := service.ApplyHubInventory(r.Context(), hubID, req.HubSecret, req.Digest, capabilities); err != nil {
			if errors.Is(err, hubs.ErrHubUnauthorized) || errors.Is(err, hubs.ErrHubPendingConfirmation) || errors.Is(err, hubs.ErrHubDisabled) || errors.Is(err, hubs.ErrHubNotReadyOnNode) {
				writeHubInventoryAuthError(w, err)
				return
			}
			writeError(w, http.StatusBadRequest, "INVALID_INVENTORY", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "applied": true, "count": req.Count})
	}
}

func writeHubInventoryAuthError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, hubs.ErrHubNotReadyOnNode):
		writeClientAwareError(w, http.StatusConflict, "HUB_NOT_READY_ON_NODE", "Hub metadata is not available on this node yet.", true, true)
	case errors.Is(err, hubs.ErrHubUnauthorized):
		writeError(w, http.StatusUnauthorized, "HUB_UNREGISTERED", "Hub is not registered")
	case errors.Is(err, hubs.ErrHubDisabled):
		writeError(w, http.StatusLocked, "HUB_DISABLED", "Hub has been disabled by Hub Center")
	case errors.Is(err, hubs.ErrHubPendingConfirmation):
		writeError(w, http.StatusConflict, "HUB_PENDING_CONFIRMATION", "Hub registration is waiting for email confirmation")
	default:
		writeError(w, http.StatusInternalServerError, "INVENTORY_FAILED", err.Error())
	}
}
