package llm

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llmpool"
)

const agentShareMinGzipBodyBytes = 1024

// requestGzipOrigins caches Hub origins that explicitly advertised
// X-MaClaw-Request-Encoding: gzip on a previous response. Keeping compression
// opt-in by advertised capability guarantees zero regressions against older
// Hubs, third-party OpenAI endpoints, and mock test servers.
var requestGzipOrigins sync.Map // map[string]struct{}

func agentShareEndpointPath(endpoint string) bool {
	return strings.Contains(endpoint, "/api/v1/agent-share/")
}

func hubLLMEndpointPath(endpoint string) bool {
	return strings.Contains(endpoint, "/api/llm/v1/")
}

// ObserveRequestGzipCapability records that rawURL's origin accepts
// Content-Encoding: gzip request bodies when resp advertises it.
func ObserveRequestGzipCapability(rawURL string, resp *http.Response) {
	if resp == nil || !llmpool.HeaderSupportsGzipRequestEncoding(resp.Header) {
		return
	}
	if origin := llmpool.TransportOriginKey(rawURL); origin != "" {
		requestGzipOrigins.Store(origin, struct{}{})
	}
	if resp.Request != nil && resp.Request.URL != nil {
		if finalOrigin := llmpool.TransportOriginKey(resp.Request.URL.String()); finalOrigin != "" {
			requestGzipOrigins.Store(finalOrigin, struct{}{})
		}
	}
}

// InvalidateRequestGzipCapability removes rawURL's origin from the gzip
// capability cache so subsequent requests send uncompressed JSON.
func InvalidateRequestGzipCapability(rawURL string) {
	if origin := llmpool.TransportOriginKey(rawURL); origin != "" {
		requestGzipOrigins.Delete(origin)
	}
}

// ResetRequestGzipCapabilities clears all learned origin capabilities.
func ResetRequestGzipCapabilities() {
	requestGzipOrigins.Range(func(k, _ any) bool {
		requestGzipOrigins.Delete(k)
		return true
	})
}

// ShouldCompressRequestBody reports whether endpoint should send gzipped JSON
// request bodies when the payload is >= 1 KiB.
func ShouldCompressRequestBody(endpoint string) bool {
	if agentShareEndpointPath(endpoint) {
		return true
	}
	if !hubLLMEndpointPath(endpoint) {
		return false
	}
	origin := llmpool.TransportOriginKey(endpoint)
	if origin == "" {
		return false
	}
	_, ok := requestGzipOrigins.Load(origin)
	return ok
}

// MaybeCompressRequestBody compresses body with gzip.BestSpeed when endpoint
// supports gzip request bodies and compression reduces the wire size.
func MaybeCompressRequestBody(endpoint string, body []byte) ([]byte, bool) {
	if !ShouldCompressRequestBody(endpoint) {
		return body, false
	}
	return llmpool.CompressRequestBodyGzip(body)
}

func isGzipFallbackStatus(statusCode int) bool {
	return statusCode == http.StatusBadRequest || statusCode == http.StatusUnsupportedMediaType
}

// agentShareGzipTransport compresses uncompressed JSON request bodies for
// Agent Share (/api/v1/agent-share/) and capability-gated Hub LLM endpoints
// (/api/llm/v1/*) with gzip on their way to the network.
//
// It sits UNDER the tool-surface receipt gate (corelib.ToolSurfaceWireGate):
// the gate verifies the canonical JSON body and releases the bytes it verified;
// this transport then compresses exactly those bytes and keeps wire.GetBody nil
// so transparent retries cannot bypass the gate.
type agentShareGzipTransport struct {
	next http.RoundTripper
}

