package hubbus

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

type staticCenterCreds struct {
	url string
}

func (c staticCenterCreds) ActiveCenterURL() string { return c.url }
func (c staticCenterCreds) HubID() string           { return "hub_a" }
func (c staticCenterCreds) HubSecret() string       { return "secret" }
func (c staticCenterCreds) NodeID() string          { return "node_1" }

func TestSyncStateRejectsNon200Response(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"HUB_UNAUTHORIZED","message":"invalid hub credentials"}`))
	}))
	defer srv.Close()

	tr := NewHTTPTransport(staticCenterCreds{url: srv.URL})
	if _, _, _, _, _, err := tr.SyncState(context.Background()); err == nil {
		t.Fatalf("expected SyncState to fail on HTTP 401 instead of returning empty snapshot")
	}
}
