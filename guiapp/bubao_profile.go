package guiapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/user"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

// 布宝的用户画像与开局建议。
//
// 程序刚打开时，布宝读一遍用户手头的项目（名字、标签、产出物、活跃度），
// 拼成一张画像，再从这张画像里挑出几件值得做的事，摆成一张卡给用户选。
//
// 三条硬规矩，都是 AGENTS.md 里布宝那几节约定在这里的落点：
//   - 建议必须从画像里长出来：每一条都要点名画像里的某个项目，点不到名的
//     那条不算数，直接丢掉。
//   - 布宝的话不能是模板：套话、空壳、点名禁用句式一律不收。
//   - 画像读不出来就不说：没有项目就没有画像，也没有建议 —— 不编。
//
// 权威边界：这张卡只是**建议**。用户点一条，那句话才成为交待，布宝才去
// 建任务；删除、密钥、部署、花钱那四道门照旧要人过。

const (
	// bubaoProfileTimeout bounds one suggestion call.
	bubaoProfileTimeout = 25 * time.Second
	// bubaoProfileMaxProjects is how many recent projects the profile reads.
	// 更多不是更准：画像要的是主线，不是流水账。
	bubaoProfileMaxProjects = 12
	// bubaoProfileMaxSuggestions is how many things 布宝 may propose.
	bubaoProfileMaxSuggestions = 4
	// bubaoProfileStaleDays is when a project counts as cold.
	bubaoProfileStaleDays = 7
	// bubaoProfileTitleMaxRunes bounds one suggestion title.
	bubaoProfileTitleMaxRunes = 60
	// bubaoProfileWhyMaxRunes bounds the "why" line.
	bubaoProfileWhyMaxRunes = 120
	// bubaoProfilePromptMaxRunes bounds the instruction the task receives.
	bubaoProfilePromptMaxRunes = 300
	// bubaoProfileGreetingMaxRunes bounds the greeting line.
	bubaoProfileGreetingMaxRunes = 160
	// bubaoProfileFactMaxRunes bounds one fact line.
	bubaoProfileFactMaxRunes = 200
	// bubaoProfileStartDelay gives the project index a moment to load before
	// the first read: an empty index at t=0 would read as "this user has no
	// projects" and skip the card for the whole session.
	bubaoProfileStartDelay = 2 * time.Second
	// bubaoProfileRetryDelay is when a first read came back empty.
	bubaoProfileRetryDelay = 30 * time.Second
	// bubaoProfileTextVersion marks the wording of the card. Bump it
	// when the words the operator reads change: the card is then made
	// again, and the old one is replaced in place instead of piling up.
	// v9：卡上的推荐文案开始跟界面语言走（兜底模板、规则兜底、模型语言
	// 指令）—— 落盘的旧中文卡在新的版本号下重做；key 里也带了语言，
	// 切语言当天就换卡。
	// v10：画像正文（类型标签、工作线、习惯行、倾向句、事实表）也跟界面
	// 语言走 —— v9 的英文卡上还摆着中文习惯与倾向（2026-12-17 的截图），
	// 落盘的旧卡在新的版本号下重做。
	// v11：推荐优先级不再默认把未完成或冷掉的项目推成「定时任务」，而是优先
	// 推进收尾、交接、内容创作与简报等有价值的任务，并把 content-piece /
	// news-brief 纳入候选池。
	// v12：不再把冷掉的一次性已完结任务当成默认推荐主线（closeout 降至兜底）；
	// 优先推荐自动化重复活、推进近期活跃实质项目、内容创作与新闻简报，并一次
	// 给出 2-3 条不同角度的高价值建议。
	bubaoProfileTextVersion = "v12"
)

// BubaoProfileProject is one project as the profile reads it.
type BubaoProfileProject struct {
	// Name is what the operator calls this project.
	Name string `json:"name"`
	// Path is the project directory. It is the working dir of the task a
	// suggestion opens.
	Path string `json:"path"`
	// Kind is the workflow type (coding_dev, product_design, ...).
	Kind string `json:"kind,omitempty"`
	// Tags are the project's own tags.
	Tags []string `json:"tags,omitempty"`
	// Artifacts are the files this project has already produced.
	Artifacts []string `json:"artifacts,omitempty"`
	// LastActivity is when the project was last touched (RFC3339).
	LastActivity string `json:"last_activity,omitempty"`
	// EntryCount is how much the project has recorded.
	EntryCount int `json:"entry_count,omitempty"`
	// HasOutput says the project already produced something.
	HasOutput bool `json:"has_output,omitempty"`
	// Stale says the project has been quiet for a while.
	Stale bool `json:"stale,omitempty"`
}

// BubaoUserProfile is 布宝's read of this user, built from their projects.
//
// 画像不是项目清单 —— 清单谁都能列。画像要说出**工作习惯**（同一类活反复
// 出现、开工比收尾多、产出清一色是文档、冷掉的项目没人管）和**办事倾向**
// （这些习惯说明这个人眼下该先做什么）。建议从这两样里长出来，才是提效。
type BubaoUserProfile struct {
	// ProjectCount is how many projects the profile read.
	ProjectCount int `json:"project_count"`
	// Projects are the projects themselves, newest first.
	Projects []BubaoProfileProject `json:"projects"`
	// Focus is the main line of work: the kind most of the projects share.
	Focus string `json:"focus,omitempty"`
	// Threads are the subjects that keep coming back.
	Threads []string `json:"threads,omitempty"`
	// Stalled are the projects that went quiet.
	Stalled []string `json:"stalled,omitempty"`
	// Habits are the working patterns the projects show. Each one is an
	// observation in plain words: what this person keeps doing, and what
	// that says about how they work.
	Habits []string `json:"habits,omitempty"`
	// Tendency is what those habits predict about this operator: what they
	// are likely to need next, and which way their work leans.
	Tendency string `json:"tendency,omitempty"`
	// Facts are the lines the suggestion model gets to look at. Every
	// suggestion has to grow out of one of them.
	Facts []string `json:"facts,omitempty"`
	// Truncation says whether the project window was cut short.
	// Empty means the window is the whole recent page (none).
	Truncation string `json:"truncation,omitempty"`
	// Scheduled are this computer's existing scheduled tasks (name +
	// instruction). A project they already cover is not proposed for
	// scheduling again (bubao_profile_schedule.go).
	Scheduled []string `json:"scheduled,omitempty"`
	// Lang is the interface language the profile copy was written in
	// (bubaoProfileCardLang tag). Focus, Threads, Habits, Tendency and Facts
	// follow it, so the grounding checks that compare model output against
	// those lines read the same language from here. Empty means the legacy
	// zh-Hans copy.
	Lang string `json:"lang,omitempty"`

	// scheduledTasks is the coverage view of Scheduled: name and action stay
	// separate so short Chinese labels are matched against the task name only.
	// Rebuilt with every profile; never persisted.
	scheduledTasks []bubaoProfileScheduledTask
}

// BubaoProfileSuggestion is one thing 布宝 proposes, and why.
type BubaoProfileSuggestion struct {
	// Title says what to do, in one line.
	Title string `json:"title"`
	// Why says which fact of the profile made this worth proposing.
	Why string `json:"why"`
	// Prompt is the instruction the task receives when the operator picks
	// this one. It stands on its own: the project name is in it.
	Prompt string `json:"prompt"`
	// ProjectPath is the project this one runs in.
	ProjectPath string `json:"project_path,omitempty"`
	// ProjectName is that project's name.
	ProjectName string `json:"project_name,omitempty"`
	// Mode is the task mode (coding_dev | chat).
	Mode string `json:"mode,omitempty"`
	// Class is the one kind of suggestion this card is allowed to carry.
	// It is the scenario-registry id (schedule, finish, closeout,
	// visible-result, recent-visible, content-piece, news-brief).
	Class string `json:"class,omitempty"`
	// Origin says where this row came from: "profile" (grown out of the
	// profile) or "fallback" (a generic opening template shown only when
	// the profile has nothing grounded to offer).
	Origin string `json:"origin,omitempty"`
}

// BubaoProfileBriefing is the whole card: the profile and the things 布宝
// proposes out of it.
type BubaoProfileBriefing struct {
	// Key identifies this briefing. The same day and the same projects mean
	// the same key, so 布宝 does not post the same card twice a day.
	Key string `json:"key"`
	// TextVersion says which wording this card is written in. When the
	// wording changes, the card is made again — otherwise the operator
	// keeps reading the sentence that was replaced.
	TextVersion string `json:"text_version,omitempty"`
	// Day says which day this card belongs to. One card a day: when the
	// projects change and the card is made again, it replaces the one
	// from earlier that day instead of piling up next to it.
	Day string `json:"day,omitempty"`
	// Profile is the read of the user.
	Profile BubaoUserProfile `json:"profile"`
	// Greeting is 布宝's own line for the card.
	Greeting string `json:"greeting"`
	// Suggestions are the things the operator can pick.
	Suggestions []BubaoProfileSuggestion `json:"suggestions"`
	// Source says who wrote the suggestions: "model" or "rules".
	Source string `json:"source"`
	// GeneratedAt is when the card was made (RFC3339).
	GeneratedAt string `json:"generated_at"`
	// Picked is the suggestion the operator took ("已经接下：…"). The card
	// rewrites itself in place and that rewrite lands in the transcript, so
	// the field has to survive a restart — without it the same suggestion
	// can be picked twice (two tasks off one card).
	Picked string `json:"picked,omitempty"`
	// PickedPaths are the project directories already taken today. A numbered
	// pick locks that directory, not the whole card.
	PickedPaths []string `json:"picked_paths,omitempty"`
	// FreeTextUsed says the operator already wrote their own line once.
	FreeTextUsed bool `json:"free_text_used,omitempty"`
	// PickedLegacy says an older card recorded a whole-card pick and no
	// directory list. That card stays wholly spent, including free text.
	PickedLegacy bool `json:"picked_legacy,omitempty"`
	// Skipped says the operator dismissed this card.
	Skipped bool `json:"skipped,omitempty"`
	// ActiveClass is the scenario currently laid out on the card.
	ActiveClass string `json:"active_class,omitempty"`
	// Scenarios are the scenario ids this profile can offer (pre-screened
	// from the profile facts; the card lets the operator switch between them).
	Scenarios []string `json:"scenarios,omitempty"`
	// Alternatives caches what each scenario was already generated as, so
	// switching back does not call the model again. Keyed by class.
	Alternatives map[string][]BubaoProfileSuggestion `json:"alternatives,omitempty"`
	// Fallback says this card carries generic opening templates because the
	// profile had no projects or no grounded suggestion. Clicking one only
	// fills the draft; it never skips the confirmation gate.
	Fallback bool `json:"fallback,omitempty"`
}

// bubaoProfileState is the briefing this process already made. The frontend
// asks for it (catch-up after a missed event) and the startup goroutine
// fills it in.
var bubaoProfileState struct {
	sync.Mutex
	briefing *BubaoProfileBriefing
	started  bool
	running  bool
	recheck  bool
}

// EventUserProfileUpdated notifies frontend surfaces (such as the Welcome page)
// that the desktop user profile or its mode changed and cached suggestions
// should be reloaded.
const EventUserProfileUpdated = "user-profile-updated"

// bubaoProfileBriefingFile is what lands in the data directory.
type bubaoProfileBriefingFile struct {
	Key         string `json:"key"`
	GeneratedAt string `json:"generated_at"`
	// FactDigest is the facts this card was built from. The same day reuses
	// the card while this digest still matches.
	FactDigest string `json:"fact_digest,omitempty"`
	// ModelCalls is how many model calls this day already spent on a changed
	// digest. A wording rebuild does not add to it.
	ModelCalls int                  `json:"model_calls,omitempty"`
	Briefing   BubaoProfileBriefing `json:"briefing"`
}

// bubaoProfileStockPhrases are the sentences a card may not contain. They
// are the shells AGENTS.md calls out: a suggestion that says nothing about
// the user's own projects is not a suggestion.
var bubaoProfileStockPhrases = []string{
	"根据您的项目",
	"根据你的项目",
	"根据以上项目",
	"为您推荐",
	"为你推荐",
	"我为您推荐",
	"我为你推荐",
	"建议您",
	"建议你",
	"进一步探索",
	"全面提升",
	"可以帮您",
	"我可以帮您",
	"可以帮你",
	"我可以帮你",
	"基于您的",
	"基于你的",
	"based on your",
	"i recommend",
	"we recommend",
	"suggest that you",
	// 空壳提效：听着像建议，其实没有对象。
	"优化代码",
	"提升效率",
	"提高效率",
	"改进性能",
	"完善功能",
	"增强功能",
	"持续优化",
}

// bubaoProfileProjects reads the operator's recent projects.
//
// Only what the profile needs: name, directory, kind, tags, artifacts and
// when it was last touched. Archived projects are skipped — a project the
// operator filed away is not a live interest.
// bubaoProfileProjectsSource 是机层项目的来源。
//
// 单独拎出来是为了让「卡片建出来 → 结论沉淀进人层」这条链**测得到**：项目从
// 哪来是本机索引，测试里换掉它就能造出「有项目」的样子（生产永远是
// bubaoProfileProjects）。没有这个口子，沉淀那条路只能靠人盯代码 ——
// 而「函数写了但没人调」正是这条链最该防的那种坏。
//
// **本机项目那几路都读它**：开机建卡（bubaoProfileBriefingNow）与欢迎页的
// 卡片（ProfileTaskSuggestions）。换源只换「本机项目从哪来」这一件事，
// 别的路照旧。
//
// 欢迎页那层以前没有出口子 —— 它要本机项目才出卡片，而本机项目来自项目
// 索引（sqlite），测试里造不出来。没有这个口子，欢迎页那张卡（层 1 画像
// 驱动 / 层 2 本机项目驱动）的文案一条都验不到：那张卡的排期句跟不跟
// 协作节奏走，正是靠这条链定的。
var bubaoProfileProjectsSource = bubaoProfileProjects

func bubaoProfileProjects(a *App) (projects []BubaoProfileProject, truncation string) {
	if a == nil {
		return nil, bubaoProfileTruncationNone
	}
	// 多读一倍再筛：归档的项目也占着搜索窗口。先滤掉再算数，好项目才
	// 不会被归档的那一堆挤出去。满不满一页、有没有被 12 截断，由窗口
	// 自己说 —— 开场白按这个说法，不报整机总数。
	rows := a.SearchProjects("", bubaoProfileMaxProjects*2)
	window := bubaoProfileWindow(rows, time.Now())
	return window.Projects, window.Truncation
}

// bubaoProfileTags drops the internal tags. A tag the operator never wrote
// (fork markers, source pointers) says nothing about their work.
func bubaoProfileTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		if strings.Contains(tag, ":") || strings.HasPrefix(tag, "forked_") {
			continue
		}
		if len([]rune(tag)) > 24 {
			continue
		}
		out = append(out, tag)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// bubaoProfileArtifacts lists the files a project has produced.
