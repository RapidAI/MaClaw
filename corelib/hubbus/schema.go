package hubbus

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// CommonSchemaStatements returns the normalized SQLite DDL shared by HubCenter and Hub.
// Strictly relational: zero whole-object JSON blobs and zero json_extract usage.
func CommonSchemaStatements(queueTable string) []string {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS hub_bus_policies (
			id TEXT PRIMARY KEY,
			src_hub_id TEXT NOT NULL,
			dst_hub_id TEXT NOT NULL,
			topic TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 1,
			require_mutual_trust INTEGER NOT NULL DEFAULT 1,
			rate_limit_per_min INTEGER NOT NULL DEFAULT 120,
			max_ttl_sec INTEGER NOT NULL DEFAULT 86400,
			updated_at TEXT NOT NULL
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_hub_bus_policies_pair ON hub_bus_policies(src_hub_id, dst_hub_id, topic)`,

		`CREATE TABLE IF NOT EXISTS hub_bus_scopes (
			scope_id TEXT PRIMARY KEY,
			topic TEXT NOT NULL,
			owner_hub_id TEXT NOT NULL,
			owner_user_id TEXT NOT NULL,
			status TEXT NOT NULL,
			expires_at TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS hub_bus_scope_members (
			scope_id TEXT NOT NULL,
			hub_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			bot_id TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL,
			permissions TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'active',
			updated_at TEXT NOT NULL,
			PRIMARY KEY (scope_id, hub_id, user_id, bot_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_hub_bus_scope_members_scope ON hub_bus_scope_members(scope_id, status)`,

		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			envelope_id TEXT PRIMARY KEY,
			correlation_id TEXT NOT NULL,
			topic TEXT NOT NULL,
			kind TEXT NOT NULL,
			scope_id TEXT NOT NULL DEFAULT '',
			ordering_key TEXT NOT NULL DEFAULT '',
			src_hub_id TEXT NOT NULL,
			src_tenant_id TEXT NOT NULL DEFAULT '',
			src_user_id TEXT NOT NULL DEFAULT '',
			src_bot_id TEXT NOT NULL DEFAULT '',
			src_machine_id TEXT NOT NULL DEFAULT '',
			dst_hub_id TEXT NOT NULL,
			dst_tenant_id TEXT NOT NULL DEFAULT '',
			dst_user_id TEXT NOT NULL DEFAULT '',
			dst_bot_id TEXT NOT NULL DEFAULT '',
			dst_machine_id TEXT NOT NULL DEFAULT '',
			reply_to TEXT NOT NULL DEFAULT '',
			seq INTEGER NOT NULL DEFAULT 0,
			priority INTEGER NOT NULL DEFAULT 0,
			schema_version INTEGER NOT NULL DEFAULT 1,
			state TEXT NOT NULL,
			attempts INTEGER NOT NULL DEFAULT 0,
			next_retry_at TEXT NOT NULL,
			lease_owner TEXT NOT NULL DEFAULT '',
			lease_until TEXT NOT NULL DEFAULT '',
			expires_at TEXT NOT NULL,
			last_error_code TEXT NOT NULL DEFAULT '',
			last_error_msg TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`, queueTable),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_pull ON %s(dst_hub_id, state, next_retry_at, priority DESC, created_at ASC)`, queueTable, queueTable),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_order ON %s(dst_hub_id, ordering_key, state)`, queueTable, queueTable),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_scope ON %s(scope_id, seq)`, queueTable, queueTable),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_exp ON %s(expires_at)`, queueTable, queueTable),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_clean ON %s(state, updated_at)`, queueTable, queueTable),

		// Normalized strongly-typed payload subtables.
		`CREATE TABLE IF NOT EXISTS hub_bus_collab_msgs (
			envelope_id TEXT PRIMARY KEY,
			collab_action TEXT NOT NULL DEFAULT '',
			text TEXT NOT NULL DEFAULT '',
			order_text TEXT NOT NULL DEFAULT '',
			state TEXT NOT NULL DEFAULT '',
			parent_id TEXT NOT NULL DEFAULT '',
			root_id TEXT NOT NULL DEFAULT '',
			from_label TEXT NOT NULL DEFAULT '',
			bot_name TEXT NOT NULL DEFAULT '',
			bot_color TEXT NOT NULL DEFAULT '',
			bot_shape TEXT NOT NULL DEFAULT '',
			decision TEXT NOT NULL DEFAULT '',
			shared_bot_id TEXT NOT NULL DEFAULT '',
			permissions TEXT NOT NULL DEFAULT '',
			topic TEXT NOT NULL DEFAULT '',
			expects_reply INTEGER NOT NULL DEFAULT 0,
			hop INTEGER NOT NULL DEFAULT 0,
			room_id TEXT NOT NULL DEFAULT '',
			room_name TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS hub_bus_collab_bots (
			envelope_id TEXT NOT NULL,
			bot_id TEXT NOT NULL,
			bot_name TEXT NOT NULL DEFAULT '',
			bot_color TEXT NOT NULL DEFAULT '',
			bot_shape TEXT NOT NULL DEFAULT '',
			capabilities TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (envelope_id, bot_id)
		)`,
		`CREATE TABLE IF NOT EXISTS hub_bus_collab_files (
			envelope_id TEXT NOT NULL,
			grant_id TEXT NOT NULL,
			file_name TEXT NOT NULL DEFAULT '',
			mime TEXT NOT NULL DEFAULT '',
			size_bytes INTEGER NOT NULL DEFAULT 0,
			sha256 TEXT NOT NULL DEFAULT '',
			expires_at TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (envelope_id, grant_id)
		)`,
		`CREATE TABLE IF NOT EXISTS hub_bus_doc_group_events (
			envelope_id TEXT PRIMARY KEY,
			group_id TEXT NOT NULL DEFAULT '',
			group_name TEXT NOT NULL DEFAULT '',
			doc_token TEXT NOT NULL DEFAULT '',
			action TEXT NOT NULL DEFAULT '',
			actor_contact TEXT NOT NULL DEFAULT '',
			muted INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS hub_bus_rc_events (
			envelope_id TEXT PRIMARY KEY,
			grant_id TEXT NOT NULL DEFAULT '',
			permission TEXT NOT NULL DEFAULT '',
			action TEXT NOT NULL DEFAULT '',
			target_machine_name TEXT NOT NULL DEFAULT '',
			expires_at TEXT NOT NULL DEFAULT '',
			stream_ticket TEXT NOT NULL DEFAULT '',
			relay_url TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS hub_bus_agent_share_events (
			envelope_id TEXT PRIMARY KEY,
			share_id TEXT NOT NULL DEFAULT '',
			event_type TEXT NOT NULL DEFAULT '',
			provider_name TEXT NOT NULL DEFAULT '',
			token_ref TEXT NOT NULL DEFAULT '',
			direct_url TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS hub_bus_agent_share_models (
			envelope_id TEXT NOT NULL,
			model_id TEXT NOT NULL,
			display_name TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (envelope_id, model_id)
		)`,
		`CREATE TABLE IF NOT EXISTS hub_bus_asset_share_events (
			envelope_id TEXT PRIMARY KEY,
			asset_kind TEXT NOT NULL DEFAULT '',
			asset_id TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			visibility_scope TEXT NOT NULL DEFAULT '',
			grant_id TEXT NOT NULL DEFAULT '',
			expires_at TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS hub_bus_authz_events (
			envelope_id TEXT PRIMARY KEY,
			permission_key TEXT NOT NULL DEFAULT '',
			subject_type TEXT NOT NULL DEFAULT '',
			subject_id TEXT NOT NULL DEFAULT '',
			effect TEXT NOT NULL DEFAULT '',
			expires_at TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS hub_bus_feature_events (
			envelope_id TEXT PRIMARY KEY,
			feature_key TEXT NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 0,
			version INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS hub_bus_notify_events (
			envelope_id TEXT PRIMARY KEY,
			category TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			body TEXT NOT NULL DEFAULT '',
			target_ref TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS hub_bus_file_grants (
			grant_id TEXT PRIMARY KEY,
			envelope_id TEXT NOT NULL,
			scope_id TEXT NOT NULL DEFAULT '',
			src_hub_id TEXT NOT NULL DEFAULT '',
			dst_hub_id TEXT NOT NULL DEFAULT '',
			asset_kind TEXT NOT NULL DEFAULT '',
			asset_id TEXT NOT NULL DEFAULT '',
			file_id TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL DEFAULT '',
			mime TEXT NOT NULL DEFAULT '',
			sha256 TEXT NOT NULL DEFAULT '',
			size_bytes INTEGER NOT NULL DEFAULT 0,
			expires_at TEXT NOT NULL DEFAULT '',
			consumed_at TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_hub_bus_file_grants_env ON hub_bus_file_grants(envelope_id)`,
		`CREATE TABLE IF NOT EXISTS hub_bus_delivery_failed (
			envelope_id TEXT PRIMARY KEY,
			failed_envelope_id TEXT NOT NULL,
			failed_topic TEXT NOT NULL,
			failed_kind TEXT NOT NULL,
			state TEXT NOT NULL,
			error_code TEXT NOT NULL DEFAULT '',
			error_msg TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS hub_bus_data_stream_open (
			envelope_id TEXT PRIMARY KEY,
			grant_id TEXT NOT NULL,
			stream_session_id TEXT NOT NULL,
			upload_token TEXT NOT NULL,
			range_header TEXT NOT NULL DEFAULT '',
			upload_url TEXT NOT NULL DEFAULT '',
			asset_kind TEXT NOT NULL DEFAULT '',
			asset_id TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS hub_bus_audit_log (
			id TEXT PRIMARY KEY,
			envelope_id TEXT NOT NULL,
			topic TEXT NOT NULL,
			kind TEXT NOT NULL,
			scope_id TEXT NOT NULL DEFAULT '',
			src_hub_id TEXT NOT NULL,
			src_user_id TEXT NOT NULL DEFAULT '',
			dst_hub_id TEXT NOT NULL,
			dst_user_id TEXT NOT NULL DEFAULT '',
			decision TEXT NOT NULL,
			error_code TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_hub_bus_audit_created ON hub_bus_audit_log(created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_hub_bus_audit_decision ON hub_bus_audit_log(decision, topic, created_at)`,
		`CREATE TABLE IF NOT EXISTS hub_bus_meta (
			key TEXT PRIMARY KEY,
			version INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL
		)`,
	}
	return stmts
}

// HubLocalSchemaStatements returns additional tables required only on Hub nodes.
func HubLocalSchemaStatements() []string {
	stmts := CommonSchemaStatements("hub_bus_outbox")
	stmts = append(stmts,
		`CREATE TABLE IF NOT EXISTS hub_bus_inbox_dedup (
			envelope_id TEXT PRIMARY KEY,
			topic TEXT NOT NULL,
			processed_at TEXT NOT NULL,
			result_code TEXT NOT NULL DEFAULT '',
			expires_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_hub_bus_inbox_dedup_exp ON hub_bus_inbox_dedup(expires_at)`,
		`CREATE TABLE IF NOT EXISTS collab_remote_bots (
			collab_id TEXT NOT NULL,
			hub_id TEXT NOT NULL,
			bot_id TEXT NOT NULL,
			name TEXT NOT NULL DEFAULT '',
			alias TEXT NOT NULL DEFAULT '',
			color TEXT NOT NULL DEFAULT '',
			shape TEXT NOT NULL DEFAULT '',
			owner_user_id TEXT NOT NULL DEFAULT '',
			owner_contact TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'online',
			updated_at TEXT NOT NULL,
			PRIMARY KEY (collab_id, hub_id, bot_id)
		)`,
	)
	return stmts
}

// RunMigrations executes DDL statements sequentially.
func RunMigrations(ctx context.Context, db *sql.DB, stmts []string) error {
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("hubbus migration failed: %w", err)
		}
	}
	// Idempotent column backfill for existing installations created before direct_url was added.
	if err := ensureTableColumn(ctx, db, "hub_bus_agent_share_events", "direct_url", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// Idempotent column backfills for hub_bus_collab_msgs v5 collaboration fields.
	for _, col := range []struct{ name, decl string }{
		{"permissions", "TEXT NOT NULL DEFAULT ''"},
		{"topic", "TEXT NOT NULL DEFAULT ''"},
		{"expects_reply", "INTEGER NOT NULL DEFAULT 0"},
		{"hop", "INTEGER NOT NULL DEFAULT 0"},
		{"room_id", "TEXT NOT NULL DEFAULT ''"},
		{"room_name", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := ensureTableColumn(ctx, db, "hub_bus_collab_msgs", col.name, col.decl); err != nil {
			return err
		}
	}
	return nil
}

func ensureTableColumn(ctx context.Context, db *sql.DB, table, column, decl string) error {
	rows, err := db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return fmt.Errorf("hubbus pragma %s: %w", table, err)
	}
	exists := false
	foundTable := false
	for rows.Next() {
		foundTable = true
		var cid int
		var name, colType string
		var notNull, pk int
		var dflt sql.NullString
		if serr := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); serr != nil {
			_ = rows.Close()
			return serr
		}
		if name == column {
			exists = true
		}
	}
	rerr := rows.Err()
	_ = rows.Close()
	if rerr != nil {
		return rerr
	}
	if !foundTable || exists {
		return nil
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, decl)); err != nil {
		return fmt.Errorf("hubbus alter %s.%s: %w", table, column, err)
	}
	return nil
}

// WriteEnvelopePayloadTx decomposes a strongly-typed Payload into normalized SQLite columns.
func WriteEnvelopePayloadTx(ctx context.Context, tx *sql.Tx, env BusEnvelope) error {
	if env.Payload == nil {
		return nil
	}
	switch p := env.Payload.(type) {
	case CollabMsgPayload:
		expects := 0
		if p.ExpectsReply {
			expects = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_collab_msgs
			(envelope_id, collab_action, text, order_text, state, parent_id, root_id, from_label, bot_name, bot_color, bot_shape, decision, shared_bot_id, permissions, topic, expects_reply, hop, room_id, room_name)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			env.EnvelopeID, p.CollabAction, p.Text, p.OrderText, p.State, p.ParentID, p.RootID, p.FromLabel, p.BotName, p.BotColor, p.BotShape, p.Decision, p.SharedBotID, p.Permissions, p.Topic, expects, p.Hop, p.RoomID, p.RoomName); err != nil {
			return err
		}
		for _, b := range p.SharedBots {
			if strings.TrimSpace(b.BotID) == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_collab_bots
				(envelope_id, bot_id, bot_name, bot_color, bot_shape, capabilities, status)
				VALUES (?,?,?,?,?,?,?)`,
				env.EnvelopeID, b.BotID, b.Name, b.Color, b.Shape, b.Capabilities, b.Status); err != nil {
				return err
			}
		}
		for _, f := range p.Files {
			if strings.TrimSpace(f.GrantID) == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_collab_files
				(envelope_id, grant_id, file_name, mime, size_bytes, sha256, expires_at)
				VALUES (?,?,?,?,?,?,?)`,
				env.EnvelopeID, f.GrantID, f.FileName, f.Mime, f.SizeBytes, f.SHA256, f.ExpiresAt); err != nil {
				return err
			}
		}
		return nil
	case DocGroupEventPayload:
		muted := 0
		if p.Muted {
			muted = 1
		}
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_doc_group_events
			(envelope_id, group_id, group_name, doc_token, action, actor_contact, muted)
			VALUES (?,?,?,?,?,?,?)`,
			env.EnvelopeID, p.GroupID, p.GroupName, p.DocToken, p.Action, p.ActorContact, muted)
		return err
	case RemoteControlEventPayload:
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_rc_events
			(envelope_id, grant_id, permission, action, target_machine_name, expires_at, stream_ticket, relay_url)
			VALUES (?,?,?,?,?,?,?,?)`,
			env.EnvelopeID, p.GrantID, p.Permission, p.Action, p.TargetMachineName, p.ExpiresAt, p.StreamTicket, p.RelayURL)
		return err
	case AgentShareEventPayload:
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_agent_share_events
			(envelope_id, share_id, event_type, provider_name, token_ref, direct_url, note)
			VALUES (?,?,?,?,?,?,?)`,
			env.EnvelopeID, p.ShareID, p.EventType, p.ProviderName, p.TokenRef, p.DirectURL, p.Note); err != nil {
			return err
		}
		for _, m := range p.Models {
			if strings.TrimSpace(m.ModelID) == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_agent_share_models
				(envelope_id, model_id, display_name) VALUES (?,?,?)`,
				env.EnvelopeID, m.ModelID, m.DisplayName); err != nil {
				return err
			}
		}
		return nil
	case AssetShareEventPayload:
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_asset_share_events
			(envelope_id, asset_kind, asset_id, title, visibility_scope, grant_id, expires_at)
			VALUES (?,?,?,?,?,?,?)`,
			env.EnvelopeID, p.AssetKind, p.AssetID, p.Title, p.VisibilityScope, p.GrantID, p.ExpiresAt)
		return err
	case AuthzEventPayload:
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_authz_events
			(envelope_id, permission_key, subject_type, subject_id, effect, expires_at)
			VALUES (?,?,?,?,?,?)`,
			env.EnvelopeID, p.PermissionKey, p.SubjectType, p.SubjectID, p.Effect, p.ExpiresAt)
		return err
	case FeatureEventPayload:
		enabled := 0
		if p.Enabled {
			enabled = 1
		}
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_feature_events
			(envelope_id, feature_key, enabled, version) VALUES (?,?,?,?)`,
			env.EnvelopeID, p.FeatureKey, enabled, p.Version)
		return err
	case NotifyEventPayload:
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_notify_events
			(envelope_id, category, title, body, target_ref) VALUES (?,?,?,?,?)`,
			env.EnvelopeID, p.Category, p.Title, p.Body, p.TargetRef)
		return err
	case FileGrantPayload:
		gid := strings.TrimSpace(p.GrantID)
		if gid == "" {
			gid = env.EnvelopeID
		}
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_file_grants
			(grant_id, envelope_id, scope_id, src_hub_id, dst_hub_id, asset_kind, asset_id, file_id, name, mime, sha256, size_bytes, expires_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			gid, env.EnvelopeID, env.ScopeID, env.From.HubID, env.To.HubID, p.AssetKind, p.AssetID, p.FileID, p.Name, p.MIME, p.SHA256, p.SizeBytes, p.ExpiresAt)
		return err
	case DataStreamOpenPayload:
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_data_stream_open
			(envelope_id, grant_id, stream_session_id, upload_token, range_header, upload_url, asset_kind, asset_id)
			VALUES (?,?,?,?,?,?,?,?)`,
			env.EnvelopeID, p.GrantID, p.StreamSessionID, p.UploadToken, p.Range, p.UploadURL, p.AssetKind, p.AssetID)
		return err
	case DeliveryFailedPayload:
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_delivery_failed
			(envelope_id, failed_envelope_id, failed_topic, failed_kind, state, error_code, error_msg)
			VALUES (?,?,?,?,?,?,?)`,
			env.EnvelopeID, p.FailedEnvelopeID, string(p.FailedTopic), p.FailedKind, p.State, p.ErrorCode, p.ErrorMsg)
		return err
	default:
		return nil
	}
}

// ReadEnvelopePayload hydrates the strongly-typed Payload from normalized SQLite columns.
func ReadEnvelopePayload(ctx context.Context, db *sql.DB, envelopeID string, topic Topic, kind string) (Payload, error) {
	if kind == KindDataStreamOpen {
		var p DataStreamOpenPayload
		err := db.QueryRowContext(ctx, `SELECT grant_id, stream_session_id, upload_token, range_header, upload_url, asset_kind, asset_id
			FROM hub_bus_data_stream_open WHERE envelope_id=?`, envelopeID).
			Scan(&p.GrantID, &p.StreamSessionID, &p.UploadToken, &p.Range, &p.UploadURL, &p.AssetKind, &p.AssetID)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return p, err
	}
	switch topic {
	case TopicCollab:
		var p CollabMsgPayload
		var expects int
		err := db.QueryRowContext(ctx, `SELECT collab_action, text, order_text, state, parent_id, root_id, from_label, bot_name, bot_color, bot_shape, decision, shared_bot_id, permissions, topic, expects_reply, hop, room_id, room_name
			FROM hub_bus_collab_msgs WHERE envelope_id=?`, envelopeID).
			Scan(&p.CollabAction, &p.Text, &p.OrderText, &p.State, &p.ParentID, &p.RootID, &p.FromLabel, &p.BotName, &p.BotColor, &p.BotShape, &p.Decision, &p.SharedBotID, &p.Permissions, &p.Topic, &expects, &p.Hop, &p.RoomID, &p.RoomName)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p.ExpectsReply = expects != 0
		if rows, rerr := db.QueryContext(ctx, `SELECT bot_id, bot_name, bot_color, bot_shape, capabilities, status FROM hub_bus_collab_bots WHERE envelope_id=?`, envelopeID); rerr == nil {
			for rows.Next() {
				var b CollabBotMeta
				if serr := rows.Scan(&b.BotID, &b.Name, &b.Color, &b.Shape, &b.Capabilities, &b.Status); serr == nil {
					p.SharedBots = append(p.SharedBots, b)
				}
			}
			_ = rows.Close()
		}
		if rows, rerr := db.QueryContext(ctx, `SELECT grant_id, file_name, mime, size_bytes, sha256, expires_at FROM hub_bus_collab_files WHERE envelope_id=?`, envelopeID); rerr == nil {
			for rows.Next() {
				var f CollabFileRef
				if serr := rows.Scan(&f.GrantID, &f.FileName, &f.Mime, &f.SizeBytes, &f.SHA256, &f.ExpiresAt); serr == nil {
					p.Files = append(p.Files, f)
				}
			}
			_ = rows.Close()
		}
		return p, nil
	case TopicDocGroup:
		var p DocGroupEventPayload
		var muted int
		err := db.QueryRowContext(ctx, `SELECT group_id, group_name, doc_token, action, actor_contact, muted
			FROM hub_bus_doc_group_events WHERE envelope_id=?`, envelopeID).
			Scan(&p.GroupID, &p.GroupName, &p.DocToken, &p.Action, &p.ActorContact, &muted)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		p.Muted = muted != 0
		return p, err
	case TopicRemoteControl:
		var p RemoteControlEventPayload
		err := db.QueryRowContext(ctx, `SELECT grant_id, permission, action, target_machine_name, expires_at, stream_ticket, relay_url
			FROM hub_bus_rc_events WHERE envelope_id=?`, envelopeID).
			Scan(&p.GrantID, &p.Permission, &p.Action, &p.TargetMachineName, &p.ExpiresAt, &p.StreamTicket, &p.RelayURL)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return p, err
	case TopicAgentShare:
		var p AgentShareEventPayload
		err := db.QueryRowContext(ctx, `SELECT share_id, event_type, provider_name, token_ref, direct_url, note
			FROM hub_bus_agent_share_events WHERE envelope_id=?`, envelopeID).
			Scan(&p.ShareID, &p.EventType, &p.ProviderName, &p.TokenRef, &p.DirectURL, &p.Note)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rows, rerr := db.QueryContext(ctx, `SELECT model_id, display_name FROM hub_bus_agent_share_models WHERE envelope_id=?`, envelopeID)
		if rerr == nil {
			defer rows.Close()
			for rows.Next() {
				var m AgentShareModel
				if serr := rows.Scan(&m.ModelID, &m.DisplayName); serr == nil {
					p.Models = append(p.Models, m)
				}
			}
		}
		return p, nil
	case TopicAssetShare:
		var p AssetShareEventPayload
		err := db.QueryRowContext(ctx, `SELECT asset_kind, asset_id, title, visibility_scope, grant_id, expires_at
			FROM hub_bus_asset_share_events WHERE envelope_id=?`, envelopeID).
			Scan(&p.AssetKind, &p.AssetID, &p.Title, &p.VisibilityScope, &p.GrantID, &p.ExpiresAt)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return p, err
	case TopicAuthz:
		var p AuthzEventPayload
		err := db.QueryRowContext(ctx, `SELECT permission_key, subject_type, subject_id, effect, expires_at
			FROM hub_bus_authz_events WHERE envelope_id=?`, envelopeID).
			Scan(&p.PermissionKey, &p.SubjectType, &p.SubjectID, &p.Effect, &p.ExpiresAt)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return p, err
	case TopicFeature:
		var p FeatureEventPayload
		var enabled int
		err := db.QueryRowContext(ctx, `SELECT feature_key, enabled, version FROM hub_bus_feature_events WHERE envelope_id=?`, envelopeID).
			Scan(&p.FeatureKey, &enabled, &p.Version)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		p.Enabled = enabled != 0
		return p, err
	case TopicNotify:
		var p NotifyEventPayload
		err := db.QueryRowContext(ctx, `SELECT category, title, body, target_ref FROM hub_bus_notify_events WHERE envelope_id=?`, envelopeID).
			Scan(&p.Category, &p.Title, &p.Body, &p.TargetRef)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return p, err
	case TopicFile:
		var p FileGrantPayload
		err := db.QueryRowContext(ctx, `SELECT grant_id, asset_kind, asset_id, file_id, name, mime, sha256, size_bytes, expires_at
			FROM hub_bus_file_grants WHERE envelope_id=? LIMIT 1`, envelopeID).
			Scan(&p.GrantID, &p.AssetKind, &p.AssetID, &p.FileID, &p.Name, &p.MIME, &p.SHA256, &p.SizeBytes, &p.ExpiresAt)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return p, err
	case TopicBusSystem:
		var p DeliveryFailedPayload
		var t string
		err := db.QueryRowContext(ctx, `SELECT failed_envelope_id, failed_topic, failed_kind, state, error_code, error_msg
			FROM hub_bus_delivery_failed WHERE envelope_id=?`, envelopeID).
			Scan(&p.FailedEnvelopeID, &t, &p.FailedKind, &p.State, &p.ErrorCode, &p.ErrorMsg)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		p.FailedTopic = Topic(t)
		return p, err
	default:
		return nil, nil
	}
}

func formatRFC3339(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseRFC3339(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw)); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
	return t.UTC(), err
}

// BumpMetaVersionTx increments a named monotonic version counter inside tx.
func BumpMetaVersionTx(ctx context.Context, tx *sql.Tx, key string, now time.Time) (int64, error) {
	stamp := formatRFC3339(now)
	if _, err := tx.ExecContext(ctx, `INSERT INTO hub_bus_meta (key, version, updated_at) VALUES (?, 1, ?)
		ON CONFLICT(key) DO UPDATE SET version = version + 1, updated_at = excluded.updated_at`, key, stamp); err != nil {
		return 0, err
	}
	var v int64
	if err := tx.QueryRowContext(ctx, `SELECT version FROM hub_bus_meta WHERE key=?`, key).Scan(&v); err != nil {
		return 0, err
	}
	return v, nil
}
