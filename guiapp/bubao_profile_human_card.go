package guiapp

// 人层渲染成「卡」（§9.3 路径三 / D6 的 F1「卡 = 人层渲染 + 机层现算」）。
//
// 两套画像其实可以共用同一份底层数据，只是渲染成两种样子：人层维度是
// **唯一真相源**，M8 的习惯改成从人层维度渲染出来的，而不是自己另算一套。
// 用户看到的卡与提示词里的「办事偏好」说的是同一件事，不会打架（§9.2）；
// 人层每一条改进，卡立刻就受益 —— 不用改两处。
//
// 机层特有的内容（项目名、目录、活跃度、冷掉清单）仍然现算：两条线合成
// 一张卡，不是「全从人层渲染」（§9.4）。
//
// 四条硬约束：
//
//   - **只认系统自己写下的那几句模式级措辞**（§19.35 沉淀的、§19.38 回流
//     写的）。用户自己写的偏好（「先跑通」）不进这里 —— 那一条走 §9.3 路径
//     二（换动词）：卡上的习惯说的是「这个人怎么干活」，不是「他要多简短」。
//   - **顶掉对应的那一行**：同一件事卡上不能说两遍。
//   - **机层的观测行与倾向行一个字不动**：它们点名类型、点名项目、说计数，
//     那是机层内容（§9.4）；倾向行更是守门层**依据母题**的来处（
//     `bubaoProfileBasisMotifs`）—— 动它，模型写的「因为要做定时任务」
//     这类依据就接不上，建议会被悄悄丢掉（§9.6「四道守门一条没变」）。
//   - **总开关罩住这一层**（§18.1）：shadow / off 下画像**不影响推荐** ——
//     那时人层那部分一个字都不进来，卡与今天逐字一致。

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 产出是什么形状：机层与 人层各有一套说法。
const (
	bubaoProfileShapeDocs = "docs"
	bubaoProfileShapeCode = "code"
)

// bubaoProfileHumanShapeLines 是人层「交付偏好」里能渲染成卡上那一条
// 「产出是什么形状」的结论。
//
// 两句都是现成的：人层那句是 §19.35 沉淀的固定措辞，卡上那句是机层算出来
// 的那一句 —— 同一件事，两种声音。
var bubaoProfileHumanShapeLines = []struct {
	// value 是人层里的原话。
	value string
	// shape 是它说的是哪一种形状。
	shape string
	// text 是渲染到卡上的那句话。
	text string
}{
	{value: "产出清一色是文档", shape: bubaoProfileShapeDocs, text: "你的产出清一色是文档"},
	{value: "产出以工程件为主", shape: bubaoProfileShapeCode, text: "你的产出以工程件为主"},
}

// bubaoProfileHumanWorkLines 是人层「办事偏好」里能渲染成卡上那一行的结论。
//
// 每一句都是**模式级**的（脱名的）：说的是「这个人怎么干活」，跨端可用。
// prefix 是机层那一句的开头 —— 顶掉的是它。
var bubaoProfileHumanWorkLines = []struct {
	value  string
	prefix string
	text   string
}{
	{value: "反复做的同类活适合交出去", prefix: "你反复在做同一类活", text: "反复做的同类活适合交出去"},
	{value: "开工多于收尾，先把手头开了的收掉", prefix: "这几个项目里只有", text: "开工多于收尾，先把手头开了的收掉"},
}

// bubaoProfileDropStaleRepeatWorkPatterns 去掉旧沉淀留下来的「反复做的同类活」结论。
func bubaoProfileDropStaleRepeatWorkPatterns(values []string) []string {
	if len(values) == 0 {
		return values
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if strings.TrimSpace(value) == "反复做的同类活适合交出去" {
			continue
		}
		out = append(out, value)
	}
	return out
}

// bubaoProfileDropStaleRepeatWorkSummary 从人层渲染摘要（「维度：值1、值2 | …」）
// 里同样去掉旧沉淀值：排序器 query 与摘要 digest 用的都是这段文字，只过滤
// 结构化取值不够。
func bubaoProfileDropStaleRepeatWorkSummary(summary string) string {
	if summary == "" || !strings.Contains(summary, "反复做的同类活适合交出去") {
		return summary
	}
	parts := strings.Split(summary, " | ")
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		at := strings.Index(part, "：")
		if at < 0 {
			if strings.TrimSpace(part) != "反复做的同类活适合交出去" {
				kept = append(kept, part)
			}
			continue
		}
		label := part[:at]
		values := bubaoProfileDropStaleRepeatWorkPatterns(strings.Split(part[at+len("："):], "、"))
		clean := make([]string, 0, len(values))
		for _, value := range values {
			if value = strings.TrimSpace(value); value != "" {
				clean = append(clean, value)
			}
		}
		if len(clean) == 0 {
			continue
		}
		kept = append(kept, label+"："+strings.Join(clean, "、"))
	}
	return strings.Join(kept, " | ")
}

// bubaoProfileHumanValuePresent 说人层的这一维里有没有这句话。
//
// 比的是**逐字相同**：人层的取值是结论本身（「产出清一色是文档」），不是
// 关键词命中出来的那种碎片（「PDF」）—— 碎片不进卡。
func bubaoProfileHumanValuePresent(values []string, want string) bool {
	want = strings.TrimSpace(want)
	if want == "" {
		return false
	}
	for _, value := range values {
		if strings.TrimSpace(value) == want {
			return true
		}
	}
	return false
}

