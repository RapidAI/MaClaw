package httpapi

import (
	"os"
	"strings"
	"testing"
)

// The MBot collab thread polls GET /api/v1/bot-collab/invites/{id}/messages
// while sending posts to the same path. Both must stay registered: a missing
// GET made every collaboration thread load return 405.
func TestBotCollabRoutesRegistered(t *testing.T) {
	body, err := os.ReadFile("router.go")
	if err != nil {
		t.Fatalf("read router: %v", err)
	}
	router := string(body)
	for _, want := range []string{
		`GET /api/v1/bot-collab`,
		`GET /api/v1/bot-collab/invites/{id}/messages`,
		`POST /api/v1/bot-collab/invites/{id}/messages`,
		`GET /api/v1/bot-collab/invites/{id}/messages/{noteID}/files/{name}`,
		`POST /api/v1/bot-collab/invites/{id}/desktop-grants`,
		`GET /api/v1/bot-collab/invites/{id}/desktop-view`,
		`POST /api/v1/bot-collab/invites/{id}/desktop-takeover`,
		`POST /api/v1/bot-collab/invites/{id}/desktop-disconnect`,
		`POST /api/v1/bot-collab/invites/{id}/desktop-frame`,
		`POST /api/v1/bot-collab/invites/{id}/desktop-input`,
		`GET /api/v1/bot-collab/invites/{id}/desktop-audit`,
		`POST /api/v1/bots/{id}/desktop/collab-disconnect`,
		`GET /api/v1/bot-collab/notifications`,
		`POST /api/v1/bot-collab/notifications/read`,
	} {
		if !strings.Contains(router, want) {
			t.Fatalf("router missing collaboration route %q", want)
		}
	}
}
