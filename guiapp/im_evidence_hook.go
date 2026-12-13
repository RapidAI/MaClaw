package guiapp

// Evidence collection hook for the GUI agent loop.
// After each agent turn, launches a goroutine to analyze the user message
// for profile signals. Flushes the batch queue every 10 turns or at session end.
// All analysis runs asynchronously and MUST NOT block the agent loop response.

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

// evidenceTurnCounter tracks per-user turn counts for batch flush scheduling.
// Keyed by userID, value is *atomic.Int64.
var evidenceTurnCounters sync.Map

// profileEvidenceTimeout bounds one batch extraction call.
const profileEvidenceTimeout = 20 * time.Second

// profileExtractionSystemPrompt asks the model for one dimension:value per line.
const profileExtractionSystemPrompt = `你从用户的话里抽取「这个人怎么干活」的偏好。
只输出有依据的行，每行一条：维度名: 值
维度只能从下面这份表里选（中文名或英文名都行）：
- 沟通方式 (communication_style)：回答要多细、先结论还是先过程、什么语言
- 办事偏好 (work_patterns)：干活顺序、要不要先问、是否爱自己动手
- 交付偏好 (delivery_preferences)：产物形态、格式、命名
- 领域与专长 (domain_expertise)：懂什么
- 技术水平 (technical_level)：入门/中级/资深
- 偏好语言 (preferred_languages)：Go、Python 那一组
- 工具偏好 (tool_preferences)：编辑器、包管理器、终端
- 当前主线与目标 (current_goals)：这阵子在忙什么、想要什么结果
- 协作节奏 (collaboration_rhythm)：作息、活跃时段、响应期待
没有依据就一行都不输出。值要短，一句话以内。不要输出解释。`

// collectDesktopProfileEvidenceAsync feeds utterances from non-IM desktop
// surfaces (Bubao Workbench and MBot Desktop Workspace) into desktop-user's
// profile collector without blocking the caller. It shares the per-owner turn
// counter with IM evidence collection so batch LLM extraction flushes every 10
// desktop turns even if the user interacts primarily through Bubao/MBot.
func (a *App) collectDesktopProfileEvidenceAsync(userMessage string) {
	if a == nil || strings.TrimSpace(userMessage) == "" {
		return
	}
	if !user.ProfileModeCollects() {
		return
	}
	ownerID := user.DesktopOwnerID
	collector := a.evidenceCollectorForOwner(ownerID)
	if collector == nil {
		return
	}
	counterVal, _ := evidenceTurnCounters.LoadOrStore(ownerID, &atomic.Int64{})
	turns := counterVal.(*atomic.Int64).Add(1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				fmt.Printf("[evidence_hook] panic in desktop Analyze: %v\n", r)
			}
		}()
		if collector.Analyze(userMessage) {
			saveProfileModel(a, ownerID)
			a.ScheduleProfileSync(ownerID)
			a.notifyProfileConsumersChanged()
		}
		saveProfileBatchQueue(a, ownerID, collector)
		// Flush on App — Bubao/MBot must not depend on imHandler being wired.
		if turns%10 == 0 {
			if _, err := a.flushEvidenceBatch(ownerID, a.profileEvidenceSummarizer(ownerID)); err != nil {
				fmt.Printf("[evidence_hook] desktop flush batch failed: %v\n", err)
			}
		}
	}()
}

// getEvidenceCollector returns the evidence collector of one owner.
// Returns nil if the user model is not available.
func (h *IMMessageHandler) getEvidenceCollector(ownerID string) *user.Collector {
	if h.app == nil {
		return nil
	}
	return h.app.evidenceCollectorForOwner(profileOwnerForHumanLayer(ownerID))
}

