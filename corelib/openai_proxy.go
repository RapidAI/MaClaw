package corelib

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// OpenAIProxyConfig holds the upstream LLM configuration for the proxy.
type OpenAIProxyConfig struct {
	URL       string // upstream base URL (e.g. "https://open.bigmodel.cn/api/anthropic")
	Key       string // upstream API key
	Model     string // model name to use
	Protocol  string // "" or "openai" or "anthropic"
	WireAPI   string // "" or "chat" or "responses" or "responses-ws"
	AgentType string // optional User-Agent/client identity
	AuthType  string // optional auth kind from provider config
	// ThinkingMode and ReasoningEffort are copied from the selected LLM config
	// so the proxy cannot bypass the user's global reasoning preference.
	ThinkingMode    string
	ReasoningEffort string
	// UsageCallback receives successful request token usage for local accounting.
	UsageCallback func(OpenAIProxyUsage)
	// UsageCallbackSync runs UsageCallback on the request path. The default
	// async mode keeps skill proxy responses independent from statistics I/O.
	UsageCallbackSync bool
	// Upstream is the AI assistant's resolved request config. When set, the
	// proxy forwards with that snapshot instead of rebuilding a partial one
	// from the scalar fields above.
	Upstream MaclawLLMConfig
	// DecorateUpstream adds the provider headers the AI assistant client adds
	// (account identity, OAuth markers, Hub workload hints). Nil leaves the
	// built-in Authorization and User-Agent unchanged.
	DecorateUpstream func(*http.Request, MaclawLLMConfig)
	// BaseTransport is the outbound round tripper. The GUI sets the same
	// proxy-aware pool the AI assistant uses. Nil keeps http.DefaultTransport.
	BaseTransport http.RoundTripper
}

// OpenAIProxyConfigFromLLM copies the assistant's resolved request config onto
// a skill proxy. Scalar fields stay filled for validation and logs; Upstream
// keeps the account and provider identity those fields cannot express.
func OpenAIProxyConfigFromLLM(cfg MaclawLLMConfig) OpenAIProxyConfig {
	return OpenAIProxyConfig{
		URL:             cfg.URL,
		Key:             cfg.Key,
		Model:           cfg.Model,
		Protocol:        cfg.Protocol,
		WireAPI:         cfg.WireAPI,
		AgentType:       cfg.AgentType,
		AuthType:        cfg.AuthType,
		ThinkingMode:    cfg.ThinkingMode,
		ReasoningEffort: cfg.ReasoningEffort,
		Upstream:        cfg,
	}
}

// OpenAIProxyUsage is the token usage observed by the skill-local OpenAI proxy.
type OpenAIProxyUsage struct {
	InputTokens       int
	OutputTokens      int
	CachedInputTokens int
	CacheWriteTokens  int
	Estimated         bool
}

// OpenAIProxy is a local HTTP proxy that provides an OpenAI-compatible
// /v1/chat/completions endpoint, forwarding requests to the configured
// upstream LLM provider with protocol conversion as needed.
type OpenAIProxy struct {
	config   OpenAIProxyConfig
	server   *http.Server
	listener net.Listener
	port     int
	client   *http.Client
}

// NewOpenAIProxy creates a new proxy instance with the given config.
func NewOpenAIProxy(cfg OpenAIProxyConfig) *OpenAIProxy {
	timeout := time.Duration(DefaultLLMTimeoutSec) * time.Second
	if cfg.Upstream.TimeoutSec > 0 {
		timeout = time.Duration(cfg.Upstream.EffectiveTimeoutSec()) * time.Second
	}
	client := &http.Client{Timeout: timeout, Transport: cfg.outboundTransport()}
	return &OpenAIProxy{
		config: cfg,
		client: client,
	}
}

func (cfg OpenAIProxyConfig) outboundTransport() http.RoundTripper {
	base := cfg.BaseTransport
	if cfg.DecorateUpstream == nil {
		return base
	}
	return openAIProxyHeaderTransport{
		base:     base,
		cfg:      cfg.resolvedLLMConfig(),
		decorate: cfg.DecorateUpstream,
	}
}

// openAIProxyHeaderTransport stamps assistant-client headers onto the
// upstream request after the SDK has built it.
type openAIProxyHeaderTransport struct {
	base     http.RoundTripper
	cfg      MaclawLLMConfig
	decorate func(*http.Request, MaclawLLMConfig)
}

func (t openAIProxyHeaderTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("openai proxy: nil upstream request")
	}
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	if t.decorate != nil {
		// RoundTrip must not mutate the caller's request. The SDK may reuse
		// the header map after the call returns.
		req = req.Clone(req.Context())
		t.decorate(req, t.cfg)
	}
	return base.RoundTrip(req)
}

// ValidateOpenAIProxyUpstreamConfig reports whether a skill-local proxy can
// safely start with the resolved upstream provider. Remote authenticated
// providers need a usable key/token; explicit no-auth or loopback providers are
// allowed for local model servers.
func ValidateOpenAIProxyUpstreamConfig(cfg OpenAIProxyConfig) error {
	resolved := cfg.resolvedLLMConfig()
	if strings.TrimSpace(resolved.URL) == "" || strings.TrimSpace(resolved.Model) == "" {
		return fmt.Errorf("no LLM provider URL/model is configured")
	}
	if strings.TrimSpace(resolved.Key) != "" {
		return nil
	}
	authType := strings.ToLower(strings.TrimSpace(resolved.AuthType))
	if authType == "none" {
		return nil
	}
	if isLoopbackOpenAIProxyURL(resolved.URL) {
		return nil
	}
	switch authType {
	case "oauth", "sso", "api_key", "bearer":
		return fmt.Errorf("selected LLM provider requires authentication but no API key/token is available")
	}
	return fmt.Errorf("selected remote LLM provider has no API key/token; set auth_type=none only for no-auth local providers")
}

func isLoopbackOpenAIProxyURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// Start binds to a random port on 127.0.0.1 and begins serving.
// Returns the allocated port number or an error.
func (p *OpenAIProxy) Start() (int, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", p.handleChatCompletions)

	var err error
	p.listener, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("openai proxy: listen: %w", err)
	}

	p.port = p.listener.Addr().(*net.TCPAddr).Port
	p.server = &http.Server{Handler: mux}

	resolved := p.maclawLLMConfig()
	log.Printf("[openai-proxy] listening on 127.0.0.1:%d (upstream: %s, protocol: %s, model: %s, provider: %s)",
		p.port, resolved.URL, resolved.Protocol, resolved.Model, resolved.ProviderName)

	go func() {
		if err := p.server.Serve(p.listener); err != nil && err != http.ErrServerClosed {
			log.Printf("[openai-proxy] serve error: %v", err)
		}
	}()

	return p.port, nil
}

// Stop gracefully shuts down the proxy server with a 5-second deadline.
func (p *OpenAIProxy) Stop() error {
	if p.server == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	log.Printf("[openai-proxy] shutting down on port %d", p.port)
	return p.server.Shutdown(ctx)
}

// Port returns the port the proxy is listening on.
func (p *OpenAIProxy) Port() int {
	return p.port
}

// NeedsOpenAIProxy determines if a skill needs the local OpenAI proxy.
// Returns true if required_env contains OPENAI_API_KEY and the user
// has not provided OPENAI_API_KEY via extra_env.
func NeedsOpenAIProxy(requiredEnv []string, extraEnv map[string]string) bool {
	if !declaresOpenAIAPIKey(requiredEnv) {
		return false
	}

	return !hasUserProvidedOpenAIAPIKey(extraEnv)
}

// NeedsOpenAIProxyAuto decides whether to start the local OpenAI proxy for a
// skill run. The policy is default-on: the proxy starts unless
//
//  1. the skill explicitly declares no_llm_api (noLLMAPI=true),
//  2. every OpenAI var the skill declares is already satisfied by the
//     caller's extraEnv or the process environment, or
//  3. nothing is declared and the caller supplied the complete OpenAI
//     surface, or the process environment already has a valid OPENAI_API_KEY
//     (the stale "sk-maclaw-local-proxy" sentinel does not count).
//
// Satisfaction is per variable: a partial user supply (a base URL without a
// key, or a key without a base URL) keeps the proxy on, because the missing
// half is exactly what the proxy provides. Starting the proxy is cheap (a
// local listener); not starting it is expensive (the skill fails for lack of
// an API key). Static source scanning cannot reliably determine whether a
// script reads OPENAI_API_KEY at runtime (library-internal reads, dotenv
// loaders, arbitrary file layouts), so the former three-layer detection scan
// no longer gates the decision — it is kept only as a diagnostic log
// (logOpenAIProxyDiagnostics).
func NeedsOpenAIProxyAuto(requiredEnv []string, extraEnv map[string]string, steps []NLSkillStep, skillDir string, noLLMAPI bool) bool {
	// The skill explicitly declares it does not call any LLM API.
	if noLLMAPI {
		return false
	}
	// Declared OpenAI usage: the proxy starts unless every declared var is
	// satisfied. Declared vars are checked before the process-level env so a
	// stale "sk-maclaw-local-proxy" sentinel in os env does not suppress the
	// proxy for skills that genuinely need it.
	explicitUsage := openAIEnvUsage{
		apiKey:  declaresOpenAIAPIKey(requiredEnv) || stepsDeclareOpenAIAPIKey(steps),
		baseURL: declaresOpenAIBaseURL(requiredEnv) || stepsDeclareOpenAIBaseURL(steps),
	}
	if explicitUsage.any() {
		apiKeySatisfied := !explicitUsage.apiKey || hasUserProvidedOpenAIAPIKey(extraEnv) || hasProcessOpenAIAPIKey(extraEnv)
		baseURLSatisfied := !explicitUsage.baseURL || hasUserProvidedOpenAIBaseURL(extraEnv) || processOpenAIBaseURLPresent(extraEnv)
		return !(apiKeySatisfied && baseURLSatisfied)
	}
	// Nothing declared: the caller's own OpenAI configuration wins, so any
	// user-supplied OpenAI var (even a partial one) skips the proxy.
	if hasUserProvidedOpenAIEnv(extraEnv) {
		return false
	}
	// Fast path: the process env already has a valid OPENAI_API_KEY
	// (non stale sentinel).
	if hasProcessOpenAIAPIKey(extraEnv) {
		return false
	}
	// Default: start the proxy. Proxy cost is near zero; skipping it when the
	// skill does need an API key costs a failed run.
	logOpenAIProxyDiagnostics(requiredEnv, steps, skillDir)
	return true
}

