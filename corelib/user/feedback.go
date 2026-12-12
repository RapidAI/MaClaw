package user

import (
	"fmt"
	"strings"
	"time"
)

// FeedbackSignal is one kind of usage feedback (five kinds, §10.4 / D14).
type FeedbackSignal string

const (
	// FeedbackSuggestionAccepted — the user took one kind of suggestion.
	FeedbackSuggestionAccepted FeedbackSignal = "suggestion_accepted"
	// FeedbackSuggestionSkipped — the user skipped one kind of suggestion.
	FeedbackSuggestionSkipped FeedbackSignal = "suggestion_skipped"
	// FeedbackDeliverableRewritten — the user reworked a produced artifact.
	FeedbackDeliverableRewritten FeedbackSignal = "deliverable_rewritten"
	// FeedbackDirectCorrection — the user corrected the assistant outright.
	FeedbackDirectCorrection FeedbackSignal = "direct_correction"
	// FeedbackCompletionPattern — one kind of work kept finishing the same way.
	FeedbackCompletionPattern FeedbackSignal = "completion_pattern"
)

// FeedbackConfidenceGain is how much one feedback entry moves the confidence.
//
// 一条跳过只是 +0.1（D15）：回流是**证据**，不是结论 —— 连续多次同一方向
// 才会升成结论。
const FeedbackConfidenceGain = 0.1

// FeedbackDimension maps a feedback signal to the dimension it feeds.
// The empty string means the caller has to name the dimension.
func FeedbackDimension(signal FeedbackSignal) string {
	switch signal {
	case FeedbackSuggestionAccepted, FeedbackSuggestionSkipped, FeedbackCompletionPattern:
		return DimensionWorkPatterns
	case FeedbackDeliverableRewritten:
		return DimensionDeliveryPreferences
	case FeedbackDirectCorrection:
		return ""
	default:
		return ""
	}
}

// FeedbackAppliesValue says whether this signal may change the dimension value.
//
// 跳过**不改值**（D15）：一条跳过不是雷区，也不是结论。
func FeedbackAppliesValue(signal FeedbackSignal) bool {
	return signal != FeedbackSuggestionSkipped
}

