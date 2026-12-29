package llmservice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llmpool"
)

func newTransportOptProxyConfig(t *testing.T, upstreamURL string) *ProxyConfig {
	t.Helper()
	svc := NewService(&mockSystemSettings{})
	if err := svc.SaveRegistry(context.Background(), &Registry{
		Providers: []llmpool.ProviderConfig{{
			ID:       "p1",
			Name:     "provider-1",
			APIURL:   upstreamURL,
			Protocol: "openai",
			Models:   []string{"upstream-model-1"},
		}},
		ServiceGroups: []llmpool.ServiceGroup{{
			ID:           "g1",
			Name:         "G1",
			AccessPolicy: AccessPolicyGrantRequired,
			Models: []llmpool.ModelConfig{{
				Name: "auto",
				ProviderConfigs: []llmpool.ModelProviderConfig{{
					ProviderID:       "p1",
					CreditMultiplier: 1,
				}},
			}},
		}},
	}); err != nil {
		t.Fatalf("SaveRegistry: %v", err)
	}
	now := time.Now()
	authRepo := &mockAuthRepo{auths: []*TenantAuthorization{{
		ID:             "auth-opt",
		HubID:          "hub1",
		TenantID:       "t1",
		ServiceGroupID: "g1",
		CreditsTotal:   1000,
		StartsAt:       now.Add(-time.Hour),
		ExpiresAt:      now.Add(time.Hour),
		Status:         "active",
	}}}
	return &ProxyConfig{
		Service:     svc,
		AuthChecker: NewAuthorizationChecker(authRepo),
		HTTPClient:  http.DefaultClient,
		Quotes:      NewProxyQuoteStore(),
		Attempts:    NewProxyBillingAttemptStore(),
	}
}

