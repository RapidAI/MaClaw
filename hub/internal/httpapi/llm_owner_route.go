package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/llmpool"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/im"
	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
)

// ownerRouteProviderID is the provider id the owner's own model runs under
// in the access log. It names the owner, not a tenant provider.
func ownerRouteProviderID(userID string) string {
	return "owner:" + strings.TrimSpace(userID)
}

// ownerRouteDecision is the outcome of the owner-route check.
type ownerRouteDecision struct {
	// Provider is the provider the request runs on.
	Provider *im.LLMProvider
	// Model is the model the request runs under.
	Model *llmservice.AuthorizedModel
	// ProviderID names the provider in the access log.
	ProviderID string
	// Unavailable reports that the owner's own model cannot run: its
	// credential could not be read. The call is refused then, because the
	// official service is not a substitute for a model the owner
	// configured.
	Unavailable bool
}

// ownerModelRouteRequested reports whether the caller explicitly opted into
// running this call on the model the owner configured.
//
// Only first-party auxiliary calls (布宝 replies, desktop-bot readings) opt in
// with X-MaClaw-Owner-Model-Route: 1. Every other request — including a GUI
// Agent turn that explicitly chose "MaClaw 官方" — keeps the service route it
// asked for, so an account's leftover custom model can never replace a
// request-level official selection. A request that pins a service group has
// named its route too, so the owner default never overrides it.
func ownerModelRouteRequested(r *http.Request) bool {
	if r == nil {
		return false
	}
	if strings.TrimSpace(r.Header.Get(llmpool.ServiceGroupIDHeader)) != "" {
		return false
	}
	return strings.TrimSpace(r.Header.Get(llmpool.OwnerModelRouteHeader)) == "1"
}

// ownerRouteDecisionFor decides whether a request runs on the model its
// caller configured.
//
// The owner route is opt-in per request: a caller that did not ask for it
// keeps the service route, even when the owner's every role runs on a model
// of their own. That protects the request-level "MaClaw 官方" selection from
// being replaced by account-level routing defaults.
//
// The MaClaw official service takes part in an owner's configuration when
// one of their roles runs on it. An owner whose every role runs on a model
// of their own has no official service in their configuration, so an opted-in
// auxiliary call runs on their own model: the official service is not part
// of the deal and no official quota is spent.
//
// A nil result means the request keeps the service route.
func ownerRouteDecisionFor(ctx context.Context, r *http.Request, principal *auth.ViewerPrincipal) *ownerRouteDecision {
	if !ownerModelRouteRequested(r) {
		return nil
	}
	if principal == nil || principal.IsLLMEndpointAPIKey() {
		return nil
	}
	userID := strings.TrimSpace(principal.UserID)
	if userID == "" {
		return nil
	}
	set := im.OwnerRouteSetFor(ctx, userID)
	if set == nil || set.HasOfficial {
		return nil
	}
	route := set.Route(agentservice.LLMRoleForeground)
	if route == nil || route.Official {
		return nil
	}
	decision := &ownerRouteDecision{ProviderID: ownerRouteProviderID(userID)}
	if route.Config == nil || route.CredentialMissing || strings.TrimSpace(route.Config.APIKey) == "" {
		decision.Unavailable = true
		return decision
	}
	decision.Provider = &im.LLMProvider{
		ID:       decision.ProviderID,
		Name:     decision.ProviderID,
		APIURL:   strings.TrimSpace(route.Config.APIURL),
		APIKey:   strings.TrimSpace(route.Config.APIKey),
		Model:    strings.TrimSpace(route.Config.Model),
		Protocol: normalizeProviderProtocol(route.Config.Protocol),
		WireAPI:  normalizeProviderWireAPI(route.Config.WireAPI),
	}
	modelName := strings.TrimSpace(route.Config.Model)
	if modelName == "" {
		modelName = decision.ProviderID
	}
	decision.Model = &llmservice.AuthorizedModel{Name: modelName}
	return decision
}

