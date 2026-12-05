package verify

import "testing"

func TestAssessCommandBackedCriterionNeedsItsOwnMeasurement(t *testing.T) {
	criteria := []Criterion{
		{Text: "单元测试通过", ExpectedKinds: []string{KindCommandVerified}},
		{Text: "接口返回 200", ExpectedKinds: []string{KindCommandVerified}},
	}
	// The first criterion's passing command must not cover the second one.
	facts := []Fact{
		{Kind: KindCommandVerified, Source: "goal_host", Criterion: "单元测试通过", Summary: "go test ./... exit=0"},
	}
	coverage := Assess(criteria, facts)
	if coverage[0].Coverage != CoverageDirect {
		t.Fatalf("criterion 1 coverage = %q, want direct", coverage[0].Coverage)
	}
	if coverage[1].Coverage != CoverageNone {
		t.Fatalf("criterion 2 coverage = %q, want none", coverage[1].Coverage)
	}
	gaps := Gaps(coverage)
	if len(gaps) != 1 || gaps[0] != "接口返回 200" {
		t.Fatalf("gaps = %#v", gaps)
	}
	if Scope(coverage) != ScopeUncovered {
		t.Fatalf("scope = %q", Scope(coverage))
	}
}

func TestAssessFailedCommandContradictsItsCriterion(t *testing.T) {
	criteria := []Criterion{{Text: "构建通过", ExpectedKinds: []string{KindCommandVerified}}}
	facts := []Fact{
		{Kind: KindCommandVerified, Source: "goal_host", Criterion: "构建通过", Summary: "exit=0"},
		{Kind: KindCommandFailed, Source: "goal_host", Criterion: "构建通过", Summary: "exit=2"},
	}
	coverage := Assess(criteria, facts)
	if coverage[0].Coverage != CoverageContradicted {
		t.Fatalf("coverage = %q, want contradicted", coverage[0].Coverage)
	}
	if len(Gaps(coverage)) != 1 {
		t.Fatalf("a failed command must open a gap: %#v", coverage)
	}
}

func TestAssessUnmeasuredCommandIsNotRefutation(t *testing.T) {
	criteria := []Criterion{{Text: "构建通过", ExpectedKinds: []string{KindCommandVerified}}}
	facts := []Fact{
		{Kind: KindCommandUnverified, Source: "goal_host", Criterion: "构建通过", Summary: "命令未启动"},
	}
	coverage := Assess(criteria, facts)
	if coverage[0].Coverage != CoverageInferred {
		t.Fatalf("coverage = %q, want inferred", coverage[0].Coverage)
	}
	if len(Gaps(coverage)) != 0 {
		t.Fatalf("uncertainty must not block: %#v", coverage)
	}
	if len(Unverified(coverage)) != 1 {
		t.Fatalf("unverified = %#v", Unverified(coverage))
	}
}

func TestAssessDeliveryEvidenceIsInferenceNotDirect(t *testing.T) {
	criteria := []Criterion{{Text: "写一篇安装指南", ExpectedKinds: []string{KindResponseDelivery}}}
	facts := []Fact{
		{Kind: KindResponseDelivery, Source: "goal_host", Criterion: "写一篇安装指南", Summary: "总结已覆盖该验收标准"},
	}
	coverage := Assess(criteria, facts)
	if coverage[0].Coverage != CoverageInferred {
		t.Fatalf("coverage = %q, want inferred", coverage[0].Coverage)
	}
	if Scope(coverage) != ScopeInferred {
		t.Fatalf("scope = %q, want inferred", Scope(coverage))
	}
	if !AcceptsScope(Scope(coverage)) {
		t.Fatal("inferred scope must still accept completion")
	}
}

func TestAssessUnnamedFactCoversByKindOnly(t *testing.T) {
	criteria := []Criterion{{Text: "部署完成", ExpectedKinds: []string{KindHostObserved}}}
	facts := []Fact{{Kind: KindHostObserved, Source: "host", Summary: "服务已启动"}}
	coverage := Assess(criteria, facts)
	if coverage[0].Coverage != CoverageDirect {
		t.Fatalf("coverage = %q, want direct", coverage[0].Coverage)
	}
}

func TestAssessNegativeFactWithoutCriterionRefutesNothing(t *testing.T) {
	criteria := []Criterion{{Text: "部署完成", ExpectedKinds: []string{KindCommandVerified}}}
	facts := []Fact{{Kind: KindCommandFailed, Source: "host", Summary: "exit=1"}}
	coverage := Assess(criteria, facts)
	if coverage[0].Coverage != CoverageNone {
		t.Fatalf("coverage = %q, want none", coverage[0].Coverage)
	}
}

func TestScopeWithoutCriteria(t *testing.T) {
	if got := Scope(nil); got != ScopeNotCriterionSpecific {
		t.Fatalf("scope = %q", got)
	}
	if !AcceptsScope(ScopeNotCriterionSpecific) {
		t.Fatal("no criteria must not block")
	}
}
