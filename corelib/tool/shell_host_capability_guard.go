package tool

import "strings"

// HostShellCapabilityGuards is the hard-block set every host shell surface
// applies before it runs anything: raw ssh, database clients, broad browser
// kills, browser-side-effect HTTP, and shell browser automation.
//
// The set is data so a new host does not grow its own copy and drift. A
// command one surface refuses must be refused by every surface: a capability
// that one path still carries is a capability the plan never granted.
var HostShellCapabilityGuards = []func(string) (string, bool){
	RejectRawSSHCommand,
	RejectShellDatabaseCLI,
	RejectBroadBrowserKillCommand,
	RejectBrowserSideEffectHTTPCommand,
	RejectShellBrowserAutomationCommand,
}

// RejectShellCommandOutsideHostCapability reports the first hard block that
// applies to the command, or "" when the command may run.
//
// Use it ahead of any host shell executor. The verifying phase runs a
// model-declared command by itself, so the same boundary every interactive
// shell surface keeps has to hold there too.
func RejectShellCommandOutsideHostCapability(command string) (string, bool) {
	command = trimShellCommand(command)
	if command == "" {
		return "", false
	}
	for _, guard := range HostShellCapabilityGuards {
		if rejection, rejected := guard(command); rejected {
			return rejection, true
		}
	}
	return "", false
}

// trimShellCommand keeps the guard helpers honest about the empty command:
// an empty command is not a command, and a guard must not report it.
func trimShellCommand(command string) string {
	return strings.TrimSpace(command)
}
