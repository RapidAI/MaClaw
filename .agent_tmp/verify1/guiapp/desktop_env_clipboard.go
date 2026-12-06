package guiapp

import (
	"os"
	"strings"
)

// desktopEnvClipboardTempFile makes the file the clipboard goes through
// on the platforms where the console code page would otherwise change
// the text that is read or written.
func desktopEnvClipboardTempFile() (string, error) {
	file, err := os.CreateTemp("", "maclaw-clipboard-*.txt")
	if err != nil {
		return "", err
	}
	name := file.Name()
	_ = file.Close()
	return name, nil
}

// desktopEnvPowerShellString quotes a path for a PowerShell command.
func desktopEnvPowerShellString(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "''") + "'"
}
