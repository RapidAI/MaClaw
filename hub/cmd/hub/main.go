package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/app"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/backup"
	"github.com/RapidAI/CodeClaw/hub/internal/buildinfo"
	"github.com/RapidAI/CodeClaw/hub/internal/config"
	"github.com/RapidAI/CodeClaw/hub/internal/httpapi"
	"github.com/RapidAI/CodeClaw/hub/internal/store/sqlite"
)

var (
	serviceVersion = "dev"
	serviceCommit  = ""
	serviceBuiltAt = ""
)

func main() {
	buildinfo.Set(serviceVersion, serviceCommit, serviceBuiltAt)
	info := buildinfo.Current()
	log.Printf("[hub] version=%s commit=%s built_at=%s protocol=%d", info.Version, info.Commit, info.BuiltAt, info.ProtocolVersion)
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return runServer(args)
	}
	if len(args) >= 2 && args[0] == "admin" && args[1] == "reset" {
		return runAdminReset(args[2:])
	}
	if len(args) >= 1 && args[0] == "backup" {
		return runBackup(args[1:])
	}
	if len(args) >= 1 && args[0] == "restore" {
		return runRestore(args[1:])
	}
	if len(args) >= 1 && args[0] == "tenant" {
		return runTenant(args[1:])
	}
	if args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		printUsage()
		return nil
	}
	return runServer(args)
}