// processOpenAIBaseURLPresent reports a process-level OPENAI_BASE_URL that
// the caller did not explicitly override via extraEnv.
func processOpenAIBaseURLPresent(extraEnv map[string]string) bool {
	if _, explicitlyOverridden := lookupExtraEnvName(extraEnv, "OPENAI_BASE_URL"); explicitlyOverridden {
		return false
	}
	return strings.TrimSpace(os.Getenv("OPENAI_BASE_URL")) != ""
}

// logOpenAIProxyDiagnostics records the legacy three-layer detection results
// (explicit declaration, step-command reference, script-file reference) for
// debugging. The scan no longer influences the start/skip decision.
func logOpenAIProxyDiagnostics(requiredEnv []string, steps []NLSkillStep, skillDir string) {
	explicit := declaresOpenAIAPIKey(requiredEnv) || declaresOpenAIBaseURL(requiredEnv) ||
		stepsDeclareOpenAIAPIKey(steps) || stepsDeclareOpenAIBaseURL(steps)
	var commandRef openAIEnvUsage
	for _, step := range steps {
		if !isOpenAIProbeCommandAction(step.Action) {
			continue
		}
		for _, text := range openAIProbeStepTexts(step.Params) {
			commandRef = commandRef.merge(detectOpenAIEnvUsage(text))
		}
	}
	var fileRef openAIEnvUsage
	if skillDir != "" {
		fileRef = scanSkillDirForOpenAIEnvUsage(skillDir)
	}
	log.Printf("[openai-proxy] diag: default-on start; explicit=%v commandRef=%v fileRef=%v",
		explicit, commandRef.any(), fileRef.any())
}

func declaresOpenAIAPIKey(requiredEnv []string) bool {
	for _, env := range requiredEnv {
		if isOpenAIAPIKeyEnvName(env) {
			return true
		}
	}
	return false
}

func stepsDeclareOpenAIAPIKey(steps []NLSkillStep) bool {
	for _, step := range steps {
		for _, env := range stepRequiredEnvNames(step.Params) {
			if isOpenAIAPIKeyEnvName(env) {
				return true
			}
		}
	}
	return false
}

func declaresOpenAIBaseURL(requiredEnv []string) bool {
	for _, env := range requiredEnv {
		if isOpenAIBaseURLEnvName(env) {
			return true
		}
	}
	return false
}

func stepsDeclareOpenAIBaseURL(steps []NLSkillStep) bool {
	for _, step := range steps {
		for _, env := range stepRequiredEnvNames(step.Params) {
			if isOpenAIBaseURLEnvName(env) {
				return true
			}
		}
	}
	return false
}

func isOpenAIAPIKeyEnvName(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), "OPENAI_API_KEY")
}

func isOpenAIBaseURLEnvName(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), "OPENAI_BASE_URL")
}

func stepRequiredEnvNames(params map[string]interface{}) []string {
	for _, key := range []string{"required_env", "requires_env", "required_environment"} {
		if raw, ok := params[key]; ok {
			return stringListFromAny(raw)
		}
	}
	return nil
}

func stringListFromAny(raw interface{}) []string {
	var result []string
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value != "" {
			result = append(result, value)
		}
	}
	switch v := raw.(type) {
	case []interface{}:
		for _, item := range v {
			add(fmt.Sprintf("%v", item))
		}
	case []string:
		for _, item := range v {
			add(item)
		}
	case string:
		for _, item := range strings.Split(v, ",") {
			add(item)
		}
	}
	return result
}

func isOpenAIProbeCommandAction(action string) bool {
	action = strings.ToLower(strings.TrimSpace(action))
	action = strings.ReplaceAll(action, "-", "_")
	action = strings.ReplaceAll(action, " ", "_")
	switch action {
	case "", "bash", "run", "exec", "execute", "command", "shell", "sh", "cmd", "script",
		"python", "python3", "node", "js", "javascript", "powershell", "pwsh":
		return true
	default:
		return false
	}
}

func openAIProbeStepTexts(params map[string]interface{}) []string {
	var texts []string
	for _, key := range []string{"command", "cmd", "run", "script", "shell_command", "code", "source"} {
		if text, ok := params[key].(string); ok && strings.TrimSpace(text) != "" {
			texts = append(texts, text)
		}
	}
	return texts
}

type openAIEnvUsage struct {
	apiKey  bool
	baseURL bool
}

func (u openAIEnvUsage) any() bool {
	return u.apiKey || u.baseURL
}

func (u openAIEnvUsage) merge(other openAIEnvUsage) openAIEnvUsage {
	u.apiKey = u.apiKey || other.apiKey
	u.baseURL = u.baseURL || other.baseURL
	return u
}

// hasUserProvidedOpenAIEnv checks if the user has provided OPENAI_API_KEY
// or OPENAI_BASE_URL via extraEnv with non-empty values.
func hasUserProvidedOpenAIEnv(extraEnv map[string]string) bool {
	return hasUserProvidedOpenAIAPIKey(extraEnv) || hasUserProvidedOpenAIBaseURL(extraEnv)
}

func hasUserProvidedOpenAIAPIKey(extraEnv map[string]string) bool {
	if v, ok := lookupExtraEnvName(extraEnv, "OPENAI_API_KEY"); ok && strings.TrimSpace(v) != "" {
		return true
	}
	return false
}

func hasUserProvidedOpenAIBaseURL(extraEnv map[string]string) bool {
	if v, ok := lookupExtraEnvName(extraEnv, "OPENAI_BASE_URL"); ok && strings.TrimSpace(v) != "" {
		return true
	}
	return false
}

func hasProcessOpenAIAPIKey(extraEnv map[string]string) bool {
	if _, explicitlyOverridden := lookupExtraEnvName(extraEnv, "OPENAI_API_KEY"); explicitlyOverridden {
		return false
	}
	v := os.Getenv("OPENAI_API_KEY")
	if v == "" {
		return false
	}
	if v == "sk-maclaw-local-proxy" {
		log.Printf("[openai-proxy] ignoring stale process env OPENAI_API_KEY=sk-maclaw-local-proxy")
		return false
	}
	return true
}

func lookupExtraEnvName(extraEnv map[string]string, name string) (string, bool) {
	for key, value := range extraEnv {
		if strings.EqualFold(strings.TrimSpace(key), name) {
			return value, true
		}
	}
	return "", false
}

// containsOpenAIEnvRef checks if text contains references to OpenAI env vars.
func containsOpenAIEnvRef(text string) bool {
	return detectOpenAIEnvUsage(text).any()
}

func detectOpenAIEnvUsage(text string) openAIEnvUsage {
	upper := strings.ToUpper(text)
	return openAIEnvUsage{
		apiKey:  strings.Contains(upper, "OPENAI_API_KEY"),
		baseURL: strings.Contains(upper, "OPENAI_BASE_URL"),
	}
}

// scriptExtensions are file extensions that may contain env var references.
var scriptExtensions = map[string]bool{
	".py": true, ".js": true, ".ts": true, ".sh": true,
	".rb": true, ".pl": true, ".php": true, ".go": true,
}

// scanSkillDirForOpenAIEnv scans script files in skillDir for OPENAI_API_KEY
// or OPENAI_BASE_URL references. Scans the top-level directory and one level
// of common subdirectories (scripts/, src/, lib/). Safety limits: max 30 files,
// max 64KB each.
func scanSkillDirForOpenAIEnv(skillDir string) bool {
	return scanSkillDirForOpenAIEnvUsage(skillDir).any()
}

func scanSkillDirForOpenAIEnvUsage(skillDir string) openAIEnvUsage {
	// Directories to scan: top-level + common script subdirectories
	dirsToScan := []string{skillDir}
	for _, sub := range []string{"scripts", "src", "lib"} {
		subDir := filepath.Join(skillDir, sub)
		if info, err := os.Stat(subDir); err == nil && info.IsDir() {
			dirsToScan = append(dirsToScan, subDir)
		}
	}

	scanned := 0
	var usage openAIEnvUsage
	for _, dir := range dirsToScan {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(entry.Name()))
			if !scriptExtensions[ext] {
				continue
			}
			scanned++
			if scanned > 30 {
				return usage // safety limit
			}

			info, err := entry.Info()
			if err != nil || info.Size() > 64*1024 {
				continue // skip large files
			}

			data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				continue
			}
			usage = usage.merge(detectOpenAIEnvUsage(string(data)))
		}
	}
	return usage
}

// routeProtocol determines which upstream protocol to use based on config.
// Returns "anthropic", "responses", or "openai" (default).
func (p *OpenAIProxy) routeProtocol() string {
	cfg := p.maclawLLMConfig()
	if strings.EqualFold(cfg.Protocol, "anthropic") {
		return "anthropic"
	}
	w := strings.ToLower(strings.TrimSpace(cfg.WireAPI))
	if w == "responses" || w == "responses-ws" {
		return "responses"
	}
	return "openai"
}

