package agentshare

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

type stubInvoker struct {
	fn func(ctx context.Context, cfg corelib.MaclawLLMConfig, req OpenAIChatRequest, cb *StreamCallbacks) (*InvokeResult, error)
}

func (s stubInvoker) Invoke(ctx context.Context, cfg corelib.MaclawLLMConfig, req OpenAIChatRequest, cb *StreamCallbacks) (*InvokeResult, error) {
	return s.fn(ctx, cfg, req, cb)
}

func runRelayCall(t *testing.T, gw *Gateway, shareID string, reqBody OpenAIChatRequest) (RelayRespHeader, string) {
	t.Helper()
	raw, err := json.Marshal(reqBody)
	if err != nil {
		t.Fatalf("marshal req: %v", err)
	}
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	errCh := make(chan error, 1)
	go func() {
		errCh <- gw.HandleRelayStream(context.Background(), shareID, int64(len(raw)), c2)
		_ = c2.Close()
	}()

	if _, err := c1.Write(raw); err != nil {
		t.Fatalf("write req: %v", err)
	}
	br := bufio.NewReader(c1)
	hdrLine, err := br.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read hdr: %v", err)
	}
	var hdr RelayRespHeader
	if err := json.Unmarshal(hdrLine, &hdr); err != nil {
		t.Fatalf("unmarshal hdr: %v (line=%q)", err, string(hdrLine))
	}
	bodyBytes, _ := io.ReadAll(br)
	if err := <-errCh; err != nil {
		t.Fatalf("HandleRelayStream err: %v", err)
	}
	return hdr, string(bodyBytes)
}

func TestGatewayWaterfallFailoverOnQuotaAndUpstreamError(t *testing.T) {
	st, err := OpenLocalStore(":memory:")
	if err != nil {
		t.Fatalf("OpenLocalStore: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	if err := st.UpsertGrant(ctx, LocalGrant{
		ShareID:        "as_1",
		ConsumerUserID: "u-alice",
		ConsumerLabel:  "Alice",
		Status:         GrantStatusActive,
	}); err != nil {
		t.Fatalf("UpsertGrant: %v", err)
	}

	// Configure 3 providers/models in priority order:
	//   #1 (default): prov-a / claude-sonnet (5h limit = 500 tokens)
	//   #2: prov-b / gpt-5 (will fail upstream once)
	//   #3: prov-c / deepseek-v3 (unlimited)
	if err := st.ReplaceGrantModels(ctx, "as_1", []ModelRule{
		{ID: "r1", ShareID: "as_1", LocalProviderID: "prov-a", LocalModel: "claude-sonnet-4", ExposedModelID: "claude-sonnet", IsDefault: true, Limit5hTokens: 500, Enabled: true},
		{ID: "r2", ShareID: "as_1", LocalProviderID: "prov-b", LocalModel: "gpt-5", ExposedModelID: "gpt-5", Limit5hTokens: 0, Enabled: true},
		{ID: "r3", ShareID: "as_1", LocalProviderID: "prov-c", LocalModel: "deepseek-v3", ExposedModelID: "deepseek-v3", Limit5hTokens: 0, Enabled: true},
	}); err != nil {
		t.Fatalf("ReplaceGrantModels: %v", err)
	}

	gw := NewGateway(st, func(localProviderID string) (corelib.MaclawLLMConfig, bool) {
		switch localProviderID {
		case "prov-a":
			return corelib.MaclawLLMConfig{URL: "https://a.test", Protocol: "anthropic"}, true
		case "prov-b":
			return corelib.MaclawLLMConfig{URL: "https://b.test", Protocol: "openai"}, true
		case "prov-c":
			return corelib.MaclawLLMConfig{URL: "https://c.test", Protocol: "openai"}, true
		default:
			return corelib.MaclawLLMConfig{}, false
		}
	})

	var calledModels []string
	gw.Invoker = stubInvoker{fn: func(_ context.Context, cfg corelib.MaclawLLMConfig, _ OpenAIChatRequest, cb *StreamCallbacks) (*InvokeResult, error) {
		calledModels = append(calledModels, cfg.Model)
		if cfg.Model == "gpt-5" {
			return nil, errors.New("HTTP 503 upstream down")
		}
		if cb != nil && cb.OnContentDelta != nil {
			_ = cb.OnContentDelta("hello from " + cfg.Model)
		}
		return &InvokeResult{
			Content:          "hello from " + cfg.Model,
			PromptTokens:     300,
			CompletionTokens: 250,
			TotalTokens:      550, // exceeds r1's 500 5h limit after first call!
		}, nil
	}}

	// Call 1: uses default rule r1 (claude-sonnet-4).
	hdr1, body1 := runRelayCall(t, gw, "as_1", OpenAIChatRequest{
		Model:    "claude-sonnet",
		Messages: []any{map[string]any{"role": "user", "content": "hi"}},
		Stream:   true,
	})
	if hdr1.Status != http.StatusOK || hdr1.ResolvedModel != "claude-sonnet" {
		t.Fatalf("call 1 unexpected header: %+v", hdr1)
	}
	if !strings.Contains(body1, "hello from claude-sonnet-4") || !strings.Contains(body1, "data: [DONE]") {
		t.Fatalf("call 1 unexpected SSE body: %s", body1)
	}

	// Call 2: r1 is now over its 500-token 5h limit -> automatically skips r1,
	// tries r2 (gpt-5 -> upstream 503 error before first token) -> automatically falls over to r3 (deepseek-v3)!
	calledModels = nil
	hdr2, body2 := runRelayCall(t, gw, "as_1", OpenAIChatRequest{
		Model:    "claude-sonnet",
		Messages: []any{map[string]any{"role": "user", "content": "hi again"}},
		Stream:   false,
	})
	if hdr2.Status != http.StatusOK || hdr2.ResolvedModel != "deepseek-v3" {
		t.Fatalf("call 2 expected failover to deepseek-v3, got header=%+v body=%s", hdr2, body2)
	}
	if len(calledModels) != 2 || calledModels[0] != "gpt-5" || calledModels[1] != "deepseek-v3" {
		t.Fatalf("expected failover order [gpt-5, deepseek-v3], got %v", calledModels)
	}
	if !strings.Contains(body2, "hello from deepseek-v3") {
		t.Fatalf("call 2 unexpected JSON body: %s", body2)
	}

	// Verify usage ledger: r1 has 550, r2 has 0, r3 has 550.
	rules, _ := st.ListGrantModels(ctx, "as_1")
	u1, _ := st.GetRuleUsage(ctx, rules[0], 0)
	u2, _ := st.GetRuleUsage(ctx, rules[1], 0)
	u3, _ := st.GetRuleUsage(ctx, rules[2], 0)
	if u1.Used5hTokens != 550 || u2.Used5hTokens != 0 || u3.Used5hTokens != 550 {
		t.Fatalf("unexpected usage attribution: r1=%d r2=%d r3=%d", u1.Used5hTokens, u2.Used5hTokens, u3.Used5hTokens)
	}

	// Pause grant -> returns 403 agent_share_paused immediately.
	_ = st.SetGrantStatus(ctx, "as_1", GrantStatusPaused)
	hdr3, body3 := runRelayCall(t, gw, "as_1", OpenAIChatRequest{
		Model:    "claude-sonnet",
		Messages: []any{map[string]any{"role": "user", "content": "blocked"}},
	})
	if hdr3.Status != http.StatusForbidden || !strings.Contains(body3, "agent_share_paused") {
		t.Fatalf("expected 403 paused, got hdr=%+v body=%s", hdr3, body3)
	}
}