func (t *agentShareGzipTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	next := t.next
	if next == nil {
		next = http.DefaultTransport
	}
	if req == nil || req.URL == nil {
		return next.RoundTrip(req)
	}
	endpoint := req.URL.String()
	isAgentShare := agentShareEndpointPath(req.URL.Path)
	isHubLLM := hubLLMEndpointPath(req.URL.Path)
	if req.Body == nil || req.Method != http.MethodPost || (!isAgentShare && !isHubLLM) ||
		strings.TrimSpace(req.Header.Get("Content-Encoding")) != "" {
		resp, err := next.RoundTrip(req)
		if err == nil && resp != nil {
			ObserveRequestGzipCapability(endpoint, resp)
		}
		return resp, err
	}
	if !ShouldCompressRequestBody(endpoint) {
		resp, err := next.RoundTrip(req)
		if err == nil && resp != nil {
			ObserveRequestGzipCapability(endpoint, resp)
		}
		return resp, err
	}
	body, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	compressed, ok := llmpool.CompressRequestBodyGzip(body)
	if !ok {
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
		resp, rtErr := next.RoundTrip(req)
		if rtErr == nil && resp != nil {
			ObserveRequestGzipCapability(endpoint, resp)
		}
		return resp, rtErr
	}
	wire := req.Clone(req.Context())
	wire.Body = io.NopCloser(bytes.NewReader(compressed))
	wire.ContentLength = int64(len(compressed))
	// Keep the body non-rewindable: a transparent transport retry must return
	// to the request owner for a fresh tool surface and receipt.
	wire.GetBody = nil
	wire.Header.Set("Content-Encoding", "gzip")
	resp, err := next.RoundTrip(wire)
	if err != nil {
		return nil, err
	}
	ObserveRequestGzipCapability(endpoint, resp)
	// If a Hub rejected gzip without advertising support (e.g. rollback to an
	// older Hub), evict its capability and resend the exact gate-verified bytes
	// uncompressed once.
	if !isAgentShare &&
		resp != nil &&
		isGzipFallbackStatus(resp.StatusCode) &&
		!llmpool.HeaderSupportsGzipRequestEncoding(resp.Header) {
		if resp.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}
		InvalidateRequestGzipCapability(endpoint)
		retryReq := req.Clone(req.Context())
		retryReq.Header = req.Header.Clone()
		retryReq.Header.Del("Content-Encoding")
		retryReq.Body = io.NopCloser(bytes.NewReader(body))
		retryReq.ContentLength = int64(len(body))
		retryReq.GetBody = nil
		resp, err = next.RoundTrip(retryReq)
		if err != nil {
			return nil, err
		}
		ObserveRequestGzipCapability(endpoint, resp)
	}
	return resp, nil
}

func wrapGzipWireTransport(client *http.Client) *http.Client {
	if client == nil {
		client = SharedHTTPClient
	}
	if gate, ok := client.Transport.(corelib.ToolSurfaceWireGate); ok {
		if _, nested := gate.ToolSurfaceNext().(*agentShareGzipTransport); !nested {
			prev := gate.ToolSurfaceNext()
			if prev == nil {
				prev = http.DefaultTransport
			}
			gate.SetToolSurfaceNext(&agentShareGzipTransport{next: prev})
		}
		return client
	}
	clone := *client
	base := clone.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	if _, wrapped := base.(*agentShareGzipTransport); wrapped {
		clone.Transport = base
		return &clone
	}
	clone.Transport = &agentShareGzipTransport{next: base}
	return &clone
}

// wrapAgentShareGzipTransport returns a client whose Agent Share POST bodies
// are gzip-compressed at the wire layer beneath any ToolSurfaceWireGate.
func wrapAgentShareGzipTransport(client *http.Client, endpoint string) *http.Client {
	if !agentShareEndpointPath(endpoint) {
		return client
	}
	return wrapGzipWireTransport(client)
}

// WrapRequestGzipTransport returns a client whose Agent Share and
// capability-gated Hub LLM (/api/llm/v1/*) POST bodies are gzip-compressed at
// the wire layer beneath any ToolSurfaceWireGate.
func WrapRequestGzipTransport(client *http.Client, endpoint string) *http.Client {
	if !agentShareEndpointPath(endpoint) && !hubLLMEndpointPath(endpoint) {
		return client
	}
	return wrapGzipWireTransport(client)
}

// DoWithGzipFallback executes req with wire-layer gzip compression installed
// beneath any ToolSurfaceWireGate, records advertised gzip capability from the
// response, and also supports uncompressed 400/415 fallback if the caller
// already pre-compressed req with Content-Encoding: gzip.
func DoWithGzipFallback(client *http.Client, req *http.Request, rawBody []byte) (*http.Response, error) {
	if client == nil {
		client = SharedHTTPClient
	}
	endpoint := ""
	if req != nil && req.URL != nil {
		endpoint = req.URL.String()
	}
	client = WrapRequestGzipTransport(client, endpoint)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	ObserveRequestGzipCapability(endpoint, resp)
	if len(rawBody) > 0 &&
		req != nil &&
		strings.EqualFold(req.Header.Get("Content-Encoding"), "gzip") &&
		!agentShareEndpointPath(endpoint) &&
		isGzipFallbackStatus(resp.StatusCode) &&
		!llmpool.HeaderSupportsGzipRequestEncoding(resp.Header) {
		if resp.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}
		InvalidateRequestGzipCapability(endpoint)
		retryReq := req.Clone(req.Context())
		retryReq.Header = req.Header.Clone()
		retryReq.Header.Del("Content-Encoding")
		retryReq.Body = io.NopCloser(bytes.NewReader(rawBody))
		retryReq.ContentLength = int64(len(rawBody))
		retryReq.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(rawBody)), nil
		}
		resp, err = client.Do(retryReq)
		if err != nil {
			return nil, err
		}
		ObserveRequestGzipCapability(endpoint, resp)
	}
	return resp, nil
}
