package desktopbot

import (
	"strings"
	"unicode"
)

// Host copy language selection.
//
// The desktop-bot host sentences (fallback replies, receipts, status lines)
// used to be fixed Chinese. They now follow one language tag that the
// operator's interface supplies; this file is the single selector every
// binary shares (agentservice intake, MaClawSrv receipts/status lines, hub
// steer fallbacks, guiapp's working-row edge). guiapp has its own
// pickUI/normalizeAppLanguageKind with the same contract; corelib cannot
// import it, so the model is mirrored here.
//
// Language model: en / zh-Hans / zh-Hant, mirroring the GUI's
// appLanguageKind. Mongolian UI copy rides the English text (guiapp's
// mnByEnglish dictionary is guiapp-only), so mn and every unknown tag
// resolve to en.
//
// The empty tag keeps zh-Hans on purpose (the same legacy default as
// guiapp's bubaoProfileCardLang): every existing caller and test saw Chinese
// host copy before this file existed, and an empty tag means the caller had
// no language to offer — not that the operator picked English.

// Host language tags.
const (
	LangEn     = "en"
	LangZhHans = "zh-Hans"
	LangZhHant = "zh-Hant"
)

// NormalizeHostLang maps any language tag to one host tag.
// An empty (or whitespace) tag stays empty so callers can keep their
// legacy Chinese default; everything unrecognized resolves to en.
func NormalizeHostLang(lang string) string {
	lang = strings.ToLower(strings.TrimSpace(lang))
	lang = strings.ReplaceAll(lang, "_", "-")
	switch {
	case lang == "":
		return ""
	case lang == "zh-hant" || lang == "zh-tw" || lang == "zh-hk" || lang == "zh-mo" ||
		strings.HasPrefix(lang, "zh-hant-") || strings.HasPrefix(lang, "zh-tw-") ||
		strings.HasPrefix(lang, "zh-hk-") || strings.HasPrefix(lang, "zh-mo-"):
		return LangZhHant
	case lang == "zh" || lang == "zh-cn" || lang == "zh-hans" || lang == "zh-sg" ||
		lang == "chinese" || lang == "cn" ||
		strings.HasPrefix(lang, "zh-hans-") || strings.HasPrefix(lang, "zh-cn-") || strings.HasPrefix(lang, "zh-sg-"):
		return LangZhHans
	default:
		return LangEn
	}
}

// HostPick selects host copy by language tag. An empty tag keeps the
// Simplified Chinese wording (the pre-localization behavior); zh-Hant falls
// back to the Simplified wording when no Traditional copy was written; mn
// and unknown tags take the English wording.
func HostPick(lang, hans, hant, en string) string {
	switch NormalizeHostLang(lang) {
	case LangZhHant:
		if strings.TrimSpace(hant) != "" {
			return hant
		}
		return hans
	case LangZhHans:
		return hans
	case "":
		return hans
	default:
		return en
	}
}

// HostLangPrefersChinese is the binary gate for copy that exists only in
// Chinese and English. An explicit zh* tag wins; without one the message
// script decides (the person's own words are the best signal left), with
// kana counting as not-Chinese so a Japanese sentence is never mislabeled.
// Pure punctuation or digits count as Chinese: the pre-localization
// behavior for an unreadable message was the Chinese line.
func HostLangPrefersChinese(lang, content string) bool {
	if trimmed := strings.ToLower(strings.TrimSpace(lang)); trimmed != "" {
		return strings.HasPrefix(trimmed, "zh")
	}
	var han, kana, otherLetter int
	for _, r := range content {
		switch {
		case (r >= 0x3040 && r <= 0x30ff) || (r >= 0x31f0 && r <= 0x31ff):
			kana++
		case r >= 0x4e00 && r <= 0x9fff:
			han++
		case unicode.IsLetter(r):
			otherLetter++
		}
	}
	if kana > 0 {
		return false
	}
	if han > 0 {
		return true
	}
	return otherLetter == 0
}

// HostPickForContent is HostPick for callers whose only language signal is
// the operator's message: the zh branch resolves Hans or Hant by the tag,
// the empty tag keeps Hans (script detection cannot tell them apart).
func HostPickForContent(lang, content, hans, hant, en string) string {
	if !HostLangPrefersChinese(lang, content) {
		return en
	}
	if NormalizeHostLang(lang) == LangZhHant {
		return HostPick(lang, hans, hant, en)
	}
	return hans
}
