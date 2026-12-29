package llm

// stream.go provides streaming LLM request functions that call a TokenCallback
// for each text delta. Used by the TUI agent loop for real-time response display.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// maxOutputTokensCache stores discovered per-model output limits after a successful
// binary-halving downgrade. Keyed by model name (lowercase).
// Prevents repeating the downgrade probe on subsequent requests for the same model.
var maxOutputTokensCache sync.Map

// toolOutputRejectionMarker is the machine marker a gateway uses when it
// refuses a generated tool call. It may arrive in the error code or in the
// error type; only this marker is promoted into the message text.
const toolOutputRejectionMarker = "invalid_tool_output"

// UpstreamModelError is a model or gateway rejection carried inside an HTTP 200
// body (an SSE error frame, or a JSON error object with no choices). It is not
// a transport failure: callers should show Message instead of treating the
// turn as an empty completion. Code is the provider machine code when the
// frame kept one; UserFacingError classifies it instead of showing Message raw.
type UpstreamModelError struct {
	Message string
	Code    string
}

func (e *UpstreamModelError) Error() string {
	if e == nil || strings.TrimSpace(e.Message) == "" {
		return "upstream model error"
	}
	return e.Message
}

// upstreamModelErrorFromPayload reports a provider error object embedded in
// one SSE event or a non-stream JSON body. A normal completion chunk has no
// error field and returns nil.
// UpstreamModelErrorText extracts a provider error message and machine code
// from an OpenAI-style error payload (a non-stream error body or one SSE data
// object). It reports empty strings when the payload carries no error. Unlike
// upstreamModelErrorFromPayload it neither logs nor wraps, so callers that
// already hold an HTTPStatusError body can classify it themselves.
func UpstreamModelErrorText(payload []byte) (string, string) {
	return openAIUpstreamErrorText(payload)
}

func upstreamModelErrorFromPayload(payload []byte) error {
	msg, code := openAIUpstreamErrorText(payload)
	if msg == "" {
		return nil
	}
	msg = truncateUpstreamError(msg)
	log.Printf("[LLM-stream] upstream model error: %s", msg)
	return &UpstreamModelError{Message: msg, Code: code}
}

func openAIUpstreamErrorText(payload []byte) (string, string) {
	var probe struct {
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
		Msg     string          `json:"msg"`
		Type    jsonString      `json:"type"`
		Choices json.RawMessage `json:"choices"`
		Error   json.RawMessage `json:"error"`
	}
	if len(bytes.TrimSpace(payload)) == 0 || json.Unmarshal(payload, &probe) != nil {
		return "", ""
	}
	if msg, code := openAIErrorFieldText(probe.Error); msg != "" {
		if code == "" {
			code = jsonCodeText(probe.Code)
		}
		if code != "" && !codeAlreadyShown(msg, code) {
			msg += " (" + code + ")"
		}
		// The marker may sit at the TOP level while the error object keeps
		// its own type. The error branch returns first, so without this the
		// marker never reaches the message and every text-based classifier
		// downstream reads the rejection as an ordinary failure.
		if strings.EqualFold(string(probe.Type), toolOutputRejectionMarker) && !codeAlreadyShown(msg, string(probe.Type)) {
			msg += " (" + string(probe.Type) + ")"
		}
		return msg, code
	}
	// Qoder rejections that never became an error frame: {"code","message"}
	// with no choices. Gateways like Zhipu answer a wrong-endpoint call the
	// same way under "msg": {"code":1000,"msg":"…","success":false} with
	// HTTP 200 — surface it instead of parsing zero choices. A completion
	// chunk uses neither shape.
	code := jsonCodeText(probe.Code)
	text := strings.TrimSpace(probe.Message)
	if text == "" {
		text = strings.TrimSpace(probe.Msg)
	}
	if code != "" && text != "" && jsonFieldAbsent(probe.Choices) {
		return text + " (" + code + ")", code
	}
	// The same marker-in-type variant as the error-object shape above.
	if text != "" && jsonFieldAbsent(probe.Choices) &&
		strings.EqualFold(string(probe.Type), toolOutputRejectionMarker) && !codeAlreadyShown(text, string(probe.Type)) {
		return text + " (" + string(probe.Type) + ")", code
	}
	return "", ""
}

func openAIErrorFieldText(raw json.RawMessage) (string, string) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return "", ""
	}
	if raw[0] == '"' {
		var text string
		if json.Unmarshal(raw, &text) != nil {
			return "", ""
		}
		return strings.TrimSpace(text), ""
	}
	var probe struct {
		Message string          `json:"message"`
		Msg     string          `json:"msg"`
		Code    json.RawMessage `json:"code"`
		Type    jsonString      `json:"type"`
	}
	if json.Unmarshal(raw, &probe) != nil {
		return "", ""
	}
	msg := strings.TrimSpace(probe.Message)
	if msg == "" {
		msg = strings.TrimSpace(probe.Msg)
	}
	if msg == "" {
		return "", ""
	}
	code := jsonCodeText(probe.Code)
	if code != "" && !codeAlreadyShown(msg, code) {
		msg += " (" + code + ")"
	}
	// A gateway may carry the tool-output marker in the error type instead of
	// the code. Put it in the message so every text-based classifier sees the
	// marker the code-based path would have provided. Only this one marker is
	// promoted: the code slot keeps its meaning for every other error class.
	if strings.EqualFold(string(probe.Type), toolOutputRejectionMarker) && !codeAlreadyShown(msg, string(probe.Type)) {
		msg += " (" + string(probe.Type) + ")"
	}
	return msg, code
}

// jsonString is a JSON string field that tolerates any other JSON value.
//
// The frame-level "type" is the field the tool-output marker rides on, and a
// gateway that sends it as an object or an array must not make the whole
// payload fail to unmarshal: a failed unmarshal drops the frame, and with it
// the model's output or the upstream's error sentence.
type jsonString string

func (s *jsonString) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] != '"' {
		*s = ""
		return nil
	}
	var v string
	if err := json.Unmarshal(trimmed, &v); err != nil {
		*s = ""
		return nil
	}
	*s = jsonString(v)
	return nil
}

// jsonFieldAbsent reports whether a JSON field carries no usable value: it
// was missing, empty, or an explicit null. A gateway that answers a
// rejected tool call with "choices":null is the same shape as one that
// omits choices, and treating null as present hides the rejection.
func jsonFieldAbsent(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) == 0 || bytes.Equal(raw, []byte("null"))
}

// jsonCodeText reads a JSON string or number code. A number must not fail the
// object around it: code 110 arrives as both "110" and 110.
func jsonCodeText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return ""
		}
		return strings.TrimSpace(s)
	}
	if raw[0] == '-' || (raw[0] >= '0' && raw[0] <= '9') {
		var n json.Number
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if dec.Decode(&n) != nil {
			return ""
		}
		return n.String()
	}
	return ""
}

