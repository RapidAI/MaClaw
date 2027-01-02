package guiapp

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

var xrandrConnRe = regexp.MustCompile(`^(\S+)\s+connected\s+(primary\s+)?(\d+)x(\d+)\+(-?\d+)\+(-?\d+)`)

// clampNormCoord clamps a normalized [0,1] coordinate and turns NaN/Inf into 0.
func clampNormCoord(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// scrollStepsFromDeltaY converts a wheel DeltaY value into a bounded [1..5]
// discrete scroll step count (0 if DeltaY is invalid or zero).
func scrollStepsFromDeltaY(deltaY float64) int {
	if math.IsNaN(deltaY) || math.IsInf(deltaY, 0) || deltaY == 0 {
		return 0
	}
	steps := int(math.Round(math.Abs(deltaY) / 100.0))
	if steps < 1 {
		steps = 1
	}
	if steps > 5 {
		steps = 5
	}
	return steps
}

// rcTruncateInputRunes caps a UTF-8 string to at most maxRunes runes to prevent
// oversized text-injection payloads from stalling input tools or hitting ARG_MAX.
func rcTruncateInputRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || len(s) <= maxRunes {
		return s
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			return s[:i]
		}
		n++
	}
	return s
}

// chunkUTF16ForCGEvent splits a UTF-16 slice into chunks of at most maxUnits
// (macOS CGEventKeyboardSetUnicodeString caps at 20 units) without splitting a
// UTF-16 surrogate pair.
func chunkUTF16ForCGEvent(u16 []uint16, maxUnits int) [][]uint16 {
	if len(u16) == 0 {
		return nil
	}
	if maxUnits < 2 {
		maxUnits = 16
	}
	var chunks [][]uint16
	for i := 0; i < len(u16); {
		end := i + maxUnits
		if end >= len(u16) {
			end = len(u16)
		} else {
			// Avoid cutting between high surrogate (0xD800..0xDBFF) and low surrogate.
			last := u16[end-1]
			if last >= 0xD800 && last <= 0xDBFF {
				end--
			}
		}
		if end <= i {
			end = i + 1
		}
		chunks = append(chunks, u16[i:end])
		i = end
	}
	return chunks
}

// parseXrandrMonitors parses `xrandr --query` output into primary-first sorted
// monitors with stable sequential IDs ("0", "1", ...).
func parseXrandrMonitors(output string) []mrdp.Monitor {
	var mons []mrdp.Monitor
	for _, line := range strings.Split(output, "\n") {
		m := xrandrConnRe.FindStringSubmatch(strings.TrimSpace(line))
		if len(m) != 7 {
			continue
		}
		w, _ := strconv.Atoi(m[3])
		h, _ := strconv.Atoi(m[4])
		x, _ := strconv.Atoi(m[5])
		y, _ := strconv.Atoi(m[6])
		if w <= 0 || h <= 0 {
			continue
		}
		mons = append(mons, mrdp.Monitor{
			Name:        m[1],
			X:           x,
			Y:           y,
			Width:       w,
			Height:      h,
			ScaleFactor: 1.0,
			Primary:     strings.TrimSpace(m[2]) == "primary",
		})
	}
	if len(mons) == 0 {
		return nil
	}
	sort.Slice(mons, func(i, j int) bool {
		if mons[i].Primary != mons[j].Primary {
			return mons[i].Primary
		}
		if mons[i].X != mons[j].X {
			return mons[i].X < mons[j].X
		}
		return mons[i].Y < mons[j].Y
	})
	for i := range mons {
		mons[i].ID = strconv.Itoa(i)
	}
	return mons
}

var x11CodeKeysymTable = map[string]string{
	"Enter": "Return", "Backspace": "BackSpace", "Tab": "Tab", "Escape": "Escape",
	"Space": "space", "Delete": "Delete", "Insert": "Insert",
	"Home": "Home", "End": "End", "PageUp": "Page_Up", "PageDown": "Page_Down",
	"ArrowLeft": "Left", "ArrowUp": "Up", "ArrowRight": "Right", "ArrowDown": "Down",
	"ControlLeft": "Control_L", "ControlRight": "Control_R",
	"ShiftLeft": "Shift_L", "ShiftRight": "Shift_R",
	"AltLeft": "Alt_L", "AltRight": "Alt_R",
	"MetaLeft": "Super_L", "MetaRight": "Super_R",
	"Minus": "minus", "Equal": "equal",
	"BracketLeft": "bracketleft", "BracketRight": "bracketright",
	"Backslash": "backslash", "Semicolon": "semicolon", "Quote": "apostrophe",
	"Comma": "comma", "Period": "period", "Slash": "slash", "Backquote": "grave",
}

// mapCodeToX11Keysym maps browser KeyboardEvent.code / key to an xdotool keysym.
func mapCodeToX11Keysym(code, key string) string {
	c := strings.TrimSpace(code)
	if v, ok := x11CodeKeysymTable[c]; ok {
		return v
	}
	if len(c) == 4 && strings.HasPrefix(c, "Key") && c[3] >= 'A' && c[3] <= 'Z' {
		return strings.ToLower(c[3:])
	}
	if len(c) == 6 && strings.HasPrefix(c, "Digit") && c[5] >= '0' && c[5] <= '9' {
		return c[5:]
	}
	if len(c) >= 2 && len(c) <= 3 && c[0] == 'F' {
		if n, err := strconv.Atoi(c[1:]); err == nil && n >= 1 && n <= 24 {
			return c
		}
	}
	k := strings.TrimSpace(key)
	if len(k) == 1 && ((k[0] >= 'a' && k[0] <= 'z') || (k[0] >= 'A' && k[0] <= 'Z') || (k[0] >= '0' && k[0] <= '9')) {
		return k
	}
	return ""
}
