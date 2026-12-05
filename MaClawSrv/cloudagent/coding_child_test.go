package cloudagent

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
)

func TestCloudChildRolePolicyRefusesWorker(t *testing.T) {
	if _, err := cloudChildRolePolicy(codingagent.RoleWorker); err == nil {
		t.Fatal("worker must be refused on the cloud: the workspace has no isolated write root")
	}
}

func TestCloudChildRolePolicyKeepsExplorerShellFree(t *testing.T) {
	explorer, err := cloudChildRolePolicy(codingagent.RoleExplorer)
	if err != nil {
		t.Fatal(err)
	}
	if explorer.Allows("bash") {
		t.Fatal("explorer must not run shell commands")
	}
	if !explorer.Allows("read_file") {
		t.Fatal("explorer must be able to read files")
	}
	reviewer, err := cloudChildRolePolicy(codingagent.RoleReviewer)
	if err != nil {
		t.Fatal(err)
	}
	if !reviewer.Allows("bash") {
		t.Fatal("reviewer must be able to run read-only validation commands")
	}
	if reviewer.Allows("write_file") {
		t.Fatal("a reviewer must never be allowed to write")
	}
}

func TestCloudChildExecutionGateDeniesWrites(t *testing.T) {
	reviewer, err := cloudChildRolePolicy(codingagent.RoleReviewer)
	if err != nil {
		t.Fatal(err)
	}
	h := &agentHost{policy: reviewer}
	if reason, denied := h.denyChildTool("write_file", `{"path":"a.txt","content":"x"}`); !denied {
		t.Fatalf("write_file must be denied for a read-only child, got %q", reason)
	}
	if reason, denied := h.denyChildTool("bash", `{"argv":["rm","-rf","/"]}`); !denied {
		t.Fatalf("a mutating shell command must be denied, got %q", reason)
	}
	if _, denied := h.denyChildTool("read_file", `{"path":"a.txt"}`); denied {
		t.Fatal("read_file must stay available to a reviewer")
	}
}

func TestCloudChildToolSurfaceHidesWrites(t *testing.T) {
	explorer, err := cloudChildRolePolicy(codingagent.RoleExplorer)
	if err != nil {
		t.Fatal(err)
	}
	host := &agentHost{coding: true, policy: explorer}
	names := map[string]bool{}
	for _, tool := range host.BuildTools("") {
		fn, _ := tool["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		names[name] = true
	}
	if !names["read_file"] {
		t.Fatal("a child must keep read_file")
	}
	for _, denied := range []string{"write_file", "git_commit", "git_push", "spawn_coding_agent", "update_plan_step", "bash"} {
		if names[denied] {
			t.Fatalf("a child must not see %s", denied)
		}
	}
}

func TestCloudChildUsesTheReviewModel(t *testing.T) {
	rt := openRuntime(t)
	spec := putCoding(t, rt, "http://127.0.0.1:9")
	if err := rt.SaveLLM(spec.ID, CustomLLM{
		URL: "https://impl.example/v1", Key: "k-review", Model: "review-model", Label: "review-provider",
		CodingImplement: &CustomLLM{
			URL: "https://impl.example/v1", Key: "k-impl", Model: "implement-model", Label: "implement-provider",
		},
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := rt.cloudChildCfg(inst); got.Model != "review-model" {
		t.Fatalf("child model = %q, want the review pair", got.Model)
	}
	if got := rt.implementCfg(inst); got.Model != "implement-model" {
		t.Fatalf("implement model = %q, want the pushed implement pair", got.Model)
	}
}

func TestCloudSpawnRefusesWorker(t *testing.T) {
	rt := openRuntime(t)
	spec := putCoding(t, rt, "http://127.0.0.1:9")
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	receipt, failed := rt.execSpawnCodingAgent(inst, "task-1", "req-1", `{"agents":[{"role":"worker","task":"改文件"}]}`)
	if !failed {
		t.Fatalf("a writing role must be refused by the shared contract: %s", receipt)
	}
	if !strings.Contains(receipt, "worker") {
		t.Fatalf("receipt = %s", receipt)
	}
	if !strings.Contains(receipt, "隔离写入目录") {
		t.Fatalf("the cloud must say why it refuses worker: %s", receipt)
	}
}

func TestCloudChildConclusionReachesTheNextTurn(t *testing.T) {
	reply := `{"choices":[{"message":{"role":"assistant","content":"结论：需求已满足，验证命令是 go test ./..."},"finish_reason":"stop"}]}`
	_, srv, _ := newGate(t, reply, false)
	rt := openRuntime(t)
	spec := putCoding(t, rt, srv.URL)
	if err := rt.SaveLLM(spec.ID, CustomLLM{
		URL: srv.URL, Key: "k-review", Model: "review-model", Label: "review-provider",
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	receipt, failed := rt.execSpawnCodingAgent(inst, "task-1", "req-1", `{"agents":[{"role":"reviewer","task":"核对需求覆盖"}]}`)
	if failed {
		t.Fatalf("spawn failed: %s", receipt)
	}
	if !strings.Contains(receipt, "已受理") {
		t.Fatalf("receipt = %s", receipt)
	}
	deadline := time.Now().Add(30 * time.Second)
	var pending []childResult
	for time.Now().Before(deadline) {
		pending, _ = inst.book.childPending("task-1")
		if len(pending) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(pending) == 0 {
		t.Fatal("the child never published a conclusion")
	}
	block := rt.takePendingChildReview(inst, "task-1")
	if !strings.Contains(block, cloudChildReviewHeader) {
		t.Fatalf("child review block = %s", block)
	}
	if !strings.Contains(block, "结论：需求已满足") {
		t.Fatalf("child review block lost the conclusion: %s", block)
	}
	if again := rt.takePendingChildReview(inst, "task-1"); again != "" {
		t.Fatalf("a child conclusion must be handed over once, got %s", again)
	}
}
