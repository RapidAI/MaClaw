package llm

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// llamaCppPropsCaps describes the chat-template capabilities an llama.cpp
// llama-server reports at /props. Its PEG/grammar chat parsers build tool-call
// branches from the request's declared tools: a tool call to an undeclared name
// is rejected by the server (peg-native 500) before the client's tool-call or
// petition handler can ever see it. Templates advertising
// supports_preserve_reasoning expect replayed reasoning_content in history.
type llamaCppPropsCaps struct {
	isLlamaCpp        bool
	preserveReasoning bool
	strictToolList    bool
}

type llamaCppPropsCacheEntry struct {
	caps    llamaCppPropsCaps
	expires time.Time
}

var llamaCppPropsCache sync.Map // props URL -> llamaCppPropsCacheEntry

var (
	llamaCppPropsProbeFn = probeLlamaCppPropsHTTP
	llamaCppPropsNowFn   = time.Now
)

const (
	llamaCppPropsOKTTL   = 30 * time.Minute
	llamaCppPropsFailTTL = 2 * time.Minute
)

func llamaCppPropsProbeEligible(cfg corelib.MaclawLLMConfig) (string, bool) {
	proto := strings.ToLower(strings.TrimSpace(cfg.Protocol))
	if proto != "" && proto != "openai" {
		return "", false
	}
	if cfg.HubManaged || cfg.IsFirstPartyHubLLM() || corelib.IsMaclawOfficialHubLLMURL(cfg.URL) || cfg.IsResponsesAPI() || cfg.IsResponsesWebSocket() {
		return "", false
	}
	propsURL := llamaCppPropsURL(cfg.URL)
	return propsURL, propsURL != ""
}

func llamaCppPropsURL(rawURL string) string {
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
	u.Path = p + "/props"
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func llamaCppPropsCapsFor(cfg corelib.MaclawLLMConfig) llamaCppPropsCaps {
	propsURL, ok := llamaCppPropsProbeEligible(cfg)
	if !ok {
		return llamaCppPropsCaps{}
	}
	now := llamaCppPropsNowFn()
	if raw, ok := llamaCppPropsCache.Load(propsURL); ok {
		entry := raw.(llamaCppPropsCacheEntry)
		if now.Before(entry.expires) {
			return entry.caps
		}
	}
	caps, err := llamaCppPropsProbeFn(propsURL)
	ttl := llamaCppPropsOKTTL
	if err != nil || !caps.isLlamaCpp {
		caps = llamaCppPropsCaps{}
		ttl = llamaCppPropsFailTTL
	}
	llamaCppPropsCache.Store(propsURL, llamaCppPropsCacheEntry{caps: caps, expires: now.Add(ttl)})
	return caps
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
		BuildInfo       string         `json:"build_info"`
		ModelPath       string         `json:"model_path"`
		TotalSlots      int            `json:"total_slots"`
		ChatTemplate    string         `json:"chat_template"`
		TemplateCapsMap map[string]any `json:"chat_template_caps"`
	}
	if json.Unmarshal(body, &probe) != nil {
		return llamaCppPropsCaps{}, fmt.Errorf("llama.cpp /props invalid json")
	}
	isLlamaCpp := strings.TrimSpace(probe.BuildInfo) != "" ||
		(strings.TrimSpace(probe.ModelPath) != "" && probe.ChatTemplate != "" && probe.TotalSlots > 0)
	if !isLlamaCpp {
		return llamaCppPropsCaps{}, nil
	}
	preserve, _ := probe.TemplateCapsMap["supports_preserve_reasoning"].(bool)
	return llamaCppPropsCaps{
		isLlamaCpp:        true,
		preserveReasoning: preserve,
		strictToolList:    true,
	}, nil
}

// LlamaCppStrictToolListParser reports that this endpoint is an llama.cpp
// chat-completions server whose tool-call grammar/PEG parser only accepts
// function names declared in the request's tools array. Direct-calling an
// unlisted petitionable tool name cannot reach host PetitionToolCall there.
func LlamaCppStrictToolListParser(cfg corelib.MaclawLLMConfig) bool {
	return llamaCppPropsCapsFor(cfg).strictToolList
}

// LlamaCppPreserveReasoningContent reports that the llama.cpp server template
// explicitly advertises supports_preserve_reasoning and consumes replayed
// reasoning_content on history assistant messages.
func LlamaCppPreserveReasoningContent(cfg corelib.MaclawLLMConfig) bool {
	switch strings.ToLower(strings.TrimSpace(cfg.ThinkingMode)) {
	case "disabled", "off", "none":
		return false
	}
	return llamaCppPropsCapsFor(cfg).preserveReasoning
}
