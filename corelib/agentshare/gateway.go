package agentshare

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

const (
	defaultCooldownDuration  = 45 * time.Second
	defaultReserveTokens     = 256
	defaultSSECoalesceWindow = 16 * time.Millisecond
	defaultSSECoalesceBytes  = 256
	defaultSSEKeepAlive      = 15 * time.Second
	maxDecodedRequestBytes   = 16 << 20
)

var agentShareGzipReaderPool sync.Pool

func decompressGzipRequestBody(wireBody []byte) ([]byte, int, string, string) {
	var (
		gz  *gzip.Reader
		err error
	)
	if pooled := agentShareGzipReaderPool.Get(); pooled != nil {
		gz = pooled.(*gzip.Reader)
		err = gz.Reset(bytes.NewReader(wireBody))
	} else {
		gz, err = gzip.NewReader(bytes.NewReader(wireBody))
	}
	if err != nil {
		return nil, http.StatusBadRequest, "invalid_gzip", "无效的 gzip 压缩请求体"
	}
	defer func() {
		_ = gz.Close()
		agentShareGzipReaderPool.Put(gz)
	}()

	estCap := len(wireBody) * 4
	if estCap < 4096 {
		estCap = 4096
	}
	if estCap > maxDecodedRequestBytes+1 {
		estCap = maxDecodedRequestBytes + 1
	}
	var out bytes.Buffer
	out.Grow(estCap)
	if _, err := out.ReadFrom(io.LimitReader(gz, maxDecodedRequestBytes+1)); err != nil {
		return nil, http.StatusBadRequest, "invalid_gzip", "解压请求体失败"
	}
	if out.Len() > maxDecodedRequestBytes {
		return nil, http.StatusRequestEntityTooLarge, "invalid_request_size", "解压后的请求体大小超出限制"
	}
	return out.Bytes(), 0, "", ""
}

// ProviderResolver resolves a local MaclawLLMProvider ID into a runnable MaclawLLMConfig.
// Implementations MUST return (_, false) for AgentShare providers (preventing circular re-sharing)
// and for deleted/disabled/unconfigured providers.
type ProviderResolver func(localProviderID string) (corelib.MaclawLLMConfig, bool)

// OpenAIChatRequest is the normalized OpenAI Chat Completions request accepted by the gateway.
type OpenAIChatRequest struct {
	Model               string          `json:"model"`
	Messages            []any           `json:"messages"`
	Tools               []any           `json:"tools,omitempty"`
	ToolChoice          any             `json:"tool_choice,omitempty"`
	Stream              bool            `json:"stream,omitempty"`
	Temperature         *float64        `json:"temperature,omitempty"`
	TopP                *float64        `json:"top_p,omitempty"`
	MaxTokens           int             `json:"max_tokens,omitempty"`
	MaxCompletionTokens int             `json:"max_completion_tokens,omitempty"`
	Stop                any             `json:"stop,omitempty"`
	ResponseFormat      json.RawMessage `json:"response_format,omitempty"`
}

// StreamCallbacks receives normalized incremental output from any upstream LLM protocol.
type StreamCallbacks struct {
	OnContentDelta   func(delta string) error
	OnReasoningDelta func(delta string) error
	OnToolCall       func(index int, id, name, argsDelta string) error
}

// InvokeResult holds the final result and token usage from an upstream invocation.
type InvokeResult struct {
	Content          string
	ReasoningContent string
	ToolCalls        []llm.ToolCall
	FinishReason     string
	PromptTokens     int64
	CompletionTokens int64
	TotalTokens      int64
}

// UpstreamInvoker executes one normalized chat request against any MaclawLLMConfig protocol
// (OpenAI Chat, OpenAI Responses, Anthropic Messages, Google Gemini, OAuth, etc.).
type UpstreamInvoker interface {
	Invoke(ctx context.Context, cfg corelib.MaclawLLMConfig, req OpenAIChatRequest, cb *StreamCallbacks) (*InvokeResult, error)
}

// RelayRespHeader is the JSON header line written to the yamux stream before the HTTP body.
type RelayRespHeader struct {
	Status        int    `json:"status"`
	ContentType   string `json:"content_type"`
	ResolvedModel string `json:"resolved_model,omitempty"`
}

// Gateway runs on the provider's MaClaw GUI and handles relayed OpenAI requests:
//   - grant & pause verification
//   - ordered waterfall failover (default first, then sort_order; switches only on quota exhaustion or unavailability)
//   - 5h / daily / monthly per-rule token quota enforcement
//   - universal protocol translation to standard OpenAI Chat Completions (stream & non-stream)
type Gateway struct {
	Store                *LocalStore
	Resolve              ProviderResolver
	Invoker              UpstreamInvoker
	Cooldown             time.Duration
	SSEKeepAliveInterval time.Duration
	Now                  func() time.Time

	mu        sync.Mutex
	reserved  map[string]int64     // model_rule_id -> in-flight reserved tokens
	cooldowns map[string]time.Time // model_rule_id -> cooldown until
}

