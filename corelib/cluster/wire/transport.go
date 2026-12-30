package wire

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ErrCircuitOpen is returned immediately when a peer's circuit breaker is open.
var ErrCircuitOpen = errors.New("peer circuit breaker is open")

// CircuitState represents the Per-Peer Circuit Breaker state.
type CircuitState int

const (
	CircuitClosed   CircuitState = 0
	CircuitOpen     CircuitState = 1
	CircuitHalfOpen CircuitState = 2
)

func (s CircuitState) String() string {
	switch s {
	case CircuitOpen:
		return "open"
	case CircuitHalfOpen:
		return "half_open"
	default:
		return "closed"
	}
}

// CircuitBreakerConfig tunes per-peer failure isolation.
type CircuitBreakerConfig struct {
	FailureThreshold int
	OpenDuration     time.Duration
}

// DefaultCircuitBreakerConfig trips after 3 consecutive failures for 10 seconds.
var DefaultCircuitBreakerConfig = CircuitBreakerConfig{
	FailureThreshold: 3,
	OpenDuration:     10 * time.Second,
}

// CircuitBreaker isolates flaky/half-dead peers so they cannot saturate
// PeerRelay or Push goroutines on healthy nodes.
type CircuitBreaker struct {
	mu               sync.Mutex
	clock            Clock
	failureThreshold int
	openDurationMs   int64
	state            CircuitState
	failures         int
	openedAtMonoMs   int64
	halfOpenInFlight bool
}

// NewCircuitBreaker constructs a Per-Peer CircuitBreaker.
func NewCircuitBreaker(clk Clock, cfg CircuitBreakerConfig) *CircuitBreaker {
	if clk == nil {
		clk = NewRealClock()
	}
	if cfg.FailureThreshold <= 0 {
		cfg.FailureThreshold = DefaultCircuitBreakerConfig.FailureThreshold
	}
	if cfg.OpenDuration <= 0 {
		cfg.OpenDuration = DefaultCircuitBreakerConfig.OpenDuration
	}
	openMs := cfg.OpenDuration.Milliseconds()
	if openMs <= 0 {
		openMs = 1
	}
	return &CircuitBreaker{
		clock:            clk,
		failureThreshold: cfg.FailureThreshold,
		openDurationMs:   openMs,
		state:            CircuitClosed,
	}
}

// Allow reports whether a request may proceed to this peer right now.
func (cb *CircuitBreaker) Allow() bool {
	allowed, _ := cb.allowWithProbe()
	return allowed
}

func (cb *CircuitBreaker) allowWithProbe() (allowed bool, isProbe bool) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	switch cb.state {
	case CircuitClosed:
		return true, false
	case CircuitOpen:
		if cb.clock.MonoMilli()-cb.openedAtMonoMs >= cb.openDurationMs {
			cb.state = CircuitHalfOpen
			cb.halfOpenInFlight = true
			return true, true
		}
		return false, false
	case CircuitHalfOpen:
		if cb.halfOpenInFlight {
			return false, false
		}
		cb.halfOpenInFlight = true
		return true, true
	default:
		return true, false
	}
}

// RecordSuccess resets the circuit to Closed.
func (cb *CircuitBreaker) RecordSuccess() {
	cb.mu.Lock()
	cb.state = CircuitClosed
	cb.failures = 0
	cb.halfOpenInFlight = false
	cb.mu.Unlock()
}

// RecordFailure increments failure count and trips Open if threshold is reached.
func (cb *CircuitBreaker) RecordFailure() {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.halfOpenInFlight = false
	cb.failures++
	if cb.state == CircuitHalfOpen || cb.failures >= cb.failureThreshold {
		cb.state = CircuitOpen
		cb.openedAtMonoMs = cb.clock.MonoMilli()
	}
}

// CancelProbe releases a HalfOpen probe slot when the caller cancels its own context
// (e.g. quorum short-circuit or shutdown) without blaming the peer or tripping Open.
func (cb *CircuitBreaker) CancelProbe() {
	cb.mu.Lock()
	cb.halfOpenInFlight = false
	cb.mu.Unlock()
}

// State returns the current breaker state (accounting for elapsed open duration).
func (cb *CircuitBreaker) State() CircuitState {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if cb.state == CircuitOpen && cb.clock.MonoMilli()-cb.openedAtMonoMs >= cb.openDurationMs {
		return CircuitHalfOpen
	}
	return cb.state
}

// PeerResponse is the transport-layer response returned by Transport.Do.
type PeerResponse struct {
	StatusCode int
	Headers    http.Header
	Body       []byte
}