func runServer(args []string) error {
	fs := flag.NewFlagSet("hub", flag.ContinueOnError)
	fs.SetOutput(os.Stdout)
	configPath := fs.String("config", "", "Path to MaClaw Hub config file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	resolvedConfigPath := resolveConfigPath(*configPath)
	if *configPath == "" && resolvedConfigPath != "" {
		log.Printf("[hub] auto-detected config file: %s", resolvedConfigPath)
	}

	cfg, err := config.Load(resolvedConfigPath)
	if err != nil {
		return err
	}
	if err := app.ConfigureLogging(cfg.Logging.Dir); err != nil {
		return fmt.Errorf("configure logging: %w", err)
	}

	a, err := app.Bootstrap(cfg, resolvedConfigPath)
	if err != nil {
		return err
	}
	a.StartBackgroundTasks()
	addr := cfg.Server.ListenHost + ":" + strconv.Itoa(cfg.Server.ListenPort)

	// Signal handling for graceful shutdown.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	srv := &http.Server{
		Addr:              addr,
		Handler:           a.HTTPHandler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
		// WriteTimeout and ReadTimeout stay unset: upgraded WebSockets and
		// legitimate long-running relay calls outlive ordinary HTTP requests.
	}

	if cfg.TLS.Enabled {
		if cfg.TLS.AutoGenerate {
			if err := app.EnsureSelfSignedCert(cfg.TLS.CertFile, cfg.TLS.KeyFile); err != nil {
				return fmt.Errorf("auto-generate TLS cert: %w", err)
			}
		} else {
			if _, err := os.Stat(cfg.TLS.CertFile); err != nil {
				return fmt.Errorf("TLS cert file not found: %s (set auto_generate=true or provide valid cert)", cfg.TLS.CertFile)
			}
			if _, err := os.Stat(cfg.TLS.KeyFile); err != nil {
				return fmt.Errorf("TLS key file not found: %s (set auto_generate=true or provide valid key)", cfg.TLS.KeyFile)
			}
		}
		srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		log.Printf("MaClaw Hub listening on %s (TLS)", addr)
		log.Printf("  Clients should use: https://<host>:%d", cfg.Server.ListenPort)
		log.Printf("  To disable TLS (e.g. behind nginx), set tls.enabled=false in config")
		go func() {
			if err := srv.ListenAndServeTLS(cfg.TLS.CertFile, cfg.TLS.KeyFile); err != nil && err != http.ErrServerClosed {
				log.Fatalf("Hub TLS server error: %v", err)
			}
		}()
	} else {
		log.Printf("MaClaw Hub listening on %s", addr)
		go func() {
			if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Fatalf("Hub server error: %v", err)
			}
		}()
	}

	// Localhost-only pprof endpoint for production CPU/memory diagnosis.
	// Binds 127.0.0.1 so only someone with host access can read profiles.
	pprofMux := http.NewServeMux()
	pprofMux.HandleFunc("/debug/pprof/", pprof.Index)
	pprofMux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	pprofMux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	pprofMux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	pprofMux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	go func() {
		if err := http.ListenAndServe("127.0.0.1:6060", pprofMux); err != nil {
			log.Printf("[hub] pprof listener stopped: %v", err)
		}
	}()

	// Wait for shutdown signal.
	<-sigCh
	log.Printf("[hub] shutdown signal received, initiating graceful shutdown")

	// Second signal = force exit (user pressed Ctrl+C twice, or systemd sent
	// SIGKILL after timeout). Start a goroutine to listen for the second signal
	// so the process doesn't hang during slow shutdown.
	go func() {
		<-sigCh
		log.Printf("[hub] second signal received, forcing immediate exit")
		os.Exit(1)
	}()

	// Step 1: In cluster mode, run the 4-step Graceful Drain sequence
	// (mark draining -> release Quorum Leases -> flush unacked CDC tail ->
	// close(1001) all WebSocket clients so desktops switch in <500ms).
	// In single-node mode, send close(1001) directly.
	var closeWS func()
	if a.DeviceService != nil {
		closeWS = a.DeviceService.GracefulCloseAll
	}
	if a.ClusterBridge != nil && a.ClusterBridge.Engine() != nil {
		drainCtx, drainCancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := a.ClusterBridge.Engine().Drain(drainCtx, closeWS); err != nil {
			log.Printf("[hub] cluster drain warning: %v", err)
		}
		drainCancel()
		if closeWS != nil {
			time.Sleep(500 * time.Millisecond)
		}
	} else if closeWS != nil {
		closeWS()
		// Brief pause to allow close frames to be written to the network.
		time.Sleep(500 * time.Millisecond)
	}

	// Step 2: Graceful HTTP server shutdown (drain in-flight requests).
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("[hub] graceful shutdown error: %v", err)
	}
	if err := a.Close(); err != nil {
		log.Printf("[hub] shutdown flush failed: %v", err)
	}
	if err := httpapi.CloseBotFileStore(); err != nil {
		log.Printf("[hub] bot files close failed: %v", err)
	}
	log.Printf("[hub] shutdown complete")
	return nil
}

func runTenant(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		printTenantUsage()
		return nil
	}
	switch args[0] {
	case "migrate-users":
		return runTenantMigrateUsers(args[1:])
	default:
		return fmt.Errorf("Unknown tenant command %q. Run hub tenant help.", args[0])
	}
}

