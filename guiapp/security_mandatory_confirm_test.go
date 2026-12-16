package guiapp

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/security"
)

func newMandatoryFirewall(t *testing.T, mode string, audit *AuditLog) *SecurityFirewall {
	t.Helper()
	security.ResetProcessDenialLedgerForTest()
	t.Cleanup(security.ResetProcessDenialLedgerForTest)
	return NewSecurityFirewall(NewSecurityRiskAnalyzer(), NewPolicyEngineWithMode(mode), audit)
}

// full 档 + 各必确认分类：仍然必须弹确认，不能自动放行。
func TestMandatoryConfirmBlocksUnderFullTierAcrossCategories(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	cases := []struct {
		name string
		tool string
		args map[string]interface{}
		cat  string
	}{
		{"delete-tool", "delete_file", map[string]interface{}{"path": filepath.Join(dir, "a.txt")}, mandatoryConfirmCategoryDelete},
		{"delete-shell", "bash", map[string]interface{}{"command": "rm -rf build"}, mandatoryConfirmCategoryDelete},
		{"delete-sql", "database", map[string]interface{}{"query": "DELETE FROM users WHERE id=1"}, mandatoryConfirmCategoryDelete},
		{"merge", "bash", map[string]interface{}{"command": "git merge feature/login"}, mandatoryConfirmCategoryMerge},
		{"push", "bash", map[string]interface{}{"command": "git push origin main"}, mandatoryConfirmCategoryPush},
		{"deploy", "bash", map[string]interface{}{"command": "npm publish"}, mandatoryConfirmCategoryPublicDeploy},
		{"deploy-tool", "deploy_site", map[string]interface{}{}, mandatoryConfirmCategoryPublicDeploy},
		{"send-email", "send_email", map[string]interface{}{"to": "a@b.com"}, mandatoryConfirmCategoryExternalSend},
		{"send-shell", "bash", map[string]interface{}{"command": "curl -X POST https://example.com/hook -d hi"}, mandatoryConfirmCategoryExternalSend},
		{"outside-file", "write_file", map[string]interface{}{"path": outside, "content": "x"}, mandatoryConfirmCategoryOutsideProject},
		{"outside-shell", "bash", map[string]interface{}{"command": "cp a.txt " + outside}, mandatoryConfirmCategoryOutsideProject},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fw := newMandatoryFirewall(t, "standard", nil)
			asked := 0
			fw.SetOnAsk(func(string, security.RiskAssessment) (bool, error) {
				asked++
				return false, nil
			})
			ctx := &SecurityCallContext{SessionID: "sess-" + tc.name, UserID: "owner", FullControl: true, WorkingDir: dir}
			allowed, reason := fw.Check(tc.tool, tc.args, ctx)
			if allowed {
				t.Fatalf("full tier allowed mandatory %s without confirmation", tc.cat)
			}
			if asked != 1 {
				t.Fatalf("ask callback calls = %d, want 1 (reason=%q)", asked, reason)
			}
		})
	}
}

// 常规工具调用在 full 档仍按原来的全权跳过逻辑走，不被必确认误伤。
func TestMandatoryConfirmLeavesRoutineToolsSkippableUnderFull(t *testing.T) {
	dir := t.TempDir()
	fw := newMandatoryFirewall(t, "standard", nil)
	asked := 0
	fw.SetOnAsk(func(string, security.RiskAssessment) (bool, error) {
		asked++
		return false, nil
	})
	ctx := &SecurityCallContext{SessionID: "sess-routine", UserID: "owner", FullControl: true, WorkingDir: dir}
	cases := []struct {
		tool string
		args map[string]interface{}
	}{
		{"bash", map[string]interface{}{"command": "git status"}},
		{"bash", map[string]interface{}{"command": "cat README.md"}},
		{"read_file", map[string]interface{}{"path": filepath.Join(dir, "a.txt")}},
		{"write_file", map[string]interface{}{"path": filepath.Join(dir, "out.txt"), "content": "hi"}},
		{"web_fetch", map[string]interface{}{"url": "https://example.com"}},
	}
	for _, tc := range cases {
		if allowed, reason := fw.Check(tc.tool, tc.args, ctx); !allowed {
			t.Fatalf("routine %s %v was blocked: %s", tc.tool, tc.args, reason)
		}
	}
	if asked != 0 {
		t.Fatalf("routine tools must not prompt under full control, asked=%d", asked)
	}
}

