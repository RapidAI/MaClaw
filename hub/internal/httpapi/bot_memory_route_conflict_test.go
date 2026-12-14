package httpapi

import (
	"net/http"
	"testing"
)

// The bot memory API and the desktop-node routes share the /api/v1/bots/
// prefix. A "/api/v1/bots/{id}/memory/{memoryID}" pattern crosses
// "/api/v1/bots/desktop-node/{server_id}/active": both match
// "/api/v1/bots/desktop-node/memory/active" and neither is more specific,
// so ServeMux refuses to register the pair. It panics while the router is
// being built, which took hub.mypapers.top down before it ever listened.
//
// The desktop-node URLs must stay (deployed GUI builds call them), so the
// memory entry id travels in the query string instead of a path segment.
func TestBotMemoryRoutesDoNotConflictWithDesktopNodeRoutes(t *testing.T) {
	mux := http.NewServeMux()
	nop := func(http.ResponseWriter, *http.Request) {}
	for _, pattern := range []string{
		"GET /api/v1/bots/{id}/memory",
		"POST /api/v1/bots/{id}/memory",
		"PUT /api/v1/bots/{id}/memory",
		"DELETE /api/v1/bots/{id}/memory",
		"GET /api/v1/bots/desktop-node",
		"POST /api/v1/bots/desktop-node/code",
		"PUT /api/v1/bots/desktop-node/cloud",
		"PUT /api/v1/bots/desktop-node/{server_id}/active",
		"PUT /api/v1/bots/desktop-node/{server_id}/reach",
	} {
		mux.HandleFunc(pattern, nop)
	}

	active := httptestNew(t, http.MethodPut, "/api/v1/bots/desktop-node/srv_1/active")
	if _, pat := mux.Handler(active); pat != "PUT /api/v1/bots/desktop-node/{server_id}/active" {
		t.Fatalf("desktop-node active matched %s", pat)
	}
	reach := httptestNew(t, http.MethodPut, "/api/v1/bots/desktop-node/srv_1/reach")
	if _, pat := mux.Handler(reach); pat != "PUT /api/v1/bots/desktop-node/{server_id}/reach" {
		t.Fatalf("desktop-node reach matched %s", pat)
	}
	memory := httptestNew(t, http.MethodPut, "/api/v1/bots/bot_a/memory")
	if _, pat := mux.Handler(memory); pat != "PUT /api/v1/bots/{id}/memory" {
		t.Fatalf("memory update matched %s", pat)
	}
	// The old path shape must not be reachable: it is the one that crossed
	// the desktop-node routes.
	entry := httptestNew(t, http.MethodPut, "/api/v1/bots/bot_a/memory/mem_1")
	if _, pat := mux.Handler(entry); pat != "" {
		t.Fatalf("memory entry path still routed to %s", pat)
	}
}
