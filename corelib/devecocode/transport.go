package devecocode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"

	"github.com/RapidAI/CodeClaw/corelib"
)

// IsAPIBase reports whether raw points at the DevEco Code chat host.
func IsAPIBase(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return false
	}
	if !strings.EqualFold(parsed.Hostname(), "cn.devecostudio.huawei.com") {
		return false
	}
	return strings.Contains(strings.ToLower(parsed.Path), "/sse/codegenie/maas/")
}

// Matches reports whether a provider row or request URL belongs to DevEco Code.
func Matches(providerName, rawURL string) bool {
	return IsProviderName(providerName) || IsAPIBase(rawURL)
}

var chatIDCounter atomic.Uint64

// ApplyHeaders stamps the headers the DevEco chat endpoint requires. The
// Authorization bearer is set by the shared LLM request path.
func ApplyHeaders(h http.Header, cfg corelib.MaclawLLMConfig) {
	if h == nil || !Matches(cfg.ProviderName, cfg.URL) {
		return
	}
	applyDevEcoHeaders(h)
}

func applyDevEcoHeaders(h http.Header) {
	if h == nil {
		return
	}
	h.Set("lang", "en")
	if strings.TrimSpace(h.Get("Chat-Id")) == "" {
		if id, err := randomHex(16); err == nil && id != "" {
			h.Set("Chat-Id", id)
		} else {
			h.Set("Chat-Id", fmt.Sprintf("%032x", chatIDCounter.Add(1)))
		}
	}
}

// ApplyRequestHeaders stamps headers on a directly built HTTP request.
func ApplyRequestHeaders(req *http.Request) {
	if req == nil {
		return
	}
	applyDevEcoHeaders(req.Header)
}

// NonStreamEndpoint moves a non-streaming chat completion onto the
// /no-stream/chat/completions route DevEco requires. Streaming requests and
// unrelated URLs are returned unchanged.
func NonStreamEndpoint(endpoint string) string {
	trimmed := strings.TrimSpace(endpoint)
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" || !isDevEcoChatURL(u) {
		return endpoint
	}
	rewritten, changed := rewriteNonStreamPath(u.Path)
	if !changed {
		return endpoint
	}
	u.Path = rewritten
	u.RawPath = ""
	return u.String()
}

func rewriteNonStreamPath(path string) (string, bool) {
	if strings.HasSuffix(path, "/no-stream/chat/completions") {
		return path, false
	}
	if strings.HasSuffix(path, "/chat/completions") {
		return strings.TrimSuffix(path, "/chat/completions") + "/no-stream/chat/completions", true
	}
	return path, false
}

func isDevEcoChatURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	lower := strings.ToLower(u.Path)
	return strings.Contains(lower, "/sse/codegenie/maas/") && strings.HasSuffix(lower, "/chat/completions")
}

// Transport stamps DevEco headers and routes non-streaming bodies to the
// no-stream path. Streaming bodies keep the normal chat route.
type Transport struct {
	Base http.RoundTripper
}

// WrapClient wraps client so DevEco chat calls are adapted.
func WrapClient(client *http.Client) *http.Client {
	if client == nil {
		client = &http.Client{Transport: http.DefaultTransport}
	}
	if _, ok := client.Transport.(*Transport); ok {
		return client
	}
	clone := *client
	base := clone.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	if _, ok := base.(*Transport); ok {
		clone.Transport = base
		return &clone
	}
	clone.Transport = &Transport{Base: base}
	return &clone
}

// WrapClientForConfig is the LLM engine entrypoint; other providers pass through.
func WrapClientForConfig(client *http.Client, cfg corelib.MaclawLLMConfig) *http.Client {
	if !Matches(cfg.ProviderName, cfg.URL) {
		return client
	}
	return WrapClient(client)
}

func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	if req == nil || req.URL == nil || !isDevEcoChatURL(req.URL) || req.Method != http.MethodPost {
		return base.RoundTrip(req)
	}
	applyDevEcoHeaders(req.Header)
	if req.Body == nil || req.Body == http.NoBody {
		return base.RoundTrip(req)
	}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		_ = req.Body.Close()
		return nil, err
	}
	_ = req.Body.Close()
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}
	req.ContentLength = int64(len(body))
	var payload struct {
		Stream *bool `json:"stream"`
	}
	streamRequested := json.Unmarshal(body, &payload) == nil && payload.Stream != nil && *payload.Stream
	if !streamRequested {
		if rewritten, changed := rewriteNonStreamPath(req.URL.Path); changed {
			clone := req.Clone(req.Context())
			u := *req.URL
			u.Path = rewritten
			u.RawPath = ""
			clone.URL = &u
			clone.Body = io.NopCloser(bytes.NewReader(body))
			clone.ContentLength = int64(len(body))
			req = clone
		}
	}
	return base.RoundTrip(req)
}
