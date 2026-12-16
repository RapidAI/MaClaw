// Package codegenproxy implements a local HTTP proxy that accepts
// Anthropic Messages API requests and converts them to OpenAI chat
// completions format before forwarding to the upstream CodeGen service.
// This allows Claude Code (which speaks Anthropic protocol) to work
// with CodeGen (which only speaks OpenAI protocol).
package codegenproxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	llmcompat "github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/llmpool"
)

const codeGenQwenFlashMaxTokens = 8192
const codeGenQwenFlashToolDescriptionMax = 512
const codeGenQwenFlashSchemaDescriptionMax = 256
const codeGenQwenFlashToolLoopAfterToolResults = 32
const codeGenQwenFlashToolLoopRepeatedToolCalls = 8
const codeGenQwenFlashSystemPrompt = "You are QAgent Code, a helpful coding assistant. Follow the user's instructions, use available tools when needed, and report outcomes clearly."
const codeGenStreamMaxEventBytes = 32 * 1024 * 1024
const codeGenContentToolScanFlushBytes = 4096
const codeGenContentToolScanRetainBytes = 128

func setCodeGenUpstreamHeaders(req *http.Request, clientName string) {
	if req != nil {
		normalized := corelib.NormalizeCodeGenClientName(clientName)
		req.Header.Set("User-Agent", normalized)
		req.Header.Set(corelib.CodeGenClientNameHeader, normalized)
	}
}

func codeGenProxyOpenAIBaseURL(upURL, clientName string) string {
	return corelib.NormalizeGLMCodingPlanOpenAIBaseURL(strings.TrimRight(strings.TrimSpace(upURL), "/"), clientName)
}

func codeGenProxyChatCompletionsEndpoint(upURL, clientName string) string {
	baseURL := codeGenProxyOpenAIBaseURL(upURL, clientName)
	if codeGenProxyHasEmptyURLPath(baseURL) {
		return strings.TrimRight(baseURL, "/") + "/chat/completions"
	}
	return llmcompat.BuildOpenAIChatCompletionsEndpoint(baseURL)
}

func codeGenProxyModelsEndpoint(upURL, clientName, protocol string) string {
	baseURL := codeGenProxyOpenAIBaseURL(upURL, clientName)
	if codeGenProxyHasEmptyURLPath(baseURL) {
		return strings.TrimRight(baseURL, "/") + "/models"
	}
	candidates := llmcompat.BuildOpenAIModelsEndpointCandidates(baseURL, protocol)
	if len(candidates) == 0 {
		return strings.TrimRight(strings.TrimSpace(upURL), "/") + "/models"
	}
	return candidates[0]
}

func codeGenProxyHasEmptyURLPath(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed == nil {
		return false
	}
	return parsed.Scheme != "" && parsed.Host != "" && (parsed.Path == "" || parsed.Path == "/")
}

// Server is the local Anthropic→OpenAI protocol conversion proxy.
type Server struct {
	addr     string
	listener net.Listener
	srv      *http.Server
	client   *http.Client // reused for upstream requests
	upstream OpenAIUpstreamClient

	mu             sync.RWMutex
	upstreamURL    string // CodeGen OpenAI-compatible base URL
	apiKey         string // CodeGen access token
	clientName     string // upstream CodeGen client identity for User-Agent and X-Codegen-Client-Name
	clientKey      string // optional local proxy API key for OpenAI/Anthropic clients
	modelAliasByID map[string]string
	// localModelAlias is the stable name clients such as Codex send.
	// localModelTarget is the upstream model that name currently selects.
	localModelAlias  string
	localModelTarget string

	usageCallback func(promptTokens, completionTokens, totalTokens int)

	// cacheHitUsageCallback is called on cache hits with the token counts that
	// were saved (would have been consumed without cache). Thread-safe.
	cacheHitUsageCallback func(promptTokens, completionTokens, totalTokens int)

	// cacheHitCallback is called on each cache hit/miss event (optional).
	cacheHitCallback func(hit bool)

	// cacheDecisionCallback receives detailed cache lookup/store decisions.
	cacheDecisionCallback func(CacheDecisionEvent)

	// Prompt response cache (optional). When set, deterministic requests are
	// checked against the cache before forwarding to upstream. Successful
	// non-streaming responses are stored; streaming hits are synthesized as SSE.
	promptCache *llmpool.Cache

	// promptCacheFlights coalesces concurrent misses for the same cache key.
	promptCacheFlightMu sync.Mutex
	promptCacheFlights  map[string]*promptCacheFlight

	// Cache hit/miss counters (atomic).
	cacheHits   int64
	cacheMisses int64
	// cacheSingleflightShared counts waiters that reused an in-flight fill.
	cacheSingleflightShared int64

	// streamOptionsDisabled is set to 1 (atomically) if upstream rejects stream_options.
	// Once set, the proxy stops injecting stream_options into future requests.
	streamOptionsDisabled int32
}

// CacheDecisionEvent describes one prompt-cache decision for chat/responses traffic.
type CacheDecisionEvent struct {
	Protocol  string `json:"protocol"`
	Outcome   string `json:"outcome"`
	Reason    string `json:"reason,omitempty"`
	Streaming bool   `json:"streaming,omitempty"`
}

// SetUsageCallback registers a function that is called after each proxied
// request with the token counts reported by the upstream API. Thread-safe.
func (s *Server) SetUsageCallback(cb func(promptTokens, completionTokens, totalTokens int)) {
	s.mu.Lock()
	s.usageCallback = cb
	s.mu.Unlock()
}

// SetCacheHitUsageCallback registers a function that is called on cache hits
// with the token counts that were saved (what would have been consumed).
func (s *Server) SetCacheHitUsageCallback(cb func(promptTokens, completionTokens, totalTokens int)) {
	s.mu.Lock()
	s.cacheHitUsageCallback = cb
	s.mu.Unlock()
}

func (s *Server) reportCacheHitUsage(payload []byte) {
	s.mu.RLock()
	cb := s.cacheHitUsageCallback
	s.mu.RUnlock()
	if cb == nil {
		return
	}
	// Extract usage from cached response payload.
	var resp struct {
		Usage *openaiUsage `json:"usage"`
	}
	if json.Unmarshal(payload, &resp) == nil && resp.Usage != nil {
		cb(resp.Usage.PromptTokens, resp.Usage.CompletionTokens, resp.Usage.TotalTokens)
	}
}

func (s *Server) reportUsage(u *openaiUsage) {
	if u == nil {
		return
	}
	s.mu.RLock()
	cb := s.usageCallback
	s.mu.RUnlock()
	if cb != nil {
		cb(u.PromptTokens, u.CompletionTokens, u.TotalTokens)
	}
}

func (s *Server) extractAndReportUsage(body []byte) {
	// Try non-streaming JSON response first.
	var resp struct {
		Usage *openaiUsage `json:"usage"`
	}
	if json.Unmarshal(body, &resp) == nil && resp.Usage != nil {
		s.reportUsage(resp.Usage)
		return
	}
	// For streaming (SSE), scan for the last "data:" line containing usage.
	// OpenAI streams emit usage in the final chunk (when stream_options.include_usage=true).
	idx := bytes.LastIndex(body, []byte(`"prompt_tokens"`))
	if idx < 0 {
		return
	}
	// Find the enclosing "data: " line.
	start := bytes.LastIndex(body[:idx], []byte("data: "))
	if start >= 0 {
		line := body[start+6:] // skip "data: "
		if end := bytes.IndexByte(line, '\n'); end > 0 {
			line = line[:end]
		}
		var chunk struct {
			Usage *openaiUsage `json:"usage"`
		}
		if json.Unmarshal(line, &chunk) == nil {
			s.reportUsage(chunk.Usage)
			return
		}
	}
	// A truncated non-streaming JSON tail (for example an oversized response
	// forwarded without caching) has no "data: " line. Decode the usage object
	// directly from its last "usage" key; trailing content is harmless to a
	// streaming JSON decoder.
	usageKey := bytes.LastIndex(body[:idx], []byte(`"usage"`))
	if usageKey < 0 {
		return
	}
	rest := bytes.TrimSpace(body[usageKey+len(`"usage"`):])
	if len(rest) == 0 || rest[0] != ':' {
		return
	}
	var usage openaiUsage
	if json.NewDecoder(bytes.NewReader(bytes.TrimSpace(rest[1:]))).Decode(&usage) == nil {
		s.reportUsage(&usage)
	}
}

// tailBuffer is an io.Writer that retains only the last max bytes written.
type tailBuffer struct {
	max  int
	data []byte
}

// injectStreamOptionsIfSupported injects stream_options into a streaming request body
// so that upstream returns usage in the final SSE chunk. If upstream previously rejected
// stream_options (flag set), this is a no-op and returns the body unchanged.
func (s *Server) injectStreamOptionsIfSupported(body []byte) []byte {
	if atomic.LoadInt32(&s.streamOptionsDisabled) != 0 {
		return body
	}
	// Only inject for streaming requests that don't already have stream_options.
	if !bytes.Contains(body, []byte(`"stream":true`)) && !bytes.Contains(body, []byte(`"stream": true`)) {
		return body
	}
	if bytes.Contains(body, []byte(`"stream_options"`)) {
		return body
	}
	// Inject stream_options right after "stream":true
	// Use simple JSON manipulation to avoid full unmarshal/remarshal overhead.
	var payload map[string]interface{}
	if json.Unmarshal(body, &payload) != nil {
		return body
	}
	payload["stream_options"] = map[string]interface{}{"include_usage": true}
	out, err := json.Marshal(payload)
	if err != nil {
		return body
	}
	return out
}

// disableStreamOptions marks upstream as not supporting stream_options.
// All future requests will skip injection.
func (s *Server) disableStreamOptions() {
	atomic.StoreInt32(&s.streamOptionsDisabled, 1)
}

// isStreamOptionsRejection checks if an upstream error response indicates
// rejection of stream_options field.
func isStreamOptionsRejection(statusCode int, body []byte) bool {
	if statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity {
		return false
	}
	lower := bytes.ToLower(body)
	return bytes.Contains(lower, []byte("stream_options")) ||
		bytes.Contains(lower, []byte("stream_option"))
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.data = append(t.data, p...)
	if len(t.data) > t.max {
		t.data = t.data[len(t.data)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuffer) Bytes() []byte { return t.data }

// NewServer creates a new codegen proxy server.
func NewServer(addr string) *Server {
	client := &http.Client{
		Timeout: 10 * time.Minute,
		Transport: &http.Transport{
			MaxIdleConns:       10,
			IdleConnTimeout:    90 * time.Second,
			DisableCompression: true, // SSE must not be compressed
		},
	}
	return &Server{
		addr:     addr,
		client:   client,
		upstream: NewOpenAISDKUpstreamClient(client),
	}
}

// SetOpenAIUpstreamClient replaces the upstream OpenAI-compatible client.
// Passing nil restores the default openai-go backed implementation.
func (s *Server) SetOpenAIUpstreamClient(client OpenAIUpstreamClient) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if client == nil {
		client = NewOpenAISDKUpstreamClient(s.client)
	}
	s.upstream = client
}

// SetUpstream configures the upstream CodeGen endpoint and API key.
func (s *Server) SetUpstream(baseURL, apiKey string) {
	s.SetUpstreamWithClientName(baseURL, apiKey, corelib.CodeGenClientName)
}

// SetUpstreamWithClientName configures the upstream CodeGen endpoint, API key,
// and CodeGen client identity used for both User-Agent and
// X-Codegen-Client-Name on upstream requests.
func (s *Server) SetUpstreamWithClientName(baseURL, apiKey, clientName string) {
	normalizedClient := corelib.NormalizeCodeGenClientName(clientName)
	s.mu.Lock()
	s.upstreamURL = strings.TrimRight(baseURL, "/")
	s.apiKey = apiKey
	s.clientName = normalizedClient
	s.modelAliasByID = nil
	s.mu.Unlock()
	log.Printf("[codegenproxy] upstream configured base=%q client=%q key_present=%v", strings.TrimRight(baseURL, "/"), normalizedClient, strings.TrimSpace(apiKey) != "")
}

// SetClientAPIKey configures the optional API key that local OpenAI and
// Anthropic clients must send to the proxy. When this key is set, incoming
// credentials are validated locally and are not forwarded to CodeGen; the
// SSO access token configured by SetUpstream is used for upstream requests.
func (s *Server) SetClientAPIKey(apiKey string) {
	s.mu.Lock()
	s.clientKey = strings.TrimSpace(apiKey)
	s.mu.Unlock()
}

// SetPromptCache configures a prompt response cache. When set, deterministic
// requests are checked against the cache before forwarding to upstream.
// Successful non-streaming responses are stored; concurrent misses for the
// same key are singleflight-coalesced; streaming clients may hit via SSE synthesis.
func (s *Server) SetPromptCache(cache *llmpool.Cache) {
	s.mu.Lock()
	s.promptCache = cache
	s.mu.Unlock()
}

// SetCacheHitCallback registers a function called on each cache lookup result.
// The boolean argument is true for hits, false for misses. Thread-safe.
func (s *Server) SetCacheHitCallback(cb func(hit bool)) {
	s.mu.Lock()
	s.cacheHitCallback = cb
	s.mu.Unlock()
}

// SetCacheDecisionCallback registers a function that receives detailed cache decisions.
func (s *Server) SetCacheDecisionCallback(cb func(CacheDecisionEvent)) {
	s.mu.Lock()
	s.cacheDecisionCallback = cb
	s.mu.Unlock()
}

func (s *Server) notifyCacheEvent(hit bool) {
	s.mu.RLock()
	cb := s.cacheHitCallback
	s.mu.RUnlock()
	if cb != nil {
		cb(hit)
	}
}

func (s *Server) notifyCacheDecision(evt CacheDecisionEvent) {
	s.mu.RLock()
	cb := s.cacheDecisionCallback
	s.mu.RUnlock()
	if cb != nil {
		cb(evt)
	}
}

func logCodegenPromptCacheEvent(protocol, event string, hit bool, provider, model, requestedModel, requestID, key, reason string, streaming bool, size int) {
	corelib.LogLLMPromptCacheEvent(corelib.LLMPromptCacheLogEvent{
		Component:      "codegenproxy",
		Event:          event,
		Hit:            hit,
		Protocol:       protocol,
		Provider:       provider,
		Model:          model,
		RequestedModel: requestedModel,
		RequestID:      requestID,
		Key:            key,
		Reason:         reason,
		Streaming:      streaming,
		Bytes:          size,
	})
}

// CacheHitMiss returns the cumulative cache hit and miss counts.
func (s *Server) CacheHitMiss() (hits, misses int64) {
	return atomic.LoadInt64(&s.cacheHits), atomic.LoadInt64(&s.cacheMisses)
}

// CacheSingleflightShared returns how many waiters reused an in-flight cache fill.
func (s *Server) CacheSingleflightShared() int64 {
	return atomic.LoadInt64(&s.cacheSingleflightShared)
}

// PromptCache returns the configured cache (may be nil).
func (s *Server) PromptCache() *llmpool.Cache {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.promptCache
}

func (s *Server) getConfig() (string, string, string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.upstreamURL, s.apiKey, s.clientName, s.clientKey
}

func (s *Server) getUpstreamClient() OpenAIUpstreamClient {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.upstream != nil {
		return s.upstream
	}
	return NewOpenAISDKUpstreamClient(s.client)
}

// SetLocalModelAlias records the client model name that should be replaced
// with target before a request is forwarded. An empty alias means auto.
// An empty target leaves the requested name unchanged.
func (s *Server) SetLocalModelAlias(alias, target string) {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		alias = "auto"
	}
	s.mu.Lock()
	s.localModelAlias = alias
	s.localModelTarget = strings.TrimSpace(target)
	s.mu.Unlock()
}

// SetLocalModelTarget points the current alias at a different upstream model.
// The alias string stays put so a client that still requests the previous
// name keeps matching after the selected model changes.
func (s *Server) SetLocalModelTarget(target string) {
	s.mu.Lock()
	s.localModelTarget = strings.TrimSpace(target)
	s.mu.Unlock()
}

func (s *Server) localModelAliasName() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.localModelAlias
}

// localModelAliasTarget reports the upstream model when model is the
// configured alias. The second result is false when the name should pass
// through, including when no target is selected.
func (s *Server) localModelAliasTarget(model string) (string, bool) {
	model = strings.TrimSpace(model)
	s.mu.RLock()
	alias := s.localModelAlias
	target := s.localModelTarget
	s.mu.RUnlock()
	if alias == "" || target == "" || !strings.EqualFold(model, alias) || strings.EqualFold(model, target) {
		return model, false
	}
	return target, true
}

func (s *Server) getModelAlias(model string) string {
	key := strings.ToLower(strings.TrimSpace(model))
	if key == "" {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.modelAliasByID == nil {
		return ""
	}
	return s.modelAliasByID[key]
}

func (s *Server) setModelAliases(aliases map[string]string) {
	if len(aliases) == 0 {
		return
	}
	s.mu.Lock()
	s.modelAliasByID = aliases
	s.mu.Unlock()
}

// resolveAPIKey determines the API key to use for the upstream request.
// Priority: incoming request header > server-configured key.
// Claude Code sets ANTHROPIC_AUTH_TOKEN which the SDK sends as
// x-api-key and/or Authorization: Bearer in the request headers.
func resolveAPIKey(r *http.Request, fallback string) string {
	if k := r.Header.Get("x-api-key"); k != "" {
		return k
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer ")
	}
	return fallback
}

func requestAPIKey(r *http.Request) string {
	if k := r.Header.Get("x-api-key"); k != "" {
		return k
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer ")
	}
	return ""
}

func (s *Server) authorizeClient(r *http.Request, configuredClientKey string) bool {
	if strings.TrimSpace(configuredClientKey) == "" {
		return true
	}
	return requestAPIKey(r) == configuredClientKey
}

// Start starts the HTTP server. It blocks until the server is stopped.
func (s *Server) Start(ctx context.Context) error {
	listener, err := net.Listen("tcp", s.addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", s.addr, err)
	}
	return s.Serve(ctx, listener)
}

// Serve starts the HTTP server on a listener created by the caller. This lets
// desktop wrappers bind synchronously, report failures immediately, and then
// hand the already-bound socket to the proxy.
func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	shutdownDone := make(chan struct{})
	defer close(shutdownDone)
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", s.handleOpenAIChatCompletions)
	mux.HandleFunc("/v1/responses", s.handleOpenAIResponses)
	mux.HandleFunc("/v1/models", s.handleOpenAIModels)
	mux.HandleFunc("/v1/models/", s.handleOpenAIModel)
	mux.HandleFunc("/models", s.handleOpenAIModels)
	mux.HandleFunc("/anthropic/v1/messages", s.handleMessages)
	mux.HandleFunc("/anthropic/v1/messages/count_tokens", s.handleAnthropicCountTokens)
	mux.HandleFunc("/anthropic/v1/models", s.handleModels)
	mux.HandleFunc("/anthropic/v1/models/", s.handleAnthropicModel)
	mux.HandleFunc("/health", s.handleHealth)

	server := &http.Server{Handler: codeGenProxyAccessLog(mux)}
	s.mu.Lock()
	s.listener = listener
	s.srv = server
	s.mu.Unlock()
	log.Printf("[codegenproxy] listening on %s (Anthropic→OpenAI adapter)", listener.Addr())

	go func() {
		select {
		case <-ctx.Done():
			_ = server.Shutdown(context.Background())
		case <-shutdownDone:
		}
	}()

	if err := server.Serve(listener); err != http.ErrServerClosed {
		return err
	}
	return nil
}