// codeAlreadyShown reports that code is already a token in msg. A substring
// check would treat 110 as present inside 1100 and hide the real code.
func codeAlreadyShown(msg, code string) bool {
	if code == "" {
		return false
	}
	rest := msg
	for {
		idx := strings.Index(rest, code)
		if idx < 0 {
			return false
		}
		end := idx + len(code)
		leftOK := idx == 0 || !isASCIIDigit(rest[idx-1])
		rightOK := end == len(rest) || !isASCIIDigit(rest[end])
		if leftOK && rightOK {
			return true
		}
		rest = rest[idx+1:]
	}
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func truncateUpstreamError(msg string) string {
	msg = strings.TrimSpace(msg)
	const maxRunes = 500
	runes := []rune(msg)
	if len(runes) <= maxRunes {
		return msg
	}
	return string(runes[:maxRunes]) + "..."
}

func streamHTTPStatusError(statusCode int, body []byte) error {
	return newHTTPStatusError(statusCode, body)
}

// LoadMaxOutputTokensCache returns the cached output token limit for a model (if any).
// Used by external packages (e.g. gui) that build request frames independently.
func LoadMaxOutputTokensCache(modelKey string) (int, bool) {
	if v, ok := maxOutputTokensCache.Load(modelKey); ok {
		if limit, isInt := v.(int); isInt {
			return limit, true
		}
	}
	return 0, false
}

// DoOpenAIRequestStream sends a streaming OpenAI-compatible chat request.
// It calls onToken for each text delta, then returns the fully assembled Response.
// If the server returns non-SSE JSON (ignoring the stream flag), it falls back
// to parsing the response as a regular JSON response.
func DoOpenAIRequestStream(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	tools []map[string]interface{},
	client *http.Client,
	onToken TokenCallback,
) (*Response, error) {
	return DoOpenAIRequestStreamWithReasoning(ctx, cfg, messages, tools, client, onToken, nil)
}

// DoOpenAIRequestStreamWithReasoning sends a streaming OpenAI-compatible chat request.
// It calls onToken for text deltas and onReasoning for reasoning_content deltas.
func DoOpenAIRequestStreamWithReasoning(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	tools []map[string]interface{},
	client *http.Client,
	onToken TokenCallback,
	onReasoning TokenCallback,
) (*Response, error) {
	return DoOpenAIRequestStreamWithOptions(ctx, cfg, messages, tools, client, onToken, onReasoning, OpenAIChatRequestOptions{Stream: true, Tools: tools})
}

// DoOpenAIRequestStreamWithOptions preserves the caller's explicit
// invocation policy through request serialization.
func DoOpenAIRequestStreamWithOptions(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	tools []map[string]interface{},
	client *http.Client,
	onToken TokenCallback,
	onReasoning TokenCallback,
	opts OpenAIChatRequestOptions,
) (*Response, error) {
	opts.Tools = tools
	if IsACPConfig(cfg) {
		return doRegisteredACPRequest(ctx, cfg, messages, tools, onToken, onReasoning)
	}
	if cfg.IsGoogleProtocol() {
		opts.Stream = true
		googleOpts, err := googleGenerateOptionsFromOpenAI(opts)
		if err != nil {
			return nil, err
		}
		return DoGoogleRequestStreamWithOptions(ctx, cfg, messages, client, onToken, onReasoning, googleOpts)
	}
	if cfg.IsGoogleInteractionsProtocol() {
		return DoGoogleInteractionsRequestStream(ctx, cfg, messages, client, onToken, onReasoning, opts)
	}
	// CodeGen opens an upstream SSE read for stream:true and aborts that read
	// after 2m0s without a chunk ("upstream stream idle timeout after 2m0s").
	// The SSE preamble arrives before any model byte, and streamingRequestContext
	// then releases the route deadline, leaving the gateway's upstream idle
	// timer in charge of the turn. A buffered completion keeps stream:false so
	// the caller's route deadline covers the whole body.
	if corelib.IsCodeGenURL(cfg.URL) {
		return completeCodeGenOpenAIChat(ctx, cfg, messages, tools, client, onToken, onReasoning, opts)
	}
	opts.Stream = true
	cfg = bindOpenCodeSession(ctx, cfg, messages)
	endpoint, reqBody, err := BuildOpenAIChatRequestData(cfg, messages, opts)
	if err != nil {
		return nil, err
	}
	traceFields := RequestTraceLogFields(ctx)
	upstreamModel := cfg.UpstreamModel()
	log.Printf("[LLM-stream] POST %s model=%s configured_model=%s %s", endpoint, upstreamModel, cfg.Model, traceFields)

	startedAt := time.Now()
	result, statusCode, body, err := openAISDKChatStream(ctx, cfg, reqBody, client, onToken, onReasoning)
	result, statusCode, body, err = recoverOpenAIMaxTokensRejection(ctx, cfg, reqBody, result, statusCode, body, err, "[LLM-stream]", func(retryBody []byte) (*Response, int, []byte, error) {
		return openAISDKChatStream(ctx, cfg, retryBody, client, onToken, onReasoning)
	})
	if err != nil {
		// Streaming can fail after an SSE prefix has already reached the host.
		// Return that assembled prefix unchanged so callers can avoid a retry
		// that would duplicate visible reasoning, text, or tool calls.
		if result != nil {
			return result, fmt.Errorf("[%s] %w", endpoint, err)
		}
		if statusCode == 0 {
			log.Printf("[LLM-stream] done %s model=%s configured_model=%s status=error elapsed=%s err=%v %s", endpoint, upstreamModel, cfg.Model, time.Since(startedAt).Round(time.Millisecond), err, traceFields)
			return nil, fmt.Errorf("[%s] %w", endpoint, err)
		}
		log.Printf("[LLM-stream] done %s model=%s configured_model=%s status=%d elapsed=%s body_len=%d err=%v request=%s %s", endpoint, upstreamModel, cfg.Model, statusCode, time.Since(startedAt).Round(time.Millisecond), len(body), err, SummarizeOpenAIChatRequestBody(reqBody), traceFields)
		if !TransparentRequestRetriesDisabled(ctx) {
			if compactMessages, retryOpts, ok := compactRetryChatRequest(cfg, statusCode, messages, tools, opts, true); ok {
				log.Printf("[LLM-stream] retry_compact_messages %s model=%s configured_model=%s reason=conservative_openai_compat_400_direct %s", endpoint, upstreamModel, cfg.Model, traceFields)
				endpoint, reqBody, err = BuildOpenAIChatRequestData(cfg, compactMessages, retryOpts)
				if err != nil {
					return nil, err
				}
				compactStartedAt := time.Now()
				result, statusCode, body, err = openAISDKChatStream(ctx, cfg, reqBody, client, onToken, onReasoning)
				if err != nil {
					if statusCode == 0 {
						log.Printf("[LLM-stream] retry_compact_messages done %s model=%s configured_model=%s status=error elapsed=%s err=%v %s", endpoint, upstreamModel, cfg.Model, time.Since(compactStartedAt).Round(time.Millisecond), err, traceFields)
						return nil, fmt.Errorf("[%s] %w", endpoint, err)
					}
					log.Printf("[LLM-stream] retry_compact_messages done %s model=%s configured_model=%s status=%d elapsed=%s body_len=%d err=%v request=%s %s", endpoint, upstreamModel, cfg.Model, statusCode, time.Since(compactStartedAt).Round(time.Millisecond), len(body), err, SummarizeOpenAIChatRequestBody(reqBody), traceFields)
					return nil, streamHTTPStatusError(statusCode, body)
				}
				log.Printf("[LLM-stream] retry_compact_messages done %s model=%s configured_model=%s status=%d elapsed=%s %s", endpoint, upstreamModel, cfg.Model, statusCode, time.Since(compactStartedAt).Round(time.Millisecond), traceFields)
			}
		}
		if err != nil {
			// Prefer structured HTTP error only for real non-OK statuses.
			// statusCode==0 must keep the transport/parse error (streamHTTPStatusError is nil).
			if se := streamHTTPStatusError(statusCode, body); se != nil {
				return nil, se
			}
			return nil, fmt.Errorf("[%s] %w", endpoint, err)
		}
	}
	log.Printf("[LLM-stream] done %s model=%s configured_model=%s status=%d elapsed=%s %s", endpoint, upstreamModel, cfg.Model, statusCode, time.Since(startedAt).Round(time.Millisecond), traceFields)
	return result, nil
}

// completeCodeGenOpenAIChat performs one CodeGen chat completion on the
// caller's route deadline and then delivers reasoning before the answer.
// The deadline stays attached for the whole body read. Output-limit recovery
// stays on this JSON call; it does not open an SSE read.
func completeCodeGenOpenAIChat(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	tools []map[string]interface{},
	client *http.Client,
	onToken TokenCallback,
	onReasoning TokenCallback,
	opts OpenAIChatRequestOptions,
) (*Response, error) {
	opts.Stream = false
	resp, err := DoOpenAIRequestWithOptions(ctx, cfg, messages, tools, client, opts)
	if err != nil || resp == nil || len(resp.Choices) == 0 {
		return resp, err
	}
	msg := resp.Choices[0].Message
	// One-shot delivery. Reasoning first matches a stream. Line filters keep
	// an unterminated tail until Flush, and that Flush runs after the answer
	// callback, so a finished reasoning document has to end on a line boundary
	// or the answer is emitted before the thought.
	if onReasoning != nil && msg.ReasoningContent != "" {
		reasoning := msg.ReasoningContent
		if !strings.HasSuffix(reasoning, "\n") {
			reasoning += "\n"
		}
		onReasoning(reasoning)
	}
	if onToken != nil && msg.Content != "" {
		onToken(msg.Content)
	}
	return resp, nil
}

// recoverOpenAIMaxTokensRejection repeats one chat completion when the
// endpoint rejects the output-length field or its value. send must stay on
// the same wire as the failed attempt. A buffered CodeGen completion retries
// through the JSON client; opening the stream client would arm the upstream
// idle timer again. The request owner that disabled transparent retries sees
// the original rejection and does not get a hidden successor.
func recoverOpenAIMaxTokensRejection(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	reqBody []byte,
	result *Response,
	statusCode int,
	body []byte,
	err error,
	logTag string,
	send func([]byte) (*Response, int, []byte, error),
) (*Response, int, []byte, error) {
	if err == nil || TransparentRequestRetriesDisabled(ctx) {
		return result, statusCode, body, err
	}
	traceFields := RequestTraceLogFields(ctx)
	// The endpoint doesn't accept max_tokens at all. Retry once without the
	// parameter and cache so later requests skip it.
	if (statusCode == 400 || statusCode == 422) && looksLikeUnsupportedMaxTokensParam(string(body), err.Error()) {
		log.Printf("%s max_tokens_unsupported model=%s — retrying without max_tokens/max_output_tokens %s",
			logTag, cfg.Model, traceFields)
		var reqMap map[string]interface{}
		if json.Unmarshal(reqBody, &reqMap) == nil {
			delete(reqMap, "max_tokens")
			delete(reqMap, "max_output_tokens")
			delete(reqMap, "max_completion_tokens")
			if retryBody, marshalErr := json.Marshal(reqMap); marshalErr == nil {
				result, statusCode, body, err = send(retryBody)
				if err == nil {
					cacheKey := strings.ToLower(strings.TrimSpace(cfg.Model))
					maxOutputTokensCache.Store(cacheKey, 0)
					log.Printf("%s max_tokens_unsupported succeeded model=%s — cached skip %s",
						logTag, cfg.Model, traceFields)
				}
			}
		}
	}
	// Binary-halve a value the endpoint calls too high. Do not parse a number
	// out of the error text.
	if err != nil && (statusCode == 400 || statusCode == 422) && looksLikeMaxTokensError(string(body), err.Error()) {
		// Halve the value that was rejected. A cached ceiling can be far below
		// EffectiveMaxOutputTokens; starting from the config ceiling would
		// retry a larger limit than the one the endpoint just refused.
		currentLimit := rejectedMaxOutputTokens(reqBody, cfg.EffectiveMaxOutputTokens())
		const minOutputTokens = 1024
		const maxDowngradeAttempts = 6 // 65536 → 32768 → 16384 → 8192 → 4096 → 2048 → 1024
		for attempt := 0; attempt < maxDowngradeAttempts && currentLimit > minOutputTokens; attempt++ {
			currentLimit /= 2
			if currentLimit < minOutputTokens {
				currentLimit = minOutputTokens
			}
			log.Printf("%s max_tokens_downgrade model=%s attempt=%d trying=%d %s",
				logTag, cfg.Model, attempt+1, currentLimit, traceFields)
			var reqMap map[string]interface{}
			if json.Unmarshal(reqBody, &reqMap) != nil {
				break
			}
			reqMap["max_tokens"] = currentLimit
			delete(reqMap, "max_completion_tokens")
			retryBody, marshalErr := json.Marshal(reqMap)
			if marshalErr != nil {
				break
			}
			retryStartedAt := time.Now()
			result, statusCode, body, err = send(retryBody)
			if err == nil {
				log.Printf("%s max_tokens_downgrade succeeded model=%s limit=%d elapsed=%s %s",
					logTag, cfg.Model, currentLimit, time.Since(retryStartedAt).Round(time.Millisecond), traceFields)
				cacheKey := strings.ToLower(strings.TrimSpace(cfg.Model))
				maxOutputTokensCache.Store(cacheKey, currentLimit)
				break
			}
			if !looksLikeMaxTokensError(string(body), err.Error()) {
				break
			}
		}
	}
	return result, statusCode, body, err
}

// rejectedMaxOutputTokens is the output cap on the request the endpoint
// refused. The next probe halves that number. A missing cap falls back to
// the config ceiling, which is what the request builder would have sent.
func rejectedMaxOutputTokens(reqBody []byte, fallback int) int {
	var reqMap map[string]interface{}
	if json.Unmarshal(reqBody, &reqMap) != nil {
		return fallback
	}
	for _, key := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		if n, ok := openAIChatInt(reqMap[key]); ok && n > 0 {
			return n
		}
	}
	return fallback
}

// DoAnthropicRequestStream sends a streaming Anthropic chat request.
// It calls onToken for each text delta, then returns the fully assembled Response.
func DoAnthropicRequestStream(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	tools []map[string]interface{},
	client *http.Client,
	onToken TokenCallback,
) (*Response, error) {
	return DoAnthropicRequestStreamWithReasoning(ctx, cfg, messages, tools, client, onToken, nil)
}

// DoAnthropicRequestStreamWithReasoning sends a streaming Anthropic request and
// forwards thinking_delta events through onReasoning so hosts can keep the
// thinking panel open while the model is still working.
func DoAnthropicRequestStreamWithReasoning(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	tools []map[string]interface{},
	client *http.Client,
	onToken TokenCallback,
	onReasoning TokenCallback,
) (*Response, error) {
	return DoAnthropicRequestStreamWithOptions(ctx, cfg, messages, tools, client, onToken, onReasoning, AnthropicMessagesRequestOptions{
		Stream: true, Tools: tools, ExplicitToolReplacement: true,
	})
}

// DoAnthropicRequestStreamWithOptions sends a streaming Anthropic request using
// explicit caller-supplied options (such as MaxTokens without empty tools).
func DoAnthropicRequestStreamWithOptions(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	tools []map[string]interface{},
	client *http.Client,
	onToken TokenCallback,
	onReasoning TokenCallback,
	opts AnthropicMessagesRequestOptions,
) (*Response, error) {
	opts.Stream = true
	if len(opts.Tools) == 0 && len(tools) > 0 {
		opts.Tools = tools
	}
	endpoint, data, err := BuildAnthropicMessagesRequestData(cfg, messages, opts)
	if err != nil {
		return nil, err
	}
	traceFields := RequestTraceLogFields(ctx)
	upstreamModel := cfg.UpstreamModel()
	log.Printf("[LLM-stream] POST %s model=%s configured_model=%s protocol=anthropic sdk=anthropic-sdk-go %s", endpoint, upstreamModel, cfg.Model, traceFields)
	startedAt := time.Now()
	result, statusCode, body, err := anthropicSDKMessageStream(ctx, cfg, data, client, onToken, onReasoning)
	// statusCode==0: no HTTP response (network/cancel). newHTTPStatusError is nil then.
	if se := streamHTTPStatusError(statusCode, body); se != nil {
		log.Printf("[LLM-stream] done %s model=%s configured_model=%s protocol=anthropic status=%d elapsed=%s body_len=%d err=%v %s", endpoint, upstreamModel, cfg.Model, statusCode, time.Since(startedAt).Round(time.Millisecond), len(body), err, traceFields)
		if result != nil {
			return result, se
		}
		return nil, se
	}
	if err != nil {
		log.Printf("[LLM-stream] done %s model=%s configured_model=%s protocol=anthropic status=%d elapsed=%s body_len=%d err=%v %s", endpoint, upstreamModel, cfg.Model, statusCode, time.Since(startedAt).Round(time.Millisecond), len(body), err, traceFields)
		if result != nil {
			return result, fmt.Errorf("[%s] %w", endpoint, err)
		}
		return nil, fmt.Errorf("[%s] %w", endpoint, err)
	}
	log.Printf("[LLM-stream] done %s model=%s configured_model=%s protocol=anthropic status=%d elapsed=%s %s", endpoint, upstreamModel, cfg.Model, statusCode, time.Since(startedAt).Round(time.Millisecond), traceFields)
	return result, nil
}

// parseSSEStream reads an OpenAI-compatible SSE stream, calling onToken for
// each text delta, and returns the fully assembled Response.
//
// New streaming callers that also need provider reasoning deltas should use
// parseSSEStreamWithReasoning.  Keep this wrapper for existing internal tests
// and callers that intentionally only render answer text.
func parseSSEStream(body io.Reader, onToken TokenCallback) (*Response, error) {
	return parseSSEStreamWithReasoning(body, onToken, nil)
}

