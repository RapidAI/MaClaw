//go:build !windows

package guiautomation

// CheckUIPIAllowed is a no-op off Windows: UIPI is a Windows-only
// mechanism, and every other platform accepts synthetic input.
func CheckUIPIAllowed(px, py int, hasPoint bool) (bool, string) {
	return true, ""
}