func runTenantMigrateUsers(args []string) error {
	if hasHelpArg(args) {
		printTenantMigrateUsersUsage()
		return nil
	}
	fs := flag.NewFlagSet("tenant migrate-users", flag.ContinueOnError)
	fs.SetOutput(os.Stdout)
	configPath := fs.String("config", "", "Path to MaClaw Hub config file")
	mappingPath := fs.String("mapping", "", "CSV mapping file with columns: email,tenant_id")
	fromTenant := fs.String("from-tenant", "tenant_default", "Source tenant for existing users")
	dryRun := fs.Bool("dry-run", true, "Validate and report changes without committing")
	apply := fs.Bool("apply", false, "Commit the migration. Requires a stopped Hub and a fresh backup.")
	jsonOut := fs.Bool("json", false, "Print machine-readable JSON")
	copyTenantConfig := fs.Bool("copy-tenant-config", false, "Copy tenant-scoped system settings and tenant authorizations from source tenant to targets")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*mappingPath) == "" {
		return fmt.Errorf("Missing --mapping. Run hub tenant migrate-users --config <config.yaml> --mapping <users.csv> --dry-run.")
	}
	cfg, err := config.Load(resolveConfigPath(*configPath))
	if err != nil {
		return err
	}
	provider, err := sqlite.NewProvider(sqlite.Config{
		DSN:               cfg.Database.DSN,
		WAL:               cfg.Database.WAL,
		BusyTimeoutMS:     cfg.Database.BusyTimeoutMS,
		MaxReadOpenConns:  cfg.Database.MaxReadOpenConns,
		MaxReadIdleConns:  cfg.Database.MaxReadIdleConns,
		MaxWriteOpenConns: cfg.Database.MaxWriteOpenConns,
		MaxWriteIdleConns: cfg.Database.MaxWriteIdleConns,
		BatchFlushMS:      cfg.Database.BatchFlushMS,
		BatchMaxSize:      cfg.Database.BatchMaxSize,
		BatchQueueSize:    cfg.Database.BatchQueueSize,
	})
	if err != nil {
		return err
	}
	defer func() { _ = provider.Close() }()
	if err := sqlite.RunMigrations(provider.Write); err != nil {
		return err
	}
	result, err := sqlite.MigrateTenantUsers(context.Background(), provider.Write, sqlite.TenantUserMigrationOptions{
		MappingPath:      strings.TrimSpace(*mappingPath),
		FromTenant:       strings.TrimSpace(*fromTenant),
		DryRun:           *dryRun || !*apply,
		CopyTenantConfig: *copyTenantConfig,
	})
	if result != nil && *jsonOut {
		_ = printJSON(result)
	}
	if err != nil {
		return err
	}
	if *jsonOut {
		return nil
	}
	verb := "would move"
	if !result.DryRun {
		verb = "moved"
	}
	fmt.Fprintf(os.Stdout, "%s %d/%d matched users from %s\n", verb, result.UsersMatched, result.UsersTotal, result.FromTenant)
	fmt.Fprintf(os.Stdout, "users changed: %d\n", result.UsersMoved)
	for tenantID, count := range result.ByTenant {
		fmt.Fprintf(os.Stdout, "target %s: %d mapped users\n", tenantID, count)
	}
	if len(result.Warnings) > 0 {
		fmt.Fprintf(os.Stdout, "warnings: %d\n", len(result.Warnings))
		for _, warning := range result.Warnings {
			fmt.Fprintf(os.Stdout, "- %s\n", warning)
		}
	}
	if result.DryRun {
		fmt.Fprintln(os.Stdout, "dry-run only; rerun with --apply --dry-run=false after backup and maintenance window")
	}
	return nil
}
func runBackup(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		printBackupUsage()
		return nil
	}
	switch args[0] {
	case "create":
		return runBackupCreate(args[1:])
	case "inspect", "list":
		return runBackupInspect(args[1:])
	default:
		return fmt.Errorf("Unknown backup command %q. Run hub backup help.", args[0])
	}
}

