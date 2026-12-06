package guiapp

import (
	"log"
	"strings"
)

type appLanguageKind string

const (
	appLanguageEnglish   appLanguageKind = "en"
	appLanguageZhHans    appLanguageKind = "zh-Hans"
	appLanguageZhHant    appLanguageKind = "zh-Hant"
	appLanguageMongolian appLanguageKind = "mn"
)

func normalizeAppLanguageKind(value string) appLanguageKind {
	lang := strings.ToLower(strings.TrimSpace(value))
	lang = strings.ReplaceAll(lang, "_", "-")
	switch {
	case lang == "zh-hant" || lang == "zh-tw" || lang == "zh-hk" || lang == "zh-mo" ||
		strings.HasPrefix(lang, "zh-hant-") || strings.HasPrefix(lang, "zh-tw-") ||
		strings.HasPrefix(lang, "zh-hk-") || strings.HasPrefix(lang, "zh-mo-"):
		return appLanguageZhHant
	case lang == "zh" || lang == "zh-cn" || lang == "zh-hans" || lang == "zh-sg" ||
		lang == "chinese" || lang == "cn" ||
		strings.HasPrefix(lang, "zh-hans-") || strings.HasPrefix(lang, "zh-cn-") || strings.HasPrefix(lang, "zh-sg-"):
		return appLanguageZhHans
	case isCyrillicMongolianTag(lang):
		return appLanguageMongolian
	default:
		return appLanguageEnglish
	}
}

func isCyrillicMongolianTag(lang string) bool {
	switch lang {
	case "mn", "mn-mn", "mn-cyrl", "mn-cyrl-mn":
		return true
	}
	if strings.HasPrefix(lang, "mn-mong") {
		return false
	}
	return strings.HasPrefix(lang, "mn-cyrl-") || strings.HasPrefix(lang, "mn-mn-")
}

func (lang appLanguageKind) IsEnglish() bool {
	return lang == appLanguageEnglish
}

func (lang appLanguageKind) IsChinese() bool {
	return lang == appLanguageZhHans || lang == appLanguageZhHant
}

func (lang appLanguageKind) IsMongolian() bool {
	return lang == appLanguageMongolian
}

func (lang appLanguageKind) TranslationTag() string {
	return string(lang)
}

// languageFromLANGID maps a Windows LANGID to the app language tag.
// Primary language 0x04 is Chinese; traditional scripts are Taiwan / HK / Macau.
func languageFromLANGID(id uint16) string {
	if id == 0 {
		return string(appLanguageEnglish)
	}
	primary := id & 0x3ff
	sub := (id >> 10) & 0x3f
	// LANG_MONGOLIAN = 0x50. Sublang 0x01 is Cyrillic (Mongolia), 0x0450.
	// Sublang 0x02 is traditional Mongolian (PRC), 0x0850, which stays English.
	if primary == 0x50 {
		if sub == 0x01 {
			return string(appLanguageMongolian)
		}
		return string(appLanguageEnglish)
	}
	if primary != 0x04 {
		return string(appLanguageEnglish)
	}
	switch sub {
	case 0x01, 0x03, 0x05: // Traditional, Hong Kong, Macau
		return string(appLanguageZhHant)
	default:
		return string(appLanguageZhHans)
	}
}

// GetCurrentLanguage is the language the tray and UI should use right now.
// Config wins; otherwise the OS UI language (not WebView2 navigator.language,
// which is often en-US on Chinese Windows).
func (a *App) GetCurrentLanguage() string {
	if a != nil {
		a.uiLanguageStateMu.Lock()
		current := a.CurrentLanguage
		a.uiLanguageStateMu.Unlock()
		if strings.TrimSpace(current) != "" {
			return string(normalizeAppLanguageKind(current))
		}
	}
	return detectOSAppLanguage()
}

// applyInitialLanguage sets CurrentLanguage before the tray and WebView start
// so the tray is not stuck on the hardcoded English labels.
//
// This reads one stored field. The full LoadConfig also scans pet packs and
// can write the data directory. That load stays in startup, after the splash
// frame and after the data-directory move. Running it here held the event
// loop, so the splash could not appear. The configured data_dir is already
// applied by MaclawBaseDir before that load.
func (a *App) applyInitialLanguage() {
	if a == nil {
		return
	}
	lang := detectOSAppLanguage()
	if stored := a.peekStoredLanguage(); stored != "" {
		lang = stored
	}
	a.SetLanguage(lang)
	log.Printf("[i18n] initial language=%s", lang)
}

// pickUI selects interface copy. Mongolian uses the English sentence as a key
// into mnByEnglish and never falls through to Chinese.
func pickUI(lang, en, hans, hant string) string {
	switch normalizeAppLanguageKind(lang) {
	case appLanguageZhHant:
		if hant != "" {
			return hant
		}
		return hans
	case appLanguageZhHans:
		return hans
	case appLanguageMongolian:
		if s := mnByEnglish[en]; s != "" {
			return s
		}
		return en
	default:
		return en
	}
}
