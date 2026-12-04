package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

const desktopKill9HelperEnv = "MACLAWSRV_DESKTOP_KILL9_HELPER"
const desktopKill9DockerHelperEnv = "MACLAWSRV_DESKTOP_KILL9_DOCKERD"

// desktopKill9DockerHelper is installed by the Linux docker integration test.
// It runs the real desktopd Service in a separate helper process while this
// test binary exercises the MaClawSrv crash/recovery side.
var desktopKill9DockerHelper func() (bool, int)

type desktopKill9Executor struct{}

func (desktopKill9Executor) Execute(ctx context.Context, req agentservice.ExecuteRequest) (*agentservice.ExecuteResult, error) {
	command := strings.TrimSpace(os.Getenv("MACLAWSRV_DESKTOP_KILL9_COMMAND"))
	if command == "" {
		command = "touch /tmp/maclaw-desktop-kill9"
	}
	text, err := operateDesktop(ctx, agentruntime.Scope{
		TenantID: req.Principal.TenantID, UserID: req.Principal.UserID, InstanceID: req.Instance.ID, RunID: req.RunID,
	}, map[string]any{"action": "bash", "command": command})
	if err != nil {
		return nil, err
	}
	return &agentservice.ExecuteResult{Content: text, OutputType: "text/plain"}, nil
}

func desktopKill9HTTPBash(ctx context.Context, addr, tenantID, userID, command string) (string, error) {
	body, err := json.Marshal(map[string]string{"tenant_id": tenantID, "user_id": userID, "command": command})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+strings.TrimSpace(addr)+"/test/bash", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		Output string `json:"output"`
		Error  string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if strings.TrimSpace(out.Error) != "" {
			return "", errors.New(strings.TrimSpace(out.Error))
		}
		return "", fmt.Errorf("desktopd helper status %d", resp.StatusCode)
	}
	return out.Output, nil
}

func runDesktopKill9Helper() int {
	root := os.Getenv("MACLAWSRV_DESKTOP_KILL9_ROOT")
	mode := os.Getenv("MACLAWSRV_DESKTOP_KILL9_MODE")
	if root == "" {
		return 2
	}
	_ = os.Setenv(desktopHubURLEnv, "")
	_ = os.Setenv(desktopHubTokenEnv, "")
	ctx := context.Background()
	store, err := agentservice.NewSQLiteStore(filepath.Join(root, "state", "service.db"))
	if err != nil {
		return 3
	}
	executor := agentservice.Executor(agentservice.EchoExecutor{})
	if mode == "start" {
		executor = desktopKill9Executor{}
		bindDesktopSteps(store)
		if addr := strings.TrimSpace(os.Getenv("MACLAWSRV_DESKTOP_KILL9_DESKTOPD_ADDR")); addr != "" {
			desktopRemoteBash = func(ctx context.Context, tenantID, userID, command string) (string, error) {
				return desktopKill9HTTPBash(ctx, addr, tenantID, userID, command)
			}
		} else {
			desktopRemoteBash = func(_ context.Context, _, _, command string) (string, error) {
				if strings.Contains(command, "touch /tmp/maclaw-desktop-kill9") {
					countFile := filepath.Join(root, "effect-count")
					count := 0
					if body, readErr := os.ReadFile(countFile); readErr == nil {
						_, _ = fmt.Sscanf(string(body), "%d", &count)
					}
					count++
					_ = os.WriteFile(countFile, []byte(fmt.Sprint(count)), 0o644)
					_ = os.WriteFile(filepath.Join(root, "started"), []byte("started"), 0o644)
					for {
						time.Sleep(time.Hour)
					}
				}
				return "ok", nil
			}
		}
	}
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: root, TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, executor)
	if err != nil {
		return 4
	}
	defer svc.Close()
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "T"})
	if err != nil {
		return 5
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "U"})
	if err != nil {
		return 6
	}
	if body, marshalErr := json.Marshal(map[string]string{"tenant_id": tenant.ID, "user_id": user.ID}); marshalErr == nil {
		_ = os.WriteFile(filepath.Join(root, "desktop-identity.json"), body, 0o644)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, principal, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		return 7
	}
	inst, err := svc.CreateInstance(ctx, principal, agentservice.CreateInstanceInput{Name: "bot"})
	if err != nil {
		return 8
	}
	if _, err := svc.UpdateInstance(ctx, principal, inst.ID, agentservice.UpdateInstanceInput{Metadata: map[string]string{"hub_bot": "1"}}); err != nil {
		return 9
	}
	if mode == "start" {
		if os.Getenv("MACLAWSRV_DESKTOP_KILL9_WAIT_CONTAINER") == "1" {
			deadline := time.Now().Add(30 * time.Second)
			for {
				if _, err := os.Stat(filepath.Join(root, "container-ready")); err == nil {
					break
				}
				if time.Now().After(deadline) {
					return 12
				}
				time.Sleep(25 * time.Millisecond)
			}
		}
		_, _, _, _ = svc.SendMessage(ctx, principal, inst.ID, agentservice.SendMessageInput{ClientSessionKey: "desktop-kill9", ClientMessageID: "desktop-kill9-1", Content: "执行桌面写效果"})
		return 0
	}
	if mode == "recover" {
		recoveries := svc.RecoverCommitmentsAtStartup(ctx)
		resumed := svc.ResumeInterruptedRuns(ctx)
		body, _ := json.Marshal(map[string]int{"recoveries": recoveries, "resumed": resumed})
		if err := os.WriteFile(filepath.Join(root, "recovery.json"), body, 0o644); err != nil {
			return 10
		}
		return 0
	}
	return 11
}

