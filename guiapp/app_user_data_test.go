package guiapp

// 设置页的「用户数据」面：画像的查看与清除。
//
// 两条规矩在这里要立住：
//   - **只读的那条路不许建存储**（§19.61）：用户看了一眼设置页，他的数据
//     目录里不该凭空多出一份画像；
//   - **删除要留痕**（§4.5）：值与证据都清掉，但记下删除时刻 —— 没有这个
//     标记的话，「用户删了」与「这台机器从来没有过这一维」在云端文档里分
//     不开。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func profileSnapshotDimension(t *testing.T, snapshot UserProfileSnapshot, name string) UserProfileDimensionView {
	t.Helper()
	for _, dim := range snapshot.Dimensions {
		if dim.Name == name {
			return dim
		}
	}
	t.Fatalf("dimension %q missing from the snapshot", name)
	return UserProfileDimensionView{}
}

// 看一眼画像不许造出存储来（§19.61）。
func TestUserProfileSnapshotDoesNotCreateTheProfileStore(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	snapshot, err := app.UserProfileSnapshot()
	if err != nil {
		t.Fatalf("UserProfileSnapshot: %v", err)
	}
	if snapshot.Exists {
		t.Fatal("snapshot claims a profile store exists, but nothing was written yet")
	}
	if snapshot.ReadError != "" {
		t.Fatalf("read error = %q, want an empty error for a machine without a profile", snapshot.ReadError)
	}
	if snapshot.Filled != 0 {
		t.Fatalf("filled = %d, want 0", snapshot.Filled)
	}

	storePath := userProfileStorePath(app.userModelPath())
	if _, err := os.Stat(storePath); !os.IsNotExist(err) {
		t.Fatalf("reading the profile created %s (stat err = %v)", storePath, err)
	}
}

// 看一眼画像要看得见**每一条**：取值、置信度、用户确认、过期。
func TestUserProfileSnapshotReportsLearnedDimensions(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	model := app.userModelForOwner(desktopUserID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "prefers Go", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionPreferredLanguages, "Go", ev); err != nil {
		t.Fatal(err)
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}

	snapshot, err := app.UserProfileSnapshot()
	if err != nil {
		t.Fatalf("UserProfileSnapshot: %v", err)
	}
	if !snapshot.Exists {
		t.Fatal("snapshot says there is no profile, but one was just written")
	}
	if snapshot.Filled != 1 {
		t.Fatalf("filled = %d, want 1", snapshot.Filled)
	}
	dim := profileSnapshotDimension(t, snapshot, user.DimensionPreferredLanguages)
	if !dim.HasValue {
		t.Fatalf("dimension %q has no value", dim.Name)
	}
	if dim.Value != "Go" {
		t.Fatalf("value = %q, want %q", dim.Value, "Go")
	}
	if dim.Confidence <= 0 {
		t.Fatalf("confidence = %v, want a positive confidence", dim.Confidence)
	}
	if dim.UpdatedAt == "" {
		t.Fatal("updated_at is empty, want the moment the conclusion changed")
	}
	if dim.Label == "" {
		t.Fatalf("dimension %q has no label", dim.Name)
	}
}

// 清除要把每一条都清掉，并且留下删除标记。
func TestClearUserProfileRemovesEveryDimension(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	model := app.userModelForOwner(desktopUserID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "prefers Go", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionPreferredLanguages, "Go", ev); err != nil {
		t.Fatal(err)
	}
	if err := model.UpdateDimension(user.DimensionWorkPatterns, "先跑通", ev); err != nil {
		t.Fatal(err)
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}

	snapshot, err := app.ClearUserProfile()
	if err != nil {
		t.Fatalf("ClearUserProfile: %v", err)
	}
	if snapshot.Filled != 0 {
		t.Fatalf("filled = %d, want 0 after the clear", snapshot.Filled)
	}
	for _, dim := range snapshot.Dimensions {
		if dim.HasValue {
			t.Fatalf("dimension %q still has the value %q after the clear", dim.Name, dim.Value)
		}
		if !dim.Cleared {
			t.Fatalf("dimension %q has no deletion marker", dim.Name)
		}
	}

	// 落盘那份也要是空的 —— 内存里清了不算数。
	if _, err := os.Stat(filepath.Dir(userProfileStorePath(app.userModelPath()))); err != nil {
		t.Fatalf("profile store directory missing: %v", err)
	}
	facts, ok, err := user.LocalProfileFacts(app.userModelPath(), desktopUserID)
	if err != nil {
		t.Fatalf("LocalProfileFacts: %v", err)
	}
	if !ok {
		t.Fatal("profile store disappeared after the clear")
	}
	if facts.Dimensions != 0 {
		t.Fatalf("stored profile still has %d dimensions", facts.Dimensions)
	}
}

