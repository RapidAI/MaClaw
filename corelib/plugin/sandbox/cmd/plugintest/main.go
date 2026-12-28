// Command plugintest builds a plugin source directory and talks to the child.
// It ships beside the GUI. It does not register the child with the running MaClaw.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/plugin/sandbox"
)

func main() {
	dir := flag.String("dir", "", "task working_dir")
	tool := flag.String("tool", "", "optional tool name to invoke instead of the first listed tool")
	command := flag.String("command", "", "optional slash command name to run")
	commandArg := flag.String("command-arg", "", "optional raw argument string for -command")
	grantsCSV := flag.String("grants", "", "optional comma-separated advanced grants to simulate")
	flag.Parse()
	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(os.Stderr, "plugintest -dir <working_dir> [-tool <name>] [-command <name>] [-command-arg <text>] [-grants <g1,g2>]")
		os.Exit(2)
	}
	var grants []string
	for _, raw := range strings.Split(*grantsCSV, ",") {
		if g := strings.TrimSpace(raw); g != "" {
			grants = append(grants, g)
		}
	}
	res, err := sandbox.Run(context.Background(), sandbox.Options{
		Dir:        *dir,
		Tool:       strings.TrimSpace(*tool),
		Command:    strings.TrimSpace(*command),
		CommandArg: *commandArg,
		Grants:     grants,
	})
	if res.Transcript != "" {
		fmt.Print(res.Transcript)
	}
	if err != nil || !res.CallOK {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}
