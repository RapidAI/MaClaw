//go:build windows

package guiapp

import (
	"strings"
	"testing"
)

func TestCodingCmdLaunchKeepsInnerQuotesOnTheCommandLine(t *testing.T) {
	command := "echo \"hello world\" ^\r\n|| echo fallback-ran"
	shell, args := windowsCodingBashInvocation(command)
	cmd := newCodingShellCommand(shell, args)
	line := ""
	if cmd.SysProcAttr != nil {
		line = cmd.SysProcAttr.CmdLine
	}
	if !strings.Contains(line, `"hello world"`) || strings.Contains(line, `\"`) {
		t.Fatalf("CmdLine = %q", line)
	}
	if !strings.Contains(line, "/d /s /c ") {
		t.Fatalf("CmdLine = %q", line)
	}
}