// thinkOpenMarkers and thinkCloseMarkers are the inline reasoning wrappers
// that must not become the answer. Some gateways HTML-escape the brackets, and
// markdown then paints "&lt;think&gt;" as the literal tag the user circled.
var thinkOpenMarkers = []string{"<think>", "&lt;think&gt;"}
var thinkCloseMarkers = []string{"</think>", "&lt;/think&gt;"}

// thinkMarkerOverlap is the longest marker minus one byte. A complete marker
// that needs a newly arrived byte cannot start further back than this.
var thinkMarkerOverlap = func() int {
	best := 1
	for _, tags := range [][]string{thinkOpenMarkers, thinkCloseMarkers} {
		for _, tag := range tags {
			if len(tag) > best {
				best = len(tag)
			}
		}
	}
	return best - 1
}()

// DivertInlineThinkTags moves those blocks out of a visible token stream.
// write is stateful across deltas. flush releases a held tag suffix when the
// model call ends; an unclosed block is reasoning, not the answer.
func DivertInlineThinkTags(onVisible, onReasoning TokenCallback) (write func(string), flush func()) {
	filter := newOpenAIThinkTagStreamFilter(onVisible, onReasoning)
	return filter.Write, filter.Flush
}

// SplitInlineThinkTags is the whole-string form of DivertInlineThinkTags.
// Either close marker ends either open marker, so an escaped close cannot
// leave the answer inside an unclosed literal block. The inside of each
// block is reasoning. A close with no earlier open in this completion is
// the vLLM prefill shape: the template already opened the thought, so the
// prefix is reasoning and only the text after that closer is the answer.
// One such close is consumed. A later close stays visible text. Visible
// text is otherwise unchanged.
func SplitInlineThinkTags(content string) (visible, reasoning string) {
	if content == "" || !strings.ContainsAny(content, "<&") {
		return content, ""
	}
	return splitInlineThinkTagsWalk(content)
}

func isBlankLineBreakAt(s string, at int) bool {
	if at < 0 || at >= len(s) {
		return false
	}
	j := at
	if s[j] == '\r' {
		j++
	}
	if j >= len(s) || s[j] != '\n' {
		return false
	}
	j++
	for j < len(s) {
		switch s[j] {
		case ' ', '\t', '\r':
			j++
		case '\n':
			return true
		default:
			return false
		}
	}
	return false
}

// skipMarkdownFencedCodeBlock checks whether a CommonMark fenced code block
// opens at lineStart. If so, it returns the index right after the closing fence
// line (or len(s) if unclosed). Otherwise it returns -1.
func skipMarkdownFencedCodeBlock(s string, lineStart int) int {
	p := lineStart
	for p < len(s) && (s[p] == ' ' || s[p] == '\t') {
		p++
	}
	if p >= len(s) {
		return -1
	}
	ch := s[p]
	if ch != '`' && ch != '~' {
		return -1
	}
	fenceLen := 0
	for p+fenceLen < len(s) && s[p+fenceLen] == ch {
		fenceLen++
	}
	if fenceLen < 3 {
		return -1
	}
	nl := strings.IndexByte(s[p+fenceLen:], '\n')
	if nl < 0 {
		nl = len(s)
	} else {
		nl += p + fenceLen
	}
	if ch == '`' {
		// CommonMark: backtick fence info strings cannot contain backticks.
		if strings.IndexByte(s[p+fenceLen:nl], '`') >= 0 {
			return -1
		}
	}
	line := len(s)
	if nl < len(s) {
		line = nl + 1
	}
	for line < len(s) {
		nextNl := strings.IndexByte(s[line:], '\n')
		if nextNl < 0 {
			nextNl = len(s)
		} else {
			nextNl += line
		}
		q := line
		for q < nextNl && (s[q] == ' ' || s[q] == '\t') {
			q++
		}
		closeLen := 0
		for q+closeLen < nextNl && s[q+closeLen] == ch {
			closeLen++
		}
		if closeLen >= fenceLen {
			tail := q + closeLen
			for tail < nextNl && (s[tail] == ' ' || s[tail] == '\t' || s[tail] == '\r') {
				tail++
			}
			if tail == nextNl {
				if nextNl < len(s) {
					return nextNl + 1
				}
				return len(s)
			}
		}
		if nextNl < len(s) {
			line = nextNl + 1
		} else {
			line = len(s)
		}
	}
	return len(s)
}

func matchThinkMarkerLenAt(s string, at int, markers []string) int {
	best := 0
	for _, tag := range markers {
		if len(tag) > best && at+len(tag) <= len(s) && matchInlineThinkASCIIFold(s[at:at+len(tag)], tag) {
			best = len(tag)
		}
	}
	return best
}

// findThinkMarkerOutsideCode finds the earliest think open (and optionally
// close) marker in s[from:] that is not inside a Markdown fenced code block or
// inline code span.
func findThinkMarkerOutsideCode(s string, from int, includeClose bool) (idx, n int, isClose bool) {
	if !strings.ContainsAny(s[from:], "`~") {
		openIdx, openN := thinkMarkerAt(s[from:], thinkOpenMarkers)
		if includeClose {
			closeIdx, closeN := thinkMarkerAt(s[from:], thinkCloseMarkers)
			if closeIdx >= 0 && (openIdx < 0 || closeIdx < openIdx) {
				return from + closeIdx, closeN, true
			}
		}
		if openIdx >= 0 {
			return from + openIdx, openN, false
		}
		return -1, 0, false
	}

	var failedInlineUntil map[int]int
	pos := from
	for pos < len(s) {
		if pos == 0 || s[pos-1] == '\n' {
			if fenceEnd := skipMarkdownFencedCodeBlock(s, pos); fenceEnd >= 0 {
				if fenceEnd >= len(s) {
					return -1, 0, false
				}
				pos = fenceEnd
				continue
			}
		}
		ch := s[pos]
		if ch == '`' {
			ticks := 1
			for pos+ticks < len(s) && s[pos+ticks] == '`' {
				ticks++
			}
			if failedInlineUntil != nil {
				if knownEnd, ok := failedInlineUntil[ticks]; ok && pos < knownEnd {
					pos += ticks
					continue
				}
			}
			j := pos + ticks
			closedAt := -1
			for j < len(s) {
				jc := s[j]
				if jc == '\n' || jc == '\r' {
					if isBlankLineBreakAt(s, j) {
						break
					}
					j++
					continue
				}
				if jc == '`' {
					closeTicks := 1
					for j+closeTicks < len(s) && s[j+closeTicks] == '`' {
						closeTicks++
					}
					if closeTicks == ticks {
						closedAt = j + closeTicks
						break
					}
					j += closeTicks
					continue
				}
				j++
			}
			if closedAt >= 0 {
				pos = closedAt
				continue
			}
			if failedInlineUntil == nil {
				failedInlineUntil = make(map[int]int)
			}
			failedInlineUntil[ticks] = j
			pos += ticks
			continue
		}
		if ch == '<' || ch == '&' {
			openN := matchThinkMarkerLenAt(s, pos, thinkOpenMarkers)
			closeN := 0
			if includeClose {
				closeN = matchThinkMarkerLenAt(s, pos, thinkCloseMarkers)
			}
			if closeN > 0 && openN == 0 {
				return pos, closeN, true
			}
			if openN > 0 {
				return pos, openN, false
			}
		}
		pos++
	}
	return -1, 0, false
}

func splitInlineThinkTagsWalk(content string) (visible, reasoning string) {
	var vis strings.Builder
	var parts []string
	i := 0
	inside := false
	implicitClosed := false
	sawExplicitOpen := false
	var cur strings.Builder
	for i < len(content) {
		if !inside {
			includeClose := !implicitClosed && !sawExplicitOpen
			idx, n, isClose := findThinkMarkerOutsideCode(content, i, includeClose)
			if idx < 0 {
				vis.WriteString(content[i:])
				break
			}
			if isClose {
				if text := strings.TrimSpace(content[i:idx]); text != "" {
					parts = append(parts, text)
				}
				implicitClosed = true
				i = idx + n
				continue
			}
			vis.WriteString(content[i:idx])
			sawExplicitOpen = true
			inside = true
			i = idx + n
			continue
		}
		relIdx, n := thinkMarkerAt(content[i:], thinkCloseMarkers)
		if relIdx < 0 {
			cur.WriteString(content[i:])
			break
		}
		cur.WriteString(content[i : i+relIdx])
		if text := strings.TrimSpace(cur.String()); text != "" {
			parts = append(parts, text)
		}
		cur.Reset()
		inside = false
		i += relIdx + n
	}
	if text := strings.TrimSpace(cur.String()); text != "" {
		parts = append(parts, text)
	}
	return vis.String(), strings.Join(parts, "\n")
}

func thinkMarkerAt(s string, markers []string) (idx, n int) {
	idx = -1
	for _, tag := range markers {
		at := indexInlineThinkASCIIFold(s, tag)
		if at < 0 {
			continue
		}
		if idx < 0 || at < idx || (at == idx && len(tag) > n) {
			idx = at
			n = len(tag)
		}
	}
	return idx, n
}

// indexInlineThinkASCIIFold finds tag in s. Only ASCII letters fold, so a rune
// whose lowercase form is longer (İ) cannot shift the cut into the middle of a
// character or past the answer. Markers start with '<' or '&', which do not
// fold, so the scan jumps to that byte.
func indexInlineThinkASCIIFold(s, tag string) int {
	if tag == "" || len(s) < len(tag) {
		return -1
	}
	first := tag[0]
	for i := 0; i+len(tag) <= len(s); {
		rel := strings.IndexByte(s[i:], first)
		if rel < 0 {
			return -1
		}
		i += rel
		if i+len(tag) > len(s) {
			return -1
		}
		if matchInlineThinkASCIIFold(s[i:i+len(tag)], tag) {
			return i
		}
		i++
	}
	return -1
}

// rawContentHasLiteralThinkTag reports a literal <think> open. The historical
// backslash trim is tied to that form. An escaped tag must not trim a leading
// backslash off the answer, and the check must not copy the whole buffer.
func rawContentHasLiteralThinkTag(s string) bool {
	return indexInlineThinkASCIIFold(s, "<think>") >= 0
}

func matchInlineThinkASCIIFold(s, tag string) bool {
	if len(s) != len(tag) {
		return false
	}
	for i := 0; i < len(s); i++ {
		a := s[i]
		if a >= 'A' && a <= 'Z' {
			a += 'a' - 'A'
		}
		if a != tag[i] {
			return false
		}
	}
	return true
}

func partialThinkMarkerSuffixLen(s string, markers []string) int {
	best := 0
	for _, tag := range markers {
		if n := partialThinkTagSuffixLen(s, tag); n > best {
			best = n
		}
	}
	return best
}

// openAIThinkTagStreamFilter separates a provider's inline <think>...</think>
// content while it is still streaming. Compatible providers may split either
// tag across deltas, so this keeps the possible tag suffix buffered until the
// following delta confirms whether it is visible text or reasoning.
//
// Successive blocks are separate thoughts. A newline is inserted once, at the
// first chunk of the next block, so "<think>a</think><think>b</think>" becomes
// "a\nb". Chunks of the same block stay glued, including a close tag that
// arrives in the following delta.
//
// vLLM's Qwen chat template opens <think> in the prompt, so the completion
// often contains only the closer. expectPrefillThink holds that prefix until
// the closer, an earlier open tag, a reasoning channel, or the end of the
// stream. The closer moves the held prefix onto the reasoning lane once and
// sends one leading U+0002 so the next splitter closes its own window. A
// splitter that has not published the prefix swallows that marker, so the
// bubble is not reset. A stream that was not held still publishes the prefix
// as the answer, and the closer drops an already published prefix with one
// leading U+0002 that the next splitter forwards.
type mdStreamLineState uint8

const (
	mdLineStart mdStreamLineState = iota
	mdLineBody
	mdFenceInfo
)

// MarkdownCodeStreamState tracks Markdown fenced code blocks and single-line
// inline code spans incrementally across streamed visible deltas so literal
// <think> / </think> examples inside code are not mistaken for reasoning tags.
type MarkdownCodeStreamState struct {
	lineState   mdStreamLineState
	fenceChar   byte
	fenceLen    int
	inlineTicks int
}

