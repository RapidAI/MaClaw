package cloudagent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func stubCloudPlanCoverageCall(t *testing.T, fn func(cfg corelib.MaclawLLMConfig, timeout time.Duration, systemPrompt, payload string) (string, error)) {
	t.Helper()
	previous := cloudPlanCoverageCall
	cloudPlanCoverageCall = func(ctx context.Context, rt *Runtime, inst *instance, cfg corelib.MaclawLLMConfig, timeout time.Duration, systemPrompt, payload string) (string, error) {
		return fn(cfg, timeout, systemPrompt, payload)
	}
	t.Cleanup(func() { cloudPlanCoverageCall = previous })
}

func TestCloudPlanCoverageSwitchDefaultsOff(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{"", false},
		{"off", false},
		{"0", false},
		{"on", true},
		{"1", true},
		{"TRUE", true},
		{" yes ", true},
	}
	for _, tc := range cases {
		t.Setenv(cloudPlanCoverageEnv, tc.value)
		if got := cloudPlanCoverageEnabled(); got != tc.want {
			t.Fatalf("MACLAW_CLOUD_PLAN_COVERAGE=%q enabled=%t, want %t", tc.value, got, tc.want)
		}
	}
}

func TestParseCloudPlanCoverageTolerantAndNormalizes(t *testing.T) {
	raw := "```json\n" + `{"requirements":[{"requirement":"  做一个  页面 ","step":"T1"},{"req":"支持导出","missing":"没有导出步骤"},{"requirement":"  "},{"requirement":"加个按钮"}]}` + "\n```"
	items, ok := parseCloudPlanCoverage(raw)
	if !ok {
		t.Fatal("fenced requirements payload did not parse")
	}
	if len(items) != 3 {
		t.Fatalf("items = %+v", items)
	}
	if items[0].Requirement != "做一个 页面" || items[0].Step != "T1" || items[0].Gap != "" {
		t.Fatalf("covered item = %+v", items[0])
	}
	if items[1].Requirement != "支持导出" || items[1].Step != "" || items[1].Gap != "没有导出步骤" {
		t.Fatalf("gap item = %+v", items[1])
	}
	if items[2].Gap != "未映射到具体步骤" {
		t.Fatalf("unmapped item = %+v", items[2])
	}
	if _, ok := parseCloudPlanCoverage("not json"); ok {
		t.Fatal("prose without an object must not parse")
	}
	// An echoed example before the answer and a trailing note containing a
	// brace must still resolve to the real coverage table.
	tolerant := "格式：{\"items\":[{\"requirement\":\"示例\",\"step\":\"T1\"}]}\n实际：{\"items\":[{\"requirement\":\"导出功能\",\"step\":\"T2\"}]}\n备注：见 {说明}"
	gotItems, ok := parseCloudPlanCoverage(tolerant)
	if !ok || len(gotItems) != 1 || gotItems[0].Requirement != "导出功能" || gotItems[0].Step != "T2" {
		t.Fatalf("tolerant items = %+v ok=%v", gotItems, ok)
	}
}

func TestParsePlanDecisionToleratesTrailingBraceAndEchoedExample(t *testing.T) {
	got := parsePlanDecision("{\"restatement\":\"做一个页面\",\"needs_plan\":true,\"steps\":[{\"title\":\"搭骨架\",\"summary\":\"初始化\"}]}\n备注：见 {上面的 JSON}")
	if got.Restatement != "做一个页面" || !got.NeedsPlan || len(got.Steps) != 1 || got.Steps[0].Title != "搭骨架" {
		t.Fatalf("trailing-brace plan decision = %+v", got)
	}
	exampleFirst := "格式：{\"restatement\":\"示例\",\"needs_plan\":false,\"steps\":[]}\n最终：{\"restatement\":\"实现导出\",\"needs_plan\":true,\"steps\":[{\"title\":\"实现导出\",\"summary\":\"加按钮\"}]}"
	got = parsePlanDecision(exampleFirst)
	if got.Restatement != "实现导出" || !got.NeedsPlan || len(got.Steps) != 1 {
		t.Fatalf("example-first plan decision = %+v", got)
	}
}

