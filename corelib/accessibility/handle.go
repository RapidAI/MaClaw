package accessibility

import "strconv"

// WindowHandleHex is the sidecar form of a window id. The sidecar parses
// this string as a pointer-width integer. A 32-bit signed field would
// truncate handles above 2^31-1.
func WindowHandleHex(id uint64) string {
	return strconv.FormatUint(id, 16)
}