// NewGateway constructs a local Agent Share gateway with the default corelib/llm invoker.
func NewGateway(store *LocalStore, resolve ProviderResolver) *Gateway {
	return &Gateway{
		Store:     store,
		Resolve:   resolve,
		Invoker:   defaultLLMInvoker{},
		Cooldown:  defaultCooldownDuration,
		Now:       time.Now,
		reserved:  map[string]int64{},
		cooldowns: map[string]time.Time{},
	}
}

func (g *Gateway) now() time.Time {
	if g != nil && g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *Gateway) isInCooldown(ruleID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	until, ok := g.cooldowns[ruleID]
	if !ok {
		return false
	}
	if g.now().After(until) {
		delete(g.cooldowns, ruleID)
		return false
	}
	return true
}

func (g *Gateway) markCooldown(ruleID string) {
	cd := g.Cooldown
	if cd <= 0 {
		cd = defaultCooldownDuration
	}
	g.mu.Lock()
	g.cooldowns[ruleID] = g.now().Add(cd)
	g.mu.Unlock()
}

// ClearShareCooldowns clears transient failure cooldowns for every rule belonging to shareID
// (called when the provider saves updated models or resumes a paused share).
func (g *Gateway) ClearShareCooldowns(ctx context.Context, shareID string) {
	if g == nil || g.Store == nil {
		return
	}
	rules, err := g.Store.ListGrantModels(ctx, shareID)
	if err != nil {
		return
	}
	g.mu.Lock()
	for _, r := range rules {
		delete(g.cooldowns, r.ID)
	}
	g.mu.Unlock()
}

// BuildCandidateChain constructs the waterfall failover order:
//   - If requestedModel is "" or "auto": default rule first, then remaining enabled rules by sort_order ASC.
//   - Otherwise: enabled rules matching exposed_model_id == requestedModel first (default first, then sort_order ASC),
//     followed by remaining enabled rules (default first, then sort_order ASC).
func BuildCandidateChain(rules []ModelRule, requestedModel string) []ModelRule {
	requestedModel = strings.TrimSpace(requestedModel)
	ordered := make([]ModelRule, 0, len(rules))
	// Put default rule first, then others in sort_order ASC.
	for _, r := range rules {
		if r.Enabled && r.IsDefault {
			ordered = append(ordered, r)
		}
	}
	for _, r := range rules {
		if r.Enabled && !r.IsDefault {
			ordered = append(ordered, r)
		}
	}
	if requestedModel == "" || strings.EqualFold(requestedModel, "auto") {
		return ordered
	}
	matched := make([]ModelRule, 0, len(ordered))
	rest := make([]ModelRule, 0, len(ordered))
	for _, r := range ordered {
		if strings.EqualFold(strings.TrimSpace(r.ExposedModelID), requestedModel) {
			matched = append(matched, r)
		} else {
			rest = append(rest, r)
		}
	}
	return append(matched, rest...)
}

