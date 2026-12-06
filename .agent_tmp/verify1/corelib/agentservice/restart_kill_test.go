package agentservice

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

const killHelperEnv = "AGENTSERVICE_KILL9_HELPER"

type killHelperExecutor struct {
	store    *SQLiteStore
	sentinel string
}

func (e killHelperExecutor) Execute(ctx context.Context, req ExecuteRequest) (*ExecuteResult, error) {
	_ = ctx
	command := "touch /tmp/maclaw-kill9-effect"
	key := desktopbot.SemanticStepKey(req.RunID, "bash", `{"action":"bash","command":"`+command+`"}`)
	if key == "" {
		key = "kill-helper-step"
	}
	_, _, err := e.store.RunDesktopStep(desktopbot.Step{RunID: req.RunID, Number: 1, Tool: "bash", Key: key}, command, func() (string, error) {
		countFile := filepath.Join(filepath.Dir(e.sentinel), "effect-count")
		count := 0
		if body, readErr := os.ReadFile(countFile); readErr == nil {
			_, _ = fmt.Sscanf(string(body), "%d", &count)
		}
		count++
		_ = os.WriteFile(countFile, []byte(fmt.Sprint(count)), 0o644)
		_ = os.WriteFile(e.sentinel, []byte(req.RunID), 0o644)
		for {
			time.Sleep(time.Hour)
		}
	})
	return nil, err
}

func runKill9Helper() int {
	root := os.Getenv("AGENTSERVICE_KILL9_ROOT")
	mode := os.Getenv("AGENTSERVICE_KILL9_MODE")
	if root == "" {
		return 2
	}
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(root, "state", "service.db"))
	if err != nil {
		return 3
	}
	executor := Executor(EchoExecutor{})
	if mode == "start" {
		executor = killHelperExecutor{store: store, sentinel: filepath.Join(root, "started")}
	}
	svc, err := NewService(Config{DataRoot: root, TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, executor)
	if err != nil {
		return 4
	}
	defer svc.Close()
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "T"})
	if err != nil {
		return 5
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "U"})
	if err != nil {
		return 6
	}
	principal := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, principal, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		return 7
	}
	inst, err := svc.CreateInstance(ctx, principal, CreateInstanceInput{Name: "bot"})
	if err != nil {
		return 8
	}
	if _, err := svc.UpdateInstance(ctx, principal, inst.ID, UpdateInstanceInput{Metadata: map[string]string{"hub_bot": "1"}}); err != nil {
		return 9
	}
	if mode == "start" {
		// SendMessage never returns in the start helper: the executor blocks inside
		// the journaled side effect and the parent kills the whole process.
		_, _, _, _ = svc.SendMessage(ctx, principal, inst.ID, SendMessageInput{ClientSessionKey: "kill9", ClientMessageID: "kill9-1", Content: "执行一个会中断的桌面写效果"})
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

func TestKill9DesktopStepRecoveryEndToEnd(t *testing.T) {
	root := t.TempDir()
	start := exec.Command(os.Args[0])
	start.Env = append(os.Environ(), killHelperEnv+"=1", "AGENTSERVICE_KILL9_ROOT="+root, "AGENTSERVICE_KILL9_MODE=start")
	if err := start.Start(); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(root, "started")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(sentinel); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(sentinel); err != nil {
		_ = start.Process.Kill()
		_, _ = start.Process.Wait()
		t.Fatalf("helper did not enter the journaled side effect: %v", err)
	}
	if err := start.Process.Kill(); err != nil {
		t.Fatalf("kill helper: %v", err)
	}
	_, _ = start.Process.Wait()

	recoverCmd := exec.Command(os.Args[0])
	recoverCmd.Env = append(os.Environ(), killHelperEnv+"=1", "AGENTSERVICE_KILL9_ROOT="+root, "AGENTSERVICE_KILL9_MODE=recover")
	if out, err := recoverCmd.CombinedOutput(); err != nil {
		t.Fatalf("recovery helper: %v\n%s", err, out)
	}

	var recovery struct {
		Recoveries int `json:"recoveries"`
		Resumed    int `json:"resumed"`
	}
	if body, err := os.ReadFile(filepath.Join(root, "recovery.json")); err != nil {
		t.Fatalf("recovery result missing: %v", err)
	} else if err := json.Unmarshal(body, &recovery); err != nil {
		t.Fatal(err)
	}
	if recovery.Resumed != 0 {
		t.Fatalf("unknown desktop side effect was resumed: %+v", recovery)
	}
	store, err := NewSQLiteStore(filepath.Join(root, "state", "service.db"))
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
	var prepared, unknown, committed, runs int
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM desktop_step_journal WHERE done=0`).Scan(&prepared); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM desktop_step_journal WHERE done=3`).Scan(&unknown); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM desktop_step_journal WHERE done=1`).Scan(&committed); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT COUNT(1) FROM as_runs`).Scan(&runs); err != nil {
		t.Fatal(err)
	}
	if prepared != 0 || unknown != 1 || committed != 0 || runs != 1 {
		t.Fatalf("journal prepared=%d unknown=%d committed=%d runs=%d", prepared, unknown, committed, runs)
	}
	runID, err := os.ReadFile(sentinel)
	if err != nil {
		t.Fatal(err)
	}
	var payload []byte
	if err := store.db.QueryRow(`SELECT v FROM as_runs WHERE k=?`, string(runID)).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var run Run
	if err := json.Unmarshal(payload, &run); err != nil {
		t.Fatal(err)
	}
	if run.Status != RunStatusFailed || run.Error != "interrupted by restart" {
		t.Fatalf("run status=%s error=%q, want restart-blocked failure", run.Status, run.Error)
	}
	if body, err := os.ReadFile(filepath.Join(root, "effect-count")); err != nil || string(body) != "1" {
		t.Fatalf("side effect count body=%q err=%v, want exactly one attempt", body, err)
	}
}