func TestGatewayQuotaWindowsAndZeroUnlimited(t *testing.T) {
	st, err := OpenLocalStore(":memory:")
	if err != nil {
		t.Fatalf("OpenLocalStore: %v", err)
	}
	defer st.Close()
	base := time.Date(2026, 12, 28, 12, 0, 0, 0, time.Local)
	st.now = func() time.Time { return base }

	rule := ModelRule{
		ID:                 "r_win",
		ShareID:            "as_win",
		ExposedModelID:     "m1",
		Limit5hTokens:      1000,
		LimitDailyTokens:   2000,
		LimitMonthlyTokens: 0, // unlimited
		Enabled:            true,
	}
	// Record 800 tokens 6 hours ago (outside 5h window, inside today).
	_ = st.RecordUsage(context.Background(), UsageRecord{
		ShareID:        "as_win",
		ModelRuleID:    "r_win",
		ExposedModelID: "m1",
		RequestID:      "req-old",
		TotalTokens:    800,
		Status:         "ok",
		CreatedAt:      base.Add(-6 * time.Hour).UnixMilli(),
	})
	// Record 500 tokens 1 hour ago (inside 5h window and today).
	_ = st.RecordUsage(context.Background(), UsageRecord{
		ShareID:        "as_win",
		ModelRuleID:    "r_win",
		ExposedModelID: "m1",
		RequestID:      "req-new",
		TotalTokens:    500,
		Status:         "ok",
		CreatedAt:      base.Add(-1 * time.Hour).UnixMilli(),
	})
	snap, err := st.GetRuleUsage(context.Background(), rule, 0)
	if err != nil {
		t.Fatalf("GetRuleUsage: %v", err)
	}
	if snap.Used5hTokens != 500 || snap.UsedDailyTokens != 1300 || snap.QuotaExhausted {
		t.Fatalf("unexpected usage snapshot: %+v", snap)
	}
}