// Reset clears the markdown code tracking state (e.g. when entering a real
// <think> block or retracting an implicit prefix).
func (m *MarkdownCodeStreamState) Reset() {
	*m = MarkdownCodeStreamState{}
}

// InCode reports whether the stream is currently inside a fenced code block
// or an inline code span.
func (m *MarkdownCodeStreamState) InCode() bool {
	return m.fenceLen > 0 || m.inlineTicks > 0
}

// ScanVisible scans s, advancing m across visible text until one of:
//   - a complete marker in openMarkers (or closeMarkers when non-empty) is
//     found outside Markdown code: markerPos >= 0, markerLen > 0, isClose set;
//   - a trailing partial marker or split fence/backtick run must be held until
//     more bytes arrive (!force): markerPos == -1, emitLen < len(s);
//   - all of s is safe to emit as visible text: markerPos == -1, emitLen == len(s).
func (m *MarkdownCodeStreamState) ScanVisible(s string, openMarkers, closeMarkers []string, force bool) (emitLen, markerPos, markerLen int, isClose bool) {
	pos := 0
	for pos < len(s) {
		if m.fenceLen > 0 {
			if m.lineState == mdFenceInfo {
				nl := strings.IndexByte(s[pos:], '\n')
				if nl < 0 {
					return len(s), -1, 0, false
				}
				pos += nl + 1
				m.lineState = mdLineStart
				continue
			}
			if m.lineState == mdLineStart {
				for pos < len(s) && (s[pos] == ' ' || s[pos] == '\t') {
					pos++
				}
				if pos >= len(s) {
					return len(s), -1, 0, false
				}
				if s[pos] == '\n' {
					pos++
					continue
				}
				if s[pos] == m.fenceChar {
					runStart := pos
					n := 0
					for pos+n < len(s) && s[pos+n] == m.fenceChar {
						n++
					}
					if !force && pos+n == len(s) {
						return runStart, -1, 0, false
					}
					if n >= m.fenceLen {
						tail := pos + n
						for tail < len(s) && (s[tail] == ' ' || s[tail] == '\t' || s[tail] == '\r') {
							tail++
						}
						if tail == len(s) {
							if !force {
								return runStart, -1, 0, false
							}
							m.fenceChar = 0
							m.fenceLen = 0
							m.lineState = mdLineStart
							return len(s), -1, 0, false
						}
						if s[tail] == '\n' {
							m.fenceChar = 0
							m.fenceLen = 0
							m.lineState = mdLineStart
							pos = tail + 1
							continue
						}
					}
					m.lineState = mdLineBody
					pos += n
					continue
				}
				m.lineState = mdLineBody
			}
			nl := strings.IndexByte(s[pos:], '\n')
			if nl < 0 {
				return len(s), -1, 0, false
			}
			pos += nl + 1
			m.lineState = mdLineStart
			continue
		}

		if m.inlineTicks > 0 {
			ch := s[pos]
			if ch == '\n' {
				m.inlineTicks = 0
				m.lineState = mdLineStart
				pos++
				continue
			}
			if ch == '`' {
				runStart := pos
				n := 0
				for pos+n < len(s) && s[pos+n] == '`' {
					n++
				}
				if !force && pos+n == len(s) {
					return runStart, -1, 0, false
				}
				if n == m.inlineTicks {
					m.inlineTicks = 0
				}
				pos += n
				continue
			}
			pos++
			continue
		}

		// Outside code.
		ch := s[pos]
		if ch == '\n' {
			m.lineState = mdLineStart
			pos++
			continue
		}
		if m.lineState == mdLineStart && (ch == ' ' || ch == '\t') {
			pos++
			continue
		}
		if ch == '`' || (m.lineState == mdLineStart && ch == '~') {
			runStart := pos
			n := 0
			for pos+n < len(s) && s[pos+n] == ch {
				n++
			}
			if !force && pos+n == len(s) {
				return runStart, -1, 0, false
			}
			if m.lineState == mdLineStart && n >= 3 {
				if ch == '~' {
					m.fenceChar = '~'
					m.fenceLen = n
					m.lineState = mdFenceInfo
					pos += n
					continue
				}
				// Backtick fence vs inline 3+ backtick code span: CommonMark
				// forbids backticks in a backtick fence info string.
				nl := strings.IndexByte(s[pos+n:], '\n')
				infoEnd := len(s)
				if nl >= 0 {
					infoEnd = pos + n + nl
				}
				if strings.IndexByte(s[pos+n:infoEnd], '`') >= 0 {
					m.inlineTicks = n
					m.lineState = mdLineBody
					pos += n
					continue
				}
				if nl < 0 && !force {
					return runStart, -1, 0, false
				}
				m.fenceChar = '`'
				m.fenceLen = n
				m.lineState = mdFenceInfo
				pos += n
				continue
			}
			if ch == '`' {
				m.inlineTicks = n
				m.lineState = mdLineBody
				pos += n
				continue
			}
			m.lineState = mdLineBody
			pos += n
			continue
		}
		if ch == '<' || ch == '&' {
			openN := matchThinkMarkerLenAt(s, pos, openMarkers)
			closeN := 0
			if len(closeMarkers) > 0 {
				closeN = matchThinkMarkerLenAt(s, pos, closeMarkers)
			}
			if closeN > 0 && openN == 0 {
				return pos, pos, closeN, true
			}
			if openN > 0 {
				return pos, pos, openN, false
			}
			if !force {
				rem := s[pos:]
				if partialThinkMarkerSuffixLen(rem, openMarkers) == len(rem) ||
					(len(closeMarkers) > 0 && partialThinkMarkerSuffixLen(rem, closeMarkers) == len(rem)) {
					return pos, -1, 0, false
				}
			}
		}
		m.lineState = mdLineBody
		pos++
	}
	return len(s), -1, 0, false
}

type openAIThinkTagStreamFilter struct {
	onVisible         TokenCallback
	onReasoning       TokenCallback
	inside            bool
	separateNext      bool
	blockHadReasoning bool
	reasoningEndedNL  bool
	sawExplicitOpen   bool
	implicitClosed    bool
	implicitEmitted   bool
	prefillHold       bool
	prefillScan       int
	mdCode            MarkdownCodeStreamState
	emittedImplicit   strings.Builder
	pending           strings.Builder
}

func newOpenAIThinkTagStreamFilter(onVisible, onReasoning TokenCallback) *openAIThinkTagStreamFilter {
	return &openAIThinkTagStreamFilter{onVisible: onVisible, onReasoning: onReasoning}
}

func (f *openAIThinkTagStreamFilter) Write(delta string) {
	if f == nil || delta == "" {
		return
	}
	// An upstream filter already classified the prefix. Close this window too.
	// Forward the marker only when this filter already published that prefix.
	// A hold upstream never published it, and forwarding would reset a bubble
	// that never showed the thought.
	if strings.HasPrefix(delta, "\x02") {
		emitted := f.implicitEmitted
		f.emittedImplicit.Reset()
		f.implicitEmitted = false
		f.implicitClosed = true
		f.pending.Reset()
		f.inside = false
		f.prefillHold = false
		f.prefillScan = 0
		f.mdCode.Reset()
		if emitted && f.onVisible != nil {
			f.onVisible("\x02")
		}
		if len(delta) > 1 {
			f.Write(delta[1:])
		}
		return
	}
	// The template already opened the thought. These bytes are not the answer
	// until a closer, an earlier open tag, or the end of the stream says so.
	if f.prefillHold && f.implicitWindowOpen() {
		f.pending.WriteString(delta)
		f.drain(false)
		return
	}
	// Ordinary answer tokens have neither bracket nor markdown code/line
	// boundaries. Skip the scan; the cloud turn already runs this filter more
	// than once.
	if !f.inside && f.pending.Len() == 0 && !f.mdCode.InCode() && !strings.ContainsAny(delta, "<&`~\n") {
		if f.mdCode.lineState == mdLineStart && strings.TrimLeft(delta, " \t") != "" {
			f.mdCode.lineState = mdLineBody
		}
		f.emitVisible(delta)
		return
	}
	f.pending.WriteString(delta)
	f.drain(false)
}

func (f *openAIThinkTagStreamFilter) Flush() {
	if f != nil {
		f.drain(true)
	}
}

func (f *openAIThinkTagStreamFilter) drain(force bool) {
	for {
		s := f.pending.String()
		if s == "" {
			return
		}
		if !f.inside {
			switch f.holdPrefill(s, force) {
			case prefillHoldContinue:
				continue
			case prefillHoldStop:
				return
			}
			var closeMarkers []string
			if f.implicitWindowOpen() {
				closeMarkers = thinkCloseMarkers
			}
			emitLen, markerPos, markerLen, isClose := f.mdCode.ScanVisible(s, thinkOpenMarkers, closeMarkers, force)
			if markerPos >= 0 {
				if isClose {
					f.retractImplicitPrefix(s[:markerPos])
					f.mdCode.Reset()
					f.pending.Reset()
					if rest := s[markerPos+markerLen:]; rest != "" {
						f.pending.WriteString(rest)
					}
					continue
				}
				if f.implicitWindowOpen() {
					// Text before a real open stays the answer. Forget the
					// implicit copy without retracting what was already shown.
					f.emittedImplicit.Reset()
					f.implicitEmitted = false
				}
				f.sawExplicitOpen = true
				if markerPos > 0 {
					f.emitVisible(s[:markerPos])
				}
				f.inside = true
				f.pending.Reset()
				f.pending.WriteString(s[markerPos+markerLen:])
				continue
			}
			if emitLen < len(s) && !force {
				if emitLen > 0 {
					f.emitVisible(s[:emitLen])
				}
				f.pending.Reset()
				f.pending.WriteString(s[emitLen:])
				return
			}
			f.emitVisible(s)
			f.pending.Reset()
			return
		}

		if idx, n := thinkMarkerAt(s, thinkCloseMarkers); idx >= 0 {
			if idx > 0 {
				f.emitReasoning(s[:idx])
			}
			f.inside = false
			if f.blockHadReasoning {
				f.separateNext = true
			}
			f.blockHadReasoning = false
			f.pending.Reset()
			f.pending.WriteString(s[idx+n:])
			continue
		}
		if suffixLen := partialThinkMarkerSuffixLen(s, thinkCloseMarkers); suffixLen > 0 && !force {
			if len(s) > suffixLen {
				f.emitReasoning(s[:len(s)-suffixLen])
			}
			f.pending.Reset()
			f.pending.WriteString(s[len(s)-suffixLen:])
			return
		}
		f.emitReasoning(s)
		f.pending.Reset()
		return
	}
}

// emitReasoning forwards one reasoning chunk. The first chunk of a block that
// follows another block gets a single leading newline, unless one side already
// has that break. Same-block chunks do not.
func (f *openAIThinkTagStreamFilter) emitReasoning(delta string) {
	if f == nil || delta == "" || f.onReasoning == nil {
		return
	}
	if f.separateNext {
		f.separateNext = false
		if !f.reasoningEndedNL && !strings.HasPrefix(delta, "\n") {
			delta = "\n" + delta
		}
	}
	f.blockHadReasoning = true
	f.reasoningEndedNL = strings.HasSuffix(delta, "\n")
	f.onReasoning(delta)
}

func (f *openAIThinkTagStreamFilter) implicitWindowOpen() bool {
	return f != nil && !f.inside && !f.implicitClosed && !f.sawExplicitOpen
}

func (f *openAIThinkTagStreamFilter) emitVisible(delta string) {
	if f == nil || delta == "" {
		return
	}
	if f.implicitWindowOpen() {
		f.emittedImplicit.WriteString(delta)
		f.implicitEmitted = true
	}
	if f.onVisible != nil {
		f.onVisible(delta)
	}
}

// retractImplicitPrefix moves the not-yet-closed prefix onto the reasoning
// lane and drops the closer. U+0002 is sent only when that prefix was already
// published as visible text. A single Write that still holds the whole
// completion emits reasoning and the answer, with no retract.
func (f *openAIThinkTagStreamFilter) retractImplicitPrefix(pendingPrefix string) {
	combined := f.emittedImplicit.String() + pendingPrefix
	emitted := f.implicitEmitted
	f.emittedImplicit.Reset()
	f.implicitEmitted = false
	f.implicitClosed = true
	if text := strings.TrimSpace(combined); text != "" {
		f.emitReasoning(text)
	}
	if f.blockHadReasoning {
		f.separateNext = true
	}
	f.blockHadReasoning = false
	if emitted && f.onVisible != nil {
		f.onVisible("\x02")
	}
}

