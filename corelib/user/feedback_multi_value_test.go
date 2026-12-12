package user

import "testing"

// 回流信号落在**多值**维度上时，撞上互斥分组就要换结论（§19.65）。
//
// 这一条以前漏了：回流那条路只并集、不认互斥分组，而采集
// （UpdateDimension）与合并（MergeDimension）两处都认。于是同一维度有三个
// 写法、两种判据 —— 用户在采集那条路说了「晚上」，画像换了结论；同一条信号
// 从回流那条路进来，却把「上午」并进来，两档作息同时留着。
//
// 判据照 §12.2 / §19.64：**互斥 = 不同档**。同组（同档）互相加强、两条都在；
// 不同组才换结论；任何一组之外的取值跟谁都不互斥。

// 换档：回流说「晚上」，画像里不该还留着「上午」。
func TestRecordFeedbackSwapsTheTierAMultiValueSignalContradicts(t *testing.T) {
	m := newTestModel(t)
	defer m.Close()

	if err := m.RecordFeedback(FeedbackSuggestionAccepted, DimensionCollaborationRhythm, "上午"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionCollaborationRhythm)
	first := dim.Confidence
	if first <= 0 {
		t.Fatalf("confidence = %f, want > 0", first)
	}

	// 换档了：这条信号说的是「晚上」，不是「上午」。
	if err := m.RecordFeedback(FeedbackSuggestionAccepted, DimensionCollaborationRhythm, "晚上"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ = m.DimensionSnapshot(DimensionCollaborationRhythm)
	if len(dim.Values) != 1 || dim.Values[0] != "晚上" {
		t.Fatalf("values = %v, want only [晚上] —— 互斥的那一档要换掉", dim.Values)
	}
	if dim.Confidence >= first {
		t.Fatalf("confidence = %f, want < %f —— 换结论要降置信度", dim.Confidence, first)
	}
}

// 整档一起换：同一档可能不止一个取值（「上午」与「早上」是一档，两个都在）。
//
// 只换掉一个的话，剩下的那个与新值仍然打架 —— 画像里就还是有两档作息
// （§19.64）。这一条是上面那条的护栏：换结论时要换**整档**。
func TestRecordFeedbackDropsTheWholeTierAMultiValueSignalContradicts(t *testing.T) {
	m := newTestModel(t)
	defer m.Close()

	// 采集那条路先学到同一档的两个说法。
	for _, value := range []string{"上午", "早上"} {
		if err := m.UpdateDimension(DimensionCollaborationRhythm, value, Evidence{
			Observation: "用户说过 " + value,
		}); err != nil {
			t.Fatalf("UpdateDimension(%s): %v", value, err)
		}
	}
	dim, _ := m.DimensionSnapshot(DimensionCollaborationRhythm)
	if len(dim.Values) != 2 {
		t.Fatalf("values = %v, want two values in the same tier", dim.Values)
	}

	if err := m.RecordFeedback(FeedbackSuggestionAccepted, DimensionCollaborationRhythm, "晚上"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ = m.DimensionSnapshot(DimensionCollaborationRhythm)
	if len(dim.Values) != 1 || dim.Values[0] != "晚上" {
		t.Fatalf("values = %v, want only [晚上] —— 同一档要整档让位", dim.Values)
	}
}

// 同档加强：回流说「早上」，而画像里已经是「上午」—— 同一档，两条都在，
// 置信度往上走。
//
// 这一条是护栏：把「换结论」判据掰过来以后，不能把同档也当成矛盾换掉 ——
// 那样重复说同一件事就会把画像里的取值清掉（§19.64：同组=同一档互相加强）。
func TestRecordFeedbackKeepsBothValuesOfTheSameTier(t *testing.T) {
	m := newTestModel(t)
	defer m.Close()

	if err := m.RecordFeedback(FeedbackSuggestionAccepted, DimensionCollaborationRhythm, "上午"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionCollaborationRhythm)
	first := dim.Confidence

	if err := m.RecordFeedback(FeedbackSuggestionAccepted, DimensionCollaborationRhythm, "早上"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ = m.DimensionSnapshot(DimensionCollaborationRhythm)
	if len(dim.Values) != 2 {
		t.Fatalf("values = %v, want both 上午 and 早上 —— 同档要互相加强", dim.Values)
	}
	if dim.Confidence <= first {
		t.Fatalf("confidence = %f, want > %f —— 同档要加强", dim.Confidence, first)
	}
}

// 任何一组之外的取值跟谁都不互斥：「工作日」说不出是哪一档，它是补充。
//
// 这一条也是护栏：换结论的判据不能收得太宽 —— 说不出档位的取值要是也被
// 当成矛盾换掉，用户随口一句「工作日忙」就把整个作息清空了（§19.64）。
func TestRecordFeedbackKeepsAValueOutsideEveryExclusiveGroup(t *testing.T) {
	m := newTestModel(t)
	defer m.Close()

	if err := m.RecordFeedback(FeedbackSuggestionAccepted, DimensionCollaborationRhythm, "上午"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionCollaborationRhythm)
	first := dim.Confidence

	if err := m.RecordFeedback(FeedbackSuggestionAccepted, DimensionCollaborationRhythm, "工作日"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ = m.DimensionSnapshot(DimensionCollaborationRhythm)
	if len(dim.Values) != 2 {
		t.Fatalf("values = %v, want both 上午 and 工作日 —— 组外取值不是矛盾", dim.Values)
	}
	if dim.Confidence <= first {
		t.Fatalf("confidence = %f, want > %f —— 补充要加强", dim.Confidence, first)
	}
}

// 没有互斥分组的值维度照旧并集：交付偏好是「要 Excel」与「要 PPT」，
// 两条都要记着。
//
// 这一条是护栏：换结论的判据只对**有互斥分组**的维度生效，没有分组的维度
// 要是也被当成矛盾换掉，用户说过的东西会一条条互相顶掉（§12.2：多值维度
// 取并集）。
func TestRecordFeedbackUnionsAMultiValueDimensionWithoutExclusiveGroups(t *testing.T) {
	m := newTestModel(t)
	defer m.Close()

	if err := m.RecordFeedback(FeedbackDeliverableRewritten, DimensionDeliveryPreferences, "要 Excel"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionDeliveryPreferences)
	first := dim.Confidence

	if err := m.RecordFeedback(FeedbackDeliverableRewritten, DimensionDeliveryPreferences, "要 PPT"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ = m.DimensionSnapshot(DimensionDeliveryPreferences)
	if len(dim.Values) != 2 {
		t.Fatalf("values = %v, want both —— 没有互斥分组的维度要并集", dim.Values)
	}
	if dim.Confidence <= first {
		t.Fatalf("confidence = %f, want > %f —— 补充要加强", dim.Confidence, first)
	}
}