func runBackupCreate(args []string) error {
	if hasHelpArg(args) {
		printBackupCreateUsage()
		return nil
	}
	fs := flag.NewFlagSet("backup create", flag.ContinueOnError)
	fs.SetOutput(os.Stdout)
	configPath := fs.String("config", "", "Path to MaClaw Hub config file")
	outPath := fs.String("out", "", "Backup tar.gz output path")
	includeLogs := fs.Bool("include-logs", false, "Include runtime .log files")
	jsonOut := fs.Bool("json", false, "Print machine-readable JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	resolvedConfigPath := resolveConfigPath(*configPath)
	cfg, err := config.Load(resolvedConfigPath)
	if err != nil {
		return err
	}
	result, err := backup.Create(context.Background(), cfg, backup.CreateOptions{
		ConfigPath:  resolvedConfigPath,
		OutputPath:  *outPath,
		IncludeLogs: *includeLogs,
	})
	if err != nil {
		return err
	}
	if *jsonOut {
		return printJSON(result)
	}
	fmt.Fprintf(os.Stdout, "backup created: %s\n", result.ArchivePath)
	fmt.Fprintf(os.Stdout, "generation: %s\n", result.Manifest.GenerationID)
	fmt.Fprintf(os.Stdout, "consistency: %s\n", result.Manifest.Consistency)
	fmt.Fprintf(os.Stdout, "write pause: %d ms, total: %d ms\n", result.Manifest.WritePauseMS, result.Manifest.DurationMS)
	fmt.Fprintf(os.Stdout, "entries: %d\n", len(result.Manifest.Entries))
	if summary := result.Manifest.CloudWorkspace; summary != nil {
		fmt.Fprintf(os.Stdout, "cloud workspaces: %d, encrypted files verified: %d, retained bytes: %d\n", summary.Workspaces, summary.VerifiedObjects+summary.Sidecars, summary.Usage.RetainedBytes)
	}
	fmt.Fprintln(os.Stdout, "restore: hub restore --file <archive.tar.gz> --target-root <hub-dir> --force")
	return nil
}

func runBackupInspect(args []string) error {
	if hasHelpArg(args) {
		printBackupInspectUsage()
		return nil
	}
	fs := flag.NewFlagSet("backup inspect", flag.ContinueOnError)
	fs.SetOutput(os.Stdout)
	filePath := fs.String("file", "", "Backup tar.gz path")
	jsonOut := fs.Bool("json", false, "Print machine-readable JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*filePath) == "" {
		return fmt.Errorf("Missing --file. Run hub backup inspect --file <backup.tar.gz>.")
	}
	manifest, err := backup.Inspect(*filePath)
	if err != nil {
		return err
	}
	if *jsonOut {
		return printJSON(manifest)
	}
	fmt.Fprintf(os.Stdout, "app: %s\ngeneration: %s\ncreated_at: %s\nconsistency: %s\nentries: %d\n", manifest.App, manifest.GenerationID, manifest.CreatedAt, manifest.Consistency, len(manifest.Entries))
	for _, entry := range manifest.Entries {
		fmt.Fprintf(os.Stdout, "%s\t%s\t%d\t%s\n", entry.Kind, entry.Path, entry.Size, entry.SHA256)
	}
	return nil
}

func runRestore(args []string) error {
	if hasHelpArg(args) {
		printRestoreUsage()
		return nil
	}
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(os.Stdout)
	filePath := fs.String("file", "", "Backup tar.gz path")
	targetRoot := fs.String("target-root", ".", "Hub root directory to restore into")
	force := fs.Bool("force", false, "Overwrite existing restored files")
	dryRun := fs.Bool("dry-run", false, "Validate and show what would be restored")
	jsonOut := fs.Bool("json", false, "Print machine-readable JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	result, err := backup.Restore(backup.RestoreOptions{
		ArchivePath: *filePath,
		TargetRoot:  *targetRoot,
		Force:       *force,
		DryRun:      *dryRun,
	})
	if *jsonOut && result != nil {
		_ = printJSON(result)
	}
	if err != nil {
		return err
	}
	if *jsonOut {
		return nil
	}
	verb := "restored"
	if *dryRun {
		verb = "would restore"
	}
	fmt.Fprintf(os.Stdout, "%s %d entries into %s\n", verb, len(result.Restored), result.TargetRoot)
	fmt.Fprintf(os.Stdout, "duration: %d ms\n", result.DurationMS)
	if result.GenerationID != "" {
		fmt.Fprintf(os.Stdout, "generation: %s\n", result.GenerationID)
	}
	if summary := result.Verification; summary != nil {
		fmt.Fprintf(os.Stdout, "cloud workspace verification: %d roots, %d files, %d retained bytes\n", summary.Workspaces, summary.VerifiedObjects+summary.Sidecars, summary.Usage.RetainedBytes)
	}
	if len(result.Skipped) > 0 {
		fmt.Fprintf(os.Stdout, "skipped existing entries: %d\n", len(result.Skipped))
	}
	return nil
}

