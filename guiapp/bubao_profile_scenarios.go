package guiapp

import (
	"fmt"
	"strings"
	"time"
)

// 画像建议的场景注册表（P1-5）。
//
// 一个推荐面、一个类别字段 class：旧五类保留，新增 content-piece 与
// news-brief。提示词白名单、宿主预筛、规则兜底都从这一份表里读，不在
// 多处硬编码。改动表里的语义或新增场景时，连同 bubaoProfileTextVersion
// 一起升版，旧卡才会重做。
const bubaoProfileScenarioVersion = 1

// bubaoProfileScenario 描述一个场景（id 就是建议的 class）。
type bubaoProfileScenario struct {
	// ID 是场景 id，也是建议里的 class。
	ID string
	// Title 是给操作者看的短名。
	Title string
	// RequiredSlots 是这一条建议必须点到的槽位（项目、时机、主题……）。
	RequiredSlots []string
	// PromptSkeleton 是这一场景交待的骨架（规则兜底与模型补全都照它）。
	PromptSkeleton string
	// DefaultMode 是任务的默认模式。
	DefaultMode string
	// SuggestSchedule 说这一类是否天然指向定时任务。
	SuggestSchedule bool
	// Grounding 说这一类靠什么接地：project（落地到画像里的项目）或 topic（画像里的主题/线索）。
	Grounding string
}

// bubaoProfileScenarioRegistry 是全部场景。顺序即界面上的切换顺序：可立即推进的活跃任务在前，冷掉交接在最后。
var bubaoProfileScenarioRegistry = []bubaoProfileScenario{
	{
		ID:              bubaoProfileClassFinish,
		Title:           "收尾",
		RequiredSlots:   []string{"project", "outcome"},
		PromptSkeleton:  "在「{project}」里{verb}，把结果交出来",
		DefaultMode:     "coding_dev",
		SuggestSchedule: false,
		Grounding:       "project",
	},
	{
		ID:              bubaoProfileClassRecentVisible,
		Title:           "接着做",
		RequiredSlots:   []string{"project", "deliverable"},
		PromptSkeleton:  "在「{project}」里{verb}",
		DefaultMode:     "coding_dev",
		SuggestSchedule: false,
		Grounding:       "project",
	},
	{
		ID:              bubaoProfileClassContentPiece,
		Title:           "内容创作",
		RequiredSlots:   []string{"project", "topic"},
		PromptSkeleton:  "用「{project}」的素材出一版对外发布稿，先列提纲",
		DefaultMode:     "coding_dev",
		SuggestSchedule: false,
		Grounding:       "project",
	},
	{
		ID:              bubaoProfileClassNewsBrief,
		Title:           "新闻简报",
		RequiredSlots:   []string{"topic", "sources"},
		PromptSkeleton:  "围绕「{topic}」整理一份今天的新闻简报",
		DefaultMode:     "chat",
		SuggestSchedule: false,
		Grounding:       "topic",
	},
	{
		ID:              bubaoProfileClassSchedule,
		Title:           "定期汇总",
		RequiredSlots:   []string{"project", "cadence"},
		PromptSkeleton:  "在「{project}」里{verb}，并{schedule}",
		DefaultMode:     "coding_dev",
		SuggestSchedule: true,
		Grounding:       "project",
	},
	{
		ID:              bubaoProfileClassVisibleResult,
		Title:           "看产出",
		RequiredSlots:   []string{"project", "deliverable"},
		PromptSkeleton:  "把「{project}」做出一个能看的结果",
		DefaultMode:     "coding_dev",
		SuggestSchedule: false,
		Grounding:       "project",
	},
	{
		ID:              bubaoProfileClassCloseout,
		Title:           "交接",
		RequiredSlots:   []string{"project", "handoff"},
		PromptSkeleton:  "在「{project}」里{verb}，并写一份交接说明",
		DefaultMode:     "coding_dev",
		SuggestSchedule: false,
		Grounding:       "project",
	},
}

// bubaoProfileScenarioIDs 是注册表里的全部 class，按注册顺序。
func bubaoProfileScenarioIDs() []string {
	out := make([]string, 0, len(bubaoProfileScenarioRegistry))
	for _, scenario := range bubaoProfileScenarioRegistry {
		out = append(out, scenario.ID)
	}
	return out
}

// bubaoProfileScenarioValid 说这个 class 是不是注册表里的场景。
func bubaoProfileScenarioValid(class string) bool {
	_, ok := bubaoProfileScenarioFor(class)
	return ok
}