func bubaoProfileArtifacts(items []ProjectSearchArtifact) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		title := strings.TrimSpace(item.Title)
		if title == "" {
			continue
		}
		out = append(out, title)
		if len(out) >= 6 {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// bubaoProfileBuild turns the projects into the profile: the main line, the
// subjects that keep coming back, the projects that went quiet, and the
// fact lines the suggestion model gets to look at.
//
// lang 是操作者的界面语言（空 = 维持今天的中文）：画像里的每一段文案
// （主线、工作线、习惯、倾向、事实表）都写在这种语言里，Lang 一并记在
// 画像上 —— 之后重算（人层合卡、截断重写事实表）与接地比对都认它。
func bubaoProfileBuild(projects []BubaoProfileProject, lang string) BubaoUserProfile {
	profile := BubaoUserProfile{
		ProjectCount: len(projects),
		Projects:     projects,
		Lang:         bubaoProfileCardLang(lang),
	}
	if len(projects) == 0 {
		return profile
	}
	profile.Focus = bubaoProfileFocus(projects, lang)
	profile.Threads = bubaoProfileThreads(projects, lang)
	for _, project := range projects {
		if bubaoProfileProjectIsStalled(project) {
			profile.Stalled = append(profile.Stalled, project.Name)
		}
	}
	profile.Habits = bubaoProfileHabits(projects, lang)
	profile.Tendency = bubaoProfileTendency(profile)
	profile.Facts = bubaoProfileFactLines(profile)
	return profile
}

// bubaoProfileFocus is the kind most of the projects share. It is the main
// line of work, not the newest project: a user with six Go projects and one
// design file is working on Go.
// bubaoProfileFocus is the main line of work: the kind most of the
// projects share. It names the shape of the work, not the machine's
// bookkeeping.
func bubaoProfileFocus(projects []BubaoProfileProject, lang string) string {
	types := bubaoProfileWorkTypes(projects, lang)
	counts := map[string]int{}
	for _, workType := range types {
		if workType.label == "" {
			continue
		}
		counts[workType.label]++
	}
	moments := bubaoProfileLabelMoments(projects, types)
	best := ""
	bestCount := 0
	for label, count := range counts {
		if bubaoProfileLabelBeats(label, count, best, bestCount, moments) {
			best = label
			bestCount = count
		}
	}
	return best
}

// bubaoProfileWorkType is what a project is, in words the operator reads.
//
// 项目的标签里混着系统的簿记标签（manual_task、recent_task、task_management
// 这些是机器写下的，操作者从没手写过一个字）。把它们直接摆给用户，用户读到
// 的是一串机器词，不是自己的活儿。所以每个项目归到一个「这类活」上 ——
// 说的是活儿的形状，不是机器的记账。
type bubaoProfileWorkType struct {
	// key 是短核心词：接地时用它找依据（「手动发起」比整句话好找）。
	key string
	// label 是给用户看的完整说法。
	label string
}

// bubaoProfileInternalTags are the machine's own bookkeeping markers. They
// say how the program stores a task, not what the operator is doing.
var bubaoProfileInternalTags = []string{
	"manual_task", "recent_task", "task_management", "task_user_created",
	"task_user_saved", "tangible_output", "task_sediment", "coding_dev",
	"remote_coding_dev",
}

// bubaoProfileInternalWorkType 是一条簿记标签在三种界面语言下的写法。
type bubaoProfileInternalWorkType struct {
	tag  string
	zh   bubaoProfileWorkType
	hant bubaoProfileWorkType
	en   bubaoProfileWorkType
}

// bubaoProfileInternalWorkTypes maps the internal markers to a phrase the
// operator can read. The order matters: the first hit wins, so the specific
// kind of work (写代码) beats the generic bookkeeping one (手动发起).
//
// 每条带三种界面语言的写法（zh / zh-Hant / en）：卡上的「这类活」跟界面语言
// 走（2026-12-16 的截图事故：英文界面读到的是中文标签）。key 是接地用的
// 短核心词，跟着语言一起换。
var bubaoProfileInternalWorkTypes = []bubaoProfileInternalWorkType{
	{
		tag:  "remote_coding_dev",
		zh:   bubaoProfileWorkType{key: "远端写代码", label: "远端写代码的活儿"},
		hant: bubaoProfileWorkType{key: "遠端寫代碼", label: "遠端寫代碼的活兒"},
		en:   bubaoProfileWorkType{key: "remote coding", label: "remote coding work"},
	},
	{
		tag:  "coding_dev",
		zh:   bubaoProfileWorkType{key: "写代码", label: "写代码的活儿"},
		hant: bubaoProfileWorkType{key: "寫代碼", label: "寫代碼的活兒"},
		en:   bubaoProfileWorkType{key: "coding", label: "coding work"},
	},
	{
		tag:  "task_user_saved",
		zh:   bubaoProfileWorkType{key: "自己存下", label: "自己存下的活儿"},
		hant: bubaoProfileWorkType{key: "自己存下", label: "自己存下的活兒"},
		en:   bubaoProfileWorkType{key: "saved", label: "work you saved"},
	},
	{
		tag:  "task_user_created",
		zh:   bubaoProfileWorkType{key: "手动发起", label: "自己手动发起的小活儿"},
		hant: bubaoProfileWorkType{key: "手動發起", label: "自己手動發起的小活兒"},
		en:   bubaoProfileWorkType{key: "started by hand", label: "small tasks you started by hand"},
	},
	{
		tag:  "manual_task",
		zh:   bubaoProfileWorkType{key: "手动发起", label: "自己手动发起的小活儿"},
		hant: bubaoProfileWorkType{key: "手動發起", label: "自己手動發起的小活兒"},
		en:   bubaoProfileWorkType{key: "started by hand", label: "small tasks you started by hand"},
	},
	{
		tag:  "task_management",
		zh:   bubaoProfileWorkType{key: "任务管理", label: "任务管理"},
		hant: bubaoProfileWorkType{key: "任務管理", label: "任務管理"},
		en:   bubaoProfileWorkType{key: "task management", label: "task management"},
	},
}

// bubaoProfileWorkTypeForLang 按界面语言取这条簿记人话的写法。
// 蒙文界面跟英文走（同 bubaoProfileCardUI 的词典边界）。
func bubaoProfileWorkTypeForLang(item bubaoProfileInternalWorkType, lang string) bubaoProfileWorkType {
	switch normalizeAppLanguageKind(bubaoProfileCardLang(lang)) {
	case appLanguageZhHant:
		return item.hant
	case appLanguageEnglish, appLanguageMongolian:
		return item.en
	default:
		return item.zh
	}
}

// bubaoProfileIsInternalTag says whether the tag is the machine's own.
func bubaoProfileIsInternalTag(tag string) bool {
	trimmed := strings.TrimSpace(tag)
	for _, item := range bubaoProfileInternalTags {
		if trimmed == item {
			return true
		}
	}
	return false
}

// bubaoProfileWorkflowTypeLabel says the kind of work from the workflow
// type. An unknown type is left out: a machine word the operator never
// wrote is not a kind of work.
//
// lang 是操作者的界面语言（空 = 维持今天的中文）：工作流名跟卡上其它文案
// 同一种语言。
func bubaoProfileWorkflowTypeLabel(project BubaoProfileProject, lang string) string {
	kind := strings.TrimSpace(project.Kind)
	if kind == "" {
		return ""
	}
	label := bubaoProfileWorkflowTypeName(kind, lang)
	if label == "" || label == kind {
		return ""
	}
	return label + bubaoProfileWorkKindSuffix(lang)
}

// bubaoProfileWorkKindSuffix 是「这类活」的说法在各个界面语言里的收尾。
func bubaoProfileWorkKindSuffix(lang string) string {
	return bubaoProfileCardUI(lang, " work", "这类活", "這類活")
}

// bubaoProfileWorkflowTypeName 是工作流类型在画像里的说法（跟界面语言）。
// zh-Hans 沿用任务命名那张表（workflowTypeLabel）；en / zh-Hant 各有一份。
func bubaoProfileWorkflowTypeName(kind string, lang string) string {
	switch normalizeAppLanguageKind(bubaoProfileCardLang(lang)) {
	case appLanguageEnglish, appLanguageMongolian:
		return bubaoProfileWorkflowTypeNameEn(kind)
	case appLanguageZhHant:
		return bubaoProfileWorkflowTypeNameHant(kind)
	default:
		return workflowTypeLabel(kind)
	}
}

// bubaoProfileWorkflowTypeNameEn 是工作流类型的英文名（与
// workflowTypeLabel 的 zh-Hans 表一一对应）。
func bubaoProfileWorkflowTypeNameEn(kind string) string {
	switch normalizeWorkflowType(kind) {
	case v2.WorkflowCoding:
		return "coding"
	case v2.WorkflowProductDesign:
		return "product design"
	case v2.WorkflowPresentationDesign:
		return "presentation design"
	case v2.WorkflowInnovation:
		return "innovation"
	case v2.WorkflowBusinessPlan:
		return "business planning"
	case v2.WorkflowTesting:
		return "testing"
	case v2.WorkflowLiteratureReview:
		return "literature review"
	case v2.WorkflowResearchReport:
		return "research reports"
	case v2.WorkflowExperimentDesign:
		return "experiment design"
	case v2.WorkflowGrantProposal:
		return "grant proposals"
	case v2.WorkflowPaperWriting:
		return "paper writing"
	case v2.WorkflowProjectProposal:
		return "project proposals"
	case v2.WorkflowEventPlanning:
		return "event planning"
	case v2.WorkflowCompetitiveAnalysis:
		return "competitive analysis"
	case v2.WorkflowBidResponse:
		return "bid responses"
	case v2.WorkflowBidReview:
		return "bid review"
	case v2.WorkflowContractReview:
		return "contract review"
	case v2.WorkflowDueDiligence:
		return "due diligence"
	case v2.WorkflowComplianceAudit:
		return "compliance audits"
	case v2.WorkflowPatentAnalysis:
		return "patent analysis"
	case v2.WorkflowPatentApplication:
		return "Chinese patent applications"
	case v2.WorkflowUSPatentApplication:
		return "US patent applications"
	case v2.WorkflowGaokaoApplication:
		return "college application advisory"
	case v2.WorkflowPaperReproduction:
		return "paper reproduction"
	case v2.WorkflowMaintenance:
		return "ops and maintenance"
	case v2.WorkflowChangjiangScholar:
		return "Changjiang Scholar applications"
	case v2.WorkflowChangjiangScholarReview:
		return "Changjiang Scholar review"
	case v2.WorkflowNSFCDistinguishedYouth:
		return "NSFC Distinguished Youth"
	case v2.WorkflowNSFCExcellentYouth:
		return "NSFC Excellent Youth"
	case v2.WorkflowNSFCYouth:
		return "NSFC Young Scientists Fund"
	case v2.WorkflowNSFCGeneral:
		return "NSFC General Program"
	case v2.WorkflowNSFCKey:
		return "NSFC Key Program"
	default:
		return kind
	}
}

// bubaoProfileWorkflowTypeNameHant 是工作流类型的繁体名。
func bubaoProfileWorkflowTypeNameHant(kind string) string {
	switch normalizeWorkflowType(kind) {
	case v2.WorkflowCoding:
		return "編碼"
	case v2.WorkflowProductDesign:
		return "產品設計"
	case v2.WorkflowPresentationDesign:
		return "PPT 設計"
	case v2.WorkflowInnovation:
		return "創新"
	case v2.WorkflowBusinessPlan:
		return "商業計劃"
	case v2.WorkflowTesting:
		return "測試"
	case v2.WorkflowLiteratureReview:
		return "文獻綜述"
	case v2.WorkflowResearchReport:
		return "研究報告"
	case v2.WorkflowExperimentDesign:
		return "實驗設計"
	case v2.WorkflowGrantProposal:
		return "基金申請"
	case v2.WorkflowPaperWriting:
		return "論文寫作"
	case v2.WorkflowProjectProposal:
		return "專案提案"
	case v2.WorkflowEventPlanning:
		return "活動策劃"
	case v2.WorkflowCompetitiveAnalysis:
		return "競品分析"
	case v2.WorkflowBidResponse:
		return "招投標"
	case v2.WorkflowBidReview:
		return "標書檢查"
	case v2.WorkflowContractReview:
		return "合同審查"
	case v2.WorkflowDueDiligence:
		return "盡職調查"
	case v2.WorkflowComplianceAudit:
		return "合規審計"
	case v2.WorkflowPatentAnalysis:
		return "專利分析"
	case v2.WorkflowPatentApplication:
		return "中國專利申請"
	case v2.WorkflowUSPatentApplication:
		return "美國專利申請"
	case v2.WorkflowGaokaoApplication:
		return "高考志願填報"
	case v2.WorkflowPaperReproduction:
		return "論文復現"
	case v2.WorkflowMaintenance:
		return "運維"
	case v2.WorkflowChangjiangScholar:
		return "長江學者申請"
	case v2.WorkflowChangjiangScholarReview:
		return "長江學者評審"
	case v2.WorkflowNSFCDistinguishedYouth:
		return "傑青"
	case v2.WorkflowNSFCExcellentYouth:
		return "優青"
	case v2.WorkflowNSFCYouth:
		return "青基"
	case v2.WorkflowNSFCGeneral:
		return "面上"
	case v2.WorkflowNSFCKey:
		return "重點"
	default:
		return kind
	}
}

// bubaoProfileInternalWorkTypeOf says what kind of work the project is, by
// its internal markers.
func bubaoProfileInternalWorkTypeOf(project BubaoProfileProject, lang string) (bubaoProfileWorkType, bool) {
	for _, item := range bubaoProfileInternalWorkTypes {
		if bubaoProfileProjectHasTag(project, item.tag) {
			return bubaoProfileWorkTypeForLang(item, lang), true
		}
	}
	return bubaoProfileWorkType{}, false
}

// bubaoProfileKindWorkType says what kind of work the project is, by its
// workflow type.
//
// 活儿类型也是同一套标记：任务模式 coding_dev 与标签 coding_dev 说的是同一件
// 事 —— 归成两类，画像里就会多出一条假的主题。
func bubaoProfileKindWorkType(project BubaoProfileProject, lang string) (bubaoProfileWorkType, bool) {
	kind := strings.TrimSpace(project.Kind)
	for _, item := range bubaoProfileInternalWorkTypes {
		if kind == item.tag {
			return bubaoProfileWorkTypeForLang(item, lang), true
		}
	}
	return bubaoProfileWorkType{}, false
}

// bubaoProfileWorkTypes says what kind of work each project is — one label
// per project.
//
// 一个项目只归一类：它身上好几个簿记标签（manual_task、recent_task、
// task_management）说的是同一件事 —— 归成三条，用户读到的就是同一句话
// 说三遍。
//
// 归类的顺序：先用用户自己写的、又不是机器标记的标签；没有才把簿记标签
// 翻成人话；再没有才看活儿类型，最后才是工作流名。一个项目只归一类。
//
// lang 是操作者的界面语言（空 = 维持今天的中文）：簿记人话和工作流名跟
// 界面语言走。
func bubaoProfileWorkTypes(projects []BubaoProfileProject, lang string) []bubaoProfileWorkType {
	out := make([]bubaoProfileWorkType, len(projects))
	for i, project := range projects {
		// 1. 用户自己写的标签。机器标记即使写在标签位上也不当展示词，
		//    落到下面的簿记人话。
		if best, ok := bubaoProfileUserTag(project, projects); ok {
			out[i] = bubaoProfileWorkType{key: best, label: best}
			continue
		}
		// 2. 簿记标签翻成人话。表内先命中先算：写代码仍先于手动发起。
		if workType, ok := bubaoProfileInternalWorkTypeOf(project, lang); ok {
			out[i] = workType
			continue
		}
		// 3. 活儿类型（任务模式）走同一张表。
		if workType, ok := bubaoProfileKindWorkType(project, lang); ok {
			out[i] = workType
			continue
		}
		// 4. 工作流名：认得的类型才算数。
		if label := bubaoProfileWorkflowTypeLabel(project, lang); label != "" {
			out[i] = bubaoProfileWorkType{key: label, label: label}
		}
	}
	return out
}

// bubaoProfileUserTag picks the tag the operator wrote themselves.
//
// 次数多的赢。次数相同，最近还在动的那个项目所带的标签赢。两个标签只活在
// 同一批活动上、分不出先后时，仍按字典序。机器标记不当手写标签。
func bubaoProfileUserTag(project BubaoProfileProject, projects []BubaoProfileProject) (string, bool) {
	counts := map[string]int{}
	for _, item := range projects {
		seen := map[string]bool{}
		for _, tag := range item.Tags {
			trimmed := strings.TrimSpace(tag)
			if trimmed == "" || bubaoProfileIsInternalTag(trimmed) || seen[trimmed] {
				continue
			}
			seen[trimmed] = true
			counts[trimmed]++
		}
	}
	best, bestCount := "", 0
	for _, tag := range project.Tags {
		trimmed := strings.TrimSpace(tag)
		if trimmed == "" || bubaoProfileIsInternalTag(trimmed) {
			continue
		}
		count := counts[trimmed]
		if best == "" || count > bestCount {
			best, bestCount = trimmed, count
			continue
		}
		if count < bestCount {
			continue
		}
		cmp := bubaoProfileTagRecencyCmp(trimmed, best, projects)
		if cmp > 0 || (cmp == 0 && trimmed < best) {
			best, bestCount = trimmed, count
		}
	}
	if best == "" {
		return "", false
	}
	return best, true
}

// bubaoProfileTypeFor says which kind of work this project is, within the
// profile it belongs to. 标签语言跟画像自己的 Lang 走：接地时两边必须是
// 同一种语言的同一句话。
func bubaoProfileTypeFor(project BubaoProfileProject, profile BubaoUserProfile) (bubaoProfileWorkType, bool) {
	types := bubaoProfileWorkTypes(profile.Projects, profile.Lang)
	for i, item := range profile.Projects {
		if item.Path != project.Path || item.Name != project.Name {
			continue
		}
		if i < len(types) && types[i].label != "" {
			return types[i], true
		}
		return bubaoProfileWorkType{}, false
	}
	return bubaoProfileWorkType{}, false
}

// bubaoProfileThread is one kind of work and how many projects show it.
type bubaoProfileThread struct {
	// label 是给用户看的说法。
	label string
	// count 是有几个项目是这一类。
	count int
}

// bubaoProfileThreadsCounted counts the kinds of work the projects show.
//
// 一个项目只算一次：同一个项目身上好几个簿记标签（manual_task、
// recent_task、task_management）说的是同一件事 —— 数成三条，用户读到的
// 就是同一句话说三遍。
func bubaoProfileThreadsCounted(projects []BubaoProfileProject, limit int, lang string) []bubaoProfileThread {
	types := bubaoProfileWorkTypes(projects, lang)
	counts := map[string]int{}
	for _, item := range types {
		if item.label == "" {
			continue
		}
		counts[item.label]++
	}
	moments := bubaoProfileLabelMoments(projects, types)
	items := make([]bubaoProfileThread, 0, len(counts))
	for label, count := range counts {
		items = append(items, bubaoProfileThread{label: label, count: count})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].count != items[j].count {
			return items[i].count > items[j].count
		}
		left, leftOK := moments[items[i].label]
		right, rightOK := moments[items[j].label]
		if leftOK != rightOK {
			return leftOK
		}
		if leftOK && !left.Equal(right) {
			return left.After(right)
		}
		return items[i].label < items[j].label
	})
	out := make([]bubaoProfileThread, 0, len(items))
	for _, item := range items {
		if item.count < 2 {
			break
		}
		out = append(out, item)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// bubaoProfileThreads are the kinds of work that show up in more than one
// project.
func bubaoProfileThreads(projects []BubaoProfileProject, lang string) []string {
	threads := bubaoProfileThreadsCounted(projects, 4, lang)
	out := make([]string, 0, len(threads))
	for _, thread := range threads {
		out = append(out, thread.label)
	}
	return out
}

// bubaoProfileRepeatedWorkLines 把真在重复的活写成「名字（N 个项目都有）」。
//
// 只列同名组与用户自己写的共享标签；簿记/工作流标签不是「反复做的活」，
// 不在这里说。lang 是操作者的界面语言（空 = 维持今天的中文）。
func bubaoProfileRepeatedWorkLines(projects []BubaoProfileProject, lang string) []string {
	repeats := bubaoProfileRealRepeats(projects, lang)
	if len(repeats) == 0 {
		return nil
	}
	out := make([]string, 0, len(repeats))
	for _, repeat := range repeats {
		out = append(out, bubaoProfileCardUI(lang,
			fmt.Sprintf("%s (in %d projects)", repeat.Label, repeat.Count),
			fmt.Sprintf("%s（%d 个项目都有）", repeat.Label, repeat.Count),
			fmt.Sprintf("%s（%d 個專案都有）", repeat.Label, repeat.Count)))
	}
	return out
}

// bubaoProfileShippedCounts counts the projects that produced something and
// the ones that did not.
func bubaoProfileShippedCounts(projects []BubaoProfileProject) (started int, shipped int) {
	for _, project := range projects {
		if project.HasOutput || len(project.Artifacts) > 0 {
			shipped++
		} else {
			started++
		}
	}
	return started, shipped
}

// bubaoProfileDocumentExts are the deliverables that are prose: they are
// written by hand, every time.
var bubaoProfileDocumentExts = map[string]bool{
	"pdf": true, "doc": true, "docx": true, "md": true, "txt": true,
	"ppt": true, "pptx": true, "xls": true, "xlsx": true, "csv": true,
	"rtf": true, "odt": true,
}

// bubaoProfileArtifactShape says what the operator actually hands over:
// documents or engineering files. Each shape has its own wasted time.
func bubaoProfileArtifactShape(projects []BubaoProfileProject) (docs int, code int, kinds []string) {
	seen := map[string]bool{}
	for _, project := range projects {
		for _, artifact := range project.Artifacts {
			ext := strings.ToLower(filepath.Ext(artifact))
			ext = strings.TrimPrefix(ext, ".")
			if ext == "" {
				continue
			}
			if !seen[ext] {
				seen[ext] = true
				kinds = append(kinds, ext)
			}
			if bubaoProfileDocumentExts[ext] {
				docs++
			} else {
				code++
			}
		}
	}
	sort.Strings(kinds)
	return docs, code, kinds
}

// bubaoProfileHabits reads the working habits out of the projects.
//
// 习惯不是「这个项目叫什么」，是**模式**：同一类活反复出现、开工比收尾多、
// 产出清一色是文档、冷掉的项目没人接着管。用户自己往往说不出来，画像说
// 出来，建议才有着落。
//
// 每一条都是事实，不带判断：判断留给「倾向」那一段。
//
// lang 是操作者的界面语言（空 = 维持今天的中文）：习惯行是卡上「你的工作
// 习惯」那一段，跟着界面语言走。人层顶行（bubao_profile_human_card.go）
// 靠这几句的**开头**认机层那一条 —— 各语言的开头必须与那边的 prefix 表
// 一字不差。
func bubaoProfileHabits(projects []BubaoProfileProject, lang string) []string {
	if len(projects) == 0 {
		return nil
	}
	var habits []string
	// 1. 同一类活反复出现 —— 最值钱的一条：重复的部分本来就不用人天天做。
	// 只认真重复（同名组 / 用户共享标签），簿记标签只是工作类型。
	if repeated := bubaoProfileRepeatedWorkLines(projects, lang); len(repeated) > 0 {
		habits = append(habits, bubaoProfileCardUI(lang,
			"You keep repeating the same kind of work: "+strings.Join(repeated, ", "),
			"你反复在做同一类活："+strings.Join(repeated, "、"),
			"你反覆在做同一類活："+strings.Join(repeated, "、")))
	}
	// 2. 开工比收尾多。
	started, shipped := bubaoProfileShippedCounts(projects)
	if started > 0 && started > shipped {
		habits = append(habits, bubaoProfileCardUI(lang,
			fmt.Sprintf("Only %d of the %d projects you opened produced anything", shipped, len(projects)),
			fmt.Sprintf("这几个项目里只有 %d 个做出了东西（开了 %d 个）", shipped, len(projects)),
			fmt.Sprintf("這幾個專案裡只有 %d 個做出了東西（開了 %d 個）", shipped, len(projects))))
	}
	// 3. 产出是什么形状：文档还是工程件。
	docs, code, kinds := bubaoProfileArtifactShape(projects)
	if docs > 0 && code == 0 {
		habits = append(habits, bubaoProfileCardUI(lang,
			fmt.Sprintf("Your output is all documents (%s)", strings.Join(kinds, ", ")),
			fmt.Sprintf("你的产出清一色是文档（%s）", strings.Join(kinds, "、")),
			fmt.Sprintf("你的產出清一色是文件（%s）", strings.Join(kinds, "、"))))
	} else if code > 0 && docs == 0 && len(projects) > 1 {
		habits = append(habits, bubaoProfileCardUI(lang,
			fmt.Sprintf("Your output is all engineering files (%s) — not a single document among them", strings.Join(kinds, ", ")),
			fmt.Sprintf("你的产出都是工程件（%s），文档类的产出一个都没有", strings.Join(kinds, "、")),
			fmt.Sprintf("你的產出都是工程件（%s），文件類的產出一個都沒有", strings.Join(kinds, "、"))))
	}
	// 4. 冷掉的持续项目没人接着管（一次性已完结的单轮任务不算搁置）。
	var stalled []string
	for _, project := range projects {
		if bubaoProfileProjectIsStalled(project) {
			stalled = append(stalled, project.Name)
		}
	}
	if len(stalled) > 0 {
		habits = append(habits, bubaoProfileCardUI(lang,
			fmt.Sprintf("\"%s\" has been cold for a long time and nothing has picked it back up", strings.Join(stalled, ", ")),
			fmt.Sprintf("「%s」冷了很久，一直没人接着管", strings.Join(stalled, "、")),
			fmt.Sprintf("「%s」冷了很久，一直沒人接著管", strings.Join(stalled, "、"))))
	}
	// 5. 只有一个项目：活儿全压在这儿。
	if len(projects) == 1 {
		habits = append(habits, bubaoProfileCardUI(lang,
			fmt.Sprintf("This machine has just one project, \"%s\" — your work all sits here", projects[0].Name),
			fmt.Sprintf("这台机器上只有「%s」一个项目，你的活儿都压在这儿", projects[0].Name),
			fmt.Sprintf("這台機器上只有「%s」一個專案，你的活兒都壓在這裡", projects[0].Name)))
	}
	return habits
}

// bubaoProfileTendency says what the habits predict about this operator.
//
// 这是**推断**：所以它只说倾向，不下结论，也不点名项目。真正的落点留给
// 建议 —— 每一条建议都要落在画像里的某个项目上。
//
// 语言跟画像自己的 Lang 走：倾向是卡上的一行，也是守门层「依据母题」的
// 来处，模型写的依据要能跟它接上。
func bubaoProfileTendency(profile BubaoUserProfile) string {
	lang := profile.Lang
	switch bubaoProfileClassOf(profile) {
	case bubaoProfileClassSchedule:
		repeat, _ := bubaoProfileScheduleRepeat(profile)
		return bubaoProfileScheduleTendency(repeat, lang)
	case bubaoProfileClassFinish:
		return bubaoProfileCardUI(lang,
			"What you are short of right now is finishing what you already opened, not opening more — pick one and finish it; that saves more time than starting another.",
			"你眼下更缺的是把手上这些收尾，不是再开新的 —— 先挑一件做完，比再开一件更省时间。",
			"你眼下更缺的是把手上這些收尾，不是再開新的 —— 先挑一件做完，比再開一件更省時間。")
	case bubaoProfileClassCloseout:
		return bubaoProfileCardUI(lang,
			"Your work gets finished but then sits — wrap up and hand one off while it is still fresh so it stops going cold.",
			"你的活儿会做完但容易搁置 —— 趁还记得，先挑一件收尾交接，别让它继续冷下去。",
			"你的活兒會做完但容易擱置 —— 趁還記得，先挑一件收尾交接，別讓它繼續冷下去。")
	case bubaoProfileClassVisibleResult:
		return bubaoProfileCardUI(lang,
			"Your work is concentrated in one project — the useful next step is to turn it into a result you can actually look at.",
			"你的活儿集中在一个项目上 —— 眼下适合把它做出一个能看的结果。",
			"你的活兒集中在一個專案上 —— 眼下適合把它做出一個能看的結果。")
	case bubaoProfileClassRecentVisible:
		return bubaoProfileCardUI(lang,
			"Your projects are scattered with no obvious repeat — start by turning the most recent one into a result you can actually look at.",
			"你的项目分散、没有明显重复 —— 眼下适合先把最近这一个做出能看的结果。",
			"你的專案分散、沒有明顯重複 —— 眼下適合先把最近這一個做出能看的結果。")
	default:
		return ""
	}
}

// bubaoProfileFactLines are the lines the suggestion model reads. Every
// suggestion has to grow out of one of them.
//
// 语言跟画像自己的 Lang 走：模型被要求按界面语言写卡（语言契约），事实表
// 里的「类型」「习惯」等说法跟着同一种语言，模型的 why 才能把依据接回到
// 这几行上（接地是逐字比对）。
func bubaoProfileFactLines(profile BubaoUserProfile) []string {
	lang := profile.Lang
	var facts []string
	workTypes := bubaoProfileWorkTypes(profile.Projects, lang)
	for index, project := range profile.Projects {
		var parts []string
		// 只摆人话：机器词（coding_dev 这种任务模式名）进了事实表，模型就
		// 会照抄 —— 照抄的那句会被守门丢掉，好建议白白没了。
		if index < len(workTypes) && workTypes[index].label != "" {
			parts = append(parts, bubaoProfileCardUI(lang, "type "+workTypes[index].label, "类型 "+workTypes[index].label, "類型 "+workTypes[index].label))
		}
		if len(project.Artifacts) > 0 {
			parts = append(parts, bubaoProfileCardUI(lang,
				"output "+strings.Join(project.Artifacts, ", "),
				"产出 "+strings.Join(project.Artifacts, "、"),
				"產出 "+strings.Join(project.Artifacts, "、")))
		}
		if project.LastActivity != "" {
			parts = append(parts, bubaoProfileCardUI(lang,
				"last activity "+project.LastActivity,
				"最近活动 "+project.LastActivity,
				"最近活動 "+project.LastActivity))
		}
		if project.EntryCount > 0 {
			parts = append(parts, bubaoProfileCardUI(lang,
				fmt.Sprintf("%d entries", project.EntryCount),
				fmt.Sprintf("记录 %d 条", project.EntryCount),
				fmt.Sprintf("記錄 %d 條", project.EntryCount)))
		}
		line := bubaoProfileCardUI(lang,
			fmt.Sprintf("project \"%s\" (dir %s)", project.Name, project.Path),
			fmt.Sprintf("项目「%s」（目录 %s）", project.Name, project.Path),
			fmt.Sprintf("專案「%s」（目錄 %s）", project.Name, project.Path))
		if len(parts) > 0 {
			line += bubaoProfileCardUI(lang, ": ", "：", "：") + strings.Join(parts, bubaoProfileCardUI(lang, "; ", "；", "；"))
		}
		facts = append(facts, clipBubaoRunes(line, bubaoProfileFactMaxRunes))
	}
	if repeats := bubaoProfileRealRepeats(profile.Projects, lang); len(repeats) > 0 {
		labels := make([]string, 0, len(repeats))
		for _, repeat := range repeats {
			labels = append(labels, repeat.Label)
		}
		facts = append(facts, bubaoProfileCardUI(lang,
			"repeated work: "+strings.Join(labels, ", "),
			"反复做的是："+strings.Join(labels, "、"),
			"反覆做的是："+strings.Join(labels, "、")))
	}
	if profile.Focus != "" {
		facts = append(facts, bubaoProfileCardUI(lang,
			"most projects are "+profile.Focus,
			"多数项目都是 "+profile.Focus,
			"多數專案都是 "+profile.Focus))
	}
	if len(profile.Stalled) > 0 {
		facts = append(facts, bubaoProfileCardUI(lang,
			"projects quiet for a long time: "+strings.Join(profile.Stalled, ", "),
			"很久没动的项目："+strings.Join(profile.Stalled, "、"),
			"很久沒動的專案："+strings.Join(profile.Stalled, "、")))
	}
	if len(profile.Habits) > 0 {
		facts = append(facts, bubaoProfileCardUI(lang,
			"the user's work habits: "+strings.Join(profile.Habits, "; "),
			"用户的工作习惯："+strings.Join(profile.Habits, "；"),
			"用戶的工作習慣："+strings.Join(profile.Habits, "；")))
	}
	if profile.Tendency != "" {
		facts = append(facts, bubaoProfileCardUI(lang,
			"what these habits suggest to do next: "+profile.Tendency,
			"从这些习惯看出的倾向："+profile.Tendency,
			"從這些習慣看出的傾向："+profile.Tendency))
	}
	if len(profile.Scheduled) > 0 {
		var names []string
		for _, item := range profile.Scheduled {
			names = append(names, clipBubaoRunes(item, 40))
			if len(names) >= 8 {
				break
			}
		}
		facts = append(facts, bubaoProfileCardUI(lang,
			"already scheduled as timed tasks (do not suggest scheduling them again): "+strings.Join(names, "; "),
			"已经排了定时任务的活（不要再建议把它们排成定时任务）："+strings.Join(names, "；"),
			"已經排了定時任務的活（不要再建議把它們排成定時任務）："+strings.Join(names, "；")))
	}
	return facts
}

// bubaoProfileProjectCountPatternZh finds the project count a greeting claims
// in Chinese（「N 个项目」）。繁体同形认（個/專案）：zh-Hant 卡的开场白是
// 繁体的，校验认不出它的词形，capped 模式下模型的开场白会被整句换成宿主
// 那句 —— 那句也是繁体（同一条链），只是白问一次模型。
var bubaoProfileProjectCountPatternZh = regexp.MustCompile(`(\d+)\s*[个個]\s*(?:项目|專案)`)

// bubaoProfileProjectCountPatternEn finds the same claim in English（"N
// projects"）。校验跟开场白的语言走：数字校验认的词形和模型被要求写的
// 语言不是同一种的话，英文开场白的数字永远匹配不上，模型的话会被整句
// 换成宿主那句 —— 那句也是英文（同一条链），只是白问一次模型。
var bubaoProfileProjectCountPatternEn = regexp.MustCompile(`(\d+)\s*projects?\b`)

// bubaoProfileProjectCountPatternFor 按界面语言取数字校验的词形。
func bubaoProfileProjectCountPatternFor(lang string) *regexp.Regexp {
	switch normalizeAppLanguageKind(bubaoProfileCardLang(lang)) {
	case appLanguageEnglish, appLanguageMongolian:
		return bubaoProfileProjectCountPatternEn
	default:
		return bubaoProfileProjectCountPatternZh
	}
}

// bubaoProfileGreetingCountMatches says whether the greeting counts the
// projects right.
//
// 开场白里写错项目数，用户一眼就看见卡上自相矛盾（开场白说 11 个，紧挨着
// 的摘要说 12 个）。数不对就用宿主那句 —— 它数得准。
func bubaoProfileGreetingCountMatches(greeting string, profile BubaoUserProfile, lang string) bool {
	truncation := bubaoProfileNormalizeTruncation(profile.Truncation)
	matches := bubaoProfileProjectCountPatternFor(lang).FindAllStringSubmatch(greeting, -1)
	machine := bubaoProfileMachineTotalPatternFor(lang).MatchString(greeting)
	switch truncation {
	case bubaoProfileTruncationPageFull:
		// 「最近这些」不带数字才过。整机总数、以及任何「N 个项目」，都不过。
		return !machine && len(matches) == 0
	case bubaoProfileTruncationCapped:
		// 每一个数都得是窗口长度。没写数、或写成整机总数，都不过。
		if machine || len(matches) == 0 {
			return false
		}
		want := strconv.Itoa(len(profile.Projects))
		for _, match := range matches {
			if match[1] != want {
				return false
			}
		}
		return true
	default:
		if profile.ProjectCount <= 0 {
			return true
		}
		for _, match := range matches {
			if match[1] != strconv.Itoa(profile.ProjectCount) {
				return false
			}
		}
		return true
	}
}

// bubaoProfileGreeting is 布宝's own line for the card. It names the
// projects: a greeting that says nothing about the user's own work is a
// template, and templates are what AGENTS.md keeps banning.
//
// lang 是操作者的界面语言（空 = 维持今天的中文）：开场白是卡片文案，
// 跟界面语言走，不跟事实表的语言走。
func bubaoProfileGreeting(profile BubaoUserProfile, lang string) string {
	if len(profile.Projects) == 0 {
		return ""
	}
	// 最近动过的那个按时间比，不按字符串：带时区偏移的时刻，字典序会说反。
	newest, ok := bubaoProfileMostRecent(profile.Projects, nil)
	if !ok {
		return ""
	}
	recency := ""
	if strings.TrimSpace(newest.LastActivity) != "" {
		recency = bubaoProfileCardUI(lang, fmt.Sprintf(", most recently in \"%s\"", newest.Name), fmt.Sprintf("，最近在动「%s」", newest.Name), fmt.Sprintf("，最近在動「%s」", newest.Name))
	}
	switch bubaoProfileNormalizeTruncation(profile.Truncation) {
	case bubaoProfileTruncationPageFull:
		// 搜索满了一页：不说整机总数，也不说「最近看的 12 个」。
		if recency == "" {
			return bubaoProfileCardUI(lang, "Among these recent projects, I picked a few things worth continuing.", "最近这些项目里，我挑了几件能接着做的事。", "最近這些專案裡，我挑了幾件能接著做的事。")
		}
		return bubaoProfileCardUI(lang,
			fmt.Sprintf("Among these recent projects%s — I picked a few things worth continuing.", recency),
			fmt.Sprintf("最近这些项目里%s。我从里面挑了几件能接着做的事。", recency),
			fmt.Sprintf("最近這些專案裡%s。我從裡面挑了幾件能接著做的事。", recency))
	case bubaoProfileTruncationCapped:
		count := len(profile.Projects)
		if recency == "" {
			return bubaoProfileCardUI(lang,
				fmt.Sprintf("The %d projects I looked at recently — I picked a few things worth continuing from them.", count),
				fmt.Sprintf("最近看的 %d 个项目。我从里面挑了几件能接着做的事。", count),
				fmt.Sprintf("最近看的 %d 個專案。我從裡面挑了幾件能接著做的事。", count))
		}
		return bubaoProfileCardUI(lang,
			fmt.Sprintf("The %d projects I looked at recently%s — I picked a few things worth continuing from them.", count, recency),
			fmt.Sprintf("最近看的 %d 个项目%s。我从里面挑了几件能接着做的事。", count, recency),
			fmt.Sprintf("最近看的 %d 個專案%s。我從裡面挑了幾件能接著做的事。", count, recency))
	default:
		// 只有窗口没被截断、而且真的只有一个项目时，才说「这台机器上只有」。
		if len(profile.Projects) == 1 {
			return bubaoProfileCardUI(lang,
				fmt.Sprintf("This machine has just one project, \"%s\" — I took a look at where it stands.", newest.Name),
				fmt.Sprintf("这台机器上只有「%s」一个项目，我先看了看它现在的样子。", newest.Name),
				fmt.Sprintf("這台機器上只有「%s」一個專案，我先看了看它現在的樣子。", newest.Name))
		}
		if recency == "" {
			return bubaoProfileCardUI(lang,
				fmt.Sprintf("This machine has %d projects. I picked a few things worth continuing from them.", len(profile.Projects)),
				fmt.Sprintf("这台机器上有 %d 个项目。我从里面挑了几件能接着做的事。", len(profile.Projects)),
				fmt.Sprintf("這台機器上有 %d 個專案。我從裡面挑了幾件能接著做的事。", len(profile.Projects)))
		}
		return bubaoProfileCardUI(lang,
			fmt.Sprintf("This machine has %d projects%s — I picked a few things worth continuing from them.", len(profile.Projects), recency),
			fmt.Sprintf("这台机器上有 %d 个项目%s。我从里面挑了几件能接着做的事。", len(profile.Projects), recency),
			fmt.Sprintf("這台機器上有 %d 個專案%s。我從裡面挑了幾件能接著做的事。", len(profile.Projects), recency))
	}
}

// bubaoProfileKey identifies a briefing: the same day and the same projects
// mean the same card. The operator should not get the same card twice a day,
// and a new project means a new card.
//
// lang 也进 key：卡上的文案是按界面语言生成的，换语言就该重做这张卡，
// 而不是把早上那句另一种语言的卡再摆出来。日期解析（bubaoProfileKeyDay）
// 只看「profile-」前缀与头 10 个字符，后面多一段不破坏它。
func bubaoProfileKey(projects []BubaoProfileProject, lang string) string {
	paths := make([]string, 0, len(projects))
	for _, project := range projects {
		paths = append(paths, project.Path+"|"+project.Name)
	}
	sort.Strings(paths)
	sum := sha256.Sum256([]byte(strings.Join(paths, "\n")))
	return "profile-" + bubaoProfileToday() + "-" + bubaoProfileCardLang(lang) + "-" + hex.EncodeToString(sum[:6])
}

// bubaoProfileToday is the day the card of the day belongs to.
func bubaoProfileToday() string {
	return time.Now().Format("2006-01-02")
}

// bubaoProfileKeyDay says which day a card key belongs to.
//
// key 的形状是 profile-<日期>-<语言>-<哈希>（语言段是 v9 之后才有的，旧卡
// 没有这段）：日期从 key 里读出来 —— 老卡（还没有 day 字段的那些）也认得。
func bubaoProfileKeyDay(key string) string {
	trimmed := strings.TrimSpace(key)
	if !strings.HasPrefix(trimmed, "profile-") {
		return ""
	}
	rest := strings.TrimPrefix(trimmed, "profile-")
	if len(rest) < len("2006-01-02") {
		return ""
	}
	day := rest[:len("2006-01-02")]
	if _, err := time.Parse("2006-01-02", day); err != nil {
		return ""
	}
	return day
}

// bubaoProfileBriefingDay says which day a card belongs to.
func bubaoProfileBriefingDay(briefing BubaoProfileBriefing) string {
	if day := strings.TrimSpace(briefing.Day); day != "" {
		return day
	}
	return bubaoProfileKeyDay(briefing.Key)
}

// bubaoProfileSuggestionGrounded says whether a suggestion really comes out
// of the profile: it has to name a project the profile knows.
func bubaoProfileSuggestionGrounded(suggestion BubaoProfileSuggestion, profile BubaoUserProfile) bool {
	if len(profile.Projects) == 0 {
		return false
	}
	_, ok := bubaoProfileProjectFor(suggestion, profile)
	return ok
}

// bubaoProfileBasisMotifs are the words the profile itself uses. A "why"
// line leaning on one of them points at the profile; a line leaning on nothing
// the profile said is the model's own guess.
//
// 每个词都来自画像自己的句子（习惯与倾向那两段），所以这条守门不会凭空
// 造出一个画像里没有的「依据」。画像跟着界面语言走，母题表也就三种语言的
// 词形都收 —— 前置条件（母题先出现在画像自己的话里）保证多收的词形不会
// 误放：画像没说过的语言里，那个词形两头都凑不齐。
var bubaoProfileBasisMotifs = []string{
	// zh-Hans（与 zh-Hant 同形的词放这一段，繁体段只收异形词）
	"反复", "同一类", "重复", "做出", "做完", "开了", "产出", "文档",
	"工程件", "冷了", "冷下", "没人接着管", "一个项目", "收尾", "排期",
	"定时任务",
	// zh-Hant 异形词形（繁体卡的两段是繁体的）
	"反覆", "重複", "開了", "產出", "文件", "沒人接著管", "一個專案",
	"排程", "定時任務",
	// English word shapes
	"repeat", "the same kind", "produced", "finished", "finishing", "opened",
	"output", "documents", "engineering files", "cold", "picked it back up",
	"one project", "wrap-up", "scheduled",
}

// bubaoProfileWhyGrounded says whether the "why" line points at the project
// this suggestion is about, or at a pattern the profile itself stated.
//
// 卡上写给用户看的是「为什么是现在」。这句话得指着**这件活所在的那个项目**
// （或画像自己说过的模式）：依据说别的项目，理由就跟活儿对不上 —— 用户
// 点下去会发现「因为 A」却在 B 里干活，那比没有理由更坏。
func bubaoProfileWhyGrounded(why string, project BubaoProfileProject, profile BubaoUserProfile) bool {
	trimmed := strings.TrimSpace(why)
	if trimmed == "" {
		return false
	}
	resolved := strings.TrimSpace(project.Name)
	mentionsResolved := resolved != "" && strings.Contains(trimmed, resolved)
	if !mentionsResolved {
		// 依据里只点了别的项目 = 理由跟这件活对不上，直接不算依据。
		// （提了这件活的项目、顺带比了另一个项目 —— 那条留着。）
		for _, other := range profile.Projects {
			name := strings.TrimSpace(other.Name)
			if name == "" || name == resolved {
				continue
			}
			// 「报表」是「报表工具」的一部分，不算点了别的项目。
			if resolved != "" && strings.Contains(resolved, name) {
				continue
			}
			if strings.Contains(trimmed, name) {
				return false
			}
		}
	}
	if mentionsResolved {
		return true
	}
	// 这件活是哪一类：依据点了这一类，接得上。类名是宿主写的卡上文案，
	// 模型转述时英文会带大小写变化 —— 这两处按小写比（中文不受影响）。
	lowered := strings.ToLower(trimmed)
	if workType, ok := bubaoProfileTypeFor(project, profile); ok {
		if strings.Contains(lowered, strings.ToLower(workType.label)) || strings.Contains(lowered, strings.ToLower(workType.key)) {
			return true
		}
	}
	// 反复出现的那一类活：前提是这个项目确实是这一类。
	for _, thread := range profile.Threads {
		if thread == "" || !strings.Contains(lowered, strings.ToLower(thread)) {
			continue
		}
		if bubaoProfileProjectIsType(project, profile, thread) {
			return true
		}
	}
	// 画像自己说过的模式词：那是整个画像的规律，跟具体哪个项目无关。
	// 母题两头（画像的话、模型的依据）都按小写比。
	basis := profile.Tendency
	for _, habit := range profile.Habits {
		basis += "\n" + habit
	}
	basisLower := strings.ToLower(basis)
	for _, motif := range bubaoProfileBasisMotifs {
		motifLower := strings.ToLower(motif)
		if strings.Contains(basisLower, motifLower) && strings.Contains(lowered, motifLower) {
			return true
		}
	}
	return false
}

// bubaoProfileSuggestionStock says whether a suggestion (or the greeting)
// is one of the empty shells.
func bubaoProfileSuggestionStock(text string) bool {
	lowered := strings.ToLower(text)
	for _, phrase := range bubaoProfileStockPhrases {
		if strings.Contains(text, phrase) || strings.Contains(lowered, strings.ToLower(phrase)) {
			return true
		}
	}
	return false
}

// bubaoProfileSuggestionIsQuestion says whether the instruction is a question
// instead of a handout. A question would be read as "ask about the status of
// that task" — the very mistake AGENTS.md keeps catching.
func bubaoProfileSuggestionIsQuestion(prompt string) bool {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return false
	}
	runes := []rune(trimmed)
	last := runes[len(runes)-1]
	return last == '?' || last == '？'
}