func runAdminReset(args []string) error {
	fs := flag.NewFlagSet("admin reset", flag.ContinueOnError)
	configPath := fs.String("config", "", "Path to MaClaw Hub config file")
	username := fs.String("username", "", "New admin username")
	password := fs.String("password", "", "New admin password")
	fs.SetOutput(os.Stdout)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*username) == "" || strings.TrimSpace(*password) == "" {
		return fmt.Errorf("Missing -username or -password. Run hub admin reset -username <name> -password <password>.")
	}

	cfg, err := config.Load(resolveConfigPath(*configPath))
	if err != nil {
		return err
	}

	provider, err := sqlite.NewProvider(sqlite.Config{
		DSN:               cfg.Database.DSN,
		WAL:               cfg.Database.WAL,
		BusyTimeoutMS:     cfg.Database.BusyTimeoutMS,
		MaxReadOpenConns:  cfg.Database.MaxReadOpenConns,
		MaxReadIdleConns:  cfg.Database.MaxReadIdleConns,
		MaxWriteOpenConns: cfg.Database.MaxWriteOpenConns,
		MaxWriteIdleConns: cfg.Database.MaxWriteIdleConns,
		BatchFlushMS:      cfg.Database.BatchFlushMS,
		BatchMaxSize:      cfg.Database.BatchMaxSize,
		BatchQueueSize:    cfg.Database.BatchQueueSize,
	})
	if err != nil {
		return err
	}
	defer func() {
		_ = provider.Close()
	}()

	if err := sqlite.RunMigrations(provider.Write); err != nil {
		return err
	}

	st := sqlite.NewStore(provider)
	adminService := auth.NewAdminService(st.Admins, st.System, st.AdminAudit)
	if err := adminService.ResetAdminCredentials(context.Background(), *username, *password); err != nil {
		return err
	}

	log.Printf("MaClaw Hub admin credentials reset for username %q", strings.TrimSpace(*username))
	return nil
}

func resolveConfigPath(configPath string) string {
	if strings.TrimSpace(configPath) != "" {
		return configPath
	}
	if exe, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exe), "config.yaml")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func hasHelpArg(args []string) bool {
	for _, arg := range args {
		if arg == "help" || arg == "--help" || arg == "-h" {
			return true
		}
	}
	return false
}

func printUsage() {
	fmt.Fprintln(os.Stdout, "MaClaw Hub")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Usage:")
	fmt.Fprintln(os.Stdout, "  hub --config <config.yaml>")
	fmt.Fprintln(os.Stdout, "  hub backup <command> [options]")
	fmt.Fprintln(os.Stdout, "  hub restore --file <backup.tar.gz> --target-root <hub-dir> [options]")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Commands:")
	fmt.Fprintln(os.Stdout, "  admin reset       Reset local admin credentials")
	fmt.Fprintln(os.Stdout, "  backup create     Create a disaster-recovery tar.gz archive")
	fmt.Fprintln(os.Stdout, "  backup inspect    Read manifest.json from an archive")
	fmt.Fprintln(os.Stdout, "  restore           Restore an archive into a Hub root directory")
	fmt.Fprintln(os.Stdout, "  tenant migrate-users  Move existing users using email CSV")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "More help:")
	fmt.Fprintln(os.Stdout, "  hub backup help")
	fmt.Fprintln(os.Stdout, "  hub backup create --help")
	fmt.Fprintln(os.Stdout, "  hub backup inspect --help")
	fmt.Fprintln(os.Stdout, "  hub restore --help")
}

