package user

// 「每次都」= 总是，是**长期立场** —— 但它常常夹在触发词与那件事**中间**。
//
// 「不要每次都写测试」有两处坏：
//
//  1. 立场表不认「每次」→ 整句被跳过 → 用户明说的长期禁令**一条都没记**；
//  2. 就算立场成立，对象会变成「每次都写测试」—— 候选文案写的是「补充单元
//     测试」「单元测试覆盖率」，「每次都写测试」一条都匹配不上（§11.5：雷区
//     是**硬过滤**，挡不住就等于没记）。
//
// 修法：立场词认「每次」，折词那把尺子把它从对象两头剥掉（中文在前、
// 英文在后："don't write tests every time"）。

import "testing"

// 「每次都」是长期立场 —— 这句话要能记成雷区。
func TestEveryTimeIsAStandingScope(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("不要每次都写测试")
	if len(tabooValues(t, m)) == 0 {
		t.Fatalf("「每次都」= 总是，是长期立场，却什么都没记")
	}
}

// 立场词不是那件事的一部分：折出来得是「测试」，不是「每次都写测试」。
func TestTheEveryTimeScopeIsNotPartOfTheThing(t *testing.T) {
	if got := TabooObjectKeyword("每次都写测试"); got != "测试" {
		t.Fatalf("TabooObjectKeyword = %q, want %q", got, "测试")
	}
}

// 两句话说的是同一件事，折出来的词必须一样（§19.65：同一条结论不能看
// 它从哪条路进来）。
func TestTheEveryTimeObjectFoldsLikeThePlainOne(t *testing.T) {
	every, c1 := newNegationTestCollector(t)
	c1.Analyze("不要每次都写测试")
	plain, c2 := newNegationTestCollector(t)
	c2.Analyze("以后不要写测试")
	everyValues := tabooValues(t, every)
	plainValues := tabooValues(t, plain)
	// 两句都要**记下来了**：只记一句的话，「折出来一样」根本无从比起 ——
	// 那句没记的时候，折出来的词当然只剩一个。
	if len(everyValues) == 0 || len(plainValues) == 0 {
		t.Fatalf("有一句没记成雷区：「不要每次都写测试」=%v，「以后不要写测试」=%v",
			everyValues, plainValues)
	}
	keywords := map[string]bool{}
	for _, v := range everyValues {
		keywords[TabooObjectKeyword(v)] = true
	}
	for _, v := range plainValues {
		keywords[TabooObjectKeyword(v)] = true
	}
	if len(keywords) != 1 {
		t.Fatalf("两句话折出了不同的词：%v", keywords)
	}
	if !keywords["测试"] {
		t.Fatalf("折出来的词里没有「测试」：%v", keywords)
	}
}

// 护栏：立场表加词不能把**一次性吐槽**捞进来 —— 「这次」与「每次」是两个字。
func TestAOneOffComplaintIsStillNotATaboo(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("这次先别写测试")
	if values := tabooValues(t, m); len(values) != 0 {
		t.Fatalf("一次性的吐槽被记成了雷区：%v", values)
	}
}

// 触发词**前面**那段也一样要认「每次」—— 两处共用一份词表（§19.65）。
func TestTheHeadAlsoTakesTheEveryTimeScope(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("每次那种报告就别再给我弄了")
	found := false
	for _, v := range tabooValues(t, m) {
		if v == "那种报告" {
			found = true
		}
	}
	if !found {
		t.Fatalf("触发词前面那件事没被认出来：%v", tabooValues(t, m))
	}
}
