//go:build linux

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	coredesktop "github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/desktopd"
)

func init() {
	desktopKill9DockerHelper = runDesktopKill9DockerdHelper
}

func runDesktopKill9DockerdHelper() (bool, int) {
	if os.Getenv(desktopKill9DockerHelperEnv) != "1" {
		return false, 0
	}
	root := os.Getenv("MACLAWSRV_DESKTOP_KILL9_ROOT")
	if strings.TrimSpace(root) == "" || os.Getenv("MACLAWSRV_DESKTOP_KILL9_MODE") != "desktopd" {
		return true, 2
	}
	svc := &desktopd.Service{}
	mux := http.NewServeMux()
	mux.HandleFunc("/test/bash", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var in struct {
			TenantID string `json:"tenant_id"`
			UserID   string `json:"user_id"`
			Command  string `json:"command"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		out, err := svc.Bash(r.Context(), in.TenantID, in.UserID, in.Command)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"output": out})
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return true, 3
	}
	if err := os.WriteFile(filepath.Join(root, "desktopd-addr"), []byte(listener.Addr().String()), 0o644); err != nil {
		_ = listener.Close()
		return true, 4
	}
	err = http.Serve(listener, mux)
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return true, 5
	}
	return true, 0
}

func dockerKill9Output(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func dockerKill9Available(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skipf("docker is unavailable: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if out, err := dockerKill9Output(ctx, "version", "--format", "{{.Server.Version}}"); err != nil {
		t.Skipf("docker daemon is unavailable: %v: %s", err, strings.TrimSpace(out))
	}
	if out, err := dockerKill9Output(ctx, "image", "inspect", coredesktop.DefaultImage, "--format", "{{.Id}}"); err != nil {
		t.Skipf("desktop image %s is unavailable: %v: %s", coredesktop.DefaultImage, err, strings.TrimSpace(out))
	}
}

func waitForDesktopKill9File(path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for %s", path)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func dockerKill9ContainerFile(ctx context.Context, container, path string) string {
	// No shell here: a missing file is just a read error, which the polling
	// caller treats as "not written yet".
	out, err := dockerKill9Output(ctx, "exec", container, "cat", path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// TestDesktopDockerKill9RecoveryEndToEnd is the remaining orchestration-level
// case: MaClawSrv talks to the real desktopd Service, desktopd runs the shell
// through the real supervisor inside the real Docker container, the service
// process is killed while that exec is still running, and recovery must not
// replay the already-started shell effect.
func TestDesktopDockerKill9RecoveryEndToEnd(t *testing.T) {
	dockerKill9Available(t)
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	desktopdCmd := exec.Command(os.Args[0])
	var desktopdLog bytes.Buffer
	desktopdCmd.Stdout = &desktopdLog
	desktopdCmd.Stderr = &desktopdLog
	desktopdCmd.Env = append(os.Environ(),
		desktopKill9DockerHelperEnv+"=1",
		"MACLAWSRV_DESKTOP_KILL9_MODE=desktopd",
		"MACLAWSRV_DESKTOP_KILL9_ROOT="+root,
	)
	if err := desktopdCmd.Start(); err != nil {
		t.Fatalf("start desktopd helper: %v", err)
	}
	defer func() {
		_ = desktopdCmd.Process.Kill()
		_, _ = desktopdCmd.Process.Wait()
	}()
	if err := waitForDesktopKill9File(filepath.Join(root, "desktopd-addr"), 30*time.Second); err != nil {
		t.Fatalf("%v\n%s", err, desktopdLog.String())
	}
	addrBody, err := os.ReadFile(filepath.Join(root, "desktopd-addr"))
	if err != nil {
		t.Fatal(err)
	}
	addr := strings.TrimSpace(string(addrBody))
	if addr == "" {
		t.Fatal("desktopd helper wrote an empty address")
	}

	token := fmt.Sprintf("kill9%d", time.Now().UnixNano())
	marker := "/tmp/maclaw-kill9-effect-" + token
	command := fmt.Sprintf("n=0; if [ -f %[1]s ]; then n=$(cat %[1]s); fi; n=$((n+1)); printf '%%s' \"$n\" > %[1]s; sleep 3600", marker)
	startCmd := exec.Command(os.Args[0])
	var startLog bytes.Buffer
	startCmd.Stdout = &startLog
	startCmd.Stderr = &startLog
	startCmd.Env = append(os.Environ(),
		desktopKill9HelperEnv+"=1",
		"MACLAWSRV_DESKTOP_KILL9_ROOT="+root,
		"MACLAWSRV_DESKTOP_KILL9_MODE=start",
		"MACLAWSRV_DESKTOP_KILL9_COMMAND="+command,
		"MACLAWSRV_DESKTOP_KILL9_DESKTOPD_ADDR="+addr,
		"MACLAWSRV_DESKTOP_KILL9_WAIT_CONTAINER=1",
	)
	if err := startCmd.Start(); err != nil {
		t.Fatalf("start service helper: %v", err)
	}
	if err := waitForDesktopKill9File(filepath.Join(root, "desktop-identity.json"), 30*time.Second); err != nil {
		_ = startCmd.Process.Kill()
		_, _ = startCmd.Process.Wait()
		t.Fatalf("%v\nservice:\n%s\ndesktopd:\n%s", err, startLog.String(), desktopdLog.String())
	}
	var identity struct {
		TenantID string `json:"tenant_id"`
		UserID   string `json:"user_id"`
	}
	identityBody, err := os.ReadFile(filepath.Join(root, "desktop-identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(identityBody, &identity); err != nil {
		t.Fatal(err)
	}
	key, err := coredesktop.UserKey(identity.TenantID, identity.UserID)
	if err != nil {
		t.Fatal(err)
	}
	container := "maclaw-desktop-" + key
	_, _ = dockerKill9Output(ctx, "rm", "-f", container)
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		_, _ = dockerKill9Output(cleanupCtx, "rm", "-f", container)
	}()
	if out, err := dockerKill9Output(ctx, "run", "-d", "--name", container, "--entrypoint", "sh", coredesktop.DefaultImage, "-c", "sleep infinity"); err != nil {
		_ = startCmd.Process.Kill()
		_, _ = startCmd.Process.Wait()
		t.Fatalf("docker run: %v: %s", err, strings.TrimSpace(out))
	}
	if err := os.WriteFile(filepath.Join(root, "container-ready"), []byte(container), 0o644); err != nil {
		t.Fatal(err)
	}

	count := ""
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		count = dockerKill9ContainerFile(ctx, container, marker)
		if count == "1" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if count != "1" {
		_ = startCmd.Process.Kill()
		_, _ = startCmd.Process.Wait()
		t.Fatalf("container effect count = %q, want 1\nservice:\n%s\ndesktopd:\n%s", count, startLog.String(), desktopdLog.String())
	}
	if err := startCmd.Process.Kill(); err != nil {
		t.Fatalf("kill service helper: %v", err)
	}
	_, _ = startCmd.Process.Wait()

	recoverCmd := exec.Command(os.Args[0])
	recoverCmd.Env = append(os.Environ(),
		desktopKill9HelperEnv+"=1",
		"MACLAWSRV_DESKTOP_KILL9_ROOT="+root,
		"MACLAWSRV_DESKTOP_KILL9_MODE=recover",
	)
	out, err := recoverCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("recover helper: %v\n%s", err, out)
	}

	var recovery struct {
		Resumed int `json:"resumed"`
	}
	if body, readErr := os.ReadFile(filepath.Join(root, "recovery.json")); readErr != nil {
		t.Fatal(readErr)
	} else if err := json.Unmarshal(body, &recovery); err != nil {
		t.Fatal(err)
	}
	if recovery.Resumed != 0 {
		t.Fatalf("unknown docker desktop effect resumed %d time(s)", recovery.Resumed)
	}

	if got := dockerKill9ContainerFile(ctx, container, marker); got != "1" {
		t.Fatalf("docker container effect count after recovery = %q, want 1", got)
	}

	db, err := sql.Open("sqlite", filepath.Join(root, "state", "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var commitments, runs int
	if err := db.QueryRow(`select count(*) from commitments`).Scan(&commitments); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`select count(*) from as_runs`).Scan(&runs); err != nil {
		t.Fatal(err)
	}
	if commitments != 1 {
		t.Fatalf("commitments = %d, want 1", commitments)
	}
	if runs != 1 {
		t.Fatalf("runs = %d, want one original run only, no replay run", runs)
	}
	var journalRows int
	if err := db.QueryRow(`select count(*) from desktop_step_journal`).Scan(&journalRows); err != nil {
		t.Fatal(err)
	}
	if journalRows != 1 {
		t.Fatalf("journal rows = %d, want exactly one", journalRows)
	}
	var effectKey, tool string
	var done int
	err = db.QueryRow(`select idempotency_key, tool, done from desktop_step_journal`).Scan(&effectKey, &tool, &done)
	if err != nil {
		t.Fatal(err)
	}
	if done != 3 {
		t.Fatalf("journal done = %d, want 3 (unknown)", done)
	}
	if tool != "bash" || !strings.HasPrefix(effectKey, "desktop-step:v1:") || !strings.Contains(effectKey, ":bash:") {
		t.Fatalf("journal key/tool = %q/%q, want semantic desktop bash key", effectKey, tool)
	}
	var runPayload []byte
	if err := db.QueryRow(`select v from as_runs limit 1`).Scan(&runPayload); err != nil {
		t.Fatal(err)
	}
	var run struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(runPayload, &run); err != nil {
		t.Fatal(err)
	}
	if run.Status != "failed" || run.Error != "interrupted by restart" {
		t.Fatalf("run = %s/%q, want failed/interrupted by restart", run.Status, run.Error)
	}
}