// handleChatCompletions is the main HTTP handler for the proxy.
// It validates the request path and method, parses the JSON body,
// and routes to the appropriate forward function based on protocol.
func (p *OpenAIProxy) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if isOpenAIProxyResponsesPath(r.URL.Path) {
		p.handleResponses(w, r)
		return
	}

	// 1. Validate path. Accept both OpenAI's canonical /v1 path and the
	// suffix used by simple scripts that append to OPENAI_BASE_URL themselves.
	if !isOpenAIProxyChatCompletionsPath(r.URL.Path) {
		if p.handleModels(w, r) {
			return
		}
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"message": "Not Found",
				"type":    "invalid_request_error",
			},
		})
		return
	}

	// 2. Validate method
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"message": "Method Not Allowed",
				"type":    "invalid_request_error",
			},
		})
		return
	}

	// 3. Read and parse body (limit to 10MB to prevent OOM from malicious input)
	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 10<<20))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"message": fmt.Sprintf("invalid JSON: %s", err.Error()),
				"type":    "invalid_request_error",
			},
		})
		return
	}

	var body map[string]interface{}
	if err := json.Unmarshal(bodyBytes, &body); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"message": fmt.Sprintf("invalid JSON: %s", err.Error()),
				"type":    "invalid_request_error",
			},
		})
		return
	}

	// 4. Route based on protocol
	protocol := p.routeProtocol()
	originalModel, _ := body["model"].(string) // capture before forward mutates body
	var respBody []byte
	var statusCode int
	var forwardErr error

	switch protocol {
	case "anthropic":
		respBody, statusCode, forwardErr = p.forwardAnthropic(r.Context(), body)
	case "responses":
		respBody, statusCode, forwardErr = p.forwardResponses(r.Context(), body)
	default:
		respBody, statusCode, forwardErr = p.forwardOpenAI(r.Context(), body)
	}

	// 5. Handle forward error
	if forwardErr != nil {
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"message": fmt.Sprintf("upstream provider unreachable: %s", forwardErr.Error()),
				"type":    "server_error",
			},
		})
		return
	}

	// 6. Write response
	w.WriteHeader(statusCode)
	w.Write(respBody)
	p.recordUsage(body, respBody, statusCode)

	// 7. Log at debug level
	log.Printf("[openai-proxy] protocol=%s url=%s model=%s status=%d", protocol, p.maclawLLMConfig().URL, originalModel, statusCode)
}

func isOpenAIProxyChatCompletionsPath(path string) bool {
	path = strings.TrimRight(path, "/")
	return path == "/v1/chat/completions" || path == "/chat/completions"
}

func isOpenAIProxyResponsesPath(path string) bool {
	path = strings.TrimRight(path, "/")
	return path == "/v1/responses" || path == "/responses"
}

func (p *OpenAIProxy) handleResponses(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"message": "Method Not Allowed",
				"type":    "invalid_request_error",
			},
		})
		return
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 10<<20))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"message": fmt.Sprintf("invalid JSON: %s", err.Error()),
				"type":    "invalid_request_error",
			},
		})
		return
	}
	var body map[string]interface{}
	if err := json.Unmarshal(bodyBytes, &body); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"message": fmt.Sprintf("invalid JSON: %s", err.Error()),
				"type":    "invalid_request_error",
			},
		})
		return
	}

	var respBody []byte
	var statusCode int
	var forwardErr error
	if p.routeProtocol() == "responses" {
		respBody, statusCode, forwardErr = p.forwardResponsesRaw(r.Context(), body)
	} else {
		chatBody, model, err := openAIProxyResponsesRequestToChat(body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"error": map[string]interface{}{
					"message": "convert responses request: " + err.Error(),
					"type":    "invalid_request_error",
				},
			})
			return
		}
		switch p.routeProtocol() {
		case "anthropic":
			respBody, statusCode, forwardErr = p.forwardAnthropic(r.Context(), chatBody)
		default:
			respBody, statusCode, forwardErr = p.forwardOpenAI(r.Context(), chatBody)
		}
		if forwardErr == nil && statusCode < 400 {
			respBody, forwardErr = openAIProxyChatResponseToResponses(respBody, model)
		}
	}
	if forwardErr != nil {
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"message": fmt.Sprintf("upstream provider unreachable: %s", forwardErr.Error()),
				"type":    "server_error",
			},
		})
		return
	}
	w.WriteHeader(statusCode)
	w.Write(respBody)
	p.recordUsage(body, respBody, statusCode)
}

func (p *OpenAIProxy) recordUsage(reqBody map[string]interface{}, respBody []byte, statusCode int) {
	if p == nil || p.config.UsageCallback == nil || statusCode >= http.StatusBadRequest {
		return
	}
	usage := openAIProxyUsageFromResponse(reqBody, respBody)
	if usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.CachedInputTokens == 0 && usage.CacheWriteTokens == 0 {
		return
	}
	callback := p.config.UsageCallback
	if p.config.UsageCallbackSync {
		callOpenAIProxyUsageCallback(callback, usage)
		return
	}
	go callOpenAIProxyUsageCallback(callback, usage)
}

func callOpenAIProxyUsageCallback(callback func(OpenAIProxyUsage), usage OpenAIProxyUsage) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("[openai-proxy] usage callback panic: %v", rec)
		}
	}()
	callback(usage)
}

func openAIProxyUsageFromResponse(reqBody map[string]interface{}, respBody []byte) OpenAIProxyUsage {
	var payload map[string]interface{}
	if err := json.Unmarshal(respBody, &payload); err != nil {
		return OpenAIProxyUsage{
			InputTokens:  EstimateTextTokens(openAIProxyFlattenText(reqBody)),
			OutputTokens: EstimateTextTokens(string(respBody)),
			Estimated:    true,
		}
	}
	usage := mapFromAny(payload["usage"])
	if usage == nil {
		estimatedInput := EstimateTextTokens(openAIProxyFlattenText(reqBody))
		estimatedOutput := EstimateTextTokens(openAIProxyResponseText(payload))
		return OpenAIProxyUsage{
			InputTokens:  estimatedInput,
			OutputTokens: estimatedOutput,
			Estimated:    estimatedInput > 0 || estimatedOutput > 0,
		}
	}
	fields := ParseLLMUsageFields(usage)
	out := OpenAIProxyUsage{
		InputTokens:       int(fields.Input),
		OutputTokens:      int(fields.Output),
		CachedInputTokens: int(fields.Cached),
		CacheWriteTokens:  int(fields.Written),
	}
	if !fields.InputObserved {
		estimatedInput := EstimateTextTokens(openAIProxyFlattenText(reqBody))
		out.InputTokens = estimatedInput
		out.Estimated = estimatedInput > 0
	}
	if !fields.OutputObserved {
		estimatedOutput := EstimateTextTokens(openAIProxyResponseText(payload))
		out.OutputTokens = estimatedOutput
		out.Estimated = out.Estimated || estimatedOutput > 0
	}
	return out
}

func openAIProxyFlattenText(v interface{}) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case []interface{}:
		parts := make([]string, 0, len(val))
		for _, item := range val {
			parts = append(parts, openAIProxyFlattenText(item))
		}
		return strings.Join(parts, " ")
	case map[string]interface{}:
		parts := make([]string, 0, len(val))
		for _, key := range []string{"messages", "input", "instructions", "tools", "tool_choice", "response_format", "text", "content", "output", "arguments", "name", "description", "function", "parameters", "schema"} {
			parts = append(parts, openAIProxyFlattenText(val[key]))
		}
		joined := strings.Join(parts, " ")
		if strings.TrimSpace(joined) == "" {
			data, _ := json.Marshal(val)
			return string(data)
		}
		return joined
	default:
		data, _ := json.Marshal(v)
		return string(data)
	}
}

func openAIProxyResponseText(payload map[string]interface{}) string {
	if payload == nil {
		return ""
	}
	var parts []string
	for _, choice := range openAICompatForwardSlice(payload["choices"]) {
		m := mapFromAny(choice)
		if m == nil {
			continue
		}
		if message := mapFromAny(m["message"]); message != nil {
			parts = append(parts, openAIProxyFlattenText(message["content"]))
			parts = append(parts, openAIProxyFlattenText(message["tool_calls"]))
			parts = append(parts, openAIProxyFlattenText(message["function_call"]))
		}
		parts = append(parts, openAIProxyFlattenText(m["text"]))
	}
	parts = append(parts, openAIProxyFlattenText(payload["output"]))
	return strings.Join(parts, " ")
}

func (p *OpenAIProxy) handleModels(w http.ResponseWriter, r *http.Request) bool {
	path := strings.TrimRight(r.URL.Path, "/")
	if path != "/v1/models" && path != "/models" && !strings.HasPrefix(path, "/v1/models/") && !strings.HasPrefix(path, "/models/") {
		return false
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"message": "Method Not Allowed",
				"type":    "invalid_request_error",
			},
		})
		return true
	}
	model := strings.TrimSpace(p.maclawLLMConfig().Model)
	if model == "" {
		model = "maclaw-local-proxy"
	}
	if strings.HasPrefix(path, "/v1/models/") || strings.HasPrefix(path, "/models/") {
		requested := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(path, "/v1/models/"), "/models/"))
		if requested != "" {
			model = requested
		}
		json.NewEncoder(w).Encode(openAIProxyModelObject(model))
		return true
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"object": "list",
		"data":   []interface{}{openAIProxyModelObject(model)},
	})
	return true
}

func openAIProxyModelObject(model string) map[string]interface{} {
	return map[string]interface{}{
		"id":       model,
		"object":   "model",
		"created":  int64(0),
		"owned_by": "maclaw-local-proxy",
	}
}

// forwardOpenAI forwards the request directly to an OpenAI-compatible upstream.
// It replaces the model field, forces stream: false, and forwards the response as-is.
func (p *OpenAIProxy) forwardOpenAI(ctx context.Context, body map[string]interface{}) ([]byte, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// Work on a shallow copy to avoid mutating the caller's map
	fwd := make(map[string]interface{}, len(body))
	for k, v := range body {
		fwd[k] = v
	}

	cfg := p.openAIWireConfig()
	respBody, statusCode, err := ForwardOpenAICompatRequest(ctx, cfg, fwd, p.client, "")
	if err != nil && openAICompatSDKError(err) != nil {
		respBody = normalizeOpenAIProxyErrorBody(respBody)
		return respBody, statusCode, nil
	}
	return respBody, statusCode, err
}

func normalizeOpenAIProxyErrorBody(body []byte) []byte {
	var payload map[string]interface{}
	if len(body) == 0 || json.Unmarshal(body, &payload) != nil {
		return body
	}
	if _, ok := payload["error"]; ok {
		return body
	}
	message, _ := payload["message"].(string)
	if strings.TrimSpace(message) == "" {
		return body
	}
	errType, _ := payload["type"].(string)
	if strings.TrimSpace(errType) == "" {
		errType = "server_error"
	}
	normalized, err := json.Marshal(map[string]interface{}{
		"error": map[string]interface{}{
			"message": message,
			"type":    errType,
		},
	})
	if err != nil {
		return body
	}
	return normalized
}