type codeGenProxyStatusWriter struct {
	http.ResponseWriter
	status int
}

func (w *codeGenProxyStatusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *codeGenProxyStatusWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(data)
}

func (w *codeGenProxyStatusWriter) Flush() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// codeGenProxyAccessLog logs every inbound request before and after routing.
// It is intentionally metadata-only: URL path, method, status, duration, and
// request size are sufficient to show whether a client reaches this proxy,
// without persisting prompts, headers, tools, or credentials.
func codeGenProxyAccessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		log.Printf("[codegenproxy] inbound request method=%s path=%q remote=%q content_length=%d",
			r.Method, r.URL.Path, r.RemoteAddr, r.ContentLength)
		wrapped := &codeGenProxyStatusWriter{ResponseWriter: w}
		next.ServeHTTP(wrapped, r)
		status := wrapped.status
		if status == 0 {
			status = http.StatusOK
		}
		log.Printf("[codegenproxy] inbound response method=%s path=%q status=%d duration_ms=%d",
			r.Method, r.URL.Path, status, time.Since(started).Milliseconds())
	})
}

// Stop gracefully shuts down the server.
func (s *Server) Stop() {
	s.mu.RLock()
	server := s.srv
	s.mu.RUnlock()
	if server != nil {
		// Use a short timeout to avoid blocking on long-lived SSE connections.
		// Active streams will be forcefully closed after the deadline.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}
}

// Addr returns the listener address. Only valid after Start has bound.
func (s *Server) Addr() net.Addr {
	s.mu.RLock()
	listener := s.listener
	s.mu.RUnlock()
	if listener != nil {
		return listener.Addr()
	}
	return nil
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	upURL, _, _, _ := s.getConfig()
	status := "ok"
	if upURL == "" {
		status = "not_configured"
	}
	json.NewEncoder(w).Encode(map[string]string{"status": status})
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	s.handleModelsForProtocol(w, r, "anthropic")
}

func (s *Server) handleAnthropicModel(w http.ResponseWriter, r *http.Request) {
	s.handleModelForProtocol(w, r, "anthropic", strings.TrimPrefix(r.URL.Path, "/anthropic/v1/models/"))
}

func (s *Server) handleOpenAIModels(w http.ResponseWriter, r *http.Request) {
	s.handleModelsForProtocol(w, r, "openai")
}

func (s *Server) handleOpenAIModel(w http.ResponseWriter, r *http.Request) {
	s.handleModelForProtocol(w, r, "openai", strings.TrimPrefix(r.URL.Path, "/v1/models/"))
}

func (s *Server) handleAnthropicCountTokens(w http.ResponseWriter, r *http.Request) {
	reqID := newLogRequestID()
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	_, _, _, clientKey := s.getConfig()
	if !s.authorizeClient(r, clientKey) {
		log.Printf("[codegenproxy] anthropic count_tokens request id=%s rejected: invalid proxy api key", reqID)
		writeError(w, http.StatusUnauthorized, "invalid proxy api key")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 10*1024*1024))
	if err != nil {
		log.Printf("[codegenproxy] anthropic count_tokens read body error id=%s err=%v", reqID, err)
		writeError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		log.Printf("[codegenproxy] anthropic count_tokens parse error id=%s err=%v body=%s", reqID, err, truncateForLog(body, 4096))
		writeError(w, http.StatusBadRequest, "parse body: "+err.Error())
		return
	}
	inputTokens := estimateAnthropicCountTokens(payload)
	log.Printf("[codegenproxy] anthropic count_tokens response id=%s model=%q input_tokens=%d messages=%d tools=%d",
		reqID, logScalar(payload["model"]), inputTokens, logArrayLen(payload["messages"]), logArrayLen(payload["tools"]))
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]int{"input_tokens": inputTokens})
}

func (s *Server) handleModelsForProtocol(w http.ResponseWriter, r *http.Request, protocol string) {
	reqID := newLogRequestID()
	upURL, fallbackKey, clientName, clientKey := s.getConfig()
	if upURL == "" {
		log.Printf("[codegenproxy] models request id=%s protocol=%s rejected: upstream not configured", reqID, protocol)
		writeError(w, http.StatusServiceUnavailable, "upstream not configured")
		return
	}
	if !s.authorizeClient(r, clientKey) {
		log.Printf("[codegenproxy] models request id=%s protocol=%s rejected: invalid proxy api key", reqID, protocol)
		writeError(w, http.StatusUnauthorized, "invalid proxy api key")
		return
	}
	apiKey := fallbackKey
	if clientKey == "" {
		apiKey = resolveAPIKey(r, fallbackKey)
	}
	upEndpoint := codeGenProxyModelsEndpoint(upURL, clientName, protocol)
	normalizedClient := corelib.NormalizeCodeGenClientName(clientName)
	log.Printf("[codegenproxy] models upstream request id=%s protocol=%s endpoint=%q client=%q user_agent=%q codegen_client=%q accept=%q",
		reqID, protocol, upEndpoint, clientName, normalizedClient, normalizedClient, r.Header.Get("Accept"))
	resp, err := s.getUpstreamClient().DoModels(r.Context(), upEndpoint, apiKey, clientName)
	if err != nil {
		log.Printf("[codegenproxy] models upstream failed id=%s protocol=%s endpoint=%q err=%v", reqID, protocol, upEndpoint, err)
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		log.Printf("[codegenproxy] models upstream read failed id=%s protocol=%s endpoint=%q status=%d err=%v", reqID, protocol, upEndpoint, resp.StatusCode, err)
		writeError(w, http.StatusBadGateway, "read upstream models: "+err.Error())
		return
	}
	log.Printf("[codegenproxy] models upstream response id=%s protocol=%s status=%d raw_models=%s",
		reqID, protocol, resp.StatusCode, strings.Join(extractModelIDsFromModelsBody(body), ","))
	s.setModelAliases(buildModelAliasMapFromModelsBody(body))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Printf("[codegenproxy] models upstream error id=%s protocol=%s status=%d body=%s",
			reqID, protocol, resp.StatusCode, truncateForLog(body, 4096))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
		return
	}
	normalized, err := normalizeModelsResponse(body, protocol)
	if err != nil {
		log.Printf("[codegenproxy] models normalize failed id=%s protocol=%s err=%v body=%s", reqID, protocol, err, truncateForLog(body, 4096))
		writeError(w, http.StatusBadGateway, "parse upstream models: "+err.Error())
		return
	}
	normalized = s.includeLocalModelAlias(normalized, protocol)
	log.Printf("[codegenproxy] models proxy response id=%s protocol=%s normalized_models=%s",
		reqID, protocol, strings.Join(extractModelIDsFromModelsBody(normalized), ","))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(normalized)
}

func (s *Server) handleModelForProtocol(w http.ResponseWriter, r *http.Request, protocol, modelID string) {
	reqID := newLogRequestID()
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	modelID, err := url.PathUnescape(strings.TrimSpace(modelID))
	if err != nil || modelID == "" {
		writeError(w, http.StatusBadRequest, "model id required")
		return
	}
	_, _, _, clientKey := s.getConfig()
	if !s.authorizeClient(r, clientKey) {
		log.Printf("[codegenproxy] model request id=%s protocol=%s model=%q rejected: invalid proxy api key", reqID, protocol, modelID)
		writeError(w, http.StatusUnauthorized, "invalid proxy api key")
		return
	}
	// Answer the alias before the upstream catalog. A provider model named
	// Auto must not replace the client-facing alias auto.
	if sameModelID(modelID, s.localModelAliasName()) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(localModelAliasObject(s.localModelAliasName(), protocol))
		return
	}
	upURL, fallbackKey, clientName, clientKey := s.getConfig()
	if upURL == "" {
		log.Printf("[codegenproxy] model request id=%s protocol=%s model=%q rejected: upstream not configured", reqID, protocol, modelID)
		writeError(w, http.StatusServiceUnavailable, "upstream not configured")
		return
	}
	apiKey := fallbackKey
	if clientKey == "" {
		apiKey = resolveAPIKey(r, fallbackKey)
	}
	upEndpoint := codeGenProxyModelsEndpoint(upURL, clientName, protocol)
	resp, err := s.getUpstreamClient().DoModels(r.Context(), upEndpoint, apiKey, clientName)
	if err != nil {
		log.Printf("[codegenproxy] model upstream failed id=%s protocol=%s model=%q endpoint=%q err=%v", reqID, protocol, modelID, upEndpoint, err)
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		log.Printf("[codegenproxy] model upstream read failed id=%s protocol=%s model=%q endpoint=%q status=%d err=%v", reqID, protocol, modelID, upEndpoint, resp.StatusCode, err)
		writeError(w, http.StatusBadGateway, "read upstream models: "+err.Error())
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
		return
	}
	normalized, err := normalizeSingleModelResponse(body, protocol, modelID)
	if err != nil {
		log.Printf("[codegenproxy] model normalize failed id=%s protocol=%s model=%q err=%v body=%s", reqID, protocol, modelID, err, truncateForLog(body, 4096))
		writeError(w, http.StatusBadGateway, "parse upstream models: "+err.Error())
		return
	}
	if len(normalized) == 0 {
		log.Printf("[codegenproxy] model not found id=%s protocol=%s model=%q upstream_models=%s", reqID, protocol, modelID, strings.Join(extractModelIDsFromModelsBody(body), ","))
		writeError(w, http.StatusNotFound, "model not found")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(normalized)
}

// handleOpenAIChatCompletions forwards OpenAI-compatible chat completion
// requests. The configured alias is rewritten to the selected upstream model.
// Any other model name is forwarded as sent.
func (s *Server) handleOpenAIChatCompletions(w http.ResponseWriter, r *http.Request) {
	reqID := newLogRequestID()
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	upURL, fallbackKey, clientName, clientKey := s.getConfig()
	if upURL == "" {
		log.Printf("[codegenproxy] openai chat request id=%s rejected: upstream not configured", reqID)
		writeError(w, http.StatusServiceUnavailable, "upstream not configured")
		return
	}
	if !s.authorizeClient(r, clientKey) {
		log.Printf("[codegenproxy] openai chat request id=%s rejected: invalid proxy api key", reqID)
		writeError(w, http.StatusUnauthorized, "invalid proxy api key")
		return
	}
	apiKey := fallbackKey
	if clientKey == "" {
		apiKey = resolveAPIKey(r, fallbackKey)
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 10*1024*1024))
	if err != nil {
		log.Printf("[codegenproxy] openai chat read body error id=%s err=%v", reqID, err)
		writeError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	originalModel := extractJSONFieldString(body, "model")
	clientModel := strings.TrimSpace(originalModel)
	aliasRewritten := false
	if target, ok := s.localModelAliasTarget(originalModel); ok {
		aliasRewritten = true
		body = setOpenAIModelInBody(body, target)
	} else {
		clientModel = ""
		body = normalizeOpenAIModelInBody(body)
	}
	normalizedModel := extractJSONFieldString(body, "model")
	if resolvedModel := s.resolveCodeGenModelAlias(r.Context(), upURL, apiKey, clientName, normalizedModel); resolvedModel != "" && resolvedModel != normalizedModel {
		body = setOpenAIModelInBody(body, resolvedModel)
		normalizedModel = resolvedModel
	}
	// Record the original request contract before compatibility cleanup.  The
	// cleanup can normalize invalid tool-message links, but that must not make a
	// completed tool turn indistinguishable from a new tool-enabled turn when a
	// later recovery retry is considered.
	body = StripCodexClientMarkers(upURL, body)
	retrySemantics := codeGenProxyRetrySemanticsForBody(body)
	body, compatibilityNotes := applyCodeGenOpenAICompatibility(body)
	// Inject stream_options for usage reporting (if upstream supports it).
	body = s.injectStreamOptionsIfSupported(body)

	// --- Prompt cache: check before forwarding upstream ---
	// Parse the body once: the JSON "stream" boolean drives the response path
	// (a substring probe would misread prompts that quote "stream":true), and
	// the same map feeds cache lookup. Cache keys ignore stream, so
	// non-streaming stores can serve streaming hits via SSE synthesis.
	var parsedRequest map[string]any
	parseRequestErr := json.Unmarshal(body, &parsedRequest)
	isStreaming := false
	if parseRequestErr == nil {
		isStreaming, _ = parsedRequest["stream"].(bool)
	}
	var cacheKey string
	var (
		cacheFlight       *promptCacheFlight
		cacheFlightLeader bool
		cacheFlightOK     bool
		cacheFlightBody   []byte
	)
	s.mu.RLock()
	promptCache := s.promptCache
	s.mu.RUnlock()
	if promptCache != nil {
		cacheReason := ""
		if parseRequestErr == nil {
			cacheKey, cacheReason = resolvePromptCacheKeyFromParsed(parsedRequest, normalizedModel, originalModel)
		}
		if cacheKey != "" {
			if entry, err := promptCache.Get(r.Context(), cacheKey); err == nil && entry != nil && len(entry.Payload) > 0 {
				if valid, reason := validatePromptCacheChatPayload(entry.Payload, http.StatusOK); valid {
					if writePromptCacheHitPayload(w, withClientModel(entry.Payload, aliasRewritten, clientModel), isStreaming) {
						atomic.AddInt64(&s.cacheHits, 1)
						s.notifyCacheEvent(true)
						s.notifyCacheDecision(CacheDecisionEvent{Protocol: "chat", Outcome: "hit", Streaming: isStreaming})
						s.reportCacheHitUsage(entry.Payload)
						logCodegenPromptCacheEvent("openai_chat", "hit", true, clientName, normalizedModel, originalModel, reqID, cacheKey, "", isStreaming, len(entry.Payload))
						// NOTE: do NOT call extractAndReportUsage on cache hit —
						// tokens were already counted on the original request.
						return
					}
					// Bad streaming synthesis: drop entry and continue as miss.
					log.Printf("[codegenproxy] openai chat cache hit stream synth failed id=%s key=%.16s",
						reqID, cacheKey)
				} else {
					log.Printf("[codegenproxy] openai chat cache hit invalid id=%s key=%.16s reason=%s",
						reqID, cacheKey, reason)
				}
				_ = promptCache.Delete(r.Context(), cacheKey)
			}
			// Coalesce concurrent misses. Only non-streaming requests lead a
			// fill (they can store a payload). Streaming clients may join an
			// existing in-flight non-streaming fill.
			if !isStreaming {
				cacheFlight, cacheFlightLeader = s.joinPromptCacheFlight(cacheKey)
				if !cacheFlightLeader {
					if shared, ok := waitPromptCacheFlight(r, cacheFlight, promptCacheSingleflightWait); ok {
						if writePromptCacheHitPayload(w, withClientModel(shared, aliasRewritten, clientModel), false) {
							atomic.AddInt64(&s.cacheHits, 1)
							atomic.AddInt64(&s.cacheSingleflightShared, 1)
							s.notifyCacheEvent(true)
							s.notifyCacheDecision(CacheDecisionEvent{Protocol: "chat", Outcome: "shared_hit"})
							s.reportCacheHitUsage(shared)
							logCodegenPromptCacheEvent("openai_chat", "shared_hit", true, clientName, normalizedModel, originalModel, reqID, cacheKey, "", false, len(shared))
							return
						}
					}
					if err := r.Context().Err(); err != nil {
						writeError(w, http.StatusRequestTimeout, "cache singleflight wait: "+err.Error())
						return
					}
				} else {
					defer func() {
						s.finishPromptCacheFlight(cacheKey, cacheFlight, cacheFlightBody, cacheFlightOK)
					}()
				}
			} else {
				s.promptCacheFlightMu.Lock()
				existing := s.promptCacheFlights[cacheKey]
				s.promptCacheFlightMu.Unlock()
				if existing != nil {
					if shared, ok := waitPromptCacheFlight(r, existing, promptCacheSingleflightWait); ok {
						if writePromptCacheHitPayload(w, withClientModel(shared, aliasRewritten, clientModel), true) {
							atomic.AddInt64(&s.cacheHits, 1)
							atomic.AddInt64(&s.cacheSingleflightShared, 1)
							s.notifyCacheEvent(true)
							s.notifyCacheDecision(CacheDecisionEvent{Protocol: "chat", Outcome: "shared_hit", Streaming: true})
							s.reportCacheHitUsage(shared)
							logCodegenPromptCacheEvent("openai_chat", "shared_hit", true, clientName, normalizedModel, originalModel, reqID, cacheKey, "", true, len(shared))
							return
						}
					}
				}
			}
			atomic.AddInt64(&s.cacheMisses, 1)
			s.notifyCacheEvent(false)
			s.notifyCacheDecision(CacheDecisionEvent{Protocol: "chat", Outcome: "miss", Streaming: isStreaming})
			logCodegenPromptCacheEvent("openai_chat", "miss", false, clientName, normalizedModel, originalModel, reqID, cacheKey, "", isStreaming, 0)
		} else {
			reason := cacheReason
			if parseRequestErr != nil {
				reason = "invalid_json"
			}
			s.notifyCacheDecision(CacheDecisionEvent{Protocol: "chat", Outcome: "skip_lookup", Reason: reason, Streaming: isStreaming})
			logCodegenPromptCacheEvent("openai_chat", "skip", false, clientName, normalizedModel, originalModel, reqID, "", reason, isStreaming, 0)
		}
	}

	requestSummary := summarizeOpenAIRequest(body)
	upEndpoint := codeGenProxyChatCompletionsEndpoint(upURL, clientName)
	normalizedClient := corelib.NormalizeCodeGenClientName(clientName)
	log.Printf("[codegenproxy] openai chat upstream request id=%s endpoint=%q client=%q user_agent=%q codegen_client=%q accept=%q original_model=%q normalized_model=%q summary=%s compatibility=%s",
		reqID, upEndpoint, clientName, normalizedClient, normalizedClient, r.Header.Get("Accept"), originalModel, normalizedModel, requestSummary, strings.Join(compatibilityNotes, ","))

	upResp, err := s.getUpstreamClient().DoChatCompletions(r.Context(), upEndpoint, apiKey, clientName, body, r.Header.Get("Accept"), logBoolFromBody(body, "stream"))
	if err != nil {
		log.Printf("[codegenproxy] openai chat upstream failed id=%s endpoint=%q model=%q err=%v", reqID, upEndpoint, normalizedModel, err)
		writeError(w, http.StatusBadGateway, "upstream: "+err.Error())
		return
	}
	defer upResp.Body.Close()

	retried := false // set to true if a retry modified the request body — invalidates cacheKey
	if upResp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(upResp.Body, 256*1024))
		if retryBody, ok := prepareQwenFlashChatOnlyRetryBody(normalizedModel, body, upResp.StatusCode, retrySemantics); ok {
			log.Printf("[codegenproxy] openai chat retry without tools id=%s model=%q original_status=%d original_response=%s retry_summary=%s",
				reqID, normalizedModel, upResp.StatusCode, truncateForLog(respBody, 2048), summarizeOpenAIRequest(retryBody))
			retryResp, retryErr := s.getUpstreamClient().DoChatCompletions(r.Context(), upEndpoint, apiKey, clientName, retryBody, r.Header.Get("Accept"), logBoolFromBody(retryBody, "stream"))
			if retryErr != nil {
				log.Printf("[codegenproxy] openai chat retry without tools failed id=%s model=%q err=%v", reqID, normalizedModel, retryErr)
			} else {
				upResp = retryResp
				defer upResp.Body.Close()
				body = retryBody
				retried = true
				if upResp.StatusCode == http.StatusOK {
					log.Printf("[codegenproxy] openai chat retry without tools succeeded id=%s model=%q status=%d content_type=%q",
						reqID, normalizedModel, upResp.StatusCode, upResp.Header.Get("Content-Type"))
					respBody = nil
				} else {
					respBody, _ = io.ReadAll(io.LimitReader(upResp.Body, 256*1024))
					log.Printf("[codegenproxy] openai chat retry without tools error id=%s model=%q status=%d content_type=%q response=%s",
						reqID, normalizedModel, upResp.StatusCode, upResp.Header.Get("Content-Type"), truncateForLog(respBody, 2048))
				}
			}
		}
		if compactBody, ok := prepareCodeGenCompactChatRetryBody(upURL, normalizedModel, body, upResp.StatusCode, retrySemantics); ok {
			log.Printf("[codegenproxy] openai chat compact retry id=%s model=%q original_status=%d original_response=%s retry_summary=%s",
				reqID, normalizedModel, upResp.StatusCode, truncateForLog(respBody, 2048), summarizeOpenAIRequest(compactBody))
			compactResp, compactErr := s.getUpstreamClient().DoChatCompletions(r.Context(), upEndpoint, apiKey, clientName, compactBody, r.Header.Get("Accept"), logBoolFromBody(compactBody, "stream"))
			if compactErr != nil {
				log.Printf("[codegenproxy] openai chat compact retry failed id=%s model=%q err=%v", reqID, normalizedModel, compactErr)
			} else {
				upResp = compactResp
				defer upResp.Body.Close()
				body = compactBody
				retried = true
				if upResp.StatusCode == http.StatusOK {
					log.Printf("[codegenproxy] openai chat compact retry succeeded id=%s model=%q status=%d content_type=%q",
						reqID, normalizedModel, upResp.StatusCode, upResp.Header.Get("Content-Type"))
					respBody = nil
				} else {
					respBody, _ = io.ReadAll(io.LimitReader(upResp.Body, 256*1024))
					log.Printf("[codegenproxy] openai chat compact retry error id=%s model=%q status=%d content_type=%q response=%s",
						reqID, normalizedModel, upResp.StatusCode, upResp.Header.Get("Content-Type"), truncateForLog(respBody, 2048))
				}
			}
		}
		if upResp.StatusCode != http.StatusOK {
			// Detect upstream rejection of stream_options — disable for future requests.
			if respBody != nil && isStreamOptionsRejection(upResp.StatusCode, respBody) {
				s.disableStreamOptions()
				log.Printf("[codegenproxy] openai chat stream_options rejected id=%s model=%q — disabling for future requests", reqID, normalizedModel)
			}
			log.Printf("[codegenproxy] openai chat upstream error id=%s endpoint=%q status=%d model=%q content_type=%q request=%s response=%s",
				reqID, upEndpoint, upResp.StatusCode, normalizedModel, upResp.Header.Get("Content-Type"), truncateForLog(body, 4096), truncateForLog(respBody, 4096))
			upResp.Body = io.NopCloser(bytes.NewReader(respBody))
		}
	} else {
		log.Printf("[codegenproxy] openai chat upstream response id=%s status=%d model=%q content_type=%q",
			reqID, upResp.StatusCode, normalizedModel, upResp.Header.Get("Content-Type"))
	}

	if ct := upResp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	if cacheKey != "" {
		w.Header().Set("X-Cache", "MISS")
	}
	w.WriteHeader(upResp.StatusCode)
	// Capture the tail of the response body to extract usage for token counting.
	// For streaming (SSE), usage is in the last few hundred bytes; for non-streaming,
	// the full JSON is typically <10KB. We cap at 4KB to avoid buffering large streams.
	// For cache-eligible non-streaming requests, capture the full body to store in cache.
	// Streaming responses are not stored here; stream hits reuse non-streaming payloads via SSE synthesis.
	// Tool-call payloads are stored for exact-match retries (see storePromptCacheChatPayload).
	if !isStreaming && cacheKey != "" && !retried && promptCache != nil && upResp.StatusCode == http.StatusOK {
		maxCacheableResponseBytes := corelib.DefaultLLMPromptCacheMaxResponseBytes
		prefix, _ := io.ReadAll(io.LimitReader(upResp.Body, int64(maxCacheableResponseBytes)+1))
		if len(prefix) > maxCacheableResponseBytes {
			// A response too large to cache must still reach the client intact.
			// Forward the prefix and pass the remainder through without buffering.
			if aliasRewritten {
				rest, _ := io.ReadAll(io.LimitReader(upResp.Body, 10*1024*1024))
				full := append(append([]byte(nil), prefix...), rest...)
				full = withClientModel(full, true, clientModel)
				_, _ = w.Write(full)
				s.extractAndReportUsage(full)
			} else {
				_, _ = w.Write(prefix)
				tail := &tailBuffer{max: 4096}
				_, _ = io.Copy(w, io.TeeReader(upResp.Body, tail))
				s.extractAndReportUsage(tail.Bytes())
			}
			s.notifyCacheDecision(CacheDecisionEvent{Protocol: "chat", Outcome: "skip_store", Reason: "too_large"})
			log.Printf("[codegenproxy] openai chat cache store skipped id=%s key=%.16s reason=too_large",
				reqID, cacheKey)
		} else {
			respBody := withClientModel(prefix, aliasRewritten, clientModel)
			_, _ = w.Write(respBody)
			s.extractAndReportUsage(respBody)
			if stored, reason := s.storePromptCacheChatPayload(r.Context(), promptCache, cacheKey, normalizedModel, respBody, upResp.StatusCode); stored {
				if cacheFlightLeader {
					cacheFlightBody = respBody
					cacheFlightOK = true
				}
				s.notifyCacheDecision(CacheDecisionEvent{Protocol: "chat", Outcome: "store"})
				logCodegenPromptCacheEvent("openai_chat", "stored", false, clientName, normalizedModel, originalModel, reqID, cacheKey, "", isStreaming, len(respBody))
			} else {
				s.notifyCacheDecision(CacheDecisionEvent{Protocol: "chat", Outcome: "skip_store", Reason: reason})
				log.Printf("[codegenproxy] openai chat cache store skipped id=%s key=%.16s reason=%s",
					reqID, cacheKey, reason)
			}
		}
	} else if !isStreaming && aliasRewritten && upResp.StatusCode == http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(upResp.Body, 10*1024*1024))
		respBody = withClientModel(respBody, true, clientModel)
		_, _ = w.Write(respBody)
		s.extractAndReportUsage(respBody)
	} else if isStreaming && aliasRewritten && upResp.StatusCode == http.StatusOK {
		tail := &tailBuffer{max: 4096}
		src := bufio.NewReaderSize(io.TeeReader(upResp.Body, tail), 64*1024)
		if err := writeAliasedChatStream(w, src, clientModel); err != nil {
			log.Printf("[codegenproxy] openai chat stream model rewrite failed id=%s err=%v", reqID, err)
		}
		s.extractAndReportUsage(tail.Bytes())
	} else {
		tail := &tailBuffer{max: 4096}
		_, _ = io.Copy(w, io.TeeReader(upResp.Body, tail))
		if upResp.StatusCode == http.StatusOK {
			s.extractAndReportUsage(tail.Bytes())
		}
	}
}

