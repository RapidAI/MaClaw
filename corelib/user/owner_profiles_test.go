package user

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 本机除桌面主档案之外还有哪些助手身份的画像（§19.77）。
//
// 核对面以前只报桌面那一份 —— 任务级身份各留一份（owner id = 任务的工作
// 目录），于是「本机有 5 份画像、核对面说 dimensions=4」这件事没人看得见。
func TestLocalOwnerProfilesFindsOtherOwnerStores(t *testing.T) {
	base := filepath.Join(t.TempDir(), "user_model.json")

	owner, err := NewModelForOwner(base, "desktop-user:D:/tasks/北京天气-生成pdf")
	if err != nil {
		t.Fatalf("NewModelForOwner: %v", err)
	}
	if err := owner.UpdateDimension(DimensionDeliveryPreferences, "PDF", Evidence{
		Observation: "中文关键词命中: PDF",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	if err := owner.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := owner.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	profiles, err := LocalOwnerProfiles(base)
	if err != nil {
		t.Fatalf("LocalOwnerProfiles: %v", err)
	}
	if len(profiles) != 1 {
		t.Fatalf("expected one owner store, got %d: %+v", len(profiles), profiles)
	}
	if profiles[0].Dimensions != 1 {
		t.Fatalf("the owner store's dimension count is wrong: %+v", profiles[0])
	}
	if profiles[0].DimensionNames[0] != DimensionDeliveryPreferences {
		t.Fatalf("the owner store's dimension name is wrong: %+v", profiles[0])
	}
	// **只报文件名，不报路径**：owner id 里有本机路径（§4.6）。
	if strings.ContainsAny(profiles[0].StoreName, "/\\") {
		t.Fatalf("the store name must not carry a path: %q", profiles[0].StoreName)
	}
	if !strings.Contains(profiles[0].StoreName, ".owner-") {
		t.Fatalf("the store name must show it is an owner store: %q", profiles[0].StoreName)
	}
}

// 桌面主档案不在「其它助手身份」这一栏里 —— 它自己有一栏。
func TestLocalOwnerProfilesExcludesTheDesktopProfile(t *testing.T) {
	base := filepath.Join(t.TempDir(), "user_model.json")
	desktop, err := NewModelForOwner(base, DesktopOwnerID)
	if err != nil {
		t.Fatalf("NewModelForOwner: %v", err)
	}
	if err := desktop.UpdateDimension(DimensionWorkPatterns, "反复做的同类活适合交出去", Evidence{
		Observation: "同一类活在几个项目里反复出现",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	if err := desktop.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := desktop.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	profiles, err := LocalOwnerProfiles(base)
	if err != nil {
		t.Fatalf("LocalOwnerProfiles: %v", err)
	}
	if len(profiles) != 0 {
		t.Fatalf("the desktop profile must not be listed as another owner: %+v", profiles)
	}
}