// bubaoProfileSuggestionsFromRules is the offline path: the suggestions come
// out of the profile without a model.
//
// 每一条都是**一件能省下以后时间的活**：把重复的交给排期、把冷掉的交接
// 掉、把开了没收尾的做完、把没说明的补上。规则也读画像，只是没有模型。
func bubaoProfileSuggestionsFromRules(profile BubaoUserProfile) []BubaoProfileSuggestion {
	return bubaoProfileSuggestionsFromRulesWith(profile, bubaoProfileHumanTone{}, "")
}

// bubaoProfileSuggestionsFromRulesWith 是规则兜底，带上人层影响措辞的那两样。
//
// 首条始终落在赢的那一类；当赢的那一类不是 closeout 且项目不止一个时，再从
// 其余活跃方向里补齐最多 3 条、落在不同项目上的高价值建议，避免卡上只有一条
// 单调的旧项目提醒。
//
// tone 为空时与 bubaoProfileSuggestionsFromRules 逐字一致 —— shadow /
// off 下画像**不影响推荐**（§18.1），那时候它给的就是空的。
//
// lang 是操作者的界面语言（空 = 中文）。
func bubaoProfileSuggestionsFromRulesWith(profile BubaoUserProfile, tone bubaoProfileHumanTone, lang string) []BubaoProfileSuggestion {
	class := bubaoProfileClassOf(profile)
	if class == "" {
		return nil
	}
	// 赢的那一类没有合格项目就不出，不改落到别的类。
	project, ok := bubaoProfileProjectForClass(profile, class)
	if !ok {
		return nil
	}
	out := []BubaoProfileSuggestion{bubaoProfileRuleSuggestion(class, project, profile, tone, lang)}
	if class == bubaoProfileClassCloseout || len(profile.Projects) < 2 {
		return out
	}
	usedProjects := map[string]bool{bubaoProfileProjectKey(project): true}
	usedClasses := map[string]bool{class: true}
	extraClasses := []string{
		bubaoProfileClassFinish,
		bubaoProfileClassSchedule,
		bubaoProfileClassRecentVisible,
		bubaoProfileClassContentPiece,
		bubaoProfileClassNewsBrief,
	}
	for _, extraClass := range extraClasses {
		if len(out) >= bubaoProfileMaxDefaultSuggestions {
			break
		}
		if usedClasses[extraClass] {
			continue
		}
		extraProject, found := bubaoProfileProjectForClassExcluding(profile, extraClass, usedProjects)
		if !found {
			continue
		}
		if (extraClass == bubaoProfileClassRecentVisible || extraClass == bubaoProfileClassContentPiece || extraClass == bubaoProfileClassNewsBrief) && extraProject.Stale {
			continue
		}
		out = append(out, bubaoProfileRuleSuggestion(extraClass, extraProject, profile, tone, lang))
		usedProjects[bubaoProfileProjectKey(extraProject)] = true
		usedClasses[extraClass] = true
	}
	return out
}

