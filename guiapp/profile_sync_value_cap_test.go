package guiapp

// 上云那份文档带**全部**取值 —— 条数上限只作用在渲染面（§19.77）。
//
// 上限是**进上下文**的上限：进上下文的最多十条。库里一条都不删，**上云那份
// 也带全部** —— 另一台机器拉回来时拿到的必须是完整的画像。
//
// 这一条以前没有钉子：哪天文档构造改用被截断的取值（或合并路也套了上限），
// 云端那份就只剩十条 → 换台机器拿到的是**残缺的画像**，而用户看不出来。
//
// 另一头有钉子（`corelib/user/value_cap_test.go` 的
// `TestTheCapDoesNotDeleteStoredValues`：库里一条都不删）。两头合起来才是
// 「上限只管进上下文」。

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// TestProfileDocumentCarriesEveryValue：云端那份带全部取值与全部取值级时刻，
// 另一台机器合完也一条不少。
func TestProfileDocumentCarriesEveryValue(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	values := make([]string, 0, 12)
	times := map[string]time.Time{}
	now := time.Now()
	for i := 1; i <= 12; i++ {
		value := fmt.Sprintf("Lang%02d", i)
		values = append(values, value)
		times[value] = now.Add(-time.Duration(12-i) * 24 * time.Hour)
	}
	if err := model.SetDimension(user.DimensionPreferredLanguages, user.Dimension{
		Value:          values[0],
		Values:         values,
		Confidence:     0.8,
		UpdatedAt:      now,
		ValueUpdatedAt: times,
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := model.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}

	document, err := profileSyncDocument(model, user.DesktopOwnerID)
	if err != nil {
		t.Fatalf("profileSyncDocument: %v", err)
	}
	var doc struct {
		Dimensions map[string]user.Dimension `json:"dimensions"`
	}
	if err := json.Unmarshal(document, &doc); err != nil {
		t.Fatalf("unmarshal document: %v", err)
	}
	dim, ok := doc.Dimensions[user.DimensionPreferredLanguages]
	if !ok {
		t.Fatalf("document = %s, want the languages dimension", document)
	}
	if len(dim.Values) != len(values) {
		t.Fatalf("云端那份带了 %d 条取值 (%v)，want %d 条 —— 上限只作用在渲染面，上云那份带全部", len(dim.Values), dim.Values, len(values))
	}
	if len(dim.ValueUpdatedAt) != len(values) {
		t.Fatalf("云端那份带了 %d 条取值级时刻 (%v)，want %d 条", len(dim.ValueUpdatedAt), dim.ValueUpdatedAt, len(values))
	}

	// 另一台机器：本地那份是空的，把云端这份合进去 —— 拿到的必须是完整的画像。
	other, err := user.NewModelForOwner(app.userModelPath(), "desktop-user-value-cap")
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
	if len(merged.Values) != len(values) {
		t.Fatalf("另一台机器合完只有 %d 条取值 (%v)，want %d 条 —— 云端那份少一条就等于画像少一条", len(merged.Values), merged.Values, len(values))
	}
}
