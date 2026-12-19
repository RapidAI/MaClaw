package center

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	// hubInventoryInlineMaxBytes is the capabilities JSON size above which
	// the Hub uploads the inventory through the sharded inventory endpoint
	// and sends a slim heartbeat instead of risking the HubCenter 64KiB
	// heartbeat body limit. Smaller inventories keep the legacy full
	// heartbeat (dual-write compatibility with older HubCenter nodes).
	hubInventoryInlineMaxBytes = 32 << 10
	// hubInventoryChunkBytes is the size of one compressed inventory chunk
	// before base64 encoding; the HubCenter endpoint accepts 4MiB bodies.
	hubInventoryChunkBytes        = 256 << 10
	capabilityInventoryShardedKey = "inventory_sharded"
)

// shardedCapabilities drops the heavy email-list capability fields and marks
// the heartbeat as sharded. HubCenter restores the lists from the full
// inventory uploaded through the chunked endpoint before comparing/storing.
// The same slim capabilities back the digest-only steady-state heartbeat, whose
// top-level inventory_digest_only heartbeat field tells HubCenter to reuse the
// stored inventory. Keeping the inventory_sharded capability marker is load-
// bearing for mixed-version load balancers: a HubCenter version that only knows
// the sharded merge path still restores the stored lists instead of reading the
// omitted keys as empty, and it ignores the unknown top-level field.
func shardedCapabilities(caps map[string]any) map[string]any {
	out := make(map[string]any, len(caps)+1)
	for key, value := range caps {
		switch key {
		case "user_emails", "tenant_user_emails", "tenant_admin_emails":
			continue
		}
		out[key] = value
	}
	out[capabilityInventoryShardedKey] = true
	return out
}

// inventoryShardChunks encodes the full capabilities JSON as one gzip stream
// split into base64 chunks. The digest is the content digest already carried
// in capabilities (or recomputed when absent).
func inventoryShardChunks(caps map[string]any) (chunks []string, digest string, err error) {
	raw, err := json.Marshal(caps)
	if err != nil {
		return nil, "", err
	}
	if value, ok := caps[capabilityInventoryDigestKey].(string); ok {
		digest = strings.TrimSpace(value)
	}
	if digest == "" {
		digest = capabilityInventoryDigest(caps)
	}
	var compressed bytes.Buffer
	zw, err := gzip.NewWriterLevel(&compressed, gzip.BestSpeed)
	if err != nil {
		return nil, "", err
	}
	if _, err := zw.Write(raw); err != nil {
		_ = zw.Close()
		return nil, "", err
	}
	if err := zw.Close(); err != nil {
		return nil, "", err
	}
	data := compressed.Bytes()
	for len(data) > 0 {
		n := hubInventoryChunkBytes
		if n > len(data) {
			n = len(data)
		}
		chunks = append(chunks, base64.StdEncoding.EncodeToString(data[:n]))
		data = data[n:]
	}
	if len(chunks) == 0 {
		chunks = append(chunks, "")
	}
	return chunks, digest, nil
}

type hubInventoryChunkPayload struct {
	HubSecret string `json:"hub_secret"`
	Digest    string `json:"digest"`
	Index     int    `json:"index"`
	Count     int    `json:"count"`
	Encoding  string `json:"encoding"`
	Data      string `json:"data"`
}

// uploadInventoryShards uploads one complete sharded inventory to baseURL.
// The caller sends the slim heartbeat only after this returns nil, so the
// HubCenter row already holds the full lists when the heartbeat arrives.
func (s *Service) uploadInventoryShards(ctx context.Context, baseURL, hubID, hubSecret string, caps map[string]any) error {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	hubID = strings.TrimSpace(hubID)
	if baseURL == "" || hubID == "" || hubSecret == "" || s == nil || s.client == nil {
		return fmt.Errorf("inventory shard upload is not configured")
	}
	chunks, digest, err := inventoryShardChunks(caps)
	if err != nil {
		return err
	}
	if digest == "" {
		return fmt.Errorf("inventory digest is empty")
	}
	endpoint := baseURL + "/api/hubs/" + hubID + "/inventory"
	for index, data := range chunks {
		body, err := json.Marshal(hubInventoryChunkPayload{
			HubSecret: hubSecret,
			Digest:    digest,
			Index:     index,
			Count:     len(chunks),
			Encoding:  "gzip",
			Data:      data,
		})
		if err != nil {
			return err
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := s.client.Do(httpReq)
		if err != nil {
			return err
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
			return fmt.Errorf("inventory shard upload failed with status %d", resp.StatusCode)
		}
	}
	return nil
}
