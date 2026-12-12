package user

import (
	"sort"
	"strings"
	"time"
)

// 画像的维度表。
//
// 存储维度是 10 条：旧 6 个（名字与工具契约不动）+ 新 4 个。
// 人层口径是 8 条（§2.2）：「领域与专长」由 domain_expertise + technical_level 组成，
// 「工具偏好」由 preferred_languages + tool_preferences 组成 —— D9 定的是「不合并」，
// 各自的存储维度都留着，只是渲染时并到同一条人层维度里。
//
// 维度分两组，决定更新节奏（§10.3）：
//   - 易变：当前主线与目标、协作节奏 —— 以周月计，事件驱动即时更新。
//   - 稳定：其余 —— 保留冷却，避免画像跟着情绪抖。

const (
	// DimensionCommunicationStyle 沟通方式：回答要多细、先结论还是先过程、什么语言。
	DimensionCommunicationStyle = "communication_style"
	// DimensionWorkPatterns 办事偏好：干活顺序、要不要先问、是否爱自己动手。
	DimensionWorkPatterns = "work_patterns"
	// DimensionDeliveryPreferences 交付偏好：产物形态、格式、命名。
	DimensionDeliveryPreferences = "delivery_preferences"
	// DimensionDomainExpertise 领域与专长：懂什么。
	DimensionDomainExpertise = "domain_expertise"
	// DimensionTechnicalLevel 技术水平：在这行多深。
	DimensionTechnicalLevel = "technical_level"
	// DimensionPreferredLanguages 偏好语言：Go、Python 那一组。
	DimensionPreferredLanguages = "preferred_languages"
	// DimensionToolPreferences 工具偏好：编辑器、包管理器、终端。
	DimensionToolPreferences = "tool_preferences"
	// DimensionCurrentGoals 当前主线与目标：这阵子在忙什么、想要什么结果。
	DimensionCurrentGoals = "current_goals"
	// DimensionTaboos 雷区与禁忌：明确说过「不要再」的事。
	DimensionTaboos = "taboos"
	// DimensionCollaborationRhythm 协作节奏：作息、活跃时段、响应期待。
	DimensionCollaborationRhythm = "collaboration_rhythm"
)

// DesktopOwnerID 是桌面主助手的档案标识。
//
// 它是「主档案」：存储仍用基座文件，老用户的画像不丢；其余助手身份各自一份（§12.1）。
// Hub 上的 profile-scope 也按它分（阶段二）。
const DesktopOwnerID = "desktop-user"

// StableDimensionCooldown 是稳定维度的冷却期。
//
// D12 定的是「事件驱动更新 + 稳定维度 1 天冷却」：偏好每轮都重算会让画像跟着情绪抖。
const StableDimensionCooldown = 24 * time.Hour

// DimensionNames 是全部存储维度的规范名，顺序即渲染顺序。
var DimensionNames = []string{
	DimensionCommunicationStyle,
	DimensionWorkPatterns,
	DimensionDeliveryPreferences,
	DimensionDomainExpertise,
	DimensionTechnicalLevel,
	DimensionPreferredLanguages,
	DimensionToolPreferences,
	DimensionCurrentGoals,
	DimensionTaboos,
	DimensionCollaborationRhythm,
}

// LayerDimension 是一条人层维度（§2.2 的 8 条口径）。
//
// 人层维度是「一个人怎么干活」；存储维度是落库的单位。
// 「领域与专长」「工具偏好」各由两个存储维度组成，其余一对一。
type LayerDimension struct {
	ID      string
	Label   string
	Members []string
}

// LayerDimensions 是 8 条人层维度，顺序即渲染顺序。
var LayerDimensions = []LayerDimension{
	{ID: DimensionCommunicationStyle, Label: "沟通方式", Members: []string{DimensionCommunicationStyle}},
	{ID: DimensionWorkPatterns, Label: "办事偏好", Members: []string{DimensionWorkPatterns}},
	{ID: DimensionDeliveryPreferences, Label: "交付偏好", Members: []string{DimensionDeliveryPreferences}},
	{ID: DimensionDomainExpertise, Label: "领域与专长", Members: []string{DimensionDomainExpertise, DimensionTechnicalLevel}},
	{ID: DimensionToolPreferences, Label: "工具偏好", Members: []string{DimensionPreferredLanguages, DimensionToolPreferences}},
	{ID: DimensionCurrentGoals, Label: "当前主线与目标", Members: []string{DimensionCurrentGoals}},
	{ID: DimensionTaboos, Label: "雷区与禁忌", Members: []string{DimensionTaboos}},
	{ID: DimensionCollaborationRhythm, Label: "协作节奏", Members: []string{DimensionCollaborationRhythm}},
}

