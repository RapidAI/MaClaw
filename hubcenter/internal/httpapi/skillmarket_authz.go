package httpapi

import (
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/skillmarket"
)

// skillMarketSessionUser resolves the SkillMarket session principal.
// Query and body emails are never treated as identity.
func (h *SkillMarketHandlers) skillMarketSessionUser(w http.ResponseWriter, r *http.Request) (*skillmarket.SkillMarketUser, bool) {
	if h == nil || h.authSvc == nil {
		smError(w, http.StatusServiceUnavailable, "authentication unavailable")
		return nil, false
	}
	token := extractSessionToken(r)
	if token == "" {
		smError(w, http.StatusUnauthorized, "session token required")
		return nil, false
	}
	user, err := h.authSvc.CurrentUser(r.Context(), token)
	if err != nil || user == nil || strings.TrimSpace(user.ID) == "" {
		smError(w, http.StatusUnauthorized, "session expired or invalid")
		return nil, false
	}
	return user, true
}

// skillMarketBuyer returns the buyer for a paid or free SkillMarket download.
// A SkillMarket session is the normal caller. A registered Hub may purchase
// with its hub secret plus X-Hub-ID; the email then names the hub's own
// marketplace account and is accepted only after the secret checks out.
func (h *SkillMarketHandlers) skillMarketBuyer(w http.ResponseWriter, r *http.Request, claimedEmail string) (*skillmarket.SkillMarketUser, bool, bool) {
	claimedEmail = strings.TrimSpace(claimedEmail)
	hubID := strings.TrimSpace(r.Header.Get("X-Hub-ID"))
	if hubID != "" {
		if h.hubSecrets == nil {
			smError(w, http.StatusServiceUnavailable, "hub authentication unavailable")
			return nil, false, false
		}
		secret := extractSessionToken(r)
		if secret == "" {
			smError(w, http.StatusUnauthorized, "hub secret required")
			return nil, false, false
		}
		if err := h.hubSecrets.VerifyHubSecret(r.Context(), hubID, secret); err != nil {
			smError(w, http.StatusUnauthorized, "hub secret was rejected")
			return nil, false, false
		}
		if claimedEmail == "" {
			smError(w, http.StatusBadRequest, "email is required")
			return nil, false, false
		}
		if h.userSvc == nil {
			smError(w, http.StatusServiceUnavailable, "skill market unavailable")
			return nil, false, false
		}
		user, err := h.userSvc.EnsureAccount(r.Context(), claimedEmail)
		if err != nil {
			smError(w, http.StatusInternalServerError, err.Error())
			return nil, false, false
		}
		return user, true, true
	}
	user, ok := h.skillMarketSessionUser(w, r)
	if !ok {
		return nil, false, false
	}
	if !skillMarketEmailMatches(user, claimedEmail) {
		smError(w, http.StatusForbidden, "email does not match the signed-in account")
		return nil, false, false
	}
	return user, false, true
}

func skillMarketEmailMatches(user *skillmarket.SkillMarketUser, email string) bool {
	if user == nil {
		return false
	}
	email = strings.TrimSpace(email)
	if email == "" {
		return true
	}
	if user.Email != "" && strings.EqualFold(email, user.Email) {
		return true
	}
	return strings.EqualFold(email, user.ID)
}
