package desktopbot

import "testing"

// The language matrix every host-copy surface follows: en resolves to the
// English wording, zh-Hant to the Traditional wording, and the empty tag
// plus zh-Hans keep today's Simplified wording verbatim (the pre-localization
// contract the existing tests pin).
func TestHostPickResolvesTheLanguageMatrix(t *testing.T) {
	const hans, hant, en = "继续做", "繼續做", "Continue"
	cases := []struct {
		lang string
		want string
	}{
		{"en", en},
		{"EN", en},
		{"en-US", en},
		{"fr", en},
		{"mn", en},
		{"zh-Hant", hant},
		{"zh-TW", hant},
		{"zh_TW", hant},
		{"zh-HK", hant},
		{"zh-Hans", hans},
		{"zh-CN", hans},
		{"zh", hans},
		{"", hans},
		{"  ", hans},
	}
	for _, c := range cases {
		if got := HostPick(c.lang, hans, hant, en); got != c.want {
			t.Fatalf("HostPick(%q) = %q, want %q", c.lang, got, c.want)
		}
	}
}

// A surface with no Traditional copy yet must not fall through to English:
// Traditional operators keep the Simplified wording until the copy exists.
func TestHostPickFallsBackToHansWhenHantCopyIsMissing(t *testing.T) {
	if got := HostPick("zh-Hant", "继续做", "", "Continue"); got != "继续做" {
		t.Fatalf("HostPick(zh-Hant, no hant copy) = %q, want the Hans wording", got)
	}
}

func TestNormalizeHostLangCanonicalizesTags(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"  ", ""},
		{"zh-Hant", LangZhHant},
		{"ZH-hk-mo", LangZhHant},
		{"zh-cn", LangZhHans},
		{"Chinese", LangZhHans},
		{"en", LangEn},
		{"pt-BR", LangEn},
	}
	for _, c := range cases {
		if got := NormalizeHostLang(c.in); got != c.want {
			t.Fatalf("NormalizeHostLang(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestHostLangPrefersChineseFollowsTheTagFirst(t *testing.T) {
	cases := []struct {
		lang    string
		content string
		want    bool
	}{
		{"en", "继续开工", false},
		{"zh-TW", "go ahead", true},
		{"zh-Hans", "", true},
		{"", "开工", true},
		{"", "go ahead", false},
		{"", "続けます", false}, // kana is never Chinese
		{"", "继续 123", true},
		{"", "。。。123", true}, // unreadable message keeps the legacy Chinese line
	}
	for _, c := range cases {
		if got := HostLangPrefersChinese(c.lang, c.content); got != c.want {
			t.Fatalf("HostLangPrefersChinese(%q, %q) = %v, want %v", c.lang, c.content, got, c.want)
		}
	}
}

func TestHostPickForContentResolvesHantOnlyFromTheTag(t *testing.T) {
	if got := HostPickForContent("zh-Hant", "繼續", "继续做", "繼續做", "Continue"); got != "繼續做" {
		t.Fatalf("zh-Hant tag = %q, want the Traditional wording", got)
	}
	// Script detection alone cannot tell Hans from Hant: it keeps Hans.
	if got := HostPickForContent("", "继续开工", "继续做", "繼續做", "Continue"); got != "继续做" {
		t.Fatalf("empty tag with Chinese text = %q, want the Hans wording", got)
	}
	if got := HostPickForContent("", "go ahead", "继续做", "繼續做", "Continue"); got != "Continue" {
		t.Fatalf("empty tag with English text = %q, want the English wording", got)
	}
}
