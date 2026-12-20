//go:build !windows

package guiapp

// The non-Windows build cannot read the physical key state, so every seam
// reports "unknown". The takeover guard then stays inert: it never blocks an
// action instead of guessing that the operator is typing.

var skydiveRawHeldKeyCodes = func() ([]int, bool) { return nil, false }

var skydiveRawMouseButton = func() (bool, bool) { return false, false }

var skydiveRawPointer = func() (int, int, bool) { return 0, 0, false }