func TestMain(m *testing.M) {
	if desktopKill9DockerHelper != nil {
		if handled, code := desktopKill9DockerHelper(); handled {
			os.Exit(code)
		}
	}
	if os.Getenv(desktopKill9HelperEnv) == "1" {
		os.Exit(runDesktopKill9Helper())
	}
	if os.Getenv(helpGitBlockHelperEnv) == "1" {
		os.Exit(runHelpGitBlockHelper())
	}
	if os.Getenv(helpGitFakeHelperEnv) == "1" {
		os.Exit(runHelpGitFake())
	}
	os.Exit(m.Run())
}

func TestDesktopRuntimeKill9RecoveryEndToEnd(t *testing.T) {
	root := t.TempDir()
	start := exec.Command(os.Args[0])
	start.Env = append(os.Environ(), desktopKill9HelperEnv+"=1", "MACLAWSRV_DESKTOP_KILL9_ROOT="+root, "MACLAWSRV_DESKTOP_KILL9_MODE=start")
	if err := start.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(root, "started")); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(root, "started")); err != nil {
		_ = start.Process.Kill()
		_, _ = start.Process.Wait()
		t.Fatalf("helper did not enter the desktop side effect: %v", err)
	}
	if err := start.Process.Kill(); err != nil {
		t.Fatalf("kill helper: %v", err)
	}
	_, _ = start.Process.Wait()

	recoverCmd := exec.Command(os.Args[0])
	recoverCmd.Env = append(os.Environ(), desktopKill9HelperEnv+"=1", "MACLAWSRV_DESKTOP_KILL9_ROOT="+root, "MACLAWSRV_DESKTOP_KILL9_MODE=recover")
	if out, err := recoverCmd.CombinedOutput(); err != nil {
		t.Fatalf("recovery helper: %v\n%s", err, out)
	}
	var recovery struct {
		Resumed int `json:"resumed"`
	}
	if body, err := os.ReadFile(filepath.Join(root, "recovery.json")); err != nil {
		t.Fatal(err)
	} else if err := json.Unmarshal(body, &recovery); err != nil {
		t.Fatal(err)
	}
	if recovery.Resumed != 0 {
		t.Fatalf("unknown desktop effect resumed: %+v", recovery)
	}

	store, err := agentservice.NewSQLiteStore(filepath.Join(root, "state", "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	commitments, err := store.ListCommitments(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(commitments) != 1 {
		t.Fatalf("commitments=%d, want exactly one", len(commitments))
	}
	raw, err := sql.Open("sqlite", filepath.Join(root, "state", "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var unknown, committed, runs int
	if err := raw.QueryRow(`SELECT COUNT(1) FROM desktop_step_journal WHERE done=3`).Scan(&unknown); err != nil {
		t.Fatal(err)
	}
	if err := raw.QueryRow(`SELECT COUNT(1) FROM desktop_step_journal WHERE done=1`).Scan(&committed); err != nil {
		t.Fatal(err)
	}
	if err := raw.QueryRow(`SELECT COUNT(1) FROM as_runs`).Scan(&runs); err != nil {
		t.Fatal(err)
	}
	if unknown != 1 || committed != 0 || runs != 1 {
		t.Fatalf("unknown=%d committed=%d runs=%d", unknown, committed, runs)
	}
	if body, err := os.ReadFile(filepath.Join(root, "effect-count")); err != nil || string(body) != "1" {
		t.Fatalf("effect count body=%q err=%v, want exactly one attempt", body, err)
	}
}
