package guiapp

// 协作节奏有**两张表**：维度表里的互斥分组（决定「换结论还是并入」）与认档表
// （决定排期句的钟点）。两张表必须是**同一份**关键词 —— 漂移过一次
// （§19.64）：维度表多出「工作日」这一档（认档表不认），认档表有「下班后」
// （维度表不认）。
//
// 漂移的后果是「认得出的档位」与「判得了互斥的档位」对不上：认档表把
// 「下班后」当晚上，维度表却当它不属于任何档 —— 于是一条「下班后」跟
// 「上午」在画像里可以同时成立。

import (
	"sort"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestProfileRhythmSlotsUseTheDimensionGroups(t *testing.T) {
	groups := user.DimensionExclusiveGroups(user.DimensionCollaborationRhythm)
	if len(groups) == 0 {
		t.Fatal("the rhythm dimension has no exclusive groups")
	}
	if len(groups) != len(bubaoProfileRhythmSlots) {
		t.Fatalf("the slot table has %d slots but the dimension table has %d groups: %v",
			len(bubaoProfileRhythmSlots), len(groups), groups)
	}
	normalize := func(values []string) string {
		out := append([]string(nil), values...)
		sort.Strings(out)
		return strings.Join(out, "|")
	}
	known := map[string]bool{}
	for _, group := range groups {
		known[normalize(group)] = true
	}
	for _, slot := range bubaoProfileRhythmSlots {
		if !known[normalize(slot.keywords)] {
			t.Fatalf("the slot %q does not match any dimension group: %v", slot.prefix, slot.keywords)
		}
	}
}
