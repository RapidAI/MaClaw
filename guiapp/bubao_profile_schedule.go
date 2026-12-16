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
// 展示用的 Focus / Threads 不动：那是「事实」，卡上照旧说；但「习惯行」里
// 的「反复做同一类活」与事实表的「反复做的是」也是判据，不能把簿记标签说成
// 反复做的活 —— 它们同样只认真重复（bubaoProfileRealRepeats）。

import (
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/RapidAI/CodeClaw/corelib/scheduler"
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

// bubaoProfileNameKey 把名字归一：小写，去掉空白与非 ASCII 标点/符号。
//
// ASCII 的标点与符号必须留着：C++ 与 C#、v1.0 与 v10 去掉符号后会折成
// 同一个键，被误当成「同一件活做了两遍」。中文全角标点（，。、「」）仍去掉，
// 「北京天气，生成pdf」与任务名「北京天气PDF」才能对上。
func bubaoProfileNameKey(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if unicode.IsSpace(r) {
			continue
		}
		if unicode.IsPunct(r) || unicode.IsSymbol(r) {
			if r >= 128 {
				continue
			}
			b.WriteRune(r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// bubaoProfileNormalizedContainsWord 说归一后的 text 里有没有完整的 word。
//
// 词的首尾是 ASCII 字母/数字/下划线时要求前后也是词边界：标签「go」不能
// 命中「google」，项目名「AI」不能命中「email」。纯中文没有词边界，照子串算。
func bubaoProfileNormalizedContainsWord(text, word string) bool {
	if text == "" || word == "" {
		return false
	}
	target := []rune(word)
	needLeft := bubaoProfileWordRune(target[0])
	needRight := bubaoProfileWordRune(target[len(target)-1])
	if !needLeft && !needRight {
		return strings.Contains(text, word)
	}
	haystack := []rune(text)
	for i := 0; i+len(target) <= len(haystack); i++ {
		if string(haystack[i:i+len(target)]) != word {
			continue
		}
		if needLeft && i > 0 && bubaoProfileWordRune(haystack[i-1]) {
			continue
		}
		if needRight && i+len(target) < len(haystack) && bubaoProfileWordRune(haystack[i+len(target)]) {
			continue
		}
		return true
	}
	return false
}

// bubaoProfileIsInternalWorkLabel 说这条说法是不是机器簿记翻出来的人话
// （「自己手动发起的小活儿」「写代码的活儿」……），或机器标签本身。
//
// 簿记人话跟着界面语言走，三种语言的写法都算机器话 —— 这张表认的是
// 「宿主写的展示词」，不是某种语言的句子。
func bubaoProfileIsInternalWorkLabel(label string) bool {
	label = strings.TrimSpace(label)
	if label == "" {
		return false
	}
	if bubaoProfileIsInternalTag(label) {
		return true
	}
	for _, item := range bubaoProfileInternalWorkTypes {
		if label == item.zh.label || label == item.hant.label || label == item.en.label {
			return true
		}
	}
	return false
}

// bubaoProfileIsUserTagLabel 说这条反复出现的说法是不是用户自己写的标签。
//
// 簿记人话（bubaoProfileInternalWorkTypes 翻出来的那几句）与工作流名
// （「…这类活」）都不是：它们没有一个字是操作者写的。
func bubaoProfileIsUserTagLabel(label string, projects []BubaoProfileProject) bool {
	label = strings.TrimSpace(label)
	if label == "" || bubaoProfileIsInternalWorkLabel(label) {
		return false
	}
	for _, project := range projects {
		if bubaoProfileProjectHasTag(project, label) {
			return true
		}
	}
	return false
}

// bubaoProfileScheduledTask 是本机一条已有定时任务：名字与交待分开存。
//
// 分开是因为短中文名 / 标签只认任务名：action 里常出现「报告」「数据」这类
// 通用词，拿整段去比会把无关任务当成已覆盖。
type bubaoProfileScheduledTask struct {
	Name   string
	Action string
}

func (t bubaoProfileScheduledTask) display() string {
	name := strings.TrimSpace(t.Name)
	action := strings.TrimSpace(t.Action)
	switch {
	case name == "":
		return action
	case action == "":
		return name
	default:
		return name + " " + action
	}
}

func bubaoProfileNameHasNonASCII(s string) bool {
	for _, r := range s {
		if r >= 128 {
			return true
		}
	}
	return false
}

// bubaoProfileShortName 说这个归一后的名字是不是太短，短到不够做二字片段，
// 也不能拿整段 action 做子串匹配：中文「报告」与 ASCII「AI」都算。
func bubaoProfileShortName(s string) bool {
	return len([]rune(s)) < 4
}

// bubaoProfileNameFillerTokens 是项目名里常见的通用动作词。比较覆盖时把它们
// 去掉再比一次：「北京天气，生成pdf」与定时任务名「北京天气PDF」只差一个「生成」。
var bubaoProfileNameFillerTokens = []string{"生成", "制作", "整理", "汇总", "导出", "输出"}

// bubaoProfileNameCore 是归一后的名字去掉通用动作词后的核心名。
func bubaoProfileNameCore(normalizedName string) string {
	core := normalizedName
	for _, token := range bubaoProfileNameFillerTokens {
		core = strings.ReplaceAll(core, token, "")
	}
	if core == "" {
		return normalizedName
	}
	return core
}

// bubaoProfileScheduleCovered 说这个项目是不是已经有定时任务管着了。
//
// 定时任务的名字与交待是用户 / 布宝当时写的话，跟项目名未必逐字一样
// （「北京天气PDF」对「北京天气，生成pdf」），所以先比归一后的包含关系，
// 再看项目名的二字片段有七成以上落在定时任务的话里。
//
// 两种误判要挡住：短中文名/标签只看任务名（action 里的「报告」不算）；
// 纯 ASCII 名字只走词边界，不走二字片段（test 不能被 latest 盖住）。
func bubaoProfileScheduleCovered(project BubaoProfileProject, label string, scheduled []bubaoProfileScheduledTask) bool {
	if len(scheduled) == 0 {
		return false
	}
	name := bubaoProfileNameKey(project.Name)
	nameCore := bubaoProfileNameCore(name)
	tag := bubaoProfileNameKey(label)
	nameLen := len([]rune(name))
	for _, task := range scheduled {
		full := bubaoProfileNameKey(task.display())
		if full == "" {
			continue
		}
		taskName := bubaoProfileNameKey(task.Name)
		taskNameCore := bubaoProfileNameCore(taskName)
		taskNames := make([]string, 0, 2)
		if taskName != "" {
			taskNames = append(taskNames, taskName)
		}
		if taskNameCore != "" && taskNameCore != taskName {
			taskNames = append(taskNames, taskNameCore)
		}
		// 名字与任务名（含去掉通用动作词后的核心名）互相包含：完整词边界匹配。
		// 短名只认任务名，不拿整段 action 做子串匹配（「报告」不能被无关任务
		// 正文里的「生成报告」覆盖，「AI」不能被「用AI整理纪要」覆盖）。
		if nameLen >= 2 {
			for _, candidate := range []string{name, nameCore} {
				if candidate == "" || len([]rune(candidate)) < 2 {
					continue
				}
				for _, tn := range taskNames {
					if bubaoProfileNormalizedContainsWord(tn, candidate) {
						return true
					}
					if len([]rune(tn)) >= 2 && bubaoProfileNormalizedContainsWord(candidate, tn) {
						return true
					}
				}
				if !bubaoProfileShortName(candidate) && bubaoProfileNormalizedContainsWord(full, candidate) {
					return true
				}
			}
		}
		if tag != "" && tag != name && len([]rune(tag)) >= 2 {
			tagHaystack := full
			if bubaoProfileShortName(tag) {
				tagHaystack = strings.Join(taskNames, " ")
			}
			if tagHaystack != "" && bubaoProfileNormalizedContainsWord(tagHaystack, tag) {
				return true
			}
		}
		bigramName := nameCore
		if bigramName == "" {
			bigramName = name
		}
		if len([]rune(bigramName)) >= 4 && bubaoProfileNameHasNonASCII(bigramName) &&
			bubaoProfileBigramCoverage(bigramName, full) >= bubaoProfileBigramCoverThreshold {
			return true
		}
	}
	return false
}

// bubaoProfileBigramCoverThreshold 是二字覆盖率的最低门槛。
//
// 0.6 太低：5 个片段的项目名（「自动生成周报」）只要和无关任务共享
// 「自动生成」三个连续字就 3/5 命中、误判已覆盖。0.75 要求四字名的
// 所有片段、五个片段至少命中四个，真实变体（「北京天气，生成pdf」对
// 「北京天气PDF」）仍能命中。
const bubaoProfileBigramCoverThreshold = 0.75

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

// bubaoProfileScheduledTaskFromDisplay 把旧画像里只有显示串的定时任务还原成
// 名字与交待：旧格式是 Name + " " + Action，按第一个空白拆开；没有空白的
// 整段只能当任务名。这样短名/标签仍只比任务名，而不是拿整段显示串去比。
func bubaoProfileScheduledTaskFromDisplay(text string) bubaoProfileScheduledTask {
	text = strings.TrimSpace(text)
	if text == "" {
		return bubaoProfileScheduledTask{}
	}
	if at := strings.IndexFunc(text, unicode.IsSpace); at >= 0 {
		return bubaoProfileScheduledTask{
			Name:   strings.TrimSpace(text[:at]),
			Action: strings.TrimSpace(text[at:]),
		}
	}
	return bubaoProfileScheduledTask{Name: text}
}

// bubaoProfileCoverageTasks 取用于覆盖判定的定时任务。
//
// 正常路径由 bubaoProfileWithScheduled 填好 scheduledTasks；老画像 / 手工
// 构造的画像只有显示用的 Scheduled 字符串，按 Name + " " + Action 拆开。
func bubaoProfileCoverageTasks(profile BubaoUserProfile) []bubaoProfileScheduledTask {
	if len(profile.scheduledTasks) > 0 {
		return profile.scheduledTasks
	}
	if len(profile.Scheduled) == 0 {
		return nil
	}
	out := make([]bubaoProfileScheduledTask, 0, len(profile.Scheduled))
	for _, text := range profile.Scheduled {
		task := bubaoProfileScheduledTaskFromDisplay(text)
		if task.display() == "" {
			continue
		}
		out = append(out, task)
	}
	return out
}

// bubaoProfileRepeats 列出真在重复的那几组，按该推的顺序。
//
// 同名组在前（同一件事手动做了好几遍，是最硬的证据），次数多的在前、次数
// 一样看谁最近还在动；标签组在后，照 Threads 的顺序，再把多标签项目里
// 没当主类型的共享用户标签补进来。每组只留还没排上定时任务的项目，全被
// 覆盖的组不列。
func bubaoProfileRepeats(profile BubaoUserProfile) []bubaoProfileRepeat {
	if len(profile.Projects) < 2 {
		return nil
	}
	coverage := bubaoProfileCoverageTasks(profile)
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
			Projects: bubaoProfileUncovered(members, label, coverage),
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
	seenTag := map[string]bool{}
	addTagGroup := func(label string) {
		label = strings.TrimSpace(label)
		if label == "" || seenTag[label] {
			return
		}
		seenTag[label] = true
		if !bubaoProfileIsUserTagLabel(label, profile.Projects) {
			return
		}
		var members []BubaoProfileProject
		for _, project := range profile.Projects {
			if bubaoProfileProjectHasTag(project, label) {
				members = append(members, project)
			}
		}
		if len(members) < 2 {
			return
		}
		sort.SliceStable(members, func(i, j int) bool {
			return bubaoProfileNewerThan(members[i], members[j])
		})
		uncovered := bubaoProfileUncovered(members, label, coverage)
		if len(uncovered) == 0 {
			return
		}
		out = append(out, bubaoProfileRepeat{Label: label, Count: len(members), Projects: uncovered})
	}
	for _, thread := range profile.Threads {
		addTagGroup(thread)
	}
	// 一个项目只选一个主类型（bubaoProfileUserTag）；主类型之外、与别人
	// 共享的用户标签同样是真重复，直接从原始标签聚合，别漏掉。
	tagCounts := map[string]int{}
	tagLatest := map[string]BubaoProfileProject{}
	var extras []string
	seenExtra := map[string]bool{}
	for _, project := range profile.Projects {
		seen := map[string]bool{}
		for _, raw := range project.Tags {
			tag := strings.TrimSpace(raw)
			if tag == "" || seen[tag] || bubaoProfileIsInternalWorkLabel(tag) {
				continue
			}
			seen[tag] = true
			tagCounts[tag]++
			if latest, ok := tagLatest[tag]; !ok || bubaoProfileNewerThan(project, latest) {
				tagLatest[tag] = project
			}
			if !seenTag[tag] && !seenExtra[tag] {
				seenExtra[tag] = true
				extras = append(extras, tag)
			}
		}
	}
	sort.SliceStable(extras, func(i, j int) bool {
		if tagCounts[extras[i]] != tagCounts[extras[j]] {
			return tagCounts[extras[i]] > tagCounts[extras[j]]
		}
		left, right := tagLatest[extras[i]], tagLatest[extras[j]]
		if bubaoProfileNewerThan(left, right) != bubaoProfileNewerThan(right, left) {
			return bubaoProfileNewerThan(left, right)
		}
		return extras[i] < extras[j]
	})
	for _, tag := range extras {
		addTagGroup(tag)
	}
	return out
}

// bubaoProfileRealRepeats 是这批项目里真在重复的活（不按定时任务过滤）。
//
// 习惯行与事实表用它来回答「有没有反复做的活」；簿记标签只是工作类型，
// 不能被说成「你反复在做同一类活」。
func bubaoProfileRealRepeats(projects []BubaoProfileProject, lang string) []bubaoProfileRepeat {
	if len(projects) < 2 {
		return nil
	}
	return bubaoProfileRepeats(BubaoUserProfile{
		Projects: projects,
		Threads:  bubaoProfileThreads(projects, lang),
	})
}

func (r bubaoProfileRepeat) firstOrZero() BubaoProfileProject {
	if len(r.Projects) == 0 {
		return BubaoProfileProject{}
	}
	return r.Projects[0]
}

// bubaoProfileUncovered 留下还没排上定时任务的那几个。
func bubaoProfileUncovered(members []BubaoProfileProject, label string, scheduled []bubaoProfileScheduledTask) []BubaoProfileProject {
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
//
// lang 是操作者的界面语言（空 = 维持今天的中文）。
func bubaoProfileScheduleWhy(repeat bubaoProfileRepeat, project BubaoProfileProject, lang string) string {
	if repeat.SameName {
		return bubaoProfileCardUI(lang,
			fmt.Sprintf("You have done \"%s\" by hand %d times already — the repeated part should not be your daily job", project.Name, repeat.Count),
			fmt.Sprintf("「%s」你已经手动做了 %d 次 —— 重复的那部分不用你天天做", project.Name, repeat.Count),
			fmt.Sprintf("「%s」你已經手動做了 %d 次 —— 重複的那部分不用你天天做", project.Name, repeat.Count))
	}
	return bubaoProfileCardUI(lang,
		fmt.Sprintf("Several projects keep repeating %s — \"%s\" is one of them; the repeated part should not be your daily job", repeat.Label, project.Name),
		fmt.Sprintf("好几个项目里都在做%s —— 「%s」就是其中一件，重复的那部分不用你天天做", repeat.Label, project.Name),
		fmt.Sprintf("好幾個專案裡都在做%s —— 「%s」就是其中一件，重複的那部分不用你天天做", repeat.Label, project.Name))
}

// bubaoProfileScheduleTendency 是排期那一类的倾向句。倾向不点名项目。
//
// lang 是操作者的界面语言（空 = 维持今天的中文）：倾向是卡上的一行，
// 也是守门层「依据母题」的来处，跟卡上其它文案同一种语言。
func bubaoProfileScheduleTendency(repeat bubaoProfileRepeat, lang string) string {
	if repeat.SameName {
		return bubaoProfileCardUI(lang,
			fmt.Sprintf("Some of your work is the same task repeated by hand (%d manual runs) — the repeated part does not need to be your daily job; hand it to a scheduled task instead of doing it again.", repeat.Count),
			fmt.Sprintf("有的活你在原样重复（同一件事手动做了 %d 次），重复的那部分本来就不用你天天做 —— 眼下适合把它交给定时任务，而不是再手动做一遍。", repeat.Count),
			fmt.Sprintf("有的活你在原樣重複（同一件事手動做了 %d 次），重複的那部分本來就不用你天天做 —— 眼下適合把它交給定時任務，而不是再手動做一遍。", repeat.Count))
	}
	return bubaoProfileCardUI(lang,
		fmt.Sprintf("You repeat the same kind of work (%s) — the repeated part does not need to be your daily job; hand it to a scheduled task instead of doing it again.", repeat.Label),
		fmt.Sprintf("你做的是同一类活的反复（%s），重复的那部分本来就不用你天天做 —— 眼下适合把它交给定时任务，而不是再手动做一遍。", repeat.Label),
		fmt.Sprintf("你做的是同一類活的反覆（%s），重複的那部分本來就不用你天天做 —— 眼下適合把它交給定時任務，而不是再手動做一遍。", repeat.Label))
}

// bubaoProfileScheduledSource 读本机已有的定时任务（名字 + 交待）。
// 单独拎出来是为了测试能换掉它。
var bubaoProfileScheduledSource = bubaoProfileScheduledTasks

// bubaoProfileScheduledTasks 是本机还在的定时任务（过期的不算）。暂停的也算：
// 用户已经排过了，只是暂时停着，再推一遍就是让他排第二份。
func bubaoProfileScheduledTasks(a *App) []bubaoProfileScheduledTask {
	if a == nil {
		return nil
	}
	a.ensureScheduledTaskManager()
	if a.scheduledTaskManager == nil {
		return nil
	}
	return bubaoProfileScheduledTasksFromList(localPlanTasks(a.scheduledTaskManager.List()))
}

// bubaoProfileScheduledTasksFromList 把本机定时任务行转成覆盖判定用的条目。
func bubaoProfileScheduledTasksFromList(tasks []scheduler.ScheduledTask) []bubaoProfileScheduledTask {
	var out []bubaoProfileScheduledTask
	for _, task := range tasks {
		if strings.EqualFold(strings.TrimSpace(task.Status), "expired") {
			continue
		}
		item := bubaoProfileScheduledTask{
			Name:   strings.TrimSpace(task.Name),
			Action: strings.TrimSpace(task.Action),
		}
		if item.display() == "" {
			continue
		}
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].display() < out[j].display()
	})
	return out
}

// bubaoProfileScheduledDisplay 是给画像事实表与摘要用的显示串。
func bubaoProfileScheduledDisplay(tasks []bubaoProfileScheduledTask) []string {
	out := make([]string, 0, len(tasks))
	for _, task := range tasks {
		if text := task.display(); text != "" {
			out = append(out, text)
		}
	}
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

// bubaoProfileSameScheduledTasks 说两组定时任务是不是同一批（名字与交待分开比，
// 显示串相同但 Name/Action 边界变了不算同一批：覆盖判定依赖这个边界）。
func bubaoProfileSameScheduledTasks(left, right []bubaoProfileScheduledTask) bool {
	if len(left) != len(right) {
		return false
	}
	if len(left) == 0 {
		return true
	}
	canonical := func(tasks []bubaoProfileScheduledTask) []string {
		out := make([]string, 0, len(tasks))
		for _, task := range tasks {
			out = append(out, strings.TrimSpace(task.Name)+"\x00"+strings.TrimSpace(task.Action))
		}
		sort.Strings(out)
		return out
	}
	a := canonical(left)
	b := canonical(right)
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// bubaoProfileScheduledTasksIfReady 读当前定时任务，不初始化管理器。
//
// 刷新会挂在管理器的 change 回调上（回调在管理器锁外，但第一次初始化或
// 数据目录切换时 scheduledTaskManagerMu 可能仍被本调用栈持有）：这里用
// TryLock，拿不到就返回 ok=false，让调用方照旧走异步刷新，不能在这里阻塞
// 自锁。
func (a *App) bubaoProfileScheduledTasksIfReady() ([]bubaoProfileScheduledTask, bool) {
	if a == nil {
		return nil, false
	}
	if !a.scheduledTaskManagerMu.TryLock() {
		return nil, false
	}
	manager := a.scheduledTaskManager
	a.scheduledTaskManagerMu.Unlock()
	if manager == nil {
		return nil, false
	}
	return bubaoProfileScheduledTasksFromList(localPlanTasks(manager.List())), true
}

// bubaoProfileRefreshAfterScheduleChange 在本机定时任务增删改后刷新画像卡。
//
// 卡片缓存在内存里；不主动刷新的话，用户刚排好的活在同一会话里仍会被旧卡
// 推荐再排一份。刷新是异步的：摘要没变时直接复用现有卡，不会多调模型。
//
// 任务执行完成 / 过期是管理器 onChange 的高频来源：只是跑完一次时，卡上的
// 定时任务清单并没有变，缓存卡还是对的 —— 直接跳过，别每跑一次就清缓存、
// 重算一遍、再推一遍同一条事件；清单真变了（新增、删除、改名、改为过期）
// 才刷新。
func (a *App) bubaoProfileRefreshAfterScheduleChange() {
	if a == nil {
		return
	}
	if current, ok := a.bubaoProfileScheduledTasksIfReady(); ok {
		bubaoProfileState.Lock()
		cached := bubaoProfileState.briefing
		bubaoProfileState.Unlock()
		if cached != nil && bubaoProfileSameScheduledTasks(bubaoProfileCoverageTasks(cached.Profile), current) {
			return
		}
	}
	// 走 bubaoProfileRefreshFn 这个间接层：这个函数挂在定时任务的 change
	// 回调上，而回调栈又能绕回 ensureScheduledTaskManager → 画像读取的
	// seam 变量；直接调 refreshBubaoProfileBriefingAsync 会构成包级变量
	// 初始化环（与 notifyProfileConsumersChanged 同一个原因）。
	if bubaoProfileRefreshFn != nil {
		bubaoProfileRefreshFn(a)
	}
}

// bubaoProfileWithScheduled 把已有的定时任务放进画像，再重算倾向与事实表。
func bubaoProfileWithScheduled(profile BubaoUserProfile, scheduled []bubaoProfileScheduledTask) BubaoUserProfile {
	clean := make([]bubaoProfileScheduledTask, 0, len(scheduled))
	for _, task := range scheduled {
		task.Name = strings.TrimSpace(task.Name)
		task.Action = strings.TrimSpace(task.Action)
		if task.display() == "" {
			continue
		}
		clean = append(clean, task)
	}
	display := bubaoProfileScheduledDisplay(clean)
	if len(display) == 0 && len(profile.Scheduled) == 0 {
		profile.scheduledTasks = nil
		return profile
	}
	profile.Scheduled = display
	profile.scheduledTasks = clean
	profile.Tendency = bubaoProfileTendency(profile)
	profile.Facts = bubaoProfileFactLines(profile)
	return profile
}