// bubaoProfileProjectHasTag says whether a project carries one tag.
func bubaoProfileProjectHasTag(project BubaoProfileProject, tag string) bool {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return false
	}
	for _, item := range project.Tags {
		if strings.TrimSpace(item) == tag {
			return true
		}
	}
	return false
}

// bubaoProfileProjectIsType says whether the project is this kind of work.
func bubaoProfileProjectIsType(project BubaoProfileProject, profile BubaoUserProfile, label string) bool {
	workType, ok := bubaoProfileTypeFor(project, profile)
	if !ok {
		return false
	}
	return workType.label == label
}

// bubaoProfileTopThreads keeps the first few threads: a line that names
// four kinds of work reads like a list, not like a read of the user.
func bubaoProfileTopThreads(threads []string, limit int) []string {
	if limit <= 0 || len(threads) <= limit {
		return threads
	}
	return threads[:limit]
}

// bubaoProfileInternalMarkers are the machine's own words. A card that
// shows them to the operator is showing bookkeeping, not their work — and
// a sentence that names them is a sentence the model copied out of the
// fact sheet, not one it wrote for the user.
var bubaoProfileInternalMarkers = []string{
	"manual_task", "recent_task", "task_management", "task_user_created",
	"task_user_saved", "tangible_output", "task_sediment", "coding_dev",
	"remote_coding_dev", "source:", "forked_",
}