func (g *Gateway) tryReserveQuota(ctx context.Context, rule ModelRule) (UsageSnapshot, bool, error) {
	// Fast path: when all three quota limits are 0 (unlimited), skip SQLite aggregation completely.
	if rule.Limit5hTokens <= 0 && rule.LimitDailyTokens <= 0 && rule.LimitMonthlyTokens <= 0 {
		return UsageSnapshot{
			ModelRuleID:    rule.ID,
			ExposedModelID: rule.ExposedModelID,
		}, true, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	curReserved := g.reserved[rule.ID]
	snap, err := g.Store.GetRuleUsage(ctx, rule, curReserved)
	if err != nil {
		return UsageSnapshot{}, false, err
	}
	if snap.QuotaExhausted {
		return snap, false, nil
	}
	g.reserved[rule.ID] = curReserved + defaultReserveTokens
	return snap, true, nil
}

func (g *Gateway) releaseQuota(rule ModelRule) {
	if rule.Limit5hTokens <= 0 && rule.LimitDailyTokens <= 0 && rule.LimitMonthlyTokens <= 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if cur := g.reserved[rule.ID]; cur > defaultReserveTokens {
		g.reserved[rule.ID] = cur - defaultReserveTokens
	} else {
		delete(g.reserved, rule.ID)
	}
}

// HandleRelayStream reads reqSize bytes of OpenAI JSON from stream, executes waterfall failover +
// protocol translation, and writes the JSON header line + OpenAI response stream.
func (g *Gateway) HandleRelayStream(ctx context.Context, shareID string, reqSize int64, stream net.Conn) error {
	return g.HandleRelayStreamWithEncoding(ctx, shareID, reqSize, "", stream)
}

// HandleRelayStreamWithEncoding reads reqSize bytes (optionally gzip-compressed when encoding=="gzip")
// from stream, executes waterfall failover + protocol translation, and writes the OpenAI response stream.
func (g *Gateway) HandleRelayStreamWithEncoding(ctx context.Context, shareID string, reqSize int64, encoding string, stream net.Conn) error {
	if g == nil || g.Store == nil {
		return writeRelayError(stream, http.StatusServiceUnavailable, "api_error", "agent_share_unavailable", "Agent Share 本地服务未就绪")
	}
	if reqSize <= 0 || reqSize > maxDecodedRequestBytes {
		return writeRelayError(stream, http.StatusBadRequest, "invalid_request_error", "invalid_request_size", "请求体大小超出限制")
	}
	wireBody := make([]byte, reqSize)
	if _, err := io.ReadFull(stream, wireBody); err != nil {
		return err
	}

	// Verify local grant status (served from LocalStore's in-memory cache) before
	// spending CPU decompressing gzip or unmarshaling up to 16 MiB of chat JSON.
	grant, err := g.Store.GetGrant(ctx, shareID)
	if err != nil || grant == nil {
		return writeRelayError(stream, http.StatusUnauthorized, "authentication_error", "agent_share_revoked", "该 Agent Share 已被对方停用")
	}
	if grant.Status == GrantStatusPaused {
		return writeRelayError(stream, http.StatusForbidden, "permission_error", "agent_share_paused", "该 Agent Share 已被对方暂停")
	}
	if grant.Status != GrantStatusActive {
		return writeRelayError(stream, http.StatusForbidden, "permission_error", "agent_share_inactive", "Agent Share 当前不可用")
	}

	rawBody := wireBody
	if strings.EqualFold(strings.TrimSpace(encoding), "gzip") {
		decoded, errStatus, errCode, errMsg := decompressGzipRequestBody(wireBody)
		if errStatus != 0 {
			return writeRelayError(stream, errStatus, "invalid_request_error", errCode, errMsg)
		}
		rawBody = decoded
	}

	var req OpenAIChatRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		return writeRelayError(stream, http.StatusBadRequest, "invalid_request_error", "invalid_json", "无效的 OpenAI 请求 JSON")
	}

	rules, err := g.Store.ListGrantModels(ctx, shareID)
	if err != nil {
		return writeRelayError(stream, http.StatusInternalServerError, "api_error", "store_error", "读取本地模型配置失败")
	}
	candidates := BuildCandidateChain(rules, req.Model)
	if len(candidates) == 0 {
		return writeRelayError(stream, http.StatusNotFound, "invalid_request_error", "agent_share_model_not_found", "对方暂未配置可用模型")
	}

	reqID := newRelayRequestID()
	created := g.now().Unix()
	var exhaustedWindows []string
	var lastErr error

	// Derive a per-request context and cancel upstream LLM immediately if the peer/Hub
	// closes the yamux stream (e.g. user clicked Stop, HTTP timeout, or grant paused/revoked).
	// After rawBody is fully read, the peer sends no further bytes on this stream until EOF/close.
	reqCtx, reqCancel := context.WithCancel(ctx)
	watcherDone := make(chan struct{})
	defer func() {
		reqCancel()
		// Wake the read watcher immediately on normal return so no goroutine lingers
		// even if the caller delays closing stream.
		_ = stream.SetReadDeadline(time.Now())
		<-watcherDone
	}()
	go func() {
		defer close(watcherDone)
		var b [1]byte
		_, _ = stream.Read(b[:])
		reqCancel()
	}()

	type resolvedEntry struct {
		cfg corelib.MaclawLLMConfig
		ok  bool
	}
	resolvedCache := make(map[string]resolvedEntry, len(candidates))
	streamHeaderWritten := false

	for _, rule := range candidates {
		if reqCtx.Err() != nil {
			return reqCtx.Err()
		}
		if g.isInCooldown(rule.ID) {
			lastErr = errors.New("provider temporarily unavailable (cooldown)")
			continue
		}
		entry, cached := resolvedCache[rule.LocalProviderID]
		if !cached {
			entry.cfg, entry.ok = g.Resolve(rule.LocalProviderID)
			resolvedCache[rule.LocalProviderID] = entry
		}
		if !entry.ok {
			lastErr = errors.New("local provider unavailable")
			continue
		}
		cfg := entry.cfg
		cfg.Model = rule.LocalModel
		if req.MaxCompletionTokens > 0 {
			cfg.MaxOutputTokens = req.MaxCompletionTokens
		} else if req.MaxTokens > 0 {
			cfg.MaxOutputTokens = req.MaxTokens
		}

		snap, allowed, qerr := g.tryReserveQuota(reqCtx, rule)
		if qerr != nil {
			lastErr = qerr
			continue
		}
		if !allowed {
			exhaustedWindows = append(exhaustedWindows, snap.ExhaustedWindow)
			continue
		}

		invoker := g.Invoker
		if invoker == nil {
			invoker = defaultLLMInvoker{}
		}

		if req.Stream {
			outputStarted, res, ierr := g.executeStreamingCandidate(reqCtx, reqCancel, stream, invoker, cfg, req, rule, reqID, created, &streamHeaderWritten)
			g.releaseQuota(rule)
			if ierr != nil {
				if !outputStarted {
					if reqCtx.Err() != nil {
						return reqCtx.Err()
					}
					g.markCooldown(rule.ID)
					lastErr = ierr
					continue
				}
				// Already sent first token: record partial usage and finish stream cleanly.
				g.recordUsage(context.Background(), shareID, rule, reqID, rawBody, res, "aborted")
				return nil
			}
			g.recordUsage(context.Background(), shareID, rule, reqID, rawBody, res, "ok")
			return nil
		}

		// Non-streaming invocation: flush the OpenAI response to the peer before
		// persisting the usage ledger row so SQLite commit never adds to response latency.
		res, ierr := invoker.Invoke(reqCtx, cfg, req, nil)
		g.releaseQuota(rule)
		if ierr != nil {
			if reqCtx.Err() != nil {
				return reqCtx.Err()
			}
			g.markCooldown(rule.ID)
			lastErr = ierr
			continue
		}
		werr := writeOpenAINonStreamResponse(stream, reqID, created, rule.ExposedModelID, res)
		g.recordUsage(context.Background(), shareID, rule, reqID, rawBody, res, "ok")
		return werr
	}

	var errType, errCode, errMsg string
	if len(exhaustedWindows) > 0 && lastErr == nil {
		win := exhaustedWindows[0]
		errType, errCode = "rate_limit_error", "agent_share_quota_exceeded"
		errMsg = fmt.Sprintf("已达到对方设置的 %s Token 上限，请稍后再试", quotaWindowLabel(win))
		if !streamHeaderWritten {
			return writeRelayError(stream, http.StatusTooManyRequests, errType, errCode, errMsg)
		}
	} else if len(exhaustedWindows) > 0 && lastErr != nil {
		errType, errCode = "rate_limit_error", "agent_share_quota_exceeded"
		errMsg = "所有可用服务商/模型均已配额用尽或暂时不可用，请稍后再试"
		if !streamHeaderWritten {
			return writeRelayError(stream, http.StatusTooManyRequests, errType, errCode, errMsg)
		}
	} else {
		errType, errCode = "api_error", "agent_share_upstream_error"
		errMsg = "对方上游模型服务暂时不可用，请稍后再试"
		if !streamHeaderWritten {
			return writeRelayError(stream, http.StatusBadGateway, errType, errCode, errMsg)
		}
	}
	return writeOpenAISSEError(stream, errType, errCode, errMsg)
}

