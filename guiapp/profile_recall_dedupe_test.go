package guiapp

// 召回阶段要「去重、按项目归类」（§11.4）：同一个项目在候选池里只能有一条。
//
// 以前五类各自挑项目，而 `visible-result` 与 `recent-visible` 对任何项目都
// 成立 —— 同一个项目进了池子两次（两个 id、两句文案）：排序器要为同一件事
// 付两次 id，池子 20 个名额里只有 12-14 个不同项目就是这么来的；而模型若把
// 同一个项目只写一次 → 长度对不上 → **整份排序作废**（§11.6）：排序这一层
// 等于没跑，还白花一次模型调用。

import "testing"

// 同一个项目在池子里只能有一条。
func TestProfileRecallPutsEachProjectInThePoolOnce(t *testing.T) {
	profile := stage4Profile()
	facts := bubaoProfileHumanFacts{Goals: []string{"报表工具"}}
	pool := bubaoProfileRecallCandidates(profile, facts, "")
	if len(pool) == 0 {
		t.Fatal("empty pool")
	}
	counts := map[string]int{}
	for _, candidate := range pool {
		counts[candidate.ProjectPath]++
	}
	for path, count := range counts {
		if count > 1 {
			t.Fatalf("project %q is in the pool %d times: %+v", path, count, pool)
		}
	}
}

// 池子里的 id 数必须等于不同项目的数：模型把每个项目排一次就是一份完整的
// 排序，不会因为「同一件事排了两遍」被判成漏排（§11.6）。
func TestProfileRecallPoolHasOneIdPerProject(t *testing.T) {
	profile := stage4Profile()
	facts := bubaoProfileHumanFacts{Goals: []string{"报表工具"}}
	pool := bubaoProfileRecallCandidates(profile, facts, "")
	projects := map[string]bool{}
	for _, candidate := range pool {
		projects[candidate.ProjectPath] = true
	}
	if len(pool) != len(projects) {
		t.Fatalf("pool = %d candidates for %d distinct projects", len(pool), len(projects))
	}
}

// 机层归类跟人层是同一把尺子：同一个项目的机层候选与人层候选必须落在同一类，
// 两条才会并成一条（bubaoProfileMergeDuplicateCandidates）。
func TestProfileRecallClassifiesProjectsLikeTheHumanLayer(t *testing.T) {
	profile := stage4Profile()
	facts := bubaoProfileHumanFacts{Goals: []string{"报表工具"}}
	pool := bubaoProfileRecallCandidates(profile, facts, "")
	for _, candidate := range pool {
		var project BubaoProfileProject
		found := false
		for _, item := range profile.Projects {
			if item.Path == candidate.ProjectPath {
				project = item
				found = true
				break
			}
		}
		if !found {
			continue
		}
		if want := bubaoProfileClassForProject(project, profile); candidate.Class != want {
			t.Fatalf("candidate %q is in class %q, want %q", candidate.Key, candidate.Class, want)
		}
	}
}
