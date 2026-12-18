//go:build !windows

package guiautomation

func pasteChord(InputSimulator, string, ...string) error {
	return ErrPasteChordUnavailable
}
