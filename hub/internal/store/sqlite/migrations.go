package sqlite

import (
	"database/sql"
	"fmt"
	"strings"
)

func isIgnorableMigrationError(stmt string, err error) bool {
	if err == nil {
		return true
	}
	msg := strings.ToLower(err.Error())
	stmt = strings.ToLower(strings.TrimSpace(stmt))
	if strings.Contains(msg, "duplicate column name") {
		return strings.HasPrefix(stmt, "alter table")
	}
	// Do not swallow an object-name collision for a migration that did not
	// explicitly opt into IF NOT EXISTS. A pre-existing index/table with the
	// same name but different definition would otherwise leave the database in
	// a silently incompatible schema.
	return strings.Contains(msg, "already exists") && strings.Contains(stmt, "if not exists")
}

func isDeferredLegacyColumnMigrationError(stmt string, err error) bool {
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "no such column") {
		return false
	}
	stmt = strings.TrimSpace(strings.ToLower(stmt))
	return strings.HasPrefix(stmt, "create index") ||
		strings.HasPrefix(stmt, "create unique index") ||
		strings.HasPrefix(stmt, "delete from mcp_secret_requirements")
}

func RunMigrations(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS tenants (
			id TEXT PRIMARY KEY,
			slug TEXT NOT NULL UNIQUE,
			name TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			primary_domain TEXT NOT NULL DEFAULT '',
			settings_json TEXT NOT NULL DEFAULT '{}',
			created_by_admin_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			deleted_at TEXT
		);`,
		`INSERT OR IGNORE INTO tenants (id, slug, name, status, settings_json, created_by_admin_id, created_at, updated_at)
		 VALUES ('tenant_default', 'default', 'Default Tenant', 'active', '{}', 'migration', datetime('now'), datetime('now'));`,
		`CREATE TABLE IF NOT EXISTS tenant_settings (
			tenant_id TEXT NOT NULL,
			key TEXT NOT NULL,
			value_json TEXT NOT NULL,
			updated_by_admin_id TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL,
			PRIMARY KEY (tenant_id, key)
		);`,
		`CREATE TABLE IF NOT EXISTS tenant_digital_employee_authorizations (
			tenant_id TEXT PRIMARY KEY,
			enabled INTEGER NOT NULL DEFAULT 0,
			quota INTEGER NOT NULL DEFAULT 0,
			used INTEGER NOT NULL DEFAULT 0,
			valid_from TEXT,
			valid_until TEXT,
			status TEXT NOT NULL DEFAULT 'inactive',
			source TEXT NOT NULL DEFAULT 'manual',
			metadata_json TEXT NOT NULL DEFAULT '{}',
			updated_by_admin_id TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL,
			created_at TEXT NOT NULL
		);`,
		`INSERT OR IGNORE INTO tenant_digital_employee_authorizations (tenant_id, enabled, quota, used, status, source, metadata_json, updated_by_admin_id, updated_at, created_at)
		 VALUES ('tenant_default', 0, 0, 0, 'inactive', 'migration', '{}', 'migration', datetime('now'), datetime('now'));`,
		`CREATE TABLE IF NOT EXISTS admin_users (
			id TEXT PRIMARY KEY,
			username TEXT NOT NULL,
			password_hash TEXT NOT NULL,
			email TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			scope TEXT NOT NULL DEFAULT 'global',
			role TEXT NOT NULL DEFAULT 'global_owner',
			tenant_id TEXT NOT NULL DEFAULT '',
			display_name TEXT NOT NULL DEFAULT ''
		);`,

		`CREATE TABLE IF NOT EXISTS system_settings (
			key TEXT PRIMARY KEY,
			value_json TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,

		`CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			email TEXT NOT NULL,
			sn TEXT NOT NULL UNIQUE,
			status TEXT NOT NULL DEFAULT 'active',
			enrollment_status TEXT NOT NULL DEFAULT 'approved',
			smart_route INTEGER NOT NULL DEFAULT 0,
			email_verified INTEGER NOT NULL DEFAULT 0,
			email_verified_at TEXT NOT NULL DEFAULT '',
			billing_timezone TEXT NOT NULL DEFAULT '',
			billing_timezone_updated_at TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			UNIQUE(tenant_id, email)
		);`,

		`CREATE TABLE IF NOT EXISTS user_identities (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			user_id TEXT NOT NULL,
			type TEXT NOT NULL,
			value TEXT NOT NULL,
			verified INTEGER NOT NULL DEFAULT 0,
			verified_at TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			UNIQUE(tenant_id, type, value)
		);`,

		`CREATE TABLE IF NOT EXISTS user_enrollments (
			id TEXT PRIMARY KEY,
			email TEXT NOT NULL,
			status TEXT NOT NULL,
			note TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,

		`CREATE TABLE IF NOT EXISTS email_blocklist (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			email TEXT NOT NULL,
			reason TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			UNIQUE(tenant_id, email)
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_email_blocklist_tenant_email ON email_blocklist(tenant_id, email);`,

		`CREATE TABLE IF NOT EXISTS machines (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			name TEXT NOT NULL,
			platform TEXT NOT NULL,
			machine_token_hash TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'offline',
			last_seen_at TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,

		`CREATE TABLE IF NOT EXISTS sessions (
			id TEXT PRIMARY KEY,
			machine_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			tool TEXT NOT NULL,
			title TEXT NOT NULL,
			project_path TEXT NOT NULL,
			status TEXT NOT NULL,
			summary_json TEXT NOT NULL DEFAULT '{}',
			preview_text TEXT NOT NULL DEFAULT '',
			output_seq INTEGER NOT NULL DEFAULT 0,
			host_online INTEGER NOT NULL DEFAULT 1,
			started_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			ended_at TEXT,
			exit_code INTEGER
		);`,

		`CREATE TABLE IF NOT EXISTS session_token_usage_snapshots (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			session_id TEXT NOT NULL,
			user_id TEXT NOT NULL DEFAULT '',
			input_tokens INTEGER NOT NULL DEFAULT 0,
			output_tokens INTEGER NOT NULL DEFAULT 0,
			cached_input_tokens INTEGER NOT NULL DEFAULT 0,
			cache_write_tokens INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (tenant_id, session_id)
		);`,
		`CREATE TABLE IF NOT EXISTS user_usage_daily (
				tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
				user_id TEXT NOT NULL DEFAULT '',
				user_email TEXT NOT NULL,
				day TEXT NOT NULL,
				input_tokens INTEGER NOT NULL DEFAULT 0,
			output_tokens INTEGER NOT NULL DEFAULT 0,
			cached_input_tokens INTEGER NOT NULL DEFAULT 0,
			cache_write_tokens INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (tenant_id, user_email, day)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_user_usage_daily_tenant_day ON user_usage_daily(tenant_id, day);`,

		`CREATE TABLE IF NOT EXISTS llm_usage_records (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			user_id TEXT NOT NULL DEFAULT '',
			email TEXT NOT NULL DEFAULT '',
			provider_id TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			service_group_id TEXT NOT NULL DEFAULT '',
			workload_class TEXT NOT NULL DEFAULT '',
			class_source TEXT NOT NULL DEFAULT '',
			request_preview TEXT NOT NULL DEFAULT '',
			input_tokens INTEGER NOT NULL DEFAULT 0,
			output_tokens INTEGER NOT NULL DEFAULT 0,
			total_tokens INTEGER NOT NULL DEFAULT 0,
			credits_deducted REAL NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_llm_usage_group_class_time ON llm_usage_records(service_group_id, workload_class, created_at);`,
		`CREATE INDEX IF NOT EXISTS idx_llm_usage_tenant_group_class_time ON llm_usage_records(tenant_id, service_group_id, workload_class, created_at, id);`,

		// Immutable, request-idempotent audit ledger for LLM credit settlement.
		// Grants/balances are still maintained by the compatible registry during
		// the staged migration, but each financial outcome is independently
		// durable and queryable without parsing that mutable document.
		`CREATE TABLE IF NOT EXISTS llm_billing_ledger (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			request_id TEXT NOT NULL,
			user_id TEXT NOT NULL DEFAULT '',
			email TEXT NOT NULL DEFAULT '',
			provider_id TEXT NOT NULL DEFAULT '',
			service_group_ids_json TEXT NOT NULL DEFAULT '[]',
			input_tokens INTEGER NOT NULL DEFAULT 0,
			output_tokens INTEGER NOT NULL DEFAULT 0,
			requested_microcredits INTEGER NOT NULL DEFAULT 0,
			deducted_microcredits INTEGER NOT NULL DEFAULT 0,
			provider_multiplier REAL NOT NULL DEFAULT 1,
			billing_group_multiplier REAL NOT NULL DEFAULT 1,
			pricing_json TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			PRIMARY KEY (tenant_id, request_id)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_llm_billing_ledger_tenant_created_at ON llm_billing_ledger(tenant_id, created_at DESC);`,

		// Transactional outbox for billing state transitions (design §6.5).
		// Events are written in the same transaction as the ledger settlement
		// they describe; asynchronous reports, notifications and cross-layer
		// reconciliation may only consume this queue. The unique key makes
		// consumer-side idempotency enforceable at the storage layer.
		`CREATE TABLE IF NOT EXISTS llm_billing_outbox (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			request_id TEXT NOT NULL,
			event_type TEXT NOT NULL,
			payload_json TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL,
			consumed_at TEXT,
			UNIQUE (tenant_id, request_id, event_type)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_llm_billing_outbox_pending ON llm_billing_outbox(tenant_id, created_at) WHERE consumed_at IS NULL;`,

		// Usage reports used to live as one multi-megabyte JSON document in
		// system_settings. The rows below replace that document: every counter
		// becomes a column, every (day, scope, entity, hour) bucket becomes a
		// row, and a flush only rewrites the days it actually carries.
		`CREATE TABLE IF NOT EXISTS llm_usage_report_entries (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			day TEXT NOT NULL,
			scope TEXT NOT NULL,
			entity_key TEXT NOT NULL DEFAULT '',
			hour INTEGER NOT NULL,
			input_tokens INTEGER NOT NULL DEFAULT 0,
			output_tokens INTEGER NOT NULL DEFAULT 0,
			total_tokens INTEGER NOT NULL DEFAULT 0,
			cached_input_tokens INTEGER NOT NULL DEFAULT 0,
			cache_write_tokens INTEGER NOT NULL DEFAULT 0,
			usage_anomaly_count INTEGER NOT NULL DEFAULT 0,
			input_cost_rmb REAL NOT NULL DEFAULT 0,
			output_cost_rmb REAL NOT NULL DEFAULT 0,
			cache_read_cost_rmb REAL NOT NULL DEFAULT 0,
			cache_write_cost_rmb REAL NOT NULL DEFAULT 0,
			total_cost_rmb REAL NOT NULL DEFAULT 0,
			legacy_total_cost_rmb REAL NOT NULL DEFAULT 0,
			rmb_priced_input_tokens INTEGER NOT NULL DEFAULT 0,
			rmb_priced_output_tokens INTEGER NOT NULL DEFAULT 0,
			priced_normal_input_tokens INTEGER NOT NULL DEFAULT 0,
			priced_cache_read_tokens INTEGER NOT NULL DEFAULT 0,
			priced_cache_write_tokens INTEGER NOT NULL DEFAULT 0,
			priced_output_tokens INTEGER NOT NULL DEFAULT 0,
			rmb_priced_credits REAL NOT NULL DEFAULT 0,
			rmb_priced_requests INTEGER NOT NULL DEFAULT 0,
			rmb_pricing_snapshot_requests INTEGER NOT NULL DEFAULT 0,
			requests INTEGER NOT NULL DEFAULT 0,
			cached_requests INTEGER NOT NULL DEFAULT 0,
			credits REAL NOT NULL DEFAULT 0,
			credit_input_component REAL NOT NULL DEFAULT 0,
			credit_normal_input_component REAL NOT NULL DEFAULT 0,
			credit_cache_read_component REAL NOT NULL DEFAULT 0,
			credit_cache_write_component REAL NOT NULL DEFAULT 0,
			credit_output_component REAL NOT NULL DEFAULT 0,
			credit_minimum_adjustment REAL NOT NULL DEFAULT 0,
			credit_rounding_adjustment REAL NOT NULL DEFAULT 0,
			credit_unitemized_component REAL NOT NULL DEFAULT 0,
			unitemized_requests INTEGER NOT NULL DEFAULT 0,
			unitemized_input_tokens INTEGER NOT NULL DEFAULT 0,
			unitemized_cached_input_tokens INTEGER NOT NULL DEFAULT 0,
			unitemized_cache_write_tokens INTEGER NOT NULL DEFAULT 0,
			unitemized_output_tokens INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (tenant_id, day, scope, entity_key, hour)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_llm_usage_report_entries_scope ON llm_usage_report_entries(tenant_id, scope, entity_key, day);`,
		// The two counter maps add up per source key, so they are rows with a
		// value column instead of a JSON object.
		`CREATE TABLE IF NOT EXISTS llm_usage_report_sources (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			day TEXT NOT NULL,
			scope TEXT NOT NULL,
			entity_key TEXT NOT NULL DEFAULT '',
			hour INTEGER NOT NULL,
			kind TEXT NOT NULL,
			source_key TEXT NOT NULL,
			value INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (tenant_id, day, scope, entity_key, hour, kind, source_key)
		);`,
		// The provider facts are sets: the same tuple is stored once.
		`CREATE TABLE IF NOT EXISTS llm_usage_report_provider_multipliers (
			id INTEGER PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			day TEXT NOT NULL,
			scope TEXT NOT NULL,
			entity_key TEXT NOT NULL DEFAULT '',
			hour INTEGER NOT NULL,
			provider_id TEXT NOT NULL,
			provider_name TEXT NOT NULL DEFAULT '',
			multiplier REAL NOT NULL,
			multiplier_source TEXT NOT NULL
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_llm_usage_report_provider_multipliers_key ON llm_usage_report_provider_multipliers(tenant_id, day, scope, entity_key, hour, provider_id, multiplier, multiplier_source);`,
		`CREATE TABLE IF NOT EXISTS llm_usage_report_provider_pricing (
			id INTEGER PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			day TEXT NOT NULL,
			scope TEXT NOT NULL,
			entity_key TEXT NOT NULL DEFAULT '',
			hour INTEGER NOT NULL,
			provider_id TEXT NOT NULL,
			provider_name TEXT NOT NULL DEFAULT '',
			input_credits_per_10k REAL NOT NULL DEFAULT 0,
			output_credits_per_10k REAL NOT NULL DEFAULT 0,
			cache_read_credits_per_10k REAL NOT NULL DEFAULT 0,
			cache_write_credits_per_10k REAL NOT NULL DEFAULT 0,
			input_rmb_per_10k REAL NOT NULL DEFAULT 0,
			output_rmb_per_10k REAL NOT NULL DEFAULT 0,
			cache_read_rmb_per_10k REAL NOT NULL DEFAULT 0,
			cache_write_rmb_per_10k REAL NOT NULL DEFAULT 0
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_llm_usage_report_provider_pricing_key ON llm_usage_report_provider_pricing(tenant_id, day, scope, entity_key, hour, provider_id, input_credits_per_10k, output_credits_per_10k, cache_read_credits_per_10k, cache_write_credits_per_10k, input_rmb_per_10k, output_rmb_per_10k, cache_read_rmb_per_10k, cache_write_rmb_per_10k);`,
		`CREATE INDEX IF NOT EXISTS idx_llm_usage_report_sources_scope ON llm_usage_report_sources(tenant_id, scope, hour);`,
		// The import marker makes the migration from the legacy JSON document
		// idempotent: a tenant that was imported is never imported twice.
		`CREATE TABLE IF NOT EXISTS llm_usage_report_imports (
			tenant_id TEXT PRIMARY KEY,
			source_key TEXT NOT NULL DEFAULT '',
			source_bytes INTEGER NOT NULL DEFAULT 0,
			imported_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS llm_service_grants (
	seq INTEGER PRIMARY KEY,
	tenant_id TEXT NOT NULL,
	grant_id TEXT NOT NULL DEFAULT '',
	user_id TEXT NOT NULL DEFAULT '',
	email TEXT NOT NULL DEFAULT '',
	billing_timezone TEXT NOT NULL DEFAULT '',
	service_group_id TEXT NOT NULL DEFAULT '',
	source TEXT NOT NULL DEFAULT '',
	card_id TEXT NOT NULL DEFAULT '',
	starts_at TEXT NOT NULL DEFAULT '',
	expires_at TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT '',
	permanent INTEGER NOT NULL DEFAULT 0,
	rolling_five_hour INTEGER NOT NULL DEFAULT 0,
	anchored_five_hour INTEGER NOT NULL DEFAULT 0,
	credits_total REAL NOT NULL DEFAULT 0,
	credits_used REAL NOT NULL DEFAULT 0,
	frozen INTEGER NOT NULL DEFAULT 0,
	limit_five_hour REAL NOT NULL DEFAULT 0,
	limit_daily REAL NOT NULL DEFAULT 0,
	limit_weekly REAL NOT NULL DEFAULT 0,
	limit_monthly REAL NOT NULL DEFAULT 0,
	usage_five_hour_start TEXT NOT NULL DEFAULT '',
	usage_five_hour_used REAL NOT NULL DEFAULT 0,
	usage_daily_start TEXT NOT NULL DEFAULT '',
	usage_daily_used REAL NOT NULL DEFAULT 0,
	usage_weekly_start TEXT NOT NULL DEFAULT '',
	usage_weekly_used REAL NOT NULL DEFAULT 0,
	usage_monthly_start TEXT NOT NULL DEFAULT '',
	usage_monthly_used REAL NOT NULL DEFAULT 0
);`,
		`CREATE INDEX IF NOT EXISTS idx_llm_service_grants_tenant ON llm_service_grants(tenant_id, seq);`,
		`CREATE TABLE IF NOT EXISTS llm_service_grant_usage_events (
	tenant_id TEXT NOT NULL,
	grant_seq INTEGER NOT NULL,
	seq INTEGER NOT NULL,
	occurred_at TEXT NOT NULL DEFAULT '',
	credits_used REAL NOT NULL DEFAULT 0,
	PRIMARY KEY (tenant_id, grant_seq, seq)
);`,
		`CREATE TABLE IF NOT EXISTS llm_service_billing_reservations (
	seq INTEGER PRIMARY KEY,
	tenant_id TEXT NOT NULL,
	request_id TEXT NOT NULL DEFAULT '',
	user_id TEXT NOT NULL DEFAULT '',
	email TEXT NOT NULL DEFAULT '',
	service_group_ids TEXT NOT NULL DEFAULT '[]',
	credits REAL NOT NULL DEFAULT 0,
	provider_id TEXT NOT NULL DEFAULT '',
	provider_multiplier REAL NOT NULL DEFAULT 0,
	billing_group_multiplier REAL NOT NULL DEFAULT 0,
	sent_at TEXT NOT NULL DEFAULT '',
	expires_at TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT ''
);`,
		`CREATE INDEX IF NOT EXISTS idx_llm_service_billing_reservations_tenant ON llm_service_billing_reservations(tenant_id, seq);`,
		// Hot-path lookups by request id, user, and sent-but-unsettled scans.
		// The request index is intentionally not UNIQUE: legacy databases may
		// carry duplicate active holds, and a failing migration must not block
		// startup; uniqueness is enforced by the narrow repository transaction
		// once llm_billing_row_mode is enabled.
		`CREATE INDEX IF NOT EXISTS idx_llm_service_billing_reservations_request_lower ON llm_service_billing_reservations(tenant_id, lower(request_id));`,
		`CREATE INDEX IF NOT EXISTS idx_llm_service_billing_reservations_user ON llm_service_billing_reservations(tenant_id, email, status, expires_at);`,
		`CREATE INDEX IF NOT EXISTS idx_llm_service_billing_reservations_sent ON llm_service_billing_reservations(tenant_id, sent_at, status) WHERE sent_at <> '' AND status = '';`,
		`CREATE INDEX IF NOT EXISTS idx_llm_service_grants_tenant_email ON llm_service_grants(tenant_id, email);`,
		`CREATE INDEX IF NOT EXISTS idx_llm_service_grants_tenant_user ON llm_service_grants(tenant_id, user_id);`,
		`CREATE TABLE IF NOT EXISTS llm_service_billing_ledger (
	seq INTEGER PRIMARY KEY,
	tenant_id TEXT NOT NULL,
	request_id TEXT NOT NULL DEFAULT '',
	user_id TEXT NOT NULL DEFAULT '',
	email TEXT NOT NULL DEFAULT '',
	provider_id TEXT NOT NULL DEFAULT '',
	service_group_ids TEXT NOT NULL DEFAULT '[]',
	input_tokens INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	cached_input_tokens INTEGER NOT NULL DEFAULT 0,
	cache_write_tokens INTEGER NOT NULL DEFAULT 0,
	requested_credits REAL NOT NULL DEFAULT 0,
	deducted_credits REAL NOT NULL DEFAULT 0,
	normal_input_credits REAL NOT NULL DEFAULT 0,
	cache_read_credits REAL NOT NULL DEFAULT 0,
	cache_write_credits REAL NOT NULL DEFAULT 0,
	output_credits REAL NOT NULL DEFAULT 0,
	normal_input_cost_rmb REAL NOT NULL DEFAULT 0,
	cache_read_cost_rmb REAL NOT NULL DEFAULT 0,
	cache_write_cost_rmb REAL NOT NULL DEFAULT 0,
	output_cost_rmb REAL NOT NULL DEFAULT 0,
	pricing_source TEXT NOT NULL DEFAULT '',
	requested_microcredits INTEGER NOT NULL DEFAULT 0,
	deducted_microcredits INTEGER NOT NULL DEFAULT 0,
	provider_multiplier REAL NOT NULL DEFAULT 0,
	billing_group_multiplier REAL NOT NULL DEFAULT 0,
	pricing_json TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT ''
);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_llm_service_billing_ledger_request ON llm_service_billing_ledger(tenant_id, request_id);`,
		// The settlement-entry lookup compares the request id case-insensitively,
		// so the unique index above (BINARY collation) cannot serve it. Without
		// this expression index every point lookup scans the tenant's whole
		// ledger window, and the token-bank path does one lookup per request.
		`CREATE INDEX IF NOT EXISTS idx_llm_service_billing_ledger_request_lower ON llm_service_billing_ledger(tenant_id, lower(request_id));`,
		`CREATE TABLE IF NOT EXISTS llm_service_registry_imports (
	tenant_id TEXT NOT NULL,
	settings_key TEXT NOT NULL,
	imported_at TEXT NOT NULL,
	grants INTEGER NOT NULL DEFAULT 0,
	reservations INTEGER NOT NULL DEFAULT 0,
	ledger INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (tenant_id, settings_key)
);`,
		`CREATE TABLE IF NOT EXISTS viewer_tokens (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			token_hash TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			created_at TEXT NOT NULL,
			revoked_at TEXT
		);`,

		`CREATE TABLE IF NOT EXISTS login_tokens (
			id TEXT PRIMARY KEY,
			email TEXT NOT NULL,
			token_hash TEXT NOT NULL UNIQUE,
			purpose TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			consumed_at TEXT,
			created_at TEXT NOT NULL
		);`,

		`CREATE TABLE IF NOT EXISTS audit_logs (
			id TEXT PRIMARY KEY,
			user_id TEXT,
			machine_id TEXT,
			session_id TEXT,
			event_type TEXT NOT NULL,
			payload_json TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL
		);`,

		`CREATE TABLE IF NOT EXISTS admin_audit_logs (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT '',
			admin_user_id TEXT NOT NULL,
			action TEXT NOT NULL,
			payload_json TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL
		);`,

		`CREATE TABLE IF NOT EXISTS failure_event_logs (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			category TEXT NOT NULL,
			event_code TEXT NOT NULL,
			message TEXT NOT NULL,
			entity_id TEXT NOT NULL DEFAULT '',
			email TEXT NOT NULL DEFAULT '',
			client_ip TEXT NOT NULL DEFAULT '',
			details_json TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_admin_audit_logs_tenant_created_at ON admin_audit_logs(tenant_id, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_failure_event_logs_created_at ON failure_event_logs(created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_failure_event_logs_category_created_at ON failure_event_logs(category, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_failure_event_logs_tenant_created_at ON failure_event_logs(tenant_id, created_at DESC);`,

		`CREATE TABLE IF NOT EXISTS knowledge_shares (
				knowledge_id TEXT PRIMARY KEY,
				tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
				owner_user_id TEXT NOT NULL DEFAULT '',
				owner_user_email TEXT NOT NULL DEFAULT '',
				title TEXT NOT NULL DEFAULT '',
				description TEXT NOT NULL DEFAULT '',
				visibility_scope TEXT NOT NULL DEFAULT 'private',
				visibility_users_json TEXT NOT NULL DEFAULT '[]',
				source_summary_json TEXT NOT NULL DEFAULT '{}',
				share_url TEXT NOT NULL DEFAULT '',
				hub_id TEXT NOT NULL DEFAULT '',
				storage_ref TEXT NOT NULL DEFAULT '',
				status TEXT NOT NULL DEFAULT 'active',
				view_count INTEGER NOT NULL DEFAULT 0,
				import_count INTEGER NOT NULL DEFAULT 0,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL,
				published_at TEXT NOT NULL,
				forced_deleted_by TEXT NOT NULL DEFAULT '',
				forced_deleted_reason TEXT NOT NULL DEFAULT '',
				forced_deleted_at TEXT
			);`,
		`CREATE INDEX IF NOT EXISTS idx_knowledge_shares_tenant_published ON knowledge_shares(tenant_id, published_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_knowledge_shares_owner_published ON knowledge_shares(owner_user_email, published_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_knowledge_shares_expires_at ON knowledge_shares(expires_at);`,
		`CREATE INDEX IF NOT EXISTS idx_knowledge_shares_view_count ON knowledge_shares(view_count DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_knowledge_shares_import_count ON knowledge_shares(import_count DESC);`,

		// Enterprise digital asset libraries (tenant-owned knowledge).
		`CREATE TABLE IF NOT EXISTS digital_asset_libraries (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL,
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'active',
			sync_enabled INTEGER NOT NULL DEFAULT 1,
			acl_mode TEXT NOT NULL DEFAULT 'all_members',
			acl_departments_json TEXT NOT NULL DEFAULT '[]',
			acl_users_json TEXT NOT NULL DEFAULT '[]',
			content_rev INTEGER NOT NULL DEFAULT 0,
			content_hash TEXT NOT NULL DEFAULT '',
			store_path TEXT NOT NULL DEFAULT '',
			source_count INTEGER NOT NULL DEFAULT 0,
			card_count INTEGER NOT NULL DEFAULT 0,
			byte_size INTEGER NOT NULL DEFAULT 0,
			library_kind TEXT NOT NULL DEFAULT 'business',
			accepts_submissions INTEGER NOT NULL DEFAULT 1,
			created_by TEXT NOT NULL DEFAULT '',
			updated_by TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			deleted_at TEXT
		);`,
		`CREATE INDEX IF NOT EXISTS idx_dal_tenant ON digital_asset_libraries(tenant_id, status, updated_at DESC);`,
		`CREATE TABLE IF NOT EXISTS digital_asset_changelog (
			tenant_id TEXT NOT NULL,
			library_id TEXT NOT NULL,
			rev INTEGER NOT NULL,
			op TEXT NOT NULL,
			package_status TEXT NOT NULL DEFAULT 'pending',
			package_ref TEXT NOT NULL DEFAULT '',
			package_sha256 TEXT NOT NULL DEFAULT '',
			package_bytes INTEGER NOT NULL DEFAULT 0,
			payload_json TEXT NOT NULL DEFAULT '{}',
			content_hash TEXT NOT NULL DEFAULT '',
			error_message TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			ready_at TEXT,
			PRIMARY KEY (tenant_id, library_id, rev)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_dac_lib_status ON digital_asset_changelog(tenant_id, library_id, package_status, rev);`,
		`CREATE TABLE IF NOT EXISTS digital_asset_import_jobs (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL,
			library_id TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL,
			status TEXT NOT NULL,
			progress_json TEXT NOT NULL DEFAULT '{}',
			error_message TEXT NOT NULL DEFAULT '',
			created_by TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_daij_tenant_status ON digital_asset_import_jobs(tenant_id, status, updated_at DESC);`,
		`CREATE TABLE IF NOT EXISTS digital_asset_sync_cursors (
			tenant_id TEXT NOT NULL,
			library_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			device_id TEXT NOT NULL,
			last_rev INTEGER NOT NULL DEFAULT 0,
			last_sync_at TEXT NOT NULL,
			last_status TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, library_id, user_id, device_id)
		);`,

		`CREATE TABLE IF NOT EXISTS invitation_codes (
				id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			code TEXT NOT NULL UNIQUE,
			status TEXT NOT NULL DEFAULT 'unused',
			used_by_email TEXT NOT NULL DEFAULT '',
			used_at DATETIME,
			validity_days INTEGER NOT NULL DEFAULT 0,
			exported INTEGER NOT NULL DEFAULT 0,
			vip INTEGER NOT NULL DEFAULT 0,
			llm_service_group_id TEXT NOT NULL DEFAULT '',
			llm_grant_duration_days INTEGER NOT NULL DEFAULT 0,
			llm_grant_credits REAL NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL
		);`,

		`CREATE INDEX IF NOT EXISTS idx_invitation_codes_code ON invitation_codes(code);`,
		`CREATE INDEX IF NOT EXISTS idx_invitation_codes_status ON invitation_codes(status);`,

		`CREATE TABLE IF NOT EXISTS gossip_posts (
			id TEXT PRIMARY KEY,
			machine_id TEXT NOT NULL,
			user_email TEXT NOT NULL DEFAULT '',
			nickname TEXT NOT NULL,
			content TEXT NOT NULL,
			category TEXT NOT NULL DEFAULT 'owner',
			score INTEGER NOT NULL DEFAULT 0,
			votes INTEGER NOT NULL DEFAULT 0,
			locked INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL
		);`,

		`CREATE TABLE IF NOT EXISTS gossip_comments (
			id TEXT PRIMARY KEY,
			post_id TEXT NOT NULL,
			machine_id TEXT NOT NULL,
			user_email TEXT NOT NULL DEFAULT '',
			nickname TEXT NOT NULL,
			content TEXT NOT NULL,
			rating INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL
		);`,

		`CREATE INDEX IF NOT EXISTS idx_gossip_comments_post_id ON gossip_comments(post_id);`,

		`CREATE TABLE IF NOT EXISTS content_audit_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			timestamp DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			user_id TEXT NOT NULL,
			platform TEXT NOT NULL,
			content_type TEXT NOT NULL,
			summary TEXT NOT NULL,
			return_code INTEGER NOT NULL,
			duration_ms INTEGER NOT NULL,
			message TEXT,
			content_hash TEXT
		);`,

		`CREATE INDEX IF NOT EXISTS idx_content_audit_logs_timestamp ON content_audit_logs(timestamp);`,
		`CREATE INDEX IF NOT EXISTS idx_content_audit_logs_tenant_timestamp ON content_audit_logs(tenant_id, timestamp);`,
		`CREATE INDEX IF NOT EXISTS idx_content_audit_logs_user_id ON content_audit_logs(user_id);`,
		`CREATE INDEX IF NOT EXISTS idx_content_audit_logs_return_code ON content_audit_logs(return_code);`,

		`CREATE TABLE IF NOT EXISTS email_invites (
			id TEXT PRIMARY KEY,
			email TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'viewer',
			status TEXT NOT NULL DEFAULT 'pending',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,

		`CREATE TABLE IF NOT EXISTS user_referral_codes (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL,
			inviter_user_id TEXT NOT NULL,
			code_hash TEXT NOT NULL,
			encrypted_code TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			created_at TEXT NOT NULL,
			rotated_at TEXT,
			UNIQUE(tenant_id, inviter_user_id, status),
			UNIQUE(tenant_id, code_hash)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_user_referral_codes_lookup ON user_referral_codes(tenant_id, code_hash, status);`,
		`CREATE INDEX IF NOT EXISTS idx_user_referral_codes_active_inviter ON user_referral_codes(tenant_id, inviter_user_id) WHERE status = 'active';`,
		`CREATE TABLE IF NOT EXISTS user_referrals (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL,
			referral_code_id TEXT NOT NULL,
			inviter_user_id TEXT NOT NULL,
			invitee_user_id TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'attributed',
			registered_at TEXT NOT NULL,
			service_group_id TEXT NOT NULL DEFAULT '',
			inviter_credits REAL NOT NULL DEFAULT 0,
			invitee_credits REAL NOT NULL DEFAULT 0,
			duration_days INTEGER NOT NULL DEFAULT 30,
			inviter_grant_id TEXT NOT NULL DEFAULT '',
			invitee_grant_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			UNIQUE(tenant_id, invitee_user_id)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_user_referrals_inviter ON user_referrals(tenant_id, inviter_user_id, registered_at DESC);`,
		`CREATE TABLE IF NOT EXISTS user_referral_daily_metrics (
			tenant_id TEXT NOT NULL,
			metric_date TEXT NOT NULL,
			event TEXT NOT NULL,
			count INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (tenant_id, metric_date, event)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_user_referral_daily_metrics_tenant_date ON user_referral_daily_metrics(tenant_id, metric_date DESC);`,
		`CREATE TABLE IF NOT EXISTS user_referral_reward_metric_events (
			tenant_id TEXT NOT NULL,
			event_key TEXT NOT NULL,
			event TEXT NOT NULL,
			occurred_at TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (tenant_id, event_key, event)
		);`,
		`CREATE TABLE IF NOT EXISTS user_referral_registration_idempotency (
			tenant_id TEXT NOT NULL,
			key_hash TEXT NOT NULL,
			fingerprint TEXT NOT NULL,
			status INTEGER NOT NULL,
			payload BLOB NOT NULL,
			expires_at TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (tenant_id, key_hash)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_user_referral_registration_idempotency_expiry ON user_referral_registration_idempotency(expires_at);`,
		`CREATE TABLE IF NOT EXISTS user_referral_registration_sessions (
			tenant_id TEXT NOT NULL,
			token_hash TEXT NOT NULL,
			code_hash TEXT NOT NULL,
			config_epoch TEXT NOT NULL DEFAULT '',
			user_agent_hash TEXT NOT NULL,
			invitee_user_id TEXT NOT NULL DEFAULT '',
			referral_id TEXT NOT NULL DEFAULT '',
			completed_at TEXT,
			expires_at TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (tenant_id, token_hash)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_user_referral_registration_sessions_expiry ON user_referral_registration_sessions(expires_at);`,
		`CREATE TABLE IF NOT EXISTS user_referral_identity_reservations (
			tenant_id TEXT NOT NULL,
			identity_hash TEXT NOT NULL,
			code_hash TEXT NOT NULL,
			session_hash TEXT NOT NULL,
			reserved_at TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			PRIMARY KEY (tenant_id, identity_hash)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_user_referral_identity_reservations_expiry ON user_referral_identity_reservations(expires_at);`,
		`CREATE TABLE IF NOT EXISTS user_referral_handoffs (
			token_hash TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL,
			code_hash TEXT NOT NULL,
			referral_code_id TEXT NOT NULL,
			inviter_user_id TEXT NOT NULL,
			invitee_user_id TEXT NOT NULL DEFAULT '',
			config_epoch TEXT NOT NULL,
			service_group_id TEXT NOT NULL DEFAULT '',
			inviter_credits REAL NOT NULL DEFAULT 0,
			invitee_credits REAL NOT NULL DEFAULT 0,
			duration_days INTEGER NOT NULL DEFAULT 30,
			expires_at TEXT NOT NULL,
			used_at TEXT,
			created_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_user_referral_handoffs_expiry ON user_referral_handoffs(expires_at);`,
		`CREATE TABLE IF NOT EXISTS user_referral_status_history (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL,
			referral_id TEXT NOT NULL,
			from_status TEXT NOT NULL DEFAULT '',
			to_status TEXT NOT NULL,
			reason TEXT NOT NULL DEFAULT '',
			actor_user_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_user_referral_status_history_referral ON user_referral_status_history(tenant_id, referral_id, created_at DESC);`,

		`CREATE TABLE IF NOT EXISTS llm_prompt_cache (
			cache_key TEXT PRIMARY KEY,
			provider_id TEXT NOT NULL,
			model TEXT NOT NULL,
			kind TEXT NOT NULL DEFAULT 'metadata',
			input_hash TEXT NOT NULL,
			payload BLOB,
			payload_bytes INTEGER NOT NULL DEFAULT 0,
			cached_input_tokens INTEGER NOT NULL DEFAULT 0,
			cache_write_tokens INTEGER NOT NULL DEFAULT 0,
			hit_count INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			accessed_at TEXT NOT NULL,
			expires_at TEXT
		);`,
		`CREATE INDEX IF NOT EXISTS idx_llm_prompt_cache_expires_at ON llm_prompt_cache(expires_at);`,
		`CREATE INDEX IF NOT EXISTS idx_llm_prompt_cache_accessed_at ON llm_prompt_cache(accessed_at);`,
		`CREATE INDEX IF NOT EXISTS idx_llm_prompt_cache_provider_model ON llm_prompt_cache(provider_id, model);`,

		`CREATE TABLE IF NOT EXISTS user_data_migration_exports (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			user_id TEXT NOT NULL,
			source_machine_id TEXT NOT NULL,
			source_machine_name TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			encrypted_size INTEGER NOT NULL DEFAULT 0,
			encrypted_sha256 TEXT NOT NULL DEFAULT '',
			chunk_size INTEGER NOT NULL DEFAULT 0,
			chunk_count INTEGER NOT NULL DEFAULT 0,
			claimed_by_machine_id TEXT NOT NULL DEFAULT '',
			claimed_at TEXT,
			claim_expires_at TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			imported_at TEXT,
			deleted_at TEXT
		);`,
		`CREATE INDEX IF NOT EXISTS idx_user_data_migration_exports_owner ON user_data_migration_exports(tenant_id, user_id, status, updated_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_user_data_migration_exports_source ON user_data_migration_exports(tenant_id, user_id, source_machine_id);`,

		`CREATE TABLE IF NOT EXISTS user_data_migration_chunks (
			export_id TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			user_id TEXT NOT NULL,
			chunk_index INTEGER NOT NULL,
			size INTEGER NOT NULL DEFAULT 0,
			sha256 TEXT NOT NULL DEFAULT '',
			uploaded_at TEXT NOT NULL,
			PRIMARY KEY (export_id, chunk_index)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_user_data_migration_chunks_owner ON user_data_migration_chunks(tenant_id, user_id, export_id);`,

		`CREATE TABLE IF NOT EXISTS understanding_sessions (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			intent_json TEXT NOT NULL DEFAULT '{}',
			rounds_json TEXT NOT NULL DEFAULT '[]',
			state TEXT NOT NULL DEFAULT 'active',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_understanding_sessions_user_state ON understanding_sessions(user_id, state);`,

		`CREATE TABLE IF NOT EXISTS workflow_states (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			user_id TEXT NOT NULL,
			type TEXT NOT NULL,
			template_type TEXT NOT NULL,
			intent_json TEXT NOT NULL DEFAULT '{}',
			current_phase TEXT NOT NULL DEFAULT '',
			phase_outputs_json TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_workflow_states_user ON workflow_states(user_id);`,
		`CREATE INDEX IF NOT EXISTS idx_workflow_states_tenant_user ON workflow_states(tenant_id, user_id);`,

		`CREATE TABLE IF NOT EXISTS a2a_group_profiles (
			tenant_id TEXT NOT NULL,
			agent_id TEXT NOT NULL,
			display_name TEXT NOT NULL DEFAULT '',
			discoverable INTEGER NOT NULL DEFAULT 0,
			available INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL,
			profile_json TEXT NOT NULL,
			PRIMARY KEY (tenant_id, agent_id)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_a2a_group_profiles_active ON a2a_group_profiles(tenant_id, discoverable, available, updated_at DESC);`,

		`CREATE TABLE IF NOT EXISTS a2a_group_sessions (
			tenant_id TEXT NOT NULL,
			session_id TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT '',
			topic TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			session_json TEXT NOT NULL,
			PRIMARY KEY (tenant_id, session_id)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_a2a_group_sessions_updated ON a2a_group_sessions(tenant_id, updated_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_a2a_group_sessions_status ON a2a_group_sessions(tenant_id, status, updated_at DESC);`,

		`CREATE TABLE IF NOT EXISTS a2a_group_invites (
			tenant_id TEXT NOT NULL,
			invite_id TEXT NOT NULL,
			session_id TEXT NOT NULL,
			to_id TEXT NOT NULL DEFAULT '',
			from_id TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'pending',
			created_at TEXT NOT NULL,
			responded_at TEXT NOT NULL DEFAULT '',
			invite_json TEXT NOT NULL,
			PRIMARY KEY (tenant_id, invite_id)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_a2a_group_invites_to_status ON a2a_group_invites(tenant_id, to_id, status, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_a2a_group_invites_from_status ON a2a_group_invites(tenant_id, from_id, status, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_a2a_group_invites_session ON a2a_group_invites(tenant_id, session_id);`,

		`CREATE TABLE IF NOT EXISTS capabilities (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			id TEXT PRIMARY KEY,
			capability_type TEXT NOT NULL,
			publisher TEXT NOT NULL,
			capability_id TEXT NOT NULL,
			display_name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL,
			managed_by TEXT NOT NULL,
			status TEXT NOT NULL,
			relation_to_origin TEXT NOT NULL DEFAULT '',
			global_key TEXT NOT NULL,
			current_version_key TEXT NOT NULL DEFAULT '',
			origin_key TEXT NOT NULL DEFAULT '',
			origin_json TEXT NOT NULL DEFAULT '{}',
			provenance_json TEXT NOT NULL DEFAULT '{}',
			metadata_json TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_capabilities_global_key ON capabilities(tenant_id, global_key);`,
		`CREATE INDEX IF NOT EXISTS idx_capabilities_type_status ON capabilities(tenant_id, capability_type, status);`,
		`CREATE INDEX IF NOT EXISTS idx_capabilities_origin_key ON capabilities(tenant_id, origin_key);`,

		`CREATE TABLE IF NOT EXISTS capability_versions (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			id TEXT PRIMARY KEY,
			capability_ref TEXT NOT NULL,
			version TEXT NOT NULL,
			version_key TEXT NOT NULL,
			package_url TEXT NOT NULL DEFAULT '',
			package_checksum TEXT NOT NULL DEFAULT '',
			package_signature TEXT NOT NULL DEFAULT '',
			approved_permissions TEXT NOT NULL DEFAULT '[]',
			package_zip BLOB,
			manifest_json TEXT NOT NULL DEFAULT '{}',
			type_config_json TEXT NOT NULL DEFAULT '{}',
			permissions_json TEXT NOT NULL DEFAULT '{}',
			pricing_json TEXT NOT NULL DEFAULT '{}',
			license_json TEXT NOT NULL DEFAULT '{}',
			compatibility_json TEXT NOT NULL DEFAULT '{}',
			status TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_capability_versions_key ON capability_versions(tenant_id, version_key);`,
		`CREATE INDEX IF NOT EXISTS idx_capability_versions_capability_ref ON capability_versions(tenant_id, capability_ref);`,
		`CREATE TABLE IF NOT EXISTS capability_version_packages (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			version_id TEXT NOT NULL,
			package_zip BLOB NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (tenant_id, version_id)
		);`,
		`CREATE TABLE IF NOT EXISTS capability_suite_audit_events (tenant_id TEXT NOT NULL, id TEXT PRIMARY KEY, suite_id TEXT NOT NULL, member_skill_ids TEXT NOT NULL DEFAULT '[]', event_type TEXT NOT NULL, actor_id TEXT NOT NULL DEFAULT '', purchase_id TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_cap_suite_audit ON capability_suite_audit_events(tenant_id, suite_id, created_at DESC);`,

		`CREATE TABLE IF NOT EXISTS capability_acquisition_requests (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			id TEXT PRIMARY KEY,
			requester_user_id TEXT NOT NULL,
			capability_type TEXT NOT NULL,
			source TEXT NOT NULL,
			source_capability_key TEXT NOT NULL,
			source_version_key TEXT NOT NULL DEFAULT '',
			request_kind TEXT NOT NULL,
			status TEXT NOT NULL,
			reason TEXT NOT NULL DEFAULT '',
			price_json TEXT NOT NULL DEFAULT '{}',
			license_json TEXT NOT NULL DEFAULT '{}',
			hub_customer_id TEXT NOT NULL DEFAULT '',
			approval_json TEXT NOT NULL DEFAULT '{}',
			purchase_json TEXT NOT NULL DEFAULT '{}',
			result_capability_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_acquisition_status ON capability_acquisition_requests(tenant_id, status);`,

		`CREATE TABLE IF NOT EXISTS capability_licenses (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			id TEXT PRIMARY KEY,
			capability_ref TEXT NOT NULL,
			source TEXT NOT NULL,
			source_license_id TEXT NOT NULL DEFAULT '',
			license_type TEXT NOT NULL,
			scope TEXT NOT NULL,
			seats_total INTEGER NOT NULL DEFAULT 0,
			seats_used INTEGER NOT NULL DEFAULT 0,
			usage_quota INTEGER NOT NULL DEFAULT 0,
			expires_at TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			raw_json TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,

		`CREATE TABLE IF NOT EXISTS managed_capability_deployments (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			id TEXT PRIMARY KEY,
			capability_ref TEXT NOT NULL,
			capability_version_key TEXT NOT NULL DEFAULT '',
			scope_json TEXT NOT NULL DEFAULT '{}',
			deployment_policy TEXT NOT NULL DEFAULT 'required',
			reinstall_if_removed INTEGER NOT NULL DEFAULT 1,
			retry_interval_minutes INTEGER NOT NULL DEFAULT 60,
			enabled INTEGER NOT NULL DEFAULT 1,
			created_by TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_managed_capability_deployments_enabled ON managed_capability_deployments(tenant_id, enabled);`,

		`CREATE TABLE IF NOT EXISTS recommended_capabilities (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			id TEXT PRIMARY KEY,
			capability_ref TEXT NOT NULL,
			capability_version_key TEXT NOT NULL DEFAULT '',
			scope_json TEXT NOT NULL DEFAULT '{}',
			recommendation_reason TEXT NOT NULL DEFAULT '',
			allow_user_dismiss INTEGER NOT NULL DEFAULT 1,
			enabled INTEGER NOT NULL DEFAULT 1,
			created_by TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_recommended_capabilities_enabled ON recommended_capabilities(tenant_id, enabled);`,

		`CREATE TABLE IF NOT EXISTS user_capability_inventory (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL DEFAULT '',
			user_email TEXT NOT NULL DEFAULT '',
			capability_ref TEXT NOT NULL,
			capability_version_key TEXT NOT NULL DEFAULT '',
			capability_type TEXT NOT NULL DEFAULT '',
			install_status TEXT NOT NULL DEFAULT 'installed',
			installed INTEGER NOT NULL DEFAULT 1,
			metadata_json TEXT NOT NULL DEFAULT '{}',
			last_seen_at TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_user_capability_inventory_user_cap ON user_capability_inventory(tenant_id, user_email, capability_ref);`,
		`CREATE INDEX IF NOT EXISTS idx_user_capability_inventory_seen ON user_capability_inventory(tenant_id, user_email, last_seen_at DESC);`,

		`CREATE TABLE IF NOT EXISTS capability_market_submissions (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			id TEXT PRIMARY KEY,
			capability_ref TEXT NOT NULL,
			capability_name TEXT NOT NULL DEFAULT '',
			hubcenter_submission_id TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'uploading',
			reject_reason TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_capability_market_submissions_tenant ON capability_market_submissions(tenant_id, status);`,

		`CREATE TABLE IF NOT EXISTS mcp_secret_requirements (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			id TEXT PRIMARY KEY,
			capability_ref TEXT NOT NULL,
			version_key TEXT NOT NULL,
			name TEXT NOT NULL,
			label TEXT NOT NULL DEFAULT '',
			scope TEXT NOT NULL,
			storage_policy TEXT NOT NULL,
			required INTEGER NOT NULL DEFAULT 1,
			help_url TEXT NOT NULL DEFAULT '',
			metadata_json TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`DELETE FROM mcp_secret_requirements WHERE rowid NOT IN (SELECT MIN(rowid) FROM mcp_secret_requirements GROUP BY tenant_id, capability_ref, version_key, name);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_mcp_secret_requirement_key ON mcp_secret_requirements(tenant_id, capability_ref, version_key, name);`,

		`CREATE TABLE IF NOT EXISTS mcp_secret_bindings (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			mcp_server_id TEXT NOT NULL,
			requirement_name TEXT NOT NULL,
			storage TEXT NOT NULL,
			hub_secret_ref TEXT NOT NULL DEFAULT '',
			local_secret_ref TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			last_verified_at TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_mcp_secret_binding ON mcp_secret_bindings(tenant_id, user_id, mcp_server_id, requirement_name);`,

		`CREATE TABLE IF NOT EXISTS mcp_hub_secrets (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			mcp_server_id TEXT NOT NULL,
			requirement_name TEXT NOT NULL,
			secret_value TEXT NOT NULL,
			secret_digest TEXT NOT NULL DEFAULT '',
			metadata_json TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_mcp_hub_secret_key ON mcp_hub_secrets(tenant_id, user_id, mcp_server_id, requirement_name);`,

		`CREATE TABLE IF NOT EXISTS security_groups (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			parent_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_security_groups_parent ON security_groups(parent_id);`,
		`CREATE INDEX IF NOT EXISTS idx_security_groups_tenant_parent ON security_groups(tenant_id, parent_id);`,
		`CREATE TABLE IF NOT EXISTS security_group_members (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			email TEXT NOT NULL,
			group_id TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (tenant_id, email)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_sgm_group ON security_group_members(group_id);`,
		`CREATE INDEX IF NOT EXISTS idx_sgm_tenant_group ON security_group_members(tenant_id, group_id);`,
		`CREATE TABLE IF NOT EXISTS security_policies (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			group_id TEXT NOT NULL,
			policy_json TEXT NOT NULL DEFAULT '{}',
			updated_at TEXT NOT NULL,
			PRIMARY KEY (tenant_id, group_id)
		);`,

		// ---------------------------------------------------------------
		// Approval Workflow Tables (VE Approval Workflow feature)
		// ---------------------------------------------------------------

		// Workflow definitions (owned by users)
		`CREATE TABLE IF NOT EXISTS workflow_definitions (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			owner_id TEXT NOT NULL,
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT (datetime('now')) ,
			updated_at TEXT NOT NULL DEFAULT (datetime('now'))
		);`,
		`CREATE INDEX IF NOT EXISTS idx_workflow_def_owner ON workflow_definitions(owner_id);`,
		`CREATE INDEX IF NOT EXISTS idx_workflow_def_tenant_owner ON workflow_definitions(tenant_id, owner_id);`,

		// Workflow versions (revisions of a definition)
		`CREATE TABLE IF NOT EXISTS workflow_versions (
			id TEXT PRIMARY KEY,
			workflow_id TEXT NOT NULL REFERENCES workflow_definitions(id),
			version_number TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'draft',
			graph_json TEXT NOT NULL DEFAULT '{}',
			submitted_at TEXT,
			published_at TEXT,
			rejection_reason TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT (datetime('now')),
			updated_at TEXT NOT NULL DEFAULT (datetime('now'))
		);`,
		`CREATE INDEX IF NOT EXISTS idx_wf_ver_workflow ON workflow_versions(workflow_id);`,
		`CREATE INDEX IF NOT EXISTS idx_wf_ver_status ON workflow_versions(status);`,
		// Enforce at most one published version per workflow.
		// SQLite supports partial indexes with WHERE clause.
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_wf_ver_published ON workflow_versions(workflow_id) WHERE status = 'published';`,

		// Workflow instances (running executions)
		`CREATE TABLE IF NOT EXISTS workflow_instances (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			workflow_id TEXT NOT NULL,
			version_id TEXT NOT NULL REFERENCES workflow_versions(id),
			status TEXT NOT NULL DEFAULT 'running',
			current_node_id TEXT NOT NULL DEFAULT '',
			workflow_name TEXT NOT NULL DEFAULT '',
			initiator_id TEXT NOT NULL DEFAULT '',
			initiator_name TEXT NOT NULL DEFAULT '',
			approver_id TEXT NOT NULL DEFAULT '',
			result TEXT NOT NULL DEFAULT '',
			instance_data TEXT NOT NULL DEFAULT '{}',
			trigger_data TEXT NOT NULL DEFAULT '',
			row_version INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL DEFAULT (datetime('now')),
			completed_at TEXT
		);`,
		`CREATE INDEX IF NOT EXISTS idx_wf_inst_status ON workflow_instances(status);`,
		`CREATE INDEX IF NOT EXISTS idx_wf_inst_workflow ON workflow_instances(workflow_id);`,
		`CREATE INDEX IF NOT EXISTS idx_wf_inst_tenant_status ON workflow_instances(tenant_id, status);`,

		// Node executions within an instance
		`CREATE TABLE IF NOT EXISTS node_executions (
			id TEXT PRIMARY KEY,
			instance_id TEXT NOT NULL REFERENCES workflow_instances(id),
			node_id TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending',
			started_at TEXT NOT NULL DEFAULT (datetime('now')),
			completed_at TEXT,
			result_json TEXT,
			fail_reason TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE INDEX IF NOT EXISTS idx_node_exec_instance ON node_executions(instance_id);`,
		`CREATE INDEX IF NOT EXISTS idx_node_exec_status ON node_executions(status);`,

		// Audit trail (append-only, immutable)
		`CREATE TABLE IF NOT EXISTS approval_audit_trail (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			instance_id TEXT NOT NULL,
			node_id TEXT NOT NULL DEFAULT '',
			event_type TEXT NOT NULL,
			actor_id TEXT NOT NULL DEFAULT '',
			decision TEXT NOT NULL DEFAULT '',
			matched_rule TEXT NOT NULL DEFAULT '',
			rationale TEXT NOT NULL DEFAULT '',
			details_json TEXT NOT NULL DEFAULT '{}',
			timestamp TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f','now'))
		);`,
		`CREATE INDEX IF NOT EXISTS idx_audit_instance ON approval_audit_trail(instance_id);`,
		`CREATE INDEX IF NOT EXISTS idx_audit_actor ON approval_audit_trail(actor_id);`,
		`CREATE INDEX IF NOT EXISTS idx_audit_tenant_instance ON approval_audit_trail(tenant_id, instance_id);`,
		`CREATE INDEX IF NOT EXISTS idx_audit_tenant_instance_time ON approval_audit_trail(tenant_id, instance_id, timestamp);`,
		`CREATE INDEX IF NOT EXISTS idx_audit_tenant_actor_time ON approval_audit_trail(tenant_id, actor_id, timestamp);`,
		`CREATE INDEX IF NOT EXISTS idx_audit_tenant_timestamp ON approval_audit_trail(tenant_id, timestamp);`,
		`CREATE INDEX IF NOT EXISTS idx_audit_tenant_decision_time ON approval_audit_trail(tenant_id, decision, timestamp);`,
		`CREATE INDEX IF NOT EXISTS idx_audit_timestamp ON approval_audit_trail(timestamp);`,
		`CREATE INDEX IF NOT EXISTS idx_audit_decision ON approval_audit_trail(decision);`,

		// Trigger to prevent UPDATE on approval_audit_trail (immutability enforcement)
		`CREATE TRIGGER IF NOT EXISTS trg_audit_trail_no_update
		 BEFORE UPDATE ON approval_audit_trail
		 BEGIN
		   SELECT RAISE(ABORT, 'approval_audit_trail is immutable: UPDATE not allowed');
		 END;`,

		// Trigger to prevent DELETE on approval_audit_trail (immutability enforcement)
		`CREATE TRIGGER IF NOT EXISTS trg_audit_trail_no_delete
		 BEFORE DELETE ON approval_audit_trail
		 BEGIN
		   SELECT RAISE(ABORT, 'approval_audit_trail is immutable: DELETE not allowed');
		 END;`,

		// ---------------------------------------------------------------
		// Confirmation tracking table (post-completion executor/notifier confirmations)
		`CREATE TABLE IF NOT EXISTS confirmations (
			id                      TEXT PRIMARY KEY,
			tenant_id               TEXT NOT NULL DEFAULT 'tenant_default',
			instance_id             TEXT NOT NULL REFERENCES workflow_instances(id),
			recipient_id            TEXT NOT NULL,
			type                    TEXT NOT NULL,
			status                  TEXT NOT NULL DEFAULT 'pending',
			notes                   TEXT DEFAULT '',
			timeout_hours           INTEGER NOT NULL DEFAULT 48,
			max_reminders           INTEGER NOT NULL DEFAULT 3,
			reminders_sent          INTEGER NOT NULL DEFAULT 0,
			reminder_interval_hours INTEGER NOT NULL DEFAULT 24,
			last_reminder_at        TEXT,
			confirmed_at            TEXT,
			auto_closed_at          TEXT,
			auto_close_reason       TEXT DEFAULT '',
			created_at              TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f','now'))
		);`,
		`CREATE INDEX IF NOT EXISTS idx_confirm_instance ON confirmations(instance_id);`,
		`CREATE INDEX IF NOT EXISTS idx_confirm_tenant_pending ON confirmations(tenant_id, status, recipient_id);`,
		`CREATE INDEX IF NOT EXISTS idx_confirm_recipient ON confirmations(recipient_id);`,
		`CREATE INDEX IF NOT EXISTS idx_confirm_status ON confirmations(status);`,
		`CREATE INDEX IF NOT EXISTS idx_confirm_pending ON confirmations(status, recipient_id) WHERE status = 'pending';`,
		// The LLM endpoint access log used to live as one multi-megabyte JSON
		// document in system_settings, which forced every flush to parse the
		// whole document and write it back. The rows below replace that
		// document: every entry becomes a row, the per-address counters
		// become rows, and a flush only writes the entries it carries.
		`CREATE TABLE IF NOT EXISTS llm_endpoint_access_log_entries (
			seq INTEGER PRIMARY KEY AUTOINCREMENT,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			id TEXT NOT NULL,
			email TEXT NOT NULL DEFAULT '',
			client_ip TEXT NOT NULL DEFAULT '',
			requested_model TEXT NOT NULL DEFAULT '',
			authorized_model TEXT NOT NULL DEFAULT '',
			provider_id TEXT NOT NULL DEFAULT '',
			status_code INTEGER NOT NULL DEFAULT 0,
			error_code TEXT NOT NULL DEFAULT '',
			input_tokens INTEGER NOT NULL DEFAULT 0,
			output_tokens INTEGER NOT NULL DEFAULT 0,
			total_tokens INTEGER NOT NULL DEFAULT 0,
			cached_input_tokens INTEGER NOT NULL DEFAULT 0,
			cache_write_tokens INTEGER NOT NULL DEFAULT 0,
			cache_usage_source TEXT NOT NULL DEFAULT '',
			usage_anomaly TEXT NOT NULL DEFAULT '',
			pricing_source TEXT NOT NULL DEFAULT '',
			input_cost_rmb REAL NOT NULL DEFAULT 0,
			output_cost_rmb REAL NOT NULL DEFAULT 0,
			cache_read_cost_rmb REAL NOT NULL DEFAULT 0,
			cache_write_cost_rmb REAL NOT NULL DEFAULT 0,
			total_cost_rmb REAL NOT NULL DEFAULT 0,
			credit_multiplier REAL NOT NULL DEFAULT 0,
			credits REAL NOT NULL DEFAULT 0,
			billing_recorded INTEGER NOT NULL DEFAULT 0,
			request_bytes INTEGER NOT NULL DEFAULT 0,
			request_body TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT '',
			metadata TEXT NOT NULL DEFAULT '{}'
		);`,
		// The id of an entry is unique per tenant, so a replayed batch cannot
		// duplicate a row.
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_llm_endpoint_access_log_entries_tenant_id ON llm_endpoint_access_log_entries(tenant_id, id);`,
		`CREATE INDEX IF NOT EXISTS idx_llm_endpoint_access_log_entries_tenant_created_at ON llm_endpoint_access_log_entries(tenant_id, created_at, seq);`,
		// The requests every client address made.
		`CREATE TABLE IF NOT EXISTS llm_endpoint_access_log_ip_counts (
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			client_ip TEXT NOT NULL,
			count INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (tenant_id, client_ip)
		);`,
		// The lifetime request counter. It is monotonic: pruning the entries
		// never resets it.
		`CREATE TABLE IF NOT EXISTS llm_endpoint_access_log_counters (
			tenant_id TEXT PRIMARY KEY,
			total_requests INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL DEFAULT ''
		);`,
		// The import marker records which tenant moved its legacy JSON
		// document into the tables.
		`CREATE TABLE IF NOT EXISTS llm_endpoint_access_log_imports (
			tenant_id TEXT PRIMARY KEY,
			source_key TEXT NOT NULL DEFAULT '',
			source_bytes INTEGER NOT NULL DEFAULT 0,
			imported_at TEXT NOT NULL DEFAULT ''
		);`,
		// Card-store orders used to live as one JSON document per tenant in
		// system_settings, so every lookup parsed the whole history and every
		// write rewrote it. Each order is one row now.
		`CREATE TABLE IF NOT EXISTS card_store_orders (
			seq INTEGER PRIMARY KEY AUTOINCREMENT,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			order_no TEXT NOT NULL,
			order_tenant_id TEXT NOT NULL DEFAULT '',
			user_id TEXT NOT NULL DEFAULT '',
			product_id TEXT NOT NULL DEFAULT '',
			product_label TEXT NOT NULL DEFAULT '',
			email TEXT NOT NULL DEFAULT '',
			secondary_email TEXT NOT NULL DEFAULT '',
			amount REAL NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT '',
			payment_mode TEXT NOT NULL DEFAULT '',
			pay_type TEXT NOT NULL DEFAULT '',
			pay_channel TEXT NOT NULL DEFAULT '',
			pay_channel_label TEXT NOT NULL DEFAULT '',
			payee TEXT NOT NULL DEFAULT '',
			pay_code TEXT NOT NULL DEFAULT '',
			pay_qr_url TEXT NOT NULL DEFAULT '',
			pay_deep_link TEXT NOT NULL DEFAULT '',
			pay_instruction TEXT NOT NULL DEFAULT '',
			payment_id TEXT NOT NULL DEFAULT '',
			pay_url TEXT NOT NULL DEFAULT '',
			payment_msg TEXT NOT NULL DEFAULT '',
			actual_pay_amount TEXT NOT NULL DEFAULT '',
			pay_time TEXT NOT NULL DEFAULT '',
			platform_order_no TEXT NOT NULL DEFAULT '',
			channel_order_no TEXT NOT NULL DEFAULT '',
			trade_type TEXT NOT NULL DEFAULT '',
			card_id TEXT NOT NULL DEFAULT '',
			encrypted_code TEXT NOT NULL DEFAULT '',
			mail_status TEXT NOT NULL DEFAULT '',
			mail_error TEXT NOT NULL DEFAULT '',
			auto_redeemed_at TEXT NOT NULL DEFAULT '',
			auto_redeem_error TEXT NOT NULL DEFAULT '',
			admin_approve_token_hash TEXT NOT NULL DEFAULT '',
			admin_delete_token_hash TEXT NOT NULL DEFAULT '',
			opened_payment_at TEXT NOT NULL DEFAULT '',
			reminder_mail_status TEXT NOT NULL DEFAULT '',
			reminder_mail_error TEXT NOT NULL DEFAULT '',
			reminder_mail_sent_at TEXT NOT NULL DEFAULT '',
			reviewed_by TEXT NOT NULL DEFAULT '',
			reviewed_at TEXT NOT NULL DEFAULT '',
			review_note TEXT NOT NULL DEFAULT '',
			paid_at TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_card_store_orders_tenant_order ON card_store_orders(tenant_id, order_no);`,
		`CREATE INDEX IF NOT EXISTS idx_card_store_orders_tenant_created ON card_store_orders(tenant_id, created_at DESC, seq ASC);`,
		// CardStorePayCodeExists compares TRIM(pay_code), so the index has to
		// index that same expression or the lookup scans the tenant partition.
		`CREATE INDEX IF NOT EXISTS idx_card_store_orders_tenant_pay_code_trim ON card_store_orders(tenant_id, TRIM(pay_code) COLLATE NOCASE);`,
		// The platform provider registry used to be one JSON document. Providers
		// and their variable-length child lists are separate rows now.
		`CREATE TABLE IF NOT EXISTS platform_providers (
			platform_id TEXT PRIMARY KEY COLLATE NOCASE,
			platform_name TEXT NOT NULL DEFAULT '',
			callback_base_url TEXT NOT NULL DEFAULT '',
			public_key_pem TEXT NOT NULL DEFAULT '',
			public_key_fingerprint TEXT NOT NULL DEFAULT '',
			virtual_mail_domain TEXT NOT NULL DEFAULT '',
			callback_secret TEXT NOT NULL DEFAULT '',
			registration_status TEXT NOT NULL DEFAULT '',
			registration_request_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE TABLE IF NOT EXISTS platform_provider_features (
			platform_id TEXT NOT NULL,
			position INTEGER NOT NULL DEFAULT 0,
			feature TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (platform_id, position)
		);`,
		`CREATE TABLE IF NOT EXISTS platform_provider_tenant_domains (
			platform_id TEXT NOT NULL,
			position INTEGER NOT NULL DEFAULT 0,
			tenant_id TEXT NOT NULL DEFAULT '',
			tenant_code TEXT NOT NULL DEFAULT '',
			tenant_name TEXT NOT NULL DEFAULT '',
			hub_tenant_id TEXT NOT NULL DEFAULT '',
			hub_tenant_code TEXT NOT NULL DEFAULT '',
			virtual_mail_domain TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (platform_id, position)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_platform_provider_tenant_domains_tenant ON platform_provider_tenant_domains(hub_tenant_id, tenant_id);`,
		// Signed-request nonces are atomic primary-key rows instead of a JSON
		// map rewritten by every signed request. platform_id is stored trimmed
		// and lower-cased so a case-variant header cannot bypass replay checks.
		`CREATE TABLE IF NOT EXISTS platform_request_nonces (
			platform_id TEXT NOT NULL,
			nonce TEXT NOT NULL,
			created_at_ns INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (platform_id, nonce)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_platform_request_nonces_created_at ON platform_request_nonces(created_at_ns);`,
		`CREATE TABLE IF NOT EXISTS maclawsrv_runtimes (
			runtime_id TEXT PRIMARY KEY,
			base_url TEXT NOT NULL DEFAULT '',
			admin_secret TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE TABLE IF NOT EXISTS maclawsrv_runtime_tenants (
			runtime_id TEXT NOT NULL,
			position INTEGER NOT NULL DEFAULT 0,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (runtime_id, position)
		);`,
		// SYS-01/03: Domain-split bot_management tables (meta+CAS, bots, grants,
		// high-frequency desktop_state, and AES-256-GCM encrypted secrets) replace
		// the single bot_management JSON blob in system_settings.
		`CREATE TABLE IF NOT EXISTS bot_management_meta (
			tenant_id TEXT PRIMARY KEY,
			version INTEGER NOT NULL DEFAULT 1,
			base_url TEXT NOT NULL DEFAULT '',
			maclaw_tenant_id TEXT NOT NULL DEFAULT '',
			default_desktop_bot_limit INTEGER,
			desktop_keepalive_minutes INTEGER,
			extra_json TEXT NOT NULL DEFAULT '{}',
			updated_at TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE TABLE IF NOT EXISTS bot_management_bots (
			tenant_id TEXT NOT NULL,
			bot_id TEXT NOT NULL,
			position INTEGER NOT NULL DEFAULT 0,
			name TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			instance_id TEXT NOT NULL DEFAULT '',
			owner_user_id TEXT NOT NULL DEFAULT '',
			desktop_mode TEXT NOT NULL DEFAULT '',
			node_id TEXT NOT NULL DEFAULT '',
			computer_node_id TEXT NOT NULL DEFAULT '',
			desktop_type TEXT NOT NULL DEFAULT '',
			orientation TEXT NOT NULL DEFAULT '',
			color TEXT NOT NULL DEFAULT '',
			shape TEXT NOT NULL DEFAULT '',
			network_json TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, bot_id)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_bot_mgmt_bots_tenant_owner ON bot_management_bots(tenant_id, owner_user_id);`,
		`CREATE INDEX IF NOT EXISTS idx_bot_mgmt_bots_tenant_pos ON bot_management_bots(tenant_id, position);`,
		`CREATE TABLE IF NOT EXISTS bot_management_grants (
			tenant_id TEXT NOT NULL,
			grant_id TEXT NOT NULL,
			position INTEGER NOT NULL DEFAULT 0,
			scope TEXT NOT NULL DEFAULT '',
			target_id TEXT NOT NULL DEFAULT '',
			desktop_bot_limit INTEGER,
			updated_at TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, grant_id)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_bot_mgmt_grants_tenant_scope ON bot_management_grants(tenant_id, scope, target_id);`,
		`CREATE TABLE IF NOT EXISTS bot_management_desktop_state (
			tenant_id TEXT PRIMARY KEY,
			version INTEGER NOT NULL DEFAULT 1,
			pins_json TEXT NOT NULL DEFAULT '{}',
			views_json TEXT NOT NULL DEFAULT '{}',
			viewed_json TEXT NOT NULL DEFAULT '{}',
			userviewed_json TEXT NOT NULL DEFAULT '{}',
			tasks_json TEXT NOT NULL DEFAULT '{}',
			queues_json TEXT NOT NULL DEFAULT '{}',
			ask_json TEXT NOT NULL DEFAULT '{}',
			server_run_claims_json TEXT NOT NULL DEFAULT '{}',
			updated_at TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE TABLE IF NOT EXISTS bot_management_secrets (
			tenant_id TEXT NOT NULL,
			secret_kind TEXT NOT NULL,
			secret_key TEXT NOT NULL DEFAULT '',
			ciphertext TEXT NOT NULL DEFAULT '',
			key_version INTEGER NOT NULL DEFAULT 1,
			updated_at TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, secret_kind, secret_key)
		);`,
	}

	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil && !isDeferredLegacyColumnMigrationError(stmt, err) {
			return fmt.Errorf("run migration: %w", err)
		}
	}

	alterStmts := []string{
		`ALTER TABLE admin_users ADD COLUMN scope TEXT NOT NULL DEFAULT 'global'`,
		`ALTER TABLE admin_users ADD COLUMN role TEXT NOT NULL DEFAULT 'global_owner'`,
		`ALTER TABLE admin_users ADD COLUMN tenant_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE admin_users ADD COLUMN display_name TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE users ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE user_enrollments ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE email_blocklist ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE invitation_codes ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE email_invites ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE machines ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE viewer_tokens ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE login_tokens ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE sessions ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE admin_audit_logs ADD COLUMN tenant_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE failure_event_logs ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE content_audit_logs ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE capabilities ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE capability_versions ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE capability_acquisition_requests ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE capability_licenses ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE managed_capability_deployments ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE recommended_capabilities ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE user_capability_inventory ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE mcp_secret_requirements ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE mcp_secret_bindings ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE mcp_hub_secrets ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE security_groups ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE security_group_members ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE security_policies ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`,
		`ALTER TABLE machines ADD COLUMN hostname TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE machines ADD COLUMN arch TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE machines ADD COLUMN app_version TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE machines ADD COLUMN heartbeat_sec INTEGER NOT NULL DEFAULT 10`,
		`ALTER TABLE machines ADD COLUMN client_id TEXT NOT NULL DEFAULT ''`,
	}
	alterStmts = append(alterStmts, `ALTER TABLE machines ADD COLUMN alias TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `ALTER TABLE login_tokens ADD COLUMN poll_token_hash TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `ALTER TABLE invitation_codes ADD COLUMN validity_days INTEGER NOT NULL DEFAULT 0`)
	alterStmts = append(alterStmts, `ALTER TABLE user_enrollments ADD COLUMN mobile TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `ALTER TABLE invitation_codes ADD COLUMN exported INTEGER NOT NULL DEFAULT 0`)
	alterStmts = append(alterStmts, `ALTER TABLE user_referral_registration_sessions ADD COLUMN config_epoch TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `ALTER TABLE user_referral_registration_sessions ADD COLUMN invitee_user_id TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `ALTER TABLE user_referral_registration_sessions ADD COLUMN referral_id TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `ALTER TABLE user_referral_registration_sessions ADD COLUMN completed_at TEXT`)
	alterStmts = append(alterStmts, `ALTER TABLE user_referral_handoffs ADD COLUMN invitee_user_id TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_admin_audit_logs_tenant_created_at ON admin_audit_logs(tenant_id, created_at DESC)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_failure_event_logs_tenant_created_at ON failure_event_logs(tenant_id, created_at DESC)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_content_audit_logs_tenant_timestamp ON content_audit_logs(tenant_id, timestamp)`)
	alterStmts = append(alterStmts, `ALTER TABLE users ADD COLUMN smart_route INTEGER NOT NULL DEFAULT 0`)
	alterStmts = append(alterStmts, `ALTER TABLE invitation_codes ADD COLUMN vip INTEGER NOT NULL DEFAULT 0`)
	alterStmts = append(alterStmts, `ALTER TABLE invitation_codes ADD COLUMN llm_service_group_id TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `ALTER TABLE invitation_codes ADD COLUMN llm_grant_duration_days INTEGER NOT NULL DEFAULT 0`)
	alterStmts = append(alterStmts, `ALTER TABLE invitation_codes ADD COLUMN llm_grant_credits REAL NOT NULL DEFAULT 0`)
	alterStmts = append(alterStmts, `ALTER TABLE node_executions ADD COLUMN node_type TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `ALTER TABLE workflow_definitions ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`)
	alterStmts = append(alterStmts, `ALTER TABLE workflow_instances ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`)
	alterStmts = append(alterStmts, `ALTER TABLE workflow_instances ADD COLUMN row_version INTEGER NOT NULL DEFAULT 0`)
	alterStmts = append(alterStmts, `ALTER TABLE workflow_instances ADD COLUMN workflow_name TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `ALTER TABLE workflow_instances ADD COLUMN initiator_id TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `ALTER TABLE workflow_instances ADD COLUMN initiator_name TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `ALTER TABLE workflow_instances ADD COLUMN approver_id TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `ALTER TABLE workflow_instances ADD COLUMN result TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `UPDATE workflow_instances SET
		workflow_name = COALESCE(json_extract(instance_data, '$.workflow_name'), ''),
		initiator_id = COALESCE(json_extract(instance_data, '$.initiator_id'), ''),
		initiator_name = COALESCE(json_extract(instance_data, '$.initiator_name'), ''),
		approver_id = COALESCE(json_extract(instance_data, '$.approver_id'), ''),
		result = COALESCE(json_extract(instance_data, '$.result'), '')
		WHERE workflow_name = '' AND initiator_id = '' AND approver_id = '' AND result = '' AND instance_data <> '{}' AND instance_data <> ''`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_wf_inst_tenant_status_approver ON workflow_instances(tenant_id, status, approver_id, created_at)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_wf_inst_tenant_initiator_created ON workflow_instances(tenant_id, initiator_id, created_at DESC)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_wf_inst_tenant_initiator_completed ON workflow_instances(tenant_id, initiator_id, status, completed_at DESC)`)
	alterStmts = append(alterStmts, `ALTER TABLE approval_audit_trail ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`)
	alterStmts = append(alterStmts, `ALTER TABLE confirmations ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_workflow_def_tenant_owner ON workflow_definitions(tenant_id, owner_id)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_wf_inst_tenant_status ON workflow_instances(tenant_id, status)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_audit_tenant_instance ON approval_audit_trail(tenant_id, instance_id)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_audit_tenant_instance_time ON approval_audit_trail(tenant_id, instance_id, timestamp)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_audit_tenant_actor_time ON approval_audit_trail(tenant_id, actor_id, timestamp)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_audit_tenant_timestamp ON approval_audit_trail(tenant_id, timestamp)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_audit_tenant_decision_time ON approval_audit_trail(tenant_id, decision, timestamp)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_confirm_tenant_pending ON confirmations(tenant_id, status, recipient_id)`)
	alterStmts = append(alterStmts, `ALTER TABLE understanding_sessions ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`)
	alterStmts = append(alterStmts, `ALTER TABLE workflow_states ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'tenant_default'`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_understanding_sessions_tenant_user_state ON understanding_sessions(tenant_id, user_id, state)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_workflow_states_tenant_user ON workflow_states(tenant_id, user_id)`)
	alterStmts = append(alterStmts, `ALTER TABLE users ADD COLUMN email_verified INTEGER NOT NULL DEFAULT 0`)
	alterStmts = append(alterStmts, `ALTER TABLE users ADD COLUMN email_verified_at TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `ALTER TABLE knowledge_shares ADD COLUMN expires_at TEXT`)
	alterStmts = append(alterStmts, `ALTER TABLE user_usage_daily ADD COLUMN user_id TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `ALTER TABLE users ADD COLUMN billing_timezone TEXT NOT NULL DEFAULT ''`)
	alterStmts = append(alterStmts, `ALTER TABLE users ADD COLUMN billing_timezone_updated_at TEXT NOT NULL DEFAULT ''`)
	// The initial audit ledger stored only a group multiplier. Add the
	// HubCenter-owned factor separately so historic row shape remains compatible
	// while new settlements explain both components of the effective debit.
	alterStmts = append(alterStmts, `ALTER TABLE llm_billing_ledger ADD COLUMN provider_multiplier REAL NOT NULL DEFAULT 1`)
	// Cache-v1 settlement evidence: the cache-direction token legs and the four
	// directional Credits/RMB amounts computed at settlement time. All columns
	// are nullable without defaults so rows settled before this migration keep
	// NULL and are never backfilled from later prices.
	alterStmts = append(alterStmts, `ALTER TABLE llm_billing_ledger ADD COLUMN cached_input_tokens INTEGER`)
	alterStmts = append(alterStmts, `ALTER TABLE llm_billing_ledger ADD COLUMN cache_write_tokens INTEGER`)
	alterStmts = append(alterStmts, `ALTER TABLE llm_billing_ledger ADD COLUMN normal_input_credits REAL`)
	alterStmts = append(alterStmts, `ALTER TABLE llm_billing_ledger ADD COLUMN cache_read_credits REAL`)
	alterStmts = append(alterStmts, `ALTER TABLE llm_billing_ledger ADD COLUMN cache_write_credits REAL`)
	alterStmts = append(alterStmts, `ALTER TABLE llm_billing_ledger ADD COLUMN output_credits REAL`)
	alterStmts = append(alterStmts, `ALTER TABLE llm_billing_ledger ADD COLUMN normal_input_cost_rmb REAL`)
	alterStmts = append(alterStmts, `ALTER TABLE llm_billing_ledger ADD COLUMN cache_read_cost_rmb REAL`)
	alterStmts = append(alterStmts, `ALTER TABLE llm_billing_ledger ADD COLUMN cache_write_cost_rmb REAL`)
	alterStmts = append(alterStmts, `ALTER TABLE llm_billing_ledger ADD COLUMN output_cost_rmb REAL`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_user_usage_daily_tenant_user_day ON user_usage_daily(tenant_id, user_id, day)`)

	// machine_heartbeat_log: stores timestamped heartbeats for accurate
	// usage-duration calculation. SummarizeUserDurations merges consecutive
	// heartbeats (gap < 5 min) into online intervals.
	alterStmts = append(alterStmts, `CREATE TABLE IF NOT EXISTS machine_heartbeat_log (
		tenant_id TEXT NOT NULL,
		machine_id TEXT NOT NULL,
		user_id TEXT NOT NULL,
		heartbeat_at TEXT NOT NULL,
		UNIQUE(tenant_id, machine_id, heartbeat_at)
	)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_heartbeat_log_tenant_user_at ON machine_heartbeat_log(tenant_id, user_id, heartbeat_at)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_heartbeat_log_tenant_at ON machine_heartbeat_log(tenant_id, heartbeat_at)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_heartbeat_log_cleanup ON machine_heartbeat_log(heartbeat_at)`)
	alterStmts = append(alterStmts, `ALTER TABLE digital_asset_libraries ADD COLUMN library_kind TEXT NOT NULL DEFAULT 'business'`)
	alterStmts = append(alterStmts, `ALTER TABLE digital_asset_libraries ADD COLUMN accepts_submissions INTEGER NOT NULL DEFAULT 1`)
	alterStmts = append(alterStmts, `CREATE TABLE IF NOT EXISTS digital_asset_submissions (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL,
		library_id TEXT NOT NULL,
		submitter_user_id TEXT NOT NULL DEFAULT '',
		submitter_email TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL,
		status TEXT NOT NULL,
		title TEXT NOT NULL DEFAULT '',
		summary TEXT NOT NULL DEFAULT '',
		package_ref TEXT NOT NULL DEFAULT '',
		package_sha256 TEXT NOT NULL DEFAULT '',
		package_bytes INTEGER NOT NULL DEFAULT 0,
		item_count INTEGER NOT NULL DEFAULT 0,
		source_share_id TEXT NOT NULL DEFAULT '',
		reviewer_user_id TEXT NOT NULL DEFAULT '',
		review_note TEXT NOT NULL DEFAULT '',
		reviewed_at TEXT,
		import_job_id TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_das_tenant_status ON digital_asset_submissions(tenant_id, status, updated_at DESC)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_das_tenant_submitter ON digital_asset_submissions(tenant_id, submitter_user_id, updated_at DESC)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_das_tenant_library ON digital_asset_submissions(tenant_id, library_id, status)`)
	alterStmts = append(alterStmts, `CREATE TABLE IF NOT EXISTS cloud_workspaces (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL,
		user_id TEXT NOT NULL,
		name TEXT NOT NULL,
		name_norm TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'active',
		used_bytes INTEGER NOT NULL DEFAULT 0,
		file_count INTEGER NOT NULL DEFAULT 0,
		manifest_revision TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		deleted_at TEXT
	)`)
	alterStmts = append(alterStmts, `CREATE UNIQUE INDEX IF NOT EXISTS idx_cws_user_name ON cloud_workspaces(tenant_id, user_id, name_norm) WHERE status != 'deleted'`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_cws_user_status ON cloud_workspaces(tenant_id, user_id, status)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_cws_tenant_status ON cloud_workspaces(tenant_id, status)`)
	alterStmts = append(alterStmts, `CREATE TABLE IF NOT EXISTS cloud_workspace_leases (
		id TEXT PRIMARY KEY,
		workspace_id TEXT NOT NULL,
		tenant_id TEXT NOT NULL,
		user_id TEXT NOT NULL,
		machine_id TEXT NOT NULL,
		machine_name TEXT NOT NULL DEFAULT '',
		heartbeat_at TEXT NOT NULL,
		expires_at TEXT NOT NULL,
		released_at TEXT,
		stolen_by TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL
	)`)
	alterStmts = append(alterStmts, `CREATE UNIQUE INDEX IF NOT EXISTS idx_cws_lease_active
		ON cloud_workspace_leases(workspace_id) WHERE released_at IS NULL`)
	// Lease lookups are predominantly tenant-scoped and filter out released or
	// expired rows. Keep this covering prefix aligned with the query predicates
	// used by metrics/admin paths so retention and observability do not degrade
	// into full-table scans as the lease history grows.
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_cws_lease_tenant_active
		ON cloud_workspace_leases(tenant_id, released_at, expires_at)`)
	alterStmts = append(alterStmts,
		`ALTER TABLE cloud_workspace_leases ADD COLUMN client_instance_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE cloud_workspace_leases ADD COLUMN fencing_token INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE cloud_workspace_leases ADD COLUMN lease_state TEXT NOT NULL DEFAULT 'active'`,
		`ALTER TABLE cloud_workspace_leases ADD COLUMN last_committed_revision TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE cloud_workspace_leases ADD COLUMN handoff_requested_at TEXT`,
		`ALTER TABLE cloud_workspace_leases ADD COLUMN handoff_requested_by TEXT NOT NULL DEFAULT ''`,
	)
	alterStmts = append(alterStmts, `CREATE TABLE IF NOT EXISTS cloud_workspace_objects (
		workspace_id TEXT NOT NULL,
		sha256 TEXT NOT NULL,
		size_bytes INTEGER NOT NULL,
		ref_count INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		PRIMARY KEY (workspace_id, sha256)
	)`)
	alterStmts = append(alterStmts,
		`ALTER TABLE cloud_workspace_objects ADD COLUMN plain_size_bytes INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE cloud_workspace_objects ADD COLUMN stored_size_bytes INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE cloud_workspace_objects ADD COLUMN compression TEXT NOT NULL DEFAULT 'none'`,
		`ALTER TABLE cloud_workspace_objects ADD COLUMN compression_level INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE cloud_workspace_objects ADD COLUMN encryption_version TEXT NOT NULL DEFAULT 'aes-gcm-v1'`,
		`ALTER TABLE cloud_workspace_objects ADD COLUMN object_state TEXT NOT NULL DEFAULT 'ready'`,
	)
	alterStmts = append(alterStmts, `CREATE TABLE IF NOT EXISTS cloud_workspace_manifest_entries (
		workspace_id TEXT NOT NULL,
		path TEXT NOT NULL,
		sha256 TEXT NOT NULL,
		size_bytes INTEGER NOT NULL,
		PRIMARY KEY (workspace_id, path)
	)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_cws_manifest_sha ON cloud_workspace_manifest_entries(workspace_id, sha256)`)
	alterStmts = append(alterStmts, `CREATE TABLE IF NOT EXISTS cloud_workspace_snapshots (
		snapshot_id TEXT PRIMARY KEY,
		workspace_id TEXT NOT NULL,
		manifest_revision TEXT NOT NULL,
		manifest_hash TEXT NOT NULL,
		created_by_session TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		retention_class TEXT NOT NULL DEFAULT 'standard'
	)`)
	alterStmts = append(alterStmts, `CREATE INDEX IF NOT EXISTS idx_cws_snapshots_workspace ON cloud_workspace_snapshots(workspace_id, created_at DESC)`)
	alterStmts = append(alterStmts,
		`CREATE TABLE IF NOT EXISTS backup_scheduler_locks (
			lock_name TEXT PRIMARY KEY,
			owner_id TEXT NOT NULL,
			acquired_at_unix_ns INTEGER NOT NULL,
			expires_at_unix_ns INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_backup_scheduler_locks_expiry ON backup_scheduler_locks(expires_at_unix_ns)`,
		`CREATE TABLE IF NOT EXISTS cloud_workspace_snapshot_entries (
			snapshot_id TEXT NOT NULL,
			path TEXT NOT NULL,
			sha256 TEXT NOT NULL,
			size_bytes INTEGER NOT NULL,
			PRIMARY KEY (snapshot_id, path)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_snapshot_entries_snapshot ON cloud_workspace_snapshot_entries(snapshot_id)`,
		`CREATE TABLE IF NOT EXISTS cloud_workspace_sidecars (
			workspace_id TEXT NOT NULL,
			name TEXT NOT NULL,
			revision TEXT NOT NULL DEFAULT '',
			sha256 TEXT NOT NULL DEFAULT '',
			payload_hash TEXT NOT NULL DEFAULT '',
			updated_by_session TEXT NOT NULL DEFAULT '',
			storage_file TEXT NOT NULL DEFAULT '',
			pending_revision TEXT NOT NULL DEFAULT '',
			pending_file TEXT NOT NULL DEFAULT '',
			pending_started_at TEXT,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (workspace_id, name)
		)`,
		`ALTER TABLE cloud_workspace_sidecars ADD COLUMN storage_file TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE cloud_workspace_sidecars ADD COLUMN payload_hash TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE cloud_workspace_sidecars ADD COLUMN updated_by_session TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE cloud_workspace_sidecars ADD COLUMN pending_revision TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE cloud_workspace_sidecars ADD COLUMN pending_file TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE cloud_workspace_sidecars ADD COLUMN pending_started_at TEXT`,
		`CREATE INDEX IF NOT EXISTS idx_cws_sidecars_workspace ON cloud_workspace_sidecars(workspace_id)`,
		`CREATE TABLE IF NOT EXISTS cloud_workspace_task_bindings (
			workspace_id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			cloud_task_id TEXT NOT NULL UNIQUE,
			device_task_id TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL DEFAULT '',
			mode TEXT NOT NULL DEFAULT '',
			tag TEXT NOT NULL DEFAULT '',
			version INTEGER NOT NULL DEFAULT 1,
			updated_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_task_bindings_owner ON cloud_workspace_task_bindings(tenant_id, user_id)`,
		`CREATE TABLE IF NOT EXISTS cloud_workspace_staging_chunks (
			workspace_id TEXT NOT NULL,
			sha256 TEXT NOT NULL,
			chunk_index INTEGER NOT NULL,
			size_bytes INTEGER NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (workspace_id, sha256, chunk_index)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_staging_chunks_updated ON cloud_workspace_staging_chunks(updated_at)`,
		`CREATE TABLE IF NOT EXISTS cloud_workspace_idempotency (
			tenant_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			workspace_id TEXT NOT NULL,
			client_instance_id TEXT NOT NULL DEFAULT '',
			idempotency_key TEXT NOT NULL,
			payload_hash TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending',
			status_code INTEGER NOT NULL DEFAULT 0,
			response_json BLOB,
			created_at TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			PRIMARY KEY (tenant_id, user_id, workspace_id, idempotency_key)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_idempotency_expiry ON cloud_workspace_idempotency(expires_at)`,
		`CREATE TABLE IF NOT EXISTS cloud_workspace_audit_events (
                        id INTEGER PRIMARY KEY AUTOINCREMENT,
                        event_id TEXT NOT NULL,
                        tenant_id TEXT NOT NULL,
                        user_id TEXT NOT NULL,
                        workspace_id TEXT NOT NULL,
                        client_instance_id TEXT NOT NULL DEFAULT '',
                        machine_id TEXT NOT NULL DEFAULT '',
                        operation TEXT NOT NULL,
                        outcome TEXT NOT NULL DEFAULT 'ok',
                        revision TEXT NOT NULL DEFAULT '',
                        files INTEGER NOT NULL DEFAULT 0,
                        bytes INTEGER NOT NULL DEFAULT 0,
                        detail TEXT NOT NULL DEFAULT '',
                        created_at TEXT NOT NULL,
                        UNIQUE(workspace_id, event_id)
                )`,
		`CREATE INDEX IF NOT EXISTS idx_cws_audit_workspace_id ON cloud_workspace_audit_events(workspace_id, id)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_audit_tenant_id ON cloud_workspace_audit_events(tenant_id, id)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_audit_tenant_workspace_id ON cloud_workspace_audit_events(tenant_id, workspace_id, id)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_audit_tenant_created ON cloud_workspace_audit_events(tenant_id, created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS cloud_workspace_instance_sessions (
			id TEXT PRIMARY KEY,
			token_hash TEXT NOT NULL UNIQUE,
			tenant_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			machine_id TEXT NOT NULL,
			client_instance_id TEXT NOT NULL UNIQUE,
			protocol TEXT NOT NULL,
			created_at TEXT NOT NULL,
			last_seen_at TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			revoked_at TEXT
		)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_instance_sessions_owner ON cloud_workspace_instance_sessions(tenant_id, user_id, machine_id, expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_instance_sessions_expiry ON cloud_workspace_instance_sessions(expires_at)`,
		`CREATE TABLE IF NOT EXISTS cloud_workspace_task_provisions (
			operation_id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			client_instance_id TEXT NOT NULL DEFAULT '',
			workspace_id TEXT NOT NULL,
			cloud_task_id TEXT NOT NULL,
			device_task_id TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL DEFAULT '',
			mode TEXT NOT NULL DEFAULT '',
			tag TEXT NOT NULL DEFAULT '',
			state TEXT NOT NULL,
			last_error TEXT NOT NULL DEFAULT '',
			idempotency_key TEXT NOT NULL DEFAULT '',
			idempotency_payload_hash TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_task_provisions_owner ON cloud_workspace_task_provisions(tenant_id, user_id, updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_task_provisions_workspace ON cloud_workspace_task_provisions(workspace_id, updated_at DESC)`,
		`ALTER TABLE cloud_workspace_task_provisions ADD COLUMN client_instance_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE cloud_workspace_task_provisions ADD COLUMN idempotency_key TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE cloud_workspace_task_provisions ADD COLUMN idempotency_payload_hash TEXT NOT NULL DEFAULT ''`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_cws_task_provisions_idempotency ON cloud_workspace_task_provisions(tenant_id, user_id, idempotency_key) WHERE idempotency_key <> ''`,
	)
	alterStmts = append(alterStmts,
		// Per-user transfer accounting for the optional hourly bandwidth quota.
		// Rows are keyed by UTC hour window so cross-device usage converges on
		// the same durable counters; old windows are pruned lazily on admission.
		`CREATE TABLE IF NOT EXISTS cloud_workspace_bandwidth_usage (
			tenant_id TEXT NOT NULL DEFAULT '',
			user_id TEXT NOT NULL DEFAULT '',
			window_start TEXT NOT NULL DEFAULT '',
			bytes_up INTEGER NOT NULL DEFAULT 0,
			bytes_down INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (tenant_id, user_id, window_start)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_bandwidth_window ON cloud_workspace_bandwidth_usage(tenant_id, window_start)`,
	)
	alterStmts = append(alterStmts,
		`CREATE TABLE IF NOT EXISTS cloud_workspace_files (
			workspace_id TEXT NOT NULL, path TEXT NOT NULL, file_revision TEXT NOT NULL,
			object_sha256 TEXT, plain_size_bytes INTEGER NOT NULL DEFAULT 0,
			tombstone INTEGER NOT NULL DEFAULT 0, updated_seq INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (workspace_id, path))`,
		`CREATE TABLE IF NOT EXISTS cloud_workspace_events (
			seq INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id TEXT NOT NULL,
			op_id TEXT NOT NULL UNIQUE, path TEXT NOT NULL, kind TEXT NOT NULL,
			base_file_revision TEXT, new_file_revision TEXT NOT NULL,
			object_sha256 TEXT, client_instance_id TEXT NOT NULL DEFAULT '',
			conflict_of_seq INTEGER, created_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_events_workspace_seq ON cloud_workspace_events(workspace_id, seq)`,
		`CREATE TABLE IF NOT EXISTS cloud_workspace_shares (
			id TEXT PRIMARY KEY,
			workspace_id TEXT NOT NULL,
			tenant_id TEXT NOT NULL,
			owner_user_id TEXT NOT NULL,
			token TEXT NOT NULL UNIQUE,
			default_permission TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			password_hash TEXT NOT NULL DEFAULT '',
			expires_at TEXT NOT NULL DEFAULT ''
		)`,
		`ALTER TABLE cloud_workspace_shares ADD COLUMN password_hash TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE cloud_workspace_shares ADD COLUMN expires_at TEXT NOT NULL DEFAULT ''`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_cws_share_active ON cloud_workspace_shares(workspace_id) WHERE status = 'active'`,
		`CREATE INDEX IF NOT EXISTS idx_cws_share_token ON cloud_workspace_shares(token)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_share_owner ON cloud_workspace_shares(tenant_id, owner_user_id, status)`,
		`CREATE TABLE IF NOT EXISTS cloud_workspace_share_recipients (
			workspace_id TEXT NOT NULL,
			tenant_id TEXT NOT NULL,
			share_id TEXT NOT NULL,
			recipient_user_id TEXT NOT NULL,
			permission TEXT NOT NULL,
			accepted_at TEXT NOT NULL,
			PRIMARY KEY (workspace_id, recipient_user_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_share_recipients_user ON cloud_workspace_share_recipients(tenant_id, recipient_user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_share_recipients_share ON cloud_workspace_share_recipients(share_id)`,
		`ALTER TABLE cloud_workspace_share_recipients ADD COLUMN home_hub TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE cloud_workspace_share_recipients ADD COLUMN home_user_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE cloud_workspace_share_recipients ADD COLUMN display_name TEXT NOT NULL DEFAULT ''`,
		`CREATE TABLE IF NOT EXISTS cloud_workspace_share_access (
			token_hash TEXT PRIMARY KEY,
			workspace_id TEXT NOT NULL,
			share_id TEXT NOT NULL,
			recipient_user_id TEXT NOT NULL,
			permission TEXT NOT NULL,
			home_hub TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			last_used_at TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_cws_share_access_workspace ON cloud_workspace_share_access(workspace_id, recipient_user_id)`,
		`CREATE TABLE IF NOT EXISTS remote_control_grants (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL,
			controller_user_id TEXT NOT NULL,
			controller_machine_id TEXT NOT NULL,
			controller_machine_name TEXT NOT NULL DEFAULT '',
			target_user_id TEXT NOT NULL DEFAULT '',
			target_account TEXT NOT NULL DEFAULT '',
			target_machine_id TEXT NOT NULL DEFAULT '',
			target_machine_name TEXT NOT NULL DEFAULT '',
			controller_hub TEXT NOT NULL DEFAULT '',
			target_hub TEXT NOT NULL DEFAULT '',
			federation_secret TEXT NOT NULL DEFAULT '',
			permission TEXT NOT NULL,
			status TEXT NOT NULL,
			same_account INTEGER NOT NULL DEFAULT 0,
			target_ignored INTEGER NOT NULL DEFAULT 0,
			invite_notification_id TEXT NOT NULL DEFAULT '',
			notice_notification_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			decided_at TEXT NOT NULL DEFAULT '',
			expires_at TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_rc_grant_controller ON remote_control_grants(tenant_id, controller_user_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_rc_grant_target ON remote_control_grants(tenant_id, target_user_id, status)`,
		`ALTER TABLE remote_control_grants ADD COLUMN controller_hub TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE remote_control_grants ADD COLUMN target_hub TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE remote_control_grants ADD COLUMN federation_secret TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE remote_control_grants ADD COLUMN target_machine_id TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX IF NOT EXISTS idx_rc_grant_target_machine ON remote_control_grants(target_machine_id, status)`,
		`CREATE TABLE IF NOT EXISTS github_repo_maint_rules (
    rule_id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    owner TEXT NOT NULL,
    repo TEXT NOT NULL,
    hook_token TEXT NOT NULL UNIQUE,
    hook_secret TEXT NOT NULL,
    github_hook_id INTEGER NOT NULL DEFAULT 0,
    enabled INTEGER NOT NULL DEFAULT 0,
    push_branch TEXT NOT NULL DEFAULT '',
    event_kinds TEXT NOT NULL DEFAULT '[]',
    updated_at TEXT NOT NULL
)`,
		`CREATE INDEX IF NOT EXISTS github_repo_maint_rules_machine
    ON github_repo_maint_rules(machine_id, enabled)`,
		`CREATE TABLE IF NOT EXISTS github_repo_maint_deliveries (
    id TEXT PRIMARY KEY,
    rule_id TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    github_delivery TEXT NOT NULL UNIQUE,
    event_kind TEXT NOT NULL,
    object_id TEXT NOT NULL,
    payload_json TEXT NOT NULL,
    status TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
)`,
		`CREATE INDEX IF NOT EXISTS github_repo_maint_deliveries_machine
    ON github_repo_maint_deliveries(machine_id, status, created_at)`,
		`CREATE TABLE IF NOT EXISTS collab_bot_desktop_grants (
    tenant_id     TEXT NOT NULL,
    collab_id     TEXT NOT NULL,
    guest_bot_id  TEXT NOT NULL,
    owner_user_id TEXT NOT NULL,
    access_level  TEXT NOT NULL,
    updated_at    INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, collab_id, guest_bot_id)
)`,
		`CREATE INDEX IF NOT EXISTS idx_collab_bot_desktop_grants_bot
    ON collab_bot_desktop_grants (tenant_id, guest_bot_id)`,
		`CREATE TABLE IF NOT EXISTS collab_desktop_audit_logs (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    tenant_id       TEXT NOT NULL,
    collab_id       TEXT NOT NULL,
    guest_bot_id    TEXT NOT NULL,
    owner_user_id   TEXT NOT NULL,
    viewer_user_id  TEXT NOT NULL,
    action          TEXT NOT NULL,
    desktop_kind    TEXT NOT NULL,
    result          TEXT NOT NULL,
    reason          TEXT NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL
)`,
		`CREATE INDEX IF NOT EXISTS idx_collab_desktop_audit_collab
    ON collab_desktop_audit_logs (tenant_id, collab_id, guest_bot_id, created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS bot_capability_profiles (
    tenant_id      TEXT    NOT NULL,
    bot_id         TEXT    NOT NULL,
    owner_user_id  TEXT    NOT NULL,
    scope_kind     TEXT    NOT NULL,
    collab_id      TEXT    NOT NULL DEFAULT '',
    remote_hub_id  TEXT    NOT NULL DEFAULT '',
    os_family      TEXT    NOT NULL,
    form_factor    TEXT    NOT NULL,
    desktop_mode   TEXT    NOT NULL,
    desktop_type   TEXT    NOT NULL,
    arch           TEXT    NOT NULL DEFAULT '',
    has_gui        INTEGER NOT NULL DEFAULT 0,
    has_browser    INTEGER NOT NULL DEFAULT 0,
    online         INTEGER NOT NULL DEFAULT 0,
    active_runs    INTEGER NOT NULL DEFAULT 0,
    queued_runs    INTEGER NOT NULL DEFAULT 0,
    health_state   TEXT    NOT NULL DEFAULT 'healthy',
    updated_at     INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, bot_id, scope_kind, collab_id)
)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_cap_match
    ON bot_capability_profiles (tenant_id, owner_user_id, online, os_family, form_factor)`,
		`CREATE TABLE IF NOT EXISTS bot_capability_tags (
    tenant_id     TEXT    NOT NULL,
    remote_hub_id TEXT    NOT NULL DEFAULT '',
    bot_id        TEXT    NOT NULL,
    tag_kind      TEXT    NOT NULL,
    tag_name      TEXT    NOT NULL,
    tag_scope     TEXT    NOT NULL DEFAULT '',
    visibility    TEXT    NOT NULL DEFAULT 'owner',
    verified_at   INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, remote_hub_id, bot_id, tag_kind, tag_name, tag_scope)
)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_cap_tags_lookup
    ON bot_capability_tags (tenant_id, tag_kind, tag_name, visibility, bot_id)`,
		`CREATE TABLE IF NOT EXISTS bot_delegation_matches (
    note_id              TEXT    NOT NULL PRIMARY KEY,
    tenant_id            TEXT    NOT NULL,
    parent_run_id        TEXT    NOT NULL DEFAULT '',
    req_fingerprint      TEXT    NOT NULL DEFAULT '',
    from_bot_id          TEXT    NOT NULL,
    matched_bot_id       TEXT    NOT NULL,
    hop_count            INTEGER NOT NULL DEFAULT 1,
    match_level          TEXT    NOT NULL,
    compat_policy        TEXT    NOT NULL DEFAULT 'compatible_auto',
    requested_os         TEXT    NOT NULL DEFAULT '',
    requested_form       TEXT    NOT NULL DEFAULT '',
    matched_os           TEXT    NOT NULL DEFAULT '',
    matched_form         TEXT    NOT NULL DEFAULT '',
    substitution_summary TEXT    NOT NULL DEFAULT '',
    created_at           INTEGER NOT NULL
)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_del_match_idemp
    ON bot_delegation_matches (tenant_id, parent_run_id, req_fingerprint)`,
		`CREATE TABLE IF NOT EXISTS bot_delegation_chain (
    root_note_id TEXT    NOT NULL,
    seq          INTEGER NOT NULL,
    bot_id       TEXT    NOT NULL,
    PRIMARY KEY (root_note_id, seq)
)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_del_chain_bot
    ON bot_delegation_chain (root_note_id, bot_id)`,
		`CREATE TABLE IF NOT EXISTS collab_offers (
    offer_id         TEXT    NOT NULL PRIMARY KEY,
    tenant_id        TEXT    NOT NULL,
    owner_user_id    TEXT    NOT NULL,
    from_bot_id      TEXT    NOT NULL,
    parent_run_id    TEXT    NOT NULL DEFAULT '',
    status           TEXT    NOT NULL,
    winner_bot_id    TEXT    NOT NULL DEFAULT '',
    max_candidates   INTEGER NOT NULL DEFAULT 3,
    expires_at       INTEGER NOT NULL,
    created_at       INTEGER NOT NULL,
    awarded_at       INTEGER NOT NULL DEFAULT 0
)`,
		`CREATE INDEX IF NOT EXISTS idx_collab_offers_open
    ON collab_offers (status, expires_at)`,
		`CREATE TABLE IF NOT EXISTS collab_offer_bids (
    offer_id         TEXT    NOT NULL,
    candidate_bot_id TEXT    NOT NULL,
    decision         TEXT    NOT NULL,
    match_level      TEXT    NOT NULL DEFAULT '',
    confidence       INTEGER NOT NULL DEFAULT 0,
    caveat           TEXT    NOT NULL DEFAULT '',
    responded_at     INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (offer_id, candidate_bot_id)
)`,
		`ALTER TABLE capability_versions ADD COLUMN approved_permissions TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE capability_versions ADD COLUMN package_zip BLOB`,
		`INSERT OR IGNORE INTO capability_version_packages(tenant_id, version_id, package_zip, updated_at) SELECT tenant_id, id, package_zip, updated_at FROM capability_versions WHERE package_zip IS NOT NULL AND length(package_zip) > 0`,
		`UPDATE capability_versions SET package_zip = NULL WHERE package_zip IS NOT NULL`,
		// Superseded by idx_card_store_orders_tenant_pay_code_trim; the plain
		// column index cannot serve the TRIM(pay_code) lookup.
		`DROP INDEX IF EXISTS idx_card_store_orders_tenant_pay_code`,
		// Nonces are keyed by the provider id folded to lower case. Fold any
		// rows written with the raw header spelling and collapse duplicates so
		// a case-variant replay cannot match a separate legacy row.
		`DELETE FROM platform_request_nonces WHERE rowid NOT IN (SELECT MIN(rowid) FROM platform_request_nonces GROUP BY lower(trim(platform_id)), nonce)`,
		`UPDATE platform_request_nonces SET platform_id = lower(trim(platform_id)) WHERE platform_id <> lower(trim(platform_id))`,
	)

	for _, stmt := range alterStmts {
		if _, err := db.Exec(stmt); err != nil && !isIgnorableMigrationError(stmt, err) {
			return fmt.Errorf("run alter migration: %w", err)
		}
	}

	if err := migrateTenantScopedAdminUsersTable(db); err != nil {
		return err
	}
	if err := migrateTenantScopedAdminUserIndexes(db); err != nil {
		return err
	}
	if err := migrateTenantScopedUserTable(db); err != nil {
		return err
	}
	if err := migrateTenantScopedEmailBlocklistTable(db); err != nil {
		return err
	}
	if err := migrateTenantScopedCapabilityIndexes(db); err != nil {
		return err
	}
	if err := migrateTenantScopedEmailBlocklistIndexes(db); err != nil {
		return err
	}
	if err := migrateTenantScopedUserIndexes(db); err != nil {
		return err
	}

	// Performance indexes for high-frequency query patterns.
	perfIndexes := []string{
		`CREATE INDEX IF NOT EXISTS idx_sessions_machine_status ON sessions(machine_id, status);`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_user_status ON sessions(tenant_id, user_id, status);`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_updated_at ON sessions(updated_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_machines_user_tenant ON machines(tenant_id, user_id, status);`,
		`CREATE INDEX IF NOT EXISTS idx_viewer_tokens_user_id ON viewer_tokens(user_id);`,
		`CREATE INDEX IF NOT EXISTS idx_viewer_tokens_token_hash ON viewer_tokens(token_hash);`,
		`CREATE INDEX IF NOT EXISTS idx_login_tokens_expires_at ON login_tokens(expires_at);`,
		`CREATE INDEX IF NOT EXISTS idx_user_identities_user ON user_identities(tenant_id, user_id);`,
		`CREATE INDEX IF NOT EXISTS idx_user_identities_type_value ON user_identities(type, value);`,
		`CREATE INDEX IF NOT EXISTS idx_users_email ON users(email);`,
	}
	for _, stmt := range perfIndexes {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("perf index: %w", err)
		}
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO user_identities (id, tenant_id, user_id, type, value, verified, verified_at, created_at, updated_at)
		SELECT id || '_email', tenant_id, id, 'email', lower(trim(email)), email_verified, email_verified_at, created_at, updated_at
		FROM users
		WHERE trim(email) <> '' AND lower(trim(email)) NOT LIKE 'phone:%'`); err != nil {
		return fmt.Errorf("backfill email user identities: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO user_identities (id, tenant_id, user_id, type, value, verified, verified_at, created_at, updated_at)
		SELECT id || '_phone', tenant_id, id, 'phone', substr(lower(trim(email)), 7), 1,
		       CASE WHEN email_verified_at <> '' THEN email_verified_at ELSE updated_at END,
		       created_at, updated_at
		FROM users
		WHERE lower(trim(email)) LIKE 'phone:%' AND length(substr(lower(trim(email)), 7)) >= 6`); err != nil {
		return fmt.Errorf("backfill phone user identities: %w", err)
	}
	if _, err := db.Exec(`UPDATE user_usage_daily
		SET user_id = IFNULL(COALESCE(
			(SELECT ui.user_id
			   FROM user_identities ui
			  WHERE ui.tenant_id = user_usage_daily.tenant_id
			    AND ui.type = CASE WHEN lower(user_usage_daily.user_email) LIKE 'phone:%' THEN 'phone' ELSE 'email' END
			    AND lower(ui.value) = CASE WHEN lower(user_usage_daily.user_email) LIKE 'phone:%' THEN lower(substr(user_usage_daily.user_email, 7)) ELSE lower(user_usage_daily.user_email) END
			  LIMIT 1),
			(SELECT u.id
			   FROM users u
			  WHERE u.tenant_id = user_usage_daily.tenant_id
			    AND lower(u.email) = lower(user_usage_daily.user_email)
			  LIMIT 1)
		), '')
		WHERE trim(user_id) = ''`); err != nil {
		return fmt.Errorf("backfill user usage user ids: %w", err)
	}
	if err := applyUserUsageDailyLifetimeDumpRepairOnce(db); err != nil {
		return err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS tenant_tool_policies (
		tenant_id TEXT NOT NULL,
		tool_key TEXT NOT NULL,
		enabled INTEGER NOT NULL DEFAULT 1,
		updated_by TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL,
		PRIMARY KEY (tenant_id, tool_key)
	);`); err != nil {
		return fmt.Errorf("create tenant_tool_policies table: %w", err)
	}

	return nil
}

func migrateTenantScopedAdminUsersTable(db *sql.DB) error {
	usernameUnique, err := tableSQLContains(db, "admin_users", "username text not null unique")
	if err != nil {
		return err
	}
	emailUnique, err := tableSQLContains(db, "admin_users", "email text not null unique")
	if err != nil {
		return err
	}
	if !usernameUnique && !emailUnique {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin admin users tenant rebuild: %w", err)
	}
	defer tx.Rollback()

	stmts := []string{
		`CREATE TABLE admin_users_new (
			id TEXT PRIMARY KEY,
			username TEXT NOT NULL,
			password_hash TEXT NOT NULL,
			email TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			scope TEXT NOT NULL DEFAULT 'global',
			role TEXT NOT NULL DEFAULT 'global_owner',
			tenant_id TEXT NOT NULL DEFAULT '',
			display_name TEXT NOT NULL DEFAULT ''
		);`,
		`INSERT INTO admin_users_new (id, username, password_hash, email, status, created_at, updated_at, scope, role, tenant_id, display_name)
		 SELECT id, username, password_hash, email, status, created_at, updated_at,
		        COALESCE(NULLIF(scope, ''), 'global'),
		        COALESCE(NULLIF(role, ''), CASE WHEN COALESCE(NULLIF(scope, ''), 'global') = 'tenant' THEN 'tenant_owner' ELSE 'global_owner' END),
		        CASE WHEN COALESCE(NULLIF(scope, ''), 'global') = 'tenant' THEN COALESCE(NULLIF(tenant_id, ''), 'tenant_default') ELSE '' END,
		        COALESCE(display_name, '')
		 FROM admin_users;`,
		`DROP TABLE admin_users;`,
		`ALTER TABLE admin_users_new RENAME TO admin_users;`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("rebuild admin users tenant table: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit admin users tenant rebuild: %w", err)
	}
	return nil
}

func migrateTenantScopedAdminUserIndexes(db *sql.DB) error {
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_admin_users_scope_tenant_username ON admin_users(scope, tenant_id, username)`); err != nil {
		return fmt.Errorf("create admin users scoped username index: %w", err)
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_admin_users_scope_tenant_email ON admin_users(scope, tenant_id, email)`); err != nil {
		return fmt.Errorf("create admin users scoped email index: %w", err)
	}
	return nil
}

func migrateTenantScopedUserTable(db *sql.DB) error {
	needs, err := tableSQLContains(db, "users", "email text not null unique")
	if err != nil || !needs {
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin users tenant rebuild: %w", err)
	}
	defer tx.Rollback()

	stmts := []string{
		`CREATE TABLE users_new (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			email TEXT NOT NULL,
			sn TEXT NOT NULL UNIQUE,
			status TEXT NOT NULL DEFAULT 'active',
			enrollment_status TEXT NOT NULL DEFAULT 'approved',
			smart_route INTEGER NOT NULL DEFAULT 0,
			email_verified INTEGER NOT NULL DEFAULT 0,
			email_verified_at TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			UNIQUE(tenant_id, email)
		);`,
		`INSERT INTO users_new (id, tenant_id, email, sn, status, enrollment_status, smart_route, created_at, updated_at)
		 SELECT id, COALESCE(NULLIF(tenant_id, ''), 'tenant_default'), email, sn, status, enrollment_status, smart_route, created_at, updated_at
		 FROM users;`,
		`DROP TABLE users;`,
		`ALTER TABLE users_new RENAME TO users;`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("rebuild users tenant table: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit users tenant rebuild: %w", err)
	}
	return nil
}

func migrateTenantScopedUserIndexes(db *sql.DB) error {
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_users_tenant_email ON users(tenant_id, email)`); err != nil {
		return fmt.Errorf("create users tenant email index: %w", err)
	}
	return nil
}

func migrateTenantScopedEmailBlocklistTable(db *sql.DB) error {
	needs, err := tableSQLContains(db, "email_blocklist", "email text not null unique")
	if err != nil || !needs {
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin email blocklist tenant rebuild: %w", err)
	}
	defer tx.Rollback()

	stmts := []string{
		`CREATE TABLE email_blocklist_new (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT 'tenant_default',
			email TEXT NOT NULL,
			reason TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			UNIQUE(tenant_id, email)
		);`,
		`INSERT INTO email_blocklist_new (id, tenant_id, email, reason, created_at, updated_at)
		 SELECT id, COALESCE(NULLIF(tenant_id, ''), 'tenant_default'), email, reason, created_at, updated_at
		 FROM email_blocklist;`,
		`DROP TABLE email_blocklist;`,
		`ALTER TABLE email_blocklist_new RENAME TO email_blocklist;`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("rebuild email blocklist tenant table: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit email blocklist tenant rebuild: %w", err)
	}
	return nil
}

func migrateTenantScopedEmailBlocklistIndexes(db *sql.DB) error {
	if _, err := db.Exec(`DROP INDEX IF EXISTS idx_email_blocklist_tenant_email`); err != nil {
		return fmt.Errorf("drop email blocklist tenant index: %w", err)
	}
	if _, err := db.Exec(`DELETE FROM email_blocklist WHERE rowid NOT IN (SELECT MIN(rowid) FROM email_blocklist GROUP BY tenant_id, email)`); err != nil {
		return fmt.Errorf("dedupe email blocklist: %w", err)
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_email_blocklist_tenant_email ON email_blocklist(tenant_id, email)`); err != nil {
		return fmt.Errorf("create email blocklist tenant index: %w", err)
	}
	return nil
}

func tableSQLContains(db *sql.DB, tableName, needle string) (bool, error) {
	var tableSQL string
	err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?`, tableName).Scan(&tableSQL)
	if err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, fmt.Errorf("read table schema %s: %w", tableName, err)
	}
	normalized := strings.Join(strings.Fields(strings.ToLower(tableSQL)), " ")
	return strings.Contains(normalized, needle), nil
}

func tenantScopedCapabilityIndexesMigrated(db *sql.DB) bool {
	required := []string{
		"idx_capabilities_global_key",
		"idx_capabilities_type_status",
		"idx_capabilities_origin_key",
		"idx_capability_versions_key",
		"idx_capability_versions_capability_ref",
		"idx_acquisition_status",
		"idx_managed_capability_deployments_enabled",
		"idx_recommended_capabilities_enabled",
		"idx_user_capability_inventory_user_cap",
		"idx_user_capability_inventory_seen",
		"idx_mcp_secret_requirement_key",
		"idx_mcp_secret_binding",
		"idx_mcp_hub_secret_key",
	}
	for _, name := range required {
		var found int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, name).Scan(&found); err != nil || found == 0 {
			return false
		}
	}
	rows, err := db.Query(`PRAGMA index_info('idx_capabilities_global_key')`)
	if err != nil {
		return false
	}
	defer rows.Close()
	hasTenant := false
	for rows.Next() {
		var seq, cid int
		var name string
		if err := rows.Scan(&seq, &cid, &name); err != nil {
			return false
		}
		if name == "tenant_id" {
			hasTenant = true
		}
	}
	return hasTenant && rows.Err() == nil
}

func migrateTenantScopedCapabilityIndexes(db *sql.DB) error {
	// Migration is idempotent but expensive: it drops 13 indexes and dedupes
	// six tables on every RunMigrations call. Once the tenant-scoped indexes
	// are in place there is nothing to migrate, so skip the full scan/rebuild
	// on subsequent process starts.
	if tenantScopedCapabilityIndexesMigrated(db) {
		return nil
	}
	dropStmts := []string{
		`DROP INDEX IF EXISTS idx_capabilities_global_key`,
		`DROP INDEX IF EXISTS idx_capabilities_type_status`,
		`DROP INDEX IF EXISTS idx_capabilities_origin_key`,
		`DROP INDEX IF EXISTS idx_capability_versions_key`,
		`DROP INDEX IF EXISTS idx_capability_versions_capability_ref`,
		`DROP INDEX IF EXISTS idx_acquisition_status`,
		`DROP INDEX IF EXISTS idx_managed_capability_deployments_enabled`,
		`DROP INDEX IF EXISTS idx_recommended_capabilities_enabled`,
		`DROP INDEX IF EXISTS idx_user_capability_inventory_user_cap`,
		`DROP INDEX IF EXISTS idx_user_capability_inventory_seen`,
		`DROP INDEX IF EXISTS idx_mcp_secret_requirement_key`,
		`DROP INDEX IF EXISTS idx_mcp_secret_binding`,
		`DROP INDEX IF EXISTS idx_mcp_hub_secret_key`,
	}
	for _, stmt := range dropStmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("drop legacy capability index: %w", err)
		}
	}

	dedupeStmts := []string{
		`DELETE FROM capabilities WHERE rowid NOT IN (SELECT MIN(rowid) FROM capabilities GROUP BY tenant_id, global_key)`,
		`DELETE FROM capability_versions WHERE rowid NOT IN (SELECT MIN(rowid) FROM capability_versions GROUP BY tenant_id, version_key)`,
		`DELETE FROM user_capability_inventory WHERE rowid NOT IN (SELECT MIN(rowid) FROM user_capability_inventory GROUP BY tenant_id, user_email, capability_ref)`,
		`DELETE FROM mcp_secret_requirements WHERE rowid NOT IN (SELECT MIN(rowid) FROM mcp_secret_requirements GROUP BY tenant_id, capability_ref, version_key, name)`,
		`DELETE FROM mcp_secret_bindings WHERE rowid NOT IN (SELECT MIN(rowid) FROM mcp_secret_bindings GROUP BY tenant_id, user_id, mcp_server_id, requirement_name)`,
		`DELETE FROM mcp_hub_secrets WHERE rowid NOT IN (SELECT MIN(rowid) FROM mcp_hub_secrets GROUP BY tenant_id, user_id, mcp_server_id, requirement_name)`,
	}
	for _, stmt := range dedupeStmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("dedupe tenant capability data: %w", err)
		}
	}

	createStmts := []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_capabilities_global_key ON capabilities(tenant_id, global_key)`,
		`CREATE INDEX IF NOT EXISTS idx_capabilities_type_status ON capabilities(tenant_id, capability_type, status)`,
		`CREATE INDEX IF NOT EXISTS idx_capabilities_origin_key ON capabilities(tenant_id, origin_key)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_capability_versions_key ON capability_versions(tenant_id, version_key)`,
		`CREATE INDEX IF NOT EXISTS idx_capability_versions_capability_ref ON capability_versions(tenant_id, capability_ref)`,
		`CREATE INDEX IF NOT EXISTS idx_acquisition_status ON capability_acquisition_requests(tenant_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_managed_capability_deployments_enabled ON managed_capability_deployments(tenant_id, enabled)`,
		`CREATE INDEX IF NOT EXISTS idx_recommended_capabilities_enabled ON recommended_capabilities(tenant_id, enabled)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_user_capability_inventory_user_cap ON user_capability_inventory(tenant_id, user_email, capability_ref)`,
		`CREATE INDEX IF NOT EXISTS idx_user_capability_inventory_seen ON user_capability_inventory(tenant_id, user_email, last_seen_at DESC)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_mcp_secret_requirement_key ON mcp_secret_requirements(tenant_id, capability_ref, version_key, name)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_mcp_secret_binding ON mcp_secret_bindings(tenant_id, user_id, mcp_server_id, requirement_name)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_mcp_hub_secret_key ON mcp_hub_secrets(tenant_id, user_id, mcp_server_id, requirement_name)`,
	}
	for _, stmt := range createStmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("create tenant capability index: %w", err)
		}
	}
	return nil
}