func printBackupUsage() {
	fmt.Fprintln(os.Stdout, "MaClaw Hub backup tools")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Purpose:")
	fmt.Fprintln(os.Stdout, "  Create, inspect, and restore Hub disaster-recovery archives.")
	fmt.Fprintln(os.Stdout, "  Archives are gzip-compressed tar files, easy to scp/rsync/download/upload.")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Commands:")
	fmt.Fprintln(os.Stdout, "  hub backup create --config <config.yaml> [--out <backup.tar.gz>] [--include-logs] [--json]")
	fmt.Fprintln(os.Stdout, "  hub backup inspect --file <backup.tar.gz> [--json]")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "AI/CI examples:")
	fmt.Fprintln(os.Stdout, "  hub backup create --config ./configs/config.yaml --json")
	fmt.Fprintln(os.Stdout, "  hub backup inspect --file ./maclaw-hub-backup-2026-04-28-153012.tar.gz --json")
	fmt.Fprintln(os.Stdout, "  hub restore --file ./maclaw-hub-backup-2026-04-28-153012.tar.gz --target-root . --dry-run --json")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Default archive name:")
	fmt.Fprintln(os.Stdout, "  maclaw-hub-backup-YYYY-MM-DD-HHMMSS.tar.gz")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Included data:")
	fmt.Fprintln(os.Stdout, "  config file, consistent SQLite snapshot, data directory assets, skills,")
	fmt.Fprintln(os.Stdout, "  user/device/session/chat/IM/LLM state, and configured TLS cert/key files.")
	fmt.Fprintln(os.Stdout, "  Cloud Workspace SQLite roots, encrypted blobs, and file keyring are captured")
	fmt.Fprintln(os.Stdout, "  under one write barrier; every archive entry carries a SHA-256 digest.")
	fmt.Fprintln(os.Stdout, "  Runtime .log files are skipped unless --include-logs is set.")
}

func printBackupCreateUsage() {
	fmt.Fprintln(os.Stdout, "Usage:")
	fmt.Fprintln(os.Stdout, "  hub backup create --config <config.yaml> [--out <backup.tar.gz>] [--include-logs] [--json]")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Creates a gzip-compressed tar archive for disaster recovery.")
	fmt.Fprintln(os.Stdout, "When --out is omitted, the file is created in the current directory using:")
	fmt.Fprintln(os.Stdout, "  maclaw-hub-backup-YYYY-MM-DD-HHMMSS.tar.gz")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Options:")
	fmt.Fprintln(os.Stdout, "  --config <path>       Hub config file. If omitted, hub may auto-detect config.yaml next to the binary.")
	fmt.Fprintln(os.Stdout, "  --out <path>          Output .tar.gz path. Parent directories are created automatically.")
	fmt.Fprintln(os.Stdout, "  --include-logs        Include runtime .log files for incident forensics.")
	fmt.Fprintln(os.Stdout, "  --json                Print machine-readable JSON for AI/CI automation.")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "JSON output fields:")
	fmt.Fprintln(os.Stdout, "  archive_path          Absolute path of the created archive.")
	fmt.Fprintln(os.Stdout, "  manifest.entries      Files included, with path/kind/size.")
	fmt.Fprintln(os.Stdout, "  manifest.instructions Restore hints embedded for AI agents.")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "CI example:")
	fmt.Fprintln(os.Stdout, "  hub backup create --config ./configs/config.yaml --out ./data/backups/maclaw-hub-backup-$(Get-Date -Format yyyyMMdd-HHmmss).tar.gz --json")
}

func printBackupInspectUsage() {
	fmt.Fprintln(os.Stdout, "Usage:")
	fmt.Fprintln(os.Stdout, "  hub backup inspect --file <backup.tar.gz> [--json]")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Reads generation metadata and SHA-256 inventory without restoring files.")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Options:")
	fmt.Fprintln(os.Stdout, "  --file <path>         Backup archive to inspect.")
	fmt.Fprintln(os.Stdout, "  --json                Print full manifest JSON for AI/CI automation.")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Example:")
	fmt.Fprintln(os.Stdout, "  hub backup inspect --file ./maclaw-hub-backup-2026-04-28-153012.tar.gz --json")
}