// RecordFeedback writes one feedback signal into the profile.
//
// 回流只写证据不写结论（§10.4）：置信度 +0.1，不改已有结论；
// 用户显式纠正的永远是 user_confirmed（§2.4）。
func (m *Model) RecordFeedback(signal FeedbackSignal, dimension string, value string) error {
	canonical := CanonicalDimensionName(dimension)
	if canonical == "" {
		canonical = FeedbackDimension(signal)
	}
	if canonical == "" {
		return fmt.Errorf("feedback signal %s needs an explicit dimension", signal)
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return fmt.Errorf("feedback signal %s needs a value", signal)
	}
	// 归一（§19.44）：回流这条路的取值也按维度种类归一 —— 回流与采集写的是
	// 同一个维度，两条路写出来的取值必须是同一个拼法。
	value = normalizeProfileValue(canonical, value)
	evidence := Evidence{
		Observation: fmt.Sprintf("feedback %s: %s", signal, value),
		Timestamp:   time.Now(),
		Source:      "feedback",
	}
	if signal == FeedbackDirectCorrection {
		// 用户直接纠正 —— user_confirmed，永不被自动推断覆盖。
		//
		// 走 ApplyCorrection 而不是 CorrectDimension：雷区是**多值**维度，一条
		// 一条加（§2.4 规矩二的例外）。CorrectDimension 对多值维度是整体替换
		// —— 用户说过「别用 PDF」，这里再补一条「别再搞竞品分析」，前一条当场
		// 没了。工具那条路（manage_user_model correct）已经绕开了这个坑，
		// 两扇「直接纠正」的门必须是同一套语义。
		return m.ApplyCorrection(canonical, value, evidence)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	dim := m.getDimension(canonical)
	if dim == nil {
		return fmt.Errorf("unknown dimension: %s", canonical)
	}
	if dim.UserConfirmed {
		// 用户确认过的维度只补证据，不动结论。
		dim.Evidence = trimEvidence(append(dim.Evidence, evidence))
		return nil
	}
	if !FeedbackAppliesValue(signal) {
		// 跳过不改值，但证据照样多了一条：置信度 +0.1（D15）。
		dim.Evidence = trimEvidence(append(dim.Evidence, evidence))
		dim.Confidence = dim.Confidence + FeedbackConfidenceGain
		if dim.Confidence > 1 {
			dim.Confidence = 1
		}
		dim.UpdatedAt = time.Now()
		return nil
	}
	meta, _ := DimensionMeta(canonical)
	if meta.Multi {
		// 按「有效取值」算：老画像（从旧 JSON 导入的）多值维度只有 Value、
		// Values 是空的。直接拿 dim.Values 合并的话，那份 Value 就被丢掉
		// —— 用户以前说的那条当场没了（UpdateDimension / MergeDimension
		// 上都已经绕开这个坑，回流这条路以前漏了）。
		existing := dimensionValueSet(*dim)
		// 一条取值就是一条（§19.72）：回流这条路的取值也按同一把尺子拆开
		// —— 与采集、纠正、合并同一套判据（§19.65 定的「同一维度一个判据」）。
		landed := false
		for _, part := range splitProfileValue(canonical, value) {
			if index, conflict := exclusiveConflict(existing, part, meta.ExclusiveGroups); conflict {
				// 互斥的那一档撞上了：换结论 + 降置信度（§19.65）。
				//
				// 这一条以前漏了：回流这条路只并集、不认互斥分组，而采集
				// （UpdateDimension）与合并（MergeDimension）两处都认。于是同一
				// 维度有三个写法、两种判据 —— 同一条信号从采集那条路进来会换
				// 结论，从回流这条路进来却把两档同时留着。
				//
				// **整档一起换**（§19.64）：「上午」与「早上」是同一档，两个都在。
				// 只换掉一个的话，剩下的那个与新值仍然打架 —— 画像里就还是有
				// 两档作息。
				tier := exclusiveGroupIndex(existing[index], meta.ExclusiveGroups)
				existing = sortValues(append(dropExclusiveTier(existing, tier, meta.ExclusiveGroups), part))
				dim.Confidence = dim.Confidence * 0.5
				landed = true
				continue
			}
			// 维度级上限（§19.75）：自动推断加进来的新取值，维度满了就不进。
			if dimensionCapBlocks(existing, part, meta) {
				continue
			}
			// 补充：并入取值集合，置信度往上走一点。
			existing = sortValues(mergeValues(existing, part))
			dim.Confidence = dim.Confidence + FeedbackConfidenceGain
			landed = true
		}
		if !landed {
			// 一条都没进来（上限挡掉了，§19.75）：证据也不记 —— 记一条
			// 「用户接受过 X」而画像里没有 X，逐条核对时看着像画像坏了。
			// 这一维也不动：置信度、时间戳、删除标记、过期标记全都不动。
			return nil
		}
		dim.Values = existing
		dim.Value = primaryValue(dim.Values)
	} else {
		// 单值维度：值只有一个，新旧不同就是**矛盾**，不是「补充」。
		//
		// 以前这里是 `else if dim.Value == ""` —— 第一次写下之后，
		// 后面每一次回流的新值都被**静默丢掉**，而置信度照旧往上走：
		// 画像说的与用户后来的行为对不上，置信度却比事实更自信。
		// §2.4 的规矩三：矛盾要降置信度，不要静默改写。
		switch {
		case dim.Value == "":
			dim.Value = value
			dim.Confidence = dim.Confidence + FeedbackConfidenceGain
		case dim.Value == value || sameExclusiveGroup(dim.Value, value, meta.ExclusiveGroups):
			// 同一方向：加强，值不变。
			dim.Confidence = dim.Confidence + FeedbackConfidenceGain
		default:
			// 矛盾：换值、降置信度。那 0.1 不加 —— 矛盾不是
			// 「又一条同方向的证据」。
			dim.Value = value
			dim.Confidence = dim.Confidence * 0.5
		}
	}
	// 证据在**值落进去之后**才记：值被上限挡掉时这一维什么都没变，记一条
	// 「用户接受过 X」而画像里没有 X，逐条核对时看着像画像坏了（§19.75）。
	dim.Evidence = trimEvidence(append(dim.Evidence, evidence))
	// 重新有值的写入要**撤掉删除标记与过期标记**：
	//
	//   - 删除标记（§4.5）：「有值」与「删过」**互斥** —— 用户删过这一
	//     维，后来又有了新值，那条删除记录就不该再带着（不然跨端会把
	//     这条值当「已删除」丢掉：用户刚产生的反馈跨端静默失效）。
	//   - 过期标记（§15.3）：这一维刚有了新证据，不再是过期那条 ——
	//     不撤的话，过期维度上的回流值永远不进提示词，而且**取决于
	//     进程重启过没有**（重启时 ExpireStale 写下标记，没重启时
	//     标记还是空的）。
	//
	// UpdateDimension 与 CorrectDimension 每次写入都做这两件事，
	// 回流这条路以前一件都没做（§19.69）。
	dim.ClearedAt = nil
	dim.ExpiredAt = nil
	if dim.Confidence > 1 {
		dim.Confidence = 1
	}
	dim.UpdatedAt = time.Now()
	return nil
}
