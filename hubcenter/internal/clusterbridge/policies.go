package clusterbridge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/cluster/cdc"
)

// HubCenterMainDBPolicies returns the complete declarative CDC synchronization policies
// for Hub Center's main SQLite database (covering routing, hub clusters, notifications,
// LLM/TokenBank, SkillMarket, PetStore, ExpertMarket, IndustryCatalog, LaTeX templates,
// and explicitly classifying legacy ha_* / local tables as SyncLocalOnly).
func HubCenterMainDBPolicies() []cdc.TableSyncPolicy {
	gLWW := func(table string, keys ...string) cdc.TableSyncPolicy {
		if len(keys) == 0 {
			keys = []string{"id"}
		}
		return cdc.TableSyncPolicy{
			Table: table, Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW, SyncKeyCols: keys,
		}
	}
	gAppend := func(table string, keys ...string) cdc.TableSyncPolicy {
		if len(keys) == 0 {
			keys = []string{"id"}
		}
		return cdc.TableSyncPolicy{
			Table: table, Plane: cdc.PlaneGlobal, Mode: cdc.SyncAppendOnly, SyncKeyCols: keys,
		}
	}
	local := func(table string) cdc.TableSyncPolicy {
		return cdc.TableSyncPolicy{Table: table, Mode: cdc.SyncLocalOnly}
	}

	return []cdc.TableSyncPolicy{
		// ── 1. Core Identity, Settings & Routing ────────────────────────────
		gLWW("admin_users"),
		{
			Table:       "system_settings",
			Plane:       cdc.PlaneGlobal,
			Mode:        cdc.SyncLWW,
			SyncKeyCols: []string{"key"},
			// Never replicate local HA/node-specific keys across peers.
			RowFilterSQL: "NEW.key NOT LIKE 'ha_%' AND NEW.key NOT LIKE 'local_%' AND NEW.key NOT LIKE 'cluster_%'",
		},
		gLWW("hub_instances"),
		gLWW("hub_user_links"),
		gLWW("hub_domain_routes"),
		gLWW("invitation_code_routes", "code"),
		gLWW("blocked_emails"),
		gLWW("blocked_ips"),
		gLWW("hub_cluster_endpoints", "hub_id", "node_id"),
		gLWW("hub_cluster_domains", "hub_id", "domain"),

		// ── 2. Community, Usage & Plugin Catalog ────────────────────────────
		gLWW("gossip_posts"),
		gLWW("gossip_comments"),
		gLWW("hub_user_usage_daily", "hub_id", "tenant_id", "user_email", "day"),
		gLWW("news_articles"),
		gLWW("hc_plugin_catalog"),
		gLWW("hc_plugin_submissions"),
		gLWW("hc_plugin_purchases"),
		gLWW("hc_notifications"),
		gLWW("hc_cascade_results", "notification_id", "hub_id"),

		// ── 3. Audit & Diagnostics ──────────────────────────────────────────
		gAppend("admin_audit_logs"),
		local("failure_event_logs"),

		// ── 4. LLM Service & Token Bank ─────────────────────────────────────
		gLWW("llm_tenant_authorizations"),
		{
			Table:        "llm_usage_records",
			Plane:        cdc.PlaneGlobal,
			Mode:         cdc.SyncAppendOnly,
			SyncKeyCols:  []string{"sync_uid"},
			SkipColumns:  []string{"id"},
			RowFilterSQL: "NEW.sync_uid IS NOT NULL",
		},
		gAppend("llm_usage_sync_batches", "batch_id"),
		gLWW("llm_card_types"),
		{
			Table:       "llm_card_orders",
			Plane:       cdc.PlaneGlobal,
			Mode:        cdc.SyncLWW,
			Durability:  cdc.DurabilityQuorumSync,
			SyncKeyCols: []string{"id"},
		},
		gLWW("llm_node_bindings", "hub_id", "tenant_id"),
		gLWW("llm_proxy_billing_attempts", "hub_id", "tenant_id", "request_id"),
		gLWW("token_bank_shares"),
		gLWW("token_bank_models"),
		{
			Table:        "token_bank_usage",
			Plane:        cdc.PlaneGlobal,
			Mode:         cdc.SyncAppendOnly,
			SyncKeyCols:  []string{"sync_uid"},
			SkipColumns:  []string{"id"},
			RowFilterSQL: "NEW.sync_uid IS NOT NULL",
		},
		gLWW("token_bank_price_book"),
		gLWW("token_bank_share_requests", "idempotency_key"),
		gAppend("token_bank_ledger"),
		gAppend("token_bank_ledger_batches", "batch_id"),
		gLWW("token_bank_accounts", "user_id"),
		{
			Table:       "token_bank_withdrawals",
			Plane:       cdc.PlaneGlobal,
			Mode:        cdc.SyncLWW,
			Durability:  cdc.DurabilityQuorumSync,
			SyncKeyCols: []string{"id"},
		},
		gLWW("credit_share_links"),

		// ── 5. SkillMarket & Auth ───────────────────────────────────────────
		gLWW("sm_users"),
		gAppend("sm_credits_transactions"),
		gLWW("sm_credit_redeem_cards"),
		gLWW("sm_submissions"),
		gLWW("sm_problem_reports"),
		gLWW("sm_problem_report_tombstones"),
		gLWW("sm_purchase_records"),
		gLWW("sm_suite_purchases"),
		gAppend("sm_suite_audit_events"),
		gLWW("sm_ratings", "skill_id", "email"),
		gLWW("sm_admin_config", "key"),
		gLWW("sm_uploader_tiers", "user_id"),
		gLWW("sm_skill_id_ownership", "skill_id"),
		gLWW("sm_skill_versions", "skill_id", "version"),
		gLWW("sm_notification_sequences"),
		local("sm_skill_index"), // derived local FTS/search index rebuilt locally
		local("sm_skill_fts"),
		local("sm_skill_fts_config"),
		local("sm_skill_fts_content"),
		local("sm_skill_fts_data"),
		local("sm_skill_fts_docsize"),
		local("sm_skill_fts_idx"),
		gLWW("sm_auth_tokens", "token"),
		gLWW("sm_sessions", "token"),
		gLWW("sm_session_revocations", "token"),
		gLWW("sm_api_keys"),
		gLWW("sm_pending_key_orders"),

		// ── 6. PetStore, ExpertMarket, IndustryCatalog & LaTeX Templates ────
		gLWW("sm_pet_store_packs"),
		gLWW("sm_pet_store_purchases"),
		gAppend("sm_pet_store_downloads"),
		gLWW("sm_expert_market_categories"),
		gLWW("sm_expert_market_meta", "key"),
		gLWW("sm_expert_market_listings"),
		gLWW("sm_expert_market_removals"),
		gLWW("sm_expert_market_purchases"),
		gAppend("sm_expert_market_downloads"),
		gAppend("sm_expert_market_events"),
		gAppend("sm_expert_market_audit_events"),
		gLWW("sm_expert_market_installations"),
		gLWW("sm_expert_market_share_targets", "listing_id", "contact"),
		gLWW("industry_catalog_industries"),
		gLWW("industry_catalog_assets"),
		gLWW("industry_catalog_bindings", "industry_id", "asset_id"),
		gLWW("hub_tenant_industry_assignments", "hub_id", "tenant_id", "industry_id"),
		gLWW("hub_tenant_industry_catalogs", "hub_id", "tenant_id"),
		gAppend("industry_catalog_audit_events"),
		gLWW("latex_template_categories"),
		gLWW("latex_templates"),
		gAppend("latex_template_events"),
		gLWW("latex_template_tombstones"),
		gLWW("latex_template_category_tombstones"),

		// ── 6b. Cross-Hub Message Bus (HubBus) ──────────────────────────────
		gLWW("hub_bus_policies"),
		gLWW("hub_bus_scopes", "scope_id"),
		gLWW("hub_bus_scope_members", "scope_id", "hub_id", "user_id", "bot_id"),
		{
			Table:       "hub_bus_queue",
			Plane:       cdc.PlaneGlobal,
			Mode:        cdc.SyncLWW,
			Durability:  cdc.DurabilityQuorumSync,
			SyncKeyCols: []string{"envelope_id"},
		},
		gLWW("hub_bus_collab_msgs", "envelope_id"),
		gLWW("hub_bus_collab_bots", "envelope_id", "bot_id"),
		gLWW("hub_bus_collab_files", "envelope_id", "grant_id"),
		gLWW("hub_bus_doc_group_events", "envelope_id"),
		gLWW("hub_bus_rc_events", "envelope_id"),
		gLWW("hub_bus_agent_share_events", "envelope_id"),
		gLWW("hub_bus_agent_share_models", "envelope_id", "model_id"),
		gLWW("hub_bus_asset_share_events", "envelope_id"),
		gLWW("hub_bus_authz_events", "envelope_id"),
		gLWW("hub_bus_feature_events", "envelope_id"),
		gLWW("hub_bus_notify_events", "envelope_id"),
		gLWW("hub_bus_file_grants", "grant_id"),
		gLWW("hub_bus_delivery_failed", "envelope_id"),
		gLWW("hub_bus_data_stream_open", "envelope_id"),
		gAppend("hub_bus_audit_log"),
		gLWW("hub_bus_meta", "key"),

		// ── 7. Unified Cluster Control Metadata (replicated membership, blob index, routes) ─
		gLWW("cluster_nodes", "cluster_id", "node_id"),
		gLWW("cluster_blob_replicas", "sha256", "namespace", "node_id"),
		gLWW("cluster_shard_routes", "route_scope", "tenant_id", "bucket_id"),

		// ── 8. Local-Only & Legacy HA Metadata (never synced by unified CDC) ─
		local("local_maintenance_state"),
		local("ha_sync_ops"),
		local("ha_applied_ops"),
		local("ha_peer_cursors"),
		local("ha_entity_versions"),
		local("ha_heartbeat_sync_state"),
		local("ha_peer_acks"),
		local("ha_entity_heads"),
		local("sm_ha_changes"),
		local("sm_ha_apply_guard"),
	}
}

