package user

// 雷区对象取的是「用户禁的那件事」，不是触发词后面那截碎片。
//
// 「以后那种报告就别再给我弄了」：用户禁的是**报告**，那件事在触发词
// **前面** —— 触发词后面只有「给我弄」。取错跨度时画像里落的是「给我弄」：
// 一条**永不过期的硬过滤**，却匹配不到任何候选文案 —— 用户明说的长期禁令
// 一条候选都挡不住（§11.5）。
//
// 取前面那段也不是「见前面就取」：猜错一次就是一条永不过期的硬过滤
// （§10.3「宁可漏、不可错」）。只认**指类名词短语**（那种 / 这种 / 这类 /
// 此类）—— 用户**指着**某一类东西说「别再弄了」，那才是被禁的那件事。

import "testing"

// tabooValues 取一份画像里的雷区取值。
func tabooValues(t *testing.T, m *Model) []string {
	t.Helper()
	dim, ok := ProfileDimension(m.GetProfile(), DimensionTaboos)
	if !ok {
		return nil
	}
	return dim.Values
}

// 用户禁的那件事在触发词**前面**时，取前面那件事。
func TestTheTabooObjectIsTheThingBeforeTheMarker(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后那种报告就别再给我弄了")
	values := tabooValues(t, m)
	found := false
	for _, v := range values {
		if v == "给我弄" {
			t.Fatalf("碎片被当成了雷区对象：%q（取值：%v）", v, values)
		}
		if v == "那种报告" {
			found = true
		}
	}
	if !found {
		t.Fatalf("触发词前面那件事没被记下来：%v", values)
	}
}

// 两边都取不到时，宁可**不写**：碎片既挡不住任何候选，又占掉会话额度
// （§19.3），画像里还多一条用户没说过的话。
func TestATabooFragmentIsNotStored(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后写代码就别再给我弄了")
	if values := tabooValues(t, m); len(values) != 0 {
		t.Fatalf("碎片被写进了画像：%v", values)
	}
}

// 取前面那段只认**指类名词短语**：前面是话题而不是对象时不取。
func TestTheTabooHeadNeedsAPointerToBeTaken(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后周报就别再发了")
	if values := tabooValues(t, m); len(values) != 0 {
		t.Fatalf("没有指类指示词也取了前面那段：%v", values)
	}
}

// 触发词本身不是那件事。
//
// 「以后别再」：用户没说是哪件事，只说了「别再」。把「别再」记成他禁的
// 那件事，是一条**用户没说过的话** —— 画像里多一条，还挡不住任何候选。
func TestTheMarkerItselfIsNotTheObject(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别再")
	if values := tabooValues(t, m); len(values) != 0 {
		t.Fatalf("触发词被当成了雷区对象：%v", values)
	}
	if got := extractTabooObject("以后别再", "别再"); got != "" {
		t.Fatalf("extractTabooObject = %q, want 空", got)
	}
}

// 纠正路是雷区的**另一条**写入口（§19.65）：它也得取触发词前面那件事。
//
// 关键词路会兜住同一条句子，所以只钉画像里的取值盖不住这一路 —— 这一条
// 直接盯纠正路自己的产出。
func TestTheCorrectionPathAlsoTakesTheThingBeforeTheMarker(t *testing.T) {
	corrections := DetectCorrections("以后那种报告就别再给我弄了")
	found := false
	for _, c := range corrections {
		if c.Dimension != DimensionTaboos {
			continue
		}
		if c.Value == "给我弄" {
			t.Fatalf("碎片被当成了雷区对象：%q", c.Value)
		}
		if c.Value == "那种报告" {
			found = true
		}
	}
	if !found {
		t.Fatalf("纠正路没取到触发词前面那件事：%+v", corrections)
	}
}

// 关键词路**自己**取对象：它与纠正路是两条写入口（§19.65），画像里看到的那
// 条取值可能来自纠正路 —— 盯住这条函数才咬得住关键词路自己的那条判据。
func TestTheKeywordPathTakesTheThingBeforeTheMarker(t *testing.T) {
	if got := extractTabooObject("以后那种报告就别再给我弄了", "别再"); got != "那种报告" {
		t.Fatalf("extractTabooObject = %q, want %q", got, "那种报告")
	}
	// 触发词后面有那件事时不动（原口径：存的是用户自己的话）。
	if got := extractTabooObject("以后别再生成 PDF 了", "别再"); got != "生成 PDF" {
		t.Fatalf("extractTabooObject = %q, want %q", got, "生成 PDF")
	}
}
