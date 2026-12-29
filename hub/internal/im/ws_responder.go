package im

import (
	"context"
	"encoding/json"
	"log"
	"time"
)

// WSAgentResponder adapts MessageRouter to the ws.IMAgentResponseHandler
// interface, parsing the raw JSON payload into an AgentResponse.
type WSAgentResponder struct {
	Router *MessageRouter

	// RemoteResponseRelay, when set in Hub cluster mode, forwards an
	// origin-tagged response back to the Hub node that originated requestID.
	RemoteResponseRelay func(ctx context.Context, requestID string, raw []byte) (handled bool, err error)

	// RemoteProgressRelay, when set in Hub cluster mode, forwards an
	// origin-tagged progress update back to the originating Hub node.
	RemoteProgressRelay func(ctx context.Context, requestID string, text string) (handled bool, err error)
}

// HandleAgentResponse parses the raw JSON payload and delegates to the
// MessageRouter (or relays it back to the originating cluster node).
func (w *WSAgentResponder) HandleAgentResponse(requestID string, raw json.RawMessage) {
	if w.RemoteResponseRelay != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		handled, err := w.RemoteResponseRelay(ctx, requestID, raw)
		cancel()
		if handled {
			if err != nil {
				log.Printf("[WSAgentResponder] remote response relay failed for request_id=%s: %v", requestID, err)
			}
			return
		}
	}
	w.HandleLocalAgentResponse(requestID, raw)
}

// HandleLocalAgentResponse delivers an agent response directly to the local
// MessageRouter without attempting remote cluster relay (prevents relay loops).
func (w *WSAgentResponder) HandleLocalAgentResponse(requestID string, raw json.RawMessage) {
	var envelope struct {
		Response AgentResponse `json:"response"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		// Try parsing as a direct AgentResponse (no wrapper).
		var direct AgentResponse
		if err2 := json.Unmarshal(raw, &direct); err2 != nil {
			log.Printf("[WSAgentResponder] failed to parse agent response for request_id=%s: %v", requestID, err)
			return
		}
		w.Router.HandleAgentResponse(requestID, &direct)
		return
	}
	resp := envelope.Response
	w.Router.HandleAgentResponse(requestID, &resp)
}

// HandleAgentProgress delegates progress updates to the MessageRouter
// (or relays them back to the originating cluster node).
func (w *WSAgentResponder) HandleAgentProgress(requestID string, text string) {
	if w.RemoteProgressRelay != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		handled, err := w.RemoteProgressRelay(ctx, requestID, text)
		cancel()
		if handled {
			if err != nil {
				log.Printf("[WSAgentResponder] remote progress relay failed for request_id=%s: %v", requestID, err)
			}
			return
		}
	}
	w.HandleLocalAgentProgress(requestID, text)
}

// HandleLocalAgentProgress delivers a progress update directly to the local
// MessageRouter without attempting remote cluster relay (prevents relay loops).
func (w *WSAgentResponder) HandleLocalAgentProgress(requestID string, text string) {
	w.Router.HandleAgentProgress(requestID, text)
}
