package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/providerauth"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const botLLMRelayTimeout = 5 * time.Minute

// BotLLMRelayModelsHandler GET /api/llm/v1/bot-provider/{provider_id}/models
func BotLLMRelayModelsHandler(identity *auth.IdentityService, system store.SystemSettingsRepository, botSvc *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateLLMEndpointRequest(r, identity, system)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		if botSvc == nil {
			writeError(w, http.StatusServiceUnavailable, "BOT_SERVICE_UNAVAILABLE", "MBot service unavailable")
			return
		}
		providerID := strings.TrimSpace(r.PathValue("provider_id"))
		resolved, err := botSvc.ResolveTenantLLMProvider(r.Context(), principal.TenantID, providerID, false, "")
		if err != nil {
			writeError(w, http.StatusNotFound, "PROVIDER_NOT_FOUND", err.Error())
			return
		}
		modelID := strings.TrimSpace(resolved.Model)
		if modelID == "" {
			modelID = resolved.Name
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"object": "list",
			"data": []map[string]any{
				{"id": modelID, "object": "model", "owned_by": resolved.Name},
			},
		})
	}
}

// BotLLMRelayChatCompletionsHandler POST /api/llm/v1/bot-provider/{provider_id}/chat/completions
// Proxies MBot LLM calls through Hub using the tenant's managed OAuth/account-login
// provider with proactive refresh, full OpenAI<->Anthropic/Responses/Google
// translation via corelib, and 401 single-retry recovery.
func BotLLMRelayChatCompletionsHandler(identity *auth.IdentityService, system store.SystemSettingsRepository, botSvc *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		serveBotLLMRelay(w, r, identity, system, botSvc, false)
	}
}

// BotLLMRelayResponsesHandler POST /api/llm/v1/bot-provider/{provider_id}/responses
func BotLLMRelayResponsesHandler(identity *auth.IdentityService, system store.SystemSettingsRepository, botSvc *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		serveBotLLMRelay(w, r, identity, system, botSvc, true)
	}
}

func serveBotLLMRelay(
	w http.ResponseWriter,
	r *http.Request,
	identity *auth.IdentityService,
	system store.SystemSettingsRepository,
	botSvc *botmgmt.Service,
	isResponses bool,
) {
	principal, err := authenticateLLMEndpointRequest(r, identity, system)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
		return
	}
	if botSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "BOT_SERVICE_UNAVAILABLE", "MBot service unavailable")
		return
	}
	providerID := strings.TrimSpace(r.PathValue("provider_id"))
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "failed to read request body")
		return
	}
	var body map[string]any
	if err := json.Unmarshal(rawBody, &body); err != nil || body == nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "request body must be valid JSON")
		return
	}

	resolved, err := botSvc.ResolveTenantLLMProvider(r.Context(), principal.TenantID, providerID, false, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, "BOT_PROVIDER_RESOLVE_FAILED", err.Error())
		return
	}

	// Normalize Responses requests into Chat Completions shape when forwarding
	// to non-Responses upstreams so Anthropic / OpenAI Chat / vendor upstreams work seamlessly.
	chatBody := body
	externalModel, _ := body["model"].(string)
	if isResponses && strings.ToLower(strings.TrimSpace(resolved.WireAPI)) != "responses" {
		if converted, respModel, convErr := corelib.OpenAICompatResponsesRequestToChat(body); convErr == nil {
			chatBody = converted
			if strings.TrimSpace(respModel) != "" {
				externalModel = respModel
			}
		}
	}
	if strings.TrimSpace(externalModel) == "" || strings.EqualFold(strings.TrimSpace(externalModel), "auto") {
		externalModel = resolved.Model
		chatBody["model"] = resolved.Model
	}

	wantStream := llmEndpointStreamRequested(chatBody)
	canPassthroughStream := !strings.EqualFold(strings.TrimSpace(resolved.Protocol), "anthropic") &&
		!strings.EqualFold(strings.TrimSpace(resolved.Protocol), "google_interactions") &&
		strings.ToLower(strings.TrimSpace(resolved.WireAPI)) != "responses" &&
		strings.ToLower(strings.TrimSpace(resolved.WireAPI)) != "responses-ws"

	if wantStream && canPassthroughStream {
		resp, err := openBotRelayStream(r.Context(), resolved, chatBody)
		if err == nil && resp.StatusCode == http.StatusUnauthorized && resolved.Auth != nil && resolved.Auth.HasRefreshMaterial() {
			failedToken := resolved.Key
			_ = resp.Body.Close()
			if refreshed, rErr := botSvc.ResolveTenantLLMProvider(r.Context(), principal.TenantID, providerID, true, failedToken); rErr == nil {
				resolved = refreshed
				resp, err = openBotRelayStream(r.Context(), resolved, chatBody)
			}
		}
		if err != nil {
			writeError(w, http.StatusBadGateway, "UPSTREAM_REQUEST_FAILED", err.Error())
			return
		}
		defer resp.Body.Close()
		copyRelayStreamResponse(w, resp)
		return
	}

	// Non-streaming (and SSE-wrapped fallback for Anthropic / Responses / Google
	// Interactions) uses corelib.ForwardLLMEndpointProviderRequest which
	// natively translates OpenAI Chat <-> Anthropic / Responses / Google.
	if wantStream {
		chatBody["stream"] = false
	}
	respBody, statusCode, err := doBotRelayNonStream(r, resolved, chatBody, externalModel)
	if (err == nil && statusCode == http.StatusUnauthorized) && resolved.Auth != nil && resolved.Auth.HasRefreshMaterial() {
		failedToken := resolved.Key
		if refreshed, rErr := botSvc.ResolveTenantLLMProvider(r.Context(), principal.TenantID, providerID, true, failedToken); rErr == nil {
			resolved = refreshed
			respBody, statusCode, err = doBotRelayNonStream(r, resolved, chatBody, externalModel)
		}
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, "UPSTREAM_REQUEST_FAILED", err.Error())
		return
	}
	if statusCode <= 0 {
		statusCode = http.StatusOK
	}
	if wantStream && statusCode >= 200 && statusCode < 300 {
		writeOpenAIChatCompletionAsSSE(w, respBody)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_, _ = w.Write(respBody)
}

