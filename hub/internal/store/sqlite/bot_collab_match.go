package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type botCollabMatchRepo struct {
	db     *sql.DB
	readDB *sql.DB
}

// NewBotCollabMatchRepository returns the SQLite-backed repository for MBot
// capability profiles, tags, delegation matches/chains, and RFP offers.
func NewBotCollabMatchRepository(db, readDB *sql.DB) store.BotCollabMatchRepository {
	if readDB == nil {
		readDB = db
	}
	return &botCollabMatchRepo{db: db, readDB: readDB}
}

func (r *botCollabMatchRepo) UpsertCapabilityProfile(ctx context.Context, row store.BotCapabilityProfileRow) error {
	if r == nil || r.db == nil {
		return nil
	}
	_, err := r.db.ExecContext(ctx, `
INSERT INTO bot_capability_profiles (
	tenant_id, bot_id, owner_user_id, scope_kind, collab_id, remote_hub_id,
	os_family, form_factor, desktop_mode, desktop_type, arch,
	has_gui, has_browser, online, active_runs, queued_runs, health_state, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(tenant_id, bot_id, scope_kind, collab_id) DO UPDATE SET
	owner_user_id = excluded.owner_user_id,
	remote_hub_id = excluded.remote_hub_id,
	os_family     = excluded.os_family,
	form_factor   = excluded.form_factor,
	desktop_mode  = excluded.desktop_mode,
	desktop_type  = excluded.desktop_type,
	arch          = excluded.arch,
	has_gui       = excluded.has_gui,
	has_browser   = excluded.has_browser,
	online        = excluded.online,
	active_runs   = excluded.active_runs,
	queued_runs   = excluded.queued_runs,
	health_state  = excluded.health_state,
	updated_at    = excluded.updated_at`,
		row.TenantID, row.BotID, row.OwnerUserID, row.ScopeKind, row.CollabID, row.RemoteHubID,
		row.OSFamily, row.FormFactor, row.DesktopMode, row.DesktopType, row.Arch,
		boolToInt(row.HasGUI), boolToInt(row.HasBrowser), boolToInt(row.Online),
		row.ActiveRuns, row.QueuedRuns, row.HealthState, row.UpdatedAt,
	)
	return err
}