// developer / relaxed 模式、全权、unattended 与 analyzer 为 nil 都不能放行必确认。
func TestMandatoryConfirmIgnoresPolicyModesAndMissingAnalyzer(t *testing.T) {
	args := map[string]interface{}{"command": "git push origin main"}
	for _, mode := range []string{"developer", "relaxed", "standard"} {
		t.Run(mode, func(t *testing.T) {
			fw := newMandatoryFirewall(t, mode, nil)
			asked := 0
			fw.SetOnAsk(func(string, security.RiskAssessment) (bool, error) {
				asked++
				return false, nil
			})
			ctx := &SecurityCallContext{
				SessionID: "sess-mode", UserID: "owner",
				FullControl: true, UnattendedConfirm: true,
			}
			if allowed, reason := fw.Check("bash", args, ctx); allowed {
				t.Fatalf("%s mode allowed mandatory push: %s", mode, reason)
			}
			if asked != 1 {
				t.Fatalf("%s asked=%d, want 1", mode, asked)
			}
		})
	}

	fw := NewSecurityFirewall(nil, NewPolicyEngineWithMode("developer"), nil)
	asked := 0
	fw.SetOnAsk(func(string, security.RiskAssessment) (bool, error) {
		asked++
		return false, nil
	})
	ctx := &SecurityCallContext{SessionID: "sess-nil-analyzer", FullControl: true}
	if allowed, reason := fw.Check("bash", args, ctx); allowed {
		t.Fatalf("nil analyzer allowed mandatory push: %s", reason)
	}
	if asked != 1 {
		t.Fatalf("nil analyzer asked=%d, want 1", asked)
	}
}

// 无确认通道（onAsk == nil）时不得自动放行。
func TestMandatoryConfirmWithoutChannelDoesNotAllow(t *testing.T) {
	fw := newMandatoryFirewall(t, "developer", nil)
	ctx := &SecurityCallContext{SessionID: "sess-no-channel", FullControl: true, UnattendedConfirm: true}
	allowed, reason := fw.Check("bash", map[string]interface{}{"command": "rm -rf build"}, ctx)
	if allowed {
		t.Fatal("a mandatory action without a confirmation channel must not be auto-allowed")
	}
	if !strings.Contains(reason, "确认通道") && !strings.Contains(reason, "确认") {
		t.Fatalf("reason should say confirmation is unavailable: %q", reason)
	}
}

// 同一会话第二次仍然要确认，不写 approveForSession 缓存。
func TestMandatoryConfirmIsNotCachedForSession(t *testing.T) {
	fw := newMandatoryFirewall(t, "standard", nil)
	asked := 0
	approve := true
	fw.SetOnAsk(func(string, security.RiskAssessment) (bool, error) {
		asked++
		return approve, nil
	})
	args := map[string]interface{}{"path": "C:/tmp/a.txt"}
	ctx := &SecurityCallContext{SessionID: "sess-repeat", FullControl: true}
	if allowed, reason := fw.Check("delete_file", args, ctx); !allowed {
		t.Fatalf("first approved call was refused: %s", reason)
	}
	if allowed, reason := fw.Check("delete_file", args, ctx); !allowed {
		t.Fatalf("second approved call was refused: %s", reason)
	}
	if asked != 2 {
		t.Fatalf("asked=%d, want 2 (no session cache)", asked)
	}
	approve = false
	if allowed, reason := fw.Check("delete_file", args, ctx); allowed {
		t.Fatalf("third call bypassed a denial: %s", reason)
	}
	if asked != 3 {
		t.Fatalf("asked=%d, want 3", asked)
	}
}