// dimensionMeta 记一个存储维度的展示名、多值性、时效与互斥分组。
type dimensionMeta struct {
	// Label 是这个维度自己的名字（不是人层标签）。
	Label string
	// Multi 表示这个维度可以同时有多个值（Go 和 Python 并存）。
	Multi bool
	// TTL 是自动推断出来的值多久算过期。0 表示永不过期。
	TTL time.Duration
	// Volatile 表示这个维度易变，不走冷却。
	Volatile bool
	// kind 决定这一维的取值怎么归一（§19.44）。
	//
	// 自由文本维度不归一（沟通方式、办事偏好、领域专长……）—— 那些取值是
	// 用户自己的话，没有别名表可对。
	kind valueKind
	// ExclusiveGroups 是互斥取值分组：同一组里的取值是同一档（互相加强），
	// 不同组里的取值互斥（换结论、置信度下降）。
	ExclusiveGroups [][]string
}

// dimensionMetas 是存储维度表本体。
//
// TTL 照 D18 / §15.3 分档：协作节奏 30 天、当前主线 14 天、交付/沟通/办事 180 天、
// 领域与工具 365 天；雷区永不过期（D18：user_confirmed 与雷区不过期）。
var dimensionMetas = map[string]dimensionMeta{
	DimensionCommunicationStyle: {
		Label: "Communication Style",
		TTL:   180 * 24 * time.Hour,
	},
	DimensionWorkPatterns: {
		Label: "Work Patterns",
		TTL:   180 * 24 * time.Hour,
	},
	DimensionDeliveryPreferences: {
		Label: "Delivery Preferences",
		Multi: true,
		TTL:   180 * 24 * time.Hour,
	},
	DimensionDomainExpertise: {
		Label: "Domain Expertise",
		Multi: true,
		TTL:   365 * 24 * time.Hour,
	},
	DimensionTechnicalLevel: {
		Label: "Technical Level",
		TTL:   365 * 24 * time.Hour,
		// 这一维的取值就是**档位**：中英两套说法（资深 / senior）指的是
		// 同一档，归一到同一个名字（§19.44）。
		kind: valueKindExpertiseLevel,
		ExclusiveGroups: [][]string{
			{"入门", "新手", "初学", "初级", "beginner", "junior", "novice"},
			{"中级", "intermediate"},
			{"资深", "高级", "专家", "senior", "staff", "principal", "expert", "experienced"},
		},
	},
	DimensionPreferredLanguages: {
		Label: "Preferred Languages",
		Multi: true,
		TTL:   365 * 24 * time.Hour,
		// 语言有别名（golang / JavaScript / c++）：不归一就是「同一个人
		// 两种语言」（§19.44）。
		kind: valueKindLanguage,
	},
	DimensionToolPreferences: {
		Label: "Tool Preferences",
		Multi: true,
		TTL:   365 * 24 * time.Hour,
		// 工具同理：vscode / VS Code / visual studio code 是同一个编辑器。
		kind: valueKindTool,
	},
	DimensionCurrentGoals: {
		Label:    "Current Goals",
		Multi:    true,
		TTL:      14 * 24 * time.Hour,
		Volatile: true,
	},
	DimensionTaboos: {
		Label: "Taboos",
		Multi: true,
		TTL:   0,
	},
	DimensionCollaborationRhythm: {
		Label:    "Collaboration Rhythm",
		Multi:    true,
		TTL:      30 * 24 * time.Hour,
		Volatile: true,
		// 互斥分组照 §19.47：**四组**（上午 / 下午 / 晚上 / 周末），另把
		// 「下班后」并进晚上那组 —— 认档表里「下班后」就是晚上（§19.47
		// 「关键词照维度表里协作节奏的互斥分组…另认『下班后』= 晚上」）。
		//
		// 「工作日」**不是一档**：它是周末的**补集**。「我周末休息、工作日忙」
		// 是两条兼容的事实，不是矛盾 —— 把它单列一组会让「工作日」与「晚上」
		// 互相顶掉，画像把用户的意思改窄（§19.64）。
		ExclusiveGroups: [][]string{
			{"上午", "早上", "早晨", "morning"},
			{"下午", "afternoon"},
			{"晚上", "夜里", "夜间", "下班后", "evening", "night"},
			{"周末", "weekend"},
		},
	},
}