// bubaoProfileHumanCardHabits 把人层渲染的结论合进机层的习惯行。
//
// 人层维度是唯一真相源（§9.3 路径三）：人层有对应结论时，卡上那一条说人层
// 的话 —— 同一件事卡上不能说两遍，所以是**顶掉**机层那一行。
func bubaoProfileHumanCardHabits(facts bubaoProfileHumanFacts, habits []string) []string {
	out := bubaoProfileHumanShapeHabit(facts, habits)
	return bubaoProfileHumanWorkHabit(facts, out)
}

// bubaoProfileHumanShapeHabit 渲染人层「交付偏好」里的产出形态结论。
//
// 机层那条说的是**这台机器最近这些项目**的产出形状，人层那条是**这个人**
// 的（跨端）。两条说的不是一件事时：**机层那条留着**（本机的证据更新鲜），
// 人层那条不上卡 —— 卡上不能出现两句互相打架的话。
//
// 机层没有那一条（产出是混的）时，人层那条**补进去**：换个机器，本机还没
// 攒够证据，人层那条跨端结论照样该在卡上。
func bubaoProfileHumanShapeHabit(facts bubaoProfileHumanFacts, habits []string) []string {
	humanShape := ""
	humanText := ""
	for _, line := range bubaoProfileHumanShapeLines {
		if !bubaoProfileHumanValuePresent(facts.Delivery, line.value) {
			continue
		}
		if humanShape != "" {
			// 人层自己两条都写着（多值维度）：说不清是哪一条，不渲染。
			return habits
		}
		humanShape = line.shape
		humanText = line.text
	}
	if humanShape == "" {
		return habits
	}
	machineShape := ""
	for _, habit := range habits {
		switch {
		case strings.HasPrefix(habit, "你的产出清一色是文档"):
			machineShape = bubaoProfileShapeDocs
		case strings.HasPrefix(habit, "你的产出都是工程件"):
			machineShape = bubaoProfileShapeCode
		}
	}
	if machineShape != "" && machineShape != humanShape {
		// 两边说的不是一回事：本机最近这些项目的证据更新鲜，留机层那句。
		return habits
	}
	return bubaoProfileReplaceHabit(habits, humanText, []string{
		"你的产出清一色是文档",
		"你的产出都是工程件",
	})
}

// bubaoProfileHumanWorkHabit 渲染人层「办事偏好」里的模式结论。
//
// 顶掉机层那两句**观测**（同一类活反复出现 / 开工多于收尾）：人层那句是
// 脱名的（没有类型名、没有计数），机层特有的内容还在事实表里（§9.4）。
//
// 人层「办事偏好」里那几句**回流措辞**（「先把手上这些收尾」等）不进这里：
// 那是「该干什么」，机层那句倾向说的就是这件事 —— 换掉它等于把倾向行拆了
// （守门层的依据母题从倾向行来）。
func bubaoProfileHumanWorkHabit(facts bubaoProfileHumanFacts, habits []string) []string {
	out := habits
	for _, line := range bubaoProfileHumanWorkLines {
		if !bubaoProfileHumanValuePresent(facts.WorkPatterns, line.value) {
			continue
		}
		out = bubaoProfileReplaceHabit(out, line.text, []string{line.prefix})
	}
	return out
}

// bubaoProfileReplaceHabit 把机层那一条顶成人层那句。
//
// 顶的是**开头一样**的那一行（机层那几句各有各的开头）。机层没有那一条
// 时，人层那句补在后面 —— 跨端结论不该因为本机证据不够就消失。
func bubaoProfileReplaceHabit(habits []string, text string, prefixes []string) []string {
	out := make([]string, 0, len(habits)+1)
	replaced := false
	for _, habit := range habits {
		matched := false
		for _, prefix := range prefixes {
			if strings.HasPrefix(habit, prefix) {
				matched = true
				break
			}
		}
		if matched {
			if !replaced {
				out = append(out, text)
				replaced = true
			}
			continue
		}
		out = append(out, habit)
	}
	if !replaced {
		out = append(out, text)
	}
	return out
}

// bubaoProfileApplyHumanCard 把人层渲染合进那张卡（§9.3 路径三）。
//
// 总开关（§18.1）：shadow / off 下画像**不影响推荐** —— 那时一个字都不改，
// 卡与今天逐字一致。
//
// 事实表要跟着重写：模型读的是事实表，不是习惯行本身。
func (a *App) bubaoProfileApplyHumanCard(profile *BubaoUserProfile) {
	if a == nil || profile == nil || !user.ProfileModeInjects() {
		return
	}
	facts := a.bubaoProfileHumanFacts()
	if len(bubaoProfileRealRepeats(profile.Projects)) == 0 {
		// 旧版本可能把簿记标签当成「反复做的同类活」沉淀进了人层；本机现在
		// 没有真重复时不让这条旧结论继续顶到卡上、喂给模型。
		facts.WorkPatterns = bubaoProfileDropStaleRepeatWorkPatterns(facts.WorkPatterns)
	}
	habits := bubaoProfileHumanCardHabits(facts, profile.Habits)
	if bubaoProfileSameHabits(habits, profile.Habits) {
		return
	}
	profile.Habits = habits
	profile.Facts = bubaoProfileFactLines(*profile)
}

// bubaoProfileSameHabits 说两串习惯行是不是一模一样。
func bubaoProfileSameHabits(a []string, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