// openaiToAnthropic converts an OpenAI Chat Completions request body
// to an Anthropic Messages API request body.
func openaiToAnthropic(body map[string]interface{}, model string) map[string]interface{} {
	body = cloneOpenAICompatBody(body)
	// Chat sanitizing rewrites an enabled thinking block and drops budget_tokens.
	// That field is Anthropic-only, so keep the number already on the body:
	// a caller JSON value, or the budget an earlier Anthropic reasoning pass wrote.
	var callerBudget int
	callerBudgetOK := false
	if thinking := mapFromAny(body["thinking"]); thinking != nil {
		callerBudget, callerBudgetOK = anthropicTokenCount(thinking["budget_tokens"])
	}
	sanitizeOpenAICompatForwardBodyWithOptions(MaclawLLMConfig{}, body, false, false)

	anthropicReq := map[string]interface{}{
		"model":  model,
		"stream": false,
	}

	// Anthropic has one output field. A caller who set max_tokens keeps that
	// value, including 0. When that name is absent, max_completion_tokens is
	// the same budget under the newer OpenAI name and must not be replaced
	// by the 4096/8192 default. The default remains only for a body that
	// named neither budget.
	if mt, ok := body["max_tokens"]; ok && mt != nil {
		anthropicReq["max_tokens"] = mt
	} else if mt, ok := body["max_completion_tokens"]; ok && mt != nil {
		anthropicReq["max_tokens"] = mt
	} else if len(openAICompatForwardSlice(body["tools"])) > 0 {
		anthropicReq["max_tokens"] = 8192
	} else {
		anthropicReq["max_tokens"] = 4096
	}

	messages := openAICompatForwardMessageSlice(body["messages"])
	// DeepSeek's Anthropic endpoint requires content[].thinking on replayed
	// assistant turns. Tool-call id recovery is best-effort and fails on long
	// agent loops (HTTP 400). Pass the blocks back instead of relying on it.
	passBackThinking := deepSeekAnthropicPassBackFromRequest(model, body)
	// Disabled DeepSeek thinking must not replay old thinking blocks. The API
	// rejects that history the same way a missing block is rejected while on.
	dropThinking := IsDeepSeekThinkingModeModel(MaclawLLMConfig{Model: model}) && !passBackThinking
	converted := convertOpenAIToAnthropicMessages(messages, passBackThinking, dropThinking)
	if converted.SystemText != "" {
		anthropicReq["system"] = converted.SystemText
	}
	if converted.Messages == nil {
		converted.Messages = []interface{}{}
	}
	anthropicReq["messages"] = converted.Messages
	if tools := openAICompatForwardSlice(body["tools"]); len(tools) > 0 {
		anthropicReq["tools"] = convertAnthropicToolsAny(tools)
	}
	if thinking := mapFromAny(body["thinking"]); thinking != nil && strings.EqualFold(strings.TrimSpace(fmt.Sprint(thinking["type"])), "enabled") {
		// Forwarded requests that select the Anthropic protocol need the native
		// extended-thinking block too. The plain converter has no access to a
		// provider config, so carry through the already-normalized intent here.
		// JSON numbers arrive as float64. The later fit only lowers a budget
		// of at least 1024, so a smaller budget that already meets max_tokens
		// still has to be clamped here.
		budget := 4096
		if raw, ok := anthropicTokenCount(thinking["budget_tokens"]); ok && raw > 0 {
			budget = raw
		} else if callerBudgetOK && callerBudget > 0 {
			budget = callerBudget
		}
		anthropicReq["thinking"] = map[string]interface{}{"type": "enabled", "budget_tokens": budget}
		if maxTokens, ok := anthropicTokenCount(anthropicReq["max_tokens"]); ok && maxTokens > 1 && budget >= maxTokens {
			thinkingReq := anthropicReq["thinking"].(map[string]interface{})
			thinkingReq["budget_tokens"] = maxTokens - 1
		}
	}

	return anthropicReq
}

func convertAnthropicToolsAny(tools []interface{}) []map[string]interface{} {
	typed := make([]map[string]interface{}, 0, len(tools))
	for _, item := range tools {
		if m := mapFromAny(item); m != nil {
			typed = append(typed, m)
		}
	}
	return convertAnthropicTools(typed)
}

type anthropicConvertedMessages struct {
	SystemText string
	Messages   []interface{}
}

func deepSeekAnthropicPassBackFromRequest(model string, body map[string]interface{}) bool {
	if !DeepSeekAnthropicThinkingPassback(MaclawLLMConfig{Model: model}) {
		return false
	}
	return !thinkingTypeDisabled(body)
}

func convertOpenAIToAnthropicMessages(messages []interface{}, passBackThinking, dropThinking bool) anthropicConvertedMessages {
	var result anthropicConvertedMessages
	for _, m := range messages {
		mm := mapFromAny(m)
		if mm == nil {
			continue
		}
		role, _ := mm["role"].(string)
		switch role {
		case "system", "developer":
			if content := openAICompatForwardTextContent(mm["content"]); content != "" {
				if result.SystemText != "" {
					result.SystemText += "\n"
				}
				result.SystemText += content
			}
		case "assistant":
			blocks := openAIAssistantToAnthropicBlocks(mm, passBackThinking, dropThinking)
			if len(blocks) > 0 {
				result.Messages = append(result.Messages, map[string]interface{}{"role": "assistant", "content": blocks})
			}
		case "tool":
			callID, _ := mm["tool_call_id"].(string)
			content := stringifyOpenAICompatForwardToolOutput(mm["content"])
			block := map[string]interface{}{"type": "tool_result", "tool_use_id": callID, "content": content}
			if len(result.Messages) > 0 {
				if last, ok := result.Messages[len(result.Messages)-1].(map[string]interface{}); ok {
					if role, _ := last["role"].(string); role == "user" {
						if blocks, ok := last["content"].([]interface{}); ok && len(blocks) > 0 {
							if first, ok := blocks[0].(map[string]interface{}); ok && first["type"] == "tool_result" {
								last["content"] = append(blocks, block)
								continue
							}
						}
					}
				}
			}
			result.Messages = append(result.Messages, map[string]interface{}{"role": "user", "content": []interface{}{block}})
		default:
			if blocks, ok := convertOpenAIUserContentToAnthropicBlocks(mm["content"]); ok {
				result.Messages = append(result.Messages, map[string]interface{}{"role": role, "content": blocks})
				continue
			}
			result.Messages = append(result.Messages, map[string]interface{}{"role": role, "content": mm["content"]})
		}
	}
	return result
}

// convertOpenAIUserContentToAnthropicBlocks converts an OpenAI-style user
// content array containing images into Anthropic content blocks. Anthropic
// rejects OpenAI's image_url block shape, so images must become
// {"type":"image","source":...} before the upstream request is sent.
func convertOpenAIUserContentToAnthropicBlocks(raw interface{}) ([]interface{}, bool) {
	items := openAICompatForwardSlice(raw)
	if len(items) == 0 {
		return nil, false
	}
	hasImage := false
	out := make([]interface{}, 0, len(items))
	for _, item := range items {
		block := mapFromAny(item)
		if block == nil {
			return nil, false
		}
		switch strings.ToLower(strings.TrimSpace(fmt.Sprint(block["type"]))) {
		case "text", "input_text", "output_text":
			text, _ := block["text"].(string)
			if text == "" {
				if alt, ok := block["content"].(string); ok {
					text = alt
				}
			}
			if strings.TrimSpace(text) == "" {
				continue
			}
			clean := map[string]interface{}{"type": "text", "text": text}
			if cc, ok := block["cache_control"]; ok {
				clean["cache_control"] = cc
			}
			out = append(out, clean)
		case "image":
			source := mapFromAny(block["source"])
			if source == nil {
				return nil, false
			}
			hasImage = true
			clean := map[string]interface{}{"type": "image", "source": source}
			if cc, ok := block["cache_control"]; ok {
				clean["cache_control"] = cc
			}
			out = append(out, clean)
		case "image_url":
			source := openAIProxyImageURLToAnthropicSource(block)
			if source == nil {
				return nil, false
			}
			hasImage = true
			clean := map[string]interface{}{"type": "image", "source": source}
			if cc, ok := block["cache_control"]; ok {
				clean["cache_control"] = cc
			}
			out = append(out, clean)
		default:
			return nil, false
		}
	}
	if !hasImage || len(out) == 0 {
		return nil, false
	}
	return out, true
}

func openAIProxyImageURLToAnthropicSource(block map[string]interface{}) map[string]interface{} {
	u := stringFromMap(block, "url")
	switch iu := block["image_url"].(type) {
	case string:
		u = iu
	default:
		if m := mapFromAny(iu); m != nil {
			if nested := stringFromMap(m, "url"); nested != "" {
				u = nested
			}
		}
	}
	u = strings.TrimSpace(u)
	if u == "" {
		return nil
	}
	if strings.HasPrefix(strings.ToLower(u), "data:") {
		rest := u[len("data:"):]
		idx := strings.Index(rest, ",")
		if idx < 0 {
			return nil
		}
		meta, data := rest[:idx], rest[idx+1:]
		if !strings.HasSuffix(strings.ToLower(meta), ";base64") {
			return nil
		}
		mime := strings.TrimSpace(meta[:len(meta)-len(";base64")])
		if mime == "" {
			mime = "image/png"
		}
		if data == "" {
			return nil
		}
		return map[string]interface{}{"type": "base64", "media_type": mime, "data": data}
	}
	return map[string]interface{}{"type": "url", "url": u}
}

