package notification

import (
	"errors"
	"strings"
)

var (
	errDisplayRepeat = errors.New("display_repeat must be once or many")
	errDisplayCycle  = errors.New("display_cycle must be empty, day, week, month, or year")
	errDisplayLimit  = errors.New("display_limit must be between 1 and 999")
)

// DisplayLimitMax is the largest click count an admin can set for many.
const DisplayLimitMax = 999

// How a pinned banner treats its action button. Once (the admin default)
// retires the banner after one click until the cycle ends. Many retires it
// after the stored click count. An empty repeat on a row written before
// this field existed is many with no count: those banners do not retire.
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
// A notice that is not pinned stores none of the fields. emptyRepeatIsOnce is
// for the admin form, whose default is once; a cascade omits the fields
// when the sender predates them, and the first insert of that payload stays
// many with no click limit. Once always stores a limit of 1. Many stores the
// admin's count. Limit 0 stays up: the admin form sends it for 永久显示, and
// a cascade that omits the count arrives as 0, so an already-published banner
// does not start retiring after an upgrade.
func normalizePinnedSchedule(repeat, cycle string, limit int, pinned, emptyRepeatIsOnce bool) (string, string, int, error) {
	if !pinned {
		return "", "", 0, nil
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
		return "", "", 0, errDisplayRepeat
	}
	switch cycle {
	case "", DisplayDay, DisplayWeek, DisplayMonth, DisplayYear:
	default:
		return "", "", 0, errDisplayCycle
	}
	if repeat == DisplayOnce {
		return repeat, cycle, 1, nil
	}
	if limit == 0 {
		return repeat, cycle, 0, nil
	}
	if limit < 1 || limit > DisplayLimitMax {
		return "", "", 0, errDisplayLimit
	}
	return repeat, cycle, limit, nil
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

// clientDisplayLimit is the click count the desktop banner enforces.
// Once is one click. Many uses the stored count. Zero means a legacy many
// that does not retire.
func clientDisplayLimit(repeat string, limit int, pinned bool) int {
	if !pinned {
		return 0
	}
	if strings.EqualFold(strings.TrimSpace(repeat), DisplayOnce) {
		return 1
	}
	if limit < 1 {
		return 0
	}
	if limit > DisplayLimitMax {
		return DisplayLimitMax
	}
	return limit
}
