package user

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// 维度级条数上限（§19.77）的钉子。
//
// 多值维度跨会话累积没有上限：每个会话最多 5 个取值（§19.3），会话之间不
// 加总，于是这一维可以一直长。上一轮（§19.76）把取值级时效铺好了 —— 僵尸
// 自己过期。但**条数本身**仍无上限：用户连着说二十种语言，画像里就还是二十
// 条，全进上下文。
//
// 这一轮的上限：
//
//   - 作用在**渲染面**（提示词、人层、推荐）：进上下文的最多几条；
//   - **库里一条都不删**（过期不等于删除，§15.3）：诊断面与工具查看看得到
//     全部，上云那份文档也带全部；
//   - **取最近提到的那些**（§19.76 的取值级时刻）—— 不是挡下用户刚说的；
//   - **用户明说的不设上限**：user_confirmed 与雷区少一条都可能出事。

// capTestValues 造一组取值（比上限多两条）与它们各自的时刻：越靠前越旧。
func capTestValues() ([]string, map[string]time.Time) {
	values := make([]string, 0, 12)
	times := make(map[string]time.Time, 12)
	now := time.Now()
	for i := 1; i <= 12; i++ {
		value := fmt.Sprintf("Lang%02d", i)
		values = append(values, value)
		times[value] = now.Add(-time.Duration(12-i) * 24 * time.Hour)
	}
	return values, times
}

// TestThePromptKeepsAtMostTheRecentValues：进上下文的最多上限那么多条，
// 且是**最近提到**的那些。
func TestThePromptKeepsAtMostTheRecentValues(t *testing.T) {
	m := newTestModel(t)
	values, times := capTestValues()
	if err := m.SetDimension(DimensionPreferredLanguages, Dimension{
		Value:          values[0],
		Values:         values,
		Confidence:     0.8,
		UpdatedAt:      time.Now(),
		ValueUpdatedAt: times,
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}

	prompt := m.FormatForPrompt()
	dropped := len(values) - maxPromptValues
	for _, value := range values[:dropped] {
		if strings.Contains(prompt, value) {
			t.Fatalf("prompt = %q, want no %s —— 最久没被提到的那几条不该进上下文", prompt, value)
		}
	}
	for _, value := range values[dropped:] {
		if !strings.Contains(prompt, value) {
			t.Fatalf("prompt = %q, want %s —— 最近提到的那些都要进上下文", prompt, value)
		}
	}
}

// TestTheCapDoesNotDeleteStoredValues：上限只管进上下文，库里一条都不删
// —— 过期不等于删除（§15.3），诊断面与工具查看仍看得到全部。
func TestTheCapDoesNotDeleteStoredValues(t *testing.T) {
	m := newTestModel(t)
	values, times := capTestValues()
	if err := m.SetDimension(DimensionPreferredLanguages, Dimension{
		Value:          values[0],
		Values:         values,
		Confidence:     0.8,
		UpdatedAt:      time.Now(),
		ValueUpdatedAt: times,
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}

	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if len(dim.Values) != len(values) {
		t.Fatalf("values = %d, want %d —— 上限只管进上下文，库里一条都不删", len(dim.Values), len(values))
	}
}

// TestTheCapNeverDropsConfirmedValues：用户亲口确认过的一条都不能少 ——
// 少一条就是「用户说过的那件事被悄悄忘了」。
func TestTheCapNeverDropsConfirmedValues(t *testing.T) {
	m := newTestModel(t)
	values, times := capTestValues()
	if err := m.SetDimension(DimensionPreferredLanguages, Dimension{
		Value:          values[0],
		Values:         values,
		Confidence:     0.9,
		UserConfirmed:  true,
		UpdatedAt:      time.Now(),
		ValueUpdatedAt: times,
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}

	prompt := m.FormatForPrompt()
	for _, value := range values {
		if !strings.Contains(prompt, value) {
			t.Fatalf("prompt = %q, want %s —— 用户确认过的不能被上限砍掉", prompt, value)
		}
	}
}

// TestTheCapNeverDropsTabooValues：雷区一条都不能少 —— 少一条，助手就可能
// 开始做用户明说别做的那件事。
func TestTheCapNeverDropsTabooValues(t *testing.T) {
	m := newTestModel(t)
	values, times := capTestValues()
	if err := m.SetDimension(DimensionTaboos, Dimension{
		Value:          values[0],
		Values:         values,
		Confidence:     0.9,
		UpdatedAt:      time.Now(),
		ValueUpdatedAt: times,
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}

	prompt := m.FormatForPrompt()
	for _, value := range values {
		if !strings.Contains(prompt, value) {
			t.Fatalf("prompt = %q, want %s —— 雷区不能被上限砍掉", prompt, value)
		}
	}
}

// TestTheCapKeepsTheOriginalOrder：上限只管条数，不改呈现 —— 提示词里的
// 取值仍是原来的顺序。
func TestTheCapKeepsTheOriginalOrder(t *testing.T) {
	m := newTestModel(t)
	values, times := capTestValues()
	if err := m.SetDimension(DimensionPreferredLanguages, Dimension{
		Value:          values[0],
		Values:         values,
		Confidence:     0.8,
		UpdatedAt:      time.Now(),
		ValueUpdatedAt: times,
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}

	prompt := m.FormatForPrompt()
	dropped := len(values) - maxPromptValues
	previous := -1
	for _, value := range values[dropped:] {
		index := strings.Index(prompt, value)
		if index < 0 {
			t.Fatalf("prompt = %q, want %s", prompt, value)
		}
		if index < previous {
			t.Fatalf("prompt = %q, want %s in the original order —— 上限不改呈现", prompt, value)
		}
		previous = index
	}
}

// TestTheHumanLayerKeepsAtMostTheRecentValues：人层面与提示词面**同一把尺子**
// （§19.65）—— 条数上限（§19.77）在人层面也要生效。
//
// 人层渲染进两处（主提示词的人层段、MBot 的 `user preferences:` 段），人层段有
// 字数预算 —— 上限不在人层面生效的话，一维二十条取值就把那一段撑爆了，
// 用户的画像把别的内容挤出去。
//
// 以前那五条钉子**只打提示词面**（`FormatForPrompt`）：人层面哪天改回直接读
// `dim.Values`，没有一条用例会红。
func TestTheHumanLayerKeepsAtMostTheRecentValues(t *testing.T) {
	m := newTestModel(t)
	values, times := capTestValues()
	if err := m.SetDimension(DimensionPreferredLanguages, Dimension{
		Value:          values[0],
		Values:         values,
		Confidence:     0.8,
		UpdatedAt:      time.Now(),
		ValueUpdatedAt: times,
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}

	layer := m.FormatHumanLayer()
	dropped := len(values) - maxPromptValues
	for _, value := range values[:dropped] {
		if strings.Contains(layer, value) {
			t.Fatalf("human layer = %q, want no %s —— 人层与提示词面同一把尺子，最久没被提到的那几条不该进上下文", layer, value)
		}
	}
	for _, value := range values[dropped:] {
		if !strings.Contains(layer, value) {
			t.Fatalf("human layer = %q, want %s —— 最近提到的那些都要进人层", layer, value)
		}
	}
}