func TestCloudPlanCoverageBannerModes(t *testing.T) {
	covered := cloudPlanCoverageBanner(&planCoverageRecord{
		Model: "implement-model",
		Items: []planCoverageItem{{Requirement: "做一个页面", Step: "T1"}},
	})
	if !strings.Contains(covered, "需求覆盖核对（模型：implement-model，编码模型核对 review 模型计划）") ||
		!strings.Contains(covered, "做一个页面 → T1") {
		t.Fatalf("covered banner = %q", covered)
	}
	same := cloudPlanCoverageBanner(&planCoverageRecord{
		Model:     "review-model",
		SameModel: true,
		Items:     []planCoverageItem{{Requirement: "支持导出", Gap: "缺导出步骤"}},
	})
	if !strings.Contains(same, "同款仅 lint，不计独立复核") || !strings.Contains(same, "⚠ 缺口：缺导出步骤") {
		t.Fatalf("same-model banner = %q", same)
	}
	rewritten := cloudPlanCoverageBanner(&planCoverageRecord{
		Model:     "implement-model",
		Rewritten: true,
		Items:     []planCoverageItem{{Requirement: "导出", Step: "T2", Gap: "缺导出步骤"}},
	})
	if !strings.Contains(rewritten, "T2，⚠ 缺口：缺导出步骤") ||
		!strings.Contains(rewritten, "缺项已由计划模型重写 1 次。") {
		t.Fatalf("rewritten banner = %q", rewritten)
	}
	unchecked := cloudPlanCoverageBanner(&planCoverageRecord{Unchecked: true})
	if !strings.Contains(unchecked, "coverage_unchecked") || !strings.Contains(unchecked, "不阻塞确认") {
		t.Fatalf("unchecked banner = %q", unchecked)
	}
}

func TestCloudPlanCoveragePersistsAndRidesWorkbench(t *testing.T) {
	b := testBook(t)
	rec := &planRecord{
		State:       planStatePending,
		Request:     "做一个页面",
		Restatement: "做一个页面",
		Plan:        "T1 搭骨架\nT2 写逻辑",
		Steps: []planStep{
			{Index: 1, Title: "搭骨架", Status: "pending"},
			{Index: 2, Title: "写逻辑", Status: "pending"},
		},
		Coverage: &planCoverageRecord{
			Model:     "implement-model",
			SameModel: false,
			Rewritten: true,
			Items: []planCoverageItem{
				{Requirement: "做一个页面", Step: "T1"},
				{Requirement: "支持导出", Step: "T2", Gap: "缺导出步骤"},
			},
		},
		Revision: 1,
	}
	if err := b.planSave("task_cov", rec); err != nil {
		t.Fatal(err)
	}
	loaded := b.planLoadOrNil("task_cov")
	if loaded == nil || loaded.Coverage == nil {
		t.Fatalf("coverage did not survive the book round trip: %+v", loaded)
	}
	if loaded.Coverage.Model != "implement-model" || len(loaded.Coverage.Items) != 2 || !loaded.Coverage.Rewritten {
		t.Fatalf("loaded coverage = %+v", loaded.Coverage)
	}
	payload := workbenchPayload(loaded)
	rows, ok := payload["plan_coverage"].([]map[string]any)
	if !ok || len(rows) != 2 {
		t.Fatalf("workbench plan_coverage = %#v", payload["plan_coverage"])
	}
	if rows[1]["requirement"] != "支持导出" || rows[1]["gap"] != "缺导出步骤" {
		t.Fatalf("coverage row = %#v", rows[1])
	}
	meta, _ := payload["plan_coverage_meta"].(map[string]any)
	if meta["model"] != "implement-model" || meta["rewritten"] != true || meta["unchecked"] != false {
		t.Fatalf("coverage meta = %#v", meta)
	}
	plan, _ := payload["execution_plan"].(string)
	if !strings.HasPrefix(plan, "> 需求覆盖核对") || !strings.Contains(plan, "T1 搭骨架") {
		t.Fatalf("execution_plan missing the coverage table: %q", plan)
	}
	// A plan without coverage keeps the plain payload shape.
	plain := workbenchPayload(&planRecord{Steps: rec.Steps, Plan: rec.Plan})
	if _, present := plain["plan_coverage"]; present {
		t.Fatalf("plain plan grew a coverage field: %#v", plain)
	}
}

