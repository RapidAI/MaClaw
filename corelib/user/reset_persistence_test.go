package user

import (
	"path/filepath"
	"testing"
)

// 删过这件事要活得比进程久。
//
// 删除标记（ClearedAt）跟画像一起落盘：用户在这台机器上删掉一条偏好，
// 重启之后这条删除不能丢 —— 丢了的话，重启后这份画像又被推上云，另一台
// 机器拉回来时又看到那条旧偏好，用户等于没删。
//
// 这一条钉的是存储层：删除时刻跟值、证据一样要写进 SQLite 的维度行
// （cleared_at_unix_nano），读回来时还在。
func TestResetDimensionKeepsTheDeletionMarkerAfterReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}

	if err := m.CorrectDimension(DimensionCommunicationStyle, "简短"); err != nil {
		t.Fatalf("CorrectDimension: %v", err)
	}
	if err := m.Save(); err != nil {
		t.Fatalf("save before reset: %v", err)
	}
	if err := m.ResetDimension(DimensionCommunicationStyle); err != nil {
		t.Fatalf("ResetDimension: %v", err)
	}
	if err := m.Save(); err != nil {
		t.Fatalf("save after reset: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	// 重开一份：读回来的画像里，那条删除还在。
	reloaded, err := NewModel(path)
	if err != nil {
		t.Fatalf("reload model: %v", err)
	}
	defer func() { _ = reloaded.Close() }()

	dim, ok := reloaded.DimensionSnapshot(DimensionCommunicationStyle)
	if !ok {
		t.Fatal("communication style dimension missing after reload")
	}
	if dim.DisplayValue() != "" {
		t.Fatalf("value = %q, want it empty after the reset", dim.DisplayValue())
	}
	if dim.ClearedAt == nil {
		t.Fatal("the deletion marker was lost after reload —— 重启后这次删除等于没发生")
	}
}