// dimensionAliases 把旧名与常见叫法归一到规范名。
//
// 旧的 6 个维度名原样保留 —— SQLite 表和 manage_user_model 工具都按名字读写，
// 改名会砸掉已有数据与工具契约。
var dimensionAliases = map[string]string{
	"communication_style":  DimensionCommunicationStyle,
	"work_patterns":        DimensionWorkPatterns,
	"delivery_preferences": DimensionDeliveryPreferences,
	"domain_expertise":     DimensionDomainExpertise,
	"technical_level":      DimensionTechnicalLevel,
	"preferred_languages":  DimensionPreferredLanguages,
	"tool_preferences":     DimensionToolPreferences,
	"current_goals":        DimensionCurrentGoals,
	"taboos":               DimensionTaboos,
	"collaboration_rhythm": DimensionCollaborationRhythm,

	// 英文别名。
	"communication style":  DimensionCommunicationStyle,
	"work patterns":        DimensionWorkPatterns,
	"delivery preferences": DimensionDeliveryPreferences,
	"domain expertise":     DimensionDomainExpertise,
	"technical level":      DimensionTechnicalLevel,
	"preferred languages":  DimensionPreferredLanguages,
	"tool preferences":     DimensionToolPreferences,
	"current goals":        DimensionCurrentGoals,
	"collaboration rhythm": DimensionCollaborationRhythm,

	// 口语别名。
	"communication": DimensionCommunicationStyle,
	"work_pattern":  DimensionWorkPatterns,
	"delivery":      DimensionDeliveryPreferences,
	"domain":        DimensionDomainExpertise,
	"technical":     DimensionTechnicalLevel,
	"languages":     DimensionPreferredLanguages,
	"tools":         DimensionToolPreferences,
	"goals":         DimensionCurrentGoals,
	"taboo":         DimensionTaboos,
	"rhythm":        DimensionCollaborationRhythm,
}

// dimensionLabelAliases 让中文标签与常见中文叫法也能落到存储维度上。
//
// 采集端的主力是 LLM 抽取（§2.5），模型回的多半是中文标签 —— 没有这张表，
// 「沟通方式: 简短」这种结果会被整条丢掉。
var dimensionLabelAliases = map[string]string{
	"沟通方式":    DimensionCommunicationStyle,
	"沟通风格":    DimensionCommunicationStyle,
	"交流方式":    DimensionCommunicationStyle,
	"办事偏好":    DimensionWorkPatterns,
	"工作模式":    DimensionWorkPatterns,
	"做事风格":    DimensionWorkPatterns,
	"交付偏好":    DimensionDeliveryPreferences,
	"交付方式":    DimensionDeliveryPreferences,
	"产物偏好":    DimensionDeliveryPreferences,
	"领域与专长":   DimensionDomainExpertise,
	"领域专长":    DimensionDomainExpertise,
	"领域":      DimensionDomainExpertise,
	"专长":      DimensionDomainExpertise,
	"技术水平":    DimensionTechnicalLevel,
	"技术层级":    DimensionTechnicalLevel,
	"水平":      DimensionTechnicalLevel,
	"偏好语言":    DimensionPreferredLanguages,
	"语言偏好":    DimensionPreferredLanguages,
	"编程语言":    DimensionPreferredLanguages,
	"工具偏好":    DimensionToolPreferences,
	"工具":      DimensionToolPreferences,
	"当前主线与目标": DimensionCurrentGoals,
	"当前目标":    DimensionCurrentGoals,
	"主线":      DimensionCurrentGoals,
	"目标":      DimensionCurrentGoals,
	"雷区与禁忌":   DimensionTaboos,
	"雷区":      DimensionTaboos,
	"禁忌":      DimensionTaboos,
	"协作节奏":    DimensionCollaborationRhythm,
	"节奏":      DimensionCollaborationRhythm,
}

// CanonicalDimensionName 把一个维度名归一到规范名。
// 旧名、中文标签、英文标签都认；未知名返回空串。
func CanonicalDimensionName(name string) string {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return ""
	}
	if canonical, ok := dimensionAliases[key]; ok {
		return canonical
	}
	if canonical, ok := dimensionLabelAliases[key]; ok {
		return canonical
	}
	return ""
}

// DimensionMeta 返回一个维度的元信息。未知维度返回 false。
func DimensionMeta(name string) (dimensionMeta, bool) {
	canonical := CanonicalDimensionName(name)
	if canonical == "" {
		return dimensionMeta{}, false
	}
	meta, ok := dimensionMetas[canonical]
	return meta, ok
}

// DimensionLabel returns the display label of a dimension ("" when unknown).
func DimensionLabel(name string) string {
	meta, ok := DimensionMeta(name)
	if !ok {
		return ""
	}
	return meta.Label
}

// IsMultiDimension 说这个维度能否同时有多个值。
func IsMultiDimension(name string) bool {
	meta, ok := DimensionMeta(name)
	return ok && meta.Multi
}