// bubaoProfileLeaksInternals says whether the sentence shows the operator
// a machine marker instead of their own work.
func bubaoProfileLeaksInternals(text string) bool {
	lowered := strings.ToLower(strings.TrimSpace(text))
	if lowered == "" {
		return false
	}
	for _, marker := range bubaoProfileInternalMarkers {
		if strings.Contains(lowered, marker) {
			return true
		}
	}
	return false
}

// bubaoProfileSystemPrompt tells the model what it may write.
//
// The prompt names what a good card looks like and what a bad one looks
// like, but it never writes a sample suggestion: a model handed a sample
// copies the sample (the same reason the reply prompt carries no template
// sentences).
func bubaoProfileGreetingGuide(profile BubaoUserProfile) string {
	switch bubaoProfileNormalizeTruncation(profile.Truncation) {
	case bubaoProfileTruncationPageFull:
		return "说最近这些项目，不要说这台机器上一共有几个，也不要写「最近看的 N 个」。"
	case bubaoProfileTruncationCapped:
		return fmt.Sprintf("说最近看的 %d 个项目，不要说这台机器上一共有几个。", len(profile.Projects))
	default:
		if profile.ProjectCount <= 1 {
			return "说这台机器上只有这一个项目。"
		}
		return fmt.Sprintf("说他手上有 %d 个项目。", profile.ProjectCount)
	}
}

// bubaoProfileOutputLanguageGuide tells the model which language the card is
// written in.
//
// 卡上的建议是写给操作者看的，语言跟操作者的界面语言走，不跟事实表走
// —— 事实表是宿主用中文拼的，跟着它写，英文界面就会收到一张中文卡
// （2026-12-16 的截图事故）。中文（简体）维持「跟事实语言」那句：事实
// 本来就是中文的，模型照着写最稳。蒙文界面的词典只覆盖界面框架文案，
// 模型的自由文本没有词典可查，跟英文走同一条路。专名（项目名、目录、
// 路径）任何语言下都保留原文 —— prompt 要能直接落到那个项目上，守门也
// 靠项目名认这条建议是不是接地。
func bubaoProfileOutputLanguageGuide(lang string) string {
	switch normalizeAppLanguageKind(bubaoProfileCardLang(lang)) {
	case appLanguageEnglish, appLanguageMongolian:
		return "- 建议和 greeting 都用 English 写（这是操作者的界面语言）。项目名、目录、\n" +
			"  路径这类专有名词保留原文，不要翻译。why 一句话点名它依据的项目。\n"
	case appLanguageZhHant:
		return "- 建议和 greeting 都用繁体中文写（这是操作者的界面语言）。项目名、目录、\n" +
			"  路径这类专有名词保留原文。why 一句话点名它依据的项目。\n"
	default:
		return "- 每一条建议用和事实一样的语言写（事实是中文就写中文）。\n"
	}
}

func bubaoProfileSystemPrompt(profile BubaoUserProfile, lang string) string {
	class := bubaoProfileClassOf(profile)
	return "你是布宝，用户在这台机器上的管家。程序刚打开，你读了用户手头的项目，\n" +
		"读出了他的工作习惯，要给他几件能提效的待办。\n\n" +
		"规则如下：\n" +
		"- 每一条建议都必须从下面那份事实里长出来：要么点名某一个项目，要么点名\n" +
		"  事实里出现过的一条习惯。不许提事实里没有的东西。\n" +
		"- 第一条建议落在已经定下的主类（" + class + "）；如果事实里还有其他活跃项目\n" +
		"  或明确方向，可以再补充 1-2 条不同角度、不同项目的建议（例如把反复做的活\n" +
		"  排成定时任务、推进近期活跃项目、把已有产出整理成发布稿、或整理今日简报）。\n" +
		"  有活跃项目时，不要把冷掉的旧项目交接（closeout）硬塞进推荐。\n" +
		bubaoProfileScenarioPromptGuide() +
		"- 每一条建议都要是**一件能省下用户以后时间的活**。能省时间的是这几种：\n" +
		"  把一件反复做的活排成定时任务（从此不用人天天做）、把开了没收尾的做完、\n" +
		"  推进近期活跃项目的下一步产出、把已有素材整理成对外发布稿或简报、\n" +
		"  把散着的东西归拢到一处。\n" +
		"- 不许建议「优化代码」「提升效率」「完善功能」这类没有具体对象的空话。\n" +
		"- 建议写的是交待，不是问句。问句会被读成「问进度」，不是「安排活」。\n" +
		"- 不要写套话。不要出现「根据您的项目」「为您推荐」「建议您」「进一步\n" +
		"  探索」「全面提升」这类没有内容的句子。\n" +
		"- title 一句话说清要做什么；why 一句话说清为什么是现在（依据哪条习惯或\n" +
		"  事实）；prompt 是用户点下之后你会发给任务的那句原话，必须自带项目名，\n" +
		"  能直接执行。\n" +
		"- greeting 一句话，像管家跟用户打招呼：" + bubaoProfileGreetingGuide(profile) +
		" 再说他的活儿眼下是什么倾向。不要客套。\n" +
		bubaoProfileOutputLanguageGuide(lang) +
		"- 只输出一个 JSON 对象，不要解释，不要加代码块标记。\n\n" +
		"输出格式：{\"greeting\": \"...\", \"suggestions\": [{\"title\": \"...\", \"why\": \"...\", \"prompt\": \"...\", \"project_path\": \"...\", \"project_name\": \"...\", \"class\": \"" + class + "\"}]}\n" +
		"- suggestions 给出 1-3 条，尽量落在不同项目和不同场景上，主类（" + class + "）排第一。\n" +
		"- project_path 必须是事实里出现过的那个项目目录，原样照抄。\n" +
		"- 真的想不出值得做的事时，suggestions 给空数组，不要编。"
}

// bubaoProfileFactSheet is what the model gets to look at.
func bubaoProfileFactSheet(profile BubaoUserProfile) string {
	if len(profile.Facts) == 0 {
		return ""
	}
	return strings.Join(profile.Facts, "\n")
}

// bubaoProfilePoolSystemPrompt 是有候选单时的提示词（阶段四）。
//
// 与旧提示词的差别只有两处：写哪几条由候选单的顺序决定，class 与目录照抄
// 候选单。守门（空壳、机器词、点名项目、依据接地）一个字没放松。
func bubaoProfilePoolSystemPrompt(profile BubaoUserProfile, pool []bubaoProfileCandidate, lang string) string {
	class := ""
	if len(pool) > 0 {
		class = pool[0].Class
	}
	return "你是布宝，用户在这台机器上的管家。程序刚打开，你读了用户手头的项目，\n" +
		"读出了他的工作习惯，要给他几件能提效的待办。\n\n" +
		"规则如下：\n" +
		"- 下面有一份**候选单**：每一条都是一件具体的事，都点了名一个项目。\n" +
		"  只从候选单里挑选 1-3 条不同项目、不同角度的建议来写。\n" +
		bubaoProfileScenarioPromptGuide() +
		"- 候选单是**排好序**的：优先写排在前面的条目；有活跃项目候选时，不要挑\n" +
		"  冷掉的旧项目交接（closeout）。\n" +
		"- 每一条建议都必须从下面那份事实里长出来：要么点名某一个项目，要么点名\n" +
		"  事实里出现过的一条习惯。不许提事实里没有的东西。\n" +
		"- 每一条建议都要是**一件能省下用户以后时间的活**。能省时间的是这几种：\n" +
		"  把一件反复做的活排成定时任务（从此不用人天天做）、把开了没收尾的做完、\n" +
		"  推进近期活跃项目的下一步产出、把已有素材整理成对外发布稿或简报、\n" +
		"  把散着的东西归拢到一处。\n" +
		"- 不许建议「优化代码」「提升效率」「完善功能」这类没有具体对象的空话。\n" +
		"- 建议写的是交待，不是问句。问句会被读成「问进度」，不是「安排活」。\n" +
		"- 不要写套话。不要出现「根据您的项目」「为您推荐」「建议您」「进一步\n" +
		"  探索」「全面提升」这类没有内容的句子。\n" +
		"- title 一句话说清要做什么；why 一句话说清为什么是现在（依据哪条习惯或\n" +
		"  事实）；prompt 是用户点下之后你会发给任务的那句原话，必须自带项目名，\n" +
		"  能直接执行。\n" +
		"- greeting 一句话，像管家跟用户打招呼：" + bubaoProfileGreetingGuide(profile) +
		"  再说他的活儿眼下是什么倾向。不要客套。\n" +
		bubaoProfileOutputLanguageGuide(lang) +
		"- 只输出一个 JSON 对象，不要解释，不要加代码块标记。\n\n" +
		"输出格式：{\"greeting\": \"...\", \"suggestions\": [{\"title\": \"...\", \"why\": \"...\", \"prompt\": \"...\", \"project_path\": \"...\", \"project_name\": \"...\", \"class\": \"" + class + "\"}]}\n" +
		"- suggestions 给出 1-3 条，尽量覆盖不同项目与不同场景。\n" +
		"- class 与 project_path 照抄候选单里对应的那一条，不要自己另选一个项目。\n" +
		"- 真的想不出值得做的事时，suggestions 给空数组，不要编。"
}

