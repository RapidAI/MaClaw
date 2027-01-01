package skillmarket

import (
	"context"
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func TestEnsureAccountDoesNotMintVouchers(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, err := NewStore(db, db)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewUserService(store, nil)
	user, err := svc.EnsureAccount(context.Background(), "fresh@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if user.Status != "unverified" {
		t.Fatalf("status=%q, want unverified", user.Status)
	}
	if user.VoucherCount != 0 {
		t.Fatalf("voucher_count=%d, want 0", user.VoucherCount)
	}
}
