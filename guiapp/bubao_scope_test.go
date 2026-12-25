package guiapp

import (
	"errors"
	"fmt"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func scopeTestRows() []BubaoScopeRow {
	return []BubaoScopeRow{
		{Name: "优化 neon以及metal GPU上的推理性能", ProjectPath: "D:/work/QmStampRegV26/neon", WorkingDir: "D:/work/QmStampRegV26"},
		{Name: "提升龙芯平台推理性能", ProjectPath: "D:/work/QmStampRegV26/loongson", WorkingDir: "D:/work/QmStampRegV26"},
		{Name: "北京天气", ProjectPath: "D:/work/weather", WorkingDir: "D:/work/weather"},
	}
}

func TestBubaoScopeMatchReadsModelAndWhitelistsRows(t *testing.T) {
	withStubbedDispatchModel(t, []string{
		`{"matched": true, "phrase": "QmStampRegV26项目的各个任务", "action": "优化下性能", "rows": ["优化 neon以及metal GPU上的推理性能", "提升龙芯平台推理性能", "编造的任务"]}`,
	}, nil)
	res := (&App{}).BubaoScopeMatch(BubaoScopeMatchRequest{
		Text: "帮我把QmStampRegV26项目的各个任务都优化下性能",
		Rows: scopeTestRows(),
	})
	if !res.Matched {
		t.Fatalf("expected matched=true, got %+v", res)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 whitelisted rows, got %+v", res.Rows)
	}
	if res.Action != "优化下性能" {
		t.Fatalf("unexpected action: %q", res.Action)
	}
}

func TestBubaoScopeMatchRejectsDeleteOrUnrelated(t *testing.T) {
	withStubbedDispatchModel(t, []string{`{"matched": false}`}, nil)
	res := (&App{}).BubaoScopeMatch(BubaoScopeMatchRequest{
		Text: "把所有天气相关的任务都清除",
		Rows: []BubaoScopeRow{
			{Name: "优化大论文标题，体现研究点及整体关系。", ProjectPath: "D:/work/论文关系/title"},
			{Name: "理论这个博士毕业论文研究关系图", ProjectPath: "D:/work/论文关系/graph"},
		},
	})
	if res.Matched {
		t.Fatalf("delete/unrelated turn must not match: %+v", res)
	}
}

func TestBubaoScopeMatchRejectsLessThanTwoOrMoreThanMax(t *testing.T) {
	withStubbedDispatchModel(t, []string{
		`{"matched": true, "phrase": "x", "action": "优化一下", "rows": ["北京天气"]}`,
	}, nil)
	res := (&App{}).BubaoScopeMatch(BubaoScopeMatchRequest{
		Text: "把各个任务都优化一下",
		Rows: scopeTestRows(),
	})
	if res.Matched {
		t.Fatalf("single row must not fan out: %+v", res)
	}

	many := make([]BubaoScopeRow, 0, bubaoScopeMaxPieces+2)
	names := "["
	for i := 0; i < bubaoScopeMaxPieces+2; i++ {
		name := fmt.Sprintf("任务%d", i)
		many = append(many, BubaoScopeRow{Name: name, ProjectPath: fmt.Sprintf("D:/work/p/%d", i)})
		if i > 0 {
			names += ","
		}
		names += fmt.Sprintf("%q", name)
	}
	names += "]"
	withStubbedDispatchModel(t, []string{
		fmt.Sprintf(`{"matched": true, "phrase": "所有任务", "action": "优化一下", "rows": %s}`, names),
	}, nil)
	res = (&App{}).BubaoScopeMatch(BubaoScopeMatchRequest{
		Text: "把所有任务都优化一下",
		Rows: many,
	})
	if res.Matched {
		t.Fatalf("more than max pieces must not fan out: %+v", res)
	}
}

func TestBubaoScopeMatchFailsClosedWithoutModel(t *testing.T) {
	orig := bubaoDispatchLLMConfig
	t.Cleanup(func() { bubaoDispatchLLMConfig = orig })
	bubaoDispatchLLMConfig = func(a *App, availability string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{}, false
	}
	res := (&App{}).BubaoScopeMatch(BubaoScopeMatchRequest{
		Text: "把各个任务都优化一下",
		Rows: scopeTestRows(),
	})
	if res.Matched || res.Reason == "" {
		t.Fatalf("expected fail-closed with reason, got %+v", res)
	}
}

func TestBubaoScopeMatchFailsClosedOnModelError(t *testing.T) {
	withStubbedDispatchModel(t, nil, errors.New("provider down"))
	res := (&App{}).BubaoScopeMatch(BubaoScopeMatchRequest{
		Text: "把各个任务都优化一下",
		Rows: scopeTestRows(),
	})
	if res.Matched || res.Reason == "" {
		t.Fatalf("expected fail-closed on error, got %+v", res)
	}
}

func TestBubaoScopeMatchDisambiguatesSameNamedRowsByLabel(t *testing.T) {
	withStubbedDispatchModel(t, []string{
		`{"matched": true, "phrase": "A项目的任务", "action": "优化一下", "rows": ["优化性能（ProjA）", "优化性能（ProjB）"]}`,
	}, nil)
	res := (&App{}).BubaoScopeMatch(BubaoScopeMatchRequest{
		Text: "把这些优化性能的任务都优化一下",
		Rows: []BubaoScopeRow{
			{Name: "优化性能", ProjectPath: "D:/work/ProjA/t1", WorkingDir: "D:/work/ProjA", Recency: 100},
			{Name: "优化性能", ProjectPath: "D:/work/ProjB/t2", WorkingDir: "D:/work/ProjB", Recency: 90},
		},
	})
	if !res.Matched || len(res.Rows) != 2 {
		t.Fatalf("expected both labeled rows, got %+v", res)
	}
	if res.Rows[0].ProjectPath == res.Rows[1].ProjectPath {
		t.Fatalf("expected distinct project paths, got %+v", res.Rows)
	}
}

func TestBubaoScopeCandidatesPrioritizesMostRecent(t *testing.T) {
	rows := make([]BubaoScopeRow, 0, bubaoScopeMaxCandidates+5)
	for i := 0; i < bubaoScopeMaxCandidates+5; i++ {
		rows = append(rows, BubaoScopeRow{
			Name:        fmt.Sprintf("task-%d", i),
			ProjectPath: fmt.Sprintf("D:/work/p/%d", i),
			Recency:     int64(i + 1),
		})
	}
	got := bubaoScopeCandidates(rows)
	if len(got) != bubaoScopeMaxCandidates {
		t.Fatalf("expected %d candidates, got %d", bubaoScopeMaxCandidates, len(got))
	}
	if got[0].Recency != int64(bubaoScopeMaxCandidates+5) {
		t.Fatalf("expected newest task first, got recency=%d", got[0].Recency)
	}
}
