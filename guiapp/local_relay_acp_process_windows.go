//go:build windows

package guiapp

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const localACPBatCreateNoWindow = 0x08000000

// newLocalACPBatCommand runs a .bat/.cmd candidate through cmd.exe /c with a
// fixed command line. The command path is absolute and quoted by the caller.
func newLocalACPBatCommand(command string, args []string) *exec.Cmd {
	comspec := strings.TrimSpace(os.Getenv("ComSpec"))
	if comspec == "" {
		comspec = `C:\Windows\System32\cmd.exe`
	}
	cmd := exec.Command(comspec)
	var line strings.Builder
	line.WriteString(quoteWindowsCmdArg(comspec))
	line.WriteString(" /d /s /c ")
	inner := "\"" + command + "\""
	for _, a := range args {
		inner += " " + quoteWindowsCmdArg(a)
	}
	line.WriteString("\"" + inner + "\"")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line.String(), CreationFlags: localACPBatCreateNoWindow}
	return cmd
}

// windowsCmdMetaChars are characters cmd.exe parses even when they would
// otherwise look like plain text. Args containing any of them are quoted.
const windowsCmdMetaChars = " \t\n\v\"&|<>^()%!;,="

func quoteWindowsCmdArg(arg string) string {
	if arg == "" {
		return "\"\""
	}
	if !strings.ContainsAny(arg, windowsCmdMetaChars) {
		return arg
	}
	var b strings.Builder
	b.WriteByte('"')
	backslashes := 0
	for i := 0; i < len(arg); i++ {
		ch := arg[i]
		if ch == '\\' {
			backslashes++
			continue
		}
		if ch == '"' {
			b.WriteString(strings.Repeat("\\", backslashes*2+1))
			b.WriteByte('"')
			backslashes = 0
			continue
		}
		if backslashes > 0 {
			b.WriteString(strings.Repeat("\\", backslashes))
			backslashes = 0
		}
		b.WriteByte(ch)
	}
	if backslashes > 0 {
		b.WriteString(strings.Repeat("\\", backslashes*2))
	}
	b.WriteByte('"')
	return b.String()
}

// configureLocalACPCommand hides the console window of the ACP agent.
func configureLocalACPCommand(cmd *exec.Cmd) {
	hideCommandWindow(cmd)
}

// terminateLocalACPProcessTree kills the agent and every child it started.
// The existing acpagent terminateProcess only kills the root process, which
// leaves orphaned tool processes behind on Windows; taskkill /T walks the
// tree first, then Process.Kill is the fallback.
func terminateLocalACPProcessTree(p *os.Process) {
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	kill := exec.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(p.Pid))
	hideCommandWindow(kill)
	_ = kill.Run()
	_ = p.Kill()
}
