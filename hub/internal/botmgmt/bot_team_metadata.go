package botmgmt

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The bot roster ("hub_bot_team") and the id of the bot an instance is
// ("hub_bot_id") ride in the MaClawSrv instance metadata. MaClawSrv reads
// them to route an IM message to the account's primary bot, so the roster
// has to be as fresh as the team it names.
//
// Hub writes the roster when it provisions a bot and pushes it again
// whenever the team changes: a bot is added, renamed, removed, marked
// primary, or moved to another desktop mode. A change that stays in Hub
// leaves the IM channel talking to the previous bot.

// botTeamRefreshTimeout bounds one roster refresh. The calls are remote, so
// a MaClawSrv that does not answer must not hold the request that changed
// the team. It stays well under the caller's own deadline (the GUI waits
// 20s for "set primary", and the handler still has to list the bots
// afterwards): the Hub must answer that request.
const botTeamRefreshTimeout = 8 * time.Second

// botTeamInstanceTimeout bounds one instance inside a refresh. A bot on an
// offline node must not spend the whole budget on its own: the other
// instances of the team still have to learn the new roster.
const botTeamInstanceTimeout = 3 * time.Second

// refreshBotTeamMetadataNow pushes the account's roster onto the instances
// of that owner's bots.
//
// It runs after the record lock is released and with its own context: a
// person who closes the panel cancels the request context, and the roster
// still has to land. A failure is logged, not returned — the team change
// itself is already saved, and the next refresh writes the same roster.
func (s *Service) refreshBotTeamMetadataNow(tenantID, ownerUserID string) {
	if s == nil || strings.TrimSpace(ownerUserID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), botTeamRefreshTimeout)
	defer cancel()
	if err := s.refreshBotTeamMetadata(ctx, tenantID, ownerUserID); err != nil {
		log.Printf("[botmgmt] refresh bot team tenant=%s owner=%s: %v", tenantID, ownerUserID, err)
	}
}

// refreshBotTeamMetadata writes the current roster onto every instance this
// owner runs. One instance that cannot be reached does not stop the others.
func (s *Service) refreshBotTeamMetadata(ctx context.Context, tenantID, ownerUserID string) error {
	if s == nil {
		return nil
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return nil
	}
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	var firstErr error
	for _, bot := range botsOwnedBy(rec.Bots, ownerUserID) {
		if strings.TrimSpace(bot.InstanceID) == "" {
			continue
		}
		// Every instance gets its own slice of the budget. One unreachable
		// srv must not spend the whole refresh and starve the rest.
		oneCtx, cancel := context.WithTimeout(ctx, botTeamInstanceTimeout)
		err := s.syncBotTeamMetadata(oneCtx, tenantID, bot)
		cancel()
		if err != nil {
			log.Printf("[botmgmt] refresh bot team bot=%s instance=%s: %v", bot.ID, bot.InstanceID, err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// syncBotTeamMetadata rewrites one bot instance's identity metadata, which
// carries the roster and this bot's own id. Nothing is written when the
// instance already says the same thing.
func (s *Service) syncBotTeamMetadata(ctx context.Context, tenantID string, bot Bot) error {
	fresh, token, err := s.ownerTokenOn(ctx, tenantID, bot.OwnerUserID, bot.NodeID)
	if err != nil {
		return err
	}
	instancePath := "/api/v1/instances/" + url.PathEscape(bot.InstanceID)
	metadata, write, err := s.desktopIdentityMetadata(ctx, &fresh, &token, instancePath, bot.OwnerUserID, tenantID, bot)
	if err != nil {
		return err
	}
	if !write {
		return nil
	}
	return s.authAsOwner(ctx, tenantID, bot.OwnerUserID, &fresh, &token, http.MethodPatch, instancePath, map[string]any{
		"metadata": metadata,
	}, nil)
}
