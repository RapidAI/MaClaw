package user

// 会话预算是「**取值个数**」，不是「写入次数」（§19.3、`maxValuesPerSession`）。
//
// 以前每次写入都 ++，于是「Go、Python、Go、Go、Python」把 5 个额度用光 ——
// 用户只是把同一件事说了三遍，第 3 个语言却永远记不上。

import (
	"testing"
	"time"
)

func TestCollectorSessionBudgetCountsDistinctValues(t *testing.T) {
	m := newTestModel(t)
	defer m.Close()
	c := NewCollector(m)
	ev := Evidence{Observation: "测试", Timestamp: time.Now(), Source: "pattern"}

	// 同一件事说了五遍：预算按取值个数算，重复说不该把额度吃光。
	for i := 0; i < 5; i++ {
		if !c.tryUpdate(DimensionPreferredLanguages, "Go", ev) {
			t.Fatalf("update %d was blocked", i)
		}
	}
	// 第 2 个取值要能记上（旧口径下这里已经被「说了五遍 Go」吃光了）。
	if !c.tryUpdate(DimensionPreferredLanguages, "Python", ev) {
		t.Fatal("the second value was blocked: repeating one value ate the session budget")
	}
	// 第 3 个也要。
	for _, value := range []string{"Rust", "Java", "C++"} {
		if !c.tryUpdate(DimensionPreferredLanguages, value, ev) {
			t.Fatalf("value %q was blocked", value)
		}
	}
	// 上限还在：第 6 个**不同的**取值要挡住。
	if c.tryUpdate(DimensionPreferredLanguages, "SQL", ev) {
		t.Fatal("the session budget did not cap the distinct values")
	}

	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if len(dim.Values) != 5 {
		t.Fatalf("values = %v, want five", dim.Values)
	}
}

// 会话结束要把预算清掉：下一轮会话重新从零算。
func TestCollectorSessionBudgetResetsWithTheSession(t *testing.T) {
	m := newTestModel(t)
	defer m.Close()
	c := NewCollector(m)
	ev := Evidence{Observation: "测试", Timestamp: time.Now(), Source: "pattern"}

	for i := 0; i < 5; i++ {
		if !c.tryUpdate(DimensionPreferredLanguages, "Go", ev) {
			t.Fatalf("update %d was blocked", i)
		}
	}
	c.ResetSession()
	if !c.tryUpdate(DimensionPreferredLanguages, "Python", ev) {
		t.Fatal("the budget did not reset with the session")
	}
}