func buildBotRelayClientAndProvider(resolved botmgmt.ResolvedTenantLLMProvider) (*http.Client, corelib.LLMEndpointProvider) {
	var cred providerauth.Credential
	if resolved.Auth != nil {
		cred = *resolved.Auth
	} else {
		cred = providerauth.Credential{
			AuthKind:    resolved.AuthKind,
			Edition:     resolved.Edition,
			AccessToken: resolved.Key,
		}
	}
	client := providerauth.WrapClientWithAuth(&http.Client{Timeout: botLLMRelayTimeout}, cred, resolved.Protocol, resolved.URL)
	ep := corelib.LLMEndpointProvider{
		ID:       resolved.ID,
		Name:     resolved.Name,
		APIURL:   resolved.URL,
		APIKey:   resolved.Key,
		Model:    resolved.Model,
		Protocol: resolved.Protocol,
		WireAPI:  resolved.WireAPI,
	}
	return client, ep
}

func doBotRelayNonStream(r *http.Request, resolved botmgmt.ResolvedTenantLLMProvider, body map[string]any, externalModel string) ([]byte, int, error) {
	client, ep := buildBotRelayClientAndProvider(resolved)
	return corelib.ForwardLLMEndpointProviderRequest(r.Context(), ep, body, client, externalModel)
}

func openBotRelayStream(ctx context.Context, resolved botmgmt.ResolvedTenantLLMProvider, body map[string]any) (*http.Response, error) {
	client, ep := buildBotRelayClientAndProvider(resolved)
	cfg := ep.MaclawLLMConfig()
	if resolved.Auth != nil {
		providerauth.ApplyToMaclawConfig(&cfg, *resolved.Auth)
	} else if providerauth.IsOAuthKind(resolved.AuthKind) {
		cfg.AuthType = "oauth"
	}
	return corelib.ForwardOpenAICompatStreamRequest(ctx, cfg, body, client)
}

func copyRelayStreamResponse(w http.ResponseWriter, resp *http.Response) {
	for k, vals := range resp.Header {
		lk := strings.ToLower(k)
		if lk == "content-length" || lk == "transfer-encoding" || lk == "connection" {
			continue
		}
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	flusher, canFlush := w.(http.Flusher)
	buf := make([]byte, 32*1024)
	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			_, _ = w.Write(buf[:n])
			if canFlush {
				flusher.Flush()
			}
		}
		if rErr != nil {
			break
		}
	}
}

// writeOpenAIChatCompletionAsSSE emits a translated non-streaming OpenAI Chat
// Completions payload as a valid OpenAI SSE stream so streaming clients work
// seamlessly against Anthropic / Responses / Google Interactions OAuth upstreams.
func writeOpenAIChatCompletionAsSSE(w http.ResponseWriter, respBody []byte) {
	var parsed map[string]any
	if err := json.Unmarshal(respBody, &parsed); err != nil || parsed == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(respBody)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher, canFlush := w.(http.Flusher)

	id, _ := parsed["id"].(string)
	if id == "" {
		id = "chatcmpl-relay"
	}
	model, _ := parsed["model"].(string)
	created := parsed["created"]
	if created == nil {
		created = time.Now().Unix()
	}

	choices, _ := parsed["choices"].([]any)
	deltaChoices := make([]map[string]any, 0, len(choices))
	finishChoices := make([]map[string]any, 0, len(choices))
	for idx, rawChoice := range choices {
		ch, _ := rawChoice.(map[string]any)
		if ch == nil {
			continue
		}
		msg, _ := ch["message"].(map[string]any)
		delta := map[string]any{"role": "assistant"}
		if msg != nil {
			if c, ok := msg["content"]; ok && c != nil {
				delta["content"] = c
			}
			if rc, ok := msg["reasoning_content"]; ok && rc != nil {
				delta["reasoning_content"] = rc
			}
			if tc, ok := msg["tool_calls"]; ok && tc != nil {
				delta["tool_calls"] = tc
			}
		}
		choiceIndex := idx
		if n, ok := ch["index"].(float64); ok {
			choiceIndex = int(n)
		}
		deltaChoices = append(deltaChoices, map[string]any{
			"index":         choiceIndex,
			"delta":         delta,
			"finish_reason": nil,
		})
		finishReason := ch["finish_reason"]
		if finishReason == nil {
			finishReason = "stop"
		}
		finishChoices = append(finishChoices, map[string]any{
			"index":         choiceIndex,
			"delta":         map[string]any{},
			"finish_reason": finishReason,
		})
	}

	writeEvent := func(obj map[string]any) {
		raw, err := json.Marshal(obj)
		if err != nil {
			return
		}
		_, _ = w.Write([]byte("data: "))
		_, _ = w.Write(raw)
		_, _ = w.Write([]byte("\n\n"))
		if canFlush {
			flusher.Flush()
		}
	}

	if len(deltaChoices) > 0 {
		writeEvent(map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": deltaChoices,
		})
	}
	finalChunk := map[string]any{
		"id":      id,
		"object":  "chat.completion.chunk",
		"created": created,
		"model":   model,
		"choices": finishChoices,
	}
	if usage, ok := parsed["usage"]; ok && usage != nil {
		finalChunk["usage"] = usage
	}
	writeEvent(finalChunk)
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
	if canFlush {
		flusher.Flush()
	}
}
