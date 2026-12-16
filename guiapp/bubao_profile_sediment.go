package guiapp

// M8 的结论往上沉淀进人层（§9.3 路径一 / §9.6 验收 / D6 的 F1）。
//
// F1「分层 + 贯通」有两条腿：**往下**（人层影响 M8 的措辞与过滤，§9.3 路径二）
// 与**往上**（M8 算出的模式级结论沉淀成人层维度，§9.3 路径一）。往下那条腿
// 落地了（雷区硬过滤、办事偏好换动词、Why 变短），往上这条腿一直没有代码：
// M8 算出来的「同一类活反复出现」「产出清一色是文档」只留在当天那张卡上 ——
// 换个机器就没了。而它们说的正是**这个人怎么干活**（§2.3：机层是「这台机器」
// 的，人层才是「这个人」的）。
//
// 四条硬约束：
//
//   - **脱名**：人层不许带本机路径、项目名、文件名（§4.6 隐私红线）。所以沉淀
//     的取值是**模式级**的固定措辞，不是把 M8 那句话抄过来 —— M8 那句话里带
//     项目名（「「报表工具」冷了很久」）。
//   - **不覆盖用户明说的话**：用户确认过的维度（user_confirmed）整条跳过
//     （§9.6 验收第三条）。
//   - **不与回流抢位置**：办事偏好是**单值**维度，回流信号（接受/跳过建议）
//     写的就是它（§10.4）—— 机器推断去写它，就是把回流写进去的那条顶掉、
//     置信度砍半（§2.4 规矩三）。所以单值维度**只在它还空着的时候**写。
//   - **幂等**：同一个取值已经在维度里就跳过 —— 不重复写，置信度也不会被
//     机器推断一路抬到 1.0。

