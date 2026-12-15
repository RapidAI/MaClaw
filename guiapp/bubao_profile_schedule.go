package guiapp

// 排期（schedule）这一类只认「真的在重复」的活，而且不推已经排上的那件。
//
// 2026-12-16 的截图事故：12 个项目里 9 个是互不相干的一次性小活（C++ 一个
// 问题、git worktree 一个问题、一份 PPT……），它们只是共用了簿记标签
// manual_task / task_user_created → 归成同一类「自己手动发起的小活儿」→
// 「同一类活反复出现」→ 排期赢 —— 任何手动开过两件活的人，卡上永远只有
// 「排成定时任务」这一种建议。更糟的是被推的那件（北京天气 PDF）已经排了
// 每天 07:00 的定时任务，卡上照推不误。
//
// 两条规矩：
//
//   - **簿记人话与活儿类型不是「重复」**：「自己手动发起的小活儿」「写代码的
//     活儿」说的是活是怎么开出来的 / 是哪一大类，不是「同一件事做了好几遍」。
//     排期只认两种证据：同一件活（名字归一后相同）手动做了不止一次；或者用户
//     自己写的同一个标签挂在几个项目上（「周报」）。
//   - **已经排上的不再推**：本机定时任务（名字 + 交待）已经覆盖的项目，不进
//     排期；一组全被覆盖，这一类就让给下一类（收尾 / 交接 / 做出结果）。
//
// 展示用的 Focus / Threads / 习惯行不动：那是「事实」，卡上照旧说；这里管的
// 是「凭什么推排期」。

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// bubaoProfileRepeat 是一组真在重复的活。
type bubaoProfileRepeat struct {
	// Label 是这组活的说法：同名组是那件活的名字，标签组是用户写的标签。
	Label string
	// SameName 说这是「同一件活做了好几遍」那一种。
	SameName bool
	// Count 是这组里一共有几个项目（含已经排上的）。
	Count int
	// Projects 是这组里还没排上定时任务的项目，最近的在前。
	Projects []BubaoProfileProject
}

