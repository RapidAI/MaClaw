package user

import (
	"path/filepath"
	"testing"
	"time"
)

// runtimeExpiredDimension 造一条「运行期过了 TTL、但还没结算过」的维度。
//
// 过期标记故意留空：以前只在**载入时**结算（`NewModelForOwner` →
// `ExpireStale`），于是开着机器跑上几个月，那条早就过了 TTL 的结论还带着
// 原来的置信度 —— §15.3 说的「过期 = 置信度归零」一直没兑现（§19.73）。
func runtimeExpiredDimension(value string, age time.Duration) Dimension {
	return Dimension{
		Value:      value,
		Confidence: 0.8,
		UpdatedAt:  time.Now().Add(-age),
	}
}

// 落盘要结算过期：置信度归零、过期标记写上 —— 不用等下次重启。
func TestSaveSettlesRuntimeExpiry(t *testing.T) {
	m := newTestModel(t)
	if err := m.SetDimension(DimensionCurrentGoals, runtimeExpiredDimension("写周报", 30*24*time.Hour)); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := m.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionCurrentGoals)
	if dim.ExpiredAt == nil {
		t.Fatal("the expired mark was not written on save —— 过期是运行期的事，不能等重启")
	}
	if dim.Confidence != 0 {
		t.Fatalf("confidence = %f, want 0 —— 过期就是置信度归零（§15.3）", dim.Confidence)
	}
	if dim.Value != "写周报" {
		t.Fatalf("value = %q, want 写周报 —— 过期不等于删除", dim.Value)
	}
}

// 没过期的那条不动：结算不能顺手把新鲜结论也归零。
func TestSaveKeepsFreshDimensionsIntact(t *testing.T) {
	m := newTestModel(t)
	if err := m.SetDimension(DimensionCurrentGoals, runtimeExpiredDimension("写周报", time.Hour)); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := m.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionCurrentGoals)
	if dim.ExpiredAt != nil {
		t.Fatal("a fresh dimension must not be marked expired")
	}
	if dim.Confidence != 0.8 {
		t.Fatalf("confidence = %f, want 0.8 —— 结算不能碰没过期的那条", dim.Confidence)
	}
}

// 结算要**落进磁盘**：存盘那份就是过期的，不是只在内存里算一遍。
func TestSavePersistsTheExpiryState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	m, err := NewModel(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetDimension(DimensionCurrentGoals, runtimeExpiredDimension("写周报", 30*24*time.Hour)); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := m.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := openUserModelStoreReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	profile, err := loadUserProfile(store.db)
	if err != nil {
		t.Fatal(err)
	}
	dim, ok := ProfileDimension(profile, DimensionCurrentGoals)
	if !ok {
		t.Fatal("dimension missing in the stored profile")
	}
	if dim.ExpiredAt == nil {
		t.Fatal("the stored profile has no expired mark —— 存盘那份就是过期的")
	}
	if dim.Confidence != 0 {
		t.Fatalf("stored confidence = %f, want 0", dim.Confidence)
	}
}

// 用户确认过的与雷区永不过期（§15.3、D18）：结算也不能碰它们。
func TestSaveNeverExpiresConfirmedOrTaboo(t *testing.T) {
	m := newTestModel(t)
	confirmed := runtimeExpiredDimension("写周报", 100*24*time.Hour)
	confirmed.UserConfirmed = true
	if err := m.SetDimension(DimensionCurrentGoals, confirmed); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := m.SetDimension(DimensionTaboos, runtimeExpiredDimension("PDF", 1000*24*time.Hour)); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := m.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionCurrentGoals)
	if dim.ExpiredAt != nil {
		t.Fatal("a user-confirmed dimension must never expire")
	}
	if dim.Confidence != 0.8 {
		t.Fatalf("confidence = %f, want 0.8", dim.Confidence)
	}
	taboo, _ := m.DimensionSnapshot(DimensionTaboos)
	if taboo.ExpiredAt != nil {
		t.Fatal("a taboo must never expire (D18)")
	}
	if taboo.Confidence != 0.8 {
		t.Fatalf("taboo confidence = %f, want 0.8", taboo.Confidence)
	}
}

// 结算之后用户又说了这一维 → 过期标记撤掉、置信度重新算（回归护栏）。
func TestSaveAfterANewValueKeepsItFresh(t *testing.T) {
	m := newTestModel(t)
	if err := m.SetDimension(DimensionCurrentGoals, runtimeExpiredDimension("写周报", 30*24*time.Hour)); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := m.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := m.UpdateDimension(DimensionCurrentGoals, "把登录做完", normalizeEvidence("pattern")); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionCurrentGoals)
	if dim.ExpiredAt != nil {
		t.Fatal("the expired mark survived a new value —— 这一维永远不进提示词（§15.3）")
	}
	if dim.IsExpired(time.Now(), DimensionTTL(DimensionCurrentGoals)) {
		t.Fatal("the dimension is still expired after a new value")
	}
	if dim.Confidence <= 0 {
		t.Fatalf("confidence = %f, want > 0 —— 新证据到了就该重新算", dim.Confidence)
	}
}