// serveOwnerRouteLLMRequest runs one chat request on the model its caller
// configured.
//
// The official service is not part of the deal for this caller, so the
// request never reaches it: a failure is reported to the caller instead of
// quietly spending official quota.
func serveOwnerRouteLLMRequest(w http.ResponseWriter, r *http.Request, decision *ownerRouteDecision, body map[string]any, externalModel string) ([]byte, corelib.TokenUsageStat, int, string, bool, error) {
	provider := decision.Provider
	if !llmEndpointStreamRequested(body) {
		respBody, statusCode, err := forwardLLMRequest(r, provider, body, externalModel)
		return respBody, parseUsageStats(respBody), statusCode, decision.ProviderID, false, err
	}
	ctx := r.Context()
	tail := &openAIStreamTail{}
	keepalive := newStreamKeepaliveSlot()
	streamReq := r.WithContext(withStreamKeepalive(withOpenAIStreamTail(ctx, tail), keepalive))
	defer func() {
		keepalive.halt()
		flushOpenAIStreamTail(w, tail, nil)
	}()
	resp, release, err := openLLMStreamRequest(streamReq, provider, body)
	if err != nil {
		return nil, corelib.TokenUsageStat{}, 0, decision.ProviderID, false, err
	}
	defer release()
	usage, wroteStream, err := writeOpenAIStreamResponse(w, resp, provider, decision.Model, externalModel, nil, tail, keepalive)
	return nil, usage, resp.StatusCode, decision.ProviderID, wroteStream, err
}

// serveOwnerRouteResponsesRequest runs one Responses request on the model
// its caller configured.
//
// The request is carried to the owner's provider in the chat shape every
// provider speaks, and the answer is carried back in the envelope the
// caller asked for.
func serveOwnerRouteResponsesRequest(w http.ResponseWriter, r *http.Request, decision *ownerRouteDecision, body map[string]any, externalModel string) ([]byte, corelib.TokenUsageStat, int, string, bool, error) {
	chatBody, responseModel, err := corelib.OpenAICompatResponsesRequestToChat(body)
	if err != nil {
		return nil, corelib.TokenUsageStat{}, 0, decision.ProviderID, false, err
	}
	if strings.TrimSpace(responseModel) == "" {
		responseModel = externalModel
	}
	provider := decision.Provider
	if !llmEndpointStreamRequested(body) {
		respBody, statusCode, err := forwardLLMRequest(r, provider, chatBody, externalModel)
		usage := parseUsageStats(respBody)
		if err != nil || statusCode >= 400 {
			return respBody, usage, statusCode, decision.ProviderID, false, err
		}
		converted, convErr := corelib.OpenAICompatChatResponseToResponses(respBody, responseModel)
		if convErr != nil {
			return respBody, usage, statusCode, decision.ProviderID, false, convErr
		}
		return converted, usage, statusCode, decision.ProviderID, false, nil
	}
	ctx := r.Context()
	tail := &openAIStreamTail{}
	keepalive := newStreamKeepaliveSlot()
	streamReq := r.WithContext(withStreamKeepalive(withOpenAIStreamTail(ctx, tail), keepalive))
	defer func() {
		keepalive.halt()
		flushOpenAIStreamTail(w, tail, nil)
	}()
	resp, release, err := openLLMStreamRequest(streamReq, provider, chatBody)
	if err != nil {
		return nil, corelib.TokenUsageStat{}, 0, decision.ProviderID, false, err
	}
	defer release()
	usage, wroteStream, err := writeOpenAIChatAsResponsesStreamResponse(w, resp, provider, decision.Model, responseModel, nil, keepalive)
	return nil, usage, resp.StatusCode, decision.ProviderID, wroteStream, err
}

// ownerRouteUpstreamMessage describes what the owner's own provider
// answered.
func ownerRouteUpstreamMessage(status int, respBody []byte) string {
	snippet := strings.TrimSpace(string(respBody))
	if len(snippet) > 500 {
		snippet = snippet[:500] + "..."
	}
	if snippet == "" {
		return "the model you configured for this role returned http " + strconv.Itoa(status)
	}
	return snippet
}
