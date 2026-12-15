package plugincatalog

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/skillmarket"
	_ "modernc.org/sqlite"
)

// testPluginZip builds a minimal valid plugin source zip.
func testPluginZip(t *testing.T, tag string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("name: " + tag + "\ntype: go_module\nmanifest_version: 1\n")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestListShowsEveryVisibleRowToASignedInBuyerAndOnlyFreeRowsAnonymously(t *testing.T) {
	svc, _, _ := newCatalogTest(t)
	ctx := context.Background()
	for _, row := range []Package{
		{Name: "free-one", Pricing: "free", Price: 0, Zip: testPluginZip(t, "free")},
		{Name: "paid-one", Pricing: "paid", Price: 40, Zip: testPluginZip(t, "paid")},
		{Name: "sub-one", Pricing: "subscription", Price: 15, Zip: testPluginZip(t, "sub")},
		{Name: "free-mium", Pricing: "freemium", Price: 9, Zip: testPluginZip(t, "mium")},
	} {
		if _, err := svc.SaveCatalog(ctx, row, nil); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := svc.Submit(ctx, Package{Name: "waiting", Zip: testPluginZip(t, "waiting"), Permissions: []string{"tool.deny"}})
	if err != nil || pending.Status != "pending" {
		t.Fatalf("submission %+v %v", pending, err)
	}
	anon, err := svc.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(anon) != 1 || anon[0].Name != "free-one" || anon[0].Owned {
		t.Fatalf("anon %+v", anon)
	}
	signed, err := svc.List(ctx, "buyer-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(signed) != 4 {
		t.Fatalf("signed len %d", len(signed))
	}
	byName := map[string]CatalogItem{}
	for _, item := range signed {
		byName[item.Name] = item
		blob, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(blob), "package_zip") || strings.Contains(string(blob), "status") {
			t.Fatalf("catalog row leaked zip or status: %s", blob)
		}
	}
	if byName["paid-one"].Price != 40 || byName["paid-one"].Pricing != "paid" || len(byName["paid-one"].ApprovedPermissions) != 0 {
		t.Fatalf("paid %+v", byName["paid-one"])
	}
	if byName["sub-one"].Pricing != "subscription" || byName["free-mium"].Pricing != "freemium" {
		t.Fatalf("labels %+v %+v", byName["sub-one"], byName["free-mium"])
	}
}

func TestPurchaseRefundsTheSameAmountWhenTheInsertFails(t *testing.T) {
	svc, credits, user := newCatalogTest(t)
	ctx := context.Background()
	item, err := svc.SaveCatalog(ctx, Package{Name: "paid-one", Pricing: "paid", Price: 40, Zip: testPluginZip(t, "paid-one")}, []string{"tool.deny"})
	if err != nil {
		t.Fatal(err)
	}
	var purchaseID string
	testInsertPurchase = func(ctx context.Context, id string) error {
		purchaseID = id
		bal, err := credits.GetBalance(ctx, user.ID)
		if err != nil {
			t.Fatal(err)
		}
		if bal != 60 {
			t.Fatalf("debit must happen before insert, balance %d", bal)
		}
		return errors.New("insert failed")
	}
	t.Cleanup(func() { testInsertPurchase = nil })
	_, err = svc.Purchase(ctx, user.ID, user.Email, item.ID)
	if err == nil || !strings.Contains(err.Error(), "insert failed") {
		t.Fatalf("err %v", err)
	}
	bal, err := credits.GetBalance(ctx, user.ID)
	if err != nil || bal != 100 {
		t.Fatalf("balance %d %v", bal, err)
	}
	var debitN, refundN int
	if err := svc.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sm_credits_transactions WHERE purchase_id=? AND type='purchase' AND skill_id=? AND amount=-40`, purchaseID, item.ID).Scan(&debitN); err != nil || debitN != 1 {
		t.Fatalf("debit rows %d %v", debitN, err)
	}
	if err := svc.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sm_credits_transactions WHERE purchase_id=? AND type='refund' AND description=? AND skill_id=? AND amount=40 AND balance=100`, purchaseID, "rollback failed plugin purchase", item.ID).Scan(&refundN); err != nil || refundN != 1 {
		t.Fatalf("refund rows %d %v", refundN, err)
	}
	var earningN int
	if err := svc.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sm_credits_transactions WHERE purchase_id=? AND type='earning'`, purchaseID).Scan(&earningN); err != nil || earningN != 0 {
		t.Fatalf("earning rows %d %v", earningN, err)
	}
	var settled int64
	if err := svc.db.QueryRowContext(ctx, `SELECT settled_credits FROM sm_users WHERE id=?`, user.ID).Scan(&settled); err != nil || settled != 0 {
		t.Fatalf("settled credits %d %v", settled, err)
	}
	var purchases int
	if err := svc.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM hc_plugin_purchases`).Scan(&purchases); err != nil || purchases != 0 {
		t.Fatalf("purchases %d %v", purchases, err)
	}
	var suiteRows int
	if err := svc.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sm_suite_purchases`).Scan(&suiteRows); err != nil || suiteRows != 0 {
		t.Fatalf("suite purchase rows %d %v", suiteRows, err)
	}
}

func TestSubsetReuploadReplacesTheZipAndANewAdvancedNameLeavesIt(t *testing.T) {
	svc, _, _ := newCatalogTest(t)
	ctx := context.Background()
	oldZip := testPluginZip(t, "old")
	newZip := testPluginZip(t, "new")
	heldZip := testPluginZip(t, "held")
	item, err := svc.SaveCatalog(ctx, Package{Name: "hello", Version: "1", Pricing: "free", Zip: oldZip, Signature: "sig-old"}, []string{"tool.deny", "prompt.append"})
	if err != nil {
		t.Fatal(err)
	}
	replaced, err := svc.Submit(ctx, Package{Name: "hello", Version: "2", Zip: newZip, Signature: "sig-new", Permissions: []string{"tool.deny"}})
	if err != nil {
		t.Fatal(err)
	}
	if replaced.Status != "listed" {
		t.Fatalf("status %s", replaced.Status)
	}
	zip, err := svc.CatalogZip(ctx, item.ID)
	if err != nil || !bytes.Equal(zip, newZip) {
		t.Fatalf("zip %q %v", zip, err)
	}
	got, err := svc.Get(ctx, item.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.ApprovedPermissions, ",") != "tool.deny" || got.Version != "2" {
		t.Fatalf("after subset %+v", got)
	}
	held, err := svc.Submit(ctx, Package{Name: "hello", Version: "3", Zip: heldZip, Signature: "sig-held", Permissions: []string{"tool.deny", "coding.tools"}})
	if err != nil {
		t.Fatal(err)
	}
	if held.Status != "pending" {
		t.Fatalf("new permission status %s", held.Status)
	}
	zip, err = svc.CatalogZip(ctx, item.ID)
	if err != nil || !bytes.Equal(zip, newZip) {
		t.Fatalf("zip changed to %q %v", zip, err)
	}
}

func TestReviewListFreezesTheCheckedSetAndRejectKeepsTheCatalogRow(t *testing.T) {
	svc, _, _ := newCatalogTest(t)
	ctx := context.Background()
	srcZip := testPluginZip(t, "src")
	sub, err := svc.Submit(ctx, Package{Name: "hello", Version: "1", Zip: srcZip, Signature: "sig", Permissions: []string{"tool.deny", "prompt.append"}})
	if err != nil {
		t.Fatal(err)
	}
	listed, err := svc.Review(ctx, sub.ID, "list", "ok", []string{"tool.deny"})
	if err != nil {
		t.Fatal(err)
	}
	if listed.Status != "listed" {
		t.Fatalf("status %s", listed.Status)
	}
	rows, err := svc.List(ctx, "buyer")
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows %+v %v", rows, err)
	}
	if strings.Join(rows[0].ApprovedPermissions, ",") != "tool.deny" {
		t.Fatalf("frozen %+v", rows[0].ApprovedPermissions)
	}
	again, err := svc.Submit(ctx, Package{Name: "hello", Version: "9", Zip: testPluginZip(t, "other"), Permissions: []string{"session.context"}})
	if err != nil {
		t.Fatal(err)
	}
	rejected, err := svc.Review(ctx, again.ID, "reject", "no", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rejected.Status != "rejected" {
		t.Fatalf("reject %s", rejected.Status)
	}
	zip, err := svc.CatalogZip(ctx, rows[0].ID)
	if err != nil || !bytes.Equal(zip, srcZip) {
		t.Fatalf("catalog zip %q %v", zip, err)
	}
	visible, err := svc.List(ctx, "buyer")
	if err != nil || len(visible) != 1 || visible[0].Version != "1" {
		t.Fatalf("visible %+v %v", visible, err)
	}
}

func TestPaidLabelWithNonPositivePriceFailsSave(t *testing.T) {
	svc, _, _ := newCatalogTest(t)
	_, err := svc.SaveCatalog(context.Background(), Package{Name: "bad", Pricing: "paid", Price: 0, Zip: []byte("z")}, nil)
	if err == nil || !strings.Contains(err.Error(), "price") {
		t.Fatal(err)
	}
}

func newCatalogTest(t *testing.T) (*Service, *skillmarket.CreditsService, *skillmarket.SkillMarketUser) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "plugin-catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA busy_timeout=3000`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, err := skillmarket.NewStore(db, db)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	user := &skillmarket.SkillMarketUser{
		ID: "buyer-1", Email: "buyer@example.test", Status: "verified",
		Credits: 100, CreatedAt: now, UpdatedAt: now,
	}
	if err := store.CreateUser(context.Background(), user); err != nil {
		t.Fatal(err)
	}
	credits := skillmarket.NewCreditsService(store)
	return NewService(db, credits), credits, user
}
