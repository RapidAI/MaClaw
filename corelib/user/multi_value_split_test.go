package user

import (
	"testing"
)

// 多值维度的集合里，成员是**单个取值**（§19.72）。
//
// 模型一句「偏好语言: Go, Python」是**两条**取值。以前整串塞进去，画像里
// 就有一条叫「Go, Python」的取值 —— 之后再写「Python」会变成两条（同一件事
// 记了两遍），互斥档位也会被整串当成一档（§19.64）。
func TestBatchResultSplitsIntoSeparateValues(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)
	if applied := c.applyBatchResults("偏好语言: Go, Python"); applied != 2 {
		t.Fatalf("一行两个取值要落两条, got %d", applied)
	}
	p := m.GetProfile()
	if len(p.PreferredLanguages.Values) != 2 {
		t.Fatalf("expected two values, got %v", p.PreferredLanguages.Values)
	}
	if p.PreferredLanguages.Values[0] != "Go" || p.PreferredLanguages.Values[1] != "Python" {
		t.Fatalf("unexpected values: %v", p.PreferredLanguages.Values)
	}
}

// 之后再说一次「Python」不该多出一条 —— 整串那条已经不在画像里了。
func TestLaterValueDoesNotDuplicateTheCombinedOne(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)
	c.applyBatchResults("偏好语言: Go, Python")
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Python", normalizeEvidence("pattern")); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	p := m.GetProfile()
	if len(p.PreferredLanguages.Values) != 2 {
		t.Fatalf("the same thing must not be recorded twice, got %v", p.PreferredLanguages.Values)
	}
	// 集合里是两条**分开的**取值，不是一条「Go, Python」加一条「Python」。
	if p.PreferredLanguages.Values[0] != "Go" || p.PreferredLanguages.Values[1] != "Python" {
		t.Fatalf("unexpected values: %v", p.PreferredLanguages.Values)
	}
}

// 互斥档位按**单条**判：整串「上午、晚上」以前会被当成「上午」那一档
// （认档是按包含关系判的），于是再写「晚上」时判成换档 —— 整串被摘掉，
// 置信度砍半。拆开之后是同一条档位的加强，置信度只往上走。
func TestExclusiveTierIsJudgedPerValue(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)
	c.applyBatchResults("协作节奏: 上午、晚上")
	p := m.GetProfile()
	for _, v := range p.CollaborationRhythm.Values {
		if v == "上午、晚上" {
			t.Fatalf("the whole string must not become one value: %v", p.CollaborationRhythm.Values)
		}
	}
	before := p.CollaborationRhythm.Confidence
	c.applyBatchResults("协作节奏: 晚上")
	after := m.GetProfile().CollaborationRhythm.Confidence
	if after <= before {
		t.Fatalf("the same tier written again is reinforcement, confidence must not drop: before=%f after=%f", before, after)
	}
}

// 会话额度按**取值个数**算（§19.3）：一行两个取值占两份额度，不是一份。
func TestSessionBudgetCountsEachValue(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)
	c.applyBatchResults("偏好语言: Go, Python")
	c.applyBatchResults("偏好语言: Rust")
	c.applyBatchResults("偏好语言: Java")
	c.applyBatchResults("偏好语言: C++")
	if c.tryUpdate(DimensionPreferredLanguages, "Ruby", normalizeEvidence("llm")) {
		t.Fatal("the sixth value must not get into the profile")
	}
}

// 单值自由文本维度不拆：那是用户自己的话，拆开只取一半会把意思改窄。
func TestFreeTextSingleValueDimensionIsNotSplit(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)
	c.applyBatchResults("沟通方式: 简短、直接")
	p := m.GetProfile()
	if p.CommunicationStyle.Value != "简短、直接" {
		t.Fatalf("the user's own words must stay as they are, got %q", p.CommunicationStyle.Value)
	}
}

// '/' 不是分隔符：C/C++ 是一个语言名，劈成「C」和「C++」就是两条错结论。
func TestSlashIsNotASeparator(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)
	c.applyBatchResults("偏好语言: C/C++")
	p := m.GetProfile()
	if len(p.PreferredLanguages.Values) != 1 {
		t.Fatalf("C/C++ is one language, got %v", p.PreferredLanguages.Values)
	}
	if p.PreferredLanguages.Values[0] != "C/C++" {
		t.Fatalf("unexpected value: %v", p.PreferredLanguages.Values)
	}
}

// 工具纠正那条路（雷区）也是一条一条加：用户说「以后别用 PDF、PPT」
// 是两条雷区，不是一条叫「PDF、PPT」的雷区（雷区过滤按单条比对）。
func TestTabooCorrectionAddsOneTabooEach(t *testing.T) {
	m := newTestModel(t)
	if err := m.ApplyCorrection(DimensionTaboos, "PDF、PPT", normalizeEvidence("user")); err != nil {
		t.Fatalf("ApplyCorrection: %v", err)
	}
	p := m.GetProfile()
	if len(p.Taboos.Values) != 2 {
		t.Fatalf("expected two taboos, got %v", p.Taboos.Values)
	}
}

// 纠正那条路（用户亲口说的）同样一条一条落。
func TestCorrectDimensionSplitsUserValues(t *testing.T) {
	m := newTestModel(t)
	if err := m.CorrectDimension(DimensionPreferredLanguages, "Go、Python"); err != nil {
		t.Fatalf("CorrectDimension: %v", err)
	}
	p := m.GetProfile()
	if len(p.PreferredLanguages.Values) != 2 {
		t.Fatalf("expected two values, got %v", p.PreferredLanguages.Values)
	}
}

// 回流那条路与采集、纠正、合并同一把尺子（§19.65 定的「同一维度一个判据」）。
func TestRecordFeedbackSplitsIntoSeparateValues(t *testing.T) {
	m := newTestModel(t)
	if err := m.RecordFeedback(FeedbackDeliverableRewritten, DimensionDeliveryPreferences, "要 PDF、要 Excel"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	p := m.GetProfile()
	if len(p.DeliveryPreferences.Values) != 2 {
		t.Fatalf("expected two values, got %v", p.DeliveryPreferences.Values)
	}
}
