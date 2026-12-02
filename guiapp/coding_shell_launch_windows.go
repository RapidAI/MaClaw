//go:build windows

package guiapp

import (
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// newCodingShellCommand starts the shell the coding bash tool selected.
//
// cmd.exe must not go through exec.Command's argument vector. EscapeArg
// rewrites every inner quote to \", and cmd.exe neither unescapes \" nor
// treats it as a quote. /s then strips the wrong pair, so a quoted path or a
// continued quoted token arrives broken. SysProcAttr.CmdLine is the command
// line CreateProcess receives; /s strips exactly the outer pair and leaves
// the model's quotes in place. PowerShell stays on -Command: the user script
// is already UTF-8 base64 inside the wrapper, so its quotes never reach the
// CLI parser.
func newCodingShellCommand(shellName string, shellArgs []string) *exec.Cmd {
	if !codingCmdLaunchIsVerbatim(shellName, shellArgs) {
		return exec.Command(shellName, shellArgs...)
	}
	cmd := exec.Command(shellName)
	exe := cmd.Path
	if exe == "" {
		exe = shellName
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: `"` + exe + `" /d /s /c "` + shellArgs[3] + `"`,
	}
	return cmd
}

func codingCmdLaunchIsVerbatim(shellName string, shellArgs []string) bool {
	return len(shellArgs) == 4 &&
		strings.EqualFold(filepath.Base(shellName), "cmd.exe") &&
		shellArgs[0] == "/d" && shellArgs[1] == "/s" && shellArgs[2] == "/c"
}
