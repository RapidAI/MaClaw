package user

// 互斥分组的语义（§12.2 / §2.4 第 3 条）：**同一组里的取值是同一档（互相加强）**，
// **不同组里的取值才互斥（换结论、置信度下降）**。
//
// 单值维度（技术水平）走 sameExclusiveGroup —— 那一半是对的。多值维度（协作节奏
// 是唯一带互斥组的多值维度）走 exclusiveConflict —— 那一半**判反了**：
// 同组当成矛盾（换值 + 置信度砍半），不同组当成补充（并集 + 置信度上升）。
//
// 两条后果用户都看得见：
//
//  1. 重复说同一档（「上午」再说「上午」）→ 置信度被砍半 —— 用户越重复，画像越不信；
//  2. 说了两档打架的（「上午」又说「晚上」）→ 两条都留着、置信度还往上走 ——
//     画像里出现互相打架的作息。
//
// 跨端合并走同一条判据，于是两台机器上打架的作息合并成「上午 | 晚上」。
//
// 另有一处口径漂移：文档写的协作节奏互斥分组是**四组**（上午 / 下午 / 晚上 / 周末），
// 代码里却有第五组「工作日」—— 而「工作日」是周末的**补集**，不是一档。

import (
	"path/filepath"
	"testing"
	"time"
)

// newExclusiveGroupModel 造一份本机画像。
func newExclusiveGroupModel(t *testing.T) *Model {
	t.Helper()
	m, err := NewModelForOwner(filepath.Join(t.TempDir(), "user_model.json"), DesktopOwnerID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m
}

func rhythmEvidence(observation string) Evidence {
	return Evidence{Observation: observation, Timestamp: time.Now(), Source: "pattern"}
}

// 同一档再说一次是**加强**，不是矛盾 —— 置信度不该被砍半。
func TestExclusiveGroupSameTierReinforcesInsteadOfConflicting(t *testing.T) {
	m := newExclusiveGroupModel(t)
	ev := rhythmEvidence("我上午处理")

	if err := m.UpdateDimension(DimensionCollaborationRhythm, "上午", ev); err != nil {
		t.Fatal(err)
	}
	before := m.GetProfile().CollaborationRhythm.Confidence
	if before <= 0 {
		t.Fatalf("confidence = %v, want > 0", before)
	}

	if err := m.UpdateDimension(DimensionCollaborationRhythm, "上午", ev); err != nil {
		t.Fatal(err)
	}
	dim := m.GetProfile().CollaborationRhythm
	if !dimensionContainsValue(dim, "上午") {
		t.Fatalf("the value was dropped: %#v", dim.Values)
	}
	if dim.Confidence < before {
		t.Fatalf("repeating the same tier halved the confidence: %v → %v", before, dim.Confidence)
	}
}

// 同一档的另一个说法（「上午」/「早上」）是补充 —— 两条都在，置信度往上走。
func TestExclusiveGroupSameTierVariantsCoexist(t *testing.T) {
	m := newExclusiveGroupModel(t)
	ev := rhythmEvidence("我上午处理")

	if err := m.UpdateDimension(DimensionCollaborationRhythm, "上午", ev); err != nil {
		t.Fatal(err)
	}
	if err := m.UpdateDimension(DimensionCollaborationRhythm, "早上", ev); err != nil {
		t.Fatal(err)
	}
	dim := m.GetProfile().CollaborationRhythm
	if !dimensionContainsValue(dim, "上午") || !dimensionContainsValue(dim, "早上") {
		t.Fatalf("same-tier values did not coexist: %#v", dim.Values)
	}
}

// 不同档（上午 vs 晚上）是**矛盾** —— 换结论，旧的那档不该还留着。
func TestExclusiveGroupDifferentTiersReplaceEachOther(t *testing.T) {
	m := newExclusiveGroupModel(t)
	ev := rhythmEvidence("我的作息")

	if err := m.UpdateDimension(DimensionCollaborationRhythm, "上午", ev); err != nil {
		t.Fatal(err)
	}
	before := m.GetProfile().CollaborationRhythm.Confidence
	if err := m.UpdateDimension(DimensionCollaborationRhythm, "晚上", ev); err != nil {
		t.Fatal(err)
	}
	dim := m.GetProfile().CollaborationRhythm
	if dimensionContainsValue(dim, "上午") {
		t.Fatalf("the contradicted tier is still there: %#v", dim.Values)
	}
	if !dimensionContainsValue(dim, "晚上") {
		t.Fatalf("the new tier is missing: %#v", dim.Values)
	}
	if dim.Confidence >= before {
		t.Fatalf("a contradiction did not lower the confidence: %v → %v", before, dim.Confidence)
	}
}

// 「工作日」不是一档 —— 它是周末的补集，与「晚上」兼容，两条都该留着。
func TestExclusiveGroupWorkdayIsNotATier(t *testing.T) {
	m := newExclusiveGroupModel(t)
	ev := rhythmEvidence("我的作息")

	if err := m.UpdateDimension(DimensionCollaborationRhythm, "晚上", ev); err != nil {
		t.Fatal(err)
	}
	if err := m.UpdateDimension(DimensionCollaborationRhythm, "工作日", ev); err != nil {
		t.Fatal(err)
	}
	dim := m.GetProfile().CollaborationRhythm
	if !dimensionContainsValue(dim, "晚上") || !dimensionContainsValue(dim, "工作日") {
		t.Fatalf("complementary values did not coexist: %#v", dim.Values)
	}
}

// 同一档有两个取值时，新的一档要把**整档**换掉 —— 只换掉一个还留着另一个，
// 画像里就还是有两档打架的作息。
func TestExclusiveGroupReplacesTheWholeTier(t *testing.T) {
	m := newExclusiveGroupModel(t)
	ev := rhythmEvidence("我的作息")
	for _, value := range []string{"上午", "早上"} {
		if err := m.UpdateDimension(DimensionCollaborationRhythm, value, ev); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.UpdateDimension(DimensionCollaborationRhythm, "晚上", ev); err != nil {
		t.Fatal(err)
	}
	dim := m.GetProfile().CollaborationRhythm
	if dimensionContainsValue(dim, "上午") || dimensionContainsValue(dim, "早上") {
		t.Fatalf("the old tier survived: %#v", dim.Values)
	}
	if !dimensionContainsValue(dim, "晚上") {
		t.Fatalf("the new tier is missing: %#v", dim.Values)
	}
}

// 跨端合并走同一条判据：两边打架的作息合并后**不该是两个都在**。
func TestExclusiveGroupMergeResolvesContradictingTiers(t *testing.T) {
	m := newExclusiveGroupModel(t)
	ev := rhythmEvidence("我的作息")
	if err := m.UpdateDimension(DimensionCollaborationRhythm, "上午", ev); err != nil {
		t.Fatal(err)
	}
	local := m.GetProfile().CollaborationRhythm

	incoming := Dimension{
		Value:      "晚上",
		Values:     []string{"晚上"},
		Confidence: local.Confidence,
		UpdatedAt:  local.UpdatedAt.Add(time.Minute),
	}
	if err := m.MergeDimension(DimensionCollaborationRhythm, incoming); err != nil {
		t.Fatal(err)
	}
	dim := m.GetProfile().CollaborationRhythm
	if dimensionContainsValue(dim, "上午") && dimensionContainsValue(dim, "晚上") {
		t.Fatalf("contradicting tiers merged into a union: %#v", dim.Values)
	}
}