// openAIAssistantToAnthropicBlocks builds one assistant content array.
// Thinking blocks come first. DeepSeek thinking mode requires the thinking
// field on every replayed assistant message once tools are in use, even when
// the text is empty. A missing field is the 400 "content[].thinking must be
// passed back".
func openAIAssistantToAnthropicBlocks(mm map[string]interface{}, passBackThinking, dropThinking bool) []interface{} {
	var thinking []interface{}
	reasoning, hasReasoning := mm["reasoning_content"].(string)
	if !dropThinking {
		thinking, _, _ = splitAssistantThinkingContent(mm["content"])
		if len(thinking) > 0 && thinkingBlocksText(thinking) == "" && hasReasoning && reasoning != "" {
			filled := cloneThinkingBlock(mapFromAny(thinking[0]))
			filled["thinking"] = reasoning
			thinking = []interface{}{filled}
		}
		if len(thinking) == 0 && passBackThinking {
			text := ""
			if hasReasoning {
				text = reasoning
			}
			thinking = []interface{}{map[string]interface{}{"type": "thinking", "thinking": text}}
		}
		if passBackThinking {
			stampThinkingBlockSignature(thinking, mm["thought_signature"])
		}
	}
	var blocks []interface{}
	blocks = append(blocks, thinking...)
	if text := openAICompatForwardTextContent(mm["content"]); text != "" {
		blocks = append(blocks, map[string]interface{}{"type": "text", "text": text})
	}
	for _, tc := range extractOpenAIToolCalls(mm) {
		var input interface{}
		_ = json.Unmarshal([]byte(tc.Arguments), &input)
		if _, ok := input.(map[string]interface{}); !ok {
			input = map[string]interface{}{}
		}
		blocks = append(blocks, map[string]interface{}{"type": "tool_use", "id": tc.ID, "name": tc.Name, "input": input})
	}
	return blocks
}

func stampThinkingBlockSignature(blocks []interface{}, raw interface{}) {
	sig, _ := raw.(string)
	sig = strings.TrimSpace(sig)
	if sig == "" || len(blocks) == 0 {
		return
	}
	first, _ := blocks[0].(map[string]interface{})
	if first == nil {
		return
	}
	if existing, _ := first["signature"].(string); strings.TrimSpace(existing) != "" {
		return
	}
	first["signature"] = sig
}

func convertAnthropicTools(tools []map[string]interface{}) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(tools))
	for _, t := range tools {
		fn := mapFromAny(t["function"])
		if fn == nil && strings.TrimSpace(fmt.Sprint(t["type"])) == "function" {
			fn = t
		}
		if fn == nil {
			continue
		}
		tool := map[string]interface{}{"name": fn["name"]}
		if desc, ok := fn["description"]; ok {
			tool["description"] = desc
		}
		if params, ok := fn["parameters"]; ok && params != nil {
			tool["input_schema"] = params
		} else if schema, ok := fn["input_schema"]; ok && schema != nil {
			tool["input_schema"] = schema
		} else {
			tool["input_schema"] = map[string]interface{}{"type": "object", "properties": map[string]interface{}{}}
		}
		out = append(out, tool)
	}
	return out
}

type openAIToolCallParts struct {
	ID        string
	Name      string
	Arguments string
}

func extractOpenAIToolCalls(mm map[string]interface{}) []openAIToolCallParts {
	raw := mm["tool_calls"]
	items := openAICompatForwardSlice(raw)
	if len(items) == 0 {
		return nil
	}
	out := make([]openAIToolCallParts, 0, len(items))
	for _, item := range items {
		call := mapFromAny(item)
		if call == nil {
			continue
		}
		fn := mapFromAny(call["function"])
		if fn == nil {
			continue
		}
		out = append(out, openAIToolCallParts{
			ID:        stringFromMap(call, "id"),
			Name:      stringFromMap(fn, "name"),
			Arguments: openAIToolCallArgumentsString(fn["arguments"]),
		})
	}
	return out
}

func openAIToolCallArgumentsString(raw interface{}) string {
	switch v := raw.(type) {
	case nil:
		return "{}"
	case string:
		if strings.TrimSpace(v) == "" {
			return "{}"
		}
		return v
	case json.RawMessage:
		if len(v) == 0 || strings.TrimSpace(string(v)) == "" || strings.TrimSpace(string(v)) == "null" {
			return "{}"
		}
		return string(v)
	default:
		data, err := json.Marshal(v)
		if err != nil || len(data) == 0 || strings.TrimSpace(string(data)) == "" || strings.TrimSpace(string(data)) == "null" {
			return "{}"
		}
		return string(data)
	}
}

func mapFromAny(v interface{}) map[string]interface{} {
	switch m := v.(type) {
	case map[string]interface{}:
		return m
	case map[string]string:
		out := make(map[string]interface{}, len(m))
		for k, val := range m {
			out[k] = val
		}
		return out
	default:
		data, err := json.Marshal(v)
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

func stringFromMap(m map[string]interface{}, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

// anthropicToOpenAI converts an Anthropic Messages API response body
// to an OpenAI Chat Completions response body.
func anthropicToOpenAI(resp map[string]interface{}, model string) map[string]interface{} {
	// Extract and concatenate text content blocks
	var contentBuilder strings.Builder
	var reasoningBuilder strings.Builder
	var thoughtSignature string
	sawThinking := false
	var toolCalls []interface{}
	for _, block := range openAICompatForwardSlice(resp["content"]) {
		blockMap := mapFromAny(block)
		if blockMap == nil {
			continue
		}
		blockType, _ := blockMap["type"].(string)
		switch blockType {
		case "text":
			text, _ := blockMap["text"].(string)
			contentBuilder.WriteString(text)
		case "thinking":
			sawThinking = true
			if text, _ := blockMap["thinking"].(string); text != "" {
				reasoningBuilder.WriteString(text)
			} else if text, _ := blockMap["text"].(string); text != "" {
				reasoningBuilder.WriteString(text)
			}
			if thoughtSignature == "" {
				if sig, _ := blockMap["signature"].(string); strings.TrimSpace(sig) != "" {
					thoughtSignature = strings.TrimSpace(sig)
				}
			}
		case "tool_use":
			id, _ := blockMap["id"].(string)
			name, _ := blockMap["name"].(string)
			input := blockMap["input"]
			argsBytes, _ := json.Marshal(input)
			if string(argsBytes) == "null" || len(argsBytes) == 0 {
				argsBytes = []byte("{}")
			}
			if id != "" && name != "" {
				toolCalls = append(toolCalls, map[string]interface{}{
					"id":   id,
					"type": "function",
					"function": map[string]interface{}{
						"name":      name,
						"arguments": string(argsBytes),
					},
				})
			}
		}
	}
	contentText := contentBuilder.String()
	message := map[string]interface{}{
		"role":    "assistant",
		"content": contentText,
	}
	if len(toolCalls) > 0 {
		message["tool_calls"] = toolCalls
	}
	// The next OpenAI-shaped turn has to carry this text so the Anthropic
	// converter can put content[].thinking back on the request.
	if sawThinking {
		message["reasoning_content"] = reasoningBuilder.String()
	}
	if thoughtSignature != "" {
		message["thought_signature"] = thoughtSignature
	}

	// Map stop_reason to finish_reason
	stopReason, _ := resp["stop_reason"].(string)
	var finishReason string
	switch stopReason {
	case "tool_use":
		finishReason = "tool_calls"
	case "end_turn":
		finishReason = "stop"
	case "max_tokens":
		finishReason = "length"
	default:
		finishReason = "stop"
	}

	// Map usage fields
	var promptTokens, completionTokens float64
	if usage := mapFromAny(resp["usage"]); usage != nil {
		promptTokens = float64(numberToInt64(usage["input_tokens"]))
		completionTokens = float64(numberToInt64(usage["output_tokens"]))
	}
	totalTokens := promptTokens + completionTokens

	// Extract ID or use default
	id, _ := resp["id"].(string)
	if id == "" {
		id = "chatcmpl-proxy"
	}

	// Build OpenAI response
	return map[string]interface{}{
		"id":     id,
		"object": "chat.completion",
		"model":  model,
		"choices": []interface{}{
			map[string]interface{}{
				"index":         0,
				"message":       message,
				"finish_reason": finishReason,
			},
		},
		"usage": map[string]interface{}{
			"prompt_tokens":     promptTokens,
			"completion_tokens": completionTokens,
			"total_tokens":      totalTokens,
		},
	}
}

// forwardAnthropic converts OpenAI request to Anthropic format, sends it,
// and converts the response back to OpenAI format.
func (p *OpenAIProxy) forwardAnthropic(ctx context.Context, body map[string]interface{}) ([]byte, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// 1. Convert request to Anthropic format
	cfg := p.maclawLLMConfig()
	ApplyReasoningControls(cfg, body, ReasoningAPIAnthropic)
	anthropicReq := openaiToAnthropic(body, cfg.UpstreamModel())

	respBody, statusCode, err := forwardAnthropicMessageWithSDK(ctx, cfg, anthropicReq, p.client)
	if err != nil {
		if statusCode >= 400 {
			return openAICompatAnthropicUpstreamError(statusCode, respBody)
		}
		return nil, statusCode, err
	}
	if statusCode >= 400 {
		return openAICompatAnthropicUpstreamError(statusCode, respBody)
	}

	// 9. Parse Anthropic response and convert to OpenAI format
	var respMap map[string]interface{}
	if err := json.Unmarshal(respBody, &respMap); err != nil {
		return nil, 0, fmt.Errorf("parse anthropic response: %w", err)
	}

	openaiResp := anthropicToOpenAI(respMap, cfg.UpstreamModel())
	data, err := json.Marshal(openaiResp)
	if err != nil {
		return nil, 0, fmt.Errorf("marshal openai response: %w", err)
	}

	return data, http.StatusOK, nil
}

// forwardResponses converts OpenAI request to Responses API format, sends it,
// and converts the response back to OpenAI format.
func (p *OpenAIProxy) forwardResponses(ctx context.Context, body map[string]interface{}) ([]byte, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// 1. Convert request to Responses API format
	cfg := p.openAIWireConfig()
	fwd := cloneOpenAICompatBody(body)
	sanitizeOpenAICompatForwardBodyForResponses(cfg, fwd)
	responsesReq := openaiToResponses(fwd, cfg.UpstreamModel())
	ApplyReasoningControls(cfg, responsesReq, ReasoningAPIResponses)

	// 2. Marshal to JSON
	jsonBody, err := json.Marshal(responsesReq)
	if err != nil {
		return nil, 0, fmt.Errorf("marshal responses request: %w", err)
	}

	// 3. Construct URL from the same snapshot the chat path forwards.
	upstreamURL := openAIResponsesEndpoint(cfg.URL)

	// 4. Create POST request
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, upstreamURL, bytes.NewReader(jsonBody))
	if err != nil {
		return nil, 0, fmt.Errorf("create request: %w", err)
	}

	// 5. Set headers
	req.Header.Set("Content-Type", "application/json")
	if cfg.Key != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Key)
	}
	req.Header.Set("User-Agent", cfg.UserAgent())
	SetCodeGenClientNameHeaderIfNeededWithName(req, cfg.UserAgent())
	ApplyOpenCodeSessionHeader(req, cfg)

	// 6. Execute request
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	// 7. Read response body
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, fmt.Errorf("read response body: %w", err)
	}

	// 8. On upstream 4xx/5xx: wrap error in OpenAI format
	if resp.StatusCode >= 400 {
		errResp := map[string]interface{}{
			"error": map[string]interface{}{
				"message": fmt.Sprintf("upstream error (HTTP %d): body_len=%d", resp.StatusCode, len(respBody)),
				"type":    "server_error",
			},
		}
		data, _ := json.Marshal(errResp)
		return data, resp.StatusCode, nil
	}

	// 9. Parse Responses API response and convert to OpenAI format
	var respMap map[string]interface{}
	if err := json.Unmarshal(respBody, &respMap); err != nil {
		return nil, 0, fmt.Errorf("parse responses api response: %w", err)
	}

	openaiResp := responsesToOpenAI(respMap, cfg.UpstreamModel())
	data, err := json.Marshal(openaiResp)
	if err != nil {
		return nil, 0, fmt.Errorf("marshal openai response: %w", err)
	}

	return data, http.StatusOK, nil
}

