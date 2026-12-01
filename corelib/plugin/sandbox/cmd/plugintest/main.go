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
	flag.Parse()
	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(os.Stderr, "plugintest -dir <working_dir>")
		os.Exit(2)
	}
	res, err := sandbox.Run(context.Background(), sandbox.Options{Dir: *dir})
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
