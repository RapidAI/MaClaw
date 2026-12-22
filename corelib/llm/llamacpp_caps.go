package llm

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// llama.cpp llama-server stamps every chat completion with a build-style
// system_fingerprint ("b<build>-<commit>"). Its PEG/grammar chat parsers build
// tool-call branches from the request's declared tools: a tool call to an
// undeclared name is rejected server-side (peg-native 500) before the client's
// tool-call or petition handler can see it. Templates advertising
// supports_preserve_reasoning also expect replayed reasoning_content in history.
//
// Endpoints are learned passively from responses the client already requested;
// we never send an unsolicited /props probe to an arbitrary OpenAI endpoint
// (custom gateways and httptest mocks often treat every request as a chat POST).
// Only a confirmed llama.cpp endpoint is queried once, cached, for its template
// capabilities.

type llamaCppPropsCaps struct {
	preserveReasoning bool
}

type llamaCppPropsCacheEntry struct {
	caps    llamaCppPropsCaps
	expires time.Time
}

var (
	llamaCppKnownServers  sync.Map // canonical base URL -> struct{}
	llamaCppPropsCache    sync.Map // props URL -> llamaCppPropsCacheEntry
	llamaCppPropsInflight sync.Map // props URL -> struct{} while a refresh runs
	llamaCppPropsWG       sync.WaitGroup

	llamaCppPropsProbeFn = probeLlamaCppPropsHTTP
	llamaCppPropsNowFn   = time.Now

	llamaCppBuildStampRE = regexp.MustCompile(`(?i)^b[0-9]+-[0-9a-f]{6,}$`)
)

const (
	llamaCppPropsOKTTL   = 30 * time.Minute
	llamaCppPropsFailTTL = 5 * time.Minute
)

func llamaCppEndpointEligible(cfg corelib.MaclawLLMConfig) (string, string, bool) {
	proto := strings.ToLower(strings.TrimSpace(cfg.Protocol))
	if proto != "" && proto != "openai" {
		return "", "", false
	}
	if cfg.HubManaged || cfg.IsFirstPartyHubLLM() || corelib.IsMaclawOfficialHubLLMURL(cfg.URL) || cfg.IsResponsesAPI() || cfg.IsResponsesWebSocket() {
		return "", "", false
	}
	baseKey := llamaCppBaseURLKey(cfg.URL)
	propsURL := llamaCppPropsURL(cfg.URL)
	return baseKey, propsURL, baseKey != "" && propsURL != ""
}

func llamaCppBaseURLKey(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	p := strings.TrimRight(u.Path, "/")
	p = strings.TrimSuffix(p, "/chat/completions")
	p = strings.TrimSuffix(p, "/v1")
	p = strings.TrimRight(p, "/")
	u.Path = p
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/")
}

func llamaCppPropsURL(rawURL string) string {
	base := llamaCppBaseURLKey(rawURL)
	if base == "" {
		return ""
	}
	return base + "/props"
}

func noteLlamaCppServerRawBody(rawBaseURL string, body []byte) {
	if len(body) == 0 || !strings.Contains(string(body), `"system_fingerprint"`) {
		return
	}
	var probe struct {
		SystemFingerprint string `json:"system_fingerprint"`
	}
	if json.Unmarshal(body, &probe) == nil {
		noteLlamaCppServerFingerprint(rawBaseURL, probe.SystemFingerprint)
	}
}

func noteLlamaCppServerFingerprint(rawBaseURL, fingerprint string) {
	fingerprint = strings.TrimSpace(fingerprint)
	if fingerprint == "" || !llamaCppBuildStampRE.MatchString(fingerprint) {
		return
	}
	if key := llamaCppBaseURLKey(rawBaseURL); key != "" {
		llamaCppKnownServers.Store(key, struct{}{})
	}
}

func llamaCppPropsCapsFor(cfg corelib.MaclawLLMConfig) llamaCppPropsCaps {
	_, propsURL, eligible := llamaCppEndpointEligible(cfg)
	if !eligible {
		return llamaCppPropsCaps{}
	}
	// Strict tool-list parsing is already established by the passive response
	// fingerprint. /props is only for optional template reasoning replay.
	return llamaCppTemplatePropsForURL(propsURL)
}

// llamaCppTemplatePropsForURL reads /props caps without ever blocking the
// model-request build path on HTTP. Cache misses and expired entries trigger a
// single background refresh per props URL; the caller gets the current cache
// value immediately (stale-while-revalidate).
func llamaCppTemplatePropsForURL(propsURL string) llamaCppPropsCaps {
	if raw, ok := llamaCppPropsCache.Load(propsURL); ok {
		entry := raw.(llamaCppPropsCacheEntry)
		if llamaCppPropsNowFn().Before(entry.expires) {
			return entry.caps
		}
	}
	if _, loaded := llamaCppPropsInflight.LoadOrStore(propsURL, struct{}{}); !loaded {
		llamaCppPropsWG.Add(1)
		go func() {
			defer llamaCppPropsWG.Done()
			defer llamaCppPropsInflight.Delete(propsURL)
			caps, err := llamaCppPropsProbeFn(propsURL)
			ttl := llamaCppPropsOKTTL
			if err != nil {
				caps = llamaCppPropsCaps{}
				ttl = llamaCppPropsFailTTL
			}
			llamaCppPropsCache.Store(propsURL, llamaCppPropsCacheEntry{caps: caps, expires: llamaCppPropsNowFn().Add(ttl)})
		}()
	}
	if raw, ok := llamaCppPropsCache.Load(propsURL); ok {
		return raw.(llamaCppPropsCacheEntry).caps
	}
	return llamaCppPropsCaps{}
}

func probeLlamaCppPropsHTTP(propsURL string) (llamaCppPropsCaps, error) {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(propsURL)
	if err != nil {
		return llamaCppPropsCaps{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return llamaCppPropsCaps{}, fmt.Errorf("llama.cpp /props status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return llamaCppPropsCaps{}, err
	}
	var probe struct {
		TemplateCaps map[string]interface{} `json:"chat_template_caps"`
	}
	if json.Unmarshal(body, &probe) != nil {
		return llamaCppPropsCaps{}, fmt.Errorf("llama.cpp /props invalid json")
	}
	preserve, _ := probe.TemplateCaps["supports_preserve_reasoning"].(bool)
	return llamaCppPropsCaps{preserveReasoning: preserve}, nil
}

func llamaCppServerKnown(cfg corelib.MaclawLLMConfig) bool {
	baseKey, _, eligible := llamaCppEndpointEligible(cfg)
	if !eligible {
		return false
	}
	_, ok := llamaCppKnownServers.Load(baseKey)
	return ok
}

// LlamaCppStrictToolListParser reports that this endpoint is a confirmed
// llama.cpp chat-completions server whose PEG tool-call parser only accepts
// function names declared in the request's tools array. In-memory lookup only;
// never triggers a network request.
func LlamaCppStrictToolListParser(cfg corelib.MaclawLLMConfig) bool {
	return llamaCppServerKnown(cfg)
}

// LlamaCppPreserveReasoningContent reports that a confirmed llama.cpp server
// template advertises supports_preserve_reasoning. Returns false without any
// network probe until llama.cpp has already answered a chat request here.
func LlamaCppPreserveReasoningContent(cfg corelib.MaclawLLMConfig) bool {
	switch strings.ToLower(strings.TrimSpace(cfg.ThinkingMode)) {
	case "disabled", "off", "none":
		return false
	}
	if !llamaCppServerKnown(cfg) {
		return false
	}
	return llamaCppPropsCapsFor(cfg).preserveReasoning
}
