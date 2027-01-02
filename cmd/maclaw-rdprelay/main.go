package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/rdprelay"
)

var (
	serviceVersion = "1.0.0"
	serviceCommit  = ""
	serviceBuiltAt = ""
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, "usage: %s <init|serve|version> [flags]\n", os.Args[0])
		os.Exit(2)
	}
	cmd := os.Args[1]
	switch cmd {
	case "version":
		fmt.Printf("maclaw-rdprelay %s %s %s\n", serviceVersion, serviceCommit, serviceBuiltAt)
	case "init":
		if err := runInit(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "init failed: %v\n", err)
			os.Exit(1)
		}
	case "serve":
		if err := runServe(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "serve failed: %v\n", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q (expected init, serve, or version)\n", cmd)
		os.Exit(2)
	}
}

func runInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	dbPath := fs.String("db", envOr("RDPRELAY_DB", "/var/lib/maclaw-rdprelay/rdprelay.db"), "SQLite DB path")
	passwordStdin := fs.Bool("password-stdin", false, "Read register password from stdin")
	forceReset := fs.Bool("force-reset", false, "Overwrite existing node identity and password")
	sanList := fs.String("san", envOr("RDPRELAY_TLS_SANS", ""), "Comma-separated extra IP/DNS SANs for self-signed cert")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var pwd string
	if *passwordStdin {
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, 4096))
		if err != nil {
			return err
		}
		pwd = strings.TrimSpace(string(raw))
	} else {
		pwd = strings.TrimSpace(os.Getenv("RDPRELAY_REGISTER_PASSWORD"))
	}
	if pwd == "" {
		gen, err := rdprelay.GeneratePassword()
		if err != nil {
			return err
		}
		pwd = gen
	}

	store, err := openConfigStore(*dbPath)
	if err != nil {
		return err
	}
	defer store.Close()

	var sans []string
	if strings.TrimSpace(*sanList) != "" {
		for _, p := range strings.Split(*sanList, ",") {
			if s := strings.TrimSpace(p); s != "" {
				sans = append(sans, s)
			}
		}
	}

	st, err := store.Init(pwd, *forceReset, sans)
	if err != nil {
		return err
	}
	mkPath := masterKeyFilePath(*dbPath)
	keys, _, err := store.Keys(pwd)
	if err != nil {
		return err
	}
	if err := writeMasterKeyFile(mkPath, keys.Master); err != nil {
		return err
	}
	fmt.Printf("initialized node_id=%s pwd_ver=%d tls_cert_sha256=%s\n", st.NodeID, st.PasswordVersion, st.TLSCertSHA256)
	return nil
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	dbPath := fs.String("db", envOr("RDPRELAY_DB", "/var/lib/maclaw-rdprelay/rdprelay.db"), "SQLite DB path")
	listen := fs.String("listen", envOr("RDPRELAY_LISTEN_ADDR", ":19200"), "Listen address")
	maxRooms := fs.Int("max-rooms", envInt("RDPRELAY_MAX_ROOMS", 32), "Max concurrent relay rooms")
	tlsMode := fs.String("tls-mode", envOr("RDPRELAY_TLS_MODE", "selfsigned"), "TLS mode: selfsigned | custom | none")
	tlsCert := fs.String("tls-cert", envOr("RDPRELAY_TLS_CERT", ""), "Custom TLS cert PEM path")
	tlsKey := fs.String("tls-key", envOr("RDPRELAY_TLS_KEY", ""), "Custom TLS key PEM path")
	if err := fs.Parse(args); err != nil {
		return err
	}

	store, err := openConfigStore(*dbPath)
	if err != nil {
		return err
	}
	defer store.Close()

	if !store.HasState() {
		return errors.New("node not initialized; run 'maclaw-rdprelay init' first")
	}
	st := store.State()
	mkPath := masterKeyFilePath(*dbPath)
	if mk, err := readMasterKeyFile(mkPath); err == nil {
		if keys, err := rdprelay.DeriveSubkeys(mk, st.KDFSalt); err == nil {
			store.SeedKeys(keys, st.PasswordVersion)
		}
	} else if envPwd := strings.TrimSpace(os.Getenv("RDPRELAY_REGISTER_PASSWORD")); envPwd != "" {
		if keys, _, err := store.Keys(envPwd); err == nil {
			_ = writeMasterKeyFile(mkPath, keys.Master)
		} else {
			return err
		}
	} else {
		return fmt.Errorf("missing master key file %s and RDPRELAY_REGISTER_PASSWORD", mkPath)
	}

	eng := rdprelay.NewEngine(rdprelay.Config{
		NodeID:   st.NodeID,
		Version:  serviceVersion,
		MaxRooms: *maxRooms,
		KeysProvider: func() ([]byte, int, error) {
			keys, ver, err := store.Keys("")
			if err != nil {
				return nil, ver, err
			}
			return keys.Ticket, ver, nil
		},
	})
	defer eng.CloseAll()

	mode := strings.ToLower(strings.TrimSpace(*tlsMode))
	mux := http.NewServeMux()
	eng.RegisterDataRoutes(mux, "/v1/relay")
	mux.HandleFunc("GET /healthz", eng.HealthHandler(func() (string, string) {
		cur := store.State()
		fp := cur.TLSCertSHA256
		if mode != "selfsigned" {
			fp = ""
		}
		return cur.KDFSalt, fp
	}))
	admin := newAdminAPI(store, eng, mkPath)
	admin.register(mux)

	srv := &http.Server{
		Addr:              *listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		switch mode {
		case "selfsigned":
			cert, err := tls.X509KeyPair([]byte(st.TLSCertPEM), []byte(st.TLSKeyPEM))
			if err != nil {
				errCh <- err
				return
			}
			srv.TLSConfig = &tls.Config{
				Certificates: []tls.Certificate{cert},
				MinVersion:   tls.VersionTLS12,
			}
			log.Printf("[rdprelay] listening wss://%s node=%s max_rooms=%d tls=selfsigned fp=%s", *listen, st.NodeID, *maxRooms, st.TLSCertSHA256)
			errCh <- srv.ListenAndServeTLS("", "")
		case "custom":
			if *tlsCert == "" || *tlsKey == "" {
				errCh <- errors.New("custom tls-mode requires --tls-cert and --tls-key")
				return
			}
			log.Printf("[rdprelay] listening wss://%s node=%s max_rooms=%d tls=custom", *listen, st.NodeID, *maxRooms)
			errCh <- srv.ListenAndServeTLS(*tlsCert, *tlsKey)
		case "none":
			log.Printf("[rdprelay] listening ws://%s node=%s max_rooms=%d tls=none", *listen, st.NodeID, *maxRooms)
			errCh <- srv.ListenAndServe()
		default:
			errCh <- fmt.Errorf("invalid tls-mode %q", mode)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case sig := <-sigCh:
		log.Printf("[rdprelay] shutting down on signal %s", sig)
		eng.CloseAll()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
	return nil
}

func masterKeyFilePath(dbPath string) string {
	return filepath.Join(filepath.Dir(dbPath), "master.key")
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}
