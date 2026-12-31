package main

import (
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Pure matching / text helpers shared by the desktop drivers. They live in a
// platform-neutral file so they can be unit tested on any OS.

func truncateForLog(s string, max int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", "\\n"))
	if max <= 0 || len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// valueMatches compares the composer text read back from the UI against what
// was written: exact match, equal after trimming trailing whitespace/newlines,
// equal after nbsp normalization, or equal after trimming both ends.
func valueMatches(got, want string) bool {
	a := strings.ReplaceAll(strings.ReplaceAll(got, "\r\n", "\n"), "\r", "\n")
	b := strings.ReplaceAll(strings.ReplaceAll(want, "\r\n", "\n"), "\r", "\n")
	if a == b {
		return true
	}
	if strings.TrimRight(a, " \n\t") == strings.TrimRight(b, " \n\t") {
		return true
	}
	if strings.ReplaceAll(a, "\u00a0", " ") == strings.ReplaceAll(b, "\u00a0", " ") {
		return true
	}
	if strings.TrimSpace(a) == strings.TrimSpace(b) {
		return true
	}
	return false
}

func normalizeFolderPath(p string) string {
	t := strings.TrimSpace(strings.Trim(strings.TrimSpace(p), `"`))
	for len(t) > 1 && strings.HasSuffix(t, "/") {
		t = t[:len(t)-1]
	}
	return t
}

// anyItemMatchesPath reports whether a folder-menu candidate names target
// (exact path, trailing suffix, basename, or ~/... abbreviation).
func anyItemMatchesPath(candidates []string, target, home string) bool {
	t := normalizeFolderPath(target)
	if t == "" {
		return false
	}
	base := filepath.Base(t)
	homeNorm := normalizeFolderPath(home)
	for _, item := range candidates {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if strings.EqualFold(item, t) || strings.EqualFold(item, base) {
			return true
		}
		if strings.HasSuffix(strings.ToLower(item), strings.ToLower(t)) {
			return true
		}
		if homeNorm != "" && strings.HasPrefix(t, homeNorm+"/") {
			tilde := "~/" + t[len(homeNorm)+1:]
			if strings.EqualFold(item, tilde) || strings.HasSuffix(strings.ToLower(item), strings.ToLower(tilde)) {
				return true
			}
		}
	}
	return false
}

// labelMatchesModel maps the bridge's model ids onto the model selector labels.
func labelMatchesModel(name, model string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	lower := strings.ToLower(name)
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "auto":
		return strings.Contains(lower, "自动") || strings.Contains(lower, "auto")
	case "helium":
		return strings.Contains(lower, "helium")
	case "neon":
		return strings.Contains(lower, "neon")
	case "carbon":
		return strings.Contains(lower, "carbon")
	default:
		return strings.Contains(lower, strings.ToLower(strings.TrimSpace(model)))
	}
}

func stringInList(s string, list []string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for _, want := range list {
		if strings.EqualFold(s, strings.TrimSpace(want)) {
			return true
		}
	}
	return false
}
