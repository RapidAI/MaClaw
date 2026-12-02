package httpapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/upstream"
)

func TestWriteBotSSHErrorKeepsUpstreamReason(t *testing.T) {
	err := upstream.NewStatusError(botmgmt.ErrSrv, http.StatusNotFound, []byte(`{"error":"ssh resource not found: session ssh-9"}`))
	rec := httptest.NewRecorder()
	writeBotSSHError(rec, httptest.NewRequest(http.MethodPost, "/x", nil), nil, err)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "session ssh-9") {
		t.Fatalf("upstream detail lost: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "contact the administrator") {
		t.Fatalf("misleading generic message: %s", rec.Body.String())
	}
}

func TestWriteBotSSHErrorFallsBackForNonUpstreamFailure(t *testing.T) {
	rec := httptest.NewRecorder()
	writeBotSSHError(rec, httptest.NewRequest(http.MethodPost, "/x", nil), nil, fmt.Errorf("dial tcp: connection refused"))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Transport internals stay behind the generic message; only upstream
	// application errors are surfaced verbatim.
	if strings.Contains(rec.Body.String(), "connection refused") {
		t.Fatalf("transport detail leaked: %s", rec.Body.String())
	}
}

func TestWriteBotSSHErrorMapsOutdatedSrv(t *testing.T) {
	rec := httptest.NewRecorder()
	writeBotSSHError(rec, httptest.NewRequest(http.MethodGet, "/x", nil), nil, botmgmt.ErrSSHUnsupported)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "too old") {
		t.Fatalf("message=%s", rec.Body.String())
	}
}
