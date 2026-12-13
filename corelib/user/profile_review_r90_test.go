package user

import (
	"testing"
)

func TestConfiguredProfileModePrecedence(t *testing.T) {
	t.Cleanup(func() { SetConfiguredProfileMode("") })
	t.Setenv(ProfileModeEnvVar, "")

	SetConfiguredProfileMode("")
	if got := ResolveProfileMode(); got != ProfileModeShadow {
		t.Fatalf("default mode = %q, want shadow", got)
	}
	if ProfileModeFromEnv() {
		t.Fatal("ProfileModeFromEnv() = true when env is empty")
	}

	SetConfiguredProfileMode(ProfileModeOn)
	if got := ResolveProfileMode(); got != ProfileModeOn {
		t.Fatalf("configured mode = %q, want on", got)
	}
	if !ProfileModeInjects() {
		t.Fatal("ProfileModeInjects() = false when configured mode is on")
	}

	t.Setenv(ProfileModeEnvVar, ProfileModeOff)
	if !ProfileModeFromEnv() {
		t.Fatal("ProfileModeFromEnv() = false when MACLAW_PROFILE=off")
	}
	if got := ResolveProfileMode(); got != ProfileModeOff {
		t.Fatalf("env override mode = %q, want off", got)
	}
}

func TestParseBatchUpdateHandlesMarkdownAndParentheticalAliases(t *testing.T) {
	cases := []struct {
		line    string
		wantDim string
		wantVal string
	}{
		{"- 沟通方式 (communication_style): 简短", DimensionCommunicationStyle, "简短"},
		{"* **偏好语言**: Go, Python", DimensionPreferredLanguages, "Go, Python"},
		{"1. 工具偏好（tool_preferences）：VS Code", DimensionToolPreferences, "VS Code"},
		{"• 当前主线与目标: 推进画像上线", DimensionCurrentGoals, "推进画像上线"},
		{"communication_style: **先给结论**", DimensionCommunicationStyle, "先给结论"},
	}
	for _, tc := range cases {
		dim, val, ok := parseBatchUpdate(tc.line)
		if !ok {
			t.Fatalf("parseBatchUpdate(%q) failed, want (%q, %q)", tc.line, tc.wantDim, tc.wantVal)
		}
		if dim != tc.wantDim || val != tc.wantVal {
			t.Fatalf("parseBatchUpdate(%q) = (%q, %q), want (%q, %q)", tc.line, dim, val, tc.wantDim, tc.wantVal)
		}
	}
}

func TestChineseSignalContextFiltersFalsePositives(t *testing.T) {
	cases := []struct {
		msg          string
		checkDim     string
		wantEmpty    bool
		wantContains string
	}{
		{"早上好，帮我写个脚本", DimensionCollaborationRhythm, true, ""},
		{"帮我查一下明天下午的航班", DimensionCollaborationRhythm, true, ""},
		{"尽快帮我修一下这个报错", DimensionCollaborationRhythm, true, ""},
		{"我一般晚上写代码，白天开会", DimensionCollaborationRhythm, false, "晚上"},
		{"帮我解析这个 PDF", DimensionDeliveryPreferences, true, ""},
		{"把这个 PDF 转成纯文本", DimensionDeliveryPreferences, true, ""},
		{"你用这个 PDF 查一下资料", DimensionDeliveryPreferences, true, ""},
		{"用这份 Excel 算一下汇总", DimensionDeliveryPreferences, true, ""},
		{"北京天气，生成 PDF", DimensionDeliveryPreferences, false, "PDF"},
		{"我不要 PDF，用 Excel", DimensionDeliveryPreferences, false, "Excel"},
		{"想把按钮颜色改蓝一点", DimensionCurrentGoals, true, ""},
		{"想把这套用户画像系统打通上线", DimensionCurrentGoals, false, "用户画像系统"},
	}
	for _, tc := range cases {
		m := newTestModel(t)
		c := NewCollector(m)
		c.Analyze(tc.msg)
		dim, _ := ProfileDimension(m.GetProfile(), tc.checkDim)
		got := dim.DisplayValue()
		if tc.wantEmpty && got != "" {
			t.Fatalf("msg=%q polluted %s with %q", tc.msg, tc.checkDim, got)
		}
		if !tc.wantEmpty && got == "" {
			t.Fatalf("msg=%q missed expected %s (want %q)", tc.msg, tc.checkDim, tc.wantContains)
		}
	}
}

func TestChineseSignalMultiValueCapturesAllLanguagesAndFormats(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)
	c.Analyze("我平时用 Go 和 Python，不仅要用 PDF，还要 Word")

	p := m.GetProfile()
	if !dimensionContainsValue(p.PreferredLanguages, "Go") || !dimensionContainsValue(p.PreferredLanguages, "Python") {
		t.Fatalf("preferred_languages = %#v, want both Go and Python", p.PreferredLanguages.Values)
	}
	if !dimensionContainsValue(p.DeliveryPreferences, "PDF") || !dimensionContainsValue(p.DeliveryPreferences, "Word") {
		t.Fatalf("delivery_preferences = %#v, want both PDF and Word", p.DeliveryPreferences.Values)
	}
}