type sseDeltaKind uint8

const (
	sseDeltaNone sseDeltaKind = iota
	sseDeltaContent
	sseDeltaReasoning
)

// sseCoalescer batches rapid consecutive content/reasoning deltas into single OpenAI SSE
// frames to cut JSON framing overhead and yamux/WebSocket frame count by ~60-75%.
// All writes to w (including header, coalesced deltas, tool calls, and trailers) are
// serialized under mu to prevent races between the flush timer and invoker callbacks.
// The very first delta is flushed immediately (0ms added TTFT).
type sseCoalescer struct {
	mu            sync.Mutex
	w             io.Writer
	reqID         string
	created       int64
	model         string
	window        time.Duration
	maxBytes      int
	onWriteErr    func()
	headerWritten *bool

	outputSent bool
	firstSent  bool
	closed     bool
	kind       sseDeltaKind
	buf        strings.Builder
	encodeBuf  bytes.Buffer
	lastFlush  time.Time
	timer      *time.Timer
	timerGen   uint64
	writeErr   error
}

func newSSECoalescer(w io.Writer, reqID string, created int64, model string, headerWritten *bool, onWriteErr func()) *sseCoalescer {
	return &sseCoalescer{
		w:             w,
		reqID:         reqID,
		created:       created,
		model:         model,
		window:        defaultSSECoalesceWindow,
		maxBytes:      defaultSSECoalesceBytes,
		onWriteErr:    onWriteErr,
		headerWritten: headerWritten,
	}
}

func (c *sseCoalescer) appendHeaderLocked(buf *bytes.Buffer) error {
	if c.headerWritten != nil && *c.headerWritten {
		return nil
	}
	raw, err := json.Marshal(RelayRespHeader{
		Status:        http.StatusOK,
		ContentType:   "text/event-stream; charset=utf-8",
		ResolvedModel: c.model,
	})
	if err != nil {
		return err
	}
	buf.Write(raw)
	buf.WriteByte('\n')
	if c.headerWritten != nil {
		*c.headerWritten = true
	}
	return nil
}

func (c *sseCoalescer) setWriteErrLocked(err error) {
	if c.writeErr == nil && err != nil {
		c.writeErr = err
		if c.onWriteErr != nil {
			c.onWriteErr()
		}
	}
}

func (c *sseCoalescer) stopTimerLocked() {
	c.timerGen++
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
}

func (c *sseCoalescer) outputEmitted() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.outputSent
}