// bubaoProfileNameKey 把名字归一：小写，去掉空白、标点与符号。
func bubaoProfileNameKey(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// bubaoProfileIsUserTagLabel 说这条反复出现的说法是不是用户自己写的标签。
//
// 簿记人话（bubaoProfileInternalWorkTypes 翻出来的那几句）与工作流名
// （「…这类活」）都不是：它们没有一个字是操作者写的。
func bubaoProfileIsUserTagLabel(label string, projects []BubaoProfileProject) bool {
	label = strings.TrimSpace(label)
	if label == "" || bubaoProfileIsInternalTag(label) {
		return false
	}
	for _, item := range bubaoProfileInternalWorkTypes {
		if label == item.label {
			return false
		}
	}
	for _, project := range projects {
		if bubaoProfileProjectHasTag(project, label) {
			return true
		}
	}
	return false
}

// bubaoProfileScheduleCovered 说这个项目是不是已经有定时任务管着了。
//
// 定时任务的名字与交待是用户 / 布宝当时写的话，跟项目名未必逐字一样
// （「北京天气PDF」对「北京天气，生成pdf」），所以先比归一后的包含关系，
// 再看项目名的二字片段有六成以上落在定时任务的话里。
func bubaoProfileScheduleCovered(project BubaoProfileProject, label string, scheduled []string) bool {
	if len(scheduled) == 0 {
		return false
	}
	name := bubaoProfileNameKey(project.Name)
	tag := bubaoProfileNameKey(label)
	nameLen := len([]rune(name))
	for _, raw := range scheduled {
		text := bubaoProfileNameKey(raw)
		if text == "" {
			continue
		}
		// 单字项目名（「甲」）不按子串算：任何一个带这个字的定时任务都会把它
		// 误判成已覆盖。
		if nameLen >= 2 && (strings.Contains(text, name) || (len([]rune(text)) >= 2 && strings.Contains(name, text))) {
			return true
		}
		if tag != "" && tag != name && len([]rune(tag)) >= 2 && strings.Contains(text, tag) {
			return true
		}
		if bubaoProfileBigramCoverage(name, text) >= 0.6 {
			return true
		}
	}
	return false
}

// bubaoProfileBigramCoverage 是 name 的二字片段有几成出现在 text 里。
// 太短的名字（不到三个片段）不算 —— 两个字的名字什么都撞得上。
func bubaoProfileBigramCoverage(name, text string) float64 {
	runes := []rune(name)
	if len(runes) < 4 {
		return 0
	}
	total, hit := 0, 0
	seen := map[string]bool{}
	for i := 0; i+1 < len(runes); i++ {
		gram := string(runes[i : i+2])
		if seen[gram] {
			continue
		}
		seen[gram] = true
		total++
		if strings.Contains(text, gram) {
			hit++
		}
	}
	if total == 0 {
		return 0
	}
	return float64(hit) / float64(total)
}

// bubaoProfileRepeats 列出真在重复的那几组，按该推的顺序。
//
// 同名组在前（同一件事手动做了好几遍，是最硬的证据），次数多的在前、次数
// 一样看谁最近还在动；标签组在后，照 Threads 的顺序。每组只留还没排上
// 定时任务的项目，全被覆盖的组不列。
func bubaoProfileRepeats(profile BubaoUserProfile) []bubaoProfileRepeat {
	if len(profile.Projects) < 2 {
		return nil
	}
	var out []bubaoProfileRepeat
	groups := map[string][]BubaoProfileProject{}
	var order []string
	for _, project := range profile.Projects {
		key := bubaoProfileNameKey(project.Name)
		if key == "" {
			continue
		}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], project)
	}
	var named []bubaoProfileRepeat
	for _, key := range order {
		members := groups[key]
		if len(members) < 2 {
			continue
		}
		sort.SliceStable(members, func(i, j int) bool {
			return bubaoProfileNewerThan(members[i], members[j])
		})
		label := strings.TrimSpace(members[0].Name)
		named = append(named, bubaoProfileRepeat{
			Label:    label,
			SameName: true,
			Count:    len(members),
			Projects: bubaoProfileUncovered(members, label, profile.Scheduled),
		})
	}
	sort.SliceStable(named, func(i, j int) bool {
		if named[i].Count != named[j].Count {
			return named[i].Count > named[j].Count
		}
		return bubaoProfileNewerThan(named[i].firstOrZero(), named[j].firstOrZero())
	})
	for _, group := range named {
		if len(group.Projects) > 0 {
			out = append(out, group)
		}
	}
	for _, thread := range profile.Threads {
		if !bubaoProfileIsUserTagLabel(thread, profile.Projects) {
			continue
		}
		var members []BubaoProfileProject
		for _, project := range profile.Projects {
			if bubaoProfileProjectIsType(project, profile, thread) {
				members = append(members, project)
			}
		}
		if len(members) < 2 {
			continue
		}
		sort.SliceStable(members, func(i, j int) bool {
			return bubaoProfileNewerThan(members[i], members[j])
		})
		uncovered := bubaoProfileUncovered(members, thread, profile.Scheduled)
		if len(uncovered) == 0 {
			continue
		}
		out = append(out, bubaoProfileRepeat{Label: thread, Count: len(members), Projects: uncovered})
	}
	return out
}

func (r bubaoProfileRepeat) firstOrZero() BubaoProfileProject {
	if len(r.Projects) == 0 {
		return BubaoProfileProject{}
	}
	return r.Projects[0]
}

// bubaoProfileUncovered 留下还没排上定时任务的那几个。
func bubaoProfileUncovered(members []BubaoProfileProject, label string, scheduled []string) []BubaoProfileProject {
	out := make([]BubaoProfileProject, 0, len(members))
	for _, project := range members {
		if bubaoProfileScheduleCovered(project, label, scheduled) {
			continue
		}
		out = append(out, project)
	}
	return out
}

// bubaoProfileScheduleRepeat 是排期这一类要落的那一组；没有就是排期不成立。
func bubaoProfileScheduleRepeat(profile BubaoUserProfile) (bubaoProfileRepeat, bool) {
	repeats := bubaoProfileRepeats(profile)
	if len(repeats) == 0 {
		return bubaoProfileRepeat{}, false
	}
	return repeats[0], true
}