// expectPrefillThink marks a completion whose chat template already wrote
// the opening <think>. The prefix stays in pending until it can be classified.
func (f *openAIThinkTagStreamFilter) expectPrefillThink() {
	if f != nil {
		f.prefillHold = true
	}
}

// releasePrefillHold ends the hold because the provider already separated
// the thought onto a reasoning channel. Held content is the answer. A later
// orphan close on that answer still uses the unflagged retract.
func (f *openAIThinkTagStreamFilter) releasePrefillHold() {
	if f == nil || !f.prefillHold {
		return
	}
	f.prefillHold = false
	f.prefillScan = 0
	if f.inside || !f.implicitWindowOpen() || f.pending.Len() == 0 {
		return
	}
	held := f.pending.String()
	f.pending.Reset()
	f.emitVisible(held)
}

type prefillHoldStep int

const (
	prefillHoldPassthrough prefillHoldStep = iota
	prefillHoldContinue
	prefillHoldStop
)

// holdPrefill classifies a prefix the template may have opened. A closer
// parks the prefix as reasoning, tells the next splitter the window is
// closed, and streams the rest. An earlier open tag means the prefix was
// the answer. No marker stays buffered, and the end of the stream publishes
// that buffer as the answer. The scan covers only the new tail plus the
// longest marker; the whole prefix stays buffered so the close still carries
// the thought.
func (f *openAIThinkTagStreamFilter) holdPrefill(s string, force bool) prefillHoldStep {
	if f == nil || !f.prefillHold || !f.implicitWindowOpen() {
		return prefillHoldPassthrough
	}
	openIdx, openN, closeIdx, closeN := f.prefillMarkers(s)
	if closeIdx >= 0 && (openIdx < 0 || closeIdx < openIdx) {
		prefix := s[:closeIdx]
		f.prefillHold = false
		f.prefillScan = 0
		f.implicitClosed = true
		f.pending.Reset()
		if text := strings.TrimSpace(prefix); text != "" {
			f.emitReasoning(text)
		}
		if f.blockHadReasoning {
			f.separateNext = true
		}
		f.blockHadReasoning = false
		// The next splitter still has its implicit window open. One leading
		// U+0002 closes it. That splitter swallows the marker when it has not
		// published the prefix, so the bubble is not reset.
		if f.onVisible != nil {
			f.onVisible("\x02")
		}
		if rest := s[closeIdx+closeN:]; rest != "" {
			f.pending.WriteString(rest)
		}
		return prefillHoldContinue
	}
	if openIdx >= 0 {
		f.sawExplicitOpen = true
		f.prefillHold = false
		f.prefillScan = 0
		f.pending.Reset()
		if openIdx > 0 {
			f.emitVisible(s[:openIdx])
		}
		f.inside = true
		if rest := s[openIdx+openN:]; rest != "" {
			f.pending.WriteString(rest)
		}
		return prefillHoldContinue
	}
	if !force {
		next := len(s) - thinkMarkerOverlap
		if next < 0 {
			next = 0
		}
		f.prefillScan = next
		return prefillHoldStop
	}
	f.prefillHold = false
	f.prefillScan = 0
	f.pending.Reset()
	f.emitVisible(s)
	return prefillHoldStop
}

// prefillMarkers searches the unscanned tail. Indexes are into s.
func (f *openAIThinkTagStreamFilter) prefillMarkers(s string) (openIdx, openN, closeIdx, closeN int) {
	openIdx, closeIdx = -1, -1
	start := 0
	if f != nil {
		start = f.prefillScan
	}
	if start < 0 || start > len(s) {
		start = 0
	}
	scan := s[start:]
	if scan == "" || !strings.ContainsAny(scan, "<&") {
		return -1, 0, -1, 0
	}
	openIdx, openN = thinkMarkerAt(scan, thinkOpenMarkers)
	closeIdx, closeN = thinkMarkerAt(scan, thinkCloseMarkers)
	if openIdx >= 0 {
		openIdx += start
	}
	if closeIdx >= 0 {
		closeIdx += start
	}
	return openIdx, openN, closeIdx, closeN
}

func partialThinkTagSuffixLen(s, tag string) int {
	max := len(tag) - 1
	if len(s) < max {
		max = len(s)
	}
	for i := max; i > 0; i-- {
		if matchInlineThinkASCIIFold(s[len(s)-i:], tag[:i]) {
			return i
		}
	}
	return 0
}

// mergeSSEUsage keeps token legs already seen when a later chunk only carries
// the settled credit debit, and keeps that debit when a later chunk reports
// tokens without repeating it.
func mergeSSEUsage(prev, next *Usage) *Usage {
	if next == nil {
		return prev
	}
	if prev == nil {
		return next
	}
	out := *prev
	if next.InputReported || next.PromptTokens > 0 || next.InputTokens > 0 {
		out.PromptTokens = next.PromptTokens
		out.InputTokens = next.InputTokens
		out.InputReported = next.InputReported
	}
	if next.OutputReported || next.CompletionTokens > 0 || next.OutputTokens > 0 {
		out.CompletionTokens = next.CompletionTokens
		out.OutputTokens = next.OutputTokens
		out.OutputReported = next.OutputReported
	}
	if next.TotalTokens > 0 {
		out.TotalTokens = next.TotalTokens
	}
	if next.CachedInputTokens > 0 {
		out.CachedInputTokens = next.CachedInputTokens
	}
	if next.CacheWriteTokens > 0 {
		out.CacheWriteTokens = next.CacheWriteTokens
	}
	if next.CreditsDeducted != nil {
		credits := *next.CreditsDeducted
		out.CreditsDeducted = &credits
	}
	return &out
}

// sseStreamMaxLineBytes bounds one SSE event the Chat Completions and
// Anthropic readers keep. A gateway may resend a whole tool_calls array, or
// a reasoning snapshot, in one data field, so 256 KiB was too small.
// 4 MiB matches the Google and Responses frame cap and covers about twenty
// MaxToolArgumentsBytes (180 KiB) payloads plus JSON framing. It is a scan
// window, not a turn limit: a longer event is skipped and later events are
// kept. A newline inside that event is not a new event; the blank line is.
// Raising the window again would only move the failure, and a zero advance
// on a full buffer is ErrTooLong, which drops every event still waiting.
// The scanner grows this buffer only for an event that needs it. Tests
// shrink it before the scanner is created.
var sseStreamMaxLineBytes = 4 << 20

// sseStreamLineTooLarge is the token Scan returns for a skipped SSE event.
// It is not a provider payload. The name is kept so existing readers that
// compare the token do not have to change.
const sseStreamLineTooLarge = "maclaw.sse_line_too_large"

// sseStreamMaxSkippedLines bounds how many SSE events one scan may drop.
// One oversized event is a cut the caller can recover from. A stream of them
// is not a usable turn: continuing to skip would return a silently incomplete
// response with no error.
const sseStreamMaxSkippedLines = 8

// parseSSEStreamWithReasoning reads an OpenAI-compatible SSE stream and
// forwards text and reasoning_content deltas as they arrive.  Reasoning must
// not wait for the final [DONE] event: hosts use the live callback to keep the
// thinking panel expanded while a model such as DeepSeek is still working.
func parseSSEStreamWithReasoning(body io.Reader, onToken TokenCallback, onReasoning TokenCallback) (*Response, error) {
	return parseSSEStreamWithReasoningHold(body, onToken, onReasoning, false)
}

// parseSSEStreamWithReasoningHold is the same reader. prefillThink is set
// when this request's chat template already opened <think>, so content is
// held until a closer or a reasoning channel shows which lane it belongs to.
func parseSSEStreamWithReasoningHold(body io.Reader, onToken TokenCallback, onReasoning TokenCallback, prefillThink bool) (*Response, error) {
	return parseSSEStreamPrefill(body, onToken, onReasoning, nil, nil, prefillThink)
}

func parseSSEStreamWithReasoningToolParser(body io.Reader, onToken TokenCallback, onReasoning TokenCallback, contentToolParser contentToolCallParser) (*Response, error) {
	return parseSSEStreamPrefill(body, onToken, onReasoning, contentToolParser, nil, false)
}

func parseSSEStreamWithReasoningToolParserCompactNames(body io.Reader, onToken TokenCallback, onReasoning TokenCallback, contentToolParser contentToolCallParser, allowCompactName func(string) bool) (*Response, error) {
	return parseSSEStreamPrefill(body, onToken, onReasoning, contentToolParser, allowCompactName, false)
}

