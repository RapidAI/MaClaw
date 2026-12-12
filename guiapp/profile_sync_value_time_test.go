package guiapp

// 跨端：取值级时刻（§19.76）要跟着画像上云。
//
// 云端那份文档里带着每条取值**自己的**时刻；另一台机器拉回来合并后，那几条
// 取值的时刻仍然是各自的 —— 不是维度级的一个时刻。新加字段最容易漏的一环
// 就是这一环：字段在本地有、云端那份没有，两台机器的画像对不上。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// TestProfileSyncCarriesTheValueTimestamps：取值级时刻跟着上云，合并后还在。
func TestProfileSyncCarriesTheValueTimestamps(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	if err := model.UpdateDimension(user.DimensionPreferredLanguages, "Go", user.Evidence{}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	if err := model.UpdateDimension(user.DimensionPreferredLanguages, "Python", user.Evidence{}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	// 把两条取值的时刻拉成两个明显不同的时刻（维度级时刻再挪开）——
	// 一样的时刻看不出「各自的那份」是不是真的跟着走了。
	dim, ok := model.DimensionSnapshot(user.DimensionPreferredLanguages)
	if !ok {
		t.Fatal("dimension missing")
	}
	older := dim.ValueUpdatedAt["Go"].Add(-100 * 24 * time.Hour)
	dim.ValueUpdatedAt["Go"] = older
	dim.UpdatedAt = dim.UpdatedAt.Add(-200 * 24 * time.Hour)
	if err := model.SetDimension(user.DimensionPreferredLanguages, dim); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := model.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}

	document, err := profileSyncDocument(model, user.DesktopOwnerID)
	if err != nil {
		t.Fatalf("profileSyncDocument: %v", err)
	}
	if !strings.Contains(string(document), "value_updated_at") {
		t.Fatalf("document = %s, want it to carry the value timestamps", document)
	}

	// 另一台机器：本地那份是空的，把云端这份合进去。
	other, err := user.NewModelForOwner(app.userModelPath(), "desktop-user-value-time")
	if err != nil {
		t.Fatalf("other device model: %v", err)
	}
	defer other.Close()
	if _, err := applyProfileDocumentDiff(other, document); err != nil {
		t.Fatalf("applyProfileDocumentDiff: %v", err)
	}
	merged, ok := other.DimensionSnapshot(user.DimensionPreferredLanguages)
	if !ok {
		t.Fatal("merged dimension missing")
	}
	if got := merged.ValueUpdatedAt["Go"]; !got.Equal(older) {
		t.Fatalf("Go timestamp = %v, want %v —— 取值级时刻没有跟着上云", got, older)
	}
	if got := merged.ValueUpdatedAt["Python"]; got.IsZero() {
		t.Fatalf("value timestamps = %v, want Python to carry its own timestamp", merged.ValueUpdatedAt)
	}
}
