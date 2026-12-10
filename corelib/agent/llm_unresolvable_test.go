package agent

import (
	"errors"
	"net"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func TestLLMContinuationUnresolvableEndpointEndsTheEpisode(t *testing.T) {
	now := time.Date(2026, 12, 10, 13, 0, 0, 0, time.UTC)
	// A LAN-only domain reached from a cloud box: the name does not exist
	// for this resolver.
	dnsErr := &net.DNSError{Err: "no such host", Name: "codegen.qianxin-inc.cn", IsNotFound: true}

	budget := llmContinuationBudget{}
	// The first failure arms the DNS window instead of stopping, so the
	// provider failover below still gets its chance to switch providers.
	if _, kind := budget.next(dnsErr, now); kind != llmContinueFast {
		t.Fatalf("first DNS failure kind=%d, want a fast retry inside the window", kind)
	}
	// Inside the window the episode keeps its ordinary phases: the fast
	// budget first, then the keep-going tail.
	for i := 1; i < maxLLMRetries; i++ {
		if _, kind := budget.next(dnsErr, now.Add(time.Duration(i)*10*time.Second)); kind != llmContinueFast {
			t.Fatalf("DNS failure %d inside the window kind=%d, want a fast retry", i+1, kind)
		}
	}
	if _, kind := budget.next(dnsErr, now.Add(60*time.Second)); kind != llmContinueKeepGoing {
		t.Fatalf("DNS failure inside the window kind=%d, want keep going", kind)
	}
	// The window edge ends the episode: waiting cannot make a name resolve.
	if _, kind := budget.next(dnsErr, now.Add(unresolvableEndpointWindow)); kind != llmContinueStop {
		t.Fatalf("DNS failure at the window edge kind=%d, want stop", kind)
	}

	// A transport that flattens the resolver answer into plain text is
	// recognized too, as long as the error is still a retryable transport
	// failure.
	flattened := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("no such host")}
	textBudget := llmContinuationBudget{}
	if _, kind := textBudget.next(flattened, now); kind != llmContinueFast {
		t.Fatalf("text DNS failure kind=%d, want a fast retry inside the window", kind)
	}
	if _, kind := textBudget.next(flattened, now.Add(unresolvableEndpointWindow)); kind != llmContinueStop {
		t.Fatalf("text DNS failure at the window edge kind=%d, want stop", kind)
	}
}

func TestLLMContinuationUnresolvableWindowClearsOnRecovery(t *testing.T) {
	now := time.Date(2026, 12, 10, 13, 0, 0, 0, time.UTC)
	dnsErr := &net.DNSError{Err: "no such host", Name: "example.test", IsNotFound: true}
	busy := &llm.HTTPStatusError{StatusCode: 503, Body: []byte("unavailable")}

	budget := llmContinuationBudget{}
	if _, kind := budget.next(dnsErr, now); kind != llmContinueFast {
		t.Fatalf("first DNS failure kind=%d, want a fast retry", kind)
	}
	// A different failure means the endpoint is not the one that could not
	// resolve, so the DNS clock is cleared and the ordinary budget applies.
	if _, kind := budget.next(busy, now.Add(30*time.Second)); kind != llmContinueFast {
		t.Fatalf("recovered failure kind=%d, want a fast retry", kind)
	}
	if _, kind := budget.next(dnsErr, now.Add(60*time.Second)); kind != llmContinueFast {
		t.Fatalf("DNS failure after recovery kind=%d, want a fresh window", kind)
	}
}

// A resolver timeout is transient: the name may exist, the resolver just
// did not answer. It must not be treated as an unresolvable endpoint.
func TestLLMContinuationResolverTimeoutIsNotUnresolvable(t *testing.T) {
	now := time.Date(2026, 12, 10, 13, 0, 0, 0, time.UTC)
	timeout := &net.DNSError{Err: "i/o timeout", Name: "example.test", IsTimeout: true}
	budget := llmContinuationBudget{}
	if _, kind := budget.next(timeout, now); kind != llmContinueFast {
		t.Fatalf("resolver timeout kind=%d, want a fast retry", kind)
	}
	if _, kind := budget.next(timeout, now.Add(unresolvableEndpointWindow)); kind == llmContinueStop {
		t.Fatal("a resolver timeout must not end the episode like an unresolvable name")
	}
}
