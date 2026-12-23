package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

const (
	botEventsKeepaliveInterval = 25 * time.Second
	botEventsRunsTick          = 5 * time.Second
	botEventsRoomTick          = 4 * time.Second
	botEventsFeaturesTick      = 30 * time.Second
	botEventsMaxBotIDs         = 8
)

func parseBotEventIDs(primary string, multi string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, 2)
	add := func(raw string) {
		id := strings.TrimSpace(raw)
		if id == "" || len(out) >= botEventsMaxBotIDs {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	add(primary)
	if strings.TrimSpace(multi) != "" {
		for _, part := range strings.Split(multi, ",") {
			add(part)
		}
	}
	return out
}

// BotEventsHandler GET /api/v1/bots/events
//
// SYS-04: Single multiplexed SSE event stream that converges the MBot web UI's
// five independent polling loops (conversation, overview, active runs, rooms,
// and collab features) onto one persistent HTTP connection per browser session.
//
// Query parameters:
//   - bot_id: primary selected bot id (optional)
//   - bot_ids: comma-separated bot ids for multi-tab BroadcastChannel sharing (optional, max 8)
//   - after: conversation journal cursor for primary bot_id (int64, optional)
//   - overview_after: overview head cursor (int64, optional)
//   - room_id: active group room id when the rooms panel is open (optional)
//   - include_runs: "1" (default) or "0"
//   - include_features: "1" (default) or "0"
func BotEventsHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeError(w, http.StatusInternalServerError, "STREAM_UNSUPPORTED", "streaming is not supported")
			return
		}

		q := r.URL.Query()
		primaryBotID := strings.TrimSpace(q.Get("bot_id"))
		botIDs := parseBotEventIDs(primaryBotID, q.Get("bot_ids"))
		after, _ := strconv.ParseInt(strings.TrimSpace(q.Get("after")), 10, 64)
		overviewAfter, _ := strconv.ParseInt(strings.TrimSpace(q.Get("overview_after")), 10, 64)
		roomID := strings.TrimSpace(q.Get("room_id"))
		includeRuns := strings.TrimSpace(q.Get("include_runs")) != "0"
		includeFeatures := strings.TrimSpace(q.Get("include_features")) != "0"

		convAfter := make(map[string]int64, len(botIDs))
		for _, id := range botIDs {
			if id == primaryBotID {
				convAfter[id] = after
			} else {
				convAfter[id] = 0
			}
		}

		// Verify user access & initial wake channel before committing 200 SSE headers.
		_, wake, err := svc.ConversationWake(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}

		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store, no-transform")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)

		ctx := r.Context()
		writeEvent := func(event string, payload any) bool {
			raw, err := json.Marshal(payload)
			if err != nil {
				return true
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw); err != nil {
				return false
			}
			flusher.Flush()
			return true
		}

		lastRunsJSON := make(map[string]string, len(botIDs))
		var lastRoomJSON, lastFeaturesJSON string

		pushConversationAndOverview := func(forceOverview bool) bool {
			for _, bid := range botIDs {
				page, err := svc.ReadConversation(ctx, principal.TenantID, principal.UserID, bid, convAfter[bid], 0, 0)
				if err == nil && (len(page.Entries) > 0 || page.Reset) {
					convAfter[bid] = page.Next
					if !writeEvent("conversation", map[string]any{
						"bot_id":  bid,
						"entries": page.Entries,
						"next":    page.Next,
						"head":    page.Head,
						"reset":   page.Reset,
						"more":    page.More,
					}) {
						return false
					}
				}
			}
			ov, err := svc.ReadBotOverview(ctx, principal.TenantID, principal.UserID, overviewAfter, 0)
			if err == nil && (forceOverview || ov.Reset || ov.Head != overviewAfter || len(ov.Items) > 0) {
				overviewAfter = ov.Head
				if !writeEvent("overview", ov) {
					return false
				}
			}
			return true
		}

		pushRuns := func() bool {
			if !includeRuns || len(botIDs) == 0 {
				return true
			}
			for _, bid := range botIDs {
				reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
				report, err := svc.ActiveDesktopRunsWithMeta(reqCtx, principal.TenantID, principal.UserID, bid)
				cancel()
				if err != nil {
					continue
				}
				items := report.Items
				if items == nil {
					items = []botmgmt.ActiveDesktopRun{}
				}
				payload := map[string]any{
					"bot_id": bid,
					"items":  items,
				}
				if report.Degraded {
					payload["degraded"] = true
					payload["partial_errors"] = report.PartialErrors
				}
				raw, err := json.Marshal(payload)
				if err != nil {
					continue
				}
				encoded := string(raw)
				if encoded == lastRunsJSON[bid] {
					continue
				}
				lastRunsJSON[bid] = encoded
				if _, err := fmt.Fprintf(w, "event: runs\ndata: %s\n\n", encoded); err != nil {
					return false
				}
				flusher.Flush()
			}
			return true
		}

		pushRoom := func() bool {
			if roomID == "" {
				return true
			}
			items, err := svc.ListSaid(ctx, principal.TenantID, principal.UserID, roomID)
			if err != nil {
				return true
			}
			if items == nil {
				items = []botmgmt.BotCrossNote{}
			}
			payload := map[string]any{
				"room_id": roomID,
				"items":   items,
			}
			raw, err := json.Marshal(payload)
			if err != nil {
				return true
			}
			encoded := string(raw)
			if encoded == lastRoomJSON {
				return true
			}
			lastRoomJSON = encoded
			if _, err := fmt.Fprintf(w, "event: room\ndata: %s\n\n", encoded); err != nil {
				return false
			}
			flusher.Flush()
			return true
		}

		pushFeatures := func() bool {
			if !includeFeatures {
				return true
			}
			feats := botmgmt.CollabFeatures()
			raw, err := json.Marshal(feats)
			if err != nil {
				return true
			}
			encoded := string(raw)
			if encoded == lastFeaturesJSON {
				return true
			}
			lastFeaturesJSON = encoded
			if _, err := fmt.Fprintf(w, "event: features\ndata: %s\n\n", encoded); err != nil {
				return false
			}
			flusher.Flush()
			return true
		}

		// Initial snapshot burst on connect.
		if !writeEvent("ready", map[string]any{"ok": true, "bot_id": primaryBotID, "bot_ids": botIDs, "room_id": roomID}) {
			return
		}
		if !pushConversationAndOverview(true) || !pushFeatures() || !pushRuns() || !pushRoom() {
			return
		}

		keepalive := time.NewTicker(botEventsKeepaliveInterval)
		defer keepalive.Stop()

		var runsC <-chan time.Time
		if includeRuns && len(botIDs) > 0 {
			t := time.NewTicker(botEventsRunsTick)
			defer t.Stop()
			runsC = t.C
		}
		var roomC <-chan time.Time
		if roomID != "" {
			t := time.NewTicker(botEventsRoomTick)
			defer t.Stop()
			roomC = t.C
		}
		var featuresC <-chan time.Time
		if includeFeatures {
			t := time.NewTicker(botEventsFeaturesTick)
			defer t.Stop()
			featuresC = t.C
		}

		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
				// Acquire the next wake channel BEFORE reading so any write that
				// lands during pushConversationAndOverview immediately triggers
				// the next iteration instead of being missed.
				_, nextWake, werr := svc.ConversationWake(ctx, principal.TenantID, principal.UserID)
				if werr != nil {
					return
				}
				wake = nextWake
				if !pushConversationAndOverview(false) {
					return
				}
			case <-runsC:
				if !pushRuns() {
					return
				}
			case <-roomC:
				if !pushRoom() {
					return
				}
			case <-featuresC:
				if !pushFeatures() {
					return
				}
			case <-keepalive.C:
				if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	}
}
