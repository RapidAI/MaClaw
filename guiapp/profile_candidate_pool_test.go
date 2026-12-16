package guiapp

// 候选池的 key 必须唯一（阶段四 · 排序层）。
//
// 排序器的输入就是候选 id。同一个 id 在池里出现两次，模型怎么排都排不
// 对：输出两遍是「重复 id」，只输出一遍是「漏排」—— 两种都让整份排序
// 作废（§11.6）。排序坏了，阶段四的排序这一层就等于没跑，还白花一次
// 模型调用。

import (
	"strings"
	"testing"
)

// 人层候选与机层候选可能指向同一件事：项目既在机层的某一类里，又因为
// 画像里的一条取值命中了它而进了人层 —— 两条候选的 key 一样。
func TestProfileRecallCandidateKeysAreUnique(t *testing.T) {
	profile := stage4Profile()
	facts := bubaoProfileHumanFacts{Goals: []string{"报表工具"}}
	pool := bubaoProfileRecallCandidates(profile, facts, "")
	if len(pool) == 0 {
		t.Fatal("empty pool")
	}
	seen := map[string]bool{}
	for _, candidate := range pool {
		if seen[candidate.Key] {
			t.Fatalf("duplicate candidate key %q in the pool", candidate.Key)
		}
		seen[candidate.Key] = true
	}
}

// 去重之后，排序器拿到的候选名两两不同 —— 一份完整的排序才可能被采信。
func TestProfileCandidateSummariesHaveUniqueNames(t *testing.T) {
	profile := stage4Profile()
	facts := bubaoProfileHumanFacts{Goals: []string{"报表工具"}}
	pool := bubaoProfileRecallCandidates(profile, facts, "")
	summaries := bubaoProfileCandidateSummaries(pool)
	seen := map[string]bool{}
	for _, summary := range summaries {
		if seen[summary.Name] {
			t.Fatalf("duplicate candidate name %q", summary.Name)
		}
		seen[summary.Name] = true
	}
	// 一份把每个候选都排到的排序必须被采信。
	names := make([]string, 0, len(summaries))
	for _, summary := range summaries {
		names = append(names, summary.Name)
	}
	ranked, err := bubaoProfileParseRanking(rankingJSON(names), summaries, len(summaries))
	if err != nil {
		t.Fatalf("a complete ranking was rejected: %v", err)
	}
	if len(ranked) != len(summaries) {
		t.Fatalf("ranked = %d, want %d", len(ranked), len(summaries))
	}
}

// 去重不能动召回顺序的底座：赢的那一类仍排第一。
//
// 排序不可信时要逐字回到旧行为（§11.9）—— 那条路认的是召回池的第一条。
func TestProfileRecallKeepsTheWinningClassFirstWithProfile(t *testing.T) {
	profile := stage4Profile()
	winner := bubaoProfileClassOf(profile)
	facts := bubaoProfileHumanFacts{Goals: []string{"报表工具"}}
	pool := bubaoProfileRecallCandidates(profile, facts, "")
	if len(pool) == 0 {
		t.Fatal("empty pool")
	}
	if pool[0].Class != winner {
		t.Fatalf("first candidate = %q, want the winning class %q", pool[0].Class, winner)
	}
}

// rankingJSON 把候选名排成一份 JSON 数组。
func rankingJSON(names []string) string {
	var b strings.Builder
	b.WriteString("[")
	for i, name := range names {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString("\"")
		b.WriteString(name)
		b.WriteString("\"")
	}
	b.WriteString("]")
	return b.String()
}