// bubaoProfileScenarioFor 按 id 取场景。
func bubaoProfileScenarioFor(class string) (bubaoProfileScenario, bool) {
	class = strings.TrimSpace(class)
	for _, scenario := range bubaoProfileScenarioRegistry {
		if scenario.ID == class {
			return scenario, true
		}
	}
	return bubaoProfileScenario{}, false
}

// bubaoProfileScenarioWhitelist 是提示词里的 class 白名单（由注册表生成）。
func bubaoProfileScenarioWhitelist() string {
	return strings.Join(bubaoProfileScenarioIDs(), " / ")
}

// bubaoProfileScenarioPromptGuide 把注册表翻译成提示词里的一行约束。
func bubaoProfileScenarioPromptGuide() string {
	parts := make([]string, 0, len(bubaoProfileScenarioRegistry))
	for _, scenario := range bubaoProfileScenarioRegistry {
		parts = append(parts, fmt.Sprintf("%s（%s）", scenario.ID, scenario.Title))
	}
	return "- 可选场景（class 只能从这里取）：" + strings.Join(parts, "；") + "。\n"
}

// bubaoProfileScenarioTitle 是场景的短名（认不出就返回 id 本身）。
func bubaoProfileScenarioTitle(class string) string {
	if scenario, ok := bubaoProfileScenarioFor(class); ok {
		return scenario.Title
	}
	return strings.TrimSpace(class)
}

// bubaoProfileApplicableScenarios 按画像事实预筛适用的场景。
//
// 宿主先筛一遍，再摆到卡上的「换个方向」里：已排期覆盖的项目不再提排期
// （bubaoProfileHasScheduleRepeat 沿用 bubao_profile_schedule.go 的覆盖判定），
// 没有的项目类别就不出现。
func bubaoProfileApplicableScenarios(profile BubaoUserProfile) []string {
	if len(profile.Projects) == 0 {
		return nil
	}
	started := false
	stalled := false
	material := false
	topic := profile.Focus != "" || len(profile.Threads) > 0
	for _, project := range profile.Projects {
		ships := project.HasOutput || len(project.Artifacts) > 0
		if !ships {
			started = true
		}
		if bubaoProfileProjectIsStalled(project) {
			stalled = true
		}
		if ships || len(project.Tags) > 0 {
			material = true
		}
		if len(project.Tags) > 0 {
			topic = true
		}
	}
	out := make([]string, 0, len(bubaoProfileScenarioRegistry))
	for _, scenario := range bubaoProfileScenarioRegistry {
		keep := false
		switch scenario.ID {
		case bubaoProfileClassSchedule:
			keep = bubaoProfileHasScheduleRepeat(profile)
		case bubaoProfileClassFinish:
			keep = started
		case bubaoProfileClassCloseout:
			keep = stalled
		case bubaoProfileClassVisibleResult:
			keep = len(profile.Projects) == 1
		case bubaoProfileClassRecentVisible:
			keep = len(profile.Projects) > 1
		case bubaoProfileClassContentPiece:
			keep = material
		case bubaoProfileClassNewsBrief:
			keep = topic
		}
		if keep {
			out = append(out, scenario.ID)
		}
	}
	return out
}

// bubaoProfileProjectHasMaterial 说项目有没有可拿来做内容创作的素材/产出。
func bubaoProfileProjectHasMaterial(project BubaoProfileProject) bool {
	return project.HasOutput || len(project.Artifacts) > 0 || len(project.Tags) > 0
}

// bubaoProfileFallbackTemplates 是画像不足时的通用开场模板（兜底卡）。
//
// 它们不点名任何项目、不写「为什么是现在」—— 不假装了解用户。点选只把
// 文本填进草稿，用户改完再发，不直接建任务。
//
// lang 是操作者的界面语言（空 = 维持今天的中文）：兜底卡是唯一必然没有
// 画像事实的卡，模板是唯一能逐字备好各语言的推荐文案 —— 在生成时按
// 界面语言出，别把中文原文交给英文界面去展示。
func bubaoProfileFallbackTemplates(lang string) []BubaoProfileSuggestion {
	return []BubaoProfileSuggestion{
		{
			Title:  bubaoProfileCardUI(lang, "Write an announcement for external release", "写一篇对外发布稿", "寫一篇對外發布稿"),
			Prompt: bubaoProfileCardUI(lang, "Draft an external announcement from the material I have, and show me an outline first.", "用我手头的素材写一篇对外发布稿，先列提纲给我看。", "用我手頭的素材寫一篇對外發布稿，先列提綱給我看。"),
			Mode:   "chat",
			Class:  bubaoProfileClassContentPiece,
			Origin: "fallback",
		},
		{
			Title:  bubaoProfileCardUI(lang, "Compile today's news brief", "整理一份今日新闻简报", "整理一份今日新聞簡報"),
			Prompt: bubaoProfileCardUI(lang, "Turn the topics I care about into today's news brief, with sources attached.", "把我关心的主题整理成一份今天的新闻简报，附上来源。", "把我關心的主題整理成一份今天的新聞簡報，附上來源。"),
			Mode:   "chat",
			Class:  bubaoProfileClassNewsBrief,
			Origin: "fallback",
		},
		{
			Title:  bubaoProfileCardUI(lang, "Wrap up a current task into a clear next-step plan", "把当前手头的工作梳理出下一步行动清单", "把目前手頭的工作梳理出下一步行動清單"),
			Prompt: bubaoProfileCardUI(lang, "Review the work I am focusing on right now, summarize what is done and blocked, and propose the 3 highest-value next steps.", "梳理我眼下在推进的事情，总结已完成和卡点，给出最值得先做的 3 个下一步。", "梳理我眼下在推進的事情，總結已完成和卡點，給出最值得先做的 3 個下一步。"),
			Mode:   "chat",
			Class:  bubaoProfileClassFinish,
			Origin: "fallback",
		},
	}
}

