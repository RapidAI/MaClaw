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

// TestProxyModeStoresARouteForABotOfItsOwn checks that a route pushed for
// a bot is stored under the bot's own key. The bot drives a display inside
// the owner's container, so the host gives it a proxy entry of its own; a
// host that cannot open that entry says so instead of claiming the route
// is in effect.
func TestProxyModeStoresARouteForABotOfItsOwn(t *testing.T) {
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
		Applied  bool   `json:"applied"`
		Reason   string `json:"reason"`
		ProxyURL string `json:"proxy_url"`
	}
	botUser := "alice" + desktop.BotUserSep + "bot1"
	rec := post(`{"tenant_id":"t1","user_id":"` + botUser + `","route":"direct"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("push = %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	// This host has no egress proxy, so the bot's own entry cannot be
	// opened. The route is stored, and the host says it is not in effect.
	if answer.Applied || answer.Reason != "proxy_entry_unavailable" {
		t.Fatalf("answer = %+v", answer)
	}
	chain := svc.ProxyModes.Chain("t1", botUser)
	if len(chain) != 1 || chain[0].Route != desktop.RouteDirect {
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

// TestProxyModeSeparatesTheBotsRouteFromTheAccounts checks that the route
// of a bot is stored under the bot's own key and does not touch the
// account's route.
func TestProxyModeSeparatesTheBotsRouteFromTheAccounts(t *testing.T) {
	store := NewProxyModeStore(t.TempDir(), nil)
	botUser := "alice" + desktop.BotUserSep + "bot1"
	if _, err := store.SetRouteChain(context.Background(), "t1", botUser, []NetworkRoute{{Route: desktop.RouteDirect}}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetRouteChain(context.Background(), "t1", "alice", []NetworkRoute{{Route: desktop.RouteProxy}}); err != nil {
		t.Fatal(err)
	}
	botChain := store.Chain("t1", botUser)
	if len(botChain) != 1 || botChain[0].Route != desktop.RouteDirect {
		t.Fatalf("bot chain = %+v", botChain)
	}
	accountChain := store.Chain("t1", "alice")
	if len(accountChain) != 1 || accountChain[0].Route != desktop.RouteProxy {
		t.Fatalf("account chain = %+v", accountChain)
	}
}
