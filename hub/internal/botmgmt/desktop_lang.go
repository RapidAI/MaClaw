package botmgmt

import (
	"context"
	"strings"
)

// The operator's interface language, carried from the bot-message HTTP
// handler to steering, the canned fallback replies and the srv intake call.
//
// Before this carrier the only language signal on the MBot path was the
// message script (detectDesktopMessageLang): an English interface with a
// Chinese 「继续」 in the composer produced Chinese host lines. The tag
// travels as "en" / "zh-Hans" / "zh-Hant" / "mn" — the GUI's
// GetCurrentLanguage values. An absent tag keeps the script detection, so
// older GUIs behave exactly as before.

type desktopLangKey struct{}

// WithDesktopLang carries the operator's interface language tag.
func WithDesktopLang(ctx context.Context, lang string) context.Context {
	lang = strings.TrimSpace(lang)
	if lang == "" {
		return ctx
	}
	return context.WithValue(ctx, desktopLangKey{}, lang)
}

// desktopLangOf reads the carried interface language tag, or "".
func desktopLangOf(ctx context.Context) string {
	if lang, ok := ctx.Value(desktopLangKey{}).(string); ok {
		return strings.TrimSpace(lang)
	}
	return ""
}

// desktopSteerLang resolves the language tag a canned reply or the intake
// call should use: the operator's interface tag wins; without one the
// message script decides (the pre-carrier behavior).
func desktopSteerLang(lang, content string) string {
	if trimmed := strings.TrimSpace(lang); trimmed != "" {
		return trimmed
	}
	return detectDesktopMessageLang(content)
}

// desktopIntakeLang is the lang hint the hub sends on the srv intake call:
// the operator's interface tag wins over the script hint, which caps at
// zh-Hans and can never express an English or Traditional interface.
func desktopIntakeLang(in desktopSteerRequest) string {
	if trimmed := strings.TrimSpace(in.Lang); trimmed != "" {
		return trimmed
	}
	return detectDesktopIntakeLangHint(in.Content)
}