func TestCloudSameModelPair(t *testing.T) {
	a := corelib.MaclawLLMConfig{URL: "https://api.example/v1", Model: "Model-X", ProviderName: "p1"}
	same := corelib.MaclawLLMConfig{URL: "https://api.example/v1/", Model: " model-x ", ProviderName: "p2"}
	if !cloudSameModelPair(a, same) {
		t.Fatal("same endpoint + folded model name must be the same pair")
	}
	otherModel := corelib.MaclawLLMConfig{URL: "https://api.example/v1", Model: "model-y"}
	if cloudSameModelPair(a, otherModel) {
		t.Fatal("a different model on the same endpoint is a different pair")
	}
	otherEndpoint := corelib.MaclawLLMConfig{URL: "https://other.example/v1", Model: "model-x"}
	if cloudSameModelPair(a, otherEndpoint) {
		t.Fatal("the same model name on another endpoint is a different pair")
	}
	byNameA := corelib.MaclawLLMConfig{Model: "model-x", ProviderName: "ProfileA"}
	byNameB := corelib.MaclawLLMConfig{Model: "model-x", ProviderName: "profilea"}
	if !cloudSameModelPair(byNameA, byNameB) {
		t.Fatal("provider name is the identity fallback when URLs are absent")
	}
	if cloudSameModelPair(corelib.MaclawLLMConfig{}, corelib.MaclawLLMConfig{}) {
		t.Fatal("empty configs are not a same-model pair")
	}
}

func TestApplyCloudPlanCoveragePass(t *testing.T) {
	planner := corelib.MaclawLLMConfig{URL: "https://plan.example/v1", Model: "review-model", ProviderName: "review"}
	checker := corelib.MaclawLLMConfig{URL: "https://impl.example/v1", Model: "implement-model", ProviderName: "implement"}
	steps := []planStep{{Index: 1, Title: "搭骨架", Status: "pending"}, {Index: 2, Title: "写逻辑", Status: "pending"}}
	calls := 0
	stubCloudPlanCoverageCall(t, func(cfg corelib.MaclawLLMConfig, timeout time.Duration, systemPrompt, payload string) (string, error) {
		calls++
		if cfg.Model != "implement-model" {
			t.Fatalf("coverage ran on %q, want the coding slot implement-model", cfg.Model)
		}
		if systemPrompt != cloudPlanCoverageSystemPrompt {
			t.Fatalf("unexpected system prompt: %q", systemPrompt)
		}
		if !strings.Contains(payload, "做一个页面") || !strings.Contains(payload, "T1 搭骨架") {
			t.Fatalf("payload = %q", payload)
		}
		if timeout != cloudPlanCoverageTimeout {
			t.Fatalf("timeout = %v", timeout)
		}
		return `{"items":[{"requirement":"做一个页面","step":"T1"},{"requirement":"写逻辑","step":"T2"}]}`, nil
	})
	rt := &Runtime{}
	inst := &instance{meta: Spec{ID: "cag_cov"}}
	out, cov := rt.applyCloudPlanCoverage(context.Background(), inst, planner, checker, "做一个页面，并写逻辑", steps)
	if calls != 1 {
		t.Fatalf("model calls = %d, want 1", calls)
	}
	if len(out) != 2 || out[0].Title != "搭骨架" {
		t.Fatalf("steps changed on a covered plan: %+v", out)
	}
	if cov == nil || cov.Unchecked || cov.Rewritten || cov.SameModel {
		t.Fatalf("coverage = %+v", cov)
	}
	if cov.Model != "implement-model" || len(cov.Items) != 2 {
		t.Fatalf("coverage record = %+v", cov)
	}
}