func (p *OpenAIProxy) forwardResponsesRaw(ctx context.Context, body map[string]interface{}) ([]byte, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	fwd := cloneOpenAICompatBody(body)
	cfg := p.openAIWireConfig()
	return ForwardOpenAIResponsesRawRequest(ctx, cfg, fwd, p.client)
}

func ForwardOpenAIResponsesRawRequest(ctx context.Context, cfg MaclawLLMConfig, body map[string]interface{}, client *http.Client) ([]byte, int, error) {
	if client == nil {
		client = http.DefaultClient
	}
	cfg = BindOpenCodeSessionID(ctx, cfg)
	if strings.TrimSpace(cfg.SessionID) == "" && ShouldAttachOpenCodeSession(cfg) {
		cfg.SessionID = StableOpenCodeSessionID(OpenCodeConversationSeed(body))
	}
	fwd := cloneOpenAICompatBody(body)
	if model := strings.TrimSpace(cfg.UpstreamModel()); model != "" {
		fwd["model"] = model
	}
	ApplyReasoningControls(cfg, fwd, ReasoningAPIResponses)
	cfg.applyMemberUpstreamBody(fwd)
	jsonBody, err := json.Marshal(fwd)
	if err != nil {
		return nil, 0, fmt.Errorf("marshal responses request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, openAIResponsesEndpoint(cfg.URL), bytes.NewReader(jsonBody))
	if err != nil {
		return nil, 0, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.Key != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Key)
	}
	req.Header.Set("User-Agent", cfg.UserAgent())
	SetCodeGenClientNameHeaderIfNeededWithName(req, cfg.UserAgent())
	ApplyOpenCodeSessionHeader(req, cfg)
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, fmt.Errorf("read response body: %w", err)
	}
	return respBody, resp.StatusCode, nil
}

func openAIProxyResponsesRequestToChat(payload map[string]interface{}) (map[string]interface{}, string, error) {
	model := strings.TrimSpace(fmt.Sprint(payload["model"]))
	if model == "" || model == "<nil>" {
		return nil, "", fmt.Errorf("model is required")
	}
	messages := openAIProxyResponsesInputToChatMessages(payload["input"])
	if instructions := strings.TrimSpace(fmt.Sprint(payload["instructions"])); instructions != "" && instructions != "<nil>" {
		messages = append([]interface{}{map[string]interface{}{"role": "system", "content": instructions}}, messages...)
	}
	if len(messages) == 0 {
		return nil, model, fmt.Errorf("input is required")
	}
	chat := map[string]interface{}{
		"model":    model,
		"messages": messages,
	}
	if tools := openAIProxyResponsesToolsToChatTools(payload["tools"]); len(tools) > 0 {
		chat["tools"] = tools
	}
	if choice := openAIProxyResponsesToolChoiceToChat(payload["tool_choice"]); choice != nil {
		chat["tool_choice"] = choice
	}
	if v, ok := payload["max_output_tokens"]; ok {
		chat["max_tokens"] = v
	} else if v, ok := payload["max_tokens"]; ok {
		chat["max_tokens"] = v
	}
	for _, key := range []string{"temperature", "top_p", "user"} {
		if v, ok := payload[key]; ok {
			chat[key] = v
		}
	}
	if responseFormat := openAIProxyResponsesTextToChatResponseFormat(payload["text"]); responseFormat != nil {
		chat["response_format"] = responseFormat
	}
	return chat, model, nil
}

// OpenAICompatResponsesRequestToChat converts an OpenAI Responses API request
// into the Chat Completions shape used by the shared compatibility forwarder.
func OpenAICompatResponsesRequestToChat(payload map[string]interface{}) (map[string]interface{}, string, error) {
	return openAIProxyResponsesRequestToChat(payload)
}

func openAIProxyResponsesInputToChatMessages(input interface{}) []interface{} {
	switch v := input.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return nil
		}
		return []interface{}{map[string]interface{}{"role": "user", "content": v}}
	default:
		items := openAICompatForwardSlice(v)
		if len(items) == 0 {
			if text := strings.TrimSpace(fmt.Sprint(input)); text != "" && text != "<nil>" {
				return []interface{}{map[string]interface{}{"role": "user", "content": text}}
			}
			return nil
		}
		out := make([]interface{}, 0, len(items))
		for _, item := range items {
			if msg := openAIProxyResponsesInputItemToChatMessage(item); msg != nil {
				out = append(out, msg)
			}
		}
		return out
	}
}

func openAIProxyResponsesInputItemToChatMessage(item interface{}) map[string]interface{} {
	m := mapFromAny(item)
	if m == nil {
		text := strings.TrimSpace(fmt.Sprint(item))
		if text == "" || text == "<nil>" {
			return nil
		}
		return map[string]interface{}{"role": "user", "content": text}
	}
	typ := strings.TrimSpace(fmt.Sprint(m["type"]))
	switch typ {
	case "message", "":
		role := strings.TrimSpace(fmt.Sprint(m["role"]))
		if role == "" || role == "<nil>" {
			role = "user"
		}
		contentRaw := firstOpenAICompatNonNil(m["content"], m["text"], m["input"])
		content := openAIProxyResponsesContentToChatContent(contentRaw, role)
		return map[string]interface{}{"role": role, "content": content}
	case "function_call_output":
		callID := strings.TrimSpace(fmt.Sprint(firstOpenAICompatNonNil(m["call_id"], m["id"])))
		if callID == "" || callID == "<nil>" {
			return nil
		}
		return map[string]interface{}{"role": "tool", "tool_call_id": callID, "content": openAIProxyResponsesContentToText(firstOpenAICompatNonNil(m["output"], m["content"]))}
	case "function_call":
		name := strings.TrimSpace(fmt.Sprint(m["name"]))
		if name == "" || name == "<nil>" {
			return nil
		}
		callID := strings.TrimSpace(fmt.Sprint(firstOpenAICompatNonNil(m["call_id"], m["id"])))
		if callID == "" || callID == "<nil>" {
			callID = randomOpenAICompatForwardToolCallID()
		}
		return map[string]interface{}{
			"role": "assistant",
			"tool_calls": []interface{}{map[string]interface{}{
				"id":   callID,
				"type": "function",
				"function": map[string]interface{}{
					"name":      name,
					"arguments": openAIToolCallArgumentsString(m["arguments"]),
				},
			}},
		}
	default:
		return map[string]interface{}{"role": "user", "content": openAIProxyResponsesContentToText(m)}
	}
}

