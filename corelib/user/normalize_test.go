package user

import (
	"testing"
	"time"
)

// normalizeEvidence 造一条证据，省得每处都写时间戳。
func normalizeEvidence(source string) Evidence {
	return Evidence{
		Observation: "test observation",
		Timestamp:   time.Now(),
		Source:      source,
	}
}

// LLM 批量抽取那条路：模型回「偏好语言: golang」，画像里要只有「Go」
// （§19.44）。
//
// 这一条是本轮的主钉子：批量路以前原样取值，关键词路存「Go」，于是
// 同一个人的画像里有两条。
func TestApplyBatchResultsNormalizesLanguageAlias(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)
	if applied := c.applyBatchResults("偏好语言: golang"); applied != 1 {
		t.Fatalf("expected 1 applied update, got %d", applied)
	}
	p := m.GetProfile()
	if p.PreferredLanguages.Value != "Go" {
		t.Errorf("expected 'Go', got %q", p.PreferredLanguages.Value)
	}
}

// 技术水平：中英两套说法指的是同一档，落库要落成同一个名字
// （§19.44：关键词路给 "senior"，LLM 路给「资深」）。
func TestApplyBatchResultsNormalizesLevelTier(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)
	if applied := c.applyBatchResults("技术水平: 资深"); applied != 1 {
		t.Fatalf("expected 1 applied update, got %d", applied)
	}
	p := m.GetProfile()
	if p.TechnicalLevel.Value != "senior" {
		t.Errorf("expected 'senior', got %q", p.TechnicalLevel.Value)
	}
}

// 同一件事说两次（一次 Go、一次 golang）不能变成两条取值。
func TestUpdateDimensionAliasDoesNotDuplicateValues(t *testing.T) {
	m := newTestModel(t)
	ev := normalizeEvidence("llm")
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Go", ev); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	if err := m.UpdateDimension(DimensionPreferredLanguages, "golang", ev); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	p := m.GetProfile()
	if len(p.PreferredLanguages.Values) != 1 {
		t.Fatalf("expected one value, got %v", p.PreferredLanguages.Values)
	}
	if p.PreferredLanguages.Values[0] != "Go" {
		t.Errorf("expected 'Go', got %v", p.PreferredLanguages.Values)
	}
}

// 工具落库那条路（纠正 / manage_user_model）：「vscode」存成「VS Code」。
func TestCorrectDimensionNormalizesToolAlias(t *testing.T) {
	m := newTestModel(t)
	if err := m.CorrectDimension(DimensionToolPreferences, "vscode"); err != nil {
		t.Fatalf("CorrectDimension: %v", err)
	}
	p := m.GetProfile()
	if p.ToolPreferences.Value != "VS Code" {
		t.Errorf("expected 'VS Code', got %q", p.ToolPreferences.Value)
	}
}

// 回流那条路也要归一：回流与采集写的是同一个维度，两条路写出来的
// 取值必须是同一个拼法。
func TestRecordFeedbackNormalizesValue(t *testing.T) {
	m := newTestModel(t)
	if err := m.RecordFeedback(FeedbackSuggestionAccepted, DimensionPreferredLanguages, "golang"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	p := m.GetProfile()
	if p.PreferredLanguages.Value != "Go" {
		t.Errorf("expected 'Go', got %q", p.PreferredLanguages.Value)
	}
}

// 跨端合并：对方推来的「golang」与本机的「Go」是同一个东西，不该
// 因为拼法不同并成两条、也不该当成值冲突砍置信度。
func TestMergeDimensionNormalizesBothSides(t *testing.T) {
	m := newTestModel(t)
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Go", normalizeEvidence("local")); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	incoming := Dimension{
		Value:      "golang",
		Values:     []string{"golang"},
		Confidence: 0.9,
		UpdatedAt:  time.Now().Add(time.Minute),
	}
	if err := m.MergeDimension(DimensionPreferredLanguages, incoming); err != nil {
		t.Fatalf("MergeDimension: %v", err)
	}
	p := m.GetProfile()
	if len(p.PreferredLanguages.Values) != 1 {
		t.Fatalf("expected one value, got %v", p.PreferredLanguages.Values)
	}
	if p.PreferredLanguages.Values[0] != "Go" {
		t.Errorf("expected 'Go', got %v", p.PreferredLanguages.Values)
	}
}

// 冷却与额度比的都是**存进去的那个值**：画像里存着「senior」时又说
// 「资深」，同一档，应该加强，而不是被当成新值挡在冷却外面。
func TestCollectorTryUpdateNormalizesBeforeCooldown(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)
	ev := normalizeEvidence("collector")
	if err := m.UpdateDimension(DimensionTechnicalLevel, "senior", ev); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	if !c.tryUpdate(DimensionTechnicalLevel, "资深", ev) {
		t.Fatal("same tier in another language must not be blocked by the cooldown")
	}
	p := m.GetProfile()
	if p.TechnicalLevel.Value != "senior" {
		t.Errorf("expected 'senior', got %q", p.TechnicalLevel.Value)
	}
	if p.TechnicalLevel.Confidence <= 0.5 {
		t.Errorf("expected reinforced confidence, got %f", p.TechnicalLevel.Confidence)
	}
}

// 自由文本维度不归一：那是用户自己的话，没有别名表可对。
//
// 取值里带「专家」是有意的：水平档位的归一认「专家」这一档，要是被
// 误用到自由文本维度上，这一条就会变红。
func TestFreeTextDimensionKeepsItsValue(t *testing.T) {
	m := newTestModel(t)
	if err := m.UpdateDimension(DimensionCommunicationStyle, "面向专家用户", normalizeEvidence("user")); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	p := m.GetProfile()
	if p.CommunicationStyle.Value != "面向专家用户" {
		t.Errorf("expected '面向专家用户', got %q", p.CommunicationStyle.Value)
	}
}

// 协作节奏不按互斥分组泛化：同一档的多个说法两条都要留
// （§19.64：「上午」与「早上」是同一档，两个都在）。
func TestCollaborationRhythmKeepsBothSpellings(t *testing.T) {
	meta, _ := DimensionMeta(DimensionCollaborationRhythm)
	if meta.kind != valueKindFree {
		t.Fatalf("collaboration rhythm must not be normalized, got kind %v", meta.kind)
	}
	m := newTestModel(t)
	ev := normalizeEvidence("user")
	if err := m.UpdateDimension(DimensionCollaborationRhythm, "上午", ev); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	if err := m.UpdateDimension(DimensionCollaborationRhythm, "早上", ev); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	p := m.GetProfile()
	if len(p.CollaborationRhythm.Values) != 2 {
		t.Fatalf("expected both spellings kept, got %v", p.CollaborationRhythm.Values)
	}
}
