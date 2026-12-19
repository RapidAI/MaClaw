package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd := strings.ToLower(strings.TrimSpace(os.Args[1]))
	args := os.Args[2:]
	var err error
	switch cmd {
	case "benchgate":
		err = runBenchGate(args)
	case "loadgen":
		err = runLoadGen(args)
	case "wsload":
		err = runWSLoad(args)
	case "baseline":
		err = runBaseline(args)
	case "help", "-h", "--help":
		usage()
		return
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "hubperf %s: %v\n", cmd, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "hubperf: hub/hubcenter performance tooling (Phase 0/4)")
	fmt.Fprintln(os.Stderr, "  benchgate -baseline FILE -current FILE [-thresholds FILE] [-benchstat-csv FILE] [-json] [-allow-missing]")
	fmt.Fprintln(os.Stderr, "  loadgen   -scenario FILE -base-url URL -concurrency N -duration 2h [-warmup 30s] [-report FILE] [-max-error-rate F] [-max-p99-ms F] [-min-rps F]")
	fmt.Fprintln(os.Stderr, "  wsload    -url WS_URL -concurrency N -duration 30m (-message STR|-message-file FILE) [-expect-response] [-report FILE] [-max-error-rate F] [-max-p99-ms F]")
	fmt.Fprintln(os.Stderr, "  baseline  -out DIR [-hub-pprof URL] [-hubcenter-pprof URL] [-profile-seconds 30] [-hub-db PATH] [-hubcenter-db PATH] [-hubcenter-log PATH] [-hub-pid N] [-hubcenter-pid N] [-skip-profiles] [-skip-hub] [-skip-hubcenter] [-strict]")
}

func writeJSONFile(path string, v any) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	return fs
}
