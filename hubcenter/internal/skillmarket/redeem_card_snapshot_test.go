package skillmarket

import (
	"context"
	"testing"
)

func readRedeemCardRow(t *testing.T, st *Store, id string) SnapshotRedeemCard {
	t.Helper()
	var item SnapshotRedeemCard
	err := st.DB().QueryRowContext(context.Background(), `SELECT `+creditRedeemCardColumns+` FROM sm_credit_redeem_cards WHERE id = ?`, id).Scan(
		&item.ID, &item.Code, &item.Credits, &item.Status, &item.ExportedAt, &item.ExportedBy,
		&item.IssuedBy, &item.IssuedAt, &item.RedeemedByUserID, &item.RedeemedByEmail, &item.RedeemedAt,
		&item.RevokedBy, &item.RevokedAt,
	)
	if err != nil {
		t.Fatalf("read redeem card %s: %v", id, err)
	}
	return item
}

func TestLoadSnapshotRedeemCardUpsertSemantics(t *testing.T) {
	ctx := context.Background()
	base := SnapshotRedeemCard{
		ID: "card-1", Code: "CRD-1", Credits: 100, Status: "active", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z",
	}
	cases := []struct {
		name     string
		base     SnapshotRedeemCard
		incoming SnapshotRedeemCard
		want     SnapshotRedeemCard
	}{
		{
			name:     "newer export wins",
			base:     base,
			incoming: SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "active", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", ExportedAt: "2026-12-19T02:00:00Z", ExportedBy: "admin2"},
			want:     SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "active", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", ExportedAt: "2026-12-19T02:00:00Z", ExportedBy: "admin2"},
		},
		{
			name:     "older export ignored",
			base:     SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "active", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", ExportedAt: "2026-12-19T02:00:00Z", ExportedBy: "admin2"},
			incoming: SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "active", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", ExportedAt: "2026-12-19T00:30:00Z", ExportedBy: "old"},
			want:     SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "active", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", ExportedAt: "2026-12-19T02:00:00Z", ExportedBy: "admin2"},
		},
		{
			name:     "terminal incoming always wins even with older version",
			base:     SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "active", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", ExportedAt: "2026-12-19T05:00:00Z"},
			incoming: SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "redeemed", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", RedeemedAt: "2026-12-19T01:30:00Z", RedeemedByUserID: "u1", RedeemedByEmail: "u1@example.com"},
			want:     SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "redeemed", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", RedeemedAt: "2026-12-19T01:30:00Z", RedeemedByUserID: "u1", RedeemedByEmail: "u1@example.com"},
		},
		{
			name:     "stale active cannot downgrade revoked",
			base:     SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "revoked", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", RevokedAt: "2026-12-19T03:00:00Z", RevokedBy: "peer-admin"},
			incoming: base,
			want:     SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "revoked", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", RevokedAt: "2026-12-19T03:00:00Z", RevokedBy: "peer-admin"},
		},
		{
			name:     "older terminal ignored",
			base:     SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "revoked", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", RevokedAt: "2026-12-19T03:00:00Z", RevokedBy: "peer-admin"},
			incoming: SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "redeemed", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", RedeemedAt: "2026-12-19T02:00:00Z", RedeemedByUserID: "u1"},
			want:     SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "revoked", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", RevokedAt: "2026-12-19T03:00:00Z", RevokedBy: "peer-admin"},
		},
		{
			name:     "newer terminal wins",
			base:     SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "redeemed", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", RedeemedAt: "2026-12-19T02:00:00Z", RedeemedByUserID: "u1"},
			incoming: SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "revoked", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", RevokedAt: "2026-12-19T03:00:00Z", RevokedBy: "peer-admin"},
			want:     SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "revoked", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", RevokedAt: "2026-12-19T03:00:00Z", RevokedBy: "peer-admin"},
		},
		{
			name:     "same version tie-break prefers revoked status over redeemed",
			base:     SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "redeemed", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", RedeemedAt: "2026-12-19T02:00:00Z", RedeemedByUserID: "u1"},
			incoming: SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "revoked", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", RevokedAt: "2026-12-19T02:00:00Z", RevokedBy: "peer-admin"},
			want:     SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "revoked", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", RevokedAt: "2026-12-19T02:00:00Z", RevokedBy: "peer-admin"},
		},
		{
			name:     "same version tie-break prefers higher exported_by",
			base:     SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "active", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", ExportedAt: "2026-12-19T02:00:00Z", ExportedBy: "a"},
			incoming: SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "active", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", ExportedAt: "2026-12-19T02:00:00Z", ExportedBy: "b"},
			want:     SnapshotRedeemCard{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "active", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z", ExportedAt: "2026-12-19T02:00:00Z", ExportedBy: "b"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := newTestStore(t)
			if err := st.LoadSnapshot(ctx, &Snapshot{RedeemCards: []SnapshotRedeemCard{tc.base}}); err != nil {
				t.Fatalf("LoadSnapshot(base) error = %v", err)
			}
			if err := st.LoadSnapshot(ctx, &Snapshot{RedeemCards: []SnapshotRedeemCard{tc.incoming}}); err != nil {
				t.Fatalf("LoadSnapshot(incoming) error = %v", err)
			}
			got := readRedeemCardRow(t, st, "card-1")
			if got != tc.want {
				t.Fatalf("card = %#v, want %#v", got, tc.want)
			}
		})
	}
}
