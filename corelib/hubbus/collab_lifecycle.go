package hubbus

import (
	"slices"
	"strings"
	"time"
)

// NormalizeCollabPermissions validates and canonicalizes a collaboration permission
// string. Only "send" (mandatory) and "delegate" (optional) are permitted.
// Empty input defaults to "send,delegate" (both checked by default).
func NormalizeCollabPermissions(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "send,delegate", true
	}
	hasSend := false
	hasDelegate := false
	for _, tok := range strings.Split(raw, ",") {
		p := strings.ToLower(strings.TrimSpace(tok))
		switch p {
		case "":
			continue
		case "send":
			hasSend = true
		case "delegate":
			hasDelegate = true
		default:
			return "", false
		}
	}
	if !hasSend {
		return "", false
	}
	if hasDelegate {
		return "send,delegate", true
	}
	return "send", true
}

// EffectiveCollabPermissions computes requested ∩ accepted for collaboration
// permissions. "send" is mandatory; if either side omits "delegate", only "send"
// remains active.
func EffectiveCollabPermissions(requested, accepted string) (string, bool) {
	reqNorm, ok := NormalizeCollabPermissions(requested)
	if !ok {
		return "", false
	}
	accNorm, ok := NormalizeCollabPermissions(accepted)
	if !ok {
		return "", false
	}
	if strings.Contains(reqNorm, "delegate") && strings.Contains(accNorm, "delegate") {
		return "send,delegate", true
	}
	return "send", true
}

// CollabPermissionSlice splits a canonical collaboration permission string into a slice.
func CollabPermissionSlice(raw string) []string {
	norm, ok := NormalizeCollabPermissions(raw)
	if !ok {
		return []string{"send"}
	}
	return strings.Split(norm, ",")
}

// CollabHasDelegate reports whether raw grants the optional "delegate" permission.
func CollabHasDelegate(raw string) bool {
	norm, ok := NormalizeCollabPermissions(raw)
	if !ok {
		return false
	}
	return strings.Contains(norm, "delegate")
}

