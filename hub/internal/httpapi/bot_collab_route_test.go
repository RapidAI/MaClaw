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
		`GET /api/v1/bot-collab/notifications`,
		`POST /api/v1/bot-collab/notifications/read`,
	} {
		if !strings.Contains(router, want) {
			t.Fatalf("router missing collaboration route %q", want)
		}
	}
}