// bubaoProfilePoolFactSheet 是模型看到的事实：老的事实表 + 候选单。
func bubaoProfilePoolFactSheet(profile BubaoUserProfile, pool []bubaoProfileCandidate) string {
	facts := bubaoProfileFactSheet(profile)
	if len(pool) == 0 {
		return facts
	}
	var b strings.Builder
	b.WriteString(facts)
	if facts != "" {
		b.WriteString("\n\n")
	}
	b.WriteString("候选单（按该做的顺序）：\n")
	for _, candidate := range pool {
		b.WriteString(candidate.Title)
		b.WriteString(" —— ")
		b.WriteString(candidate.Why)
		b.WriteString("\n")
	}
	return b.String()
}

// bubaoProfileModelAnswer is the model's answer.
type bubaoProfileModelAnswer struct {
	Greeting    string                   `json:"greeting"`
	Suggestions []BubaoProfileSuggestion `json:"suggestions"`
}

// parseBubaoProfileAnswer reads the model's JSON and keeps only the
// suggestions that really come out of the profile.
//
// Three gates: the sentence is not a shell, the sentence is not a question,
// the sentence names a project the profile knows. A suggestion that fails a
// gate is dropped, not repaired — repairing it here would put a sentence the
// model never wrote in front of the operator.
func parseBubaoProfileAnswer(raw string, profile BubaoUserProfile) (string, []BubaoProfileSuggestion) {
	return parseBubaoProfileAnswerWithOrder(raw, profile, nil, bubaoProfileHumanGuards{})
}

// parseBubaoProfileAnswerWithOrder reads the model's JSON and keeps only the
// suggestions that really come out of the profile — and, when the pool was
// ranked, the one the ranking picked.
//
// order 为空时逐字沿用旧逻辑：今天的行为一条不变。
func parseBubaoProfileAnswerWithOrder(raw string, profile BubaoUserProfile, order []string, guards bubaoProfileHumanGuards) (string, []BubaoProfileSuggestion) {
	return parseBubaoProfileAnswerWithClass(raw, profile, "", order, guards, "")
}

// parseBubaoProfileAnswerWithClass is the same gate with an optional preferred
// scenario. When preferredClass is set (the operator switched the scenario),
// only rows for that class are kept; an empty result stays empty instead of
// falling through to another class.
//
// lang 是操作者的界面语言：开场白的模型话不过守门时，兜底那句开场白按
// 界面语言出，别在英文界面摆一句中文开场白。
func parseBubaoProfileAnswerWithClass(raw string, profile BubaoUserProfile, preferredClass string, order []string, guards bubaoProfileHumanGuards, lang string) (string, []BubaoProfileSuggestion) {
	text := extractJSONObject(raw)
	if text == "" {
		return "", nil
	}
	var answer bubaoProfileModelAnswer
	if err := json.Unmarshal([]byte(text), &answer); err != nil {
		return "", nil
	}
	greeting := clipBubaoRunes(strings.TrimSpace(answer.Greeting), bubaoProfileGreetingMaxRunes)
	if greeting == "" || bubaoProfileSuggestionStock(greeting) || bubaoProfileLeaksInternals(greeting) ||
		!bubaoProfileGreetingCountMatches(greeting, profile, lang) {
		greeting = bubaoProfileGreeting(profile, lang)
	}
	out := make([]BubaoProfileSuggestion, 0, len(answer.Suggestions))
	for _, raw := range answer.Suggestions {
		suggestion := BubaoProfileSuggestion{
			Title:       clipBubaoRunes(strings.TrimSpace(raw.Title), bubaoProfileTitleMaxRunes),
			Why:         clipBubaoRunes(strings.TrimSpace(raw.Why), bubaoProfileWhyMaxRunes),
			Prompt:      clipBubaoRunes(strings.TrimSpace(raw.Prompt), bubaoProfilePromptMaxRunes),
			ProjectPath: strings.TrimSpace(raw.ProjectPath),
			ProjectName: strings.TrimSpace(raw.ProjectName),
			Mode:        strings.TrimSpace(raw.Mode),
			Class:       strings.TrimSpace(raw.Class),
			Origin:      "profile",
		}
		if suggestion.Title == "" || suggestion.Prompt == "" {
			continue
		}
		if bubaoProfileSuggestionStock(suggestion.Title + " " + suggestion.Why + " " + suggestion.Prompt) {
			continue
		}
		// 机器词漏给用户 = 这句话是从事实表里抄的，不是写给用户的话。
		if bubaoProfileLeaksInternals(suggestion.Title + " " + suggestion.Why + " " + suggestion.Prompt) {
			continue
		}
		if bubaoProfileSuggestionIsQuestion(suggestion.Prompt) {
			continue
		}
		// 先认项目：这件事在哪个项目里做，是它的落点。认错了项目，活儿就会
		// 开在别的目录里；项目认不出（模型编的目录、没点名的活）就丢掉。
		project, ok := bubaoProfileProjectFor(suggestion, profile)
		if !ok {
			continue
		}
		// 依据不能没有，也不能是模型自己编的：卡上写的是「为什么是现在」，
		// 那句话得指着这件活所在的项目（或者画像自己说过的模式）。
		if !bubaoProfileWhyGrounded(suggestion.Why, project, profile) {
			continue
		}
		// 人层「沟通方式 = 简短」时，Why 行变短（§9.6）。
		//
		// 只剪长度，不动别的：四道守门刚才已经过完，剪完还要重新过一次接地
		// 检查 —— 剪没了依据就保持原样（宁可不短，也不能没有依据）。
		if guards.BriefWhy {
			suggestion.Why = bubaoProfileClipBriefWhy(suggestion.Why, project, profile, bubaoProfileBriefWhyMaxRunes)
		}
		suggestion.ProjectPath = project.Path
		suggestion.ProjectName = project.Name
		if suggestion.Mode == "" {
			suggestion.Mode = "coding_dev"
		}
		out = append(out, suggestion)
		if len(out) >= bubaoProfileMaxSuggestions {
			break
		}
	}
	if preferredClass != "" {
		return greeting, bubaoProfileFilterSuggestionsForClass(out, profile, preferredClass, guards)
	}
	// 宿主只留一条：排序后第一条（没有排序时是赢的那一类里第一条）。
	// 滤空时调用方退回规则建议。
	return greeting, bubaoProfileFilterSuggestionsByOrder(out, profile, order, guards)
}

// bubaoProfileProjectFor finds the project a suggestion belongs to.
//
// 顺序有讲究：先认模型写下的目录，再认**动作里**点名的项目（title +
// prompt —— 那是这件事在哪儿做），最后才轮到「依据」。名字匹配取最长的
// 那个：「报表」和「报表工具」都在画像里时先认「报表工具」—— 认错了
// 项目，活儿就会开在别的目录里。
func bubaoProfileProjectFor(suggestion BubaoProfileSuggestion, profile BubaoUserProfile) (BubaoProfileProject, bool) {
	if suggestion.ProjectPath != "" {
		for _, project := range profile.Projects {
			if strings.EqualFold(project.Path, suggestion.ProjectPath) {
				return project, true
			}
		}
	}
	action := suggestion.Title + " " + suggestion.Prompt
	if project, ok := bubaoProfileProjectByName(action, profile); ok {
		return project, true
	}
	return bubaoProfileProjectByName(action+" "+suggestion.Why, profile)
}

// bubaoProfileProjectByName returns the project whose name the text mentions.
// Among several mentions it takes the longest name: a shorter name is usually
// part of a longer one, and the longer one is what the text meant.
func bubaoProfileProjectByName(haystack string, profile BubaoUserProfile) (BubaoProfileProject, bool) {
	best := BubaoProfileProject{}
	bestLen := 0
	for _, project := range profile.Projects {
		name := strings.TrimSpace(project.Name)
		if name == "" || !strings.Contains(haystack, name) {
			continue
		}
		if length := len([]rune(name)); length > bestLen {
			best = project
			bestLen = length
		}
	}
	return best, bestLen > 0
}

// bubaoProfileSuggest asks the model for the things worth doing, and falls
// back to the rules when the model is not there or does not answer with
// something grounded.
//
// 阶段四的顺序是：召回 → 排序 → 生成文案 → 守门（§11.4）。排序只决定
// 「先做哪一条」，文案仍由模型写；排序坏了就按召回顺序走，建议照常出。
//
// The fallback is not a lesser answer: the rules also read the profile, they
// just read it without a model. Either way the operator only sees
// suggestions that name a project of their own.
func (a *App) bubaoProfileSuggest(ctx context.Context, profile BubaoUserProfile) (string, []BubaoProfileSuggestion, string, int) {
	lang := a.GetCurrentLanguage()
	// 人层能改这句交待怎么说（§10.5 / §9.3 路径二）：「办事偏好」换动词
	// （偏好「先跑通」时文档类项目也改成「跑通一次」，偏好「先写清楚」时反过来），
	// 「协作节奏」换排期句的钟点。shadow / off 下给的是空的 —— 那时候今天的建议
	// 一条都不许变（§18.1）。
	rules := bubaoProfileSuggestionsFromRulesWith(profile, a.bubaoProfileHumanTone(), lang)
	// 人层对守门层的影响（on 模式才有）：雷区是硬过滤，规则兜底也不能建议
	// 用户说过「别再碰」的那件事（§11.5）。
	guards := a.bubaoProfileHumanGuards()
	rules = bubaoProfileDropTabooSuggestions(rules, profile, guards.Taboos)
	// 「沟通方式 = 简短」时，规则兜底那句依据也要短（§9.6）。
	//
	// 模型那条路上 Why 是模型写的，剪到 60 字；规则兜底这条路上 Why 是模板，
	// 截断截不出短句来 —— 换一句短的才是「变短」。模型不可用、额度用尽、
	// 模型没写出接地建议时走的就是这条路（§18.3 的降级）。
	rules = bubaoProfileApplyBriefWhy(rules, guards.BriefWhy, lang)
	// shadow：把「本该改哪一条建议」记进对照日志 —— **在「有没有模型」这道
	// 门之前**。
	//
	// 召回不调模型（§11.4「召回是便宜的一步」），而这条记录要回答的正是
	// 「画像把哪一条改了」—— 与有没有模型无关。
	//
	// 以前这道记录挂在候选池那条路上，而那条路的前一站是「布宝的模型配置
	// 能不能解析出来」：没配模型时直接回退规则兜底，候选池不计算，记录也
	// 就没有 —— **没配 LLM 的机器上这条对照记录永远出不来**（切 on 判据 1
	// 的三种 kind 少了一种，§19.79）。
	if user.ResolveProfileMode() == user.ProfileModeShadow {
		facts := a.bubaoProfileHumanFacts()
		// 对照日志是内部诊断：文案维持中文，不跟界面语言走 —— 换语言不该
		// 把对照记录的历史说乱。
		a.bubaoProfileRecordShadowSuggestion(bubaoProfileRecallCandidates(profile, facts, ""))
	}
	cfg, ok := a.bubaoReplyLLMConfig("")
	if !ok {
		return bubaoProfileGreeting(profile, lang), rules, "rules", 0
	}
	// 阶段四：召回 → 排序 → 生成文案 → 守门（§11.4）。
	pool, order, rankingCalls := a.bubaoProfileCandidatePool(ctx, cfg, profile)
	ask := func(cfg corelib.MaclawLLMConfig) (string, []BubaoProfileSuggestion, error) {
		return a.bubaoProfileAskWithPool(ctx, cfg, profile, pool, order, guards)
	}
	greeting, suggestions, err := ask(cfg)
	if err != nil {
		if isSubAgentRateLimitError(err.Error()) || isSubAgentTransientProviderError(err.Error()) {
			if fallback, found := a.bubaoReplyLLMConfig("rate_limited"); found && !sameBubaoReplyEndpoint(cfg, fallback) {
				log.Printf("[bubao] profile briefing falls back to official auto: %v", err)
				greeting, suggestions, err = ask(fallback)
			}
		}
	}
	if err != nil {
		log.Printf("[bubao] profile briefing: %v", err)
		return bubaoProfileGreeting(profile, lang), rules, "rules", rankingCalls
	}
	if len(suggestions) == 0 {
		// 模型没给出接地的建议：退回规则兜底（召回池的第一条）。
		return bubaoProfileGreeting(profile, lang), bubaoProfileRulesFromPool(pool, rules), "rules", rankingCalls
	}
	return greeting, suggestions, "model", rankingCalls
}

// bubaoProfileCandidatePool 召回候选并排好序（阶段四）。
//
// 总开关（§18.1）：off 与 shadow 下画像**不进推荐** —— 今天的建议一条不变。
// shadow 只是把「本该改哪一条」记进对照日志，切 on 之前逐条核对。
//
// 排序失败不是错误：拿不到顺序就按召回顺序走，建议照常出（§11.6）。
//
// 返回的 order 是**排序器给出的顺序**；拿不到排序时是**空的** —— 空 order
// 让「只留赢的那一类」逐字沿用旧逻辑（今天的行为一条不变，§11.9）。
// 拿召回顺序当 order 不行：那是五类的固定优先级，第一条未必是赢的那一类。
func (a *App) bubaoProfileCandidatePool(ctx context.Context, cfg corelib.MaclawLLMConfig, profile BubaoUserProfile) ([]bubaoProfileCandidate, []string, int) {
	// 总开关**先**判（§18.1）：off 模式下画像**完全不参与** —— 连画像存储
	// 都不该开。
	//
	// 以前这里是先读画像再判开关：读画像会打开画像的 SQLite 存储（建表、
	// 补列、导旧档案），而这条路是**开机建 M8 卡**时走的 —— off 模式下
	// 只要启动一次程序，`user_model.db` 就凭空出现在用户的数据目录里。
	// 开库这件事本身就是「画像在参与」。
	mode := user.ResolveProfileMode()
	if mode != user.ProfileModeOn {
		// off 与 shadow 下画像**不进推荐** —— 今天的建议一条不变（§18.1）。
		//
		// shadow 的对照记录**不在这里记**，记在调用方（`bubaoProfileSuggest`）：
		// 那一站才是「有没有模型」的门 —— 模型没配时这条路根本走不到这里，
		// 记账就永远记不上（§19.79）。off 一条都不写 —— 写了就等于「画像
		// 还在跑」，跟开关的意思相反。
		return nil, nil, 0
	}
	facts := a.bubaoProfileHumanFacts()
	pool := bubaoProfileRecallCandidates(profile, facts, a.GetCurrentLanguage())
	if len(pool) < 2 {
		return pool, nil, 0
	}
	ranked, err := a.bubaoProfileRankCandidates(ctx, cfg, pool, facts)
	if err != nil {
		log.Printf("[bubao] profile rerank: %v", err)
		return pool, nil, 0
	}
	if len(ranked) == 0 {
		return pool, nil, 0
	}
	blended := bubaoProfileBlendCandidates(pool, ranked)
	return blended, bubaoProfileCandidateOrder(blended), 1
}