// runEvidenceCollection launches an async goroutine to analyze the user message
// for profile signals. It also tracks turn count and flushes the batch queue
// every 10 turns. This function MUST NOT block — all work happens in goroutines.
func (h *IMMessageHandler) runEvidenceCollection(userID, userMessage string) {
	if userMessage == "" {
		return
	}
	// off：画像完全不参与 —— 不采集、不注入、不推荐（§18.6）。
	if !user.ProfileModeCollects() {
		return
	}

	ownerID := profileOwnerForHumanLayer(userID)
	collector := h.getEvidenceCollector(ownerID)
	if collector == nil {
		return
	}

	// Increment turn counter for this user (normalized owner key).
	counterVal, _ := evidenceTurnCounters.LoadOrStore(ownerID, &atomic.Int64{})
	counter := counterVal.(*atomic.Int64)
	turns := counter.Add(1)

	// Launch async analysis — must not block the agent loop response.
	// Flush batch every 10 turns sequentially in the SAME goroutine after
	// Analyze + saveProfileBatchQueue so turn 10 is included and never races.
	go func() {
		defer func() {
			if r := recover(); r != nil {
				fmt.Printf("[evidence_hook] panic in Analyze: %v\n", r)
			}
		}()
		// 画像变了就落盘：用户亲口纠正的一句话不该只活在内存里 ——
		// 重启就没了，那不叫「立刻生效」（§10.3）。
		if collector.Analyze(userMessage) {
			saveProfileModel(h.app, ownerID)
			// 画像变了就推一份到 Hub（去抖、软失败，不挡对话）。
			//
			// 只在**真的变了**的时候推 —— 每来一句话就推一次是 Hub 上的无谓
			// 往返，而且会把「有改动还没上云」这条信号冲淡。
			if h.app != nil {
				h.app.ScheduleProfileSync(ownerID)
				if ownerID == user.DesktopOwnerID {
					h.app.notifyProfileConsumersChanged()
				}
			}
		}
		// 队列入队后立刻落盘：用户说过的话不该因为进程退出就消失 ——
		// 批量抽取是画像的主力采集路径（§2.5），这一批没抽出来就一直排着，
		// 直到抽出来为止。
		saveProfileBatchQueue(h.app, ownerID, collector)

		if turns%10 == 0 {
			if _, err := h.flushEvidenceBatch(ownerID, h.profileEvidenceSummarizer(ownerID)); err != nil {
				fmt.Printf("[evidence_hook] flush batch failed: %v\n", err)
			}
		}
	}()
}

// flushEvidenceBatch 把批量队列抽一遍：抽到的东西要留住，也要上云。
//
// 以前这条路上只落盘、不上云 —— 批量抽取是「主力」采集路径（沟通方式、
// 办事偏好这些最该跨端的维度），抽出来的东西停在本地，另一台机器看不到。
//
// 总开关（§18.1）：off 模式下画像**一个字都不写** —— 这一条以前漏了。
//
// 采集入口（`runEvidenceCollection`）查了开关，所以 off 模式下不会有新的话
// 进队；但**上一个进程攒下的那批还在磁盘上**（队列落盘）。`/new`、`/exit`、
// 「新会话」三个入口都会走到这里 —— 于是 off 模式下照样打模型（烧掉共享的
// 每日额度）、照样把维度写进画像并落盘、队列空了磁盘上那份也被删掉。
//
// off 是出事时的回滚开关：回滚之后画像还在读写，比没有这个开关还糟。
//
// **队列不清**：off 只是「不参与」，不是「把用户说过的话扔了」—— 那批话
// 留在磁盘上，切回 shadow/on 之后照旧能被抽出来。
//
// 实现挂在 App 上：布宝工作台 / MBot 桌面工作区不经过 IM handler，也必须
// 能每 10 轮把队列抽出来；IM 入口通过这一层转发。
func (a *App) flushEvidenceBatch(userID string, summarize func(string) (string, error)) (int, error) {
	if a == nil {
		return 0, nil
	}
	if !user.ProfileModeCollects() {
		// off：画像完全不参与 —— 不打模型、不写画像、队列原样留在磁盘上。
		return 0, nil
	}
	ownerID := profileOwnerForHumanLayer(userID)
	collector := a.evidenceCollectorForOwner(ownerID)
	if collector == nil {
		return 0, nil
	}
	applied, err := collector.FlushBatch(summarize)
	// 批量抽出来的东西也要留住（重启就忘了）。
	saveProfileModel(a, ownerID)
	// 队列在 flush 之后要重新落盘：抽成功 → 队列空了（删文件）；抽失败 →
	// 那批被放回去了（写回文件），下次开机还在。
	saveProfileBatchQueue(a, ownerID, collector)
	if applied > 0 {
		a.ScheduleProfileSync(ownerID)
		if ownerID == user.DesktopOwnerID {
			a.notifyProfileConsumersChanged()
		}
	}
	return applied, err
}

func (h *IMMessageHandler) flushEvidenceBatch(userID string, summarize func(string) (string, error)) (int, error) {
	if h == nil || h.app == nil {
		return 0, nil
	}
	return h.app.flushEvidenceBatch(userID, summarize)
}

// saveProfileModel 把画像写回本地存储。
//
// 落盘失败要说得出来：用户亲口纠正的一句话丢在内存里，重启就忘了 ——
// 而「立刻生效」是这一轮的口径。
func saveProfileModel(app *App, ownerID string) {
	if app == nil {
		return
	}
	model := app.userModelForOwner(ownerID)
	if model == nil {
		return
	}
	if err := model.Save(); err != nil {
		log.Printf("[profile] save failed owner=%q: %v", ownerID, err)
		return
	}
	app.syncProfileState(ownerID)
}