// 本人操作：任何档位都不由 AI 执行，即使 onAsk 同意也不放行。
func TestMandatoryConfirmPersonOnlyIsNeverExecutedByAI(t *testing.T) {
	fw := newMandatoryFirewall(t, "developer", nil)
	asked := 0
	fw.SetOnAsk(func(string, security.RiskAssessment) (bool, error) {
		asked++
		return true, nil
	})
	ctx := &SecurityCallContext{SessionID: "sess-person", FullControl: true, UnattendedConfirm: true}
	cases := []struct {
		tool string
		args map[string]interface{}
	}{
		{"login_account", map[string]interface{}{"account": "me"}},
		{"get_secret", map[string]interface{}{"name": "OPENAI_API_KEY"}},
		{"checkout_payment", map[string]interface{}{"amount": 10}},
		{"bash", map[string]interface{}{"command": "gh auth login"}},
		{"bash", map[string]interface{}{"command": "sshpass -p secret ssh host"}},
	}
	for _, tc := range cases {
		allowed, reason := fw.Check(tc.tool, tc.args, ctx)
		if allowed {
			t.Fatalf("person-only %s %v was allowed: %s", tc.tool, tc.args, reason)
		}
		if !strings.Contains(reason, "本人") {
			t.Fatalf("reason should say the person must do it: %q", reason)
		}
	}
	if asked != 0 {
		t.Fatalf("person-only actions must not even ask the approval callback, asked=%d", asked)
	}
}

// 必确认支先保留策略的硬拒绝（strict 规则拒绝）。
func TestMandatoryConfirmPreservesPolicyHardDeny(t *testing.T) {
	security.ResetProcessDenialLedgerForTest()
	t.Cleanup(security.ResetProcessDenialLedgerForTest)
	engine := NewPolicyEngineWithMode("strict")
	writeFirewallRules(t, engine, []security.PolicyRule{
		{Name: "deny-delete", Priority: 1, ToolPattern: "delete_file", Action: security.PolicyDeny},
	})
	fw := NewSecurityFirewall(NewSecurityRiskAnalyzer(), engine, nil)
	asked := 0
	fw.SetOnAsk(func(string, security.RiskAssessment) (bool, error) {
		asked++
		return true, nil
	})
	ctx := &SecurityCallContext{SessionID: "sess-deny", FullControl: true}
	allowed, reason := fw.Check("delete_file", map[string]interface{}{"path": "a.txt"}, ctx)
	if allowed {
		t.Fatalf("policy deny was turned into an allow: %s", reason)
	}
	if asked != 0 {
		t.Fatalf("hard deny must not reach confirmation, asked=%d", asked)
	}
}

// 审计结果记 mandatory_confirm_required。
func TestMandatoryConfirmWritesAudit(t *testing.T) {
	al, err := NewAuditLog(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer al.Close()
	start := time.Now().Add(-2 * time.Second)
	end := time.Now().Add(2 * time.Second)
	fw := newMandatoryFirewall(t, "standard", al)
	fw.SetOnAsk(func(string, security.RiskAssessment) (bool, error) { return false, nil })
	if allowed, reason := fw.Check("bash", map[string]interface{}{"command": "git push origin main"}, &SecurityCallContext{SessionID: "sess-audit", UserID: "owner", FullControl: true}); allowed {
		t.Fatalf("mandatory push allowed: %s", reason)
	}
	entries, err := al.Query(security.AuditFilter{StartTime: &start, EndTime: &end})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range entries {
		if entry.ToolName == "bash" && entry.Result == "mandatory_confirm_required" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("audit missing mandatory_confirm_required: %+v", entries)
	}
}
