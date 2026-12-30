package clusterbridge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/cluster/cdc"
)

// EnsureHubSyncUIDColumns adds idempotent 16-byte sync_uid BLOB columns to the two
// pure-AUTOINCREMENT Hub log tables (llm_usage_records, content_audit_logs) so rows
// inserted concurrently on multiple Hub nodes never collide on physical auto-increment IDs.
func EnsureHubSyncUIDColumns(ctx context.Context, db *sql.DB) error {
	for _, tbl := range []string{"llm_usage_records", "content_audit_logs"} {
		exists, hasCol, err := tableHasColumn(ctx, db, tbl, "sync_uid")
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if !hasCol {
			// SQLite ALTER TABLE ADD COLUMN requires a constant default; backfill NULLs and
			// attach a trigger to auto-populate future local inserts.
			if _, err := db.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE "%s" ADD COLUMN sync_uid BLOB`, tbl)); err != nil {
				return fmt.Errorf("add sync_uid to %s: %w", tbl, err)
			}
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`CREATE UNIQUE INDEX IF NOT EXISTS idx_%s_sync_uid ON "%s"(sync_uid)`, tbl, tbl)); err != nil {
			return fmt.Errorf("create sync_uid index on %s: %w", tbl, err)
		}
		// Fast O(log N) indexed pre-check so warm restarts on multi-million-row tables skip full-table UPDATE scans.
		var hasNull int
		if err := db.QueryRowContext(ctx, fmt.Sprintf(`SELECT 1 FROM "%s" WHERE sync_uid IS NULL LIMIT 1`, tbl)).Scan(&hasNull); err == nil {
			if _, err := db.ExecContext(ctx, fmt.Sprintf(`UPDATE "%s" SET sync_uid = randomblob(16) WHERE sync_uid IS NULL`, tbl)); err != nil {
				return fmt.Errorf("backfill sync_uid on %s: %w", tbl, err)
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("check null sync_uid on %s: %w", tbl, err)
		}
		// Auto-populate sync_uid on future local inserts that omit the column (zero business SQL changes!)
		// and emit the populated sync_uid directly into cluster_dirty_log.
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`DROP TRIGGER IF EXISTS trg_syncuid_%s`, tbl)); err != nil {
			return fmt.Errorf("drop old sync_uid trigger on %s: %w", tbl, err)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`
			CREATE TRIGGER trg_syncuid_%s AFTER INSERT ON "%s"
			FOR EACH ROW WHEN NEW.sync_uid IS NULL
			BEGIN
				UPDATE "%s" SET sync_uid = randomblob(16) WHERE id = NEW.id;
				INSERT INTO cluster_dirty_log (table_name, sync_key_text, op_kind)
				SELECT '%s', quote(sync_uid), 1 FROM "%s"
				WHERE id = NEW.id AND sync_uid IS NOT NULL AND (SELECT applying FROM cluster_apply_guard WHERE id = 1) = 0;
			END
		`, tbl, tbl, tbl, tbl, tbl)); err != nil {
			return fmt.Errorf("create sync_uid default trigger on %s: %w", tbl, err)
		}
	}
	return nil
}

func tableHasColumn(ctx context.Context, db *sql.DB, table, col string) (tableExists bool, hasCol bool, err error) {
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info("%s")`, strings.ReplaceAll(table, `"`, `""`)))
	if err != nil {
		return false, false, err
	}
	defer rows.Close()
	for rows.Next() {
		tableExists = true
		var cid int
		var name, ctype string
		var notNull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			return false, false, err
		}
		if strings.EqualFold(name, col) {
			hasCol = true
		}
	}
	return tableExists, hasCol, rows.Err()
}

