package corelib

import (
	"log"
	"strconv"
	"strings"
	"unicode/utf8"
)

// LLMPromptCacheLogEvent is the shared per-request cache observability event
// used by the local cache, Hub, HubCenter and CodegenProxy. It is intentionally
// limited to routing/diagnostic metadata: prompt and completion content are
// never logged.
type LLMPromptCacheLogEvent struct {
	Component      string
	Event          string // hit, shared_hit, miss, stored, store_skipped, store_failed, skip
	Hit            bool
	Protocol       string
	Provider       string
	Model          string
	RequestedModel string
	Group          string
	Tenant         string
	RequestID      string
	Key            string
	Reason         string
	Streaming      bool
	Bytes          int
}

// LogLLMPromptCacheEvent emits one standard [llm_cache] line. Every cache layer
// calls this whenever caching is enabled so hit-rate and bypass analysis can
// use one grep and one field layout.
func LogLLMPromptCacheEvent(evt LLMPromptCacheLogEvent) {
	log.Print(formatLLMPromptCacheLogEvent(evt))
}

func formatLLMPromptCacheLogEvent(evt LLMPromptCacheLogEvent) string {
	component := sanitizeLLMPromptCacheLogValue(evt.Component)
	if component == "" {
		component = "unknown"
	}
	event := sanitizeLLMPromptCacheLogValue(evt.Event)
	if event == "" {
		event = "unknown"
	}
	protocol := sanitizeLLMPromptCacheLogValue(evt.Protocol)
	if protocol == "" {
		protocol = "unknown"
	}
	reason := sanitizeLLMPromptCacheLogToken(evt.Reason)
	if evt.Bytes < 0 {
		evt.Bytes = 0
	}
	return "[llm_cache]" +
		" component=" + component +
		" event=" + event +
		" hit=" + strconv.FormatBool(evt.Hit) +
		" protocol=" + protocol +
		" provider=\"" + sanitizeLLMPromptCacheLogValue(evt.Provider) + "\"" +
		" model=\"" + sanitizeLLMPromptCacheLogValue(evt.Model) + "\"" +
		" requested_model=\"" + sanitizeLLMPromptCacheLogValue(evt.RequestedModel) + "\"" +
		" group=\"" + sanitizeLLMPromptCacheLogValue(evt.Group) + "\"" +
		" tenant=\"" + sanitizeLLMPromptCacheLogValue(evt.Tenant) + "\"" +
		" request=\"" + sanitizeLLMPromptCacheLogValue(evt.RequestID) + "\"" +
		" key=" + shortLLMPromptCacheLogKey(evt.Key) +
		" stream=" + strconv.FormatBool(evt.Streaming) +
		" bytes=" + strconv.Itoa(evt.Bytes) +
		" reason=" + reason
}

func shortLLMPromptCacheLogKey(key string) string {
	key = sanitizeLLMPromptCacheLogValue(key)
	if key == "" {
		return "-"
	}
	if len(key) <= 21 {
		return key
	}
	if strings.HasPrefix(key, "llm_resp_") {
		return truncateLLMPromptCacheLogUTF8(key, 21)
	}
	if strings.HasPrefix(key, "llm:") {
		// HubCenter keys carry the entry hash at the end
		// (llm:<group>:<model>:<hash>); keeping only the head would make
		// distinct entries look identical in hit-rate analysis.
		return truncateLLMPromptCacheLogUTF8(key, 8) + ".." + tailLLMPromptCacheLogUTF8(key, 16)
	}
	if strings.HasPrefix(key, "tenant:") {
		// Hub tenant-scoped keys look like tenant:<id>:llm_resp_<hash>; keep
		// the tenant prefix plus enough of the tail to distinguish entries.
		return truncateLLMPromptCacheLogUTF8(key, 28) + ".." + tailLLMPromptCacheLogUTF8(key, 16)
	}
	return truncateLLMPromptCacheLogUTF8(key, 16)
}

func sanitizeLLMPromptCacheLogValue(value string) string {
	value = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ", "\"", "'").Replace(strings.TrimSpace(value))
	return truncateLLMPromptCacheLogUTF8(value, 160)
}

// sanitizeLLMPromptCacheLogToken emits a single whitespace-free token so a
// reason containing spaces or newlines cannot forge extra key=value fields.
func sanitizeLLMPromptCacheLogToken(value string) string {
	value = sanitizeLLMPromptCacheLogValue(value)
	if value == "" {
		return ""
	}
	return strings.Join(strings.Fields(value), "_")
}

func truncateLLMPromptCacheLogUTF8(value string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(value) <= maxBytes {
		return value
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end]
}

func tailLLMPromptCacheLogUTF8(value string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(value) <= maxBytes {
		return value
	}
	start := len(value) - maxBytes
	for start < len(value) && !utf8.RuneStart(value[start]) {
		start++
	}
	return value[start:]
}