import (
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// bubaoProfileSedimentValue 是要沉淀进人层的一条结论。
type bubaoProfileSedimentValue struct {
	// dimension 是落到哪一维。
	dimension string
	// value 是写进去的取值（脱名后的模式级措辞）。
	value string
	// evidence 是这条结论的观察 —— 它跟着画像上云，所以也要脱名。
	evidence string
}

// bubaoProfileSedimentValues 从机层结论里挑出该沉淀进人层的那些。
//
// 只认 M8 已经算出来的**事实**（习惯那几条），不自己另算一套：机层算的是
// 这台机器上的项目，人层要的是「这个人怎么干活」，两边对得上才沉淀。
func bubaoProfileSedimentValues(profile BubaoUserProfile) []bubaoProfileSedimentValue {
	var out []bubaoProfileSedimentValue
	// 交付偏好：产出是什么形状（§9.6 明写的那一条验收）。
	docs, code, _ := bubaoProfileArtifactShape(profile.Projects)
	switch {
	case docs > 0 && code == 0:
		out = append(out, bubaoProfileSedimentValue{
			dimension: user.DimensionDeliveryPreferences,
			value:     "产出清一色是文档",
			evidence:  "最近这些项目交出来的全是文档类文件",
		})
	case code > 0 && docs == 0 && len(profile.Projects) > 1:
		out = append(out, bubaoProfileSedimentValue{
			dimension: user.DimensionDeliveryPreferences,
			value:     "产出以工程件为主",
			evidence:  "最近这些项目交出来的全是工程件，文档类的一个都没有",
		})
	}
	// 当前主线与目标：主线（脱名后才准进 —— 主线可能来自用户自己写的标签）。
	// 簿记标签翻出来的工作类型（「自己手动发起的小活儿」）不是目标，不能沉淀。
	if focus := strings.TrimSpace(profile.Focus); focus != "" &&
		!bubaoProfileFocusCarriesProjectName(focus, profile.Projects) &&
		!bubaoProfileIsInternalWorkLabel(focus) {
		out = append(out, bubaoProfileSedimentValue{
			dimension: user.DimensionCurrentGoals,
			value:     focus,
			evidence:  "最近这些项目大多在做同一类活：" + focus,
		})
	}
	// 办事偏好：同一类活反复出现（M8 自己说这是最值钱的一条），
	// 没有它再看开工比收尾多不多。
	// 沉淀的是「这个人是否在重复做同类活」，与那件活是否已经排了定时
	// 任务无关，所以用不过滤 Scheduled 的真重复判据。
	if len(bubaoProfileRealRepeats(profile.Projects, profile.Lang)) > 0 {
		out = append(out, bubaoProfileSedimentValue{
			dimension: user.DimensionWorkPatterns,
			value:     "反复做的同类活适合交出去",
			evidence:  "同一类活在几个项目里反复出现",
		})
	} else if started, shipped := bubaoProfileShippedCounts(profile.Projects); started > 0 && started > shipped {
		out = append(out, bubaoProfileSedimentValue{
			dimension: user.DimensionWorkPatterns,
			value:     "开工多于收尾，先把手头开了的收掉",
			evidence:  "开了的项目比交出东西的多",
		})
	}
	return out
}

// bubaoProfileFocusCarriesProjectName 说这条主线里是不是带着项目名。
//
// 主线是「工作类型」的标签，但它可能来自用户自己写的标签 —— 用户标签可以
// 是任何东西，包括项目名。人层不许带项目名（§4.6），所以带项目名的主线
// 整条不进人层。
func bubaoProfileFocusCarriesProjectName(focus string, projects []BubaoProfileProject) bool {
	focus = strings.TrimSpace(focus)
	if focus == "" {
		return true
	}
	if user.ContainsLocalPath(focus) {
		return true
	}
	lowered := strings.ToLower(focus)
	for _, project := range projects {
		name := strings.TrimSpace(project.Name)
		if len([]rune(name)) < 2 {
			continue
		}
		if strings.Contains(lowered, strings.ToLower(name)) {
			return true
		}
	}
	return false
}

// bubaoProfileSedimentHumanLayer 把 M8 算出来的模式级结论写进人层维度。
//
// 返回真正写进去的条数。
func (a *App) bubaoProfileSedimentHumanLayer(profile BubaoUserProfile) int {
	if a == nil || !user.ProfileModeCollects() {
		// off：画像完全不参与 —— 一个字都不写（§18.1）。
		return 0
	}
	values := bubaoProfileSedimentValues(profile)
	if len(values) == 0 {
		return 0
	}
	model := a.userModelForOwner(desktopUserID)
	if model == nil {
		return 0
	}
	latestActivity := bubaoProfileLatestActivity(profile.Projects)
	written := 0
	for _, item := range values {
		dim, ok := user.ProfileDimension(model.GetProfile(), item.dimension)
		if !ok {
			continue
		}
		if dim.UserConfirmed {
			// 用户明说的话压过一切（§2.4 规矩二）：整条跳过，连证据都不补。
			continue
		}
		if dim.SupersededByClear(item.dimension, item.value, latestActivity) {
			// 用户明确清空了这一维或删掉了这条取值，且之后没有更新的项目活动：
			// 机器推断不得把刚删掉的偏好重新复活。
			continue
		}
		// 过期的那一维要重新点亮：过期是「值还在、置信度归零、不进提示词」
		// （§15.3），值并没有被删掉 —— 只看「值在不在」的话，这一维就永远
		// 过期下去，机器算出来的结论再也点不亮它。
		now := time.Now()
		ttl := user.DimensionTTL(item.dimension)
		expired := dim.IsExpired(now, ttl)
		if !expired {
			if bubaoProfileSedimentHasFreshValue(dim, item.value, now, ttl) {
				// 幂等：同一个取值还在新鲜期就不重写；若仅该单项按取值级 TTL
				// 过期了，允许重新点亮它。
				continue
			}
			if !user.IsMultiDimension(item.dimension) && dim.DisplayValue() != "" {
				// 单值维度已经有结论了：那是回流信号或用户明说的话写进去的，
				// 机器推断不跟它抢位置（§10.4 的单值语义）。
				continue
			}
		}
		evidence := user.Evidence{
			Observation: item.evidence,
			Timestamp:   time.Now(),
			Source:      "pattern",
		}
		if err := model.UpdateDimension(item.dimension, item.value, evidence); err != nil {
			continue
		}
		written++
	}
	if written == 0 {
		return 0
	}
	if err := model.Save(); err != nil {
		// 落盘失败要说得出来（§10.3）：用户明说的一句话不该只活在内存里。
		log.Printf("[bubao] profile sediment save: %v", err)
		return written
	}
	a.syncProfileState(desktopUserID)
	// 沉淀出来的结论是人层的东西，换台机器该继续用 —— 上云。
	a.ScheduleProfileSync(desktopUserID)
	// 仅通知前端（欢迎页/设置页）画像已更新，不反向重触发布宝简报自身，避免重入循环。
	a.emitEvent(EventUserProfileUpdated, map[string]any{
		"mode": user.ResolveProfileMode(),
	})
	return written
}

// bubaoProfileSedimentHasFreshValue 说这一维里是不是已经有这条**未过期**的取值了。
func bubaoProfileSedimentHasFreshValue(dim user.Dimension, value string, now time.Time, ttl time.Duration) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	for _, item := range dim.FreshValues(now, ttl) {
		if strings.TrimSpace(item) == value {
			return true
		}
	}
	return false
}

// bubaoProfileLatestActivity 返回这批项目里最晚的一次活动时刻（无合法时刻则返回零值）。
func bubaoProfileLatestActivity(projects []BubaoProfileProject) time.Time {
	var latest time.Time
	for _, project := range projects {
		if at, ok := bubaoProfileActivityTime(project.LastActivity); ok && at.After(latest) {
			latest = at
		}
	}
	return latest
}