// bubaoProfileFactsDigest 是画像那一部分的摘要。
//
// 画像变了，这张卡就该重做 —— 卡上的建议现在可能来自画像。
//
// 摘要取**人层渲染**（FormatHumanLayer）：那是画像影响这张卡的全部入口 ——
// 类别打分（主线/领域/工具/办事偏好）、候选匹配（主线/领域/工具）、雷区过滤，
// 以及排序器的 query（人层摘要本身就是 query 的一部分，§11.7）。
//
// 以前这里只算了主线、领域、工具、雷区四条 —— **「办事偏好」与「交付偏好」
// 漏在外面**：回流信号恰恰落在那两维上（§10.4：接受/跳过/完成方式 →
// 办事偏好；改产出 → 交付偏好）。它们一改，类别顺序就变了，摘要却没变 →
// 卡片被直接复用 → 「回流信号回到推荐」这条链在最后一步断了（同一天里
// 看不到任何变化）。
func (a *App) bubaoProfileFactsDigest() string {
	if !user.ProfileModeInjects() {
		return ""
	}
	facts := a.bubaoProfileHumanFacts()
	summary := strings.TrimSpace(facts.Summary)
	if summary == "" {
		// 画像里什么都没有 —— 卡片不该因为画像变而重做。
		return ""
	}
	sum := sha256.Sum256([]byte(summary))
	return hex.EncodeToString(sum[:8])
}

// bubaoProfileHumanTone 是人层影响 M8 **措辞**的那两样（on 模式才有）。
//
// 办事偏好换动词（§10.5）、协作节奏换钟点（§9.3 路径二）。两样都只改措辞，
// 不改「推荐什么活」—— 守门一条都不放松（§9.3 路径二那句「要克制」）。
//
// shadow / off 下画像**不影响推荐**（§18.1）—— 那时今天的建议一条都不许变，
// 所以那时候给的是空的：文案照旧。
func (a *App) bubaoProfileHumanTone() bubaoProfileHumanTone {
	if a == nil || !user.ProfileModeInjects() {
		return bubaoProfileHumanTone{}
	}
	return a.bubaoProfileHumanFacts().tone()
}

// bubaoProfileHumanGuards 是人层画像对**守门层**的影响。
//
// shadow / off 下画像**不影响推荐**（§18.1）—— 那时今天的建议一条都不许变，
// 所以那时候给的是空守卫：雷区不拦、Why 不剪短。
func (a *App) bubaoProfileHumanGuards() bubaoProfileHumanGuards {
	guards := bubaoProfileHumanGuards{}
	if a == nil || !user.ProfileModeInjects() {
		return guards
	}
	model := a.userModelForOwner(desktopUserID)
	if model == nil {
		return guards
	}
	profile := model.GetProfile()
	guards.Taboos = bubaoProfileTabooKeywords(bubaoProfileDimensionValues(profile, user.DimensionTaboos))
	guards.BriefWhy = bubaoProfileWantsBriefWhy(bubaoProfileDimensionValues(profile, user.DimensionCommunicationStyle))
	return guards
}

// bubaoProfileBriefWhyMarkers 是「说得短一点」的几种说法。
//
// 画像里的取值**不只**是关键词表写下的那五个：§2.5 的主力路是 LLM 批量
// 抽取，写进来的是一句自由文本（「回答要简短一些」「说话简短点」）——
// 逐字相等只认得下关键词表那几句，模型抽成别的样子就当用户没说过。
// 所以这里认**包含**，跟同仓里「办事偏好」那两个消费端
// （bubaoProfilePrefersRunFirst）用同一把尺子。
var bubaoProfileBriefWhyMarkers = []string{
	"简短", "简洁", "精简", "简单", "结论先行", "先给结论", "少说", "短一点",
}

// bubaoProfileBriefWhyPhrases 是「说得短一点」的整句说法。
//
// 这些句子里那个否定词否定的是「啰嗦」而不是「简短」——「不要啰嗦」要的
// 就是短，所以它们不走下面那套否定判定。
var bubaoProfileBriefWhyPhrases = []string{
	"不要啰嗦", "别啰嗦", "不啰嗦", "少啰嗦", "太啰嗦",
}

// bubaoProfileBriefWhyDetailMarkers 是「要详细」的说法。
//
// 认错方向比认错方向更糟：用户要的是详细，画像却把 Why 剪短了（§9.6）。
var bubaoProfileBriefWhyDetailMarkers = []string{
	"详细", "展开", "完整", "充分", "长一点", "长一些", "篇幅", "多写", "多讲", "多说", "写全",
}

// bubaoProfileBriefWhyNegations 是「不要」的那几种词。
//
// 「不要简短」里那个「简短」前面紧挨着「不要」—— 那不是「要短」，是
// 「不要短」。反过来「别写太详细」里的「详细」也是被否掉的。
var bubaoProfileBriefWhyNegations = []string{
	"不要", "不用", "不必", "不需要", "不想", "不太", "别", "不", "没", "无",
}

// bubaoProfileWantsBriefWhy 说画像是不是要求「说得短一点」。
func bubaoProfileWantsBriefWhy(values []string) bool {
	for _, value := range values {
		if bubaoProfileValueWantsBrief(value) {
			return true
		}
	}
	return false
}

// bubaoProfileValueWantsBrief 说这一句取值是不是「要短一点」。
//
// 三个方向都得认：
//   - 「回答要简短一些」→ 要短（LLM 抽出来的自由文本）；
//   - 「详细一点」「展开讲」→ 要详细，**不能**剪短；
//   - 「不要太简短」→ 短的那个词本身被否掉了 → 不要短。
func bubaoProfileValueWantsBrief(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	if bubaoProfileValueWantsMarker(value, bubaoProfileBriefWhyPhrases) {
		return true
	}
	if bubaoProfileValueWantsMarker(value, bubaoProfileBriefWhyDetailMarkers) {
		return false
	}
	return bubaoProfileValueWantsMarker(value, bubaoProfileBriefWhyMarkers)
}

// bubaoProfileValueWantsMarker 说这行字里有没有那个词，而那个词**没有被否定**。
func bubaoProfileValueWantsMarker(value string, markers []string) bool {
	for _, marker := range markers {
		rest := value
		for {
			index := strings.Index(rest, marker)
			if index < 0 {
				break
			}
			if !bubaoProfileValueNegatedPrefix(rest[:index]) {
				return true
			}
			rest = rest[index+len(marker):]
		}
	}
	return false
}

// bubaoProfileValueNegatedPrefix 说这个词前面那几个字里有没有否定词。
//
// 看的是**紧挨着的那几个字**，不是整句：「先给结论，别写太详细」里
// 「详细」前面挨着「别」→ 那不是要详细，是别写详细；「回答要简短一些」
// 前面那两个字里没有否定词 → 就是要短。
func bubaoProfileValueNegatedPrefix(prefix string) bool {
	runes := []rune(strings.TrimSpace(prefix))
	if len(runes) > 6 {
		runes = runes[len(runes)-6:]
	}
	window := string(runes)
	for _, word := range bubaoProfileBriefWhyNegations {
		if strings.Contains(window, word) {
			return true
		}
	}
	return false
}

// bubaoProfileHumanFacts 读桌面主助手那份画像里跟推荐有关的部分。
func (a *App) bubaoProfileHumanFacts() bubaoProfileHumanFacts {
	if a == nil {
		return bubaoProfileHumanFacts{}
	}
	return bubaoProfileHumanFactsFromModel(a.userModelForOwner(desktopUserID))
}

// bubaoProfileRecordShadowSuggestion 记下「本该改哪一条建议」（§18.1）。
//
// shadow 模式的意义全在这：切 on 之前逐条核对这份记录，看画像会不会把
// 建议带偏。
func (a *App) bubaoProfileRecordShadowSuggestion(pool []bubaoProfileCandidate) {
	var parts []string
	for _, candidate := range pool {
		// 判「画像有没有命中这条」看 Match，不看 Source：机层那条与人层那条
		// 落在同一件事上时会并成一条（同一个 key），并完那条的来路仍是机层
		// —— 按 Source 判就会漏掉它，而它恰恰是最该被看见的那条。
		if candidate.Match == "" {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s（命中：%s）", candidate.Title, candidate.Match))
	}
	if len(parts) == 0 {
		return
	}
	user.RecordShadow(user.ShadowEvent{
		Kind:    user.ShadowKindSuggestion,
		OwnerID: desktopUserID,
		Payload: strings.Join(parts, "；"),
	})
}

// bubaoProfileRulesFromPool 是召回池的规则兜底：按顺序挑出最多 3 条
// 不同项目、不同场景的高价值建议；池里存在活跃方向时跳过 closeout。
//
// 池子为空（画像没进推荐）时逐字沿用旧规则兜底。
func bubaoProfileRulesFromPool(pool []bubaoProfileCandidate, fallback []BubaoProfileSuggestion) []BubaoProfileSuggestion {
	if len(pool) == 0 {
		return fallback
	}
	hasActive := false
	for _, candidate := range pool {
		if candidate.Class != bubaoProfileClassCloseout {
			hasActive = true
			break
		}
	}
	out := make([]BubaoProfileSuggestion, 0, bubaoProfileMaxDefaultSuggestions)
	seenProject := map[string]bool{}
	seenClass := map[string]bool{}
	for _, candidate := range pool {
		if hasActive && candidate.Class == bubaoProfileClassCloseout {
			continue
		}
		projectKey := strings.ToLower(strings.TrimSpace(candidate.ProjectPath))
		if projectKey == "" {
			projectKey = "name:" + candidate.ProjectName
		}
		if seenProject[projectKey] || seenClass[candidate.Class] {
			continue
		}
		mode := "coding_dev"
		if scenario, ok := bubaoProfileScenarioFor(candidate.Class); ok && scenario.DefaultMode != "" {
			mode = scenario.DefaultMode
		}
		out = append(out, BubaoProfileSuggestion{
			Title:       candidate.Title,
			Why:         candidate.Why,
			Prompt:      candidate.Prompt,
			ProjectPath: candidate.ProjectPath,
			ProjectName: candidate.ProjectName,
			Mode:        mode,
			Class:       candidate.Class,
			Origin:      "profile",
		})
		seenProject[projectKey] = true
		seenClass[candidate.Class] = true
		if len(out) >= bubaoProfileMaxDefaultSuggestions {
			break
		}
	}
	if len(out) == 0 {
		return fallback
	}
	return out
}

// bubaoProfileAsk sends one suggestion request.
func (a *App) bubaoProfileAsk(ctx context.Context, cfg corelib.MaclawLLMConfig, profile BubaoUserProfile) (string, []BubaoProfileSuggestion, error) {
	return a.bubaoProfileAskWithPool(ctx, cfg, profile, nil, nil, bubaoProfileHumanGuards{})
}

// bubaoProfileAskWithPool sends one suggestion request, optionally bound to a
// ranked candidate pool.
//
// pool 非空时模型只从候选单里挑一条来写；写出来的那一条过不了守门就丢掉，
// 调用方退回规则兜底（§11.6）。
func (a *App) bubaoProfileAskWithPool(ctx context.Context, cfg corelib.MaclawLLMConfig, profile BubaoUserProfile, pool []bubaoProfileCandidate, order []string, guards bubaoProfileHumanGuards) (string, []BubaoProfileSuggestion, error) {
	return a.bubaoProfileAskWithClassPool(ctx, cfg, profile, "", pool, order, guards)
}

// bubaoProfileAskWithClassPool is bubaoProfileAskWithPool with an optional
// preferred scenario (used when the operator switches scenario on the card).
func (a *App) bubaoProfileAskWithClassPool(ctx context.Context, cfg corelib.MaclawLLMConfig, profile BubaoUserProfile, preferredClass string, pool []bubaoProfileCandidate, order []string, guards bubaoProfileHumanGuards) (string, []BubaoProfileSuggestion, error) {
	lang := a.GetCurrentLanguage()
	facts := bubaoProfileFactSheet(profile)
	system := bubaoProfileSystemPrompt(profile, lang)
	if len(pool) > 0 {
		facts = bubaoProfilePoolFactSheet(profile, pool)
		system = bubaoProfilePoolSystemPrompt(profile, pool, lang)
	}
	if facts == "" {
		return "", nil, errors.New("bubao profile: 没有可读的项目事实")
	}
	// 每日总闸（D17）：四处调用点共享一份额度，额度用尽就不硬跑（§18.3）——
	// 调用方退回规则兜底，建议照常出（§11.6）。
	if !profileModelCallGate(a, desktopUserID) {
		return "", nil, errProfileModelBudget
	}
	messages := []interface{}{
		map[string]string{"role": "system", "content": system},
		map[string]string{"role": "user", "content": facts},
	}
	traceCtx := llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "bubao-profile"})
	client := &http.Client{Timeout: bubaoProfileTimeout}
	resp, err := doSimpleLLMRequest(traceCtx, cfg, messages, client, bubaoProfileTimeout)
	if err != nil {
		return "", nil, err
	}
	if resp == nil {
		return "", nil, errors.New("bubao profile: empty response")
	}
	greeting, suggestions := parseBubaoProfileAnswerWithClass(resp.Content, profile, preferredClass, order, guards, lang)
	return greeting, suggestions, nil
}

// bubaoProfileBriefingReusable says whether the stored card can be handed
// out again: same projects, same day, and the same wording.
//
// 文案版本对不上就重做这张卡 —— 用户该读到新的说法，而不是早上那句。
func bubaoProfileBriefingReusable(file *bubaoProfileBriefingFile, key string) bool {
	if file == nil || file.Key != key {
		return false
	}
	if file.Briefing.TextVersion != bubaoProfileTextVersion {
		return false
	}
	return len(file.Briefing.Suggestions) > 0
}

// bubaoProfileBriefingPath is where the card of the day is kept.
func (a *App) bubaoProfileBriefingPath() string {
	return filepath.Join(a.GetDataDir(), "bubao_profile_briefing.json")
}

// loadBubaoProfileBriefingFile reads the card of the day. A missing file is
// not an error: there simply was no card yet.
func (a *App) loadBubaoProfileBriefingFile() (*bubaoProfileBriefingFile, error) {
	raw, err := os.ReadFile(a.bubaoProfileBriefingPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var file bubaoProfileBriefingFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, err
	}
	return &file, nil
}