func parseSSEStreamPrefill(body io.Reader, onToken TokenCallback, onReasoning TokenCallback, contentToolParser contentToolCallParser, allowCompactName func(string) bool, prefillThink bool) (*Response, error) {
	var contentBuf, reasoningBuf strings.Builder
	var finishReason string
	var usage *Usage
	var responseID string
	var systemFingerprint string
	var thoughtSignature string
	var contentTokenFilter *modelProtocolTokenStreamFilter
	var visibleOut TokenCallback
	if onToken != nil {
		contentTokenFilter = newModelProtocolTokenStreamFilter(onToken)
		visibleOut = contentTokenFilter.Write
	}
	var reasoningTokenFilter *modelProtocolTokenStreamFilter
	var reasoningProtocol *reasoningProtocolFilter
	if onReasoning != nil {
		reasoningTokenFilter = newModelProtocolTokenStreamFilter(onReasoning)
		reasoningProtocol = newReasoningProtocolStreamFilter(reasoningTokenFilter.Write)
	}
	contentFilter := newContentToolCallDeltaFilterWithCompactNames(visibleOut, allowCompactName)
	contentProtocol := newReasoningProtocolStreamFilter(contentFilter.Write)
	contentDegeneration := newStreamDegenerationGuard()
	reasoningDegeneration := newStreamDegenerationGuard()
	taggedReasoningDegeneration := newStreamDegenerationGuard()
	degenerationHalted := false
	rawContentHalted := false
	var taggedReasoningBuf strings.Builder
	thinkFilter := newOpenAIThinkTagStreamFilter(contentProtocol.Write, func(delta string) {
		if delta == "" || degenerationHalted {
			return
		}
		// Inline <think> bodies are forwarded here before the raw content
		// guard sees them on a later delta. Watch this lane on its own period
		// so repeated closed think blocks cannot leave a multi-block tail.
		if taggedReasoningDegeneration.Observe(delta) {
			trimStreamDegenerationSuffix(&taggedReasoningBuf, taggedReasoningDegeneration.PeriodRunes())
			degenerationHalted = true
			log.Printf("[LLM-stream] degenerate repetition halted (lane=reasoning-inline period=%d)", taggedReasoningDegeneration.PeriodRunes())
			return
		}
		taggedReasoningBuf.WriteString(delta)
		if reasoningProtocol != nil {
			reasoningProtocol.Write(delta)
		}
	})
	if prefillThink {
		thinkFilter.expectPrefillThink()
	}

	type toolCallAcc struct {
		ID      string
		Type    string
		Name    string
		ArgsBuf strings.Builder
	}
	toolCalls := make(map[int]*toolCallAcc)
	legacyFunctionCall := &toolCallAcc{Type: "function"}
	legacyFunctionCallSeen := false

	scanner := bufio.NewScanner(body)
	scanner.Split(newSSELineSplitter(sseStreamMaxLineBytes))
	// Scanner reports ErrTooLong when its buffer is full and the split
	// function has not advanced. The extra byte lets the splitter see an
	// event past its window and skip to the blank line that ends it.
	scanner.Buffer(make([]byte, 0, 64*1024), sseStreamMaxLineBytes+1)
	var lastPayloadBuf []byte
	var skippedLines int

	for scanner.Scan() {
		line := scanner.Bytes()
		if bytes.Equal(line, sseStreamLineTooLargeBytes) {
			// One event that cannot fit is a cut, not a transport failure.
			// Returning the prefix with an error makes the agent loop discard
			// the deltas this scan already kept. Later events may close the turn.
			skippedLines++
			if err := noteSkippedSSELine("OpenAI", skippedLines); err != nil {
				return nil, err
			}
			continue
		}
		payload, ok := sseEventDataBytes(line)
		if !ok {
			continue
		}
		if len(payload) == 0 || bytes.Equal(payload, sseDoneBytes) {
			continue
		}
		lastPayloadBuf = append(lastPayloadBuf[:0], payload...)

		var chunk sseChunk
		if err := json.Unmarshal(payload, &chunk); err != nil {
			if upstreamErr := upstreamModelErrorFromPayload(payload); upstreamErr != nil {
				return nil, upstreamErr
			}
			continue
		}
		if len(chunk.Error) > 0 ||
			(len(chunk.Choices) == 0 && (chunk.Message != "" || chunk.Msg != "") &&
				(len(chunk.Code) > 0 || strings.EqualFold(string(chunk.Type), toolOutputRejectionMarker))) {
			if upstreamErr := upstreamModelErrorFromPayload(payload); upstreamErr != nil {
				return nil, upstreamErr
			}
		}
		if systemFingerprint == "" && chunk.SystemFingerprint != "" {
			systemFingerprint = chunk.SystemFingerprint
		}
		if id := strings.TrimSpace(chunk.ID); id != "" {
			if responseID == "" {
				responseID = id
			} else if responseID != id {
				return nil, fmt.Errorf("OpenAI SSE stream response ID changed: %q -> %q", responseID, id)
			}
		}
		if chunk.Usage != nil {
			usage = mergeSSEUsage(usage, chunk.Usage)
		}
		if len(chunk.Choices) == 0 {
			continue
		}

		delta := chunk.Choices[0].Delta

		// Stream text deltas to the callback. A hosted reasoning array
		// (Mistral content-part shape) may carry thinking and text in one
		// chunk: route each part to its own lane.
		text, thinking := openAIDeltaContent(delta.Content)
		reasoning := openAISSEReasoningText(delta)
		// A reasoning channel means the server already split the thought.
		// Release any held content as the answer before this chunk's text,
		// or a parser-on completion would wait until the closer that never comes.
		if reasoning != "" || thinking != "" {
			thinkFilter.releasePrefillHold()
		}
		if text != "" {
			contentBuf.WriteString(text)
			if contentDegeneration.Observe(text) {
				trimStreamDegenerationSuffix(&contentBuf, contentDegeneration.PeriodRunes())
				rawContentHalted = true
				degenerationHalted = true
				log.Printf("[LLM-stream] degenerate repetition halted (lane=content period=%d)", contentDegeneration.PeriodRunes())
				break
			}
			thinkFilter.Write(text)
			if degenerationHalted {
				break
			}
		}
		if reasoning != "" {
			reasoningBuf.WriteString(reasoning)
			if reasoningDegeneration.Observe(reasoning) {
				trimStreamDegenerationSuffix(&reasoningBuf, reasoningDegeneration.PeriodRunes())
				degenerationHalted = true
				log.Printf("[LLM-stream] degenerate repetition halted (lane=reasoning period=%d)", reasoningDegeneration.PeriodRunes())
				break
			}
			if reasoningProtocol != nil {
				reasoningProtocol.Write(reasoning)
			}
		}
		if thinking != "" {
			reasoningBuf.WriteString(thinking)
			if reasoningDegeneration.Observe(thinking) {
				trimStreamDegenerationSuffix(&reasoningBuf, reasoningDegeneration.PeriodRunes())
				degenerationHalted = true
				log.Printf("[LLM-stream] degenerate repetition halted (lane=reasoning period=%d)", reasoningDegeneration.PeriodRunes())
				break
			}
			if reasoningProtocol != nil {
				reasoningProtocol.Write(thinking)
			}
		}
		// DeepSeek sends the thinking-block signature once, after the text.
		// Keep the first non-empty value. Later chunks must not replace it.
		if thoughtSignature == "" {
			thoughtSignature = strings.TrimSpace(delta.ThoughtSignature)
		}

		if chunk.Choices[0].FinishReason != "" {
			finishReason = chunk.Choices[0].FinishReason
			if finishReason == "function_call" {
				finishReason = "tool_calls"
			}
		}
		shouldStopAfterChunk := finishReason == "stop"

		if delta.FunctionCall != nil {
			legacyFunctionCallSeen = true
			if delta.FunctionCall.Name != "" {
				if legacyFunctionCall.Name == "" {
					legacyFunctionCall.Name = delta.FunctionCall.Name
				} else {
					legacyFunctionCall.Name += delta.FunctionCall.Name
				}
			}
			if delta.FunctionCall.Arguments != "" {
				legacyFunctionCall.ArgsBuf.WriteString(delta.FunctionCall.Arguments)
				if legacyFunctionCall.ArgsBuf.Len() > maxToolArgumentsBytes {
					return nil, fmt.Errorf("tool arguments too large for %s: %d bytes", legacyFunctionCall.Name, legacyFunctionCall.ArgsBuf.Len())
				}
			}
		}

		// Accumulate tool calls by index.
		for _, tc := range delta.ToolCalls {
			acc, ok := toolCalls[tc.Index]
			if !ok {
				acc = &toolCallAcc{}
				toolCalls[tc.Index] = acc
			}
			if tc.ID != "" {
				acc.ID = tc.ID
			}
			if tc.Type != "" {
				acc.Type = tc.Type
			}
			if tc.Function.Name != "" {
				acc.Name = tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				acc.ArgsBuf.WriteString(tc.Function.Arguments)
				if acc.ArgsBuf.Len() > maxToolArgumentsBytes {
					return nil, fmt.Errorf("tool arguments too large for %s: %d bytes", acc.Name, acc.ArgsBuf.Len())
				}
			}
		}
		if shouldStopAfterChunk {
			break
		}
	}
	streamErr := scanner.Err()
	skippedLine := skippedLines > 0
	if streamErr != nil && contentBuf.Len() == 0 && reasoningBuf.Len() == 0 && len(toolCalls) == 0 && !legacyFunctionCallSeen && !skippedLine {
		return nil, fmt.Errorf("SSE stream read: %w", streamErr)
	}
	thinkFilter.Flush()
	contentProtocol.Flush()
	contentFilter.Flush()
	if contentTokenFilter != nil {
		contentTokenFilter.Flush()
	}
	if reasoningProtocol != nil {
		reasoningProtocol.Flush()
	}
	if reasoningTokenFilter != nil {
		reasoningTokenFilter.Flush()
	}
	// A raw content guard can halt before the inline-think lane guard saw the
	// same loop (its period includes the tags). After flushes, re-observe the
	// assembled reasoning lane so the final response keeps only one period.
	if taggedReasoningDegeneration.Halted() {
		trimStreamDegenerationSuffix(&taggedReasoningBuf, taggedReasoningDegeneration.PeriodRunes())
	} else if rawContentHalted {
		trimDegenerateSuffixLoose(&taggedReasoningBuf)
	}
	if reasoningDegeneration.Halted() {
		trimStreamDegenerationSuffix(&reasoningBuf, reasoningDegeneration.PeriodRunes())
	}
	if degenerationHalted && finishReason == "" {
		finishReason = "stop"
	}
	rawStreamContent := contentBuf.String()
	visibleContent, trailingTaggedReasoning := splitOpenAIThinkingTags(rawStreamContent)
	// Preserve the legacy StripThinkTags behavior for a historical provider
	// payload that emitted one literal backslash after </think>. Limit this to
	// an actual think-tag response so normal answers beginning with '\\' remain
	// untouched.
	if rawContentHasLiteralThinkTag(rawStreamContent) {
		visibleContent = strings.TrimPrefix(visibleContent, "\\")
	}

	channelReasoning := reasoningBuf.String()
	taggedReasoning := mergeOpenAIReasoningText(taggedReasoningBuf.String(), trailingTaggedReasoning)
	if taggedReasoningDegeneration.Halted() || rawContentHalted {
		taggedReasoning = trimDegenerateTextLoose(taggedReasoning)
	}
	msg := Message{
		Role:             "assistant",
		Content:          CleanStreamDegenerationText(StripAllExtra(visibleContent)),
		ReasoningContent: CleanStreamDegenerationText(StripModelProtocolTokens(StripLeakedReasoningProtocol(mergeOpenAIReasoningText(channelReasoning, taggedReasoning)))),
		ThoughtSignature: thoughtSignature,
	}
	noteInlineThinkPark(&msg, channelReasoning, taggedReasoning)

	// Assemble tool calls in index order.
	if len(toolCalls) > 0 {
		maxIdx := 0
		for idx := range toolCalls {
			if idx > maxIdx {
				maxIdx = idx
			}
		}
		for i := 0; i <= maxIdx; i++ {
			acc, ok := toolCalls[i]
			if !ok {
				continue
			}
			msg.ToolCalls = append(msg.ToolCalls, ToolCall{
				ID:   acc.ID,
				Type: normalizeToolCallType(acc.Type),
				Function: struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				}{
					Name:      acc.Name,
					Arguments: acc.ArgsBuf.String(),
				},
			})
		}
	}
	if len(toolCalls) == 0 && legacyFunctionCallSeen {
		if call, ok := normalizePlainContentToolCallWithID("", legacyFunctionCall.Type, legacyFunctionCall.Name, json.RawMessage(legacyFunctionCall.ArgsBuf.String())); ok {
			msg.ToolCalls = append(msg.ToolCalls, call)
			msg.Content = ""
			finishReason = "tool_calls"
		}
	}
	if finish, changed := adoptLeakedToolCallsWithParser(&msg, visibleContent, contentToolParser); changed {
		finishReason = finish
	}
	if skippedLine {
		finishReason = sseFinishAfterSkippedLine(finishReason, &msg)
	}
	finishReason, truncatedTools, truncatedToolArgs := filterStreamTruncatedToolCalls(&msg, finishReason)

	response := &Response{
		ResponseID:        responseID,
		Choices:           []Choice{{Message: msg, FinishReason: finishReason, TruncatedToolNames: truncatedTools, TruncatedToolArgs: truncatedToolArgs}},
		Usage:             usage,
		SystemFingerprint: systemFingerprint,
	}
	if strings.TrimSpace(msg.Content) == "" && strings.TrimSpace(msg.ReasoningContent) == "" && len(msg.ToolCalls) == 0 && !legacyFunctionCallSeen {
		log.Printf("[LLM-stream] upstream empty completion finish=%q payload=%s", finishReason, truncateUpstreamError(string(lastPayloadBuf)))
	}
	if streamErr != nil {
		// A cut in the middle of a tool call that left no answer text and no
		// complete call (the half-written call was just dropped) has nothing
		// to keep: return no response so the caller retries the call.
		// run_5d9cb829 failed outright on such a reset mid tool call.
		if strings.TrimSpace(msg.Content) == "" && len(msg.ToolCalls) == 0 && len(truncatedTools) > 0 {
			return nil, fmt.Errorf("SSE stream read: %w", streamErr)
		}
		// Keep the partial so the caller can tell a rendered answer from a cut
		// that only showed thinking. The loop resends the latter.
		return response, fmt.Errorf("SSE stream read: %w", streamErr)
	}
	return response, nil
}

// parseAnthropicSSEStream reads an Anthropic SSE stream, calling onToken for
// each text delta, and returns the fully assembled Response.
func parseAnthropicSSEStream(body io.Reader, onToken TokenCallback) (*Response, error) {
	return parseAnthropicSSEStreamWithReasoning(body, onToken, nil)
}