func TestProxyQuoteAndCompletionsGzipAndZeroBodyReuse(t *testing.T) {
	var upstreamModelSeen string
	var upstreamPromptSeen string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if m, ok := body["model"].(string); ok {
			upstreamModelSeen = m
		}
		if msgs, ok := body["messages"].([]any); ok && len(msgs) > 0 {
			if m0, ok := msgs[0].(map[string]any); ok {
				if c, ok := m0["content"].(string); ok {
					upstreamPromptSeen = c
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","model":"upstream-model-1","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	}))
	defer upstream.Close()

	cfg := newTransportOptProxyConfig(t, upstream.URL)
	quoteSrv := httptest.NewServer(ProxyQuoteHandler(cfg))
	defer quoteSrv.Close()
	proxySrv := httptest.NewServer(ProxyHandler(cfg))
	defer proxySrv.Close()

	promptText := strings.Repeat("transport optimization payload ", 60)
	rawBody := []byte(`{"model":"auto","stream":false,"messages":[{"role":"user","content":"` + promptText + `"}]}`)
	gzBody, ok := llmpool.CompressRequestBodyGzip(rawBody)
	if !ok {
		t.Fatal("expected test payload to compress")
	}
	digestBytes := sha256.Sum256(rawBody)
	digest := hex.EncodeToString(digestBytes[:])

	// 1. Send gzip-compressed quote request.
	qReq, err := http.NewRequest(http.MethodPost, quoteSrv.URL, bytes.NewReader(gzBody))
	if err != nil {
		t.Fatal(err)
	}
	qReq.Header.Set("Content-Type", "application/json")
	qReq.Header.Set("Content-Encoding", "gzip")
	qReq.Header.Set("X-Hub-ID", "hub1")
	qReq.Header.Set("X-Tenant-ID", "t1")
	qReq.Header.Set("X-MaClaw-Request-ID", "req-opt-1")
	qReq.Header.Set("X-MaClaw-Service-Group-ID", "g1")

	qResp, err := quoteSrv.Client().Do(qReq)
	if err != nil {
		t.Fatal(err)
	}
	qRaw, _ := io.ReadAll(qResp.Body)
	_ = qResp.Body.Close()
	if qResp.StatusCode != http.StatusOK {
		t.Fatalf("quote status=%d body=%s", qResp.StatusCode, qRaw)
	}
	if !llmpool.HeaderSupportsGzipRequestEncoding(qResp.Header) {
		t.Fatalf("quote response missing %s: gzip", llmpool.RequestEncodingHeader)
	}
	if qResp.Header.Get(llmpool.QuoteBodyReuseHeader) != "1" {
		t.Fatalf("quote response missing %s: 1", llmpool.QuoteBodyReuseHeader)
	}
	var quotePayload struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(qRaw, &quotePayload); err != nil || quotePayload.Token == "" {
		t.Fatalf("decode quote token failed: %v body=%s", err, qRaw)
	}

	// 2. Wrong digest with zero-body reuse must be rejected with 409 without consuming the quote.
	badReq, err := http.NewRequest(http.MethodPost, proxySrv.URL+"/api/llm/v1/chat/completions", nil)
	if err != nil {
		t.Fatal(err)
	}
	badReq.Header.Set("X-Hub-ID", "hub1")
	badReq.Header.Set("X-Tenant-ID", "t1")
	badReq.Header.Set("X-MaClaw-Request-ID", "req-opt-1")
	badReq.Header.Set("X-MaClaw-Service-Group-ID", "g1")
	badReq.Header.Set(llmpool.PricingQuoteHeader, quotePayload.Token)
	badReq.Header.Set(llmpool.QuoteBodyReuseHeader, "1")
	badReq.Header.Set(llmpool.RequestDigestHeader, strings.Repeat("0", 64))
	badResp, err := proxySrv.Client().Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusConflict {
		t.Fatalf("bad digest status=%d, want 409", badResp.StatusCode)
	}

	// 3. Correct digest with 0-byte body reuses the cached body and succeeds.
	cReq, err := http.NewRequest(http.MethodPost, proxySrv.URL+"/api/llm/v1/chat/completions", nil)
	if err != nil {
		t.Fatal(err)
	}
	cReq.Header.Set("X-Hub-ID", "hub1")
	cReq.Header.Set("X-Tenant-ID", "t1")
	cReq.Header.Set("X-MaClaw-Request-ID", "req-opt-1")
	cReq.Header.Set("X-MaClaw-Service-Group-ID", "g1")
	cReq.Header.Set(llmpool.PricingQuoteHeader, quotePayload.Token)
	cReq.Header.Set(llmpool.QuoteBodyReuseHeader, "1")
	cReq.Header.Set(llmpool.RequestDigestHeader, digest)

	cResp, err := proxySrv.Client().Do(cReq)
	if err != nil {
		t.Fatal(err)
	}
	cRaw, _ := io.ReadAll(cResp.Body)
	_ = cResp.Body.Close()
	if cResp.StatusCode != http.StatusOK {
		t.Fatalf("completions status=%d body=%s", cResp.StatusCode, cRaw)
	}
	if !llmpool.HeaderSupportsGzipRequestEncoding(cResp.Header) {
		t.Fatalf("completions response missing %s: gzip", llmpool.RequestEncodingHeader)
	}
	if upstreamModelSeen != "upstream-model-1" {
		t.Fatalf("upstream model = %q, want upstream-model-1", upstreamModelSeen)
	}
	if upstreamPromptSeen != promptText {
		t.Fatalf("upstream prompt mismatch: got len=%d want len=%d", len(upstreamPromptSeen), len(promptText))
	}
	// Cached bytes must be released after claim.
	if cfg.Quotes.cachedBodyBytes != 0 {
		t.Fatalf("cachedBodyBytes = %d after claim, want 0", cfg.Quotes.cachedBodyBytes)
	}
}

