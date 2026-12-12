//go:build windows

package guiapp

import (
	"github.com/UserExistsError/conpty"
)

func remotePTYCapability() (bool, string) {
	if conpty.IsConPtyAvailable() {
		return true, "ConPTY is available"
	}
	return false, "Windows ConPTY is not available on this system"
}

func remotePTYInteractiveSmokeProbe() (bool, string) {
	return false, errExternalProgrammingToolsDisabled().Error()
}

func remoteClaudeLaunchSmokeProbe(cmd CommandSpec) (bool, string) {
	_ = cmd
	return false, errExternalProgrammingToolsDisabled().Error()
}