// saveBubaoProfileBriefingFile keeps the card of the day.
func (a *App) saveBubaoProfileBriefingFile(file *bubaoProfileBriefingFile) error {
	if file == nil {
		return errors.New("bubao profile: 没有可写的简报")
	}
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	path := a.bubaoProfileBriefingPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// 先写临时文件再改名：另一个进程正好在读这张卡时读到半个 JSON，比写
	// 失败更难查。
	tmp, err := os.CreateTemp(filepath.Dir(path), "bubao_profile_briefing-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// BubaoProfileBriefing returns the card 布宝 made for this operator.
//
// It is the catch-up path: the startup goroutine posts the card as an event,
// and a frontend that mounted too late (or a window that was not up yet)
// asks for it here instead. It never generates anything on the spot — the
// card is made once and kept, so the operator does not get a different
// answer every time they open the workbench.
func (a *App) BubaoProfileBriefing() (BubaoProfileBriefing, error) {
	bubaoProfileState.Lock()
	briefing := bubaoProfileState.briefing
	needStart := briefing == nil && !bubaoProfileState.started && !bubaoProfileState.running
	bubaoProfileState.Unlock()
	if briefing == nil {
		if needStart && a != nil && a.ctx != nil {
			a.refreshBubaoProfileBriefingAsync()
		}
		return BubaoProfileBriefing{}, nil
	}
	return *briefing, nil
}

// startBubaoProfileBriefing makes the card at startup and posts it.
//
// It runs in the background: the program must not wait for a model before
// it shows its window. A first read that comes back empty (the project index
// was not loaded yet) is retried once, because "this user has no projects"
// and "the index was not ready yet" are two very different things.
func (a *App) startBubaoProfileBriefing() {
	if a == nil {
		return
	}
	// finishDomReady 会为文件伴随窗口再跑一遍（file_companion_process.go）：
	// 没有这道门就会起两个 goroutine 做同一张卡 —— 两次模型调用、两份
	// 落盘、事件还发两遍。使用可复位的 started 状态而非 sync.Once，以便切换
	// 数据目录或画像更新后能正常重新生成卡片。
	bubaoProfileState.Lock()
	if bubaoProfileState.started {
		bubaoProfileState.Unlock()
		return
	}
	bubaoProfileState.started = true
	bubaoProfileState.running = true
	bubaoProfileState.Unlock()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[bubao] profile briefing panicked: %v", r)
			}
			a.finishBubaoProfileBriefingRun()
		}()
		time.Sleep(bubaoProfileStartDelay)
		briefing, err := a.bubaoProfileBriefingNow()
		if err != nil {
			log.Printf("[bubao] profile briefing: %v", err)
			return
		}
		if briefing == nil {
			// 没有项目就是没有画像 —— 但也可能只是索引还没加载好。
			time.Sleep(bubaoProfileRetryDelay)
			retry, retryErr := a.bubaoProfileBriefingNow()
			if retryErr != nil {
				log.Printf("[bubao] profile briefing retry: %v", retryErr)
				return
			}
			briefing = retry
		}
		if briefing == nil || len(briefing.Suggestions) == 0 {
			return
		}
		a.emitEvent(EventBubaoProfileBriefing, briefing)
		if briefing.Fallback {
			// 兜底卡先摆出来；索引可能只是还没加载好，稍后再看一次，
			// 读到项目就换成画像卡（同一天原地替换，不堆第二张）。
			go func() {
				time.Sleep(bubaoProfileRetryDelay)
				retry, retryErr := a.bubaoProfileBriefingNow()
				if retryErr != nil || retry == nil || retry.Fallback || len(retry.Suggestions) == 0 {
					return
				}
				a.emitEvent(EventBubaoProfileBriefing, retry)
			}()
		}
	}()
}

// resetBubaoProfileBriefingState resets cached briefing state on data-dir
// switches so the new data directory can build its own startup briefing card.
// Must not directly reference bubaoProfileBriefingNow (which references
// package-level bubaoProfileProjectsSource) because this runs from LoadConfig's
// data-dir reset path and would create a Go package init cycle.
func (a *App) resetBubaoProfileBriefingState() {
	bubaoProfileState.Lock()
	bubaoProfileState.briefing = nil
	bubaoProfileState.started = false
	bubaoProfileState.recheck = false
	bubaoProfileState.Unlock()
}

// refreshBubaoProfileBriefingAsync re-evaluates the briefing card in the
// background when the user profile changes (Hub pull, mode toggle, settings
// edit, feedback, or data-dir switch). Coalesces overlapping triggers so at
// most one refresh runs at a time, and bubaoProfileDecideRefresh ensures a
// zero-LLM-call cache hit whenever the digest and day have not changed.
func (a *App) refreshBubaoProfileBriefingAsync() {
	if a == nil {
		return
	}
	if a.ctx == nil {
		// Invalidate any cached briefing even when the runtime context is not
		// yet bound (early startup / headless tests) so the next read rebuilds.
		a.resetBubaoProfileBriefingState()
		return
	}
	bubaoProfileState.Lock()
	bubaoProfileState.briefing = nil
	if bubaoProfileState.running {
		bubaoProfileState.recheck = true
		bubaoProfileState.Unlock()
		return
	}
	bubaoProfileState.started = true
	bubaoProfileState.running = true
	bubaoProfileState.recheck = false
	bubaoProfileState.Unlock()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[bubao] profile briefing refresh panicked: %v", r)
			}
			a.finishBubaoProfileBriefingRun()
		}()
		briefing, err := a.bubaoProfileBriefingNow()
		if err != nil {
			log.Printf("[bubao] profile briefing refresh: %v", err)
			return
		}
		if briefing == nil || len(briefing.Suggestions) == 0 {
			return
		}
		a.emitEvent(EventBubaoProfileBriefing, briefing)
	}()
}

func (a *App) finishBubaoProfileBriefingRun() {
	bubaoProfileState.Lock()
	recheck := bubaoProfileState.recheck
	bubaoProfileState.running = false
	bubaoProfileState.recheck = false
	bubaoProfileState.Unlock()
	if recheck && a != nil && a.ctx != nil {
		a.refreshBubaoProfileBriefingAsync()
	}
}

// bubaoProfileRefreshFn is wired in init() to avoid a Go package-variable
// initialization cycle between bubaoProfileProjectsSource and LoadConfig/Sync.
var bubaoProfileRefreshFn func(*App)

func init() {
	bubaoProfileRefreshFn = func(a *App) {
		a.refreshBubaoProfileBriefingAsync()
	}
}

// notifyProfileConsumersChanged tells downstream UI surfaces and Bubao's
// cached briefing card that the desktop profile or its mode has changed.
func (a *App) notifyProfileConsumersChanged() {
	if a == nil {
		return
	}
	a.emitEvent(EventUserProfileUpdated, map[string]any{
		"mode": user.ResolveProfileMode(),
	})
	if bubaoProfileRefreshFn != nil {
		bubaoProfileRefreshFn(a)
	}
}

// bubaoProfileBriefingNow reads the profile and makes the card.
//
// The same day and the same projects mean the same card: it is kept in the
// data directory and reused, so opening the program three times does not
// cost three model calls and does not change the advice under the operator's
// feet.
func (a *App) bubaoProfileBriefingNow() (*BubaoProfileBriefing, error) {
	projects, truncation := bubaoProfileProjectsSource(a)
	if len(projects) == 0 {
		// 新用户 / 没有项目：摆通用开场模板卡（兜底，不假装了解用户）。
		return a.bubaoProfileFallbackNow()
	}
	key := bubaoProfileKey(projects, a.GetCurrentLanguage())
	// 定时任务也是事实：用户刚排上一件，早上那条「排成定时任务」就该换掉。
	scheduled := bubaoProfileScheduledSource(a)
	profile := bubaoProfileWithScheduled(bubaoProfileFinish(projects, truncation, a.GetCurrentLanguage()), scheduled)
	// M8 算完机层 → 往上沉淀进人层（§9.3 路径一）。
	//
	// 这一步跟模型无关：卡片出不出来，沉淀都要发生 —— 模型超时不该少一层
	// 画像。沉淀的是「这个人怎么干活」，换个机器该继续用（§2.3）。
	//
	// **放在摘要计算与复用判断之前**：这一轮刚沉淀上去的画像要立刻进
	// 「+profile:」摘要，否则同一轮保存的摘要还不含它，下一轮刷新就被当成
	// 画像变了，多问一次模型、多计一次次。
	a.bubaoProfileSedimentHumanLayer(profile)
	digest := bubaoProfileFactDigest(projects)
	if display := bubaoProfileScheduledDisplay(scheduled); len(display) > 0 {
		sum := sha256.Sum256([]byte(strings.Join(display, "\n")))
		digest = digest + "+sched:" + hex.EncodeToString(sum[:8])
	}
	// 画像进了推荐之后，画像变了也要重做这张卡。shadow / off 下画像不影响
	// 推荐，摘要照旧是空的 —— 那时候卡不该因为画像变而重做。
	if extra := a.bubaoProfileFactsDigest(); extra != "" {
		digest = digest + "+profile:" + extra
	}
	var existing *bubaoProfileBriefingFile
	if file, err := a.loadBubaoProfileBriefingFile(); err == nil {
		existing = file
	}
	decision := bubaoProfileDecideRefresh(existing, key, digest)
	if decision.Reuse || decision.KeepExisting {
		if existing == nil {
			return nil, nil
		}
		briefing := existing.Briefing
		if briefing.ActiveClass == "" && len(briefing.Suggestions) > 0 {
			briefing.ActiveClass = strings.TrimSpace(briefing.Suggestions[0].Class)
		}
		if len(briefing.Scenarios) == 0 {
			briefing.Scenarios = bubaoProfileApplicableScenarios(briefing.Profile)
		}
		if briefing.ActiveClass != "" && len(briefing.Alternatives[briefing.ActiveClass]) == 0 && len(briefing.Suggestions) > 0 {
			briefing.Alternatives = bubaoProfileCloneAlternatives(briefing.Alternatives)
			briefing.Alternatives[briefing.ActiveClass] = bubaoProfileCloneSuggestions(briefing.Suggestions)
		}
		// 这张卡用过没有？用过就照旧记着。重写时把摘要和次数一起抄回去，
		// 否则下一次打开会以为事实变了。
		if a.bubaoProfileApplySpentState(&briefing) {
			if err := a.saveBubaoProfileBriefingFile(&bubaoProfileBriefingFile{
				Key:         existing.Key,
				GeneratedAt: briefing.GeneratedAt,
				FactDigest:  existing.FactDigest,
				ModelCalls:  existing.ModelCalls,
				Briefing:    briefing,
			}); err != nil {
				log.Printf("[bubao] profile briefing save: %v", err)
			}
		}
		bubaoProfileState.Lock()
		bubaoProfileState.briefing = &briefing
		bubaoProfileState.Unlock()
		return &briefing, nil
	}
	// 人层渲染成「卡」（§9.3 路径三）：人层维度是唯一真相源 —— 卡上的习惯
	// 从人层渲染，机层特有的内容仍然现算（§9.4）。
	//
	// 放在沉淀**之后**：这一轮刚沉淀上去的结论，这一轮就该上卡（不然要等到
	// 下一次开程序才看见）。
	a.bubaoProfileApplyHumanCard(&profile)
	ctx, cancel := context.WithTimeout(context.Background(), bubaoProfileTimeout)
	defer cancel()
	greeting, suggestions, source, rankingCalls := a.bubaoProfileSuggest(ctx, profile)
	if len(suggestions) == 0 {
		// 画像失败或全部建议都不接地：退回通用开场模板卡。
		return a.bubaoProfileFallbackNow()
	}
	scenarios := bubaoProfileApplicableScenarios(profile)
	activeClass := strings.TrimSpace(suggestions[0].Class)
	if activeClass == "" {
		activeClass = bubaoProfileClassOf(profile)
	}
	// 次数跟着键走。键里有日期，新的一天不继承昨天已经用完的名额。
	previousCalls := bubaoProfileCarriedModelCalls(existing, key)
	briefing := BubaoProfileBriefing{
		Key:         key,
		TextVersion: bubaoProfileTextVersion,
		Day:         bubaoProfileToday(),
		Profile:     profile,
		Greeting:    greeting,
		Suggestions: suggestions,
		Source:      source,
		GeneratedAt: time.Now().Format(time.RFC3339),
		ActiveClass: activeClass,
		Scenarios:   scenarios,
		Alternatives: map[string][]BubaoProfileSuggestion{
			activeClass: bubaoProfileCloneSuggestions(suggestions),
		},
	}
	// 同一批项目之前那张卡：用户点过就记着，别让同一条建议再开一件活。
	a.bubaoProfileApplySpentState(&briefing)
	bubaoProfileState.Lock()
	bubaoProfileState.briefing = &briefing
	bubaoProfileState.Unlock()
	if err := a.saveBubaoProfileBriefingFile(&bubaoProfileBriefingFile{
		Key:         key,
		GeneratedAt: briefing.GeneratedAt,
		FactDigest:  digest,
		ModelCalls:  bubaoProfileModelCalls(previousCalls, source, decision.ChargeCall, rankingCalls),
		Briefing:    briefing,
	}); err != nil {
		log.Printf("[bubao] profile briefing save: %v", err)
	}
	return &briefing, nil
}

// bubaoProfileSpentState reads the transcript for what the operator
// already did with this card.
//
// 带回的是目录名单：接下过的目录仍锁着，别的目录和还没写过的自写仍能接。
// 没有目录名单、也没标过自写的旧整卡才整张作废。
func (a *App) bubaoProfileSpentState(key string, day string) bubaoProfileSpent {
	if a == nil || strings.TrimSpace(key) == "" {
		return bubaoProfileSpent{}
	}
	// 存档读不出来不是错：这张卡就当还没用过。
	return a.loadBubaoChatBriefingSpentState(key, day)
}

// bubaoProfileApplySpentState copies what the operator already did onto the
// card. It reports whether the card changed, so the caller can keep the file
// in step.
func (a *App) bubaoProfileApplySpentState(briefing *BubaoProfileBriefing) bool {
	if a == nil || briefing == nil {
		return false
	}
	spent := a.bubaoProfileSpentState(briefing.Key, bubaoProfileBriefingDay(*briefing))
	changed := false
	if spent.Picked != "" && briefing.Picked != spent.Picked {
		briefing.Picked = spent.Picked
		changed = true
	}
	if spent.Skipped && !briefing.Skipped {
		briefing.Skipped = true
		changed = true
	}
	if spent.FreeText && !briefing.FreeTextUsed {
		briefing.FreeTextUsed = true
		changed = true
	}
	if spent.Legacy && !briefing.PickedLegacy {
		briefing.PickedLegacy = true
		changed = true
	}
	have := map[string]bool{}
	for _, path := range briefing.PickedPaths {
		have[strings.ToLower(strings.TrimSpace(path))] = true
	}
	for path := range spent.Paths {
		if path == "" || have[path] {
			continue
		}
		briefing.PickedPaths = append(briefing.PickedPaths, path)
		have[path] = true
		changed = true
	}
	if changed {
		sort.Strings(briefing.PickedPaths)
	}
	return changed
}

// resetBubaoProfileBriefingForTests clears the in-process card.
func resetBubaoProfileBriefingForTests() {
	bubaoProfileState.Lock()
	bubaoProfileState.briefing = nil
	bubaoProfileState.Unlock()
}
