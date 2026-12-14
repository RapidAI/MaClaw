package computeruse

import "strings"

// AppKeyFromTitle derives the primary app key of a window title, such as
// "记事本" for "记事本 - 文本文档" or "chrome" for "Chrome - Google".
//
// The key is what a per-app approval is recorded under. It is deliberately
// generic: an app nobody has seen before still gets a key, so approving a
// new app does not need a code change.
func AppKeyFromTitle(title string) string {
	keys := AppKeysFromTitle(title)
	if len(keys) == 0 {
		return ""
	}
	return keys[0]
}

// AppKeysFromTitle returns the candidate app keys of a window title.
//
// A title names the app on one side of the " - " separator and the document
// on the other, but which side is which is not fixed: "记事本 - 文本文档"
// names the app first, "Untitled - Notepad" names it last. Both candidates
// are returned so one approval covers the app whichever way it is titled.
func AppKeysFromTitle(title string) []string {
	t := strings.TrimSpace(title)
	if t == "" {
		return nil
	}
	parts := strings.Split(t, " - ")
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, part := range parts {
		key := appKey(part)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

// appKey normalizes one title segment into an app key.
func appKey(part string) string {
	key := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(part), "*"))
	if runes := []rune(key); len(runes) > 64 {
		// Cut on a rune boundary: a split rune is not a key.
		key = string(runes[:64])
	}
	return strings.ToLower(strings.TrimSpace(key))
}
