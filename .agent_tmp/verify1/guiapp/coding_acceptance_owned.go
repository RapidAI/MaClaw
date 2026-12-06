package guiapp

// acceptanceOwnedRank is one visible top-level window of the started
// process. A frame can take activation. A tool or no-activate window is
// the target when the process has no frame, and also when every frame is
// a tiny helper beside a much larger window. Windows, macOS, and Linux
// all rank with this rule; only the way a window is discovered differs.
type acceptanceOwnedRank struct {
	frame bool
	area  int
}

func acceptanceOwnedWindowEligible(visible, cloaked, hung bool, area int) bool {
	return visible && !cloaked && !hung && area > 0
}

// acceptanceFrameBeatsShadow reports whether a frame is the window to
// drive when the process also has a tool or no-activate window. The frame
// has to be at least 32×32 and at least a quarter of the other window.
// A 1×1 helper must not hide a fullscreen borderless game. A 400×436
// frame still beats a slightly larger shadow.
func acceptanceFrameBeatsShadow(frame, other int) bool {
	const minArea = 32 * 32
	if frame < minArea || other <= 0 {
		return false
	}
	return int64(frame)*4 >= int64(other)
}

// acceptancePreferOwnedWindow reports whether next replaces the window
// already recorded. The same kind keeps the larger area, and an equal
// area keeps the earlier window. Callers walk front to back.
func acceptancePreferOwnedWindow(have bool, best, next acceptanceOwnedRank) bool {
	if next.area <= 0 {
		return false
	}
	if !have {
		return true
	}
	if next.frame != best.frame {
		frame, other := best, next
		if next.frame {
			frame, other = next, best
		}
		if acceptanceFrameBeatsShadow(frame.area, other.area) {
			return next.frame
		}
	}
	return next.area > best.area
}