// parseAnthropicSSEStreamWithReasoning reads an Anthropic SSE stream and
// forwards text_delta plus thinking_delta events. Reasoning must not wait for
// message_stop: hosts use the live callback to keep the thinking panel open.
func parseAnthropicSSEStreamWithReasoning(body io.Reader, onToken TokenCallback, onReasoning TokenCallback) (*Response, error) {
	var contentBuf, reasoningBuf, signatureBuf strings.Builder
	var finishReason string
	var usage *Usage
	var responseID string
	var contentTokenFilter *modelProtocolTokenStreamFilter
	var visibleOut TokenCallback
	if onToken != nil {
		contentTokenFilter = newModelProtocolTokenStreamFilter(onToken)
		visibleOut = contentTokenFilter.Write
	}
	var reasoningTokenFilter *modelProtocolTokenStreamFilter
	var reasoningOut TokenCallback
	if onReasoning != nil {
		reasoningTokenFilter = newModelProtocolTokenStreamFilter(onReasoning)
		reasoningOut = reasoningTokenFilter.Write
	}
	contentFilter := newContentToolCallDeltaFilter(visibleOut)
	contentDegeneration := newStreamDegenerationGuard()
	reasoningDegeneration := newStreamDegenerationGuard()
	degenerationHalted := false

	type toolCallAcc struct {
		ID      string
		Name    string
		ArgsBuf strings.Builder
	}
	var toolCalls []toolCallAcc
	var currentToolIdx int = -1

	scanner := bufio.NewScanner(body)
	scanner.Split(newSSELineSplitter(sseStreamMaxLineBytes))
	// Scanner reports ErrTooLong when its buffer is full and the split
	// function has not advanced. The extra byte lets the splitter see an
	// event past its window and skip to the blank line that ends it.
	scanner.Buffer(make([]byte, 0, 64*1024), sseStreamMaxLineBytes+1)
	var skippedLines int

	for scanner.Scan() {
		line := scanner.Bytes()
		if bytes.Equal(line, sseStreamLineTooLargeBytes) {
			skippedLines++
			if err := noteSkippedSSELine("Anthropic", skippedLines); err != nil {
				return nil, err
			}
			continue
		}
		payload, ok := sseEventDataBytes(line)
		if !ok {
			continue
		}
		if len(payload) == 0 || bytes.Equal(payload, sseDoneBytes) {
			continue
		}

		var event struct {
			Type  string `json:"type"`
			Index int    `json:"index,omitempty"`
			Delta struct {
				Type        string `json:"type,omitempty"`
				Text        string `json:"text,omitempty"`
				Thinking    string `json:"thinking,omitempty"`
				Signature   string `json:"signature,omitempty"`
				PartialJSON string `json:"partial_json,omitempty"`
				StopReason  string `json:"stop_reason,omitempty"`
			} `json:"delta,omitempty"`
			ContentBlock *struct {
				Type      string `json:"type"`
				ID        string `json:"id,omitempty"`
				Name      string `json:"name,omitempty"`
				Text      string `json:"text,omitempty"`
				Thinking  string `json:"thinking,omitempty"`
				Signature string `json:"signature,omitempty"`
			} `json:"content_block,omitempty"`
			Message *struct {
				ID         string `json:"id,omitempty"`
				StopReason string `json:"stop_reason,omitempty"`
				Usage      *Usage `json:"usage,omitempty"`
			} `json:"message,omitempty"`
			Usage *Usage `json:"usage,omitempty"`
		}
		if err := json.Unmarshal(payload, &event); err != nil {
			continue
		}

		switch event.Type {
		case "content_block_start":
			if event.ContentBlock != nil {
				switch event.ContentBlock.Type {
				case "text":
					// Text block started, nothing to accumulate yet.
				case "thinking":
					thinkingText := anthropicThinkingBlockText(event.ContentBlock.Type, event.ContentBlock.Thinking, event.ContentBlock.Text)
					if reasoningDegeneration.Observe(thinkingText) {
						reasoningBuf.WriteString(thinkingText)
						trimStreamDegenerationSuffix(&reasoningBuf, reasoningDegeneration.PeriodRunes())
						degenerationHalted = true
						log.Printf("[LLM-stream] degenerate repetition halted (lane=reasoning period=%d)", reasoningDegeneration.PeriodRunes())
					} else {
						appendAnthropicThinking(&reasoningBuf, reasoningOut, thinkingText)
					}
					signatureBuf.WriteString(event.ContentBlock.Signature)
				case "tool_use":
					toolCalls = append(toolCalls, toolCallAcc{
						ID:   event.ContentBlock.ID,
						Name: event.ContentBlock.Name,
					})
					currentToolIdx = len(toolCalls) - 1
				}
			}
		case "content_block_delta":
			if event.Delta.Type == "text_delta" && event.Delta.Text != "" {
				contentBuf.WriteString(event.Delta.Text)
				if contentDegeneration.Observe(event.Delta.Text) {
					trimStreamDegenerationSuffix(&contentBuf, contentDegeneration.PeriodRunes())
					degenerationHalted = true
					log.Printf("[LLM-stream] degenerate repetition halted (lane=content period=%d)", contentDegeneration.PeriodRunes())
				} else {
					contentFilter.Write(event.Delta.Text)
				}
			}
			if thinkingText := anthropicDeltaThinkingText(event.Delta.Type, event.Delta.Thinking, event.Delta.Text); thinkingText != "" {
				if reasoningDegeneration.Observe(thinkingText) {
					reasoningBuf.WriteString(thinkingText)
					trimStreamDegenerationSuffix(&reasoningBuf, reasoningDegeneration.PeriodRunes())
					degenerationHalted = true
					log.Printf("[LLM-stream] degenerate repetition halted (lane=reasoning period=%d)", reasoningDegeneration.PeriodRunes())
				} else {
					appendAnthropicThinking(&reasoningBuf, reasoningOut, thinkingText)
				}
			}
			if event.Delta.Type == "signature_delta" {
				signatureBuf.WriteString(event.Delta.Signature)
			}
			if event.Delta.Type == "input_json_delta" && event.Delta.PartialJSON != "" {
				if currentToolIdx >= 0 && currentToolIdx < len(toolCalls) {
					toolCalls[currentToolIdx].ArgsBuf.WriteString(event.Delta.PartialJSON)
				}
			}
		case "message_delta":
			if event.Delta.StopReason != "" {
				switch event.Delta.StopReason {
				case "tool_use":
					finishReason = "tool_calls"
				case "max_tokens":
					finishReason = "length"
				default:
					finishReason = "stop"
				}
			}
		case "message_start":
			if event.Message != nil {
				if id := strings.TrimSpace(event.Message.ID); id != "" {
					if responseID == "" {
						responseID = id
					} else if responseID != id {
						return nil, fmt.Errorf("Anthropic SSE stream response ID changed: %q -> %q", responseID, id)
					}
				}
				if event.Message.Usage != nil {
					usage = event.Message.Usage
				}
			}
		case "message_stop":
			// Stream complete.
		}

		// Capture output token usage from message_delta.
		if event.Usage != nil && event.Usage.OutputTokens > 0 {
			if usage == nil {
				usage = &Usage{}
			}
			usage.OutputTokens = event.Usage.OutputTokens
			usage.CompletionTokens = event.Usage.OutputTokens
			usage.TotalTokens = usage.InputTokens + usage.OutputTokens
		}
		if degenerationHalted {
			break
		}
	}
	streamErr := scanner.Err()
	skippedLine := skippedLines > 0
	if streamErr != nil && contentBuf.Len() == 0 && reasoningBuf.Len() == 0 && len(toolCalls) == 0 && !skippedLine {
		return nil, fmt.Errorf("Anthropic SSE stream read: %w", streamErr)
	}
	contentFilter.Flush()
	if contentTokenFilter != nil {
		contentTokenFilter.Flush()
	}
	if reasoningTokenFilter != nil {
		reasoningTokenFilter.Flush()
	}
	if degenerationHalted && finishReason == "" {
		finishReason = "stop"
	}

	msg := Message{
		Role:             "assistant",
		Content:          CleanStreamDegenerationText(StripAllExtra(contentBuf.String())),
		ReasoningContent: CleanStreamDegenerationText(StripModelProtocolTokens(StripLeakedReasoningProtocol(reasoningBuf.String()))),
		ThoughtSignature: strings.TrimSpace(signatureBuf.String()),
	}

	for _, tc := range toolCalls {
		msg.ToolCalls = append(msg.ToolCalls, ToolCall{
			ID:   tc.ID,
			Type: "function",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{
				Name:      tc.Name,
				Arguments: tc.ArgsBuf.String(),
			},
		})
	}

	if finish, changed := adoptLeakedToolCalls(&msg, contentBuf.String()); changed {
		finishReason = finish
	}
	// A missing provider stop is not a close. Apply the skip mark first, or
	// the default "stop" hides a cut tool call from truncation recovery.
	if skippedLine {
		finishReason = sseFinishAfterSkippedLine(finishReason, &msg)
	}
	if finishReason == "" {
		finishReason = "stop"
	}
	finishReason, truncatedTools, truncatedToolArgs := filterStreamTruncatedToolCalls(&msg, finishReason)

	response := &Response{
		ResponseID: responseID,
		Choices:    []Choice{{Message: msg, FinishReason: finishReason, TruncatedToolNames: truncatedTools, TruncatedToolArgs: truncatedToolArgs}},
		Usage:      usage,
	}
	if streamErr != nil {
		return response, fmt.Errorf("Anthropic SSE stream read: %w", streamErr)
	}
	return response, nil
}

// noteSkippedSSELine records one dropped SSE event. Past the cap the
// scan stops: further skipping would hide a turn that is mostly missing.
func noteSkippedSSELine(wire string, skipped int) error {
	log.Printf("[LLM-stream] skipped oversized %s SSE line (%d/%d)", wire, skipped, sseStreamMaxSkippedLines)
	if skipped > sseStreamMaxSkippedLines {
		return fmt.Errorf("%s SSE stream skipped %d oversized lines", wire, skipped)
	}
	return nil
}

// sseFinishAfterSkippedLine marks a cut only when a skipped event may have
// removed part of the turn and the provider did not already close it.
// A provider finish_reason stays: a later stop means the turn closed after
// the gap. Complete JSON arguments must still execute: treating every
// empty-argument call as truncated drops a call the provider closed.
// An open turn with no text, reasoning, or tool call is also a cut. Leaving
// finish_reason empty makes the agent loop count it as a consecutive empty
// response and hard-exit, instead of the truncation recovery a skipped
// Responses frame takes.
func sseFinishAfterSkippedLine(finishReason string, msg *Message) string {
	if finishReason != "" || msg == nil {
		return finishReason
	}
	if strings.TrimSpace(msg.Content) != "" || strings.TrimSpace(msg.ReasoningContent) != "" {
		return finishReason
	}
	if len(msg.ToolCalls) == 0 {
		return "length"
	}
	for _, call := range msg.ToolCalls {
		if !json.Valid([]byte(call.Function.Arguments)) {
			return "length"
		}
	}
	return finishReason
}

// sseLineSplitter skips one SSE event that does not fit in the scan window,
// then resumes after its blank line. A newline inside the event is not a
// boundary: pretty-printed JSON, or a data field split across lines, would
// otherwise be parsed as the next event. A stateless split cannot: taking
// the whole buffer drops every later event, and a zero advance on a full
// buffer is ErrTooLong. One splitter per request, so concurrent streams do
// not share the skip flag. The window is the largest token this splitter
// returns. The historical name is kept; the unit is the event.
type sseLineSplitter struct {
	maxLine  int
	skipping bool
}

func newSSELineSplitter(maxLine int) bufio.SplitFunc {
	if maxLine < 1 {
		maxLine = sseStreamMaxLineBytes
	}
	return (&sseLineSplitter{maxLine: maxLine}).split
}

func (s *sseLineSplitter) split(data []byte, atEOF bool) (int, []byte, error) {
	if s.skipping {
		return s.skipOversized(data, atEOF)
	}
	return s.nextLine(data, atEOF)
}

func (s *sseLineSplitter) nextLine(data []byte, atEOF bool) (int, []byte, error) {
	// A physical line that fits is one token. Chat Completions and Anthropic
	// gateways often send one data field per line and omit the blank line.
	if advance, token, ok := sseDelimitedLine(data); ok && len(token) <= s.maxLine {
		return advance, token, nil
	}
	// Past the window, that newline is not an event boundary. A folded data
	// field, or pretty-printed JSON, would otherwise be parsed as the next
	// event. Skip through the blank line that ends this SSE event.
	if ok, _ := sseLinePastWindow(data, s.maxLine); ok || len(data) >= s.maxLine {
		s.skipping = true
		advance, token, err := s.skipOversized(data, atEOF)
		if token == nil && err == nil {
			return advance, []byte(sseStreamLineTooLarge), nil
		}
		return advance, token, err
	}
	if atEOF && len(data) > 0 {
		return len(data), bytes.TrimRight(data, "\r\n"), nil
	}
	return 0, nil, nil
}

