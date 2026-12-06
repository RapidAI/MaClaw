package desktopd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// TestProxyModeRefusesARouteForABotThatSharesTheContainer checks that a
// route pushed for a bot is not stored. The bot drives a display inside the
// owner's container, so its traffic leaves the machine with the account's
// and a route of its own could never be used. The host says so instead of
// keeping an entry no container reads.
func TestProxyModeRefusesARouteForABotThatSharesTheContainer(t *testing.T) {
	svc := &Service{Run: func(context.Context, ...string) (string, error) { return "", nil }}
	svc.ProxyModes = NewProxyModeStore(t.TempDir(), nil)
	h := Handler(svc, "tok", "", nil, nil)
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/desktops/proxy-mode", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	var answer struct {
		Applied bool   `json:"applied"`
		Reason  string `json:"reason"`
	}
	botUser := "alice" + desktop.BotUserSep + "bot1"
	rec := post(`{"tenant_id":"t1","user_id":"` + botUser + `","route":"direct"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("push = %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Applied || answer.Reason != "shared_container" {
		t.Fatalf("answer = %+v", answer)
	}
	// Nothing was stored for the bot: no container of its own reads it.
	chain := svc.ProxyModes.Chain("t1", botUser)
	if len(chain) != 1 || chain[0].Route != desktop.RouteDefault {
		t.Fatalf("stored chain = %+v", chain)
	}
	// The account's own desktop is told the route as before.
	rec = post(`{"tenant_id":"t1","user_id":"alice","route":"direct"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("account push = %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if !answer.Applied {
		t.Fatalf("account answer = %+v", answer)
	}
	chain = svc.ProxyModes.Chain("t1", "alice")
	if len(chain) != 1 || chain[0].Route != desktop.RouteDirect {
		t.Fatalf("stored chain = %+v", chain)
	}
}