func openAIProxyResponsesContentToText(value interface{}) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	}
	items := openAICompatForwardSlice(value)
	if len(items) == 0 {
		if m := mapFromAny(value); m != nil {
			if text := openAIProxyResponsesSingleContentBlockToText(m); text != "" {
				return text
			}
		}
		data, err := json.Marshal(value)
		if err == nil && string(data) != "null" {
			return string(data)
		}
		return strings.TrimSpace(fmt.Sprint(value))
	}
	var parts []string
	for _, item := range items {
		m := mapFromAny(item)
		if m == nil {
			if text := strings.TrimSpace(fmt.Sprint(item)); text != "" && text != "<nil>" {
				parts = append(parts, text)
			}
			continue
		}
		if text := strings.TrimSpace(fmt.Sprint(firstOpenAICompatNonNil(m["text"], m["content"], m["input_text"], m["output_text"]))); text != "" && text != "<nil>" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

func openAIProxyResponsesContentToChatContent(value interface{}, role string) interface{} {
	if role != "user" {
		return openAIProxyResponsesContentToText(value)
	}
	items := openAICompatForwardSlice(value)
	if len(items) == 0 {
		if m := mapFromAny(value); m != nil {
			if block := openAIProxyResponsesSingleContentBlockToChat(m); block != nil {
				return []interface{}{block}
			}
		}
		return openAIProxyResponsesContentToText(value)
	}
	out := make([]interface{}, 0, len(items))
	for _, item := range items {
		m := mapFromAny(item)
		if m == nil {
			if text := strings.TrimSpace(fmt.Sprint(item)); text != "" && text != "<nil>" {
				out = append(out, map[string]interface{}{"type": "text", "text": text})
			}
			continue
		}
		switch strings.TrimSpace(fmt.Sprint(m["type"])) {
		case "text", "input_text", "output_text":
			if text := strings.TrimSpace(fmt.Sprint(firstOpenAICompatNonNil(m["text"], m["content"], m["input_text"], m["output_text"]))); text != "" && text != "<nil>" {
				out = append(out, map[string]interface{}{"type": "text", "text": text})
			}
		case "input_image", "image_url":
			if image := openAIProxyResponsesImageBlockToChat(m); image != nil {
				out = append(out, image)
			}
		case "input_file", "file":
			if file := openAIProxyResponsesFileBlockToChat(m); file != nil {
				out = append(out, file)
			}
		}
	}
	if len(out) == 0 {
		return openAIProxyResponsesContentToText(value)
	}
	return out
}

func openAIProxyResponsesSingleContentBlockToText(m map[string]interface{}) string {
	if m == nil {
		return ""
	}
	if text := strings.TrimSpace(fmt.Sprint(firstOpenAICompatNonNil(m["text"], m["content"], m["input_text"], m["output_text"]))); text != "" && text != "<nil>" {
		return text
	}
	return ""
}

func openAIProxyResponsesSingleContentBlockToChat(m map[string]interface{}) map[string]interface{} {
	if m == nil {
		return nil
	}
	switch strings.TrimSpace(fmt.Sprint(m["type"])) {
	case "text", "input_text", "output_text":
		if text := openAIProxyResponsesSingleContentBlockToText(m); text != "" {
			return map[string]interface{}{"type": "text", "text": text}
		}
	case "input_image", "image_url":
		return openAIProxyResponsesImageBlockToChat(m)
	case "input_file", "file":
		return openAIProxyResponsesFileBlockToChat(m)
	}
	return nil
}

func openAIProxyResponsesImageBlockToChat(m map[string]interface{}) map[string]interface{} {
	if m == nil {
		return nil
	}
	url := strings.TrimSpace(fmt.Sprint(firstOpenAICompatNonNil(m["image_url"], m["url"])))
	if nested := mapFromAny(m["image_url"]); nested != nil {
		url = strings.TrimSpace(fmt.Sprint(firstOpenAICompatNonNil(nested["url"], nested["image_url"])))
	}
	if url == "" || url == "<nil>" {
		return nil
	}
	image := map[string]interface{}{"url": url}
	if detail := strings.TrimSpace(fmt.Sprint(m["detail"])); detail != "" && detail != "<nil>" {
		image["detail"] = detail
	}
	return map[string]interface{}{"type": "image_url", "image_url": image}
}

func openAIProxyResponsesFileBlockToChat(m map[string]interface{}) map[string]interface{} {
	if m == nil {
		return nil
	}
	file := map[string]interface{}{}
	for _, key := range []string{"file_id", "filename", "file_data"} {
		if value := strings.TrimSpace(fmt.Sprint(m[key])); value != "" && value != "<nil>" {
			file[key] = value
		}
	}
	if nested := mapFromAny(m["file"]); nested != nil {
		for _, key := range []string{"file_id", "filename", "file_data"} {
			if value := strings.TrimSpace(fmt.Sprint(nested[key])); value != "" && value != "<nil>" {
				file[key] = value
			}
		}
	}
	if len(file) == 0 {
		return nil
	}
	return map[string]interface{}{"type": "file", "file": file}
}

func openAIProxyResponsesToolsToChatTools(value interface{}) []interface{} {
	items := openAICompatForwardSlice(value)
	if len(items) == 0 {
		return nil
	}
	out := make([]interface{}, 0, len(items))
	for _, item := range items {
		m := mapFromAny(item)
		if m == nil {
			continue
		}
		if strings.TrimSpace(fmt.Sprint(m["type"])) != "" && strings.TrimSpace(fmt.Sprint(m["type"])) != "function" {
			continue
		}
		name := strings.TrimSpace(fmt.Sprint(m["name"]))
		if name == "" || name == "<nil>" {
			if fn := mapFromAny(m["function"]); fn != nil {
				name = strings.TrimSpace(fmt.Sprint(fn["name"]))
				m = fn
			}
		}
		if name == "" || name == "<nil>" {
			continue
		}
		fn := map[string]interface{}{"name": name}
		if desc := strings.TrimSpace(fmt.Sprint(m["description"])); desc != "" && desc != "<nil>" {
			fn["description"] = desc
		}
		if params, ok := m["parameters"]; ok {
			fn["parameters"] = params
		}
		if strict, ok := m["strict"].(bool); ok {
			fn["strict"] = strict
		}
		out = append(out, map[string]interface{}{"type": "function", "function": fn})
	}
	return out
}

func openAIProxyResponsesToolChoiceToChat(value interface{}) interface{} {
	if s, ok := value.(string); ok {
		switch strings.TrimSpace(s) {
		case "auto", "none", "required":
			return strings.TrimSpace(s)
		}
		return nil
	}
	m := mapFromAny(value)
	if m == nil {
		return nil
	}
	if strings.TrimSpace(fmt.Sprint(m["type"])) != "function" {
		return nil
	}
	name := strings.TrimSpace(fmt.Sprint(m["name"]))
	if name == "" || name == "<nil>" {
		if fn := mapFromAny(m["function"]); fn != nil {
			name = strings.TrimSpace(fmt.Sprint(fn["name"]))
		}
	}
	if name == "" || name == "<nil>" {
		return nil
	}
	return map[string]interface{}{"type": "function", "function": map[string]interface{}{"name": name}}
}

func openAIProxyResponsesTextToChatResponseFormat(value interface{}) interface{} {
	text := mapFromAny(value)
	if text == nil {
		return nil
	}
	format := mapFromAny(text["format"])
	if format == nil {
		return nil
	}
	typ := strings.TrimSpace(fmt.Sprint(format["type"]))
	switch typ {
	case "text", "json_object":
		return map[string]interface{}{"type": typ}
	case "json_schema":
		name := strings.TrimSpace(fmt.Sprint(format["name"]))
		schema, ok := format["schema"]
		if name == "" || name == "<nil>" || !ok || schema == nil {
			return nil
		}
		js := map[string]interface{}{"name": name, "schema": schema}
		if desc := strings.TrimSpace(fmt.Sprint(format["description"])); desc != "" && desc != "<nil>" {
			js["description"] = desc
		}
		if strict, ok := format["strict"].(bool); ok {
			js["strict"] = strict
		}
		return map[string]interface{}{"type": "json_schema", "json_schema": js}
	default:
		return nil
	}
}

func openAIProxyChatResponseToResponses(body []byte, model string) ([]byte, error) {
	var chat map[string]interface{}
	if err := json.Unmarshal(body, &chat); err != nil {
		return nil, fmt.Errorf("parse chat response: %w", err)
	}
	if m := strings.TrimSpace(fmt.Sprint(chat["model"])); m != "" && m != "<nil>" {
		model = m
	}
	output := []interface{}{}
	choices := openAICompatForwardSlice(chat["choices"])
	if len(choices) > 0 {
		choice := mapFromAny(choices[0])
		msg := mapFromAny(choice["message"])
		if msg != nil {
			// Chat completions keep the thought beside the answer. The
			// Responses client only renders a reasoning output item, so a
			// cloud turn otherwise loses 思考过程 on the JSON fallback path.
			// A content-part list can carry the same thought under type
			// thinking; that text stays out of the answer.
			_, contentReasoning := OpenAIChatContent(msg["content"])
			// A hosted model can put one part of the thought in
			// reasoning_content and another in a content thinking part.
			// The desktop parser keeps both when neither already contains
			// the other. Repeating the same text stays one thought.
			reasoning := openAIMergeReasoning(openAIProxyMessageReasoning(msg), contentReasoning)
			if reasoning != "" {
				output = append(output, map[string]interface{}{
					"type": "reasoning",
					"id":   "rs_0",
					"summary": []interface{}{map[string]interface{}{
						"type": "summary_text",
						"text": reasoning,
					}},
				})
			}
			// Drop thinking parts before the answer extraction. Their text is
			// the thought above. Every other part stays on the answer path
			// this converter already used.
			text := openAIProxyResponsesContentToText(openAIChatWithoutThinking(msg["content"]))
			if strings.TrimSpace(text) != "" {
				output = append(output, map[string]interface{}{
					"type":    "message",
					"id":      "msg_0",
					"role":    "assistant",
					"status":  "completed",
					"content": []interface{}{map[string]interface{}{"type": "output_text", "text": text}},
				})
			}
			for i, raw := range openAICompatForwardSlice(msg["tool_calls"]) {
				call := mapFromAny(raw)
				fn := mapFromAny(call["function"])
				name := strings.TrimSpace(fmt.Sprint(fn["name"]))
				if name == "" || name == "<nil>" {
					continue
				}
				callID := strings.TrimSpace(fmt.Sprint(call["id"]))
				if callID == "" || callID == "<nil>" {
					callID = fmt.Sprintf("call_%d", i)
				}
				output = append(output, map[string]interface{}{
					"type":      "function_call",
					"id":        callID,
					"call_id":   callID,
					"name":      name,
					"arguments": openAIToolCallArgumentsString(fn["arguments"]),
					"status":    "completed",
				})
			}
			if legacy := mapFromAny(msg["function_call"]); legacy != nil {
				name := strings.TrimSpace(fmt.Sprint(legacy["name"]))
				if name != "" && name != "<nil>" {
					callID := "call_legacy_function"
					output = append(output, map[string]interface{}{
						"type":      "function_call",
						"id":        "fc_legacy_function",
						"call_id":   callID,
						"name":      name,
						"arguments": openAIToolCallArgumentsString(legacy["arguments"]),
						"status":    "completed",
					})
				}
			}
		}
	}
	createdAt := time.Now().Unix()
	resp := map[string]interface{}{
		"id":         fmt.Sprint(firstOpenAICompatNonNil(chat["id"], "resp_maclaw_proxy")),
		"object":     "response",
		"model":      model,
		"status":     "completed",
		"output":     output,
		"usage":      openAIProxyChatUsageToResponsesUsage(chat["usage"]),
		"created":    createdAt,
		"created_at": float64(createdAt),
	}
	data, err := json.Marshal(resp)
	if err != nil {
		return nil, fmt.Errorf("marshal responses response: %w", err)
	}
	return data, nil
}

func openAIProxyMessageReasoning(msg map[string]interface{}) string {
	if msg == nil {
		return ""
	}
	for _, key := range []string{"reasoning_content", "reasoning", "thinking"} {
		if text := OpenAIReasoningValue(msg[key]); strings.TrimSpace(text) != "" {
			return text
		}
	}
	return ""
}

// OpenAIReasoningValue reads one reasoning field. Providers send a string, a
// list of parts, or a reasoning item whose text sits under summary, thinking,
// or content. A request control ({effort, summary:"auto"}) is not a thought:
// its summary enum must not hide the parts beside it, and it must not become
// the thought by itself.
func OpenAIReasoningValue(value any) string {
	switch typed := value.(type) {
	case string:
		if typed != "" {
			return typed
		}
	case []any:
		return openAIReasoningParts(len(typed), func(i int) any { return typed[i] })
	case []map[string]any:
		return openAIReasoningParts(len(typed), func(i int) any { return typed[i] })
	case map[string]any:
		for _, key := range []string{"summary", "thinking", "content", "reasoning"} {
			child := typed[key]
			if child == nil {
				continue
			}
			if _, isString := child.(string); isString {
				continue
			}
			if text := OpenAIReasoningValue(child); text != "" {
				return text
			}
		}
		if openAIReasoningControlEcho(typed) {
			return ""
		}
		for _, key := range []string{"text", "thinking", "content", "reasoning", "summary"} {
			text, ok := typed[key].(string)
			if ok && strings.TrimSpace(text) != "" {
				return text
			}
		}
	}
	return ""
}

func openAIReasoningParts(n int, at func(int) any) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		if text := OpenAIReasoningValue(at(i)); text != "" {
			b.WriteString(text)
		}
	}
	return b.String()
}