// HubMainDBPolicies returns the complete declarative TableSyncPolicy registry for EVERY
// table in Hub's main SQLite database (including migrations.go, chat, security,
// industryexpert, and content_audit_logs). Enforced by Strict Coverage Gate!
func HubMainDBPolicies() []cdc.TableSyncPolicy {
	return []cdc.TableSyncPolicy{
		// ── Global Plane: Identity, Tenants, Admins, Routing, Shared Settings ───────────
		{Table: "tenants", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW, Durability: cdc.DurabilityQuorumSync},
		{Table: "tenant_settings", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "tenant_digital_employee_authorizations", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW, Durability: cdc.DurabilityQuorumSync},
		{Table: "admin_users", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW, Durability: cdc.DurabilityQuorumSync},
		{Table: "users", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW, Durability: cdc.DurabilityQuorumSync},
		{Table: "user_identities", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW, Durability: cdc.DurabilityQuorumSync},
		{Table: "user_enrollments", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "email_blocklist", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "email_invites", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "invitation_codes", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW, Durability: cdc.DurabilityQuorumSync},
		{Table: "login_tokens", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "viewer_tokens", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "remote_control_grants", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "security_groups", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "security_group_members", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "security_policies", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "platform_providers", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "platform_provider_features", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "platform_provider_tenant_domains", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "platform_request_nonces", Plane: cdc.PlaneGlobal, Mode: cdc.SyncAppendOnly},
		{Table: "maclawsrv_runtimes", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "maclawsrv_runtime_tenants", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "managed_industry_expert_catalogs", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "managed_industry_experts", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{
			// Exclude per-node local keys (public URL, node installation ID, local HA state) from replication!
			Table:        "system_settings",
			Plane:        cdc.PlaneGlobal,
			Mode:         cdc.SyncLWW,
			RowFilterSQL: `NEW.key NOT IN ('server_public_base_url', 'hub_installation_id', 'ha_local_state')`,
		},

		// ── Shard Plane: Devices & Sessions (Ignore high-frequency heartbeat noise!) ────
		{
			Table:         "machines",
			Plane:         cdc.PlaneShard,
			Mode:          cdc.SyncLWW,
			IgnoreColumns: []string{"last_seen_at"},
		},
		{Table: "sessions", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "session_token_usage_snapshots", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},

		// ── Shard Plane: Delta Counters (Exact SQL NEW-OLD additive merge!) ────────────
		{
			Table:        "user_usage_daily",
			Plane:        cdc.PlaneShard,
			Mode:         cdc.SyncDelta,
			DeltaColumns: []string{"input_tokens", "output_tokens", "cached_input_tokens", "cache_write_tokens"},
		},
		{
			Table:        "user_referral_daily_metrics",
			Plane:        cdc.PlaneShard,
			Mode:         cdc.SyncDelta,
			DeltaColumns: []string{"count"},
		},
		{
			Table:        "llm_endpoint_access_log_counters",
			Plane:        cdc.PlaneShard,
			Mode:         cdc.SyncDelta,
			DeltaColumns: []string{"total_requests"},
		},
		{
			Table:        "llm_endpoint_access_log_ip_counts",
			Plane:        cdc.PlaneShard,
			Mode:         cdc.SyncDelta,
			DeltaColumns: []string{"count"},
		},

		// ── Shard Plane: High-Value Billing / Orders / Grants (DurabilityQuorumSync) ───
		{
			Table:       "card_store_orders",
			Plane:       cdc.PlaneShard,
			Mode:        cdc.SyncLWW,
			Durability:  cdc.DurabilityQuorumSync,
			SyncKeyCols: []string{"tenant_id", "order_no"},
			SkipColumns: []string{"seq"},
		},
		{Table: "llm_billing_ledger", Plane: cdc.PlaneShard, Mode: cdc.SyncAppendOnly, Durability: cdc.DurabilityQuorumSync},
		{
			Table:       "llm_billing_outbox",
			Plane:       cdc.PlaneShard,
			Mode:        cdc.SyncLWW,
			SyncKeyCols: []string{"tenant_id", "request_id", "event_type"},
			SkipColumns: []string{"id"},
		},
		{Table: "llm_service_grants", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW, Durability: cdc.DurabilityQuorumSync},
		{Table: "llm_service_grant_usage_events", Plane: cdc.PlaneShard, Mode: cdc.SyncAppendOnly},
		{Table: "llm_service_billing_reservations", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW, Durability: cdc.DurabilityQuorumSync},
		{
			Table:       "llm_service_billing_ledger",
			Plane:       cdc.PlaneShard,
			Mode:        cdc.SyncAppendOnly,
			Durability:  cdc.DurabilityQuorumSync,
			SyncKeyCols: []string{"tenant_id", "request_id"},
			SkipColumns: []string{"seq"},
		},
		{Table: "llm_service_registry_imports", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "llm_usage_report_entries", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "llm_usage_report_sources", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{
			Table:       "llm_usage_report_provider_multipliers",
			Plane:       cdc.PlaneShard,
			Mode:        cdc.SyncAppendOnly,
			SyncKeyCols: []string{"tenant_id", "day", "scope", "entity_key", "hour", "provider_id", "multiplier", "multiplier_source"},
			SkipColumns: []string{"id"},
		},
		{
			Table:       "llm_usage_report_provider_pricing",
			Plane:       cdc.PlaneShard,
			Mode:        cdc.SyncAppendOnly,
			SyncKeyCols: []string{"tenant_id", "day", "scope", "entity_key", "hour", "provider_id", "input_credits_per_10k", "output_credits_per_10k", "cache_read_credits_per_10k", "cache_write_credits_per_10k", "input_rmb_per_10k", "output_rmb_per_10k", "cache_read_rmb_per_10k", "cache_write_rmb_per_10k"},
			SkipColumns: []string{"id"},
		},
		{Table: "llm_usage_report_imports", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{
			Table:        "llm_usage_records",
			Plane:        cdc.PlaneShard,
			Mode:         cdc.SyncAppendOnly,
			SyncKeyCols:  []string{"sync_uid"},
			SkipColumns:  []string{"id"},
			RowFilterSQL: `NEW.sync_uid IS NOT NULL`,
		},
		{
			Table:       "llm_endpoint_access_log_entries",
			Plane:       cdc.PlaneShard,
			Mode:        cdc.SyncAppendOnly,
			SyncKeyCols: []string{"tenant_id", "id"},
			SkipColumns: []string{"seq"},
		},
		{Table: "llm_endpoint_access_log_imports", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},

		// ── Shard Plane: Chat, A2A, Gossip, Referrals ──────────────────────────────────
		{Table: "chat_channels", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "chat_members", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "chat_messages", Plane: cdc.PlaneShard, Mode: cdc.SyncAppendOnly},
		{Table: "chat_files", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "chat_voice_calls", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "chat_voice_participants", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "chat_push_tokens", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "chat_presence", Plane: cdc.PlaneShard, Mode: cdc.SyncLocalOnly}, // soft-state mesh handles presence!
		{Table: "a2a_group_profiles", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "a2a_group_sessions", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "a2a_group_invites", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "gossip_posts", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "gossip_comments", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "user_referral_codes", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW, Durability: cdc.DurabilityQuorumSync},
		{Table: "user_referrals", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW, Durability: cdc.DurabilityQuorumSync},
		{Table: "user_referral_reward_metric_events", Plane: cdc.PlaneShard, Mode: cdc.SyncAppendOnly},
		{Table: "user_referral_registration_idempotency", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "user_referral_registration_sessions", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "user_referral_identity_reservations", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "user_referral_handoffs", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "user_referral_status_history", Plane: cdc.PlaneShard, Mode: cdc.SyncAppendOnly},

		// ── Shard Plane: Cloud Workspace, Digital Assets, Knowledge Shares ─────────────
		{Table: "knowledge_shares", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "digital_asset_libraries", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "digital_asset_changelog", Plane: cdc.PlaneShard, Mode: cdc.SyncAppendOnly},
		{Table: "digital_asset_import_jobs", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "digital_asset_submissions", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "digital_asset_sync_cursors", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_workspaces", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_workspace_files", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_workspace_objects", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_workspace_sidecars", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_workspace_manifest_entries", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_workspace_snapshots", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_workspace_snapshot_entries", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_workspace_staging_chunks", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_workspace_shares", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_workspace_share_recipients", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_workspace_share_access", Plane: cdc.PlaneShard, Mode: cdc.SyncAppendOnly},
		{Table: "cloud_workspace_leases", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_workspace_instance_sessions", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_workspace_idempotency", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_workspace_task_bindings", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_workspace_task_provisions", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_workspace_bandwidth_usage", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{
			Table:       "cloud_workspace_events",
			Plane:       cdc.PlaneShard,
			Mode:        cdc.SyncAppendOnly,
			SyncKeyCols: []string{"op_id"},
			SkipColumns: []string{"seq"},
		},
		{
			Table:       "cloud_workspace_audit_events",
			Plane:       cdc.PlaneShard,
			Mode:        cdc.SyncAppendOnly,
			SyncKeyCols: []string{"event_id"},
			SkipColumns: []string{"id"},
		},

		// ── Shard Plane: Capabilities, MCP Secrets, Bot Management, Workflows, Audits ──
		{Table: "capabilities", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "capability_versions", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "capability_version_packages", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "capability_suite_audit_events", Plane: cdc.PlaneShard, Mode: cdc.SyncAppendOnly},
		{Table: "capability_acquisition_requests", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "capability_licenses", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW, Durability: cdc.DurabilityQuorumSync},
		{Table: "managed_capability_deployments", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "recommended_capabilities", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "user_capability_inventory", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "capability_market_submissions", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "mcp_secret_requirements", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "mcp_secret_bindings", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "mcp_hub_secrets", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "bot_management_bots", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "bot_management_desktop_state", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "bot_management_grants", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "bot_management_meta", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "bot_management_secrets", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "github_repo_maint_rules", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "github_repo_maint_deliveries", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "workflow_definitions", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "workflow_versions", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "workflow_instances", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "node_executions", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "confirmations", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "approval_audit_trail", Plane: cdc.PlaneShard, Mode: cdc.SyncAppendOnly},
		{Table: "understanding_sessions", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "workflow_states", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "user_data_migration_exports", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "user_data_migration_chunks", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "audit_logs", Plane: cdc.PlaneShard, Mode: cdc.SyncAppendOnly},
		{Table: "admin_audit_logs", Plane: cdc.PlaneGlobal, Mode: cdc.SyncAppendOnly},
		{Table: "failure_event_logs", Plane: cdc.PlaneShard, Mode: cdc.SyncAppendOnly},
		{
			Table:        "content_audit_logs",
			Plane:        cdc.PlaneShard,
			Mode:         cdc.SyncAppendOnly,
			SyncKeyCols:  []string{"sync_uid"},
			SkipColumns:  []string{"id"},
			RowFilterSQL: `NEW.sync_uid IS NOT NULL`,
		},

		// ── Admin Notifications, Cloud Agents, Surveys, Experts & Agent Share ──────────
		{Table: "admin_notifications", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "admin_notification_reads", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "admin_notification_audiences", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "admin_notification_actions", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "admin_notification_action_states", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "cloud_agents", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_agent_turns", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cloud_agent_limits", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "surveys", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "survey_questions", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "survey_bindings", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "survey_responses", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "survey_sessions", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "experts", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "expert_tombstones", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "agent_share_relations", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "agent_share_exposed_models", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},

		// ── Cross-Hub Message Bus (HubBus) ─────────────────────────────────────────────
		{Table: "hub_bus_policies", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "hub_bus_scopes", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "hub_bus_scope_members", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "hub_bus_outbox", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW, Durability: cdc.DurabilityQuorumSync},
		{Table: "hub_bus_collab_msgs", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "hub_bus_doc_group_events", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "hub_bus_rc_events", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "hub_bus_agent_share_events", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "hub_bus_agent_share_models", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "hub_bus_asset_share_events", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "hub_bus_authz_events", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "hub_bus_feature_events", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "hub_bus_notify_events", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "hub_bus_file_grants", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "hub_bus_delivery_failed", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "hub_bus_data_stream_open", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "hub_bus_audit_log", Plane: cdc.PlaneGlobal, Mode: cdc.SyncAppendOnly},
		{Table: "hub_bus_meta", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "hub_bus_inbox_dedup", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "collab_remote_bots", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},

		// ── Unified Cluster Control Metadata (replicated membership, blob index, shard routes) ─
		{Table: "cluster_nodes", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},
		{Table: "cluster_blob_replicas", Plane: cdc.PlaneShard, Mode: cdc.SyncLWW},
		{Table: "cluster_shard_routes", Plane: cdc.PlaneGlobal, Mode: cdc.SyncLWW},

		// ── Local-Only Tables (High-churn logs, local cache, local scheduler locks) ────
		{Table: "machine_heartbeat_log", Plane: cdc.PlaneShard, Mode: cdc.SyncLocalOnly},
		{Table: "llm_prompt_cache", Plane: cdc.PlaneShard, Mode: cdc.SyncLocalOnly},
		{Table: "backup_scheduler_locks", Plane: cdc.PlaneShard, Mode: cdc.SyncLocalOnly},
	}
}