// flushEvidenceOnSessionEnd flushes the evidence batch queue and resets the
// session state. Called on /new, /reset, /exit commands. Runs in a goroutine
// to avoid blocking the command response.
//
// 总开关（§18.1）：off 模式下整条路都不走 —— 连 collector 都不建。
//
// `getEvidenceCollector` 会打开画像的 SQLite 存储（建表、导旧档案），off 模式
// 下那是不该发生的副作用：画像「一个字都不写」也包括不在用户的数据目录里
// 凭空造一份出来。`flushEvidenceBatch` 里那道闸拦住的是**抽**与**写**，这一道
// 拦的是**建库**。
func (h *IMMessageHandler) flushEvidenceOnSessionEnd(userID string) {
	ownerID := profileOwnerForHumanLayer(userID)
	if !user.ProfileModeCollects() {
		// off：画像完全不参与（§18.6）。队列原样留在磁盘上，切回 shadow/on
		// 之后照旧能被抽出来。
		evidenceTurnCounters.Delete(ownerID)
		return
	}
	collector := h.getEvidenceCollector(ownerID)
	if collector == nil {
		return
	}

	// Reset turn counter for this user.
	evidenceTurnCounters.Delete(ownerID)

	go func() {
		defer func() {
			if r := recover(); r != nil {
				fmt.Printf("[evidence_hook] panic in session-end flush: %v\n", r)
			}
		}()
		if _, err := h.flushEvidenceBatch(ownerID, h.profileEvidenceSummarizer(ownerID)); err != nil {
			fmt.Printf("[evidence_hook] session-end flush failed: %v\n", err)
		}
		collector.ResetSession()
	}()
}

// profileModelCallAllowed asks for one call from the shared daily budget.
//
// 额度闸只有一处实现（`app_profile_budget.go`）：画像侧的四个模型调用点共用
// 它，问一次 Hub、Hub 不通退回本机计数。
func (h *IMMessageHandler) profileModelCallAllowed(ownerID string) bool {
	if h != nil && h.app != nil {
		return h.app.profileModelCallAllowed(ownerID)
	}
	// 没有 App 就分不出账号（账号身份读的是 App 上的配置）：退回机器级桶 ——
	// 宁可这台机器严一点，也不能让某个账号超发（D17 是账号级总闸）。
	return user.DefaultModelCallBudget.AllowAccount("", time.Now())
}

// profileEvidenceSummarizer wires the real LLM extraction callback on App so
// Bubao/MBot desktop collection can flush without an IM handler.
//
// 采集端的主力是模型（§2.5）：批量喂近 N 轮对话，抽出 dimension:value 逐行。
// 没配模型、模型调用失败、额度用尽，都只是「这一轮没抽到」—— 不阻塞对话，
// 画像停更但不清空（§18.3：预算只降级质量，不降级可用性）。
func (a *App) profileEvidenceSummarizer(ownerID string) func(string) (string, error) {
	return func(text string) (string, error) {
		if a == nil || strings.TrimSpace(text) == "" {
			return "", nil
		}
		cfg := a.GetMaclawLLMConfig()
		if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
			return "", fmt.Errorf("LLM not configured")
		}
		// 每日总闸（D17）：额度用尽就本轮不抽，下轮再抽。
		// 计数优先问 Hub（两台机器共享一份），Hub 不通时退回本机计数。
		if !a.profileModelCallAllowed(ownerID) {
			return "", fmt.Errorf("profile model call budget exhausted for %q", ownerID)
		}
		client := http.DefaultClient
		if a.imHandler != nil && a.imHandler.client != nil {
			client = a.imHandler.client
		}
		messages := []interface{}{
			map[string]string{"role": "system", "content": profileExtractionSystemPrompt},
			map[string]string{"role": "user", "content": text},
		}
		resp, err := agent.DoSimpleLLMRequest(cfg, messages, client, profileEvidenceTimeout)
		if err != nil {
			return "", err
		}
		if resp == nil {
			return "", nil
		}
		return resp.Content, nil
	}
}

func (h *IMMessageHandler) profileEvidenceSummarizer(ownerID string) func(string) (string, error) {
	if h != nil && h.app != nil {
		// Prefer App summarizer; when a standalone LLM config is wired on the
		// handler (tests / headless IM), keep that override.
		if h.standaloneConfig == nil || h.standaloneConfig.LLMConfigFunc == nil {
			return h.app.profileEvidenceSummarizer(ownerID)
		}
	}
	return func(text string) (string, error) {
		if strings.TrimSpace(text) == "" {
			return "", nil
		}
		cfg := h.getMaclawLLMConfig()
		if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
			return "", fmt.Errorf("LLM not configured")
		}
		if !h.profileModelCallAllowed(ownerID) {
			return "", fmt.Errorf("profile model call budget exhausted for %q", ownerID)
		}
		client := h.client
		if client == nil {
			client = http.DefaultClient
		}
		messages := []interface{}{
			map[string]string{"role": "system", "content": profileExtractionSystemPrompt},
			map[string]string{"role": "user", "content": text},
		}
		resp, err := agent.DoSimpleLLMRequest(cfg, messages, client, profileEvidenceTimeout)
		if err != nil {
			return "", err
		}
		if resp == nil {
			return "", nil
		}
		return resp.Content, nil
	}
}
