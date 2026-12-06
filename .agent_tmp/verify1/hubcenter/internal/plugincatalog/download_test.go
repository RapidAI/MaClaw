package plugincatalog

import (
	"context"
	"errors"
	"testing"
)

func TestDownloadServesFreeAndOwnedZip(t *testing.T) {
	svc, _, user := newCatalogTest(t)
	ctx := context.Background()
	free, err := svc.SaveCatalog(ctx, Package{
		Name: "free-plugin", Pricing: "free", Zip: []byte("free-zip"), Signature: "ed25519:aa:bb",
	}, []string{"tool.deny"})
	if err != nil {
		t.Fatal(err)
	}
	paid, err := svc.SaveCatalog(ctx, Package{
		Name: "paid-plugin", Pricing: "paid", Price: 12, Zip: []byte("paid-zip"), Signature: "ed25519:cc:dd",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Download(ctx, "", free.ID); !errors.Is(err, ErrPluginDownloadDenied) {
		t.Fatalf("anonymous free: %v", err)
	}
	if _, err := svc.Download(ctx, "other-buyer", paid.ID); !errors.Is(err, ErrPluginDownloadDenied) {
		t.Fatalf("unowned paid: %v", err)
	}
	got, err := svc.Download(ctx, "other-buyer", free.ID)
	if err != nil || string(got.Zip) != "free-zip" || got.ApprovedPermissions != `["tool.deny"]` {
		t.Fatalf("free download %+v %v", got, err)
	}
	if _, err := svc.Purchase(ctx, user.ID, user.Email, paid.ID); err != nil {
		t.Fatal(err)
	}
	got, err = svc.Download(ctx, user.ID, paid.ID)
	if err != nil || string(got.Zip) != "paid-zip" {
		t.Fatalf("owned download %+v %v", got, err)
	}
	var suites int
	if err := svc.db.QueryRow(`SELECT COUNT(*) FROM sm_suite_purchases`).Scan(&suites); err != nil || suites != 0 {
		t.Fatalf("suite purchases %d %v", suites, err)
	}
	if _, err := svc.db.Exec(`UPDATE hc_plugin_catalog SET approved_permissions=? WHERE id=?`, "{}", free.ID); err != nil {
		t.Fatal(err)
	}
	got, err = svc.Download(ctx, "other-buyer", free.ID)
	if err != nil || got.ApprovedPermissions != "{}" || string(got.Zip) != "free-zip" {
		t.Fatalf("stored object approval %+v %v", got, err)
	}
}
