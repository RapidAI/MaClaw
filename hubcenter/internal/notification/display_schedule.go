package notification

import (
	"errors"
	"strings"
)

// ErrDisplayRepeat and ErrDisplayCycle reject a pinned schedule the desktop
// does not understand. Empty is not an error: it means many and no cycle.
var (
	ErrDisplayRepeat = errors.New("display_repeat must be once or many")
	ErrDisplayCycle  = errors.New("display_cycle must be empty, day, week, month, or year")
	ErrDisplayLimit  = errors.New("display_limit must be between 1 and 999")
)

// DisplayLimitMax is the largest click count an admin can set for many.
const DisplayLimitMax = 999

// How a pinned banner treats its action button. Once (the admin default)
// retires the banner on that computer until the cycle ends. Many leaves it
// up. An empty repeat on a row written before this field existed is many.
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

// KeepStoredPinnedSchedule reports that a pinned full-row write left
// display_repeat empty. Empty is how a replica from before the field existed
// looks, so applying that replica must not wipe a stored once/day. An explicit
// once or many is a real edit. A notice that is not pinned does not keep a
// schedule.
func KeepStoredPinnedSchedule(repeat string, pinned, hasStored bool) bool {
	return hasStored && pinned && strings.TrimSpace(repeat) == ""
}

// normalizePinnedSchedule canonicalizes the floating-banner schedule.
// A notice that is not pinned stores none of the fields. emptyRepeatIsOnce is
// for the admin form, whose default is once. Once always stores a limit of 1.
// Many stores the admin's count. Limit 0 stays up: the admin form sends it
// for 永久显示, and a payload that omits the count arrives as 0.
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
		return "", "", 0, ErrDisplayRepeat
	}
	switch cycle {
	case "", DisplayDay, DisplayWeek, DisplayMonth, DisplayYear:
	default:
		return "", "", 0, ErrDisplayCycle
	}
	if repeat == DisplayOnce {
		return repeat, cycle, 1, nil
	}
	if limit == 0 {
		return repeat, cycle, 0, nil
	}
	if limit < 1 || limit > DisplayLimitMax {
		return "", "", 0, ErrDisplayLimit
	}
	return repeat, cycle, limit, nil
}
