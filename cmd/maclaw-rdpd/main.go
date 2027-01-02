package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/RapidAI/CodeClaw/rdpd"
)

var (
	serviceVersion = "dev"
	serviceCommit  = ""
	serviceBuiltAt = ""
)

func main() {
	listenAddr := flag.String("listen", fmt.Sprintf("127.0.0.1:%d", mrdp.DefaultContainerPort), "TCP listen address (cloud container / local Windows mode)")
	listenUnix := flag.String("listen-unix", "", "User-exclusive 0600 Unix socket path (desktop mode)")
	token := flag.String("token", os.Getenv("MACLAW_MRDP_TOKEN"), "Bearer token for SHA-256 digest authentication")
	executorID := flag.String("executor-id", os.Getenv("MACLAW_EXECUTOR_ID"), "Container or host executor identifier")

	svcName := flag.String("service-name", "MaClawRDPD", "Windows NT Service name")
	svcInstall := flag.Bool("service-install", false, "Install maclaw-rdpd as an auto-start Windows NT Service")
	svcUninstall := flag.Bool("service-uninstall", false, "Stop and uninstall the Windows NT Service")
	svcStart := flag.Bool("service-start", false, "Start the Windows NT Service")
	svcStop := flag.Bool("service-stop", false, "Stop the Windows NT Service")
	svcRun := flag.Bool("service-run", false, "Internal: run under Windows SCM (Session 0 supervisor)")
	svcWorker := flag.Bool("service-worker", false, "Internal: run as Session 1+ interactive worker")
	flag.Parse()

	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	action := ""
	switch {
	case *svcInstall:
		action = "install"
	case *svcUninstall:
		action = "uninstall"
	case *svcStart:
		action = "start"
	case *svcStop:
		action = "stop"
	case *svcRun:
		action = "run"
	case *svcWorker:
		action = "worker"
	}

	if closeLog := setupLogFile(action); closeLog != nil {
		defer closeLog()
	}
	log.Printf("[maclaw-rdpd] version=%s commit=%s built_at=%s action=%s", serviceVersion, serviceCommit, serviceBuiltAt, action)

	var workerParts []string
	if strings.TrimSpace(*listenAddr) != "" {
		workerParts = append(workerParts, "--listen", *listenAddr)
	}
	if strings.TrimSpace(*executorID) != "" {
		workerParts = append(workerParts, "--executor-id", *executorID)
	}
	workerArgs := strings.Join(workerParts, " ")

	runHTTP := func(stop <-chan struct{}) {
		resolvedToken := strings.TrimSpace(*token)
		if resolvedToken == "" {
			resolvedToken = readMachineEnvFallback("MACLAW_MRDP_TOKEN")
		}
		if resolvedToken == "" {
			log.Printf("[maclaw-rdpd] WARN: MACLAW_MRDP_TOKEN / --token is empty; all HTTP requests will return 401")
		}
		srv := rdpd.NewServer(resolvedToken, serviceVersion, *executorID, rdpd.DefaultWorkerFactory())
		if metricsDir := defaultMetricsDir(); metricsDir != "" {
			if ms, mErr := rdpd.OpenMetricsStore(filepath.Join(metricsDir, "rdpd_metrics.db")); mErr == nil {
				srv.SetMetricsStore(ms)
				defer ms.Close()
				log.Printf("[maclaw-rdpd] sqlite metrics enabled at %s", filepath.Join(metricsDir, "rdpd_metrics.db"))
			} else {
				log.Printf("[maclaw-rdpd] WARN: sqlite metrics disabled: %v", mErr)
			}
		}
		closeAudio := registerPlatformAudio(srv)
		defer closeAudio()
		httpSrv := &http.Server{Handler: srv.Handler()}

		var ln net.Listener
		var err error
		if *listenUnix != "" {
			if err = os.MkdirAll(filepath.Dir(*listenUnix), 0o700); err != nil {
				log.Fatalf("[maclaw-rdpd] mkdir unix dir: %v", err)
			}
			_ = os.Remove(*listenUnix)
			ln, err = net.Listen("unix", *listenUnix)
			if err != nil {
				log.Fatalf("[maclaw-rdpd] listen unix %s: %v", *listenUnix, err)
			}
			if err = os.Chmod(*listenUnix, 0o600); err != nil {
				log.Fatalf("[maclaw-rdpd] chmod unix socket: %v", err)
			}
			log.Printf("[maclaw-rdpd] listening on unix:%s (0600)", *listenUnix)
		} else {
			ln, err = net.Listen("tcp", *listenAddr)
			if err != nil {
				log.Fatalf("[maclaw-rdpd] listen tcp %s: %v", *listenAddr, err)
			}
			log.Printf("[maclaw-rdpd] listening on tcp://%s", *listenAddr)
		}

		go func() {
			if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
				log.Fatalf("[maclaw-rdpd] serve: %v", err)
			}
		}()

		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		select {
		case <-sigCh:
		case <-stop:
		}
		_ = httpSrv.Close()
	}

	if handled, err := handlePlatformServiceFlags(*svcName, action, workerArgs, runHTTP); handled {
		if err != nil {
			log.Fatalf("[maclaw-rdpd] service %s failed: %v", action, err)
		}
		return
	}

	runHTTP(nil)
}

func defaultMetricsDir() string {
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		return filepath.Join(pd, "MaClaw", "metrics")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".maclaw", "metrics")
	}
	return ""
}

func setupLogFile(action string) func() {
	var dir string
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		dir = filepath.Join(pd, "MaClaw", "logs")
	} else if home, err := os.UserHomeDir(); err == nil && home != "" {
		dir = filepath.Join(home, ".maclaw", "logs")
	}
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil
	}
	name := "maclaw-rdpd.log"
	if action == "worker" {
		name = "maclaw-rdpd-worker.log"
	}
	path := filepath.Join(dir, name)
	const maxLogBytes = 5 << 20 // 5 MiB
	if fi, err := os.Stat(path); err == nil && fi.Size() >= maxLogBytes {
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil
	}
	log.SetOutput(io.MultiWriter(os.Stderr, f))
	return func() { _ = f.Close() }
}