// OpenAIChatContent splits one chat content value into the answer and the
// thought. A string is the answer, including ordinary narration. A list of
// parts keeps text parts in the answer and thinking/reasoning parts in the
// thought, so a hosted reasoning trace is not dropped and is not shown as
// the reply.
func OpenAIChatContent(value any) (answer, reasoning string) {
	switch typed := value.(type) {
	case nil:
		return "", ""
	case string:
		return typed, ""
	case []any:
		return openAIChatContentList(len(typed), func(i int) any { return typed[i] })
	case []map[string]any:
		return openAIChatContentList(len(typed), func(i int) any { return typed[i] })
	case map[string]any:
		return openAIChatContentPart(typed)
	default:
		return "", ""
	}
}

func openAIChatContentList(n int, at func(int) any) (answer, reasoning string) {
	var answers, thoughts []string
	for i := 0; i < n; i++ {
		partAnswer, partThought := openAIChatContentAt(at(i))
		if partAnswer != "" {
			answers = append(answers, partAnswer)
		}
		if partThought != "" {
			thoughts = append(thoughts, partThought)
		}
	}
	return strings.Join(answers, "\n"), strings.Join(thoughts, "\n")
}

func openAIChatContentAt(value any) (answer, reasoning string) {
	switch typed := value.(type) {
	case string:
		return typed, ""
	case map[string]any:
		return openAIChatContentPart(typed)
	default:
		return "", ""
	}
}

func openAIChatContentPart(part map[string]any) (answer, reasoning string) {
	if part == nil {
		return "", ""
	}
	switch strings.ToLower(strings.TrimSpace(openAIChatString(part["type"]))) {
	case "thinking", "reasoning", "reasoning_content":
		if text := openAIChatThinkingPartText(part); strings.TrimSpace(text) != "" {
			return "", text
		}
		return "", ""
	case "", "text", "input_text", "output_text":
		if text := openAIChatString(part["text"]); text != "" {
			return text, ""
		}
		return openAIChatString(part["content"]), ""
	default:
		return "", ""
	}
}

func openAIChatString(value any) string {
	text, _ := value.(string)
	return text
}

// openAIChatThinkingPartText reads one thinking part. Hosted models nest the
// fragments in a thinking array; each fragment is its own sentence, and the
// desktop parser joins them with a newline. Each fragment is read by the
// shared walker, so a nested thought is kept. When the array has no text,
// the part itself is read the same way: its own text is still the thought.
func openAIChatThinkingPartText(part map[string]any) string {
	if part == nil {
		return ""
	}
	if n, at, ok := openAIChatSlice(part["thinking"]); ok && n > 0 {
		texts := make([]string, 0, n)
		for i := 0; i < n; i++ {
			if text := OpenAIReasoningValue(at(i)); text != "" {
				texts = append(texts, text)
			}
		}
		if len(texts) > 0 {
			return strings.Join(texts, "\n")
		}
	}
	return OpenAIReasoningValue(part)
}

func openAIChatSlice(value any) (n int, at func(int) any, ok bool) {
	switch typed := value.(type) {
	case []any:
		return len(typed), func(i int) any { return typed[i] }, true
	case []map[string]any:
		return len(typed), func(i int) any { return typed[i] }, true
	default:
		return 0, nil, false
	}
}

// openAIMergeReasoning keeps two thoughts that say different things and
// drops a repeat. A longer copy that already contains the shorter one wins.
func openAIMergeReasoning(explicit, extra string) string {
	if strings.TrimSpace(explicit) == "" {
		explicit = ""
	}
	if strings.TrimSpace(extra) == "" {
		extra = ""
	}
	switch {
	case explicit == "":
		return extra
	case extra == "", explicit == extra, strings.Contains(explicit, extra):
		return explicit
	case strings.Contains(extra, explicit):
		return extra
	default:
		return explicit + "\n" + extra
	}
}

// openAIChatWithoutThinking removes thinking parts so the answer extractor
// does not treat their text as the reply. A string answer is unchanged.
// An empty list becomes nil, whether it arrived empty or every part was a
// thought. An empty non-nil slice is not an empty answer: the extractor
// marshals it as the two characters "[]" and the cloud turn shows that as
// the reply. A list that still has other parts is returned with the
// thinking parts removed; a list that never had one is returned unchanged.
func openAIChatWithoutThinking(value any) any {
	switch typed := value.(type) {
	case []any:
		if len(typed) == 0 {
			return nil
		}
		kept, dropped := openAIChatKeptParts(len(typed), func(i int) any { return typed[i] })
		if !dropped {
			return value
		}
		if len(kept) == 0 {
			return nil
		}
		return kept
	case []map[string]any:
		if len(typed) == 0 {
			return nil
		}
		kept, dropped := openAIChatKeptParts(len(typed), func(i int) any { return typed[i] })
		if !dropped {
			return value
		}
		if len(kept) == 0 {
			return nil
		}
		return kept
	case map[string]any:
		if openAIChatValueIsThinking(typed) {
			return nil
		}
		return typed
	default:
		return value
	}
}

func openAIChatKeptParts(n int, at func(int) any) (kept []any, dropped bool) {
	kept = make([]any, 0, n)
	for i := 0; i < n; i++ {
		item := at(i)
		if openAIChatValueIsThinking(item) {
			dropped = true
			continue
		}
		kept = append(kept, item)
	}
	return kept, dropped
}

func openAIChatValueIsThinking(value any) bool {
	part, ok := value.(map[string]any)
	if !ok || part == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(openAIChatString(part["type"]))) {
	case "thinking", "reasoning", "reasoning_content":
		return true
	default:
		return false
	}
}

// openAIReasoningControlEcho reports a request reasoning control. The response
// shape carries a summary list; the request shape carries an effort and a
// summary enum. A real thought string next to that effort still counts.
func openAIReasoningControlEcho(obj map[string]any) bool {
	if _, ok := obj["effort"]; !ok {
		return false
	}
	for _, key := range []string{"text", "thinking", "content", "reasoning"} {
		if text, ok := obj[key].(string); ok && strings.TrimSpace(text) != "" {
			return false
		}
	}
	summary, _ := obj["summary"].(string)
	switch strings.ToLower(strings.TrimSpace(summary)) {
	case "auto", "concise", "detailed":
		return true
	default:
		return false
	}
}

func openAIProxyChatUsageToResponsesUsage(raw interface{}) interface{} {
	usage := mapFromAny(raw)
	if usage == nil {
		return raw
	}
	fields := ParseLLMUsageFields(usage)
	out := make(map[string]interface{}, len(usage)+2)
	for k, v := range usage {
		out[k] = v
	}
	out["input_tokens"] = fields.Input
	out["output_tokens"] = fields.Output
	out["total_tokens"] = fields.Total
	if details := mapFromAny(firstOpenAICompatNonNil(usage["input_tokens_details"], usage["prompt_tokens_details"])); details != nil {
		out["input_tokens_details"] = details
	}
	return out
}

// OpenAICompatChatResponseToResponses converts an OpenAI-compatible Chat
// Completions response into an OpenAI Responses API envelope.
func OpenAICompatChatResponseToResponses(body []byte, model string) ([]byte, error) {
	return openAIProxyChatResponseToResponses(body, model)
}

func (p *OpenAIProxy) maclawLLMConfig() MaclawLLMConfig {
	if p == nil {
		return MaclawLLMConfig{}
	}
	return p.config.resolvedLLMConfig()
}

// openAIWireConfig is the assistant snapshot with the OpenCode gateway the
// interactive client selects from the model. Anthropic stays on the saved
// URL; only the OpenAI and Responses wires use this.
func (p *OpenAIProxy) openAIWireConfig() MaclawLLMConfig {
	cfg := p.maclawLLMConfig()
	if IsOpenCodeURL(cfg.URL) {
		cfg.URL = OpenCodeUpstreamBaseFor(cfg.URL, cfg.UpstreamModel(), cfg.Key)
	}
	return cfg
}

func (cfg OpenAIProxyConfig) resolvedLLMConfig() MaclawLLMConfig {
	if strings.TrimSpace(cfg.Upstream.URL) != "" || strings.TrimSpace(cfg.Upstream.Model) != "" {
		return cfg.Upstream
	}
	return MaclawLLMConfig{
		URL:             cfg.URL,
		Key:             cfg.Key,
		Model:           cfg.Model,
		Protocol:        cfg.Protocol,
		WireAPI:         cfg.WireAPI,
		AgentType:       cfg.AgentType,
		AuthType:        cfg.AuthType,
		ThinkingMode:    cfg.ThinkingMode,
		ReasoningEffort: cfg.ReasoningEffort,
	}
}

func cloneOpenAICompatBody(body map[string]interface{}) map[string]interface{} {
	if body == nil {
		return nil
	}
	out := make(map[string]interface{}, len(body))
	for k, v := range body {
		out[k] = v
	}
	return out
}