// handleOpenAIResponses accepts the OpenAI Responses API shape used by newer
// OpenAI/Codex clients and bridges calls to CodeGen chat completions.
// Prompt cache shares chat.completion payloads with /v1/chat/completions.
func (s *Server) handleOpenAIResponses(w http.ResponseWriter, r *http.Request) {
	reqID := newLogRequestID()
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	upURL, fallbackKey, clientName, clientKey := s.getConfig()
	if upURL == "" {
		log.Printf("[codegenproxy] openai responses request id=%s rejected: upstream not configured", reqID)
		writeError(w, http.StatusServiceUnavailable, "upstream not configured")
		return
	}
	if !s.authorizeClient(r, clientKey) {
		log.Printf("[codegenproxy] openai responses request id=%s rejected: invalid proxy api key", reqID)
		writeError(w, http.StatusUnauthorized, "invalid proxy api key")
		return
	}
	apiKey := fallbackKey
	if clientKey == "" {
		apiKey = resolveAPIKey(r, fallbackKey)
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 10*1024*1024))
	if err != nil {
		log.Printf("[codegenproxy] openai responses read body error id=%s err=%v", reqID, err)
		writeError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	chatBody, originalModel, err := convertOpenAIResponsesRequestToChat(body)
	if err != nil {
		log.Printf("[codegenproxy] openai responses convert request failed id=%s err=%v body=%s", reqID, err, truncateForLog(body, 4096))
		writeError(w, http.StatusBadRequest, "convert responses request: "+err.Error())
		return
	}
	aliasRewritten := false
	if target, ok := s.localModelAliasTarget(originalModel); ok {
		aliasRewritten = true
		chatBody = setOpenAIModelInBody(chatBody, target)
	} else {
		chatBody = normalizeOpenAIModelInBody(chatBody)
	}
	normalizedModel := extractJSONFieldString(chatBody, "model")
	if resolvedModel := s.resolveCodeGenModelAlias(r.Context(), upURL, apiKey, clientName, normalizedModel); resolvedModel != "" && resolvedModel != normalizedModel {
		chatBody = setOpenAIModelInBody(chatBody, resolvedModel)
		normalizedModel = resolvedModel
	}
	// Echo the alias on cache hits as well as live replies. The cached chat
	// payload still carries the upstream model name.
	clientModel := normalizedModel
	if aliasRewritten {
		clientModel = strings.TrimSpace(originalModel)
	}
	// Keep the semantic state from the converted Responses request. The
	// compatibility sanitizer can remove orphaned tool-result messages, which is
	// transport cleanup rather than evidence that this was an active tool turn.
	chatBody = StripCodexClientMarkers(upURL, chatBody)
	retrySemantics := codeGenProxyRetrySemanticsForBody(chatBody)
	chatBody, compatibilityNotes := applyCodeGenOpenAICompatibility(chatBody)
	// Inject stream_options for usage reporting (if upstream supports it).
	chatBody = s.injectStreamOptionsIfSupported(chatBody)
	stream := logBoolFromBody(chatBody, "stream")

	// --- Prompt cache (shared with chat completions; keys from converted chat body) ---
	s.mu.RLock()
	promptCache := s.promptCache
	s.mu.RUnlock()
	var cacheKey string
	var (
		cacheFlight       *promptCacheFlight
		cacheFlightLeader bool
		cacheFlightOK     bool
		cacheFlightBody   []byte
	)
	if promptCache != nil {
		cacheReason := ""
		cacheKey, cacheReason = resolvePromptCacheKey(chatBody, normalizedModel, originalModel)
		if cacheKey != "" {
			if entry, err := promptCache.Get(r.Context(), cacheKey); err == nil && entry != nil && len(entry.Payload) > 0 {
				if valid, reason := validatePromptCacheChatPayload(entry.Payload, http.StatusOK); valid {
					if writePromptCacheHitResponsesPayload(w, entry.Payload, clientModel, reqID, stream) {
						atomic.AddInt64(&s.cacheHits, 1)
						s.notifyCacheEvent(true)
						s.notifyCacheDecision(CacheDecisionEvent{Protocol: "responses", Outcome: "hit", Streaming: stream})
						s.reportCacheHitUsage(entry.Payload)
						logCodegenPromptCacheEvent("openai_responses", "hit", true, clientName, normalizedModel, originalModel, reqID, cacheKey, "", stream, len(entry.Payload))
						return
					}
					log.Printf("[codegenproxy] openai responses cache hit write failed id=%s key=%.16s", reqID, cacheKey)
				} else {
					log.Printf("[codegenproxy] openai responses cache hit invalid id=%s key=%.16s reason=%s", reqID, cacheKey, reason)
				}
				_ = promptCache.Delete(r.Context(), cacheKey)
			}
			// Coalesce concurrent non-streaming fills; streaming may join an in-flight fill.
			if !stream {
				cacheFlight, cacheFlightLeader = s.joinPromptCacheFlight(cacheKey)
				if !cacheFlightLeader {
					if shared, ok := waitPromptCacheFlight(r, cacheFlight, promptCacheSingleflightWait); ok {
						if writePromptCacheHitResponsesPayload(w, shared, clientModel, reqID, false) {
							atomic.AddInt64(&s.cacheHits, 1)
							atomic.AddInt64(&s.cacheSingleflightShared, 1)
							s.notifyCacheEvent(true)
							s.notifyCacheDecision(CacheDecisionEvent{Protocol: "responses", Outcome: "shared_hit"})
							s.reportCacheHitUsage(shared)
							logCodegenPromptCacheEvent("openai_responses", "shared_hit", true, clientName, normalizedModel, originalModel, reqID, cacheKey, "", false, len(shared))
							return
						}
					}
					if err := r.Context().Err(); err != nil {
						writeError(w, http.StatusRequestTimeout, "cache singleflight wait: "+err.Error())
						return
					}
				} else {
					defer func() {
						s.finishPromptCacheFlight(cacheKey, cacheFlight, cacheFlightBody, cacheFlightOK)
					}()
				}
			} else {
				s.promptCacheFlightMu.Lock()
				existing := s.promptCacheFlights[cacheKey]
				s.promptCacheFlightMu.Unlock()
				if existing != nil {
					if shared, ok := waitPromptCacheFlight(r, existing, promptCacheSingleflightWait); ok {
						if writePromptCacheHitResponsesPayload(w, shared, clientModel, reqID, true) {
							atomic.AddInt64(&s.cacheHits, 1)
							atomic.AddInt64(&s.cacheSingleflightShared, 1)
							s.notifyCacheEvent(true)
							s.notifyCacheDecision(CacheDecisionEvent{Protocol: "responses", Outcome: "shared_hit", Streaming: true})
							s.reportCacheHitUsage(shared)
							logCodegenPromptCacheEvent("openai_responses", "shared_hit", true, clientName, normalizedModel, originalModel, reqID, cacheKey, "", true, len(shared))
							return
						}
					}
				}
			}
			atomic.AddInt64(&s.cacheMisses, 1)
			s.notifyCacheEvent(false)
			s.notifyCacheDecision(CacheDecisionEvent{Protocol: "responses", Outcome: "miss", Streaming: stream})
			logCodegenPromptCacheEvent("openai_responses", "miss", false, clientName, normalizedModel, originalModel, reqID, cacheKey, "", stream, 0)
		} else {
			s.notifyCacheDecision(CacheDecisionEvent{Protocol: "responses", Outcome: "skip_lookup", Reason: cacheReason, Streaming: stream})
			logCodegenPromptCacheEvent("openai_responses", "skip", false, clientName, normalizedModel, originalModel, reqID, "", cacheReason, stream, 0)
		}
	}

	upEndpoint := codeGenProxyChatCompletionsEndpoint(upURL, clientName)
	log.Printf("[codegenproxy] openai responses upstream request id=%s endpoint=%q original_model=%q normalized_model=%q stream=%v summary=%s compatibility=%s",
		reqID, upEndpoint, originalModel, normalizedModel, stream, summarizeOpenAIRequest(chatBody), strings.Join(compatibilityNotes, ","))

	accept := "application/json"
	if stream {
		accept = "text/event-stream"
	}
	upResp, err := s.getUpstreamClient().DoChatCompletions(r.Context(), upEndpoint, apiKey, clientName, chatBody, accept, stream)
	if err != nil {
		log.Printf("[codegenproxy] openai responses upstream failed id=%s endpoint=%q model=%q err=%v", reqID, upEndpoint, normalizedModel, err)
		writeError(w, http.StatusBadGateway, "upstream: "+err.Error())
		return
	}
	defer upResp.Body.Close()
	// DeepSeek V4 Flash may surface an overlong/incompatible tool history as a
	// 502 through a compatibility gateway. Responses requests used to send that
	// response straight to the streaming adapter, bypassing the compact retry
	// already used by chat and Anthropic routes. Retry once with a tool-less,
	// compact history before we begin writing an SSE response.
	// A compact retry changes the request body; its response must not be stored
	// under the cache key derived from the original request.
	retried := false
	if upResp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(upResp.Body, 256*1024))
		if compactBody, ok := prepareCodeGenCompactChatRetryBody(upURL, normalizedModel, chatBody, upResp.StatusCode, retrySemantics); ok {
			log.Printf("[codegenproxy] openai responses compact retry id=%s model=%q original_status=%d original_response=%s retry_summary=%s",
				reqID, normalizedModel, upResp.StatusCode, truncateForLog(respBody, 2048), summarizeOpenAIRequest(compactBody))
			retryResp, retryErr := s.getUpstreamClient().DoChatCompletions(r.Context(), upEndpoint, apiKey, clientName, compactBody, accept, stream)
			if retryErr != nil {
				log.Printf("[codegenproxy] openai responses compact retry failed id=%s model=%q err=%v", reqID, normalizedModel, retryErr)
			} else {
				upResp = retryResp
				defer upResp.Body.Close()
				chatBody = compactBody
				retried = true
				if upResp.StatusCode == http.StatusOK {
					log.Printf("[codegenproxy] openai responses compact retry succeeded id=%s model=%q status=%d content_type=%q",
						reqID, normalizedModel, upResp.StatusCode, upResp.Header.Get("Content-Type"))
				} else {
					respBody, _ = io.ReadAll(io.LimitReader(upResp.Body, 256*1024))
					log.Printf("[codegenproxy] openai responses compact retry error id=%s model=%q status=%d content_type=%q response=%s",
						reqID, normalizedModel, upResp.StatusCode, upResp.Header.Get("Content-Type"), truncateForLog(respBody, 2048))
					upResp.Body = io.NopCloser(bytes.NewReader(respBody))
				}
			}
		} else {
			upResp.Body = io.NopCloser(bytes.NewReader(respBody))
		}
	}
	if stream {
		s.handleOpenAIResponsesStream(w, upResp, clientModel, reqID, cacheKey, promptCache, !retried)
		return
	}
	respBody, _ := io.ReadAll(io.LimitReader(upResp.Body, 10*1024*1024))
	if upResp.StatusCode != http.StatusOK {
		if isStreamOptionsRejection(upResp.StatusCode, respBody) {
			s.disableStreamOptions()
			log.Printf("[codegenproxy] openai responses stream_options rejected id=%s model=%q — disabling for future requests", reqID, normalizedModel)
		}
		log.Printf("[codegenproxy] openai responses upstream error id=%s endpoint=%q status=%d model=%q response=%s",
			reqID, upEndpoint, upResp.StatusCode, normalizedModel, truncateForLog(respBody, 4096))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(upResp.StatusCode)
		_, _ = w.Write(respBody)
		return
	}

	if cacheKey != "" {
		w.Header().Set("X-Cache", "MISS")
	}
	if !retried && cacheKey != "" && promptCache != nil {
		if stored, reason := s.storePromptCacheChatPayload(r.Context(), promptCache, cacheKey, normalizedModel, respBody, upResp.StatusCode); stored {
			if cacheFlightLeader {
				cacheFlightBody = append([]byte(nil), respBody...)
				cacheFlightOK = true
			}
			s.notifyCacheDecision(CacheDecisionEvent{Protocol: "responses", Outcome: "store"})
			logCodegenPromptCacheEvent("openai_responses", "stored", false, clientName, normalizedModel, originalModel, reqID, cacheKey, "", stream, len(respBody))
		} else {
			s.notifyCacheDecision(CacheDecisionEvent{Protocol: "responses", Outcome: "skip_store", Reason: reason})
			log.Printf("[codegenproxy] openai responses cache store skipped id=%s key=%.16s",
				reqID, cacheKey)
		}
	}

	responsesBody, err := convertOpenAIChatResponseToResponses(respBody, clientModel)
	if err != nil {
		log.Printf("[codegenproxy] openai responses convert response failed id=%s model=%q err=%v body=%s", reqID, normalizedModel, err, truncateForLog(respBody, 4096))
		writeError(w, http.StatusBadGateway, "convert upstream response: "+err.Error())
		return
	}
	// Report usage from the upstream OpenAI response (before conversion to Responses format).
	s.extractAndReportUsage(respBody)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(responsesBody)
}