func (c *sseCoalescer) pushDelta(kind sseDeltaKind, delta string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.writeErr != nil {
		return c.writeErr
	}
	if c.closed {
		return nil
	}
	// Switching delta type (e.g. reasoning -> content): flush pending immediately to preserve order.
	if c.kind != sseDeltaNone && c.kind != kind {
		if err := c.flushLocked(); err != nil {
			return err
		}
	}
	c.kind = kind
	c.buf.WriteString(delta)

	// Flush immediately on the very first token (zero TTFT penalty), or when buffer/window threshold is reached.
	if !c.firstSent || c.buf.Len() >= c.maxBytes || (!c.lastFlush.IsZero() && time.Since(c.lastFlush) >= c.window) {
		return c.flushLocked()
	}
	if c.timer == nil {
		c.timerGen++
		gen := c.timerGen
		c.timer = time.AfterFunc(c.window, func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.timerGen != gen {
				return
			}
			c.timer = nil
			if !c.closed && c.writeErr == nil && c.buf.Len() > 0 {
				_ = c.flushLocked()
			}
		})
	}
	return nil
}

func (c *sseCoalescer) appendPendingDeltaLocked(buf *bytes.Buffer) (bool, error) {
	c.stopTimerLocked()
	if c.buf.Len() == 0 {
		return false, nil
	}
	var delta openAISSEDelta
	switch c.kind {
	case sseDeltaContent:
		delta.Content = c.buf.String()
	case sseDeltaReasoning:
		delta.ReasoningContent = c.buf.String()
	}
	c.buf.Reset()
	c.kind = sseDeltaNone
	c.firstSent = true
	if err := appendOpenAISSEChunkBuf(buf, c.reqID, c.created, c.model, delta, nil, nil); err != nil {
		return false, err
	}
	return true, nil
}

func (c *sseCoalescer) writeDirectChunk(delta openAISSEDelta, finishReason *string, usage *openAIUsage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.writeErr != nil {
		return c.writeErr
	}
	c.encodeBuf.Reset()
	if err := c.appendHeaderLocked(&c.encodeBuf); err != nil {
		c.setWriteErrLocked(err)
		return err
	}
	if _, err := c.appendPendingDeltaLocked(&c.encodeBuf); err != nil {
		c.setWriteErrLocked(err)
		return err
	}
	if err := appendOpenAISSEChunkBuf(&c.encodeBuf, c.reqID, c.created, c.model, delta, finishReason, usage); err != nil {
		c.setWriteErrLocked(err)
		return err
	}
	if _, err := c.w.Write(c.encodeBuf.Bytes()); err != nil {
		c.setWriteErrLocked(err)
		return err
	}
	c.outputSent = true
	c.firstSent = true
	c.lastFlush = time.Now()
	return nil
}

func (c *sseCoalescer) writeKeepAlive(minIdle time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.writeErr != nil {
		return c.writeErr
	}
	if !c.lastFlush.IsZero() && time.Since(c.lastFlush) < minIdle {
		return nil
	}
	c.encodeBuf.Reset()
	if err := c.appendHeaderLocked(&c.encodeBuf); err != nil {
		c.setWriteErrLocked(err)
		return err
	}
	c.encodeBuf.WriteString(": keep-alive\n\n")
	if _, err := c.w.Write(c.encodeBuf.Bytes()); err != nil {
		c.setWriteErrLocked(err)
		return err
	}
	c.lastFlush = time.Now()
	return nil
}

// finish flushes any buffered delta together with the final finish_reason/usage
// chunk and the SSE [DONE] sentinel in a single yamux/WebSocket write.
func (c *sseCoalescer) finish(finishReason string, usage *openAIUsage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopTimerLocked()
	if c.writeErr != nil {
		return c.writeErr
	}
	c.closed = true
	c.encodeBuf.Reset()
	if err := c.appendHeaderLocked(&c.encodeBuf); err != nil {
		c.setWriteErrLocked(err)
		return err
	}
	if _, err := c.appendPendingDeltaLocked(&c.encodeBuf); err != nil {
		c.setWriteErrLocked(err)
		return err
	}
	if err := appendOpenAISSEChunkBuf(&c.encodeBuf, c.reqID, c.created, c.model, openAISSEDelta{}, &finishReason, usage); err != nil {
		c.setWriteErrLocked(err)
		return err
	}
	c.encodeBuf.WriteString("data: [DONE]\n\n")
	if _, err := c.w.Write(c.encodeBuf.Bytes()); err != nil {
		c.setWriteErrLocked(err)
		return err
	}
	c.outputSent = true
	c.lastFlush = time.Now()
	return nil
}

func (c *sseCoalescer) close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopTimerLocked()
	if c.closed {
		return c.writeErr
	}
	err := c.flushLocked()
	c.closed = true
	return err
}

func (c *sseCoalescer) flushLocked() error {
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	if c.writeErr != nil {
		return c.writeErr
	}
	if c.buf.Len() == 0 {
		return nil
	}
	c.encodeBuf.Reset()
	if err := c.appendHeaderLocked(&c.encodeBuf); err != nil {
		c.setWriteErrLocked(err)
		return err
	}
	if _, err := c.appendPendingDeltaLocked(&c.encodeBuf); err != nil {
		c.setWriteErrLocked(err)
		return err
	}
	c.lastFlush = time.Now()
	if _, err := c.w.Write(c.encodeBuf.Bytes()); err != nil {
		c.setWriteErrLocked(err)
		return err
	}
	c.outputSent = true
	return nil
}