// EnsureHubCenterSyncUIDColumns adds a `sync_uid BLOB` column + auto-populate trigger
// on AUTOINCREMENT Hub Center tables (`llm_usage_records`, `token_bank_usage`) so they
// replicate globally without local integer PK collisions or touching upper business SQL.
func EnsureHubCenterSyncUIDColumns(ctx context.Context, writeDB *sql.DB) error {
	for _, table := range []string{"llm_usage_records", "token_bank_usage"} {
		exists, err := tableExistsHC(ctx, writeDB, table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		hasCol, err := columnExistsHC(ctx, writeDB, table, "sync_uid")
		if err != nil {
			return err
		}
		if !hasCol {
			if _, err := writeDB.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE "%s" ADD COLUMN sync_uid BLOB`, table)); err != nil {
				return fmt.Errorf("add sync_uid to %s: %w", table, err)
			}
		}
		if _, err := writeDB.ExecContext(ctx, fmt.Sprintf(`CREATE UNIQUE INDEX IF NOT EXISTS "idx_%s_sync_uid" ON "%s"(sync_uid)`, table, table)); err != nil {
			return fmt.Errorf("index sync_uid on %s: %w", table, err)
		}
		var hasNull int
		if err := writeDB.QueryRowContext(ctx, fmt.Sprintf(`SELECT 1 FROM "%s" WHERE sync_uid IS NULL LIMIT 1`, table)).Scan(&hasNull); err == nil {
			if _, err := writeDB.ExecContext(ctx, fmt.Sprintf(`UPDATE "%s" SET sync_uid = randomblob(16) WHERE sync_uid IS NULL`, table)); err != nil {
				return fmt.Errorf("backfill sync_uid on %s: %w", table, err)
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("check null sync_uid on %s: %w", table, err)
		}
		if _, err := writeDB.ExecContext(ctx, fmt.Sprintf(`DROP TRIGGER IF EXISTS "trg_syncuid_%s"`, table)); err != nil {
			return fmt.Errorf("drop old sync_uid trigger on %s: %w", table, err)
		}
		trig := fmt.Sprintf(`
CREATE TRIGGER "trg_syncuid_%s"
AFTER INSERT ON "%s"
FOR EACH ROW WHEN NEW.sync_uid IS NULL
BEGIN
    UPDATE "%s" SET sync_uid = randomblob(16) WHERE id = NEW.id;
    INSERT INTO cluster_dirty_log(table_name, sync_key_text, op_kind)
    SELECT '%s', quote(sync_uid), 1 FROM "%s"
    WHERE id = NEW.id AND sync_uid IS NOT NULL
      AND (SELECT applying FROM cluster_apply_guard WHERE id = 1) = 0;
END`, table, table, table, table, table)
		if _, err := writeDB.ExecContext(ctx, trig); err != nil {
			return fmt.Errorf("create sync_uid trigger on %s: %w", table, err)
		}
	}
	return nil
}

func tableExistsHC(ctx context.Context, db *sql.DB, table string) (bool, error) {
	var name string
	err := db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

func columnExistsHC(ctx context.Context, db *sql.DB, table, col string) (bool, error) {
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info("%s")`, table))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, col) {
			return true, nil
		}
	}
	return false, rows.Err()
}