// IsVolatileDimension 说这个维度是否易变（不走冷却）。
func IsVolatileDimension(name string) bool {
	meta, ok := DimensionMeta(name)
	return ok && meta.Volatile
}

// DimensionTTL 返回一个维度的自动过期时长。0 表示永不过期。
func DimensionTTL(name string) time.Duration {
	meta, ok := DimensionMeta(name)
	if !ok {
		return 0
	}
	return meta.TTL
}

// LayerDimensionFor 返回包含某个存储维度的人层维度。
func LayerDimensionFor(storageName string) (LayerDimension, bool) {
	canonical := CanonicalDimensionName(storageName)
	if canonical == "" {
		return LayerDimension{}, false
	}
	for _, layer := range LayerDimensions {
		for _, member := range layer.Members {
			if member == canonical {
				return layer, true
			}
		}
	}
	return LayerDimension{}, false
}

// mergeValues 把新值并进一组值，保持稳定顺序并去重。
//
// 多值维度里「又说了 Python」不是矛盾，是补充 —— 所以这里是并集。
func mergeValues(existing []string, incoming string) []string {
	value := strings.TrimSpace(incoming)
	if value == "" {
		return existing
	}
	for _, item := range existing {
		if strings.EqualFold(item, value) {
			return existing
		}
	}
	out := append(append([]string(nil), existing...), value)
	return out
}

// sortValues 让值的顺序稳定，便于比较与测试。
func sortValues(values []string) []string {
	if len(values) == 0 {
		return values
	}
	out := append([]string(nil), values...)
	sort.SliceStable(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// exclusiveGroupIndex 说一个取值落在哪个互斥分组。找不到返回 -1。
func exclusiveGroupIndex(value string, groups [][]string) int {
	lower := strings.ToLower(value)
	for i, group := range groups {
		for _, keyword := range group {
			keyword = strings.ToLower(strings.TrimSpace(keyword))
			if keyword == "" {
				continue
			}
			if strings.Contains(lower, keyword) {
				return i
			}
		}
	}
	return -1
}

// exclusiveConflict 找出与新值互斥的已有取值。
//
// 「入门」与「资深」互斥（换结论）；「senior」与「expert」同档（互相加强）。
//
// **互斥 = 不同档**（§12.2 / §2.4 第 3 条）：同一组里的取值是同一档，互相
// 加强；不同组里的取值才互斥。落在**任何一组之外**的取值（说不出是哪一档）
// 跟谁都不互斥 —— 它是补充。
//
// 这一条以前判反了（同组当成矛盾、不同组当成补充）：单值维度走
// `sameExclusiveGroup` 躲过了，多值维度（协作节奏）整套判反了（§19.64）。
func exclusiveConflict(existing []string, incoming string, groups [][]string) (int, bool) {
	if len(groups) == 0 {
		return 0, false
	}
	newGroup := exclusiveGroupIndex(incoming, groups)
	if newGroup < 0 {
		return 0, false
	}
	for i, value := range existing {
		group := exclusiveGroupIndex(value, groups)
		if group >= 0 && group != newGroup {
			return i, true
		}
	}
	return 0, false
}

// dropExclusiveTier 把某一档的取值从集合里摘掉。
//
// 一档一个位：说「晚上」之后，同一档的旧取值（上午、早上）要**一起**让位 ——
// 只换掉一个还留着另一个，画像里就还是有两档打架的作息（§19.64）。
func dropExclusiveTier(values []string, tier int, groups [][]string) []string {
	if tier < 0 {
		return values
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if exclusiveGroupIndex(value, groups) == tier {
			continue
		}
		out = append(out, value)
	}
	return out
}

// DimensionExclusiveGroups 返回某个维度的互斥取值分组（只读副本）。
//
// 认档表（guiapp 的协作节奏分档）与维度表要**同一份**关键词：两份各写一份
// 的坏处是「认得出的档位」与「判得了互斥的档位」对不上 —— 「下班后」在一边
// 算晚上、在另一边不算任何组；「工作日」在一边算一档、在另一边没人认
// （§19.64）。
func DimensionExclusiveGroups(name string) [][]string {
	meta, ok := dimensionMetas[CanonicalDimensionName(name)]
	if !ok {
		return nil
	}
	out := make([][]string, len(meta.ExclusiveGroups))
	for i, group := range meta.ExclusiveGroups {
		out[i] = append([]string(nil), group...)
	}
	return out
}

// sameExclusiveGroup 说两个取值是否落在同一互斥分组（同档）。
func sameExclusiveGroup(left string, right string, groups [][]string) bool {
	if len(groups) == 0 {
		return false
	}
	lg := exclusiveGroupIndex(left, groups)
	rg := exclusiveGroupIndex(right, groups)
	return lg >= 0 && lg == rg
}