func (s *Server) handleOpenAIResponsesStream(w http.ResponseWriter, upResp *http.Response, model, reqID, cacheKey string, promptCache *llmpool.Cache, allowCacheStore bool) {
	if upResp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(upResp.Body, 256*1024))
		log.Printf("[codegenproxy] openai responses stream upstream error id=%s model=%q status=%d content_type=%q response=%s",
			reqID, model, upResp.StatusCode, upResp.Header.Get("Content-Type"), truncateForLog(respBody, 4096))
		if isStreamOptionsRejection(upResp.StatusCode, respBody) {
			s.disableStreamOptions()
			log.Printf("[codegenproxy] openai responses stream stream_options rejected id=%s model=%q — disabling", reqID, model)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(upResp.StatusCode)
		_, _ = w.Write(respBody)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	if cacheKey != "" {
		w.Header().Set("X-Cache", "MISS")
	}

	respID := "resp_" + shortSHA256(reqID+":"+model)
	msgID := "msg_" + shortSHA256(respID+":message")
	seq := 1
	nextOutputIndex := 0
	textOutputIndex := -1
	var text strings.Builder
	textStarted := false
	toolCalls := map[int]*responsesStreamToolCallAccum{}
	var toolOrder []int
	var payloadErr error
	var streamUsage *openaiUsage
	writeResponsesSSE(w, "response.created", map[string]interface{}{
		"type":            "response.created",
		"sequence_number": seq,
		"response":        responsesStreamResponseObject(respID, model, "", false, -1, nil, nil, nil),
	})
	seq++
	flusher.Flush()

	handlePayload := func(payload string) bool {
		if strings.TrimSpace(payload) == "[DONE]" {
			return false
		}
		var chunk openaiStreamChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			log.Printf("[codegenproxy] responses stream parse chunk failed id=%s model=%q err=%v payload=%s", reqID, model, err, truncateForLog([]byte(payload), 2048))
			payloadErr = err
			return false
		}
		if chunk.Usage != nil {
			streamUsage = chunk.Usage
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.Content != "" {
				if !textStarted {
					textOutputIndex = nextOutputIndex
					nextOutputIndex++
					writeResponsesSSE(w, "response.output_item.added", map[string]interface{}{
						"type":            "response.output_item.added",
						"sequence_number": seq,
						"output_index":    textOutputIndex,
						"item": map[string]interface{}{
							"id":      msgID,
							"type":    "message",
							"status":  "in_progress",
							"role":    "assistant",
							"content": []interface{}{},
						},
					})
					seq++
					writeResponsesSSE(w, "response.content_part.added", map[string]interface{}{
						"type":            "response.content_part.added",
						"sequence_number": seq,
						"item_id":         msgID,
						"output_index":    textOutputIndex,
						"content_index":   0,
						"part": map[string]interface{}{
							"type":        "output_text",
							"text":        "",
							"annotations": []interface{}{},
						},
					})
					seq++
					textStarted = true
				}
				text.WriteString(choice.Delta.Content)
				writeResponsesSSE(w, "response.output_text.delta", map[string]interface{}{
					"type":            "response.output_text.delta",
					"sequence_number": seq,
					"item_id":         msgID,
					"output_index":    textOutputIndex,
					"content_index":   0,
					"delta":           choice.Delta.Content,
					"logprobs":        []interface{}{},
				})
				seq++
				flusher.Flush()
			}
			for _, tc := range choice.Delta.ToolCalls {
				acc := toolCalls[tc.Index]
				if acc == nil {
					acc = &responsesStreamToolCallAccum{
						Index:       tc.Index,
						OutputIndex: -1,
					}
					toolCalls[tc.Index] = acc
					toolOrder = append(toolOrder, tc.Index)
				}
				if tc.ID != "" {
					acc.ID = tc.ID
				}
				if tc.Function.Name != "" {
					acc.Name = tc.Function.Name
				}
				if tc.Function.Arguments != "" {
					acc.Arguments += tc.Function.Arguments
					acc.PendingArguments += tc.Function.Arguments
				}
				if acc.Name != "" && acc.ID != "" && !acc.Added {
					if acc.OutputIndex < 0 {
						acc.OutputIndex = nextOutputIndex
						nextOutputIndex++
					}
					acc.ItemID = "fc_" + shortSHA256(acc.ID)
					writeResponsesSSE(w, "response.output_item.added", map[string]interface{}{
						"type":            "response.output_item.added",
						"sequence_number": seq,
						"output_index":    acc.OutputIndex,
						"item": map[string]interface{}{
							"id":        acc.ItemID,
							"type":      "function_call",
							"status":    "in_progress",
							"call_id":   acc.ID,
							"name":      acc.Name,
							"arguments": "",
						},
					})
					seq++
					acc.Added = true
				}
				if acc.Added && acc.PendingArguments != "" {
					writeResponsesSSE(w, "response.function_call_arguments.delta", map[string]interface{}{
						"type":            "response.function_call_arguments.delta",
						"sequence_number": seq,
						"item_id":         acc.ItemID,
						"output_index":    acc.OutputIndex,
						"delta":           acc.PendingArguments,
					})
					seq++
					acc.PendingArguments = ""
					flusher.Flush()
				}
			}
		}
		return true
	}
	streamErr := readOpenAIStreamEvents(upResp.Body, handlePayload)
	if streamErr == nil && payloadErr != nil {
		streamErr = payloadErr
	}
	if streamErr != nil {
		log.Printf("[codegenproxy] responses stream read failed id=%s model=%q err=%v", reqID, model, streamErr)
		writeResponsesSSE(w, "error", map[string]interface{}{
			"type":    "error",
			"message": "upstream stream read failed",
		})
		flusher.Flush()
		return
	}

	outputText := text.String()
	if textStarted {
		writeResponsesSSE(w, "response.output_text.done", map[string]interface{}{
			"type":            "response.output_text.done",
			"sequence_number": seq,
			"item_id":         msgID,
			"output_index":    textOutputIndex,
			"content_index":   0,
			"text":            outputText,
			"logprobs":        []interface{}{},
		})
		seq++
		writeResponsesSSE(w, "response.content_part.done", map[string]interface{}{
			"type":            "response.content_part.done",
			"sequence_number": seq,
			"item_id":         msgID,
			"output_index":    textOutputIndex,
			"content_index":   0,
			"part": map[string]interface{}{
				"type":        "output_text",
				"text":        outputText,
				"annotations": []interface{}{},
			},
		})
		seq++
		writeResponsesSSE(w, "response.output_item.done", map[string]interface{}{
			"type":            "response.output_item.done",
			"sequence_number": seq,
			"output_index":    textOutputIndex,
			"item": map[string]interface{}{
				"id":     msgID,
				"type":   "message",
				"status": "completed",
				"role":   "assistant",
				"content": []interface{}{map[string]interface{}{
					"type":        "output_text",
					"text":        outputText,
					"annotations": []interface{}{},
				}},
			},
		})
		seq++
	}
	for _, idx := range toolOrder {
		acc := toolCalls[idx]
		if acc == nil || acc.Name == "" {
			continue
		}
		if acc.ID == "" {
			acc.ID = fmt.Sprintf("call_%s_%d", shortSHA256(respID), idx)
		}
		if acc.ItemID == "" {
			acc.ItemID = "fc_" + shortSHA256(acc.ID)
		}
		if acc.OutputIndex < 0 {
			acc.OutputIndex = nextOutputIndex
			nextOutputIndex++
		}
		if !acc.Added {
			writeResponsesSSE(w, "response.output_item.added", map[string]interface{}{
				"type":            "response.output_item.added",
				"sequence_number": seq,
				"output_index":    acc.OutputIndex,
				"item": map[string]interface{}{
					"id":        acc.ItemID,
					"type":      "function_call",
					"status":    "in_progress",
					"call_id":   acc.ID,
					"name":      acc.Name,
					"arguments": "",
				},
			})
			seq++
		}
		if acc.PendingArguments != "" {
			writeResponsesSSE(w, "response.function_call_arguments.delta", map[string]interface{}{
				"type":            "response.function_call_arguments.delta",
				"sequence_number": seq,
				"item_id":         acc.ItemID,
				"output_index":    acc.OutputIndex,
				"delta":           acc.PendingArguments,
			})
			seq++
			acc.PendingArguments = ""
		}
		writeResponsesSSE(w, "response.function_call_arguments.done", map[string]interface{}{
			"type":            "response.function_call_arguments.done",
			"sequence_number": seq,
			"item_id":         acc.ItemID,
			"output_index":    acc.OutputIndex,
			"arguments":       acc.Arguments,
		})
		seq++
		writeResponsesSSE(w, "response.output_item.done", map[string]interface{}{
			"type":            "response.output_item.done",
			"sequence_number": seq,
			"output_index":    acc.OutputIndex,
			"item": map[string]interface{}{
				"id":        acc.ItemID,
				"type":      "function_call",
				"status":    "completed",
				"call_id":   acc.ID,
				"name":      acc.Name,
				"arguments": acc.Arguments,
			},
		})
		seq++
	}
	writeResponsesSSE(w, "response.completed", map[string]interface{}{
		"type":            "response.completed",
		"sequence_number": seq,
		"response":        responsesStreamResponseObject(respID, model, outputText, true, textOutputIndex, toolOrder, toolCalls, streamUsage),
	})
	flusher.Flush()
	s.reportUsage(streamUsage)

	// Store stream-aggregated chat.completion payload for future responses/chat hits.
	// Tool-call responses are stored for exact-match retries (see storePromptCacheChatPayload).
	if allowCacheStore && cacheKey != "" && promptCache != nil && streamErr == nil && payloadErr == nil {
		chatPayload := buildChatCompletionFromResponsesStream(model, outputText, streamUsage, toolOrder, toolCalls)
		if stored, reason := s.storePromptCacheChatPayload(context.Background(), promptCache, cacheKey, model, chatPayload, http.StatusOK); stored {
			s.notifyCacheDecision(CacheDecisionEvent{Protocol: "responses", Outcome: "store", Streaming: true})
			logCodegenPromptCacheEvent("openai_responses", "stored", false, "", model, "", reqID, cacheKey, "", true, len(chatPayload))
		} else {
			s.notifyCacheDecision(CacheDecisionEvent{Protocol: "responses", Outcome: "skip_store", Reason: reason, Streaming: true})
			// Keep "cache store" substring so TigerProxy error-filter logs retain the skip reason.
			log.Printf("[codegenproxy] openai responses stream cache store skipped id=%s key=%.16s reason=%s",
				reqID, cacheKey, reason)
		}
	}
}

type responsesStreamToolCallAccum struct {
	Index            int
	OutputIndex      int
	ID               string
	ItemID           string
	Name             string
	Arguments        string
	PendingArguments string
	Added            bool
}

func responsesStreamResponseObject(id, model, text string, completed bool, textOutputIndex int, toolOrder []int, toolCalls map[int]*responsesStreamToolCallAccum, usage *openaiUsage) map[string]interface{} {
	status := "in_progress"
	output := []interface{}{}
	if completed {
		status = "completed"
		type outputItem struct {
			index int
			item  interface{}
		}
		var items []outputItem
		hasTools := len(toolOrder) > 0
		if text != "" || !hasTools {
			if textOutputIndex < 0 {
				textOutputIndex = 0
			}
			items = append(items, outputItem{index: textOutputIndex, item: map[string]interface{}{
				"id":     "msg_" + shortSHA256(id+":message"),
				"type":   "message",
				"status": "completed",
				"role":   "assistant",
				"content": []interface{}{map[string]interface{}{
					"type":        "output_text",
					"text":        text,
					"annotations": []interface{}{},
				}},
			}})
		}
		for _, idx := range toolOrder {
			acc := toolCalls[idx]
			if acc == nil || acc.Name == "" {
				continue
			}
			items = append(items, outputItem{index: acc.OutputIndex, item: map[string]interface{}{
				"id":        firstNonEmptyCodegenProxy(acc.ItemID, "fc_"+shortSHA256(acc.ID)),
				"type":      "function_call",
				"status":    "completed",
				"call_id":   acc.ID,
				"name":      acc.Name,
				"arguments": acc.Arguments,
			}})
		}
		sort.SliceStable(items, func(i, j int) bool { return items[i].index < items[j].index })
		for _, item := range items {
			output = append(output, item.item)
		}
	}
	return map[string]interface{}{
		"id":                  id,
		"object":              "response",
		"created_at":          float64(time.Now().Unix()),
		"status":              status,
		"model":               model,
		"output":              output,
		"parallel_tool_calls": false,
		"tools":               []interface{}{},
		"tool_choice":         "auto",
		"temperature":         0,
		"top_p":               0,
		"metadata":            map[string]interface{}{},
		"instructions":        nil,
		"incomplete_details":  nil,
		"error":               nil,
		"usage":               buildResponsesUsage(usage),
	}
}

func buildResponsesUsage(usage *openaiUsage) map[string]interface{} {
	if usage != nil {
		return map[string]interface{}{
			"input_tokens":          usage.PromptTokens,
			"output_tokens":         usage.CompletionTokens,
			"total_tokens":          usage.TotalTokens,
			"input_tokens_details":  map[string]interface{}{"cached_tokens": 0},
			"output_tokens_details": map[string]interface{}{"reasoning_tokens": 0},
		}
	}
	return map[string]interface{}{
		"input_tokens":          0,
		"output_tokens":         0,
		"total_tokens":          0,
		"input_tokens_details":  map[string]interface{}{"cached_tokens": 0},
		"output_tokens_details": map[string]interface{}{"reasoning_tokens": 0},
	}
}