// Transport is the injectable inter-node RPC transport. Production uses
// HTTPTransport (HTTP/1.1 pinned ALPN + V2 signing + Per-Peer CircuitBreaker);
// chaos tests inject FaultInjectTransport for deterministic fault simulation.
type Transport interface {
	Do(ctx context.Context, peerID, baseURL, method, path string, body []byte, contentType string) (*PeerResponse, error)
	CircuitState(peerID string) CircuitState
}

// NewHTTP11Client builds an HTTP client pinned to HTTP/1.1 to avoid the
// cross-border wedged-HTTP/2 failure mode observed in production HubCenter HA.
func NewHTTP11Client(timeout time.Duration, tlsCfg *tls.Config) *http.Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	var clonedTLS *tls.Config
	if tlsCfg != nil {
		clonedTLS = tlsCfg.Clone()
	} else {
		clonedTLS = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	clonedTLS.NextProtos = []string{"http/1.1"}
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		TLSClientConfig:       clonedTLS,
		ForceAttemptHTTP2:     false,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
	}
}

// HTTPTransport implements Transport over signed HTTP/1.1 with per-peer circuit breakers.
type HTTPTransport struct {
	Client   *http.Client
	Signer   *Signer
	Clock    Clock
	Breaker  CircuitBreakerConfig
	MaxBytes int64

	mu       sync.Mutex
	breakers map[string]*CircuitBreaker
}

// NewHTTPTransport builds a production HTTPTransport.
func NewHTTPTransport(signer *Signer, client *http.Client, clk Clock) *HTTPTransport {
	if clk == nil {
		clk = NewRealClock()
	}
	if client == nil {
		client = NewHTTP11Client(30*time.Second, nil)
	}
	return &HTTPTransport{
		Client:   client,
		Signer:   signer,
		Clock:    clk,
		Breaker:  DefaultCircuitBreakerConfig,
		MaxBytes: MaxBatchDecodeBytes,
		breakers: make(map[string]*CircuitBreaker),
	}
}

func (t *HTTPTransport) getBreaker(peerID string) *CircuitBreaker {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.breakers == nil {
		t.breakers = make(map[string]*CircuitBreaker)
	}
	cb := t.breakers[peerID]
	if cb == nil {
		cb = NewCircuitBreaker(t.Clock, t.Breaker)
		t.breakers[peerID] = cb
	}
	return cb
}

func (t *HTTPTransport) CircuitState(peerID string) CircuitState {
	if t == nil {
		return CircuitClosed
	}
	peerID = strings.TrimSpace(peerID)
	t.mu.Lock()
	cb := t.breakers[peerID]
	t.mu.Unlock()
	if cb == nil {
		return CircuitClosed
	}
	return cb.State()
}

func (t *HTTPTransport) Do(ctx context.Context, peerID, baseURL, method, path string, body []byte, contentType string) (*PeerResponse, error) {
	if t == nil {
		return nil, errors.New("nil transport")
	}
	if t.Client == nil {
		return nil, errors.New("nil http client")
	}
	peerID = strings.TrimSpace(peerID)
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return nil, fmt.Errorf("empty baseURL for peer %q", peerID)
	}
	cb := t.getBreaker(peerID)
	allowed, isProbe := cb.allowWithProbe()
	if !allowed {
		return nil, fmt.Errorf("%w: peer=%s", ErrCircuitOpen, peerID)
	}
	releaseIfProbe := func() {
		if isProbe {
			cb.CancelProbe()
		}
	}

	fullURL := strings.TrimRight(baseURL, "/") + "/" + strings.TrimLeft(path, "/")
	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		releaseIfProbe()
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if t.Signer != nil {
		if err := t.Signer.SignRequest(req, body); err != nil {
			releaseIfProbe()
			return nil, err
		}
	}

	resp, err := t.Client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			releaseIfProbe()
		} else {
			cb.RecordFailure()
		}
		return nil, err
	}
	defer resp.Body.Close()

	limit := t.MaxBytes
	if limit <= 0 {
		limit = MaxBatchDecodeBytes
	}
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			releaseIfProbe()
		} else {
			cb.RecordFailure()
		}
		return nil, err
	}
	if int64(len(respBody)) > limit {
		cb.RecordFailure()
		return nil, fmt.Errorf("peer %s response exceeded %d bytes", peerID, limit)
	}

	if resp.StatusCode >= 500 {
		cb.RecordFailure()
	} else {
		cb.RecordSuccess()
	}
	return &PeerResponse{
		StatusCode: resp.StatusCode,
		Headers:    resp.Header.Clone(),
		Body:       respBody,
	}, nil
}
