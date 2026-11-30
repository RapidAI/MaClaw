package notification

import (
	"errors"
	"strings"
)

var (
	errDisplayRepeat = errors.New("display_repeat must be once or many")
	errDisplayCycle  = errors.New("display_cycle must be empty, day, week, month, or year")
)

// How a pinned banner treats its action button. Once (the admin default)
// retires the banner on this computer until the cycle ends. Many leaves it
// up, so the button can be used again. An empty repeat on a row written
// before this field existed is many: those banners did not retire on click.
const (
	DisplayOnce = "once"
	DisplayMany = "many"
)

// When a once-banner comes back. Empty means the click retires it forever.
const (
	DisplayDay   = "day"
	DisplayWeek  = "week"
	DisplayMonth = "month"
	DisplayYear  = "year"
)

// keepStoredPinnedSchedule reports that a pinned full-row write left
// display_repeat empty. Empty is how a cascade sender from before the field
// existed looks, so a repeat push must not turn a stored once/day into many.
// An explicit once or many is a real edit. A notice that is not pinned does
// not keep a schedule. The first insert of an empty repeat still becomes many.
func keepStoredPinnedSchedule(repeat string, pinned, hasStored bool) bool {
	return hasStored && pinned && strings.TrimSpace(repeat) == ""
}

// normalizePinnedSchedule canonicalizes the floating-banner schedule.
// A notice that is not pinned stores neither field. emptyRepeatIsOnce is
// for the admin form, whose default is once; a cascade omits the fields
// when the sender predates them, and the first insert of that payload stays many.
func normalizePinnedSchedule(repeat, cycle string, pinned, emptyRepeatIsOnce bool) (string, string, error) {
	if !pinned {
		return "", "", nil
	}
	repeat = strings.ToLower(strings.TrimSpace(repeat))
	cycle = strings.ToLower(strings.TrimSpace(cycle))
	if repeat == "" {
		if emptyRepeatIsOnce {
			repeat = DisplayOnce
		} else {
			repeat = DisplayMany
		}
	}
	if repeat != DisplayOnce && repeat != DisplayMany {
		return "", "", errDisplayRepeat
	}
	switch cycle {
	case "", DisplayDay, DisplayWeek, DisplayMonth, DisplayYear:
	default:
		return "", "", errDisplayCycle
	}
	return repeat, cycle, nil
}

// clientDisplayRepeat is what the desktop banner reads. A pinned row with
// no stored value is many, so an old banner is not retired by the first click
// after the hub is upgraded.
func clientDisplayRepeat(raw string, pinned bool) string {
	if !pinned {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(raw), DisplayOnce) {
		return DisplayOnce
	}
	return DisplayMany
}

func clientDisplayCycle(raw string, pinned bool) string {
	if !pinned {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case DisplayDay, DisplayWeek, DisplayMonth, DisplayYear:
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}
