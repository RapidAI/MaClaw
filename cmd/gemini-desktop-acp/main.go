// gemini-desktop-acp forwards prompts to the Gemini desktop app (Windows UIA on
// Windows, Accessibility API on macOS)
// (Gemini.exe) so callers reuse the desktop app's signed-in account, quota and
// task abilities (chat/task mode, connected folder) without an API key.
//
// It speaks two stdio protocols over the same in-memory task queue:
//   - ACP (default): session/prompt for MaClaw, plus gemini/task_* extension
//     methods for submitting, polling, waiting for and cancelling tasks.
//   - MCP (-mcp): Model Context Protocol tools (gemini_start_task,
//     gemini_task_status, ...) for bots and other MCP-speaking tools.
//
// stdout is reserved for protocol NDJSON. All logs go to stderr.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

var version = "0.1.0"

// stdout/stderr are variables so tests can capture the program output.
var (
	stdout io.Writer = os.Stdout
	stderr io.Writer = os.Stderr
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	fs := flag.NewFlagSet("gemini-desktop-acp", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	showVersion := fs.Bool("version", false, "print version")
	doctor := fs.Bool("doctor", false, "check Gemini desktop window availability and exit")
	mode := fs.String("mode", "task", "Gemini desktop mode for each turn: task | chat")
	folder := fs.String("folder", "", "default working folder for task mode (ACP session cwd takes precedence)")
	model := fs.String("model", "", "Gemini model id: auto | helium | neon | carbon (default: keep the app's current model)")
	mcpMode := fs.Bool("mcp", false, "serve Model Context Protocol (MCP) over stdio instead of ACP")
	newChat := fs.Bool("new-chat", true, "start a fresh Gemini conversation for every prompt")
	waitIdle := fs.Duration("wait-idle", 30*time.Second, "how long to wait while Gemini is busy generating another answer")
	turnTimeout := fs.Duration("turn-timeout", 5*time.Minute, "max time to wait for one Gemini reply")
	minimizeAfter := fs.Bool("minimize-after-turn", true, "re-minimize the Gemini window after a turn if it was minimized before")
	launch := fs.Bool("launch", true, "start Gemini desktop when its window is not found")
	lockWait := fs.Duration("lock-wait", 10*time.Minute, "how long to wait while another process is driving the Gemini window")
	geminiExe := fs.String("gemini-exe", "", "path to Gemini desktop executable/app (default auto-detect; Windows: %LOCALAPPDATA%\\Google\\Gemini\\app-*\\Gemini.exe; macOS: /Applications/Gemini.app or GEMINI_DESKTOP_APP)")
	if len(args) == 0 {
		printHelp(stdout, fs)
		return 0
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printHelp(stdout, fs)
			return 0
		}
		fmt.Fprintf(stderr, "错误：%v\n使用 -h 查看帮助。\n", err)
		return 2
	}
	if rest := fs.Args(); len(rest) > 0 {
		if len(rest) == 1 && strings.EqualFold(strings.TrimSpace(rest[0]), "help") {
			printHelp(stdout, fs)
			return 0
		}
		fmt.Fprintf(stderr, "错误：多余的参数 %v\n使用 -h 查看帮助。\n", rest)
		return 2
	}
	if *showVersion {
		fmt.Fprintf(stdout, "gemini-desktop-acp %s\n", version)
		return 0
	}

	cfg := Config{
		Mode:              strings.ToLower(strings.TrimSpace(*mode)),
		Folder:            strings.TrimSpace(*folder),
		Model:             strings.ToLower(strings.TrimSpace(*model)),
		NewChat:           *newChat,
		WaitIdle:          *waitIdle,
		TurnTimeout:       *turnTimeout,
		MinimizeAfterTurn: *minimizeAfter,
		PollInterval:      200 * time.Millisecond,
		LaunchGemini:      *launch,
		GeminiExe:         strings.TrimSpace(*geminiExe),
		LockName:          defaultTurnLockName,
		LockWait:          *lockWait,
	}
	if cfg.Mode != "task" && cfg.Mode != "chat" {
		fmt.Fprintf(stderr, "错误：invalid -mode %q (want task or chat)\n使用 -h 查看帮助。\n", *mode)
		return 2
	}
	if cfg.Model != "" && cfg.Model != "keep" && !isKnownModel(cfg.Model) {
		fmt.Fprintf(stderr, "错误：invalid -model %q (want auto, helium, neon, carbon)\n使用 -h 查看帮助。\n", *model)
		return 2
	}

	lg := log.New(stderr, "[gemini-desktop-acp] ", log.LstdFlags|log.Lmsgprefix)
	drv, err := newUIDriver(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "init driver: %v\n", err)
		return 1
	}
	defer func() { _ = drv.Close() }()

	if *doctor {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		st, err := drv.Status(ctx)
		if err != nil {
			fmt.Fprintf(stdout, "status: FAIL (%v)\n", err)
			return 1
		}
		b, _ := json.MarshalIndent(st, "", "  ")
		fmt.Fprintf(stdout, "status:\n%s\n", b)
		if !st.Found {
			fmt.Fprintln(stdout, "Gemini desktop window: NOT FOUND")
			return 1
		}
		fmt.Fprintf(stdout, "Gemini desktop window: OK (pid=%d iconic=%v doc=%q)\n", st.PID, st.Iconic, st.Doc)
		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *mcpMode {
		srv := NewMCPServer(cfg, drv, lg)
		return serveUntilSignal(ctx, func() error { return srv.ServeStdio(ctx, os.Stdin, stdout) }, srv.Shutdown, "mcp", lg)
	}
	srv := NewServer(cfg, drv, lg)
	return serveUntilSignal(ctx, func() error { return srv.ServeStdio(ctx, os.Stdin, stdout) }, srv.Shutdown, "acp", lg)
}

// serveUntilSignal runs serve until it returns or the signal context ends. On
// a signal it triggers graceful shutdown (cancel tasks, close the driver)
// instead of leaving the process stuck on a stdin read, then exits.
func serveUntilSignal(ctx context.Context, serve func() error, shutdown func(), label string, lg *log.Logger) int {
	done := make(chan error, 1)
	go func() { done <- serve() }()
	select {
	case err := <-done:
		if err != nil {
			lg.Printf("serve %s: %v", label, err)
			return 1
		}
		return 0
	case <-ctx.Done():
		lg.Printf("signal received, shutting down %s server", label)
		shutdownDone := make(chan struct{})
		go func() {
			shutdown()
			close(shutdownDone)
		}()
		select {
		case <-shutdownDone:
		case <-time.After(15 * time.Second):
			lg.Printf("shutdown timed out")
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
		return 0
	}
}