// handleMessages receives Anthropic Messages API requests, converts to
// OpenAI chat completions, forwards to upstream CodeGen, converts back.
func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request) {
	reqID := newLogRequestID()
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	upURL, fallbackKey, clientName, clientKey := s.getConfig()
	if upURL == "" {
		log.Printf("[codegenproxy] anthropic request id=%s rejected: upstream not configured", reqID)
		writeError(w, http.StatusServiceUnavailable, "upstream not configured")
		return
	}
	if !s.authorizeClient(r, clientKey) {
		log.Printf("[codegenproxy] anthropic request id=%s rejected: invalid proxy api key", reqID)
		writeError(w, http.StatusUnauthorized, "invalid proxy api key")
		return
	}

	// Claude Code sends token via x-api-key / Authorization: Bearer.
	// Fall back to the server-configured key (from SSO) if absent.
	apiKey := fallbackKey
	if clientKey == "" {
		apiKey = resolveAPIKey(r, fallbackKey)
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 10*1024*1024))
	if err != nil {
		log.Printf("[codegenproxy] anthropic read body error id=%s err=%v", reqID, err)
		writeError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}

	var anthReq anthropicRequest
	if err := json.Unmarshal(body, &anthReq); err != nil {
		log.Printf("[codegenproxy] anthropic parse error id=%s err=%v body=%s", reqID, err, truncateForLog(body, 4096))
		writeError(w, http.StatusBadRequest, "parse body: "+err.Error())
		return
	}
	originalModel := anthReq.Model
	anthReq.Model = normalizeModelIdentifier(anthReq.Model)
	clientModel := anthReq.Model
	if target, ok := s.localModelAliasTarget(anthReq.Model); ok {
		anthReq.Model = target
	} else {
		clientModel = ""
	}
	if resolvedModel := s.resolveCodeGenModelAlias(r.Context(), upURL, apiKey, clientName, anthReq.Model); resolvedModel != "" && resolvedModel != anthReq.Model {
		log.Printf("[codegenproxy] anthropic model alias resolved id=%s original_model=%q resolved_model=%q", reqID, anthReq.Model, resolvedModel)
		anthReq.Model = resolvedModel
	}
	log.Printf("[codegenproxy] anthropic request id=%s original_model=%q normalized_model=%q stream=%v messages=%d tools=%d system=%t accept=%q anthropic_version=%q beta=%q",
		reqID, originalModel, anthReq.Model, anthReq.Stream, len(anthReq.Messages), len(anthReq.Tools), anthReq.System != nil,
		r.Header.Get("Accept"), r.Header.Get("anthropic-version"), r.Header.Get("anthropic-beta"))

	// Convert Anthropic → OpenAI
	openaiReq := convertAnthropicToOpenAI(anthReq)
	originalReqData, _ := json.Marshal(openaiReq)
	retrySemantics := codeGenProxyRetrySemanticsForBody(originalReqData)
	// Inject stream_options so upstream returns usage in the final SSE chunk.
	if openaiReq.Stream && atomic.LoadInt32(&s.streamOptionsDisabled) == 0 {
		openaiReq.StreamOptions = map[string]interface{}{"include_usage": true}
	}
	compatibilityNotes := applyCodeGenOpenAIRequestCompatibility(&openaiReq)
	toolSchemas := summarizeOpenAIToolSchemas(openaiReq.Tools)

	reqData, _ := json.Marshal(openaiReq)
	reqData = StripCodexClientMarkers(upURL, reqData)
	requestSummary := summarizeOpenAIRequest(reqData)

	// Forward to upstream CodeGen using standard OpenAI Bearer auth.
	upEndpoint := codeGenProxyChatCompletionsEndpoint(upURL, clientName)
	normalizedClient := corelib.NormalizeCodeGenClientName(clientName)
	log.Printf("[codegenproxy] anthropic upstream request id=%s endpoint=%q client=%q user_agent=%q codegen_client=%q model=%q summary=%s compatibility=%s",
		reqID, upEndpoint, clientName, normalizedClient, normalizedClient, anthReq.Model, requestSummary, strings.Join(compatibilityNotes, ","))

	upResp, err := s.getUpstreamClient().DoChatCompletions(r.Context(), upEndpoint, apiKey, clientName, reqData, r.Header.Get("Accept"), anthReq.Stream)
	if err != nil {
		log.Printf("[codegenproxy] upstream request failed id=%s model=%q stream=%v client=%q endpoint=%q request=%s err=%v",
			reqID, anthReq.Model, anthReq.Stream, clientName, upEndpoint, truncateForLog(reqData, 4096), err)
		writeError(w, http.StatusBadGateway, "upstream: "+err.Error())
		return
	}
	defer upResp.Body.Close()

	if upResp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(upResp.Body, 256*1024))
		if retryBody, ok := prepareQwenFlashChatOnlyRetryBody(anthReq.Model, reqData, upResp.StatusCode, retrySemantics); ok {
			log.Printf("[codegenproxy] anthropic retry without tools id=%s model=%q stream=%v original_status=%d original_response=%s retry_summary=%s",
				reqID, anthReq.Model, anthReq.Stream, upResp.StatusCode, truncateForLog(respBody, 2048), summarizeOpenAIRequest(retryBody))
			retryResp, retryErr := s.getUpstreamClient().DoChatCompletions(r.Context(), upEndpoint, apiKey, clientName, retryBody, r.Header.Get("Accept"), anthReq.Stream)
			if retryErr != nil {
				log.Printf("[codegenproxy] anthropic retry without tools failed id=%s model=%q stream=%v err=%v", reqID, anthReq.Model, anthReq.Stream, retryErr)
			} else {
				upResp = retryResp
				defer upResp.Body.Close()
				reqData = retryBody
				if upResp.StatusCode == http.StatusOK {
					log.Printf("[codegenproxy] anthropic retry without tools succeeded id=%s model=%q stream=%v status=%d content_type=%q",
						reqID, anthReq.Model, anthReq.Stream, upResp.StatusCode, upResp.Header.Get("Content-Type"))
					respBody = nil
				} else {
					respBody, _ = io.ReadAll(io.LimitReader(upResp.Body, 256*1024))
					log.Printf("[codegenproxy] anthropic retry without tools error id=%s model=%q stream=%v status=%d content_type=%q response=%s",
						reqID, anthReq.Model, anthReq.Stream, upResp.StatusCode, upResp.Header.Get("Content-Type"), truncateForLog(respBody, 2048))
				}
			}
		}
		if compactBody, ok := prepareCodeGenCompactChatRetryBody(upURL, anthReq.Model, reqData, upResp.StatusCode, retrySemantics); ok {
			log.Printf("[codegenproxy] anthropic compact retry id=%s model=%q stream=%v original_status=%d original_response=%s retry_summary=%s",
				reqID, anthReq.Model, anthReq.Stream, upResp.StatusCode, truncateForLog(respBody, 2048), summarizeOpenAIRequest(compactBody))
			compactResp, compactErr := s.getUpstreamClient().DoChatCompletions(r.Context(), upEndpoint, apiKey, clientName, compactBody, r.Header.Get("Accept"), anthReq.Stream)
			if compactErr != nil {
				log.Printf("[codegenproxy] anthropic compact retry failed id=%s model=%q stream=%v err=%v", reqID, anthReq.Model, anthReq.Stream, compactErr)
			} else {
				upResp = compactResp
				defer upResp.Body.Close()
				reqData = compactBody
				if upResp.StatusCode == http.StatusOK {
					log.Printf("[codegenproxy] anthropic compact retry succeeded id=%s model=%q stream=%v status=%d content_type=%q",
						reqID, anthReq.Model, anthReq.Stream, upResp.StatusCode, upResp.Header.Get("Content-Type"))
					respBody = nil
				} else {
					respBody, _ = io.ReadAll(io.LimitReader(upResp.Body, 256*1024))
					log.Printf("[codegenproxy] anthropic compact retry error id=%s model=%q stream=%v status=%d content_type=%q response=%s",
						reqID, anthReq.Model, anthReq.Stream, upResp.StatusCode, upResp.Header.Get("Content-Type"), truncateForLog(respBody, 2048))
				}
			}
		}
		if upResp.StatusCode != http.StatusOK {
			if respBody != nil && isStreamOptionsRejection(upResp.StatusCode, respBody) {
				s.disableStreamOptions()
				log.Printf("[codegenproxy] anthropic stream_options rejected id=%s model=%q — disabling for future requests", reqID, anthReq.Model)
			}
			log.Printf("[codegenproxy] upstream error id=%s model=%q stream=%v client=%q endpoint=%q status=%d content_type=%q request=%s response=%s",
				reqID, anthReq.Model, anthReq.Stream, clientName, upEndpoint, upResp.StatusCode, upResp.Header.Get("Content-Type"), truncateForLog(reqData, 4096), truncateForLog(respBody, 4096))
			upResp.Body = io.NopCloser(bytes.NewReader(respBody))
		}
	} else {
		log.Printf("[codegenproxy] anthropic upstream response id=%s model=%q stream=%v status=%d content_type=%q",
			reqID, anthReq.Model, anthReq.Stream, upResp.StatusCode, upResp.Header.Get("Content-Type"))
	}

	responseModel := anthReq.Model
	if clientModel != "" {
		responseModel = clientModel
	}
	if anthReq.Stream {
		s.handleStreamResponse(w, upResp, responseModel, reqID, toolSchemas)
	} else {
		s.handleNonStreamResponse(w, upResp, responseModel, reqID, toolSchemas)
	}
}

// handleNonStreamResponse converts an OpenAI non-streaming response to Anthropic format.
func (s *Server) handleNonStreamResponse(w http.ResponseWriter, upResp *http.Response, model, reqID string, toolSchemas map[string]toolSchemaSummary) {
	respBody, _ := io.ReadAll(io.LimitReader(upResp.Body, 10*1024*1024))

	if upResp.StatusCode != http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(upResp.StatusCode)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"type": "error",
			"error": map[string]interface{}{
				"type":    "api_error",
				"message": truncate(string(respBody), 1024),
			},
		})
		return
	}

	var openaiResp openaiChatResponse
	if err := json.Unmarshal(respBody, &openaiResp); err != nil {
		writeError(w, http.StatusBadGateway, "parse upstream: "+err.Error())
		return
	}
	if err := validateOpenAIResponseToolUses(openaiResp); err != nil {
		log.Printf("[codegenproxy] non-stream tool call invalid id=%s model=%q err=%v", reqID, model, err)
		writeError(w, http.StatusBadGateway, "upstream response produced invalid tool call")
		return
	}

	anthResp := convertOpenAIToAnthropic(openaiResp, model)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(anthResp)
	s.reportUsage(openaiResp.Usage)
}

// handleStreamResponse converts an OpenAI SSE stream to Anthropic SSE stream.
func (s *Server) handleStreamResponse(w http.ResponseWriter, upResp *http.Response, model, reqID string, toolSchemas map[string]toolSchemaSummary) {
	if upResp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(upResp.Body, 256*1024))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(upResp.StatusCode)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"type": "error",
			"error": map[string]interface{}{
				"type":    "api_error",
				"message": truncate(string(respBody), 1024),
			},
		})
		return
	}

	// Some gateways return non-SSE content-type even for stream=true.
	// If the body is clearly not SSE, fall back to non-stream parsing.
	ct := upResp.Header.Get("Content-Type")
	if strings.Contains(ct, "application/json") {
		s.handleNonStreamResponse(w, upResp, model, reqID, toolSchemas)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	// Anthropic SSE: message_start → content_block_start/delta/stop → message_delta → message_stop
	msgID := fmt.Sprintf("msg_proxy_%d", time.Now().UnixNano())
	writeSSE(w, "message_start", map[string]interface{}{
		"type": "message_start",
		"message": map[string]interface{}{
			"id": msgID, "type": "message", "role": "assistant",
			"model": model, "content": []interface{}{},
			"usage": map[string]int{"input_tokens": 0, "output_tokens": 0},
		},
	})
	flusher.Flush()

	blockIdx := 0
	textStarted := false
	var stopReason string
	textBytes := 0
	var textBuf strings.Builder
	bufferTextForToolCalls := len(toolSchemas) > 0
	toolCalls := make(map[int]*streamToolCallAccum)
	var toolOrder []int
	var legacyFunction *streamToolCallAccum
	var payloadErr error
	var streamUsage *openaiUsage

	handlePayload := func(payload string) bool {
		payload = strings.TrimSpace(payload)
		if payload == "[DONE]" {
			return false
		}

		var chunk openaiStreamChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			log.Printf("[codegenproxy] stream chunk parse failed id=%s model=%q payload_bytes=%d payload_sha256=%s err=%v",
				reqID, model, len(payload), shortSHA256(payload), err)
			payloadErr = fmt.Errorf("parse upstream stream chunk: %w", err)
			return false
		}
		if len(chunk.Choices) == 0 {
			if chunk.Usage != nil {
				streamUsage = chunk.Usage
			}
			return true
		}
		delta := chunk.Choices[0].Delta
		finish := chunk.Choices[0].FinishReason

		// ── text content ──
		if delta.Content != "" {
			textBytes += len(delta.Content)
			if bufferTextForToolCalls {
				textBuf.WriteString(delta.Content)
				maybeFlushStreamTextBuffer(w, flusher, blockIdx, &textStarted, &textBuf)
			} else {
				writeStreamTextDelta(w, flusher, blockIdx, &textStarted, delta.Content)
			}
		}

		// Buffer tool calls until finish_reason. Some OpenAI-compatible
		// streams send name/id/arguments across separate deltas; emitting a
		// tool_use before the name or full JSON arrives makes Claude Code reject
		// it as invalid parameters.
		for _, tc := range delta.ToolCalls {
			acc := toolCalls[tc.Index]
			if acc == nil {
				acc = &streamToolCallAccum{Index: tc.Index}
				toolCalls[tc.Index] = acc
				toolOrder = append(toolOrder, tc.Index)
			}
			if tc.ID != "" {
				acc.ID = tc.ID
			}
			if tc.Function.Name != "" {
				acc.Name = tc.Function.Name
			}
			acc.Arguments += tc.Function.Arguments
		}

		if delta.FunctionCall != nil {
			if legacyFunction == nil {
				legacyFunction = &streamToolCallAccum{
					Index: 0,
					ID:    "call_legacy_function",
					Name:  "legacy_function",
				}
			}
			if delta.FunctionCall.Name != "" {
				legacyFunction.Name = delta.FunctionCall.Name
			}
			legacyFunction.Arguments += delta.FunctionCall.Arguments
		}

		if finish != "" {
			stopReason = finish
		}
		return true
	}

	streamErr := readOpenAIStreamEvents(upResp.Body, handlePayload)
	if streamErr == nil && payloadErr != nil {
		streamErr = payloadErr
	}
	if streamErr != nil {
		log.Printf("[codegenproxy] stream read failed id=%s model=%q max_event_bytes=%d err=%v",
			reqID, model, codeGenStreamMaxEventBytes, streamErr)
	}

	if textStarted {
		writeSSE(w, "content_block_stop", map[string]interface{}{
			"type": "content_block_stop", "index": blockIdx,
		})
		blockIdx++
		flusher.Flush()
	}

	if streamErr != nil {
		log.Printf("[codegenproxy] stream abort id=%s model=%q text_bytes=%d tool_calls=%d legacy_function=%t tool_summary=%s",
			reqID, model, textBytes, len(toolOrder), legacyFunction != nil, summarizeStreamTools(toolOrder, toolCalls, legacyFunction, toolSchemas))
		writeStreamError(w, "upstream stream read failed")
		flusher.Flush()
		return
	}

	if err := validateBufferedToolUses(toolOrder, toolCalls, legacyFunction); err != nil {
		log.Printf("[codegenproxy] stream tool call invalid id=%s model=%q err=%v tool_summary=%s",
			reqID, model, err, summarizeStreamTools(toolOrder, toolCalls, legacyFunction, toolSchemas))
		writeStreamError(w, "upstream stream produced invalid tool call")
		flusher.Flush()
		return
	}

	var contentToolCalls []*streamToolCallAccum
	hasBufferedToolCalls := len(toolOrder) > 0 || legacyFunction != nil
	if textBuf.Len() > 0 {
		if hasBufferedToolCalls {
			if blocks, malformed := contentToolCallsToStreamAccums(textBuf.String()); len(blocks) == 0 && !malformed {
				blockIdx = writeBufferedText(w, flusher, blockIdx, textBuf.String())
			}
		} else {
			var malformedContentToolCall bool
			contentToolCalls, malformedContentToolCall = contentToolCallsToStreamAccums(textBuf.String())
			if malformedContentToolCall {
				log.Printf("[codegenproxy] stream content tool call malformed id=%s model=%q text_bytes=%d text_sha256=%s",
					reqID, model, textBytes, shortSHA256(textBuf.String()))
				writeStreamError(w, "upstream stream produced malformed content tool call")
				flusher.Flush()
				return
			}
			if len(contentToolCalls) > 0 {
				for _, acc := range contentToolCalls {
					blockIdx = writeBufferedToolUse(w, flusher, blockIdx, acc)
				}
			} else {
				blockIdx = writeBufferedText(w, flusher, blockIdx, textBuf.String())
			}
		}
	}

	if len(toolOrder) > 0 {
		for _, idx := range toolOrder {
			acc := toolCalls[idx]
			if acc == nil {
				continue
			}
			blockIdx = writeBufferedToolUse(w, flusher, blockIdx, acc)
		}
	}
	if legacyFunction != nil {
		blockIdx = writeBufferedToolUse(w, flusher, blockIdx, legacyFunction)
	}

	anthStop := "end_turn"
	switch stopReason {
	case "tool_calls", "function_call":
		anthStop = "tool_use"
	case "length":
		anthStop = "max_tokens"
	}
	if len(contentToolCalls) > 0 {
		anthStop = "tool_use"
	}
	log.Printf("[codegenproxy] stream complete id=%s model=%q openai_finish=%q anthropic_stop=%q text_bytes=%d tool_calls=%d legacy_function=%t content_tool_calls=%d tool_summary=%s content_tool_summary=%s",
		reqID, model, stopReason, anthStop, textBytes, len(toolOrder), legacyFunction != nil, len(contentToolCalls),
		summarizeStreamTools(toolOrder, toolCalls, legacyFunction, toolSchemas),
		summarizeStreamToolList(contentToolCalls, toolSchemas))

	writeSSE(w, "message_delta", map[string]interface{}{
		"type":  "message_delta",
		"delta": map[string]interface{}{"stop_reason": anthStop, "stop_sequence": nil},
		"usage": map[string]int{"output_tokens": 0},
	})
	flusher.Flush()

	writeSSE(w, "message_stop", map[string]interface{}{"type": "message_stop"})
	flusher.Flush()
	s.reportUsage(streamUsage)
}

type streamToolCallAccum struct {
	Index     int
	ID        string
	Name      string
	Arguments string
}

func contentToolCallsToStreamAccums(content string) ([]*streamToolCallAccum, bool) {
	if !mayContainContentToolCall(content) {
		return nil, false
	}
	calls, malformed := llmcompat.ParseContentToolCallsDetailed(content)
	if len(calls) == 0 {
		return nil, malformed
	}
	accs := make([]*streamToolCallAccum, 0, len(calls))
	skippedMalformed := false
	for i, call := range calls {
		name := strings.TrimSpace(call.Function.Name)
		if name == "" {
			skippedMalformed = true
			continue
		}
		args, ok := normalizeOpenAIToolArguments(call.Function.Arguments)
		if !ok {
			skippedMalformed = true
			continue
		}
		id := strings.TrimSpace(call.ID)
		if id == "" {
			id = fmt.Sprintf("call_content_%d_%d", time.Now().UnixNano(), i)
		}
		accs = append(accs, &streamToolCallAccum{
			Index:     i,
			ID:        id,
			Name:      name,
			Arguments: args,
		})
	}
	return accs, malformed || skippedMalformed
}

func maybeFlushStreamTextBuffer(w http.ResponseWriter, flusher http.Flusher, blockIdx int, textStarted *bool, buf *strings.Builder) {
	if buf == nil || buf.Len() <= codeGenContentToolScanFlushBytes {
		return
	}
	text := buf.String()
	if mayContainContentToolCall(text) {
		return
	}
	retain := codeGenContentToolScanRetainBytes
	if retain > len(text) {
		retain = len(text)
	}
	flushText := text[:len(text)-retain]
	if flushText == "" {
		return
	}
	writeStreamTextDelta(w, flusher, blockIdx, textStarted, flushText)
	buf.Reset()
	buf.WriteString(text[len(text)-retain:])
}

func writeStreamTextDelta(w http.ResponseWriter, flusher http.Flusher, blockIdx int, textStarted *bool, text string) {
	if text == "" {
		return
	}
	if textStarted != nil && !*textStarted {
		writeSSE(w, "content_block_start", map[string]interface{}{
			"type": "content_block_start", "index": blockIdx,
			"content_block": map[string]interface{}{"type": "text", "text": ""},
		})
		flusher.Flush()
		*textStarted = true
	}
	writeSSE(w, "content_block_delta", map[string]interface{}{
		"type": "content_block_delta", "index": blockIdx,
		"delta": map[string]interface{}{"type": "text_delta", "text": text},
	})
	flusher.Flush()
}

func readOpenAIStreamEvents(r io.Reader, handle func(string) bool) error {
	reader := bufio.NewReaderSize(r, 64*1024)
	var data strings.Builder
	flush := func() bool {
		if data.Len() == 0 {
			return true
		}
		payload := data.String()
		data.Reset()
		return handle(payload)
	}

	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimRight(line, "\r\n")
			switch {
			case line == "":
				if !flush() {
					return nil
				}
			case strings.HasPrefix(line, ":"):
				// SSE comment/heartbeat.
			case strings.HasPrefix(line, "data:"):
				part := strings.TrimPrefix(line, "data:")
				if strings.HasPrefix(part, " ") {
					part = strings.TrimPrefix(part, " ")
				}
				if data.Len() > 0 {
					data.WriteByte('\n')
				}
				data.WriteString(part)
				if data.Len() > codeGenStreamMaxEventBytes {
					return fmt.Errorf("stream event exceeded %d bytes", codeGenStreamMaxEventBytes)
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				if !flush() {
					return nil
				}
				return nil
			}
			return err
		}
	}
}