func printRestoreUsage() {
	fmt.Fprintln(os.Stdout, "Usage:")
	fmt.Fprintln(os.Stdout, "  hub restore --file <backup.tar.gz> --target-root <hub-dir> [--dry-run] [--force] [--json]")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Validates every SHA-256, SQLite quick_check, Cloud Workspace manifest/snapshot roots,")
	fmt.Fprintln(os.Stdout, "objects, sidecars, master-key identity, and retained usage before target mutation.")
	fmt.Fprintln(os.Stdout, "Stop Hub before a real restore; the data directory is activated as one generation.")
	fmt.Fprintln(os.Stdout, "By default, restore refuses to overwrite existing files. Use --dry-run first,")
	fmt.Fprintln(os.Stdout, "then rerun with --force when the target path is correct.")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Options:")
	fmt.Fprintln(os.Stdout, "  --file <path>         Backup archive to restore.")
	fmt.Fprintln(os.Stdout, "  --target-root <dir>   Hub root directory where configs/ and data/ should be restored.")
	fmt.Fprintln(os.Stdout, "  --dry-run             Validate and report what would be restored; writes nothing.")
	fmt.Fprintln(os.Stdout, "  --force               Overwrite existing files. Use only after stopping Hub.")
	fmt.Fprintln(os.Stdout, "  --json                Print machine-readable restore result.")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Safe restore flow:")
	fmt.Fprintln(os.Stdout, "  hub backup inspect --file ./maclaw-hub-backup-2026-04-28-153012.tar.gz --json")
	fmt.Fprintln(os.Stdout, "  hub restore --file ./maclaw-hub-backup-2026-04-28-153012.tar.gz --target-root . --dry-run --json")
	fmt.Fprintln(os.Stdout, "  hub restore --file ./maclaw-hub-backup-2026-04-28-153012.tar.gz --target-root . --force --json")
}

func printTenantUsage() {
	fmt.Fprintln(os.Stdout, "MaClaw Hub tenant tools")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Commands:")
	fmt.Fprintln(os.Stdout, "  hub tenant migrate-users --config <config.yaml> --mapping <users.csv> [--dry-run] [--json]")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "CSV format:")
	fmt.Fprintln(os.Stdout, "  email,tenant_id")
	fmt.Fprintln(os.Stdout, "  alice@example.com,tenant_acme")
}

func printTenantMigrateUsersUsage() {
	fmt.Fprintln(os.Stdout, "Usage:")
	fmt.Fprintln(os.Stdout, "  hub tenant migrate-users --config <config.yaml> --mapping <users.csv> [--from-tenant tenant_default] [--copy-tenant-config] [--dry-run] [--json]")
	fmt.Fprintln(os.Stdout, "  hub tenant migrate-users --config <config.yaml> --mapping <users.csv> --copy-tenant-config --apply --dry-run=false")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Moves existing user-owned rows from one tenant to target tenants by email.")
	fmt.Fprintln(os.Stdout, "Run --dry-run first, create a backup, stop Hub, then rerun with --apply --dry-run=false.")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "CSV columns:")
	fmt.Fprintln(os.Stdout, "  email,tenant_id")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Affected data includes users, enrollments, tokens, machines, sessions,")
	fmt.Fprintln(os.Stdout, "content/failure logs, used invitation codes, workflow state/definitions,")
	fmt.Fprintln(os.Stdout, "MCP user secrets, capability inventory, and security group membership.")
	fmt.Fprintln(os.Stdout, "--copy-tenant-config also copies tenant-scoped system settings and digital employee authorization.")
	fmt.Fprintln(os.Stdout, "Security group paths and policies referenced by moved users are cloned automatically.")
}