// bubaoProfileFallbackSuggestions 返回兜底模板的副本。
func bubaoProfileFallbackSuggestions(lang string) []BubaoProfileSuggestion {
	templates := bubaoProfileFallbackTemplates(lang)
	out := make([]BubaoProfileSuggestion, len(templates))
	copy(out, templates)
	return out
}

// bubaoProfileFallbackNow 读/建兜底卡。同一天同一界面语言只有一张，落了盘
// 下次复用（key 带语言：换语言当天重做，不把旧语言的卡再摆出来）。
func (a *App) bubaoProfileFallbackNow() (*BubaoProfileBriefing, error) {
	lang := a.GetCurrentLanguage()
	key := bubaoProfileKey(nil, lang)
	if a != nil {
		if existing, err := a.loadBubaoProfileBriefingFile(); err == nil && existing != nil &&
			existing.Key == key && existing.Briefing.TextVersion == bubaoProfileTextVersion &&
			existing.Briefing.Fallback && len(existing.Briefing.Suggestions) > 0 {
			briefing := existing.Briefing
			briefing.Fallback = true
			for i := range briefing.Suggestions {
				briefing.Suggestions[i].Origin = "fallback"
			}
			a.bubaoProfileApplySpentState(&briefing)
			bubaoProfileState.Lock()
			bubaoProfileState.briefing = &briefing
			bubaoProfileState.Unlock()
			return &briefing, nil
		}
	}
	briefing := BubaoProfileBriefing{
		Key:         key,
		TextVersion: bubaoProfileTextVersion,
		Day:         bubaoProfileToday(),
		Greeting:    "",
		Suggestions: bubaoProfileFallbackSuggestions(lang),
		Source:      "template",
		Fallback:    true,
		GeneratedAt: time.Now().Format(time.RFC3339),
	}
	if a != nil {
		a.bubaoProfileApplySpentState(&briefing)
		bubaoProfileState.Lock()
		bubaoProfileState.briefing = &briefing
		bubaoProfileState.Unlock()
		if err := a.saveBubaoProfileBriefingFile(&bubaoProfileBriefingFile{
			Key:         key,
			GeneratedAt: briefing.GeneratedAt,
			FactDigest:  bubaoProfileFactDigest(nil),
			Briefing:    briefing,
		}); err != nil {
			// 存不下来不挡这一张卡：当前进程仍然能用。
			_ = err
		}
		return &briefing, nil
	}
	bubaoProfileState.Lock()
	bubaoProfileState.briefing = &briefing
	bubaoProfileState.Unlock()
	return &briefing, nil
}

// bubaoProfileCloneSuggestions 深拷贝一组建议（切片里是值类型，复制切片即可）。
func bubaoProfileCloneSuggestions(items []BubaoProfileSuggestion) []BubaoProfileSuggestion {
	if items == nil {
		return nil
	}
	out := make([]BubaoProfileSuggestion, len(items))
	copy(out, items)
	return out
}

// bubaoProfileCloneAlternatives 深拷贝 alternatives 表。
func bubaoProfileCloneAlternatives(src map[string][]BubaoProfileSuggestion) map[string][]BubaoProfileSuggestion {
	if src == nil {
		return map[string][]BubaoProfileSuggestion{}
	}
	out := make(map[string][]BubaoProfileSuggestion, len(src))
	for class, items := range src {
		out[class] = bubaoProfileCloneSuggestions(items)
	}
	return out
}
