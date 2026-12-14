package user

// 雷区的**两条写入口**（关键词路与纠正路）取的是同一句话里的同一个对象 ——
// 两边各收拾一次，同一句「以后别用 Python 了」就落成「用 Python」与「Python」
// 两条，画像里**同一条禁令存了两遍**（额度 §19.3），两路记下的也不是同一个
// 结论（§19.65：同一维度只有一把尺子）。
//
// 后果不只是多一条：雷区是**永不过期**的硬过滤（TTL=0，§11.5），多一条就是
// 多一道永远撤不掉的过滤。

import "testing"

// 同一句话，两条写入口必须落成**同一条**。
func TestTheTwoWritePathsStoreTheSameBan(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	values := tabooValues(t, m)
	if len(values) != 1 {
		t.Fatalf("同一句禁令落了两条：%v", values)
	}
	if values[0] != "Python" {
		t.Fatalf("落库的取值 = %q, want %q", values[0], "Python")
	}
}

// 句末标点不是那件事的一部分 —— 两边都收拾掉。
func TestTheTrailingPunctuationIsNotPartOfTheBan(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python.")
	values := tabooValues(t, m)
	if len(values) != 1 || values[0] != "Python" {
		t.Fatalf("落库的取值 = %v, want [Python]", values)
	}
}

// 护栏：共用那把尺子不能把**正向**的纠正弄坏 ——「以后用 Go 写服务」还得认得出
// 偏好语言 Go。
func TestThePositiveCorrectionStillResolvesTheLanguage(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后用 Go 写服务")
	d, ok := ProfileDimension(m.GetProfile(), DimensionPreferredLanguages)
	if !ok || len(d.Values) != 1 || d.Values[0] != "Go" {
		t.Fatalf("偏好语言 = %v, want [Go]", d.Values)
	}
}
