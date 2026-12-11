package user

// 维度别名：旧名、中文标签、口语别名都要认得（§3.3 / §6）。
//
// 方言式模型的 SQLite 表和 manage_user_model 工具都按名字读写 —— 别名表少
// 一条，老用户那条维度就读不到了，而且是**静默**的：读不到就当没设置。

import "testing"

// 旧 6 个维度名必须一直认得（§3.3：改名会砸掉已有数据和工具契约）。
func TestCanonicalDimensionNameKeepsOldNames(t *testing.T) {
	old := map[string]string{
		"communication_style": DimensionCommunicationStyle,
		"work_patterns":       DimensionWorkPatterns,
		"domain_expertise":    DimensionDomainExpertise,
		"technical_level":     DimensionTechnicalLevel,
		"preferred_languages": DimensionPreferredLanguages,
		"tool_preferences":    DimensionToolPreferences,
	}
	for name, want := range old {
		if got := CanonicalDimensionName(name); got != want {
			t.Fatalf("CanonicalDimensionName(%q) = %q, want %q", name, got, want)
		}
	}
}

// 中文标签与口语别名也要认：采集端的 LLM 回的多半是中文标签，认不出来整条
// 抽取结果就丢了（§2.5）。
func TestCanonicalDimensionNameKnowsLabelsAndSpokenAliases(t *testing.T) {
	cases := []struct{ in, want string }{
		{"沟通方式", DimensionCommunicationStyle},
		{"办事偏好", DimensionWorkPatterns},
		{"领域与专长", DimensionDomainExpertise},
		{"偏好语言", DimensionPreferredLanguages},
		{"工具偏好", DimensionToolPreferences},
		{"当前主线与目标", DimensionCurrentGoals},
		{"雷区与禁忌", DimensionTaboos},
		{"协作节奏", DimensionCollaborationRhythm},
		{"communication style", DimensionCommunicationStyle},
		{"preferred languages", DimensionPreferredLanguages},
		{"goals", DimensionCurrentGoals},
	}
	for _, item := range cases {
		if got := CanonicalDimensionName(item.in); got != item.want {
			t.Fatalf("CanonicalDimensionName(%q) = %q, want %q", item.in, got, item.want)
		}
	}
}

// 认不出来就不许瞎猜（猜一个维度不如不写，§2.5）。
func TestCanonicalDimensionNameRejectsUnknownNames(t *testing.T) {
	for _, name := range []string{"", "   ", "随便一个不是维度的东西", "communicationstyle"} {
		if got := CanonicalDimensionName(name); got != "" {
			t.Fatalf("CanonicalDimensionName(%q) = %q, want empty", name, got)
		}
	}
}