func shortSHA256(text string) string {
	sum := sha256.Sum256([]byte(text))
	return fmt.Sprintf("%x", sum[:8])
}

type toolSchemaSummary struct {
	Required map[string]struct{}
	Props    map[string]struct{}
}

func summarizeOpenAIToolSchemas(tools []openaiTool) map[string]toolSchemaSummary {
	if len(tools) == 0 {
		return nil
	}
	result := make(map[string]toolSchemaSummary, len(tools))
	for _, tool := range tools {
		name := strings.TrimSpace(tool.Function.Name)
		if name == "" {
			continue
		}
		summary := toolSchemaSummary{
			Required: map[string]struct{}{},
			Props:    map[string]struct{}{},
		}
		if schema, ok := tool.Function.Parameters.(map[string]interface{}); ok {
			if props, ok := schema["properties"].(map[string]interface{}); ok {
				for key := range props {
					summary.Props[key] = struct{}{}
				}
			}
			if required, ok := schema["required"].([]interface{}); ok {
				for _, item := range required {
					if key, ok := item.(string); ok && key != "" {
						summary.Required[key] = struct{}{}
					}
				}
			}
		}
		result[name] = summary
	}
	return result
}

func summarizeStreamTools(order []int, calls map[int]*streamToolCallAccum, legacy *streamToolCallAccum, schemas map[string]toolSchemaSummary) string {
	var parts []string
	for _, idx := range order {
		if acc := calls[idx]; acc != nil {
			parts = append(parts, summarizeStreamTool(acc, schemas))
		}
	}
	if legacy != nil {
		parts = append(parts, "legacy:"+summarizeStreamTool(legacy, schemas))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ",")
}

func summarizeStreamToolList(calls []*streamToolCallAccum, schemas map[string]toolSchemaSummary) string {
	if len(calls) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(calls))
	for _, acc := range calls {
		if acc != nil {
			parts = append(parts, summarizeStreamTool(acc, schemas))
		}
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ",")
}

func summarizeStreamTool(acc *streamToolCallAccum, schemas map[string]toolSchemaSummary) string {
	name := strings.TrimSpace(acc.Name)
	if name == "" {
		name = "unknown_tool"
	}
	args := strings.TrimSpace(acc.Arguments)
	keys := topLevelJSONKeys(args)
	schemaNote := summarizeToolSchemaMatch(name, keys, schemas)
	return fmt.Sprintf("%s(args_bytes=%d,args_kind=%s,args_keys=%s%s)", name, len(args), classifyToolArguments(args), strings.Join(keys, "|"), schemaNote)
}

func topLevelJSONKeys(raw string) []string {
	normalized, ok := normalizeOpenAIToolArguments(raw)
	if !ok {
		return nil
	}
	var input map[string]interface{}
	if err := json.Unmarshal([]byte(normalized), &input); err != nil {
		return nil
	}
	keys := make([]string, 0, len(input))
	for key := range input {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func summarizeToolSchemaMatch(name string, keys []string, schemas map[string]toolSchemaSummary) string {
	if len(schemas) == 0 {
		return ""
	}
	schema, ok := schemas[name]
	if !ok {
		return ",schema=missing_tool"
	}
	keySet := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		keySet[key] = struct{}{}
	}
	missing := make([]string, 0)
	for key := range schema.Required {
		if _, ok := keySet[key]; !ok {
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		return ",schema_missing=" + strings.Join(missing, "|")
	}
	return ",schema=ok"
}

func validateBufferedToolUses(order []int, calls map[int]*streamToolCallAccum, legacy *streamToolCallAccum) error {
	for _, idx := range order {
		if acc := calls[idx]; acc != nil {
			if err := validateBufferedToolUse(acc); err != nil {
				return err
			}
		}
	}
	if legacy != nil {
		if err := validateBufferedToolUse(legacy); err != nil {
			return err
		}
	}
	return nil
}

func validateBufferedToolUse(acc *streamToolCallAccum) error {
	name := strings.TrimSpace(acc.Name)
	if name == "" {
		return fmt.Errorf("tool call index=%d missing name", acc.Index)
	}
	args := strings.TrimSpace(acc.Arguments)
	if args == "" {
		acc.Arguments = "{}"
		return nil
	}
	normalized, ok := normalizeOpenAIToolArguments(args)
	if !ok {
		return fmt.Errorf("tool call index=%d name=%q has invalid tool arguments kind=%s bytes=%d args_sha256=%s", acc.Index, name, classifyToolArguments(args), len(args), shortSHA256(args))
	}
	acc.Arguments = normalized
	return nil
}

func validateOpenAIResponseToolUses(resp openaiChatResponse) error {
	for choiceIdx, choice := range resp.Choices {
		for toolIdx, tc := range choice.Message.ToolCalls {
			name := strings.TrimSpace(tc.Function.Name)
			if name == "" {
				return fmt.Errorf("choice=%d tool_call=%d missing name", choiceIdx, toolIdx)
			}
			args := strings.TrimSpace(tc.Function.Arguments)
			if _, ok := normalizeOpenAIToolArguments(args); !ok {
				return fmt.Errorf("choice=%d tool_call=%d name=%q has invalid tool arguments kind=%s bytes=%d args_sha256=%s", choiceIdx, toolIdx, name, classifyToolArguments(args), len(args), shortSHA256(args))
			}
		}
		if fc := choice.Message.FunctionCall; fc != nil {
			name := strings.TrimSpace(fc.Name)
			if name == "" {
				return fmt.Errorf("choice=%d legacy function missing name", choiceIdx)
			}
			args := strings.TrimSpace(fc.Arguments)
			if _, ok := normalizeOpenAIToolArguments(args); !ok {
				return fmt.Errorf("choice=%d legacy function name=%q has invalid tool arguments kind=%s bytes=%d args_sha256=%s", choiceIdx, name, classifyToolArguments(args), len(args), shortSHA256(args))
			}
		}
	}
	return nil
}

func classifyToolArguments(raw string) string {
	args := strings.TrimSpace(raw)
	if args == "" {
		return "empty"
	}
	var object map[string]interface{}
	if err := json.Unmarshal([]byte(args), &object); err == nil && object != nil {
		return "object"
	}
	var encoded string
	if err := json.Unmarshal([]byte(args), &encoded); err == nil {
		if strings.EqualFold(args, "null") {
			return "null"
		}
		encoded = strings.TrimSpace(encoded)
		var encodedObject map[string]interface{}
		if err := json.Unmarshal([]byte(encoded), &encodedObject); err == nil && encodedObject != nil {
			return "encoded_object"
		}
		return "string"
	}
	var array []interface{}
	if err := json.Unmarshal([]byte(args), &array); err == nil {
		return "array"
	}
	return "invalid_json"
}

func writeBufferedToolUse(w http.ResponseWriter, flusher http.Flusher, blockIdx int, acc *streamToolCallAccum) int {
	if acc == nil {
		return blockIdx
	}
	id := strings.TrimSpace(acc.ID)
	if id == "" {
		id = fmt.Sprintf("call_%d", time.Now().UnixNano())
	}
	name := strings.TrimSpace(acc.Name)
	if name == "" {
		name = "unknown_tool"
	}
	args := strings.TrimSpace(acc.Arguments)
	if args == "" {
		args = "{}"
	}
	writeSSE(w, "content_block_start", map[string]interface{}{
		"type":  "content_block_start",
		"index": blockIdx,
		"content_block": map[string]interface{}{
			"type": "tool_use", "id": id,
			"name": name, "input": map[string]interface{}{},
		},
	})
	flusher.Flush()
	writeSSE(w, "content_block_delta", map[string]interface{}{
		"type":  "content_block_delta",
		"index": blockIdx,
		"delta": map[string]interface{}{
			"type": "input_json_delta", "partial_json": args,
		},
	})
	flusher.Flush()
	writeSSE(w, "content_block_stop", map[string]interface{}{
		"type": "content_block_stop", "index": blockIdx,
	})
	flusher.Flush()
	return blockIdx + 1
}

func writeBufferedText(w http.ResponseWriter, flusher http.Flusher, blockIdx int, text string) int {
	writeSSE(w, "content_block_start", map[string]interface{}{
		"type": "content_block_start", "index": blockIdx,
		"content_block": map[string]interface{}{"type": "text", "text": ""},
	})
	flusher.Flush()
	writeSSE(w, "content_block_delta", map[string]interface{}{
		"type": "content_block_delta", "index": blockIdx,
		"delta": map[string]interface{}{"type": "text_delta", "text": text},
	})
	flusher.Flush()
	writeSSE(w, "content_block_stop", map[string]interface{}{
		"type": "content_block_stop", "index": blockIdx,
	})
	flusher.Flush()
	return blockIdx + 1
}

// writeSSE writes a single Anthropic SSE event.
func writeSSE(w http.ResponseWriter, event string, data interface{}) {
	b, _ := json.Marshal(data)
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, string(b))
}

func writeResponsesSSE(w http.ResponseWriter, event string, data interface{}) {
	writeSSE(w, event, data)
}

func writeStreamError(w http.ResponseWriter, message string) {
	writeSSE(w, "error", map[string]interface{}{
		"type": "error",
		"error": map[string]interface{}{
			"type":    "api_error",
			"message": message,
		},
	})
}

func writeError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"type": "error",
		"error": map[string]interface{}{
			"type":    "api_error",
			"message": msg,
		},
	})
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func truncateForLog(body []byte, n int) string {
	if len(body) == 0 {
		return ""
	}
	return truncate(redactLogBody(body), n)
}

func newLogRequestID() string {
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

func extractJSONFieldString(body []byte, key string) string {
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	if value, ok := payload[key].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

func extractModelIDsFromModelsBody(body []byte) []string {
	var raw map[string]interface{}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil
	}
	entries, ok := modelEntries(raw)
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		m, ok := entry.(map[string]interface{})
		if !ok {
			continue
		}
		if id := modelField(m, "id", "name", "display_name"); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func applyCodeGenOpenAICompatibility(body []byte) ([]byte, []string) {
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return body, nil
	}
	model, _ := payload["model"].(string)
	notes := applyCodeGenOpenAIMapCompatibility(payload, model)
	if len(notes) == 0 {
		return body, nil
	}
	out, err := json.Marshal(payload)
	if err != nil {
		return body, nil
	}
	return out, notes
}

func applyCodeGenOpenAIMapCompatibility(payload map[string]interface{}, model string) []string {
	if payload == nil {
		return nil
	}
	var notes []string
	if messages := codeGenProxySliceFromAny(payload["messages"]); len(messages) > 0 {
		sanitized := llmcompat.SanitizeOpenAICompatRequestMessages(messages, true)
		if !reflect.DeepEqual(sanitized, messages) {
			payload["messages"] = sanitized
			notes = append(notes, fmt.Sprintf("codegen_sanitize_messages:%d", len(sanitized)))
		}
	}
	for _, key := range []string{"parallel_tool_calls", "store", "metadata", "logprobs", "top_logprobs"} {
		if _, ok := payload[key]; ok {
			delete(payload, key)
			notes = append(notes, "codegen_drop_"+key)
		}
	}
	if tools, ok := payload["tools"]; ok {
		sanitized := corelib.SanitizeCodeGenOpenAIChatToolsValue(tools)
		if !reflect.DeepEqual(sanitized, tools) {
			payload["tools"] = sanitized
			notes = append(notes, fmt.Sprintf("codegen_sanitize_tools:%d", logArrayLen(sanitized)))
		}
	}
	if functions, ok := payload["functions"]; ok {
		sanitized := corelib.SanitizeCodeGenOpenAIFunctionsValue(functions)
		if !reflect.DeepEqual(sanitized, functions) {
			payload["functions"] = sanitized
			notes = append(notes, fmt.Sprintf("codegen_sanitize_functions:%d", logArrayLen(sanitized)))
		}
	}
	if !isQwenFlashModel(model) {
		return notes
	}
	if before, after, changed := sanitizeQwenFlashSystemMessages(payload); changed {
		notes = append(notes, fmt.Sprintf("qwen_flash_sanitize_system:%d->%d", before, after))
	}
	if before, after, changed := mergeQwenFlashAdjacentMessages(payload); changed {
		notes = append(notes, fmt.Sprintf("qwen_flash_merge_messages:%d->%d", before, after))
	}
	maxTokens, ok := numericJSONInt(payload["max_tokens"])
	if ok && maxTokens > codeGenQwenFlashMaxTokens {
		payload["max_tokens"] = codeGenQwenFlashMaxTokens
		notes = append(notes, fmt.Sprintf("qwen_flash_max_tokens:%d->%d", maxTokens, codeGenQwenFlashMaxTokens))
	}
	if tools := codeGenProxySliceFromAny(payload["tools"]); len(tools) > 0 {
		sanitized := 0
		for _, tool := range tools {
			toolMap := codeGenProxyMapFromAny(tool)
			if toolMap == nil {
				continue
			}
			if fn := codeGenProxyMapFromAny(toolMap["function"]); fn != nil {
				if sanitizeQwenFlashToolFunctionMap(fn) {
					sanitized++
				}
			}
		}
		if sanitized > 0 {
			notes = append(notes, fmt.Sprintf("qwen_flash_sanitize_tools:%d", sanitized))
		}
	}
	return notes
}

func applyCodeGenOpenAIRequestCompatibility(req *openaiChatRequest) []string {
	if req == nil {
		return nil
	}
	var notes []string
	if sanitized := sanitizeCodeGenOpenAITypedFunctions(req.Tools, req.Functions); sanitized > 0 {
		notes = append(notes, fmt.Sprintf("codegen_sanitize_tool_schemas:%d", sanitized))
	}
	if isQwenFlashModel(req.Model) {
		if beforeMessages, afterMessages, beforeBytes, afterBytes, changed := normalizeQwenFlashAnthropicSystemMessages(&req.Messages); changed {
			notes = append(notes, fmt.Sprintf("qwen_flash_normalize_system:messages:%d->%d,bytes:%d->%d", beforeMessages, afterMessages, beforeBytes, afterBytes))
		}
		if before, after, changed := mergeQwenFlashOpenAIAdjacentMessages(&req.Messages); changed {
			notes = append(notes, fmt.Sprintf("qwen_flash_merge_messages:%d->%d", before, after))
		}
		if toolResults, repeatedToolCalls, ok := detectQwenFlashRepeatedToolLoop(req.Messages); ok && len(req.Tools) > 0 {
			notes = append(notes, fmt.Sprintf("qwen_flash_tool_loop_suspected:tool_results:%d,repeated_tool_calls:%d", toolResults, repeatedToolCalls))
		}
	}
	if isQwenFlashModel(req.Model) && req.MaxTokens > codeGenQwenFlashMaxTokens {
		notes = append(notes, fmt.Sprintf("qwen_flash_max_tokens:%d->%d", req.MaxTokens, codeGenQwenFlashMaxTokens))
		req.MaxTokens = codeGenQwenFlashMaxTokens
	}
	if isQwenFlashModel(req.Model) && len(req.Tools) > 0 {
		sanitized := 0
		for i := range req.Tools {
			if sanitizeQwenFlashOpenAIFunction(&req.Tools[i].Function) {
				sanitized++
			}
		}
		if sanitized > 0 {
			notes = append(notes, fmt.Sprintf("qwen_flash_sanitize_tools:%d", sanitized))
		}
	}
	return notes
}

func sanitizeCodeGenOpenAITypedFunctions(tools []openaiTool, functions []openaiFunction) int {
	sanitized := 0
	for i := range tools {
		before := tools[i].Function.Parameters
		after := corelib.SanitizeCodeGenOpenAIToolSchemaValue(before)
		if !reflect.DeepEqual(after, before) {
			tools[i].Function.Parameters = after
			sanitized++
		}
	}
	for i := range functions {
		before := functions[i].Parameters
		after := corelib.SanitizeCodeGenOpenAIToolSchemaValue(before)
		if !reflect.DeepEqual(after, before) {
			functions[i].Parameters = after
			sanitized++
		}
	}
	return sanitized
}

func detectQwenFlashRepeatedToolLoop(messages []openaiMessage) (int, int, bool) {
	toolResults := countOpenAIToolResultMessages(messages)
	if toolResults < codeGenQwenFlashToolLoopAfterToolResults {
		return toolResults, 0, false
	}
	repeatedToolCalls := maxRepeatedOpenAIToolCallSignature(messages)
	return toolResults, repeatedToolCalls, repeatedToolCalls >= codeGenQwenFlashToolLoopRepeatedToolCalls
}

func maxRepeatedOpenAIToolCallSignature(messages []openaiMessage) int {
	counts := make(map[string]int)
	maxCount := 0
	for _, msg := range messages {
		for _, tc := range msg.ToolCalls {
			name := strings.TrimSpace(tc.Function.Name)
			args := strings.TrimSpace(tc.Function.Arguments)
			if name == "" && args == "" {
				continue
			}
			key := name + "\x00" + normalizeJSONForSignature(args)
			counts[key]++
			if counts[key] > maxCount {
				maxCount = counts[key]
			}
		}
		if msg.FunctionCall != nil {
			name := strings.TrimSpace(msg.FunctionCall.Name)
			args := strings.TrimSpace(msg.FunctionCall.Arguments)
			if name == "" && args == "" {
				continue
			}
			key := name + "\x00" + normalizeJSONForSignature(args)
			counts[key]++
			if counts[key] > maxCount {
				maxCount = counts[key]
			}
		}
	}
	return maxCount
}

func normalizeJSONForSignature(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return raw
	}
	var value interface{}
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return raw
	}
	normalized, err := json.Marshal(value)
	if err != nil {
		return raw
	}
	return string(normalized)
}

func countOpenAIToolResultMessages(messages []openaiMessage) int {
	count := 0
	for _, msg := range messages {
		if msg.Role == "tool" {
			count++
		}
	}
	return count
}

func mergeQwenFlashOpenAIAdjacentMessages(messages *[]openaiMessage) (int, int, bool) {
	if messages == nil || len(*messages) < 2 {
		return lenValue(messages), lenValue(messages), false
	}
	before := len(*messages)
	merged := make([]openaiMessage, 0, len(*messages))
	for _, msg := range *messages {
		if len(merged) > 0 && canMergeQwenFlashMessages(merged[len(merged)-1].Role, msg.Role) {
			prev := &merged[len(merged)-1]
			prev.Content = joinOpenAIContent(prev.Content, msg.Content)
			continue
		}
		merged = append(merged, msg)
	}
	if len(merged) == before {
		return before, before, false
	}
	*messages = merged
	return before, len(merged), true
}

