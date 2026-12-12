package guiapp

// 推荐面与人层/提示词面**同一把尺子**（§19.65）：条数上限（§19.77）在推荐面
// 也要生效。
//
// 以前推荐面只有一条钉子（`profile_recall_value_time_test.go`），它管的是
// **取值级时效**（过期的不进推荐）；**条数上限**这一半没有钉子 —— 推荐面哪天
// 改回直接读 `dim.Values`，没有一条用例会红：用户连着说二十种语言，提示词
// 只进十条、推荐却推二十条。

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileRecallValueCap 是渲染面的条数上限。
//
// **故意写成字面量**：上限的权威在 `corelib/user` 的 `maxPromptValues`。这里
// 写死是为了「上限变了这条用例会红」—— 改上限是要重新想一遍的决定，不该
// 悄悄生效。真要改，两处一起改（`corelib/user` 的常量 + 这里）。
const profileRecallValueCap = 10

// TestProfileRecallKeepsAtMostTheRecentValues：推荐面只留上限那么多条，
// 且是最近提到的那些。
func TestProfileRecallKeepsAtMostTheRecentValues(t *testing.T) {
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

	facts := bubaoProfileHumanFactsFromModel(model)
	// 只看语言维度那几条（工具偏好这条人层维由语言 + 工具两条存储维组成）。
	langs := make([]string, 0, len(facts.Tools))
	for _, value := range facts.Tools {
		if strings.HasPrefix(value, "Lang") {
			langs = append(langs, value)
		}
	}
	if len(langs) != profileRecallValueCap {
		t.Fatalf("推荐面进了 %d 条 (%v)，want %d 条 —— 推荐面与提示词面同一把尺子（§19.65）", len(langs), langs, profileRecallValueCap)
	}
	dropped := len(values) - profileRecallValueCap
	for _, value := range values[:dropped] {
		for _, got := range langs {
			if got == value {
				t.Fatalf("推荐面 = %v, want no %s —— 最久没被提到的那几条不该进推荐", langs, value)
			}
		}
	}
	for _, value := range values[dropped:] {
		found := false
		for _, got := range langs {
			if got == value {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("推荐面 = %v, want %s —— 最近提到的那些都要进推荐", langs, value)
		}
	}
}