func (s *sseLineSplitter) skipOversized(data []byte, atEOF bool) (int, []byte, error) {
	if advance, ok := sseEventEnd(data); ok {
		s.skipping = false
		return advance, nil, nil
	}
	if atEOF {
		s.skipping = false
		return len(data), nil, nil
	}
	if len(data) >= s.maxLine {
		return sseDiscardKeepingBreak(data), nil, nil
	}
	return 0, nil, nil
}

func sseDelimitedLine(data []byte) (advance int, token []byte, ok bool) {
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1, bytes.TrimRight(data[:i], "\r"), true
	}
	return 0, nil, false
}

// sseLinePastWindow reports a delimited physical line that does not fit.
// The newline is kept in the buffer so the skip can still see the blank
// line that actually ends the event.
func sseLinePastWindow(data []byte, maxLine int) (bool, int) {
	advance, token, ok := sseDelimitedLine(data)
	if !ok || len(token) <= maxLine {
		return false, 0
	}
	return true, advance
}

var (
	sseStreamLineTooLargeBytes = []byte(sseStreamLineTooLarge)
	sseDataPrefixBytes         = []byte("data:")
	sseDoneBytes               = []byte("[DONE]")
)

// sseEventDataBytes joins every data field in one event. A folded payload is
// still one JSON value; an event: line is not payload. Comment and id
// fields are ignored. ok is false when the event carries no data field. The
// common single-line event returns a subslice of event with no allocation.
func sseEventDataBytes(event []byte) ([]byte, bool) {
	if len(event) == 0 {
		return nil, false
	}
	if bytes.IndexByte(event, '\n') < 0 {
		line := bytes.TrimSuffix(event, []byte("\r"))
		if !bytes.HasPrefix(line, sseDataPrefixBytes) {
			return nil, false
		}
		return bytes.TrimSpace(line[len(sseDataPrefixBytes):]), true
	}
	var buf []byte
	have := false
	for start := 0; start <= len(event); {
		end := bytes.IndexByte(event[start:], '\n')
		line := event[start:]
		if end >= 0 {
			line = event[start : start+end]
			start += end + 1
		} else {
			start = len(event) + 1
		}
		line = bytes.TrimSuffix(line, []byte("\r"))
		if !bytes.HasPrefix(line, sseDataPrefixBytes) {
			continue
		}
		part := bytes.TrimSpace(line[len(sseDataPrefixBytes):])
		if have {
			buf = append(buf, '\n')
		}
		buf = append(buf, part...)
		have = true
	}
	if !have {
		return nil, false
	}
	return buf, true
}

// sseEventData joins every data field in one event. A folded payload is
// still one JSON value; an event: line is not payload. Comment and id
// fields are ignored. ok is false when the event carries no data field.
func sseEventData(event string) (string, bool) {
	payload, ok := sseEventDataBytes([]byte(event))
	if !ok {
		return "", false
	}
	return string(payload), true
}

func sseEventEnd(data []byte) (int, bool) {
	if i := bytes.Index(data, []byte("\r\n\r\n")); i >= 0 {
		return i + 4, true
	}
	if i := bytes.Index(data, []byte("\n\n")); i >= 0 {
		return i + 2, true
	}
	return 0, false
}

// sseDiscardKeepingBreak drops a full window of an oversized event but keeps a
// trailing CR/LF. The blank line that ends the event can be split across two
// reads; discarding that byte would miss it.
func sseDiscardKeepingBreak(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	advance := len(data)
	if data[advance-1] == '\n' {
		advance--
		if advance > 0 && data[advance-1] == '\r' {
			advance--
		}
	} else if data[advance-1] == '\r' {
		advance--
	}
	if advance == 0 {
		return 1
	}
	return advance
}

func filterStreamTruncatedToolCalls(msg *Message, finishReason string) (string, []string, map[string]string) {
	if msg == nil || len(msg.ToolCalls) == 0 {
		return finishReason, nil, nil
	}
	isLengthTruncated := isStreamLengthFinishReason(finishReason)
	validCalls := make([]ToolCall, 0, len(msg.ToolCalls))
	var truncatedNames []string
	var truncatedArgs map[string]string
	for _, tc := range msg.ToolCalls {
		args := strings.TrimSpace(tc.Function.Arguments)
		if args == "" {
			if isLengthTruncated {
				truncatedNames = append(truncatedNames, tc.Function.Name)
				continue
			}
			validCalls = append(validCalls, tc)
			continue
		}
		var parsed map[string]interface{}
		if err := json.Unmarshal([]byte(args), &parsed); err != nil {
			truncatedNames = append(truncatedNames, tc.Function.Name)
			if truncatedArgs == nil {
				truncatedArgs = make(map[string]string)
			}
			truncatedArgs[tc.Function.Name] = args
			// Enhanced diagnostic: show args tail to help identify truncation point
			tail := args
			if len(tail) > 120 {
				tail = "..." + tail[len(tail)-120:]
			}
			log.Printf("[LLM-stream] truncated tool call (invalid JSON): %s args=%d bytes finish_reason=%s json_err=%q tail=%q",
				tc.Function.Name, len(args), finishReason, err.Error(), tail)
			continue
		}
		// A missing field is a cut stream only when the generation itself was
		// cut. finish_reason=tool_calls means the provider closed the call:
		// write_file's edit shape and the text alias have no content field,
		// and a 7KB passage edit is a real call. Dropping it as truncation
		// (production 2026-10-04, LaTeX references.bib, 7397 bytes,
		// finish_reason=tool_calls) throws the write away and the recovery
		// prompt coaches the model into a prose loop that the agent then
		// accepts as the finished answer. Argument mistakes stay with the tool.
		if missing := streamTruncatedRequiredField(tc.Function.Name, parsed); missing != "" && streamOutputCut(finishReason, len(args)) {
			truncatedNames = append(truncatedNames, tc.Function.Name)
			if truncatedArgs == nil {
				truncatedArgs = make(map[string]string)
			}
			truncatedArgs[tc.Function.Name] = args
			log.Printf("[LLM-stream] truncated tool call (missing required field %q): %s args=%d bytes finish_reason=%s", missing, tc.Function.Name, len(args), finishReason)
			continue
		}
		validCalls = append(validCalls, tc)
	}
	if len(truncatedNames) == 0 {
		return finishReason, nil, nil
	}
	msg.ToolCalls = validCalls
	// Summary diagnostic for truncation event
	log.Printf("[LLM-stream] truncation summary: total_calls=%d valid=%d truncated=%d truncated_tools=%v finish_reason=%s",
		len(validCalls)+len(truncatedNames), len(validCalls), len(truncatedNames), truncatedNames, finishReason)
	return finishReason, truncatedNames, truncatedArgs
}

func isStreamLengthFinishReason(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "length", "max_tokens":
		return true
	default:
		return false
	}
}

// streamOutputCut reports that this argument object was cut by the output
// budget. length/max_tokens is that signal. Some proxies report stop instead
// of length once a large object is cut, so a missing field on a stop finish
// still counts when the payload is large. A finish that closes the tool call
// does not: the provider ended the call, and a missing content key is then
// the tool's contract, not evidence the stream died mid-object.
func streamOutputCut(finishReason string, argBytes int) bool {
	if isStreamLengthFinishReason(finishReason) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(finishReason)) {
	case "tool_calls", "function_call", "tool_use":
		return false
	default:
		return argBytes > 4000
	}
}

// FilterStreamTruncatedToolCalls is the one truncation rule for streamed and
// non-stream tool calls. GUI chat and responses streams call it too; a second
// copy drifts and will drop a finished write_file again.
func FilterStreamTruncatedToolCalls(msg *Message, finishReason string) (string, []string, map[string]string) {
	return filterStreamTruncatedToolCalls(msg, finishReason)
}

var streamTruncatedRequiredFields = map[string][]string{
	"edit_lines": {"path", "operation", "start_line"},
	"bash":       {"command"},
}

func streamTruncatedRequiredField(toolName string, parsed map[string]interface{}) string {
	name := strings.TrimSpace(toolName)
	switch name {
	case "write_file":
		return writeFileStreamTruncatedField(parsed)
	case "edit_file":
		return editFileStreamTruncatedField(parsed)
	}
	for _, field := range streamTruncatedRequiredFields[name] {
		value, ok := parsed[field]
		if !ok {
			return field
		}
		// bash and edit_lines treat a blank string as unsupplied. A closed
		// empty write or edit is handled above: content "" clears a file,
		// and new_string "" deletes a passage.
		if s, ok := value.(string); ok && strings.TrimSpace(s) == "" {
			return field
		}
	}
	return ""
}

// writeFileStreamTruncatedField follows the live write contract. A whole-file
// write needs a path plus content; text is that same field. A passage edit
// needs a path plus old_string and new_string. content "" clears the file and
// new_string "" deletes the passage. Only a missing key is a cut: null, "",
// whitespace, and a non-string were generated, and the tool accepts or rejects
// them. Null does not select the edit shape, because the write path drops
// nulls before it decides; a null old_string beside a real content is still
// a whole-file write. A mix of content and a real edit pair stays with the
// tool, which refuses it.
func writeFileStreamTruncatedField(parsed map[string]interface{}) string {
	if !streamKeyExists(parsed, "path") && !streamKeyExists(parsed, "file_path") {
		return "path"
	}
	if streamArgNonNull(parsed, "old_string") || streamArgNonNull(parsed, "new_string") {
		if !streamKeyExists(parsed, "old_string") {
			return "old_string"
		}
		if !streamKeyExists(parsed, "new_string") {
			return "new_string"
		}
		return ""
	}
	if !streamKeyExists(parsed, "content") && !streamKeyExists(parsed, "text") {
		return "content"
	}
	return ""
}

// editFileStreamTruncatedField matches EditTextFile. new_string may be empty
// because that deletes the matched passage. Whitespace is the text to match
// or insert. A missing key is the cut; null was generated and the tool rejects it.
func editFileStreamTruncatedField(parsed map[string]interface{}) string {
	for _, field := range []string{"path", "old_string", "new_string"} {
		if !streamKeyExists(parsed, field) {
			return field
		}
	}
	return ""
}

func streamKeyExists(parsed map[string]interface{}, key string) bool {
	_, ok := parsed[key]
	return ok
}

func streamArgNonNull(parsed map[string]interface{}, key string) bool {
	value, ok := parsed[key]
	return ok && value != nil
}

// looksLikeMaxTokensError checks if an API error is about max_tokens being too high.
// Only does keyword matching — no number extraction needed.
func looksLikeMaxTokensError(body string, errMsg string) bool {
	for _, text := range []string{body, errMsg} {
		if text == "" {
			continue
		}
		lower := strings.ToLower(text)
		if strings.Contains(lower, "max_tokens") || strings.Contains(lower, "max_output_tokens") || strings.Contains(lower, "max_completion_tokens") {
			// Must also contain an indicator that the value is "too high" / "exceeded" / "must be less"
			if strings.Contains(lower, "less than") || strings.Contains(lower, "<=") ||
				strings.Contains(lower, "exceed") || strings.Contains(lower, "invalid") ||
				strings.Contains(lower, "must be") || strings.Contains(lower, "maximum") ||
				strings.Contains(text, "超出") || strings.Contains(text, "超过") ||
				strings.Contains(text, "最大") || strings.Contains(text, "限制") ||
				strings.Contains(text, "不能超过") || strings.Contains(text, "不得超过") {
				return true
			}
		}
	}
	return false
}

// looksLikeUnsupportedMaxTokensParam checks if an API error indicates that the
// max_output_tokens / max_tokens parameter itself is not supported by the endpoint
// (as opposed to the value being too high). This happens with ChatGPT backend-api
// and some third-party providers that don't accept output length control.
func looksLikeUnsupportedMaxTokensParam(body string, errMsg string) bool {
	for _, text := range []string{body, errMsg} {
		if text == "" {
			continue
		}
		lower := strings.ToLower(text)
		if strings.Contains(lower, "max_tokens") || strings.Contains(lower, "max_output_tokens") || strings.Contains(lower, "max_completion_tokens") {
			if strings.Contains(lower, "unsupported") || strings.Contains(lower, "not supported") ||
				strings.Contains(lower, "unknown parameter") || strings.Contains(lower, "unrecognized") ||
				strings.Contains(lower, "unexpected parameter") ||
				strings.Contains(lower, "不支持") || strings.Contains(lower, "未知参数") {
				return true
			}
		}
	}
	return false
}