func mergeQwenFlashAdjacentMessages(payload map[string]interface{}) (int, int, bool) {
	messages := codeGenProxySliceFromAny(payload["messages"])
	if len(messages) < 2 {
		return len(messages), len(messages), false
	}
	merged := make([]interface{}, 0, len(messages))
	for _, item := range messages {
		msg := codeGenProxyMapFromAny(item)
		if msg == nil {
			merged = append(merged, item)
			continue
		}
		if len(merged) > 0 {
			prev := codeGenProxyMapFromAny(merged[len(merged)-1])
			if prev != nil {
				prevRole, _ := prev["role"].(string)
				role, _ := msg["role"].(string)
				if canMergeQwenFlashMessages(prevRole, role) {
					prev["content"] = joinOpenAIContent(prev["content"], msg["content"])
					continue
				}
			}
		}
		merged = append(merged, item)
	}
	if len(merged) == len(messages) {
		return len(messages), len(messages), false
	}
	payload["messages"] = merged
	return len(messages), len(merged), true
}

func canMergeQwenFlashMessages(prevRole, role string) bool {
	if prevRole == "" || prevRole != role {
		return false
	}
	switch role {
	case "system", "user":
		return true
	default:
		return false
	}
}

func joinOpenAIContent(a, b interface{}) string {
	left := strings.TrimSpace(logContentText(a))
	right := strings.TrimSpace(logContentText(b))
	switch {
	case left == "":
		return right
	case right == "":
		return left
	default:
		return left + "\n\n" + right
	}
}

func logContentText(value interface{}) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case []interface{}:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			if block, ok := item.(map[string]interface{}); ok {
				if text, ok := block["text"].(string); ok {
					parts = append(parts, text)
					continue
				}
			}
			parts = append(parts, logScalar(item))
		}
		return strings.Join(parts, "\n")
	default:
		return logScalar(value)
	}
}

func lenValue(messages *[]openaiMessage) int {
	if messages == nil {
		return 0
	}
	return len(*messages)
}

func normalizeQwenFlashAnthropicSystemMessages(messages *[]openaiMessage) (int, int, int, int, bool) {
	if messages == nil || len(*messages) == 0 {
		return 0, 0, 0, 0, false
	}
	beforeMessages := len(*messages)
	beforeBytes := 0
	changed := false
	normalized := make([]openaiMessage, 0, len(*messages))
	systemWritten := false
	for _, msg := range *messages {
		if msg.Role != "system" {
			normalized = append(normalized, msg)
			continue
		}
		beforeBytes += len(logContentText(msg.Content))
		if systemWritten {
			changed = true
			continue
		}
		if text := logContentText(msg.Content); text != codeGenQwenFlashSystemPrompt {
			changed = true
		}
		msg.Content = codeGenQwenFlashSystemPrompt
		normalized = append(normalized, msg)
		systemWritten = true
	}
	if !changed {
		return beforeMessages, beforeMessages, beforeBytes, beforeBytes, false
	}
	*messages = normalized
	afterBytes := 0
	for _, msg := range normalized {
		if msg.Role == "system" {
			afterBytes += len(logContentText(msg.Content))
		}
	}
	return beforeMessages, len(normalized), beforeBytes, afterBytes, true
}

func sanitizeQwenFlashOpenAISystemMessages(messages []openaiMessage) (int, int, bool) {
	totalBefore := 0
	totalAfter := 0
	changed := false
	for i := range messages {
		if messages[i].Role != "system" {
			continue
		}
		text, ok := messages[i].Content.(string)
		if !ok {
			continue
		}
		totalBefore += len(text)
		if shouldReplaceQwenFlashSystemPrompt(text) {
			messages[i].Content = codeGenQwenFlashSystemPrompt
			totalAfter += len(codeGenQwenFlashSystemPrompt)
			changed = true
			continue
		}
		totalAfter += len(text)
	}
	return totalBefore, totalAfter, changed
}

func sanitizeQwenFlashSystemMessages(payload map[string]interface{}) (int, int, bool) {
	messages := codeGenProxySliceFromAny(payload["messages"])
	if len(messages) == 0 {
		return 0, 0, false
	}
	totalBefore := 0
	totalAfter := 0
	changed := false
	for _, item := range messages {
		msg := codeGenProxyMapFromAny(item)
		if msg == nil {
			continue
		}
		role, _ := msg["role"].(string)
		if role != "system" {
			continue
		}
		text, ok := msg["content"].(string)
		if !ok {
			continue
		}
		totalBefore += len(text)
		if shouldReplaceQwenFlashSystemPrompt(text) {
			msg["content"] = codeGenQwenFlashSystemPrompt
			totalAfter += len(codeGenQwenFlashSystemPrompt)
			changed = true
			continue
		}
		totalAfter += len(text)
	}
	if changed {
		payload["messages"] = messages
	}
	return totalBefore, totalAfter, changed
}

func shouldReplaceQwenFlashSystemPrompt(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "x-anthropic-billing-header") ||
		strings.Contains(lower, "you are claude code") ||
		strings.Contains(lower, "anthropic's official cli") ||
		strings.Contains(lower, "anthropic-version") ||
		strings.Contains(lower, "anthropic-beta")
}

func sanitizeQwenFlashOpenAIFunction(fn *openaiFunction) bool {
	if fn == nil {
		return false
	}
	changed := false
	if trimmed := truncate(fn.Description, codeGenQwenFlashToolDescriptionMax); trimmed != fn.Description {
		fn.Description = trimmed
		changed = true
	}
	if sanitizeQwenFlashSchemaValue(&fn.Parameters) {
		changed = true
	}
	return changed
}

func sanitizeQwenFlashToolFunctionMap(fn map[string]interface{}) bool {
	if fn == nil {
		return false
	}
	changed := false
	if desc, ok := fn["description"].(string); ok {
		trimmed := truncate(desc, codeGenQwenFlashToolDescriptionMax)
		if trimmed != desc {
			fn["description"] = trimmed
			changed = true
		}
	}
	if parameters, ok := fn["parameters"]; ok {
		if sanitizeQwenFlashSchemaValue(&parameters) {
			fn["parameters"] = parameters
			changed = true
		}
	}
	return changed
}

func sanitizeQwenFlashSchemaValue(value *interface{}) bool {
	if value == nil {
		return false
	}
	switch v := (*value).(type) {
	case map[string]interface{}:
		return sanitizeQwenFlashSchemaMap(v)
	case []interface{}:
		changed := false
		for i := range v {
			if sanitizeQwenFlashSchemaValue(&v[i]) {
				changed = true
			}
		}
		return changed
	default:
		return false
	}
}

func sanitizeQwenFlashSchemaMap(schema map[string]interface{}) bool {
	changed := false
	for _, key := range []string{
		"$schema",
		"$id",
		"$defs",
		"$ref",
		"definitions",
		"unevaluatedProperties",
		"dependentSchemas",
		"dependentRequired",
		"patternProperties",
		"propertyNames",
		"oneOf",
		"anyOf",
		"allOf",
		"not",
		"const",
		"default",
		"examples",
		"format",
		"readOnly",
		"writeOnly",
		"nullable",
		"deprecated",
	} {
		if _, ok := schema[key]; ok {
			delete(schema, key)
			changed = true
		}
	}
	if _, ok := schema["properties"].(map[string]interface{}); ok {
		if _, hasType := schema["type"]; !hasType {
			schema["type"] = "object"
			changed = true
		}
	}
	if desc, ok := schema["description"].(string); ok {
		trimmed := truncate(desc, codeGenQwenFlashSchemaDescriptionMax)
		if trimmed != desc {
			schema["description"] = trimmed
			changed = true
		}
	}
	if additional, ok := schema["additionalProperties"].(bool); ok && !additional {
		delete(schema, "additionalProperties")
		changed = true
	}
	for key, child := range schema {
		if sanitizeQwenFlashSchemaValue(&child) {
			schema[key] = child
			changed = true
		}
	}
	return changed
}

func numericJSONInt(value interface{}) (int, bool) {
	switch v := value.(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	case int64:
		return int(v), true
	case json.Number:
		i, err := v.Int64()
		return int(i), err == nil
	default:
		return 0, false
	}
}

func summarizeOpenAIRequest(body []byte) string {
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return fmt.Sprintf("body_bytes=%d json=false", len(body))
	}
	schemaStats := summarizeToolSchemaStats(payload)
	systemBytes, systemClaudeMarkers := summarizeSystemMessages(payload["messages"])
	assistantDiagnostics := summarizeAssistantMessageDiagnostics(payload["messages"])
	return fmt.Sprintf("body_bytes=%d max_tokens=%s messages=%d roles=%s assistant_message_diagnostic=%s system_bytes=%d system_claude_markers=%d tools=%d functions=%d stream=%t tool_choice=%s function_call=%s tool_schema=%s",
		len(body),
		logScalar(payload["max_tokens"]),
		logArrayLen(payload["messages"]),
		summarizeMessageRoles(payload["messages"]),
		assistantDiagnostics,
		systemBytes,
		systemClaudeMarkers,
		logArrayLen(payload["tools"]),
		logArrayLen(payload["functions"]),
		logBool(payload["stream"]),
		logScalar(payload["tool_choice"]),
		logScalar(payload["function_call"]),
		schemaStats)
}

// summarizeAssistantMessageDiagnostics returns only structural counts. It is
// safe for the persistent TigerProxy log: no prompt content, tool-call
// arguments, request headers, or credentials are included.
func summarizeAssistantMessageDiagnostics(value interface{}) string {
	var total, missingContent, nullContent, invalidToolCalls, repairNeeded int
	for _, raw := range codeGenProxySliceFromAny(value) {
		message := codeGenProxyMapFromAny(raw)
		if message == nil || !strings.EqualFold(strings.TrimSpace(fmt.Sprint(message["role"])), "assistant") {
			continue
		}
		total++
		content, contentSet := message["content"]
		if !contentSet {
			missingContent++
		} else if content == nil {
			nullContent++
		}
		validToolCalls := codeGenProxyValidAssistantToolCalls(message["tool_calls"])
		if rawToolCalls, toolCallsSet := message["tool_calls"]; toolCallsSet {
			invalidToolCalls += len(codeGenProxySliceFromAny(rawToolCalls)) - len(validToolCalls)
		}
		if !codeGenProxyAssistantHasContent(message) && len(validToolCalls) == 0 {
			repairNeeded++
		}
	}
	return fmt.Sprintf("total=%d missing_content=%d null_content=%d invalid_tool_calls=%d repair_needed=%d",
		total, missingContent, nullContent, invalidToolCalls, repairNeeded)
}

func summarizeToolSchemaStats(payload map[string]interface{}) string {
	stats := toolSchemaStats{}
	countToolSchemaStats(payload["tools"], &stats)
	countToolSchemaStats(payload["functions"], &stats)
	return fmt.Sprintf("schemas=%d risky=%d desc_bytes=%d max_depth=%d keys=%s",
		stats.Schemas, stats.RiskyKeys, stats.DescriptionBytes, stats.MaxDepth, strings.Join(stats.RiskyKeyNames(), "|"))
}

type toolSchemaStats struct {
	Schemas          int
	RiskyKeys        int
	DescriptionBytes int
	MaxDepth         int
	keyNames         map[string]bool
}

func (s *toolSchemaStats) RiskyKeyNames() []string {
	if len(s.keyNames) == 0 {
		return nil
	}
	names := make([]string, 0, len(s.keyNames))
	for name := range s.keyNames {
		names = append(names, name)
	}
	return names
}

func countToolSchemaStats(value interface{}, stats *toolSchemaStats) {
	switch v := value.(type) {
	case []interface{}:
		for _, item := range v {
			countToolSchemaStats(item, stats)
		}
	case []openaiTool:
		for _, item := range v {
			countToolSchemaStats(item.Function.Parameters, stats)
		}
	case []openaiFunction:
		for _, item := range v {
			countToolSchemaStats(item.Parameters, stats)
		}
	case map[string]interface{}:
		if fn, ok := v["function"]; ok {
			countToolSchemaStats(fn, stats)
			return
		}
		if parameters, ok := v["parameters"]; ok {
			countSchemaMap(parameters, stats, 1)
			return
		}
		countSchemaMap(v, stats, 1)
	}
}

func countSchemaMap(value interface{}, stats *toolSchemaStats, depth int) {
	if stats == nil {
		return
	}
	if depth > stats.MaxDepth {
		stats.MaxDepth = depth
	}
	switch v := value.(type) {
	case map[string]interface{}:
		stats.Schemas++
		for key, child := range v {
			if key == "description" {
				if desc, ok := child.(string); ok {
					stats.DescriptionBytes += len(desc)
				}
			}
			if isRiskyQwenFlashSchemaKey(key) {
				stats.RiskyKeys++
				if stats.keyNames == nil {
					stats.keyNames = make(map[string]bool)
				}
				stats.keyNames[key] = true
			}
			countSchemaMap(child, stats, depth+1)
		}
	case []interface{}:
		for _, child := range v {
			countSchemaMap(child, stats, depth+1)
		}
	}
}

func summarizeMessageRoles(value interface{}) string {
	messages := codeGenProxySliceFromAny(value)
	if len(messages) == 0 {
		return "-"
	}
	roles := make([]string, 0, len(messages))
	for _, item := range messages {
		msg := codeGenProxyMapFromAny(item)
		if msg == nil {
			roles = append(roles, "?")
			continue
		}
		role, _ := msg["role"].(string)
		if role == "" {
			role = "?"
		}
		roles = append(roles, role)
	}
	return strings.Join(roles, ">")
}

func summarizeSystemMessages(value interface{}) (int, int) {
	messages := codeGenProxySliceFromAny(value)
	if len(messages) == 0 {
		return 0, 0
	}
	totalBytes := 0
	claudeMarkers := 0
	for _, item := range messages {
		msg := codeGenProxyMapFromAny(item)
		if msg == nil {
			continue
		}
		role, _ := msg["role"].(string)
		if role != "system" {
			continue
		}
		text, ok := msg["content"].(string)
		if !ok {
			continue
		}
		totalBytes += len(text)
		if shouldReplaceQwenFlashSystemPrompt(text) {
			claudeMarkers++
		}
	}
	return totalBytes, claudeMarkers
}

func isRiskyQwenFlashSchemaKey(key string) bool {
	switch key {
	case "$schema", "$id", "$defs", "$ref", "definitions", "additionalProperties",
		"unevaluatedProperties", "dependentSchemas", "dependentRequired",
		"patternProperties", "propertyNames", "oneOf", "anyOf", "allOf",
		"not", "const", "default", "examples", "format", "readOnly",
		"writeOnly", "nullable", "deprecated":
		return true
	default:
		return false
	}
}

func prepareQwenFlashChatOnlyRetryBody(_ string, body []byte, status int, semantics codeGenProxyRetrySemantics) ([]byte, bool) {
	if status != http.StatusBadRequest {
		return nil, false
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, false
	}
	hadTools := logArrayLen(payload["tools"]) > 0 || logArrayLen(payload["functions"]) > 0
	if !hadTools {
		return nil, false
	}
	// A tool surface is part of the request semantics. Retrying after deleting
	// it can turn an action-producing turn into prose while still returning 200.
	// Continue to use normal provider/error handling for such requests instead.
	if semantics.hasNonRecoverableContract() {
		return nil, false
	}
	delete(payload, "tools")
	delete(payload, "functions")
	delete(payload, "tool_choice")
	delete(payload, "function_call")
	sanitizeChatOnlyMessages(payload)
	out, err := json.Marshal(payload)
	if err != nil {
		return nil, false
	}
	return out, true
}

func prepareCodeGenCompactChatRetryBody(upURL, model string, body []byte, status int, semantics codeGenProxyRetrySemantics) ([]byte, bool) {
	if status != http.StatusBadRequest && status != http.StatusBadGateway {
		return nil, false
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, false
	}
	// Compaction deliberately removes tool declarations and response controls.
	// It is safe only for ordinary chat requests; a structured-output or
	// tool-bearing request must retain its original contract and surface the
	// upstream capability failure instead of receiving a different request.
	if semantics.hasNonRecoverableContract() {
		return nil, false
	}
	messages := codeGenProxySliceFromAny(payload["messages"])
	if len(messages) == 0 {
		return nil, false
	}
	// The configured URL may be a local gateway in tests or in a self-hosted
	// deployment. Compacting is nevertheless a CodeGen-proxy recovery action,
	// so use the canonical CodeGen identity rather than the concrete endpoint.
	cfg := corelib.MaclawLLMConfig{URL: "https://codegen.qianxin-inc.cn/api/v1", Model: model, ProviderName: "CodeGen"}
	compactMessages := llmcompat.CompactOpenAICompatMessagesForToollessRetry(cfg, messages)
	if len(compactMessages) == 0 {
		compactMessages = compactCodeGenProxyHistoryForRetry(messages)
	}
	if len(compactMessages) == 0 {
		return nil, false
	}
	if reflect.DeepEqual(messages, compactMessages) && logArrayLen(payload["tools"]) == 0 && logArrayLen(payload["functions"]) == 0 {
		return nil, false
	}
	outPayload := map[string]interface{}{
		"model":    model,
		"messages": compactMessages,
	}
	for _, key := range []string{"stream", "max_tokens", "temperature", "top_p"} {
		if value, ok := payload[key]; ok {
			outPayload[key] = value
		}
	}
	notes := applyCodeGenOpenAIMapCompatibility(outPayload, model)
	if len(notes) > 0 {
		log.Printf("[codegenproxy] compact retry compatibility model=%q compatibility=%s", model, strings.Join(notes, ","))
	}
	out, err := json.Marshal(outPayload)
	if err != nil {
		return nil, false
	}
	return out, true
}

// codeGenProxyRetrySemantics is captured before transport compatibility
// cleanup. Tool availability is part of every current request that declares a
// tool surface, even when its message history includes completed calls: the
// model may legitimately need another tool to finish the latest user turn.
// A retry must therefore never remove that surface.
type codeGenProxyRetrySemantics struct {
	hasActiveToolSurface bool
	hasToolSelection     bool
	hasStructuredOutput  bool
}

func codeGenProxyRetrySemanticsForBody(body []byte) codeGenProxyRetrySemantics {
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		// If the request cannot be inspected, it is not safe to construct a
		// semantically different retry.
		return codeGenProxyRetrySemantics{hasStructuredOutput: true}
	}
	return codeGenProxyRetrySemanticsForPayload(payload)
}

func codeGenProxyRetrySemanticsForPayload(payload map[string]interface{}) codeGenProxyRetrySemantics {
	semantics := codeGenProxyRetrySemantics{
		hasToolSelection:    codeGenProxyPayloadHasAny(payload, "tool_choice", "function_call"),
		hasStructuredOutput: codeGenProxyPayloadHasAny(payload, "response_format"),
	}
	semantics.hasActiveToolSurface = logArrayLen(payload["tools"]) > 0 || logArrayLen(payload["functions"]) > 0
	return semantics
}

func (s codeGenProxyRetrySemantics) hasNonRecoverableContract() bool {
	return s.hasActiveToolSurface || s.hasToolSelection || s.hasStructuredOutput
}

func codeGenProxyPayloadHasAny(payload map[string]interface{}, keys ...string) bool {
	for _, key := range keys {
		if value, ok := payload[key]; ok && value != nil {
			return true
		}
	}
	return false
}