func TestApplyCloudPlanCoverageRewritesOnceOnGap(t *testing.T) {
	planner := corelib.MaclawLLMConfig{URL: "https://plan.example/v1", Model: "review-model"}
	checker := corelib.MaclawLLMConfig{URL: "https://impl.example/v1", Model: "implement-model"}
	steps := []planStep{{Index: 1, Title: "搭骨架", Status: "pending"}, {Index: 2, Title: "写逻辑", Status: "pending"}}
	calls := make([]string, 0, 2)
	stubCloudPlanCoverageCall(t, func(cfg corelib.MaclawLLMConfig, timeout time.Duration, systemPrompt, payload string) (string, error) {
		calls = append(calls, cfg.Model)
		if len(calls) == 1 {
			return `{"items":[{"requirement":"做一个页面","step":"T1"},{"requirement":"导出 PDF","gap":"没有导出 PDF 的步骤"}]}`, nil
		}
		if cfg.Model != "review-model" {
			t.Fatalf("plan rewrite ran on %q, want the planner review-model", cfg.Model)
		}
		if systemPrompt != cloudPlanCoverageRewriteSystemPrompt {
			t.Fatalf("rewrite prompt = %q", systemPrompt)
		}
		if !strings.Contains(payload, "导出 PDF") || !strings.Contains(payload, "没有导出 PDF 的步骤") {
			t.Fatalf("rewrite payload missing feedback: %q", payload)
		}
		return `{"restatement":"做一个页面并导出 PDF","needs_plan":true,"steps":[{"title":"搭骨架","summary":"x"},{"title":"写逻辑","summary":"y"},{"title":"导出 PDF","summary":"z"}]}`, nil
	})
	rt := &Runtime{}
	inst := &instance{meta: Spec{ID: "cag_cov"}}
	out, cov := rt.applyCloudPlanCoverage(context.Background(), inst, planner, checker, "做一个页面并导出 PDF", steps)
	if len(calls) != 2 || calls[0] != "implement-model" || calls[1] != "review-model" {
		t.Fatalf("call sequence = %v", calls)
	}
	if len(out) != 3 || out[2].Title != "导出 PDF" {
		t.Fatalf("rewritten steps = %+v", out)
	}
	if cov == nil || !cov.Rewritten || cov.Unchecked {
		t.Fatalf("coverage = %+v", cov)
	}
	if !strings.Contains(cloudPlanCoverageBanner(cov), "缺项已由计划模型重写 1 次。") {
		t.Fatalf("banner missing rewrite note: %q", cloudPlanCoverageBanner(cov))
	}
}

func TestApplyCloudPlanCoverageRejectsRewriteThatDropsAStep(t *testing.T) {
	planner := corelib.MaclawLLMConfig{URL: "https://plan.example/v1", Model: "review-model"}
	checker := corelib.MaclawLLMConfig{URL: "https://impl.example/v1", Model: "implement-model"}
	steps := []planStep{{Index: 1, Title: "搭骨架", Status: "pending"}, {Index: 2, Title: "写逻辑", Status: "pending"}}
	call := 0
	stubCloudPlanCoverageCall(t, func(cfg corelib.MaclawLLMConfig, timeout time.Duration, systemPrompt, payload string) (string, error) {
		call++
		if call == 1 {
			return `{"items":[{"requirement":"导出","gap":"缺导出步骤"}]}`, nil
		}
		// Rewrite replaced the plan and dropped the original steps.
		return `{"steps":[{"title":"新步骤"},{"title":"导出"}]}`, nil
	})
	rt := &Runtime{}
	inst := &instance{meta: Spec{ID: "cag_cov"}}
	out, cov := rt.applyCloudPlanCoverage(context.Background(), inst, planner, checker, "做一个页面并导出", steps)
	if len(out) != 2 || out[0].Title != "搭骨架" || out[1].Title != "写逻辑" {
		t.Fatalf("a rewrite that dropped a step must keep the original plan: %+v", out)
	}
	if cov == nil || cov.Rewritten || cov.Unchecked {
		t.Fatalf("coverage = %+v", cov)
	}
}

