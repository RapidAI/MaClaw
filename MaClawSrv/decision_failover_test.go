package main

import (
	"net/http"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// The next decision model gets the time the one before it did not use.
//
// A model that answers the decision in 1.6-2.8s needs this much; a model
// that needs more has to give way, because the person has already waited for
// the first one.
func TestDecisionFailoverReserve(t *testing.T) {
	if got := decisionFailoverReserve(8 * time.Second); got != 3*time.Second {
		t.Fatalf("reserve for 8s = %s, want 3s", got)
	}
	if got := decisionFailoverReserve(4 * time.Second); got != 2*time.Second {
		t.Fatalf("reserve for 4s = %s, want half the budget", got)
	}
	if got := decisionFailoverReserve(200 * time.Millisecond); got != 100*time.Millisecond {
		t.Fatalf("reserve for 200ms = %s, want half the budget", got)
	}
	if got := decisionFailoverReserve(100 * time.Millisecond); got < 100*time.Millisecond {
		t.Fatalf("reserve for 100ms = %s, want at least a floor", got)
	}
}

func TestIsResponseFormatRejection(t *testing.T) {
	if !isResponseFormatRejection(&llm.HTTPStatusError{StatusCode: http.StatusBadRequest, Body: []byte(`{"error":"unsupported response_format"}`)}) {
		t.Fatal("expected HTTP 400 to trigger response_format fallback")
	}
	if !isResponseFormatRejection(&llm.HTTPStatusError{StatusCode: http.StatusUnprocessableEntity, Body: []byte(`{"detail":"invalid json_schema"}`)}) {
		t.Fatal("expected HTTP 422 to trigger response_format fallback")
	}
	if isResponseFormatRejection(&llm.HTTPStatusError{StatusCode: http.StatusServiceUnavailable, Body: []byte(`overloaded`)}) {
		t.Fatal("HTTP 503 must not be treated as a response_format rejection")
	}
}