// ApplyCollabScopeLifecycle is the single shared scope-ledger transition function
// used by both Hub (hub/internal/hubbus) and HubCenter (hubcenter/internal/hubbus)
// for TopicCollab events. It enforces:
//   - least-privilege permissions ("send" mandatory, "delegate" optional)
//   - unidirectional delegation (inviter -> invitee shared bots via delegate/delegate_target)
//   - separation of user-level "manage" from bot-level "send"/"delegate_target"
//     so unshared private bots on the invitee side are never reachable.
func ApplyCollabScopeLifecycle(env BusEnvelope, existing []ScopeMember, now time.Time) (ScopeRecord, []ScopeMember, bool) {
	if env.Topic != TopicCollab || strings.TrimSpace(env.ScopeID) == "" {
		return ScopeRecord{}, nil, false
	}
	stamp := now.UTC().Format(time.RFC3339Nano)
	payload, _ := env.Payload.(CollabMsgPayload)

	switch env.Kind {
	case KindCollabInvite:
		reqPerms, ok := NormalizeCollabPermissions(payload.Permissions)
		if !ok {
			return ScopeRecord{}, nil, false
		}
		sc := ScopeRecord{
			ScopeID:     env.ScopeID,
			Topic:       TopicCollab,
			OwnerHubID:  env.From.HubID,
			OwnerUserID: env.From.UserID,
			Status:      ScopeStatusPending,
			UpdatedAt:   stamp,
		}
		members := []ScopeMember{
			{
				ScopeID:     env.ScopeID,
				HubID:       env.From.HubID,
				UserID:      env.From.UserID,
				BotID:       "",
				Role:        "inviter",
				Permissions: "manage," + reqPerms,
				Status:      MemberActive,
				UpdatedAt:   stamp,
			},
			{
				ScopeID:     env.ScopeID,
				HubID:       env.To.HubID,
				UserID:      env.To.UserID,
				BotID:       "",
				Role:        "invitee",
				Permissions: "manage",
				Status:      MemberActive,
				UpdatedAt:   stamp,
			},
		}
		return sc, members, true

	case KindCollabInviteRespond:
		d := strings.ToLower(strings.TrimSpace(payload.Decision))
		if d == "reject" || d == "rejected" || d == "ignore" || d == "ignored" {
			return ScopeRecord{
				ScopeID:   env.ScopeID,
				Topic:     TopicCollab,
				Status:    ScopeStatusRevoked,
				UpdatedAt: stamp,
			}, nil, true
		}
		// Find existing inviter & invitee user-level rows to compute requested perms.
		var inviter, invitee *ScopeMember
		for i := range existing {
			m := &existing[i]
			if strings.TrimSpace(m.BotID) != "" {
				continue
			}
			if m.Role == "inviter" && inviter == nil {
				inviter = m
			} else if m.Role == "invitee" && invitee == nil {
				invitee = m
			}
		}
		requestedPerms := "send,delegate"
		if inviter != nil && strings.Contains(inviter.Permissions, "send") && !strings.Contains(inviter.Permissions, "delegate") {
			requestedPerms = "send"
		}
		effectivePerms, ok := EffectiveCollabPermissions(requestedPerms, payload.Permissions)
		if !ok {
			return ScopeRecord{}, nil, false
		}
		hasDelegate := strings.Contains(effectivePerms, "delegate")

		members := make([]ScopeMember, 0, len(payload.EffectiveSharedBots())+2)
		if inviter != nil {
			m := *inviter
			m.Permissions = "manage," + effectivePerms
			m.Status = MemberActive
			m.UpdatedAt = stamp
			members = append(members, m)
		} else {
			members = append(members, ScopeMember{
				ScopeID:     env.ScopeID,
				HubID:       env.To.HubID,
				UserID:      env.To.UserID,
				BotID:       "",
				Role:        "inviter",
				Permissions: "manage," + effectivePerms,
				Status:      MemberActive,
				UpdatedAt:   stamp,
			})
		}
		inviteeHub, inviteeUser := env.From.HubID, env.From.UserID
		if invitee != nil {
			inviteeHub, inviteeUser = invitee.HubID, invitee.UserID
		}
		members = append(members, ScopeMember{
			ScopeID:     env.ScopeID,
			HubID:       inviteeHub,
			UserID:      inviteeUser,
			BotID:       "",
			Role:        "invitee",
			Permissions: "manage",
			Status:      MemberActive,
			UpdatedAt:   stamp,
		})
		botPerms := "send"
		if hasDelegate {
			botPerms = "send,delegate_target"
		}
		for _, b := range payload.EffectiveSharedBots() {
			if strings.TrimSpace(b.BotID) == "" {
				continue
			}
			members = append(members, ScopeMember{
				ScopeID:     env.ScopeID,
				HubID:       inviteeHub,
				UserID:      inviteeUser,
				BotID:       strings.TrimSpace(b.BotID),
				Role:        "invitee",
				Permissions: botPerms,
				Status:      MemberActive,
				UpdatedAt:   stamp,
			})
		}
		return ScopeRecord{
			ScopeID:   env.ScopeID,
			Topic:     TopicCollab,
			Status:    ScopeStatusAccepted,
			UpdatedAt: stamp,
		}, members, true

	case KindCollabBotUpdated:
		// Updates permissions and/or the active shared bot set on an accepted scope.
		var inviter, invitee *ScopeMember
		activeBots := make([]ScopeMember, 0, len(existing))
		for i := range existing {
			m := &existing[i]
			if strings.TrimSpace(m.BotID) == "" {
				if m.Role == "inviter" && inviter == nil {
					inviter = m
				} else if m.Role == "invitee" && invitee == nil {
					invitee = m
				}
				continue
			}
			activeBots = append(activeBots, *m)
		}
		if inviter == nil || invitee == nil {
			return ScopeRecord{}, nil, false
		}
		permsRaw := strings.TrimSpace(payload.Permissions)
		if permsRaw == "" {
			if strings.Contains(inviter.Permissions, "delegate") {
				permsRaw = "send,delegate"
			} else {
				permsRaw = "send"
			}
		}
		effectivePerms, ok := NormalizeCollabPermissions(permsRaw)
		if !ok {
			return ScopeRecord{}, nil, false
		}
		hasDelegate := strings.Contains(effectivePerms, "delegate")
		botPerms := "send"
		if hasDelegate {
			botPerms = "send,delegate_target"
		}

		updated := make([]ScopeMember, 0, len(activeBots)+len(payload.SharedBots)+2)
		inv := *inviter
		inv.Permissions = "manage," + effectivePerms
		inv.Status = MemberActive
		inv.UpdatedAt = stamp
		updated = append(updated, inv)

		inve := *invitee
		inve.Permissions = "manage"
		inve.Status = MemberActive
		inve.UpdatedAt = stamp
		updated = append(updated, inve)

		isInviteeSender := env.From.HubID == invitee.HubID && env.From.UserID == invitee.UserID
		newBots := payload.EffectiveSharedBots()
		if isInviteeSender && len(newBots) > 0 {
			keep := make([]string, 0, len(newBots))
			for _, b := range newBots {
				bid := strings.TrimSpace(b.BotID)
				if bid == "" {
					continue
				}
				keep = append(keep, bid)
				updated = append(updated, ScopeMember{
					ScopeID:     env.ScopeID,
					HubID:       invitee.HubID,
					UserID:      invitee.UserID,
					BotID:       bid,
					Role:        "invitee",
					Permissions: botPerms,
					Status:      MemberActive,
					UpdatedAt:   stamp,
				})
			}
			for _, old := range activeBots {
				if old.HubID == invitee.HubID && old.UserID == invitee.UserID && !slices.Contains(keep, old.BotID) {
					old.Status = MemberRevoked
					old.UpdatedAt = stamp
					updated = append(updated, old)
				}
			}
		} else {
			// Inviter toggling delegate permission (or metadata-only update): preserve existing bot set.
			for _, old := range activeBots {
				if old.Status == MemberActive {
					old.Permissions = botPerms
					old.UpdatedAt = stamp
					updated = append(updated, old)
				}
			}
		}
		return ScopeRecord{
			ScopeID:   env.ScopeID,
			Topic:     TopicCollab,
			Status:    ScopeStatusAccepted,
			UpdatedAt: stamp,
		}, updated, true

	case KindCollabRevoke:
		return ScopeRecord{
			ScopeID:   env.ScopeID,
			Topic:     TopicCollab,
			Status:    ScopeStatusRevoked,
			UpdatedAt: stamp,
		}, nil, true

	default:
		return ScopeRecord{}, nil, false
	}
}
