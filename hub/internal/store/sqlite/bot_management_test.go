package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func openBotMgmtTestProvider(t *testing.T) *Provider {
	t.Helper()
	provider, err := NewProvider(Config{
		DSN:               filepath.Join(t.TempDir(), "botmgmt_test_db"),
		WAL:               true,
		BusyTimeoutMS:     5000,
		ReadMaxOpenConns:  4,
		WriteMaxOpenConns: 1,
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	t.Cleanup(func() { _ = provider.Close() })
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}
	return provider
}

func TestBotManagementRepositoryDomainSplitEncryptionAndCAS(t *testing.T) {
	ctx := context.Background()
	provider := openBotMgmtTestProvider(t)
	st := NewStore(provider)
	repoProvider, ok := st.System.(store.BotManagementRepositoryProvider)
	if !ok {
		t.Fatal("sqlite systemRepo does not implement BotManagementRepositoryProvider")
	}
	repo := repoProvider.BotManagementRepository()
	if repo == nil {
		t.Fatal("BotManagementRepository returned nil")
	}

	tenantID := "tenant_split_sqlite"
	limit := 2
	legacyKey := "tenant:" + tenantID + ":bot_management"
	if err := st.System.Set(ctx, legacyKey, `{"base_url":"legacy"}`); err != nil {
		t.Fatal(err)
	}

	initState := &store.BotManagementState{
		Meta: store.BotManagementMeta{
			TenantID:               tenantID,
			BaseURL:                "srv-main",
			MaClawTenantID:         "mc-1",
			DefaultDesktopBotLimit: &limit,
			ExtraJSON:              `{"primary_bot":{"u1":"bot_1"}}`,
		},
		Bots: []store.BotManagementBotRow{
			{BotID: "bot_1", Name: "Alpha", InstanceID: "inst_1", OwnerUserID: "u1", DesktopMode: "isolated"},
		},
		Grants: []store.BotManagementGrantRow{
			{GrantID: "g_1", Scope: "user", TargetID: "u1", DesktopBotLimit: &limit},
		},
		DesktopState: &store.BotManagementDesktopStateRow{
			PinsJSON: `{"p1":{"held_by_bot":"bot_1"}}`,
		},
		IncludeDesktopState: true,
		Secrets: []store.BotManagementSecretRow{
			{SecretKind: "admin_secret", SecretKey: "", Plaintext: "super-secret-admin-key"},
			{SecretKind: "llm_provider_key", SecretKey: "lp_1", Plaintext: "sk-secret-llm-key"},
		},
	}

	ver, err := repo.ImportFromLegacy(ctx, tenantID, legacyKey, initState)
	if err != nil {
		t.Fatalf("ImportFromLegacy: %v", err)
	}
	if ver != 1 {
		t.Fatalf("version = %d, want 1", ver)
	}
	// Legacy key must be removed.
	if raw, err := st.System.Get(ctx, legacyKey); err != nil || raw != "" {
		t.Fatalf("legacy key not deleted: raw=%q err=%v", raw, err)
	}

	// Verify ciphertext at rest contains no plaintext.
	rows, err := provider.Read.Query(`SELECT secret_kind, ciphertext FROM bot_management_secrets WHERE tenant_id = ?`, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var kind, ct string
		if err := rows.Scan(&kind, &ct); err != nil {
			t.Fatal(err)
		}
		count++
		if !strings.HasPrefix(ct, botSecretsCipherPref) {
			t.Fatalf("secret %s missing cipher prefix: %q", kind, ct)
		}
		if strings.Contains(ct, "super-secret-admin-key") || strings.Contains(ct, "sk-secret-llm-key") {
			t.Fatalf("secret %s stored plaintext in SQLite", kind)
		}
	}
	if count != 2 {
		t.Fatalf("secret rows = %d, want 2", count)
	}

	// Load and verify round-trip decryption.
	loaded, found, err := repo.Load(ctx, tenantID)
	if err != nil || !found {
		t.Fatalf("Load found=%v err=%v", found, err)
	}
	if loaded.Version != 1 || len(loaded.Bots) != 1 || len(loaded.Grants) != 1 || len(loaded.Secrets) != 2 {
		t.Fatalf("loaded state mismatch: %+v", loaded)
	}

	// CAS write succeeds on expected version 1 -> 2, fails on stale version 1.
	loaded.Meta.BaseURL = "srv-v2"
	newVer, err := repo.SaveCAS(ctx, tenantID, 1, loaded)
	if err != nil || newVer != 2 {
		t.Fatalf("SaveCAS v1->v2: ver=%d err=%v", newVer, err)
	}
	loaded.Meta.BaseURL = "srv-stale"
	if _, err := repo.SaveCAS(ctx, tenantID, 1, loaded); !errors.Is(err, store.ErrBotManagementVersionConflict) {
		t.Fatalf("stale SaveCAS err = %v, want ErrBotManagementVersionConflict", err)
	}

	// Independent DesktopState CAS write must not bump meta version.
	dsRow, dsFound, err := repo.LoadDesktopState(ctx, tenantID)
	if err != nil || !dsFound {
		t.Fatalf("LoadDesktopState found=%v err=%v", dsFound, err)
	}
	dsRow.PinsJSON = `{"p2":{"held_by_bot":"bot_1"}}`
	dsVer, err := repo.SaveDesktopStateCAS(ctx, tenantID, dsRow.Version, dsRow)
	if err != nil || dsVer != dsRow.Version+1 {
		t.Fatalf("SaveDesktopStateCAS ver=%d err=%v", dsVer, err)
	}
	if _, err := repo.SaveDesktopStateCAS(ctx, tenantID, dsRow.Version, dsRow); !errors.Is(err, store.ErrBotManagementVersionConflict) {
		t.Fatalf("stale SaveDesktopStateCAS err = %v, want ErrBotManagementVersionConflict", err)
	}
	afterMeta, _, err := repo.Load(ctx, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	if afterMeta.Version != 2 {
		t.Fatalf("meta version changed by desktop state write: got %d, want 2", afterMeta.Version)
	}
}