func TestGatewayStreamingTextAndToolCalls(t *testing.T) {
	st, err := OpenLocalStore(":memory:")
	if err != nil {
		t.Fatalf("OpenLocalStore: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	_ = st.UpsertGrant(ctx, LocalGrant{ShareID: "as_tc", ConsumerUserID: "u-a", ConsumerLabel: "A", Status: GrantStatusActive})
	_ = st.ReplaceGrantModels(ctx, "as_tc", []ModelRule{
		{ID: "r_tc", ShareID: "as_tc", LocalProviderID: "p1", LocalModel: "claude-sonnet-4", ExposedModelID: "claude-sonnet", IsDefault: true, Enabled: true},
	})
	gw := NewGateway(st, func(string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "https://p1.test", Protocol: "anthropic"}, true
	})
	gw.Invoker = stubInvoker{fn: func(_ context.Context, _ corelib.MaclawLLMConfig, _ OpenAIChatRequest, cb *StreamCallbacks) (*InvokeResult, error) {
		_ = cb.OnContentDelta("Checking weather...")
		return &InvokeResult{
			Content: "Checking weather...",
			ToolCalls: []llm.ToolCall{
				{ID: "call_1", Type: "function", Function: llm.ToolCallFunction{Name: "get_weather", Arguments: `{"city":"Beijing"}`}},
			},
			FinishReason: "tool_calls",
			TotalTokens:  120,
		}, nil
	}}
	hdr, body := runRelayCall(t, gw, "as_tc", OpenAIChatRequest{
		Model:    "claude-sonnet",
		Messages: []any{map[string]any{"role": "user", "content": "weather?"}},
		Stream:   true,
	})
	if hdr.Status != http.StatusOK {
		t.Fatalf("unexpected status: %+v", hdr)
	}
	if !strings.Contains(body, "Checking weather...") || !strings.Contains(body, "get_weather") {
		t.Fatalf("expected both streamed text and tool_calls in SSE, got: %s", body)
	}
}

func TestLocalStoreListGrantIDsAndDeleteCascade(t *testing.T) {
	st, err := OpenLocalStore(":memory:")
	if err != nil {
		t.Fatalf("OpenLocalStore: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	for _, id := range []string{"as_a", "as_b"} {
		if err := st.UpsertGrant(ctx, LocalGrant{
			ShareID:        id,
			ConsumerUserID: "u_" + id,
			ConsumerLabel:  "User " + id,
			Status:         GrantStatusActive,
		}); err != nil {
			t.Fatalf("UpsertGrant(%s): %v", id, err)
		}
		if err := st.ReplaceGrantModels(ctx, id, []ModelRule{{
			LocalProviderID: "prov_1",
			LocalModel:      "m1",
			ExposedModelID:  "m1",
			IsDefault:       true,
			Enabled:         true,
		}}); err != nil {
			t.Fatalf("ReplaceGrantModels(%s): %v", id, err)
		}
	}

	ids, err := st.ListGrantIDs(ctx)
	if err != nil {
		t.Fatalf("ListGrantIDs: %v", err)
	}
	if len(ids) != 2 {
		t.Fatalf("expected 2 grant IDs, got %v", ids)
	}

	if err := st.DeleteGrant(ctx, "as_a"); err != nil {
		t.Fatalf("DeleteGrant(as_a): %v", err)
	}
	rules, err := st.ListGrantModels(ctx, "as_a")
	if err != nil {
		t.Fatalf("ListGrantModels(as_a): %v", err)
	}
	if len(rules) != 0 {
		t.Fatalf("expected cascaded deletion of as_a models, got %+v", rules)
	}

	ids, err = st.ListGrantIDs(ctx)
	if err != nil {
		t.Fatalf("ListGrantIDs after delete: %v", err)
	}
	if len(ids) != 1 || ids[0] != "as_b" {
		t.Fatalf("expected only [as_b], got %v", ids)
	}
}

func TestLocalStoreUsageLedgerPageAndClear(t *testing.T) {
	st, err := OpenLocalStore(":memory:")
	if err != nil {
		t.Fatalf("OpenLocalStore: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	baseMs := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC).UnixMilli()
	for i := 0; i < 120; i++ {
		if err := st.RecordUsage(ctx, UsageRecord{
			ShareID:          "as_page",
			ModelRuleID:      "r1",
			ExposedModelID:   "gpt-4o",
			RequestID:        fmt.Sprintf("req_%03d", i),
			PromptTokens:     10,
			CompletionTokens: 20,
			TotalTokens:      30,
			Status:           "ok",
			CreatedAt:        baseMs + int64(i*1000),
		}); err != nil {
			t.Fatalf("RecordUsage(%d): %v", i, err)
		}
	}

	p1, total, err := st.ListShareUsageLedgerPage(ctx, "as_page", 1, 50)
	if err != nil || total != 120 || len(p1) != 50 {
		t.Fatalf("page 1: len=%d total=%d err=%v", len(p1), total, err)
	}
	if p1[0].RequestID != "req_119" || p1[49].RequestID != "req_070" {
		t.Fatalf("unexpected page 1 order: first=%s last=%s", p1[0].RequestID, p1[49].RequestID)
	}

	p3, total3, err := st.ListShareUsageLedgerPage(ctx, "as_page", 3, 50)
	if err != nil || total3 != 120 || len(p3) != 20 {
		t.Fatalf("page 3: len=%d total=%d err=%v", len(p3), total3, err)
	}
	if p3[0].RequestID != "req_019" || p3[19].RequestID != "req_000" {
		t.Fatalf("unexpected page 3 order: first=%s last=%s", p3[0].RequestID, p3[19].RequestID)
	}

	all, err := st.ListAllShareUsageLedger(ctx, "as_page")
	if err != nil || len(all) != 120 {
		t.Fatalf("ListAllShareUsageLedger: len=%d err=%v", len(all), err)
	}

	deleted, err := st.ClearShareUsageLedger(ctx, "as_page")
	if err != nil || deleted != 120 {
		t.Fatalf("ClearShareUsageLedger: deleted=%d err=%v", deleted, err)
	}
	after, totalAfter, err := st.ListShareUsageLedgerPage(ctx, "as_page", 1, 50)
	if err != nil || totalAfter != 0 || len(after) != 0 {
		t.Fatalf("after clear: len=%d total=%d err=%v", len(after), totalAfter, err)
	}
}

func TestLocalStoreUsageByPeriod(t *testing.T) {
	st, err := OpenLocalStore(":memory:")
	if err != nil {
		t.Fatalf("OpenLocalStore: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	samples := []struct {
		ts     time.Time
		prompt int64
		comp   int64
	}{
		{time.Date(2025, 11, 10, 10, 0, 0, 0, time.Local), 100, 50},
		{time.Date(2026, 12, 20, 10, 0, 0, 0, time.Local), 200, 100},
		{time.Date(2026, 12, 28, 9, 0, 0, 0, time.Local), 300, 150},
		{time.Date(2026, 12, 28, 15, 0, 0, 0, time.Local), 400, 200},
	}
	for i, s := range samples {
		if err := st.RecordUsage(ctx, UsageRecord{
			ShareID:          "as_period",
			ModelRuleID:      "r1",
			ExposedModelID:   "m1",
			RequestID:        fmt.Sprintf("p_%d", i),
			PromptTokens:     s.prompt,
			CompletionTokens: s.comp,
			TotalTokens:      s.prompt + s.comp,
			Status:           "ok",
			CreatedAt:        s.ts.UnixMilli(),
		}); err != nil {
			t.Fatalf("RecordUsage(%d): %v", i, err)
		}
	}

	days, err := st.GetShareUsageByPeriod(ctx, "as_period", "day", 30)
	if err != nil || len(days) != 3 {
		t.Fatalf("day buckets: %+v err=%v", days, err)
	}
	if days[0].Bucket != "2026-12-28" || days[0].Requests != 2 || days[0].TotalTokens != 1050 {
		t.Fatalf("unexpected newest day bucket: %+v", days[0])
	}

	weeks, err := st.GetShareUsageByPeriod(ctx, "as_period", "week", 12)
	if err != nil || len(weeks) < 2 {
		t.Fatalf("week buckets: %+v err=%v", weeks, err)
	}

	months, err := st.GetShareUsageByPeriod(ctx, "as_period", "month", 12)
	if err != nil || len(months) != 2 {
		t.Fatalf("month buckets: %+v err=%v", months, err)
	}
	if months[0].Bucket != "2026-12" || months[0].Requests != 3 || months[0].TotalTokens != 1350 {
		t.Fatalf("unexpected newest month bucket: %+v", months[0])
	}

	years, err := st.GetShareUsageByPeriod(ctx, "as_period", "year", 5)
	if err != nil || len(years) != 2 {
		t.Fatalf("year buckets: %+v err=%v", years, err)
	}
	if years[0].Bucket != "2026" || years[0].Requests != 3 || years[0].TotalTokens != 1350 {
		t.Fatalf("unexpected newest year bucket: %+v", years[0])
	}
	if years[1].Bucket != "2025" || years[1].Requests != 1 || years[1].TotalTokens != 150 {
		t.Fatalf("unexpected 2025 year bucket: %+v", years[1])
	}
}

func TestGatewaySSECoalescingPreservesOrderAndReducesFrames(t *testing.T) {
	st, err := OpenLocalStore(":memory:")
	if err != nil {
		t.Fatalf("OpenLocalStore: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	_ = st.UpsertGrant(ctx, LocalGrant{ShareID: "as_coal", ConsumerUserID: "u-a", ConsumerLabel: "A", Status: GrantStatusActive})
	_ = st.ReplaceGrantModels(ctx, "as_coal", []ModelRule{
		{ID: "r_coal", ShareID: "as_coal", LocalProviderID: "p1", LocalModel: "m1", ExposedModelID: "m1", IsDefault: true, Enabled: true},
	})
	gw := NewGateway(st, func(string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "https://p1.test", Protocol: "openai"}, true
	})
	gw.Invoker = stubInvoker{fn: func(_ context.Context, _ corelib.MaclawLLMConfig, _ OpenAIChatRequest, cb *StreamCallbacks) (*InvokeResult, error) {
		// Emit 3 reasoning deltas followed by 10 rapid small content deltas.
		for _, r := range []string{"step1 ", "step2 ", "step3"} {
			if err := cb.OnReasoningDelta(r); err != nil {
				return nil, err
			}
		}
		for _, tok := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
			if err := cb.OnContentDelta(tok); err != nil {
				return nil, err
			}
		}
		return &InvokeResult{
			ReasoningContent: "step1 step2 step3",
			Content:          "abcdefghij",
			FinishReason:     "stop",
			TotalTokens:      42,
		}, nil
	}}

	hdr, body := runRelayCall(t, gw, "as_coal", OpenAIChatRequest{
		Model:    "m1",
		Messages: []any{map[string]any{"role": "user", "content": "hi"}},
		Stream:   true,
	})
	if hdr.Status != http.StatusOK {
		t.Fatalf("unexpected status: %+v", hdr)
	}

	var gotReasoning, gotContent strings.Builder
	dataChunks := 0
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "data: ") || line == "data: [DONE]" {
			continue
		}
		dataChunks++
		var chunk openAISSEChunk
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &chunk); err != nil {
			t.Fatalf("unmarshal chunk: %v (%s)", err, line)
		}
		if len(chunk.Choices) > 0 {
			gotReasoning.WriteString(chunk.Choices[0].Delta.ReasoningContent)
			gotContent.WriteString(chunk.Choices[0].Delta.Content)
		}
	}
	if gotReasoning.String() != "step1 step2 step3" {
		t.Fatalf("reasoning mismatch: got %q", gotReasoning.String())
	}
	if gotContent.String() != "abcdefghij" {
		t.Fatalf("content mismatch: got %q", gotContent.String())
	}
	// 13 deltas + 1 finish chunk would be 14 uncoalesced; coalescing must collapse rapid deltas.
	if dataChunks >= 10 {
		t.Fatalf("expected coalesced SSE frames (<10), got %d", dataChunks)
	}
}

func TestLocalStoreGetShareRulesUsageBatch(t *testing.T) {
	st, err := OpenLocalStore(":memory:")
	if err != nil {
		t.Fatalf("OpenLocalStore: %v", err)
	}
	defer st.Close()
	base := time.Date(2026, 12, 28, 12, 0, 0, 0, time.Local)
	st.now = func() time.Time { return base }
	ctx := context.Background()

	_ = st.EnsureGrant(ctx, LocalGrant{ShareID: "as_batch", ConsumerUserID: "u1", ConsumerLabel: "U1", Status: GrantStatusActive})
	// Calling EnsureGrant again with identical fields is a no-op.
	if err := st.EnsureGrant(ctx, LocalGrant{ShareID: "as_batch", ConsumerUserID: "u1", ConsumerLabel: "U1", Status: GrantStatusActive}); err != nil {
		t.Fatalf("EnsureGrant idempotent: %v", err)
	}

	rules := []ModelRule{
		{ID: "r1", ShareID: "as_batch", LocalProviderID: "p1", LocalModel: "m1", ExposedModelID: "m1", Limit5hTokens: 500, Enabled: true},
		{ID: "r2", ShareID: "as_batch", LocalProviderID: "p2", LocalModel: "m2", ExposedModelID: "m2", LimitDailyTokens: 1000, Enabled: true},
	}
	_ = st.ReplaceGrantModels(ctx, "as_batch", rules)
	_ = st.RecordUsage(ctx, UsageRecord{ShareID: "as_batch", ModelRuleID: "r1", ExposedModelID: "m1", RequestID: "q1", TotalTokens: 600, Status: "ok", CreatedAt: base.Add(-1 * time.Hour).UnixMilli()})
	_ = st.RecordUsage(ctx, UsageRecord{ShareID: "as_batch", ModelRuleID: "r2", ExposedModelID: "m2", RequestID: "q2", TotalTokens: 300, Status: "ok", CreatedAt: base.Add(-6 * time.Hour).UnixMilli()})

	snaps, err := st.GetShareRulesUsage(ctx, "as_batch", rules)
	if err != nil {
		t.Fatalf("GetShareRulesUsage: %v", err)
	}
	if len(snaps) != 2 {
		t.Fatalf("expected 2 snaps, got %d", len(snaps))
	}
	if snaps[0].Used5hTokens != 600 || !snaps[0].QuotaExhausted || snaps[0].ExhaustedWindow != "5h" {
		t.Fatalf("unexpected snap[0]: %+v", snaps[0])
	}
	if snaps[1].Used5hTokens != 0 || snaps[1].UsedDailyTokens != 300 || snaps[1].QuotaExhausted {
		t.Fatalf("unexpected snap[1]: %+v", snaps[1])
	}
}

func TestGatewayCancelsUpstreamOnClientDisconnect(t *testing.T) {
	st, err := OpenLocalStore(":memory:")
	if err != nil {
		t.Fatalf("OpenLocalStore: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	_ = st.UpsertGrant(ctx, LocalGrant{ShareID: "as_cancel", ConsumerUserID: "u-a", ConsumerLabel: "A", Status: GrantStatusActive})
	_ = st.ReplaceGrantModels(ctx, "as_cancel", []ModelRule{
		{ID: "r_cancel", ShareID: "as_cancel", LocalProviderID: "p1", LocalModel: "m1", ExposedModelID: "m1", IsDefault: true, Enabled: true},
	})
	gw := NewGateway(st, func(string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "https://p1.test", Protocol: "openai"}, true
	})

	upstreamStarted := make(chan struct{})
	upstreamCancelled := make(chan struct{})
	gw.Invoker = stubInvoker{fn: func(ictx context.Context, _ corelib.MaclawLLMConfig, _ OpenAIChatRequest, _ *StreamCallbacks) (*InvokeResult, error) {
		close(upstreamStarted)
		<-ictx.Done()
		close(upstreamCancelled)
		return nil, ictx.Err()
	}}

	raw, _ := json.Marshal(OpenAIChatRequest{
		Model:    "m1",
		Messages: []any{map[string]any{"role": "user", "content": "slow"}},
		Stream:   true,
	})
	c1, c2 := net.Pipe()
	defer c2.Close()

	done := make(chan error, 1)
	go func() {
		done <- gw.HandleRelayStream(context.Background(), "as_cancel", int64(len(raw)), c2)
	}()

	if _, err := c1.Write(raw); err != nil {
		t.Fatalf("write req: %v", err)
	}
	<-upstreamStarted
	// Simulate client / Hub closing the stream mid-flight.
	_ = c1.Close()

	select {
	case <-upstreamCancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("expected upstream context to cancel promptly on client disconnect")
	}
	<-done
}

func TestGatewayGzipRequestBodyDecoding(t *testing.T) {
	st, err := OpenLocalStore(":memory:")
	if err != nil {
		t.Fatalf("OpenLocalStore: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	_ = st.UpsertGrant(ctx, LocalGrant{ShareID: "as_gz", ConsumerUserID: "u-a", ConsumerLabel: "A", Status: GrantStatusActive})
	_ = st.ReplaceGrantModels(ctx, "as_gz", []ModelRule{
		{ID: "r_gz", ShareID: "as_gz", LocalProviderID: "p1", LocalModel: "m1", ExposedModelID: "m1", IsDefault: true, Enabled: true},
	})
	gw := NewGateway(st, func(string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "https://p1.test", Protocol: "openai"}, true
	})
	gw.Invoker = stubInvoker{fn: func(_ context.Context, _ corelib.MaclawLLMConfig, req OpenAIChatRequest, _ *StreamCallbacks) (*InvokeResult, error) {
		return &InvokeResult{
			Content:     "decoded:" + req.Model,
			TotalTokens: 15,
		}, nil
	}}

	raw, _ := json.Marshal(OpenAIChatRequest{
		Model:    "m1",
		Messages: []any{map[string]any{"role": "user", "content": strings.Repeat("hello world ", 200)}},
		Stream:   false,
	})
	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	_, _ = gzw.Write(raw)
	_ = gzw.Close()
	if gzBuf.Len() >= len(raw)/2 {
		t.Fatalf("expected strong gzip compression: raw=%d gz=%d", len(raw), gzBuf.Len())
	}

	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	errCh := make(chan error, 1)
	go func() {
		errCh <- gw.HandleRelayStreamWithEncoding(context.Background(), "as_gz", int64(gzBuf.Len()), "gzip", c2)
		_ = c2.Close()
	}()
	if _, err := c1.Write(gzBuf.Bytes()); err != nil {
		t.Fatalf("write gz req: %v", err)
	}
	br := bufio.NewReader(c1)
	hdrLine, err := br.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read hdr: %v", err)
	}
	var hdr RelayRespHeader
	if err := json.Unmarshal(hdrLine, &hdr); err != nil || hdr.Status != http.StatusOK {
		t.Fatalf("unexpected hdr=%+v err=%v", hdr, err)
	}
	bodyBytes, _ := io.ReadAll(br)
	if err := <-errCh; err != nil {
		t.Fatalf("HandleRelayStreamWithEncoding err: %v", err)
	}
	if !strings.Contains(string(bodyBytes), "decoded:m1") {
		t.Fatalf("unexpected body: %s", string(bodyBytes))
	}
}

func TestGatewaySSEKeepAlivePreventsProxyTimeout(t *testing.T) {
	st, err := OpenLocalStore(":memory:")
	if err != nil {
		t.Fatalf("OpenLocalStore: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	_ = st.UpsertGrant(ctx, LocalGrant{ShareID: "as_ka", ConsumerUserID: "u-a", ConsumerLabel: "A", Status: GrantStatusActive})
	_ = st.ReplaceGrantModels(ctx, "as_ka", []ModelRule{
		{ID: "r_ka", ShareID: "as_ka", LocalProviderID: "p1", LocalModel: "m1", ExposedModelID: "m1", IsDefault: true, Enabled: true},
	})
	gw := NewGateway(st, func(string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "https://p1.test", Protocol: "openai"}, true
	})
	gw.SSEKeepAliveInterval = 20 * time.Millisecond
	gw.Invoker = stubInvoker{fn: func(_ context.Context, _ corelib.MaclawLLMConfig, _ OpenAIChatRequest, cb *StreamCallbacks) (*InvokeResult, error) {
		time.Sleep(65 * time.Millisecond)
		_ = cb.OnContentDelta("after long thinking")
		return &InvokeResult{Content: "after long thinking", TotalTokens: 20}, nil
	}}

	hdr, body := runRelayCall(t, gw, "as_ka", OpenAIChatRequest{
		Model:    "m1",
		Messages: []any{map[string]any{"role": "user", "content": "think"}},
		Stream:   true,
	})
	if hdr.Status != http.StatusOK {
		t.Fatalf("unexpected hdr: %+v", hdr)
	}
	if !strings.Contains(body, ": keep-alive\n\n") || !strings.Contains(body, "after long thinking") || !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("expected keep-alive comment and final content, got: %s", body)
	}
}

func TestGatewayFailoverAfterKeepAliveBeforeFirstToken(t *testing.T) {
	st, err := OpenLocalStore(":memory:")
	if err != nil {
		t.Fatalf("OpenLocalStore: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	_ = st.UpsertGrant(ctx, LocalGrant{ShareID: "as_kafail", ConsumerUserID: "u-a", ConsumerLabel: "A", Status: GrantStatusActive})
	_ = st.ReplaceGrantModels(ctx, "as_kafail", []ModelRule{
		{ID: "r1", ShareID: "as_kafail", LocalProviderID: "p1", LocalModel: "slow-fail", ExposedModelID: "slow-fail", IsDefault: true, Enabled: true},
		{ID: "r2", ShareID: "as_kafail", LocalProviderID: "p2", LocalModel: "fallback-ok", ExposedModelID: "fallback-ok", Enabled: true},
	})
	gw := NewGateway(st, func(id string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "https://" + id + ".test", Protocol: "openai"}, true
	})
	gw.SSEKeepAliveInterval = 20 * time.Millisecond
	gw.Invoker = stubInvoker{fn: func(_ context.Context, cfg corelib.MaclawLLMConfig, _ OpenAIChatRequest, cb *StreamCallbacks) (*InvokeResult, error) {
		if cfg.Model == "slow-fail" {
			time.Sleep(55 * time.Millisecond)
			return nil, errors.New("upstream 503 after keep-alive")
		}
		_ = cb.OnContentDelta("from fallback")
		return &InvokeResult{Content: "from fallback", TotalTokens: 12}, nil
	}}

	hdr, body := runRelayCall(t, gw, "as_kafail", OpenAIChatRequest{
		Model:    "slow-fail",
		Messages: []any{map[string]any{"role": "user", "content": "hi"}},
		Stream:   true,
	})
	if hdr.Status != http.StatusOK {
		t.Fatalf("expected 200 SSE header, got %+v", hdr)
	}
	if !strings.Contains(body, ": keep-alive\n\n") || !strings.Contains(body, "from fallback") || !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("expected seamless failover after keep-alive, got body: %s", body)
	}
}

type writeRecordingConn struct {
	net.Conn
	writes [][]byte
}

func (c *writeRecordingConn) Write(p []byte) (int, error) {
	cp := make([]byte, len(p))
	copy(cp, p)
	c.writes = append(c.writes, cp)
	return c.Conn.Write(p)
}

func TestGatewaySingleWriteFramingAndLocalStoreCache(t *testing.T) {
	st, err := OpenLocalStore(":memory:")
	if err != nil {
		t.Fatalf("OpenLocalStore: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	// Verify LocalStore cache hits return defensive copies and invalidate on mutations.
	if err := st.UpsertGrant(ctx, LocalGrant{
		ShareID:        "as_frame",
		ConsumerUserID: "u-a",
		ConsumerLabel:  "Alice",
		Status:         GrantStatusActive,
	}); err != nil {
		t.Fatalf("UpsertGrant: %v", err)
	}
	g1, err := st.GetGrant(ctx, "as_frame")
	if err != nil || g1 == nil || g1.Status != GrantStatusActive {
		t.Fatalf("GetGrant 1: %+v err=%v", g1, err)
	}
	g1.Status = "mutated-by-caller"
	g2, _ := st.GetGrant(ctx, "as_frame")
	if g2 == nil || g2.Status != GrantStatusActive {
		t.Fatalf("caller mutation leaked into cache: %+v", g2)
	}

	if err := st.ReplaceGrantModels(ctx, "as_frame", []ModelRule{
		{ID: "r_f1", ShareID: "as_frame", LocalProviderID: "p1", LocalModel: "m1", ExposedModelID: "m1", IsDefault: true, Enabled: true},
	}); err != nil {
		t.Fatalf("ReplaceGrantModels: %v", err)
	}
	rules1, _ := st.ListGrantModels(ctx, "as_frame")
	if len(rules1) != 1 {
		t.Fatalf("expected 1 rule, got %d", len(rules1))
	}
	rules1[0].ExposedModelID = "mutated"
	rules2, _ := st.ListGrantModels(ctx, "as_frame")
	if rules2[0].ExposedModelID != "m1" {
		t.Fatalf("caller slice mutation leaked into rules cache: %+v", rules2)
	}

	gw := NewGateway(st, func(string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "https://p1.test", Protocol: "openai"}, true
	})
	gw.Invoker = stubInvoker{fn: func(_ context.Context, _ corelib.MaclawLLMConfig, req OpenAIChatRequest, cb *StreamCallbacks) (*InvokeResult, error) {
		if req.Stream && cb != nil {
			_ = cb.OnContentDelta("first")
			_ = cb.OnContentDelta(" second")
		}
		return &InvokeResult{
			Content:      "first second",
			FinishReason: "stop",
			TotalTokens:  10,
		}, nil
	}}

	// 1. Streaming: first write merges RelayRespHeader + first SSE chunk; last write merges trailing delta + finish + [DONE].
	rawStream, _ := json.Marshal(OpenAIChatRequest{
		Model:    "m1",
		Messages: []any{map[string]any{"role": "user", "content": "hi"}},
		Stream:   true,
	})
	c1, c2 := net.Pipe()
	rec := &writeRecordingConn{Conn: c2}
	errCh := make(chan error, 1)
	go func() {
		errCh <- gw.HandleRelayStream(ctx, "as_frame", int64(len(rawStream)), rec)
		_ = c2.Close()
	}()
	_, _ = c1.Write(rawStream)
	_, _ = io.ReadAll(c1)
	_ = c1.Close()
	if err := <-errCh; err != nil {
		t.Fatalf("stream HandleRelayStream err: %v", err)
	}
	if len(rec.writes) != 2 {
		t.Fatalf("expected 2 coalesced stream writes (header+first, trailing+finish+DONE), got %d", len(rec.writes))
	}
	firstWrite := string(rec.writes[0])
	if !strings.Contains(firstWrite, `"text/event-stream`) || !strings.Contains(firstWrite, `"first"`) {
		t.Fatalf("first write should coalesce header + first token, got: %q", firstWrite)
	}
	lastWrite := string(rec.writes[len(rec.writes)-1])
	if !strings.Contains(lastWrite, `" second"`) || !strings.Contains(lastWrite, `"stop"`) || !strings.Contains(lastWrite, "data: [DONE]") {
		t.Fatalf("last write should coalesce trailing delta + finish + DONE, got: %q", lastWrite)
	}

	// 2. Non-streaming: header + JSON body delivered in 1 single write.
	rawNonStream, _ := json.Marshal(OpenAIChatRequest{
		Model:    "m1",
		Messages: []any{map[string]any{"role": "user", "content": "hi"}},
		Stream:   false,
	})
	c3, c4 := net.Pipe()
	rec2 := &writeRecordingConn{Conn: c4}
	go func() {
		errCh <- gw.HandleRelayStream(ctx, "as_frame", int64(len(rawNonStream)), rec2)
		_ = c4.Close()
	}()
	_, _ = c3.Write(rawNonStream)
	_, _ = io.ReadAll(c3)
	_ = c3.Close()
	if err := <-errCh; err != nil {
		t.Fatalf("non-stream HandleRelayStream err: %v", err)
	}
	if len(rec2.writes) != 1 {
		t.Fatalf("expected 1 single write for non-stream header+body, got %d", len(rec2.writes))
	}

	// 3. DeleteGrant invalidates both grant and rules caches.
	if err := st.DeleteGrant(ctx, "as_frame"); err != nil {
		t.Fatalf("DeleteGrant: %v", err)
	}
	if gAfter, _ := st.GetGrant(ctx, "as_frame"); gAfter != nil {
		t.Fatalf("expected nil grant after DeleteGrant, got %+v", gAfter)
	}
	if rAfter, _ := st.ListGrantModels(ctx, "as_frame"); len(rAfter) != 0 {
		t.Fatalf("expected 0 rules after DeleteGrant, got %+v", rAfter)
	}

	// 4. Revoked grant short-circuits before gzip decompression (garbage gzip still yields 401 revoked, not 400 invalid_gzip).
	badGzip := []byte("not-a-valid-gzip-stream")
	c5, c6 := net.Pipe()
	rec3 := &writeRecordingConn{Conn: c6}
	go func() {
		errCh <- gw.HandleRelayStreamWithEncoding(ctx, "as_frame", int64(len(badGzip)), "gzip", rec3)
		_ = c6.Close()
	}()
	_, _ = c5.Write(badGzip)
	respBytes, _ := io.ReadAll(c5)
	_ = c5.Close()
	if err := <-errCh; err != nil {
		t.Fatalf("revoked HandleRelayStreamWithEncoding err: %v", err)
	}
	if len(rec3.writes) != 1 {
		t.Fatalf("expected 1 single write for relay error header+body, got %d", len(rec3.writes))
	}
	if !strings.Contains(string(respBytes), `"agent_share_revoked"`) {
		t.Fatalf("expected agent_share_revoked before gzip decode, got: %s", string(respBytes))
	}
}