func compactCodeGenProxyHistoryForRetry(messages []interface{}) []interface{} {
	runtimeContext := ""
	latestUser := ""
	for _, raw := range messages {
		message := codeGenProxyMapFromAny(raw)
		if message == nil {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(fmt.Sprint(message["role"])))
		content := strings.TrimSpace(fmt.Sprint(message["content"]))
		if role == "system" && runtimeContext == "" && content != "" && content != "<nil>" {
			runtimeContext = content
		}
		if role == "user" && content != "" && content != "<nil>" {
			latestUser = content
		}
	}
	if latestUser == "" {
		return nil
	}
	if len(runtimeContext) > 8*1024 {
		runtimeContext = runtimeContext[:8*1024]
	}
	parts := []string{
		"[Compatibility retry]",
		"The prior tool-call history was omitted after the upstream rejected it.",
		"Complete the user's latest request directly. Do not mention this retry.",
	}
	if runtimeContext != "" {
		parts = append(parts, "", "[Relevant runtime context]", runtimeContext)
	}
	parts = append(parts, "", "[User request]", latestUser)
	return []interface{}{
		map[string]interface{}{"role": "system", "content": "You are a helpful coding assistant. Follow the user's instructions and report outcomes clearly."},
		map[string]interface{}{"role": "user", "content": strings.Join(parts, "\n")},
	}
}

func sanitizeChatOnlyMessages(payload map[string]interface{}) {
	messages := codeGenProxySliceFromAny(payload["messages"])
	if len(messages) == 0 {
		return
	}
	changed := false
	for _, item := range messages {
		msg := codeGenProxyMapFromAny(item)
		if msg == nil {
			continue
		}
		role, _ := msg["role"].(string)
		if role == "tool" {
			msg["role"] = "user"
			changed = true
			if id, _ := msg["tool_call_id"].(string); id != "" {
				msg["content"] = fmt.Sprintf("Tool result (%s): %s", id, logScalar(msg["content"]))
			}
		}
		for _, key := range []string{"tool_calls", "tool_call_id", "function_call"} {
			if _, ok := msg[key]; ok {
				delete(msg, key)
				changed = true
			}
		}
	}
	if changed {
		payload["messages"] = messages
	}
}

func logArrayLen(value interface{}) int {
	return len(codeGenProxySliceFromAny(value))
}

func firstNonEmptyCodegenProxy(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func codeGenProxyMapFromAny(value interface{}) map[string]interface{} {
	switch m := value.(type) {
	case map[string]interface{}:
		return m
	case map[string]string:
		out := make(map[string]interface{}, len(m))
		for k, v := range m {
			out[k] = v
		}
		return out
	default:
		data, err := json.Marshal(value)
		if err != nil || len(data) == 0 || string(data) == "null" {
			return nil
		}
		var out map[string]interface{}
		if err := json.Unmarshal(data, &out); err != nil || len(out) == 0 {
			return nil
		}
		return out
	}
}

func codeGenProxySliceFromAny(value interface{}) []interface{} {
	switch items := value.(type) {
	case nil:
		return nil
	case []interface{}:
		return items
	case []map[string]interface{}:
		out := make([]interface{}, 0, len(items))
		for _, item := range items {
			out = append(out, item)
		}
		return out
	case []map[string]string:
		out := make([]interface{}, 0, len(items))
		for _, item := range items {
			out = append(out, item)
		}
		return out
	default:
		data, err := json.Marshal(value)
		if err != nil || len(data) == 0 || string(data) == "null" {
			return nil
		}
		var out []interface{}
		if err := json.Unmarshal(data, &out); err != nil {
			return nil
		}
		return out
	}
}

func logBool(value interface{}) bool {
	if b, ok := value.(bool); ok {
		return b
	}
	return false
}

func logBoolFromBody(body []byte, key string) bool {
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return false
	}
	return logBool(payload[key])
}

func logScalar(value interface{}) string {
	switch v := value.(type) {
	case nil:
		return "-"
	case string:
		return v
	case float64:
		if v == float64(int64(v)) {
			return fmt.Sprintf("%d", int64(v))
		}
		return fmt.Sprintf("%g", v)
	case bool:
		if v {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprintf("%T", value)
	}
}

func shouldRefreshCodeGenModelAlias(model string) bool {
	if strings.Contains(model, "/") {
		return false
	}
	normalized := normalizeModelNameForMatch(model)
	return strings.HasPrefix(normalized, "qwen")
}

func isQwenFlashModel(model string) bool {
	return strings.Contains(normalizeModelNameForMatch(model), "qwen-flash")
}

func normalizeModelNameForMatch(model string) string {
	model = strings.ToLower(strings.TrimSpace(model))
	model = strings.ReplaceAll(model, "_", "-")
	model = strings.ReplaceAll(model, " ", "-")
	return model
}

func estimateAnthropicCountTokens(payload map[string]interface{}) int {
	total := 0
	for _, key := range []string{"system", "messages", "tools"} {
		total += estimateAnthropicTokenValue(payload[key])
	}
	if total <= 0 {
		total = 1
	}
	return total
}

func estimateAnthropicTokenValue(value interface{}) int {
	switch v := value.(type) {
	case nil:
		return 0
	case string:
		return corelib.EstimateTextTokens(v)
	case []interface{}:
		total := 0
		for _, item := range v {
			total += estimateAnthropicTokenValue(item)
		}
		return total
	case map[string]interface{}:
		total := 0
		for key, child := range v {
			if key == "cache_control" {
				continue
			}
			if s, ok := child.(string); ok {
				total += corelib.EstimateTextTokens(s)
				continue
			}
			total += estimateAnthropicTokenValue(child)
		}
		if total == 0 && len(v) > 0 {
			if data, err := json.Marshal(v); err == nil {
				total = corelib.EstimateTextTokens(string(data))
			}
		}
		return total
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return 0
		}
		return corelib.EstimateTextTokens(string(data))
	}
}

func (s *Server) resolveCodeGenModelAlias(ctx context.Context, upURL, apiKey, clientName, model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return model
	}
	// The Codex-facing alias wins over a provider short name such as Auto.
	if target, ok := s.localModelAliasTarget(model); ok {
		return target
	}
	if strings.Contains(model, "/") {
		return model
	}
	if cached := s.getModelAlias(model); cached != "" {
		return cached
	}
	if !shouldRefreshCodeGenModelAlias(model) {
		return model
	}
	upEndpoint := codeGenProxyModelsEndpoint(upURL, clientName, "openai")
	resp, err := s.getUpstreamClient().DoModels(ctx, upEndpoint, apiKey, clientName)
	if err != nil {
		log.Printf("[codegenproxy] model alias refresh failed model=%q endpoint=%q err=%v", model, upEndpoint, err)
		return model
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Printf("[codegenproxy] model alias refresh unusable model=%q endpoint=%q status=%d err=%v body=%s",
			model, upEndpoint, resp.StatusCode, err, truncateForLog(body, 1024))
		return model
	}
	aliases := buildModelAliasMapFromModelsBody(body)
	s.setModelAliases(aliases)
	if resolved := aliases[strings.ToLower(model)]; resolved != "" {
		log.Printf("[codegenproxy] model alias refreshed model=%q resolved=%q", model, resolved)
		return resolved
	}
	log.Printf("[codegenproxy] model alias not found model=%q available=%s", model, strings.Join(extractModelIDsFromModelsBody(body), ","))
	return model
}

func buildModelAliasMapFromModelsBody(body []byte) map[string]string {
	var raw map[string]interface{}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil
	}
	entries, ok := modelEntries(raw)
	if !ok {
		return nil
	}
	aliases := make(map[string]string, len(entries)*3)
	for _, entry := range entries {
		m, ok := entry.(map[string]interface{})
		if !ok {
			continue
		}
		id := normalizeModelIdentifier(modelField(m, "id"))
		if id == "" {
			id = normalizeModelIdentifier(modelField(m, "name"))
		}
		if id == "" {
			continue
		}
		addModelAlias(aliases, id, id)
		addModelAlias(aliases, modelField(m, "name"), id)
		addModelAlias(aliases, modelField(m, "display_name"), id)
		if slash := strings.LastIndex(id, "/"); slash >= 0 && slash+1 < len(id) {
			addModelAlias(aliases, id[slash+1:], id)
		}
	}
	return aliases
}

func addModelAlias(aliases map[string]string, alias string, id string) {
	alias = strings.TrimSpace(alias)
	id = strings.TrimSpace(id)
	if alias == "" || id == "" {
		return
	}
	key := strings.ToLower(alias)
	if _, exists := aliases[key]; !exists {
		aliases[key] = id
	}
}

func redactLogBody(body []byte) string {
	var value interface{}
	if err := json.Unmarshal(body, &value); err != nil {
		return string(body)
	}
	redactLogValue(value)
	if out, err := json.Marshal(value); err == nil {
		return string(out)
	}
	return string(body)
}

func redactLogValue(value interface{}) {
	switch v := value.(type) {
	case map[string]interface{}:
		for key, child := range v {
			if isSensitiveLogKey(key) {
				v[key] = "[REDACTED]"
				continue
			}
			redactLogValue(child)
		}
	case []interface{}:
		for _, child := range v {
			redactLogValue(child)
		}
	}
}

func isSensitiveLogKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	return normalized == "authorization" ||
		normalized == "api_key" ||
		normalized == "apikey" ||
		normalized == "access_token" ||
		normalized == "refresh_token" ||
		normalized == "token" ||
		normalized == "x-api-key"
}

func normalizeOpenAIModelInBody(body []byte) []byte {
	return replaceOpenAIModelField(body, func(current string, ok bool) (string, bool) {
		if !ok {
			return current, false
		}
		trimmed := normalizeModelIdentifier(current)
		if trimmed == current {
			return current, false
		}
		return trimmed, true
	})
}

func setOpenAIModelInBody(body []byte, model string) []byte {
	model = strings.TrimSpace(model)
	return replaceOpenAIModelField(body, func(current string, ok bool) (string, bool) {
		if ok && current == model {
			return current, false
		}
		return model, true
	})
}

// withClientModel puts the alias back on a chat payload when the request used it.
func withClientModel(body []byte, aliasRewritten bool, clientModel string) []byte {
	if !aliasRewritten || strings.TrimSpace(clientModel) == "" {
		return body
	}
	return setOpenAIModelInBody(body, clientModel)
}

// replaceExistingOpenAIModel rewrites a model field that is already present.
// Chunks without a model are left untouched.
func replaceExistingOpenAIModel(body []byte, model string) []byte {
	model = strings.TrimSpace(model)
	if model == "" {
		return body
	}
	return replaceOpenAIModelField(body, func(current string, ok bool) (string, bool) {
		if !ok || current == model {
			return current, false
		}
		return model, true
	})
}

// writeAliasedChatStream echoes the alias on a streaming chat response.
// Gateways sometimes answer stream=true with one JSON object instead of SSE.
func writeAliasedChatStream(dst io.Writer, src *bufio.Reader, clientModel string) error {
	peek, err := src.Peek(64)
	if err != nil && err != io.EOF && len(peek) == 0 {
		return err
	}
	if bytes.HasPrefix(bytes.TrimSpace(peek), []byte("{")) {
		body, rerr := io.ReadAll(io.LimitReader(src, 10*1024*1024))
		if rerr != nil {
			return rerr
		}
		_, werr := dst.Write(withClientModel(body, true, clientModel))
		return werr
	}
	return rewriteOpenAIChatStreamModel(dst, src, clientModel)
}

// rewriteOpenAIChatStreamModel copies an OpenAI SSE body and replaces the
// top-level model on data lines with the client-facing alias.
func rewriteOpenAIChatStreamModel(dst io.Writer, src io.Reader, clientModel string) error {
	flusher, _ := dst.(http.Flusher)
	reader := bufio.NewReaderSize(src, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			if _, werr := dst.Write(rewriteSSEDataModel(line, clientModel)); werr != nil {
				return werr
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func rewriteSSEDataModel(line []byte, clientModel string) []byte {
	trimmed := bytes.TrimSpace(line)
	const prefix = "data:"
	if !bytes.HasPrefix(trimmed, []byte(prefix)) {
		return line
	}
	payload := bytes.TrimSpace(trimmed[len(prefix):])
	if len(payload) == 0 || payload[0] != '{' {
		return line
	}
	updated := replaceExistingOpenAIModel(payload, clientModel)
	if bytes.Equal(updated, payload) {
		return line
	}
	newline := []byte("\n")
	if bytes.HasSuffix(line, []byte("\r\n")) {
		newline = []byte("\r\n")
	}
	out := make([]byte, 0, len("data: ")+len(updated)+len(newline))
	out = append(out, "data: "...)
	out = append(out, updated...)
	out = append(out, newline...)
	return out
}

// replaceOpenAIModelField rewrites the top-level model when next asks it to.
// Unchanged bodies are returned as-is. Numbers stay decimal text and "<" is
// left literal so a model swap does not reshape the rest of the request.
func replaceOpenAIModelField(body []byte, next func(current string, ok bool) (string, bool)) []byte {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var payload map[string]interface{}
	if err := dec.Decode(&payload); err != nil || payload == nil {
		return body
	}
	var extra interface{}
	if err := dec.Decode(&extra); err != io.EOF {
		return body
	}
	current, ok := payload["model"].(string)
	replacement, write := next(current, ok)
	if !write || (ok && replacement == current) {
		return body
	}
	payload["model"] = replacement
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return body
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

func normalizeModelIdentifier(model string) string {
	return strings.TrimSpace(model)
}

func (s *Server) includeLocalModelAlias(body []byte, protocol string) []byte {
	alias := strings.TrimSpace(s.localModelAliasName())
	if alias == "" || len(body) == 0 {
		return body
	}
	var raw map[string]interface{}
	if err := json.Unmarshal(body, &raw); err != nil {
		return body
	}
	entries, ok := modelEntries(raw)
	if !ok {
		return body
	}
	for _, entry := range entries {
		m, ok := entry.(map[string]interface{})
		if !ok {
			continue
		}
		if sameModelID(modelField(m, "id"), alias) {
			return body
		}
	}
	var synthetic map[string]interface{}
	if err := json.Unmarshal(localModelAliasObject(alias, protocol), &synthetic); err != nil {
		return body
	}
	listed := make([]interface{}, 0, len(entries)+1)
	listed = append(listed, synthetic)
	listed = append(listed, entries...)
	raw["data"] = listed
	out, err := json.Marshal(raw)
	if err != nil {
		return body
	}
	return out
}

func localModelAliasObject(alias, protocol string) []byte {
	if protocol == "anthropic" {
		data, _ := json.Marshal(normalizeAnthropicModelMap(map[string]interface{}{
			"id":           alias,
			"display_name": alias,
		}))
		return data
	}
	data, _ := json.Marshal(map[string]interface{}{
		"id":       alias,
		"object":   "model",
		"created":  0,
		"owned_by": "codexproxy",
	})
	return data
}

func normalizeModelsResponse(body []byte, protocol string) ([]byte, error) {
	var raw map[string]interface{}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	entries, ok := modelEntries(raw)
	if !ok {
		return body, nil
	}
	if protocol == "anthropic" {
		return json.Marshal(map[string]interface{}{"data": normalizeAnthropicModels(entries)})
	}
	out := make(map[string]interface{}, len(raw)+1)
	for k, v := range raw {
		out[k] = v
	}
	out["object"] = "list"
	out["data"] = normalizeOpenAIModels(entries)
	delete(out, "models")
	return json.Marshal(out)
}

func normalizeSingleModelResponse(body []byte, protocol, modelID string) ([]byte, error) {
	var raw map[string]interface{}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	entries, ok := modelEntries(raw)
	if !ok {
		id := normalizeModelIdentifier(modelField(raw, "id", "name"))
		if sameModelID(id, modelID) {
			return normalizeSingleModelMap(raw, protocol), nil
		}
		return nil, nil
	}
	for _, entry := range entries {
		m, ok := entry.(map[string]interface{})
		if !ok {
			continue
		}
		id := normalizeModelIdentifier(modelField(m, "id", "name"))
		name := normalizeModelIdentifier(modelField(m, "name", "display_name"))
		if sameModelID(id, modelID) || sameModelID(name, modelID) {
			return normalizeSingleModelMap(m, protocol), nil
		}
	}
	return nil, nil
}

func normalizeSingleModelMap(m map[string]interface{}, protocol string) []byte {
	if protocol == "anthropic" {
		out := normalizeAnthropicModelMap(m)
		data, _ := json.Marshal(out)
		return data
	}
	id := normalizeModelIdentifier(modelField(m, "id", "name"))
	out := map[string]interface{}{
		"id":       id,
		"object":   "model",
		"created":  0,
		"owned_by": modelField(m, "provider"),
	}
	data, _ := json.Marshal(out)
	return data
}

func sameModelID(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	return a != "" && strings.EqualFold(a, b)
}

func modelEntries(raw map[string]interface{}) ([]interface{}, bool) {
	if data, ok := raw["data"].([]interface{}); ok {
		return data, true
	}
	if models, ok := raw["models"].([]interface{}); ok {
		return models, true
	}
	return nil, false
}

func normalizeOpenAIModels(entries []interface{}) []map[string]interface{} {
	models := make([]map[string]interface{}, 0, len(entries))
	for _, entry := range entries {
		m, ok := entry.(map[string]interface{})
		if !ok {
			continue
		}
		id := normalizeModelIdentifier(modelField(m, "id", "name"))
		if id == "" {
			continue
		}
		models = append(models, map[string]interface{}{
			"id":       id,
			"object":   "model",
			"created":  0,
			"owned_by": modelField(m, "provider"),
		})
	}
	return models
}

func normalizeAnthropicModels(entries []interface{}) []map[string]interface{} {
	models := make([]map[string]interface{}, 0, len(entries))
	for _, entry := range entries {
		m, ok := entry.(map[string]interface{})
		if !ok {
			continue
		}
		id := normalizeModelIdentifier(modelField(m, "id", "name"))
		if id == "" {
			continue
		}
		models = append(models, normalizeAnthropicModelMap(m))
	}
	return models
}

func normalizeAnthropicModelMap(m map[string]interface{}) map[string]interface{} {
	id := normalizeModelIdentifier(modelField(m, "id", "name"))
	display := modelField(m, "display_name", "name")
	if display == "" {
		display = id
	}
	return map[string]interface{}{
		"id":               id,
		"display_name":     display,
		"type":             "model",
		"created_at":       "1970-01-01T00:00:00Z",
		"max_input_tokens": 200000,
		"max_tokens":       codeGenQwenFlashMaxTokens,
		"capabilities": map[string]interface{}{
			"input_modalities":  []string{"text"},
			"output_modalities": []string{"text"},
			"thinking": map[string]interface{}{
				"supported": false,
				"types": map[string]interface{}{
					"enabled":  map[string]interface{}{"supported": false},
					"adaptive": map[string]interface{}{"supported": false},
				},
			},
		},
	}
}

func modelField(m map[string]interface{}, keys ...string) string {
	for _, key := range keys {
		if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
