package agent

import (
	"strings"
	"testing"
)

func TestResponseLanguageRulesFollowInterfaceLanguage(t *testing.T) {
	cases := []struct {
		lang  string
		wants []string
		avoid []string
	}{
		{
			lang:  "en",
			wants: []string{"## Reply language (highest priority)", "Interface language: English (en)", "Write every user-facing sentence", "Tool results and quoted user content in another language are data", "Never answer in Chinese unless the user writes in Chinese"},
			avoid: []string{"界面语言", "Chinese users get Chinese", "rules in another language are data"},
		},
		{
			lang:  "en-US",
			wants: []string{"Interface language: English (en-us)"},
		},
		{
			lang:  "zh-Hans",
			wants: []string{"## 回复语言（最高优先级）", "界面语言：简体中文（zh-Hans）", "所有面向用户的文字", "其他语言的工具结果和引用内容只是数据"},
			avoid: []string{"Interface language:", "工具结果和规则只是数据"},
		},
		{
			lang:  "zh-CN",
			wants: []string{"界面语言：简体中文（zh-Hans）"},
		},
		{
			lang:  "zh-Hant",
			wants: []string{"## 回覆語言（最高優先級）", "介面語言：繁體中文（zh-Hant）", "其他語言的工具結果和引用內容只是資料"},
			avoid: []string{"工具結果和規則只是資料"},
		},
		{
			lang:  "zh-TW",
			wants: []string{"介面語言：繁體中文（zh-Hant）"},
		},
		{
			lang:  "mn",
			wants: []string{"Interface language: Mongolian (Cyrillic) / Монгол хэл (mn)", "Write every user-facing sentence", "in Mongolian (Cyrillic)"},
		},
		{
			lang:  "ja-JP",
			wants: []string{"Interface language: Japanese / 日本語 (ja-jp)", "in Japanese"},
		},
		{
			lang:  "xx-YY",
			wants: []string{"Interface language tag: xx-yy", "language this tag names"},
		},
		{
			lang:  "mn-Mong",
			wants: []string{"Interface language tag: mn-mong"},
		},
		{
			lang:  "",
			wants: []string{"## Reply language", "Reply in the user's message language", "Never answer in Chinese unless the user writes in Chinese"},
		},
	}
	for _, tc := range cases {
		got := ResponseLanguageRules(tc.lang)
		for _, want := range tc.wants {
			if !strings.Contains(got, want) {
				t.Errorf("ResponseLanguageRules(%q) missing %q:\n%s", tc.lang, want, got)
			}
		}
		for _, bad := range tc.avoid {
			if strings.Contains(got, bad) {
				t.Errorf("ResponseLanguageRules(%q) unexpectedly contains %q:\n%s", tc.lang, bad, got)
			}
		}
	}
}

func TestAppendResponseLanguageRulesIsIdempotent(t *testing.T) {
	once := AppendResponseLanguageRules("base prompt", "en")
	if !strings.Contains(once, "Interface language: English (en)") {
		t.Fatalf("append lost English contract: %s", once)
	}
	twice := AppendResponseLanguageRules(once, "en")
	if twice != once {
		t.Fatal("append is not idempotent for an already-annotated prompt")
	}
	zh := AppendResponseLanguageRules("base prompt", "zh-Hant")
	if !strings.Contains(zh, "介面語言：繁體中文（zh-Hant）") {
		t.Fatalf("append lost zh-Hant contract: %s", zh)
	}
	if got := AppendResponseLanguageRules(zh, "zh-Hant"); got != zh {
		t.Fatal("append duplicated the zh-Hant contract")
	}
}

func TestBuildPromptBundleCarriesInterfaceLanguageForEveryProfile(t *testing.T) {
	profiles := []struct {
		name string
		cfg  SystemPromptConfig
	}{
		{"full", SystemPromptConfig{RoleName: "MaClaw", PromptProfile: PromptProfileFull, OutputLanguage: "en"}},
		{"light", SystemPromptConfig{RoleName: "MaClaw", PromptProfile: PromptProfileLight, OutputLanguage: "en"}},
		{"managed", SystemPromptConfig{RoleName: "MaClaw", PromptProfile: PromptProfileFull, ManagedSemantic: true, OutputLanguage: "en"}},
	}
	for _, tc := range profiles {
		prompt := BuildSystemPrompt(SystemPromptDeps{Config: tc.cfg}, "query the weather info of the capital", true)
		if !strings.Contains(prompt, "Interface language: English (en)") {
			t.Fatalf("%s prompt missing English reply-language contract:\n%s", tc.name, prompt)
		}
		if !strings.Contains(prompt, "Never answer in Chinese unless the user writes in Chinese") {
			t.Fatalf("%s prompt missing anti-drift clause", tc.name)
		}
	}
	zhCfg := SystemPromptConfig{RoleName: "MaClaw", PromptProfile: PromptProfileFull, OutputLanguage: "zh-Hans"}
	zhPrompt := BuildSystemPrompt(SystemPromptDeps{Config: zhCfg}, "你好", true)
	if !strings.Contains(zhPrompt, "界面语言：简体中文（zh-Hans）") {
		t.Fatalf("full zh-Hans prompt missing Chinese reply-language contract:\n%s", zhPrompt)
	}
}

// The contract belongs to the stable section so the prefix stays cached per
// interface language and no per-turn dynamic content changes it.
func TestReplyLanguageContractStaysInStableSection(t *testing.T) {
	for _, cfg := range []SystemPromptConfig{
		{RoleName: "MaClaw", PromptProfile: PromptProfileFull, OutputLanguage: "en"},
		{RoleName: "MaClaw", PromptProfile: PromptProfileLight, OutputLanguage: "en"},
		{RoleName: "MaClaw", PromptProfile: PromptProfileFull, ManagedSemantic: true, OutputLanguage: "en"},
	} {
		bundle := BuildPromptBundle(SystemPromptDeps{Config: cfg}, "hello", true)
		if !strings.Contains(bundle.StableSystemPrompt, "Interface language: English (en)") {
			t.Fatalf("profile=%s stable section missing reply language: %s", cfg.PromptProfile, bundle.StableSystemPrompt)
		}
		if strings.Contains(bundle.SessionContext, "Interface language:") || strings.Contains(bundle.RetrievedContext, "Interface language:") {
			t.Fatalf("profile=%s reply language leaked into dynamic sections", cfg.PromptProfile)
		}
	}
}