func TestApplyCloudPlanCoverageUnavailableIsUnchecked(t *testing.T) {
	planner := corelib.MaclawLLMConfig{URL: "https://plan.example/v1", Model: "review-model"}
	checker := corelib.MaclawLLMConfig{URL: "https://impl.example/v1", Model: "implement-model"}
	steps := []planStep{{Index: 1, Title: "搭骨架", Status: "pending"}, {Index: 2, Title: "写逻辑", Status: "pending"}}
	stubCloudPlanCoverageCall(t, func(cfg corelib.MaclawLLMConfig, timeout time.Duration, systemPrompt, payload string) (string, error) {
		return "", errors.New("provider down")
	})
	rt := &Runtime{}
	inst := &instance{meta: Spec{ID: "cag_cov"}}
	out, cov := rt.applyCloudPlanCoverage(context.Background(), inst, planner, checker, "做一个页面", steps)
	if len(out) != 2 {
		t.Fatalf("steps changed on an unavailable check: %+v", out)
	}
	if cov == nil || !cov.Unchecked || len(cov.Items) != 0 {
		t.Fatalf("coverage = %+v", cov)
	}
	if !strings.Contains(cloudPlanCoverageBanner(cov), "coverage_unchecked") {
		t.Fatalf("banner = %q", cloudPlanCoverageBanner(cov))
	}
	// An unparsable answer is also non-blocking and marked unchecked.
	stubCloudPlanCoverageCall(t, func(cfg corelib.MaclawLLMConfig, timeout time.Duration, systemPrompt, payload string) (string, error) {
		return "我觉得计划没问题", nil
	})
	out, cov = rt.applyCloudPlanCoverage(context.Background(), inst, planner, checker, "做一个页面", steps)
	if len(out) != 2 || cov == nil || !cov.Unchecked {
		t.Fatalf("unparsable answer: out=%+v cov=%+v", out, cov)
	}
}

func TestApplyCloudPlanCoverageSingleSlotMarksSameModelLint(t *testing.T) {
	cfg := corelib.MaclawLLMConfig{URL: "https://same.example/v1", Model: "same-model", ProviderName: "official"}
	steps := []planStep{{Index: 1, Title: "搭骨架", Status: "pending"}, {Index: 2, Title: "写逻辑", Status: "pending"}}
	stubCloudPlanCoverageCall(t, func(cfg corelib.MaclawLLMConfig, timeout time.Duration, systemPrompt, payload string) (string, error) {
		return `{"items":[{"requirement":"做一个页面","step":"T1"}]}`, nil
	})
	rt := &Runtime{}
	inst := &instance{meta: Spec{ID: "cag_cov"}}
	_, cov := rt.applyCloudPlanCoverage(context.Background(), inst, cfg, cfg, "做一个页面", steps)
	if cov == nil || !cov.SameModel || cov.Unchecked {
		t.Fatalf("single-slot coverage = %+v", cov)
	}
	if !strings.Contains(cloudPlanCoverageBanner(cov), "同款仅 lint，不计独立复核") {
		t.Fatalf("banner = %q", cloudPlanCoverageBanner(cov))
	}
}

func TestApplyCloudPlanCoverageStopsOnCancel(t *testing.T) {
	planner := corelib.MaclawLLMConfig{URL: "https://plan.example/v1", Model: "review-model"}
	checker := corelib.MaclawLLMConfig{URL: "https://impl.example/v1", Model: "implement-model"}
	steps := []planStep{{Index: 1, Title: "搭骨架", Status: "pending"}, {Index: 2, Title: "写逻辑", Status: "pending"}}
	ctx, cancel := context.WithCancel(context.Background())
	stubCloudPlanCoverageCall(t, func(cfg corelib.MaclawLLMConfig, timeout time.Duration, systemPrompt, payload string) (string, error) {
		cancel()
		return "", context.Canceled
	})
	rt := &Runtime{}
	inst := &instance{meta: Spec{ID: "cag_cov"}}
	out, cov := rt.applyCloudPlanCoverage(ctx, inst, planner, checker, "做一个页面", steps)
	if len(out) != 2 || cov != nil {
		t.Fatalf("canceled check wrote coverage: out=%+v cov=%+v", out, cov)
	}
}
