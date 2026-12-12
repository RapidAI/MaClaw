package guiapp

// 推荐面与提示词面**同一把尺子**（§19.65）：取值级时效（§19.76）与条数上限
// （§19.77）都在那一把里。
//
// 这一处以前只按**维度级**过期过滤：同一条维里某一条取值过期了，它照样跟着
// 进推荐 —— 用户半年前才说过的偏好，还在推今天的活。

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// TestProfileRecallSkipsExpiredValues：过了期的取值不进推荐。
func TestProfileRecallSkipsExpiredValues(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	// 语言维度两条：「Go」很久没被提到（过了 365 天的时效），「Python」刚说的。
	if err := model.SetDimension(user.DimensionPreferredLanguages, user.Dimension{
		Value:      "Go",
		Values:     []string{"Go", "Python"},
		Confidence: 0.8,
		UpdatedAt:  time.Now(),
		ValueUpdatedAt: map[string]time.Time{
			"Go":     time.Now().Add(-400 * 24 * time.Hour),
			"Python": time.Now(),
		},
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := model.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}

	facts := bubaoProfileHumanFactsFromModel(model)
	for _, value := range facts.Tools {
		if value == "Go" {
			t.Fatalf("tools = %v, want no Go —— 过了期的取值不该推今天的活", facts.Tools)
		}
	}
}