func (r *botCollabMatchRepo) ListCapabilityProfiles(ctx context.Context, tenantID, ownerUserID string) ([]store.BotCapabilityProfileRow, error) {
	if r == nil || r.readDB == nil {
		return nil, nil
	}
	rows, err := r.readDB.QueryContext(ctx, `
SELECT tenant_id, bot_id, owner_user_id, scope_kind, collab_id, remote_hub_id,
       os_family, form_factor, desktop_mode, desktop_type, arch,
       has_gui, has_browser, online, active_runs, queued_runs, health_state, updated_at
FROM bot_capability_profiles
WHERE tenant_id = ? AND owner_user_id = ?
ORDER BY bot_id ASC, scope_kind ASC, collab_id ASC`, tenantID, ownerUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.BotCapabilityProfileRow
	for rows.Next() {
		var row store.BotCapabilityProfileRow
		var hasGUI, hasBrowser, online int
		if err := rows.Scan(
			&row.TenantID, &row.BotID, &row.OwnerUserID, &row.ScopeKind, &row.CollabID, &row.RemoteHubID,
			&row.OSFamily, &row.FormFactor, &row.DesktopMode, &row.DesktopType, &row.Arch,
			&hasGUI, &hasBrowser, &online, &row.ActiveRuns, &row.QueuedRuns, &row.HealthState, &row.UpdatedAt,
		); err != nil {
			return nil, err
		}
		row.HasGUI = hasGUI != 0
		row.HasBrowser = hasBrowser != 0
		row.Online = online != 0
		out = append(out, row)
	}
	return out, rows.Err()
}

func (r *botCollabMatchRepo) DeleteCapabilityProfilesForCollab(ctx context.Context, tenantID, collabID string) error {
	if r == nil || r.db == nil {
		return nil
	}
	_, err := r.db.ExecContext(ctx, `DELETE FROM bot_capability_profiles WHERE tenant_id = ? AND collab_id = ?`, tenantID, collabID)
	return err
}

func (r *botCollabMatchRepo) UpsertCapabilityTag(ctx context.Context, row store.BotCapabilityTagRow) error {
	if r == nil || r.db == nil {
		return nil
	}
	vis := strings.TrimSpace(row.Visibility)
	if vis == "" {
		vis = "owner"
	}
	_, err := r.db.ExecContext(ctx, `
INSERT INTO bot_capability_tags (
	tenant_id, remote_hub_id, bot_id, tag_kind, tag_name, tag_scope, visibility, verified_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(tenant_id, remote_hub_id, bot_id, tag_kind, tag_name, tag_scope) DO UPDATE SET
	visibility  = excluded.visibility,
	verified_at = excluded.verified_at`,
		row.TenantID, row.RemoteHubID, row.BotID, row.TagKind, row.TagName, row.TagScope, vis, row.VerifiedAt,
	)
	return err
}

func (r *botCollabMatchRepo) ListCapabilityTags(ctx context.Context, tenantID string, botIDs []string, includeOwnerPrivate bool) ([]store.BotCapabilityTagRow, error) {
	if r == nil || r.readDB == nil || len(botIDs) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(botIDs))
	args := make([]any, 0, len(botIDs)+2)
	args = append(args, tenantID)
	for i, id := range botIDs {
		placeholders[i] = "?"
		args = append(args, id)
	}
	query := `
SELECT tenant_id, remote_hub_id, bot_id, tag_kind, tag_name, tag_scope, visibility, verified_at
FROM bot_capability_tags
WHERE tenant_id = ? AND bot_id IN (` + strings.Join(placeholders, ",") + `)`
	if !includeOwnerPrivate {
		query += ` AND visibility = 'collab'`
	}
	query += ` ORDER BY bot_id ASC, tag_kind ASC, tag_name ASC, tag_scope ASC`
	rows, err := r.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.BotCapabilityTagRow
	for rows.Next() {
		var row store.BotCapabilityTagRow
		if err := rows.Scan(
			&row.TenantID, &row.RemoteHubID, &row.BotID, &row.TagKind, &row.TagName, &row.TagScope, &row.Visibility, &row.VerifiedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (r *botCollabMatchRepo) DeleteRemoteBotCapabilities(ctx context.Context, tenantID, remoteHubID, botID string) error {
	if r == nil || r.db == nil {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM bot_capability_tags WHERE tenant_id = ? AND remote_hub_id = ? AND bot_id = ?`, tenantID, remoteHubID, botID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM bot_capability_profiles WHERE tenant_id = ? AND remote_hub_id = ? AND bot_id = ?`, tenantID, remoteHubID, botID); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *botCollabMatchRepo) RecordDelegationMatch(ctx context.Context, row store.BotDelegationMatchRow) error {
	if r == nil || r.db == nil {
		return nil
	}
	_, err := r.db.ExecContext(ctx, `
INSERT INTO bot_delegation_matches (
	note_id, tenant_id, parent_run_id, req_fingerprint, from_bot_id, matched_bot_id,
	hop_count, match_level, compat_policy, requested_os, requested_form,
	matched_os, matched_form, substitution_summary, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(note_id) DO UPDATE SET
	matched_bot_id       = excluded.matched_bot_id,
	hop_count            = excluded.hop_count,
	match_level          = excluded.match_level,
	substitution_summary = excluded.substitution_summary`,
		row.NoteID, row.TenantID, row.ParentRunID, row.ReqFingerprint, row.FromBotID, row.MatchedBotID,
		row.HopCount, row.MatchLevel, row.CompatPolicy, row.RequestedOS, row.RequestedForm,
		row.MatchedOS, row.MatchedForm, row.SubstitutionSummary, row.CreatedAt,
	)
	return err
}

func (r *botCollabMatchRepo) FindDelegationMatchByIdempotency(ctx context.Context, tenantID, parentRunID, reqFingerprint string) (*store.BotDelegationMatchRow, bool, error) {
	if r == nil || r.readDB == nil || strings.TrimSpace(parentRunID) == "" || strings.TrimSpace(reqFingerprint) == "" {
		return nil, false, nil
	}
	var row store.BotDelegationMatchRow
	err := r.readDB.QueryRowContext(ctx, `
SELECT note_id, tenant_id, parent_run_id, req_fingerprint, from_bot_id, matched_bot_id,
       hop_count, match_level, compat_policy, requested_os, requested_form,
       matched_os, matched_form, substitution_summary, created_at
FROM bot_delegation_matches
WHERE tenant_id = ? AND parent_run_id = ? AND req_fingerprint = ?
ORDER BY created_at DESC LIMIT 1`, tenantID, parentRunID, reqFingerprint).Scan(
		&row.NoteID, &row.TenantID, &row.ParentRunID, &row.ReqFingerprint, &row.FromBotID, &row.MatchedBotID,
		&row.HopCount, &row.MatchLevel, &row.CompatPolicy, &row.RequestedOS, &row.RequestedForm,
		&row.MatchedOS, &row.MatchedForm, &row.SubstitutionSummary, &row.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &row, true, nil
}

func (r *botCollabMatchRepo) ListDelegationChain(ctx context.Context, rootNoteID string) ([]string, error) {
	if r == nil || r.readDB == nil || strings.TrimSpace(rootNoteID) == "" {
		return nil, nil
	}
	rows, err := r.readDB.QueryContext(ctx, `
SELECT bot_id FROM bot_delegation_chain WHERE root_note_id = ? ORDER BY seq ASC`, rootNoteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var botID string
		if err := rows.Scan(&botID); err != nil {
			return nil, err
		}
		out = append(out, botID)
	}
	return out, rows.Err()
}

func (r *botCollabMatchRepo) AppendDelegationChain(ctx context.Context, rootNoteID string, seq int, botID string) error {
	if r == nil || r.db == nil || strings.TrimSpace(rootNoteID) == "" || strings.TrimSpace(botID) == "" {
		return nil
	}
	_, err := r.db.ExecContext(ctx, `
INSERT OR IGNORE INTO bot_delegation_chain (root_note_id, seq, bot_id) VALUES (?, ?, ?)`,
		rootNoteID, seq, botID)
	return err
}

func (r *botCollabMatchRepo) CreateCollabOffer(ctx context.Context, offer store.CollabOfferRow, candidateBotIDs []string) error {
	if r == nil || r.db == nil {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
INSERT INTO collab_offers (
	offer_id, tenant_id, owner_user_id, from_bot_id, parent_run_id,
	status, winner_bot_id, max_candidates, expires_at, created_at, awarded_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		offer.OfferID, offer.TenantID, offer.OwnerUserID, offer.FromBotID, offer.ParentRunID,
		offer.Status, offer.WinnerBotID, offer.MaxCandidates, offer.ExpiresAt, offer.CreatedAt, offer.AwardedAt,
	); err != nil {
		return err
	}
	for _, cid := range candidateBotIDs {
		cid = strings.TrimSpace(cid)
		if cid == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
INSERT OR IGNORE INTO collab_offer_bids (
	offer_id, candidate_bot_id, decision, match_level, confidence, caveat, responded_at
) VALUES (?, ?, 'pending', '', 0, '', 0)`, offer.OfferID, cid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *botCollabMatchRepo) GetCollabOffer(ctx context.Context, offerID string) (*store.CollabOfferRow, bool, error) {
	if r == nil || r.readDB == nil || strings.TrimSpace(offerID) == "" {
		return nil, false, nil
	}
	var row store.CollabOfferRow
	err := r.readDB.QueryRowContext(ctx, `
SELECT offer_id, tenant_id, owner_user_id, from_bot_id, parent_run_id,
       status, winner_bot_id, max_candidates, expires_at, created_at, awarded_at
FROM collab_offers WHERE offer_id = ?`, offerID).Scan(
		&row.OfferID, &row.TenantID, &row.OwnerUserID, &row.FromBotID, &row.ParentRunID,
		&row.Status, &row.WinnerBotID, &row.MaxCandidates, &row.ExpiresAt, &row.CreatedAt, &row.AwardedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &row, true, nil
}

func (r *botCollabMatchRepo) UpsertCollabOfferBid(ctx context.Context, bid store.CollabOfferBidRow) error {
	if r == nil || r.db == nil {
		return nil
	}
	_, err := r.db.ExecContext(ctx, `
INSERT INTO collab_offer_bids (
	offer_id, candidate_bot_id, decision, match_level, confidence, caveat, responded_at
) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(offer_id, candidate_bot_id) DO UPDATE SET
	decision     = excluded.decision,
	match_level  = excluded.match_level,
	confidence   = excluded.confidence,
	caveat       = excluded.caveat,
	responded_at = excluded.responded_at`,
		bid.OfferID, bid.CandidateBotID, bid.Decision, bid.MatchLevel, bid.Confidence, bid.Caveat, bid.RespondedAt,
	)
	return err
}

func (r *botCollabMatchRepo) ListCollabOfferBids(ctx context.Context, offerID string) ([]store.CollabOfferBidRow, error) {
	if r == nil || r.readDB == nil || strings.TrimSpace(offerID) == "" {
		return nil, nil
	}
	rows, err := r.readDB.QueryContext(ctx, `
SELECT offer_id, candidate_bot_id, decision, match_level, confidence, caveat, responded_at
FROM collab_offer_bids WHERE offer_id = ? ORDER BY candidate_bot_id ASC`, offerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.CollabOfferBidRow
	for rows.Next() {
		var row store.CollabOfferBidRow
		if err := rows.Scan(
			&row.OfferID, &row.CandidateBotID, &row.Decision, &row.MatchLevel, &row.Confidence, &row.Caveat, &row.RespondedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (r *botCollabMatchRepo) AwardCollabOfferCAS(ctx context.Context, offerID, winnerBotID string, awardedAt int64) (bool, error) {
	if r == nil || r.db == nil {
		return false, nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `
UPDATE collab_offers
SET status = 'awarded', winner_bot_id = ?, awarded_at = ?
WHERE offer_id = ? AND status = 'open'`, winnerBotID, awardedAt, offerID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE collab_offer_bids
SET decision = 'cancelled'
WHERE offer_id = ? AND candidate_bot_id <> ? AND decision = 'pending'`, offerID, winnerBotID); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (r *botCollabMatchRepo) CancelCollabOffer(ctx context.Context, offerID string) error {
	if r == nil || r.db == nil {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE collab_offers SET status = 'cancelled' WHERE offer_id = ? AND status = 'open'`, offerID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE collab_offer_bids SET decision = 'cancelled' WHERE offer_id = ? AND decision = 'pending'`, offerID); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *botCollabMatchRepo) ExpireOpenCollabOffers(ctx context.Context, nowUnix int64) (int64, error) {
	if r == nil || r.db == nil {
		return 0, nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE collab_offers SET status = 'expired' WHERE status = 'open' AND expires_at <= ?`, nowUnix)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		if _, err := tx.ExecContext(ctx, `
UPDATE collab_offer_bids
SET decision = 'timeout'
WHERE decision = 'pending' AND offer_id IN (SELECT offer_id FROM collab_offers WHERE status = 'expired')`); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}