func (g *Gateway) executeStreamingCandidate(
	ctx context.Context,
	cancelUpstream context.CancelFunc,
	stream net.Conn,
	invoker UpstreamInvoker,
	cfg corelib.MaclawLLMConfig,
	req OpenAIChatRequest,
	rule ModelRule,
	reqID string,
	created int64,
	headerWritten *bool,
) (bool, *InvokeResult, error) {
	coalescer := newSSECoalescer(stream, reqID, created, rule.ExposedModelID, headerWritten, cancelUpstream)
	defer func() { _ = coalescer.close() }()

	// Periodic SSE comment heartbeat prevents 60s reverse-proxy (Nginx/Cloudflare) 504 timeouts
	// when reasoning models think for >60s before emitting the first token or pause mid-stream.
	keepAliveInterval := g.SSEKeepAliveInterval
	if keepAliveInterval <= 0 {
		keepAliveInterval = defaultSSEKeepAlive
	}
	kaStop := make(chan struct{})
	kaDone := make(chan struct{})
	go func() {
		defer close(kaDone)
		ticker := time.NewTicker(keepAliveInterval)
		defer ticker.Stop()
		for {
			select {
			case <-kaStop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := coalescer.writeKeepAlive(keepAliveInterval); err != nil {
					return
				}
			}
		}
	}()
	stopKeepAlive := func() {
		select {
		case <-kaStop:
		default:
			close(kaStop)
		}
		<-kaDone
	}
	defer stopKeepAlive()

	var streamedText strings.Builder
	emittedContent := false
	emittedReasoning := false
	emittedToolCalls := false
	cb := &StreamCallbacks{
		OnContentDelta: func(delta string) error {
			if delta == "" {
				return nil
			}
			emittedContent = true
			streamedText.WriteString(delta)
			return coalescer.pushDelta(sseDeltaContent, delta)
		},
		OnReasoningDelta: func(delta string) error {
			if delta == "" {
				return nil
			}
			emittedReasoning = true
			streamedText.WriteString(delta)
			return coalescer.pushDelta(sseDeltaReasoning, delta)
		},
		OnToolCall: func(index int, id, name, argsDelta string) error {
			emittedToolCalls = true
			tc := openAISSEToolCall{
				Index: index,
				ID:    id,
				Type:  "function",
				Function: openAISSEToolCallFunc{
					Name:      name,
					Arguments: argsDelta,
				},
			}
			return coalescer.writeDirectChunk(openAISSEDelta{ToolCalls: []openAISSEToolCall{tc}}, nil, nil)
		},
	}

	res, err := invoker.Invoke(ctx, cfg, req, cb)
	stopKeepAlive()
	if err != nil {
		_ = coalescer.close()
		if res == nil {
			res = &InvokeResult{Content: streamedText.String()}
		}
		return coalescer.outputEmitted(), res, err
	}
	// Emit any reasoning, content, or tool calls that the upstream returned in the final
	// response without streaming deltas (e.g., text streamed + tool_calls returned at end).
	if res != nil {
		if !emittedReasoning && res.ReasoningContent != "" {
			_ = coalescer.writeDirectChunk(openAISSEDelta{ReasoningContent: res.ReasoningContent}, nil, nil)
		}
		if !emittedContent && res.Content != "" {
			_ = coalescer.writeDirectChunk(openAISSEDelta{Content: res.Content}, nil, nil)
		}
		if !emittedToolCalls && len(res.ToolCalls) > 0 {
			tcs := make([]openAISSEToolCall, len(res.ToolCalls))
			for i, tc := range res.ToolCalls {
				tcs[i] = openAISSEToolCall{
					Index: i,
					ID:    tc.ID,
					Type:  "function",
					Function: openAISSEToolCallFunc{
						Name:      tc.Function.Name,
						Arguments: tc.Function.Arguments,
					},
				}
			}
			_ = coalescer.writeDirectChunk(openAISSEDelta{ToolCalls: tcs}, nil, nil)
		}
	}

	finishReason := "stop"
	if res != nil && strings.TrimSpace(res.FinishReason) != "" {
		finishReason = strings.TrimSpace(res.FinishReason)
	} else if res != nil && len(res.ToolCalls) > 0 {
		finishReason = "tool_calls"
	}
	var usage *openAIUsage
	if res != nil && (res.TotalTokens > 0 || res.PromptTokens > 0 || res.CompletionTokens > 0) {
		total := res.TotalTokens
		if total == 0 {
			total = res.PromptTokens + res.CompletionTokens
		}
		usage = &openAIUsage{
			PromptTokens:     res.PromptTokens,
			CompletionTokens: res.CompletionTokens,
			TotalTokens:      total,
		}
	}
	_ = coalescer.finish(finishReason, usage)
	return true, res, nil
}