func TestProxyQuoteBodyEvictedReturns412WithoutConsumingQuote(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-2","object":"chat.completion","model":"upstream-model-1","choices":[{"index":0,"message":{"role":"assistant","content":"recovered"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}`))
	}))
	defer upstream.Close()

	cfg := newTransportOptProxyConfig(t, upstream.URL)
	// Set a tiny cache cap so cachedRawBody is not retained.
	cfg.Quotes.maxCachedBodyBytes = 16

	quoteSrv := httptest.NewServer(ProxyQuoteHandler(cfg))
	defer quoteSrv.Close()
	proxySrv := httptest.NewServer(ProxyHandler(cfg))
	defer proxySrv.Close()

	rawBody := []byte(`{"model":"auto","stream":false,"messages":[{"role":"user","content":"body larger than 16 bytes cap"}]}`)
	digestBytes := sha256.Sum256(rawBody)
	digest := hex.EncodeToString(digestBytes[:])

	qReq, err := http.NewRequest(http.MethodPost, quoteSrv.URL, bytes.NewReader(rawBody))
	if err != nil {
		t.Fatal(err)
	}
	qReq.Header.Set("X-Hub-ID", "hub1")
	qReq.Header.Set("X-Tenant-ID", "t1")
	qReq.Header.Set("X-MaClaw-Request-ID", "req-evict-1")
	qReq.Header.Set("X-MaClaw-Service-Group-ID", "g1")
	qResp, err := quoteSrv.Client().Do(qReq)
	if err != nil {
		t.Fatal(err)
	}
	qRaw, _ := io.ReadAll(qResp.Body)
	_ = qResp.Body.Close()
	if qResp.StatusCode != http.StatusOK {
		t.Fatalf("quote status=%d body=%s", qResp.StatusCode, qRaw)
	}
	if qResp.Header.Get(llmpool.QuoteBodyReuseHeader) != "" {
		t.Fatalf("expected no %s header when body exceeded cache cap", llmpool.QuoteBodyReuseHeader)
	}
	var quotePayload struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(qRaw, &quotePayload); err != nil {
		t.Fatal(err)
	}

	// Even if a client attempts zero-body reuse, HubCenter returns 412 + X-MaClaw-Quote-Body-Required: 1
	// and leaves the quote unconsumed so resending with the full body succeeds.
	reuseReq, err := http.NewRequest(http.MethodPost, proxySrv.URL+"/api/llm/v1/chat/completions", nil)
	if err != nil {
		t.Fatal(err)
	}
	reuseReq.Header.Set("X-Hub-ID", "hub1")
	reuseReq.Header.Set("X-Tenant-ID", "t1")
	reuseReq.Header.Set("X-MaClaw-Request-ID", "req-evict-1")
	reuseReq.Header.Set("X-MaClaw-Service-Group-ID", "g1")
	reuseReq.Header.Set(llmpool.PricingQuoteHeader, quotePayload.Token)
	reuseReq.Header.Set(llmpool.QuoteBodyReuseHeader, "1")
	reuseReq.Header.Set(llmpool.RequestDigestHeader, digest)

	reuseResp, err := proxySrv.Client().Do(reuseReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = reuseResp.Body.Close()
	if reuseResp.StatusCode != http.StatusPreconditionFailed || reuseResp.Header.Get(llmpool.QuoteBodyRequiredHeader) != "1" {
		t.Fatalf("status=%d header=%q, want 412 + X-MaClaw-Quote-Body-Required=1", reuseResp.StatusCode, reuseResp.Header.Get(llmpool.QuoteBodyRequiredHeader))
	}

	// Resend same quote with full body -> succeeds.
	fullReq, err := http.NewRequest(http.MethodPost, proxySrv.URL+"/api/llm/v1/chat/completions", bytes.NewReader(rawBody))
	if err != nil {
		t.Fatal(err)
	}
	fullReq.Header.Set("X-Hub-ID", "hub1")
	fullReq.Header.Set("X-Tenant-ID", "t1")
	fullReq.Header.Set("X-MaClaw-Request-ID", "req-evict-1")
	fullReq.Header.Set("X-MaClaw-Service-Group-ID", "g1")
	fullReq.Header.Set(llmpool.PricingQuoteHeader, quotePayload.Token)

	fullResp, err := proxySrv.Client().Do(fullReq)
	if err != nil {
		t.Fatal(err)
	}
	fullRaw, _ := io.ReadAll(fullResp.Body)
	_ = fullResp.Body.Close()
	if fullResp.StatusCode != http.StatusOK || !strings.Contains(string(fullRaw), "recovered") {
		t.Fatalf("full retry status=%d body=%s", fullResp.StatusCode, fullRaw)
	}
}