// bubaoProfileHasScheduleRepeat 说这份画像里有没有真在重复、且还没排上定时任务的活。
func bubaoProfileHasScheduleRepeat(profile BubaoUserProfile) bool {
	_, ok := bubaoProfileScheduleRepeat(profile)
	return ok
}

// bubaoProfileProjectInRepeat 说这个项目在不在这一组里。
func bubaoProfileProjectInRepeat(project BubaoProfileProject, repeat bubaoProfileRepeat) bool {
	key := bubaoProfileProjectKey(project)
	for _, item := range repeat.Projects {
		if bubaoProfileProjectKey(item) == key {
			return true
		}
	}
	return false
}

// bubaoProfileScheduleWhy 是排期那一条的依据。
func bubaoProfileScheduleWhy(repeat bubaoProfileRepeat, project BubaoProfileProject) string {
	if repeat.SameName {
		return fmt.Sprintf("「%s」你已经手动做了 %d 次 —— 重复的那部分不用你天天做", project.Name, repeat.Count)
	}
	return fmt.Sprintf("好几个项目里都在做%s —— 「%s」就是其中一件，重复的那部分不用你天天做", repeat.Label, project.Name)
}

// bubaoProfileScheduleTendency 是排期那一类的倾向句。倾向不点名项目。
func bubaoProfileScheduleTendency(repeat bubaoProfileRepeat) string {
	if repeat.SameName {
		return fmt.Sprintf("有的活你在原样重复（同一件事手动做了 %d 次），重复的那部分本来就不用你天天做 —— 眼下适合把它交给定时任务，而不是再手动做一遍。", repeat.Count)
	}
	return fmt.Sprintf("你做的是同一类活的反复（%s），重复的那部分本来就不用你天天做 —— 眼下适合把它交给定时任务，而不是再手动做一遍。", repeat.Label)
}

// bubaoProfileScheduledSource 读本机已有的定时任务（名字 + 交待）。
// 单独拎出来是为了测试能换掉它。
var bubaoProfileScheduledSource = bubaoProfileScheduledTasks

// bubaoProfileScheduledTasks 是本机还在的定时任务（过期的不算）。暂停的也算：
// 用户已经排过了，只是暂时停着，再推一遍就是让他排第二份。
func bubaoProfileScheduledTasks(a *App) []string {
	if a == nil {
		return nil
	}
	a.ensureScheduledTaskManager()
	if a.scheduledTaskManager == nil {
		return nil
	}
	var out []string
	for _, task := range localPlanTasks(a.scheduledTaskManager.List()) {
		if strings.EqualFold(strings.TrimSpace(task.Status), "expired") {
			continue
		}
		text := strings.TrimSpace(task.Name + " " + task.Action)
		if text != "" {
			out = append(out, text)
		}
	}
	sort.Strings(out)
	return out
}

// bubaoProfileScheduledDigest 从画像事实摘要里取出「定时任务」那一段。
//
// 摘要格式是 base[+sched:hash][+profile:hash]。定时任务那一段变了，卡上的
// 排期建议就失效了，哪怕当天的模型次数已经用完也得重做一次。
func bubaoProfileScheduledDigest(digest string) string {
	const marker = "+sched:"
	at := strings.Index(digest, marker)
	if at < 0 {
		return ""
	}
	rest := digest[at+len(marker):]
	if end := strings.Index(rest, "+profile:"); end >= 0 {
		rest = rest[:end]
	}
	return rest
}

// bubaoProfileWithScheduled 把已有的定时任务放进画像，再重算倾向与事实表。
func bubaoProfileWithScheduled(profile BubaoUserProfile, scheduled []string) BubaoUserProfile {
	if len(scheduled) == 0 && len(profile.Scheduled) == 0 {
		return profile
	}
	profile.Scheduled = scheduled
	profile.Tendency = bubaoProfileTendency(profile)
	profile.Facts = bubaoProfileFactLines(profile)
	return profile
}