func (g *Gateway) recordUsage(ctx context.Context, shareID string, rule ModelRule, reqID string, rawBody []byte, res *InvokeResult, status string) {
	if g.Store == nil {
		return
	}
	var promptTok, compTok, totalTok int64
	estimated := false
	if res != nil {
		promptTok = res.PromptTokens
		compTok = res.CompletionTokens
		totalTok = res.TotalTokens
		if totalTok == 0 {
			totalTok = promptTok + compTok
		}
	}
	if totalTok == 0 {
		// Conservative fallback estimate when upstream omits usage (rune-aware for CJK text).
		// Reuse rawBody directly instead of re-marshaling req.Messages.
		estimated = true
		if len(rawBody) > 0 {
			promptTok = int64(utf8.RuneCount(rawBody)/2) + 1
		}
		if res != nil {
			compTok = int64(utf8.RuneCountInString(res.Content)+utf8.RuneCountInString(res.ReasoningContent))/2 + 1
		}
		totalTok = promptTok + compTok
	}
	_ = g.Store.RecordUsage(ctx, UsageRecord{
		ShareID:          shareID,
		ModelRuleID:      rule.ID,
		ExposedModelID:   rule.ExposedModelID,
		RequestID:        reqID,
		PromptTokens:     promptTok,
		CompletionTokens: compTok,
		TotalTokens:      totalTok,
		Estimated:        estimated,
		Status:           status,
		CreatedAt:        g.now().UnixMilli(),
	})
}

func writeOpenAISSEError(w io.Writer, errType, code, msg string) error {
	raw, err := json.Marshal(map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    errType,
			"code":    code,
		},
	})
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	buf.Grow(len(raw) + 24)
	buf.WriteString("data: ")
	buf.Write(raw)
	buf.WriteString("\n\ndata: [DONE]\n\n")
	_, err = w.Write(buf.Bytes())
	return err
}

func writeRelayError(w io.Writer, status int, errType, code, msg string) error {
	hdrRaw, err := json.Marshal(RelayRespHeader{
		Status:      status,
		ContentType: "application/json",
	})
	if err != nil {
		return err
	}
	bodyRaw, err := json.Marshal(map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    errType,
			"code":    code,
		},
	})
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	buf.Grow(len(hdrRaw) + len(bodyRaw) + 2)
	buf.Write(hdrRaw)
	buf.WriteByte('\n')
	buf.Write(bodyRaw)
	buf.WriteByte('\n')
	_, err = w.Write(buf.Bytes())
	return err
}

type openAISSEToolCallFunc struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments"`
}

type openAISSEToolCall struct {
	Index    int                   `json:"index"`
	ID       string                `json:"id,omitempty"`
	Type     string                `json:"type"`
	Function openAISSEToolCallFunc `json:"function"`
}

type openAISSEDelta struct {
	Content          string              `json:"content,omitempty"`
	ReasoningContent string              `json:"reasoning_content,omitempty"`
	ToolCalls        []openAISSEToolCall `json:"tool_calls,omitempty"`
}

type openAISSEChoice struct {
	Index        int            `json:"index"`
	Delta        openAISSEDelta `json:"delta"`
	FinishReason *string        `json:"finish_reason"`
}

type openAIUsage struct {
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	TotalTokens      int64 `json:"total_tokens"`
}

type openAISSEChunk struct {
	ID      string            `json:"id"`
	Object  string            `json:"object"`
	Created int64             `json:"created"`
	Model   string            `json:"model"`
	Choices []openAISSEChoice `json:"choices"`
	Usage   *openAIUsage      `json:"usage,omitempty"`
}

func appendOpenAISSEChunkBuf(buf *bytes.Buffer, id string, created int64, model string, delta openAISSEDelta, finishReason *string, usage *openAIUsage) error {
	chunk := openAISSEChunk{
		ID:      id,
		Object:  "chat.completion.chunk",
		Created: created,
		Model:   model,
		Choices: []openAISSEChoice{{
			Index:        0,
			Delta:        delta,
			FinishReason: finishReason,
		}},
		Usage: usage,
	}
	raw, err := json.Marshal(chunk)
	if err != nil {
		return err
	}
	buf.Grow(len(raw) + 8)
	buf.WriteString("data: ")
	buf.Write(raw)
	buf.WriteString("\n\n")
	return nil
}

type openAINonStreamMessage struct {
	Role             string         `json:"role"`
	Content          string         `json:"content"`
	ReasoningContent string         `json:"reasoning_content,omitempty"`
	ToolCalls        []llm.ToolCall `json:"tool_calls,omitempty"`
}

type openAINonStreamChoice struct {
	Index        int                    `json:"index"`
	Message      openAINonStreamMessage `json:"message"`
	FinishReason string                 `json:"finish_reason"`
}

type openAINonStreamResponse struct {
	ID      string                  `json:"id"`
	Object  string                  `json:"object"`
	Created int64                   `json:"created"`
	Model   string                  `json:"model"`
	Choices []openAINonStreamChoice `json:"choices"`
	Usage   openAIUsage             `json:"usage"`
}

