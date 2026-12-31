package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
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
	listenAddr := flag.String("listen", fmt.Sprintf("0.0.0.0:%d", mrdp.DefaultContainerPort), "TCP listen address (cloud container mode)")
	listenUnix := flag.String("listen-unix", "", "User-exclusive 0600 Unix socket path (desktop mode)")
	token := flag.String("token", os.Getenv("MACLAW_MRDP_TOKEN"), "Bearer token for SHA-256 digest authentication")
	executorID := flag.String("executor-id", os.Getenv("MACLAW_EXECUTOR_ID"), "Container or host executor identifier")
	flag.Parse()

	log.Printf("[maclaw-rdpd] version=%s commit=%s built_at=%s", serviceVersion, serviceCommit, serviceBuiltAt)

	srv := rdpd.NewServer(*token, serviceVersion, *executorID, rdpd.DefaultWorkerFactory())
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
	<-sigCh
	_ = httpSrv.Close()
}
