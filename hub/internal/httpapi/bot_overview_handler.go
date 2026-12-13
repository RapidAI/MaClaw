package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

// BotOverviewHandler GET /api/v1/bots/overview
//
// GET ?after=<head>&wait=<seconds> lists the last message of every robot
// of this person. The robot list reads it to show "who spoke last" and to
// mark the robots the person has not opened yet.
//
// after is the journal head the caller already knows. When the journal has
// not moved since then, the call waits (at most 25s) until a message is
// written, so the list does not have to ask again in a loop.
func BotOverviewHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		q := r.URL.Query()
		after, _ := strconv.ParseInt(strings.TrimSpace(q.Get("after")), 10, 64)
		waitSec, _ := strconv.Atoi(strings.TrimSpace(q.Get("wait")))
		out, err := svc.ReadBotOverview(r.Context(), principal.TenantID, principal.UserID, after, time.Duration(waitSec)*time.Second)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}