func writeOpenAINonStreamResponse(w io.Writer, id string, created int64, model string, res *InvokeResult) error {
	hdrRaw, err := json.Marshal(RelayRespHeader{
		Status:        http.StatusOK,
		ContentType:   "application/json",
		ResolvedModel: model,
	})
	if err != nil {
		return err
	}
	msg := openAINonStreamMessage{Role: "assistant"}
	finishReason := "stop"
	var promptTok, compTok, totalTok int64
	if res != nil {
		msg.Content = res.Content
		msg.ReasoningContent = res.ReasoningContent
		if len(res.ToolCalls) > 0 {
			msg.ToolCalls = res.ToolCalls
			finishReason = "tool_calls"
		}
		if strings.TrimSpace(res.FinishReason) != "" {
			finishReason = strings.TrimSpace(res.FinishReason)
		}
		promptTok = res.PromptTokens
		compTok = res.CompletionTokens
		totalTok = res.TotalTokens
		if totalTok == 0 {
			totalTok = promptTok + compTok
		}
	}
	payload := openAINonStreamResponse{
		ID:      id,
		Object:  "chat.completion",
		Created: created,
		Model:   model,
		Choices: []openAINonStreamChoice{{
			Index:        0,
			Message:      msg,
			FinishReason: finishReason,
		}},
		Usage: openAIUsage{
			PromptTokens:     promptTok,
			CompletionTokens: compTok,
			TotalTokens:      totalTok,
		},
	}
	bodyRaw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	buf.Grow(len(hdrRaw) + len(bodyRaw) + 2)
	buf.Write(hdrRaw)
	buf.WriteByte('\n')
	buf.Write(bodyRaw)
	buf.WriteByte('\n')
	_, err = w.Write(buf.Bytes())
	return err
}

func quotaWindowLabel(win string) string {
	switch win {
	case "5h":
		return "5小时"
	case "daily":
		return "每日"
	case "monthly":
		return "每月"
	default:
		return ""
	}
}

func newRelayRequestID() string {
	buf := make([]byte, 12)
	_, _ = io.ReadFull(rand.Reader, buf)
	return "chatcmpl-as-" + hex.EncodeToString(buf)
}

// defaultLLMInvoker bridges any corelib.MaclawLLMConfig protocol (OpenAI Chat, OpenAI Responses,
// Anthropic Messages, Google Gemini, OAuth, etc.) via corelib/llm into normalized OpenAI output.
type defaultLLMInvoker struct{}

func (defaultLLMInvoker) Invoke(ctx context.Context, cfg corelib.MaclawLLMConfig, req OpenAIChatRequest, cb *StreamCallbacks) (*InvokeResult, error) {
	timeout := 5 * time.Minute
	if cfg.TimeoutSec > 0 {
		t := time.Duration(cfg.TimeoutSec) * time.Second
		if t < 10*time.Second {
			t = 10 * time.Second
		} else if t > 10*time.Minute {
			t = 10 * time.Minute
		}
		timeout = t
	}
	// Reuse the process-wide shared LLM transport so Agent Share benefits from
	// warm HTTP/2 + TLS connections already established by MaClaw GUI.
	httpClient := llm.NewSharedHTTPClient()
	httpClient.Timeout = timeout
	var tools []map[string]any
	for _, t := range req.Tools {
		if m, ok := t.(map[string]any); ok {
			tools = append(tools, m)
		}
	}

	var onDelta func(string)
	var onReasoning func(string)
	if cb != nil {
		if cb.OnContentDelta != nil {
			onDelta = func(d string) { _ = cb.OnContentDelta(d) }
		}
		if cb.OnReasoningDelta != nil {
			onReasoning = func(d string) { _ = cb.OnReasoningDelta(d) }
		}
	}

	var (
		resp *llm.Response
		err  error
	)
	proto := strings.ToLower(strings.TrimSpace(cfg.Protocol))
	wire := strings.ToLower(strings.TrimSpace(cfg.WireAPI))
	switch {
	case proto == "anthropic":
		resp, err = llm.DoAnthropicRequestStreamWithReasoning(ctx, cfg, req.Messages, tools, httpClient, onDelta, onReasoning)
	case proto == "google" || proto == "gemini":
		resp, err = llm.DoGoogleRequestStreamWithReasoning(ctx, cfg, req.Messages, tools, httpClient, onDelta, onReasoning)
	case wire == "responses":
		resp, err = llm.DoResponsesAPIRequestStream(ctx, cfg, req.Messages, tools, httpClient, onDelta, onReasoning)
	default:
		resp, err = llm.DoOpenAIRequestStreamWithReasoning(ctx, cfg, req.Messages, tools, httpClient, onDelta, onReasoning)
	}
	if err != nil {
		return nil, err
	}
	if resp == nil || len(resp.Choices) == 0 {
		return &InvokeResult{}, nil
	}
	ch := resp.Choices[0]
	out := &InvokeResult{
		Content:          ch.Message.Content,
		ReasoningContent: ch.Message.ReasoningContent,
		ToolCalls:        ch.Message.ToolCalls,
		FinishReason:     ch.FinishReason,
	}
	if resp.Usage != nil {
		out.PromptTokens = int64(resp.Usage.InputTokens)
		out.CompletionTokens = int64(resp.Usage.OutputTokens)
		out.TotalTokens = int64(resp.Usage.TotalTokens)
	}
	return out, nil
}
