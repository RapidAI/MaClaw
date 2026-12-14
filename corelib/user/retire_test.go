package user

// 任务级画像的退休原语：汇总 + 回收（§19.120）。

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 汇总：任务里的结论进得去。
func TestMergeProfileIntoCarriesTheConclusions(t *testing.T) {
	base := filepath.Join(t.TempDir(), "user_model.json")
	task, err := NewModelForOwner(base, "desktop-user:D:/tasks/t1")
	if err != nil {
		t.Fatalf("NewModelForOwner: %v", err)
	}
	if err := task.UpdateDimension(DimensionDeliveryPreferences, "PDF", Evidence{
		Observation: "中文关键词命中: PDF",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	taskProfile := task.GetProfile()

	desktop, err := NewModelForOwner(base, DesktopOwnerID)
	if err != nil {
		t.Fatalf("NewModelForOwner: %v", err)
	}
	merged, err := desktop.MergeProfileInto(taskProfile)
	if err != nil {
		t.Fatalf("MergeProfileInto: %v", err)
	}
	if merged == 0 {
		t.Fatal("一条都没并进去")
	}
	desktopProfile := desktop.GetProfile()
	if got := desktopProfile.DeliveryPreferences.DisplayValue(); got != "PDF" {
		t.Fatalf("结论没并进主档案: %q", got)
	}
}

// **用户亲口说的压过一切**（§2.4 规矩二）：主档案里 user_confirmed 的那条
// 不该被任务级画像的自动推断覆盖。
func TestMergeProfileIntoDoesNotOverrideTheUserConfirmedConclusion(t *testing.T) {
	base := filepath.Join(t.TempDir(), "user_model.json")
	task, err := NewModelForOwner(base, "desktop-user:D:/tasks/t1")
	if err != nil {
		t.Fatalf("NewModelForOwner: %v", err)
	}
	if err := task.UpdateDimension(DimensionDeliveryPreferences, "HTML", Evidence{
		Observation: "中文关键词命中: HTML",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	taskProfile := task.GetProfile()

	desktop, err := NewModelForOwner(base, DesktopOwnerID)
	if err != nil {
		t.Fatalf("NewModelForOwner: %v", err)
	}
	if err := desktop.CorrectDimension(DimensionDeliveryPreferences, "PDF"); err != nil {
		t.Fatalf("CorrectDimension: %v", err)
	}
	if _, err := desktop.MergeProfileInto(taskProfile); err != nil {
		t.Fatalf("MergeProfileInto: %v", err)
	}
	desktopProfile := desktop.GetProfile()
	if got := desktopProfile.DeliveryPreferences.DisplayValue(); got != "PDF" {
		t.Fatalf("用户亲口说的结论被覆盖了: %q", got)
	}
}

// 存储登记了自己的主人 —— 退休时认得出谁。
func TestOwnerStorePathsAndOwnerIDOfStore(t *testing.T) {
	base := filepath.Join(t.TempDir(), "user_model.json")
	ownerID := "desktop-user:D:/tasks/t1"
	model, err := NewModelForOwner(base, ownerID)
	if err != nil {
		t.Fatalf("NewModelForOwner: %v", err)
	}
	if err := model.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := model.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	paths, err := OwnerStorePaths(base)
	if err != nil {
		t.Fatalf("OwnerStorePaths: %v", err)
	}
	if len(paths) != 1 {
		t.Fatalf("应该只有一份助手身份存储: %v", paths)
	}
	got, err := OwnerIDOfStore(paths[0])
	if err != nil {
		t.Fatalf("OwnerIDOfStore: %v", err)
	}
	if got != ownerID {
		t.Fatalf("存储认错了主人: %q", got)
	}
}

// 回收：文件真的没了。
func TestDeleteOwnerStoreRemovesTheFiles(t *testing.T) {
	base := filepath.Join(t.TempDir(), "user_model.json")
	ownerID := "desktop-user:D:/tasks/t1"
	model, err := NewModelForOwner(base, ownerID)
	if err != nil {
		t.Fatalf("NewModelForOwner: %v", err)
	}
	if err := model.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := model.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	storePath := OwnerStorePath(base, ownerID)
	dbPath := userModelDBPath(storePath)
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("存储没建出来: %v", err)
	}
	if err := DeleteOwnerStore(storePath); err != nil {
		t.Fatalf("DeleteOwnerStore: %v", err)
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("存储还在: %s", dbPath)
	}
}

// **认不出来就不动**：没登记主人的存储（老存储）不能被误当成孤儿。
func TestOwnerIDOfStoreIsEmptyForAnUnregisteredStore(t *testing.T) {
	base := filepath.Join(t.TempDir(), "user_model.json")
	storePath := OwnerStorePath(base, "desktop-user:D:/tasks/t1")
	if err := os.MkdirAll(filepath.Dir(userModelDBPath(storePath)), 0o755); err != nil {
		t.Fatal(err)
	}
	// 只建一个空库（没有登记主人）。
	store, err := openUserModelStore(storePath, false)
	if err != nil {
		t.Fatalf("openUserModelStore: %v", err)
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := OwnerIDOfStore(storePath)
	if err != nil {
		t.Fatalf("OwnerIDOfStore: %v", err)
	}
	if got != "" {
		t.Fatalf("没登记主人的存储不该认出主人: %q", got)
	}
}

// 批量队列文件**不是**存储 —— 通配符不能把它捞进来（当成存储去删，就是
// 「把用户说过的话弄丢」，§18.3）。
func TestOwnerStorePathsIgnoresTheQueueFiles(t *testing.T) {
	base := filepath.Join(t.TempDir(), "user_model.json")
	ownerID := "desktop-user:D:/tasks/t1"
	model, err := NewModelForOwner(base, ownerID)
	if err != nil {
		t.Fatalf("NewModelForOwner: %v", err)
	}
	if err := model.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := model.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	queuePath := OwnerStorePath(base, ownerID) + ".batch-queue.json"
	if err := os.WriteFile(queuePath, []byte(`{"observations":[]}`), 0o644); err != nil {
		t.Fatalf("write queue: %v", err)
	}

	paths, err := OwnerStorePaths(base)
	if err != nil {
		t.Fatalf("OwnerStorePaths: %v", err)
	}
	for _, path := range paths {
		if path == queuePath {
			t.Fatalf("队列文件被当成了存储: %s", path)
		}
	}
	if len(paths) != 1 {
		t.Fatalf("应该只有一份助手身份存储: %v", paths)
	}
}

func TestMergeProfileIntoPropagatesWholeDimensionClear(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	older := now.Add(-time.Hour)
	base := filepath.Join(t.TempDir(), "user_model.json")

	desktop, err := NewModelForOwner(base, DesktopOwnerID)
	if err != nil {
		t.Fatalf("NewModelForOwner(desktop): %v", err)
	}
	defer desktop.Close()
	if err := desktop.SetDimension(DimensionDeliveryPreferences, Dimension{
		Values:         []string{"PDF"},
		Value:          "PDF",
		Confidence:     0.8,
		UpdatedAt:      older,
		ValueUpdatedAt: map[string]time.Time{"PDF": older},
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}

	clearedAt := now
	taskProfile := Profile{
		DeliveryPreferences: Dimension{
			UpdatedAt: now,
			ClearedAt: &clearedAt,
		},
	}
	merged, err := desktop.MergeProfileInto(taskProfile)
	if err != nil {
		t.Fatalf("MergeProfileInto: %v", err)
	}
	if merged == 0 {
		t.Fatal("expected whole-dimension clear to be merged")
	}
	p := desktop.GetProfile()
	if got := p.DeliveryPreferences.DisplayValue(); got != "" {
		t.Fatalf("expected desktop dimension cleared by newer task reset, got %q", got)
	}
	if p.DeliveryPreferences.ClearedAt == nil {
		t.Fatal("expected ClearedAt preserved after merging whole-dimension clear")
	}
}
