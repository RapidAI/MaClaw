package botmgmt

import (
	"context"
	"log"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime/promptparts"
)

// A bot's personality travels to the instance in its metadata.
//
// Hub and MaClawSrv do not talk to each other in the other direction, and an
// IM line is answered by the instance, not by Hub. Without the personality on
// the instance, an IM line is answered by a stranger: the web front-end knows
// the bot's soul and the IM channel does not.
const (
	desktopBotStyleSoulKey   = "hub_bot_style_soul"
	desktopBotStyleMemoryKey = "hub_bot_style_memory"
	desktopBotStylePartsKey  = "hub_bot_style_parts"
)

// botStyleInstanceMeta is one bot's personality as instance metadata.
//
// Empty when the bot has no style or the style layer is off, so an instance
// also drops a personality that was taken away.
func botStyleInstanceMeta(rec *record, botID string) map[string]string {
	if rec == nil || !botStyleEnabled() {
		return nil
	}
	r := rec.Styles[botID]
	if r == nil {
		return nil
	}
	meta := promptparts.Style{Soul: r.Current.Soul, Memory: r.Current.Memory, Parts: r.Current.Parts}.Meta()
	out := map[string]string{}
	for key, value := range meta {
		switch key {
		case promptparts.MetaSoul:
			out[desktopBotStyleSoulKey] = value
		case promptparts.MetaMemory:
			out[desktopBotStyleMemoryKey] = value
		case promptparts.MetaParts:
			out[desktopBotStylePartsKey] = value
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// pushBotStyleToInstanceNow sends one bot's personality to the instance that runs it.
//
// It runs with its own context: a person who closes the panel cancels the
// request context, and the personality still has to land. A failure is
// logged, not returned — the style itself is already saved, and the next
// sync writes the same personality.
func (s *Service) pushBotStyleToInstanceNow(tenantID, userID, botID string) {
	if s == nil || strings.TrimSpace(userID) == "" || strings.TrimSpace(botID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), botTeamRefreshTimeout)
	defer cancel()
	if err := s.pushBotStyleToInstance(ctx, tenantID, userID, botID); err != nil {
		log.Printf("[botmgmt] push bot style tenant=%s owner=%s bot=%s: %v", tenantID, userID, botID, err)
	}
}

// pushBotStyleToInstance rewrites the instance metadata with the current style.
//
// The instance metadata is the whole identity of that bot on that machine:
// the roster, its own id and now its character. A bot without an instance has
// nowhere to carry it.
func (s *Service) pushBotStyleToInstance(ctx context.Context, tenantID, userID, botID string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	bot, ok := ownedBot(rec, userID, botID)
	if !ok {
		return ErrNotFound
	}
	if strings.TrimSpace(bot.InstanceID) == "" {
		return nil
	}
	return s.syncBotTeamMetadata(ctx, tenantID, bot)
}