// off 模式下清画像**不许造出存储**：画像一个字都不写这条红线，查看与清除
// 这两条路都不能破（§18.1 / §19.61）。
func TestClearUserProfileDoesNotCreateTheStoreWhileTheProfileIsOff(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "off")

	snapshot, err := app.ClearUserProfile()
	if err != nil {
		t.Fatalf("ClearUserProfile: %v", err)
	}
	if snapshot.Exists {
		t.Fatal("the clear created a profile store while the profile was off")
	}
	if snapshot.Filled != 0 {
		t.Fatalf("filled = %d, want 0", snapshot.Filled)
	}
	storePath := userProfileStorePath(app.userModelPath())
	if _, err := os.Stat(storePath); !os.IsNotExist(err) {
		t.Fatalf("clearing the profile created %s (stat err = %v)", storePath, err)
	}
}

// off 模式下**遗留**的画像仍然要能删掉：用户把总开关关掉之前攒下的那份，
// 他有权删（那是删，不是写）。
func TestClearUserProfileRemovesALeftoverStoreWhileTheProfileIsOff(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "off")

	model := app.userModelForOwner(desktopUserID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "prefers Go", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionPreferredLanguages, "Go", ev); err != nil {
		t.Fatal(err)
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}

	snapshot, err := app.ClearUserProfile()
	if err != nil {
		t.Fatalf("ClearUserProfile: %v", err)
	}
	if snapshot.Filled != 0 {
		t.Fatalf("filled = %d, want 0 after the clear", snapshot.Filled)
	}
	facts, ok, err := user.LocalProfileFacts(app.userModelPath(), desktopUserID)
	if err != nil {
		t.Fatalf("LocalProfileFacts: %v", err)
	}
	if !ok || facts.Dimensions != 0 {
		t.Fatalf("the stored profile survived the clear (ok=%v dimensions=%d)", ok, facts.Dimensions)
	}
}

// 清除要跟着画像走（§4.5）：删除标记得进云端文档，否则另一台机器拉回来时
// 那份画像原封不动 —— 用户等于没删。
func TestClearedProfileKeepsTheDeletionMarkerForTheCloud(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	model := app.userModelForOwner(desktopUserID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "prefers Go", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionPreferredLanguages, "Go", ev); err != nil {
		t.Fatal(err)
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}

	if _, err := app.ClearUserProfile(); err != nil {
		t.Fatalf("ClearUserProfile: %v", err)
	}

	document, err := profileSyncDocument(model, profileCloudScope(desktopUserID))
	if err != nil {
		t.Fatalf("profileSyncDocument: %v", err)
	}
	var doc struct {
		Dimensions map[string]user.Dimension `json:"dimensions"`
	}
	if err := json.Unmarshal(document, &doc); err != nil {
		t.Fatalf("decode profile document: %v", err)
	}
	dim, ok := doc.Dimensions[user.DimensionPreferredLanguages]
	if !ok {
		t.Fatal("the cleared dimension is missing from the cloud document")
	}
	if dim.ClearedAt == nil {
		t.Fatal("the cloud document carries no deletion marker, so other devices keep the old profile")
	}
	if dim.DisplayValue() != "" {
		t.Fatalf("the cloud document still carries the value %q", dim.DisplayValue())
	}
}
