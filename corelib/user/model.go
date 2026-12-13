package user

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Dimension represents a single profile dimension with confidence tracking.
//
// Value 是单值维度的结论（互斥取值，如「技术水平 = 资深」）。
// Values 是多值维度的取值集合（可并存，如「Go」「Python」「vim」）——
// 一个 string 装不下多值偏好，见 docs/user-profile-server-plan-zh.md §12.2。
type Dimension struct {
	Value         string     `json:"value"`
	Values        []string   `json:"values,omitempty"`
	Confidence    float64    `json:"confidence"` // [0, 1]
	Evidence      []Evidence `json:"evidence"`
	UserConfirmed bool       `json:"user_confirmed"`
	// UpdatedAt 是这条结论最后一次变化的时刻。
	UpdatedAt time.Time `json:"updated_at,omitempty"`
	// ExpiredAt 非空表示这条自动推断的结论已过期：置信度归零、值保留
	// 但不进提示词。语义照记忆层的 entryExpiredAt（§15.3）。
	ExpiredAt *time.Time `json:"expired_at,omitempty"`
	// ValueUpdatedAt 是每条取值**最后一次被提到**的时刻（取值级时效，§19.76）。
	//
	// **为什么需要它**：多值维度的维度级时间戳被**任何**一次写入刷新
	// （新值并进来就整维刷新），于是三年前说的那条取值跟着维度一起「保鲜」——
	// 维度级 TTL 治不了多值维度里的僵尸结论，而 §15.3 想治的正是那个。
	// 每条取值带自己的时刻，过期就按它自己的算。
	//
	// 老画像没有这张表：回落到维度级 UpdatedAt（迁移会补上，见 §19.76）。
	ValueUpdatedAt map[string]time.Time `json:"value_updated_at,omitempty"`
	// ClearedAt 非空表示用户**明确删掉**过这一维度：值与证据都清了，
	// 但删除这件事要跟着画像走 —— 另一台机器上那条偏好也得跟着没。
	//
	// 为什么要有这个标记：文档里少一个维度，两种意思分不开 ——「这台机器
	// 不知道这一维」与「用户把它删了」。以前不分，用户在 A 上删掉的偏好，
	// 在 B 上拉回来时原封不动（合并只处理文档里有的维度）。带着这个标记
	// 才分得开：空值 + 删除时刻 = 删过（§4.5）。
	ClearedAt *time.Time `json:"cleared_at,omitempty"`

	// ValueClearedAt 是**逐值**的删除墓碑：用户撤掉某一条取值时的时刻。
	//
	// 为什么需要它：ClearedAt 说的是「整条维度删了」，而「撤掉这一条」是
	// 另一件事 —— 雷区是一条一条加的，用户撤掉其中一条时整条维度还在。
	// 多值维度跨端合并取**并集**（§12.2），没有墓碑的话撤掉的那条会被
	// 另一台机器推回来时复活（§19.109）。
	//
	// 键是**匹配键**（valueMatchKey）：雷区按折词后的关键词算 —— 消费端
	// 就是拿那个关键词卡候选文案的，墓碑必须按同一把尺子算，撤掉了还照样
	// 被挡等于没撤。
	ValueClearedAt map[string]time.Time `json:"value_cleared_at,omitempty"`
}

// Evidence records an observation that informed a dimension.
type Evidence struct {
	Observation string    `json:"observation"`
	Timestamp   time.Time `json:"timestamp"`
	Source      string    `json:"source"` // "pattern", "llm", "user", "explicit"
}

// Profile is the complete user model.
//
// 维度按规范名取；旧名仍可读（CanonicalDimensionName 认别名）。
type Profile struct {
	CommunicationStyle  Dimension `json:"communication_style"`
	WorkPatterns        Dimension `json:"work_patterns"`
	DeliveryPreferences Dimension `json:"delivery_preferences,omitempty"`
	DomainExpertise     Dimension `json:"domain_expertise"`
	TechnicalLevel      Dimension `json:"technical_level"`
	PreferredLanguages  Dimension `json:"preferred_languages"`
	ToolPreferences     Dimension `json:"tool_preferences"`
	// 新增的 4 个维度。
	CurrentGoals        Dimension `json:"current_goals,omitempty"`
	Taboos              Dimension `json:"taboos,omitempty"`
	CollaborationRhythm Dimension `json:"collaboration_rhythm,omitempty"`
}

// Model manages the user profile lifecycle.
//
// 每个 owner 一份模型（隔离粒度见 §12.1）：同一台机器上跑着多个助手会话时，
// A 的偏好不能进 B 的档案。桌面主助手用基座文件（老数据不丢），
// 其余助手身份各用各的存储文件。
type Model struct {
	profile  Profile
	filePath string
	ownerID  string
	store    *userModelStore
	mu       sync.RWMutex
}

// NewModel loads or initializes the user profile from SQLite next to filePath.
// The legacy JSON file is imported once; a missing or corrupted file produces
// an empty profile, matching the original file-backed behavior.
func NewModel(filePath string) (*Model, error) {
	return NewModelForOwner(filePath, "")
}

// NormalizeOwnerID 归一画像的 owner id。
//
// 基座文件（老用户那份）的规范主人是桌面主助手（DesktopOwnerID）：**空 owner
// 与它指的是同一个文件**（§12.1：主档案用基座文件，老用户的画像不丢）。
//
// 两种写法必须落在**同一个 id** 上 —— 同一个文件开成两份内存副本的话，落盘
// （先删后写）时后写的那份会把前一份的改动整份盖掉：用户刚说过的话当场
// 没了，而且没有任何人看得见。
func NormalizeOwnerID(ownerID string) string {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return DesktopOwnerID
	}
	return ownerID
}

// NewModelForOwner loads or initializes the profile of one owner.
//
// 桌面主助手（DesktopOwnerID）用基座文件 —— 老用户的画像不丢；
// 其余助手身份各自一份存储文件，A 的证据不会进 B 的档案（§12.1）。
func NewModelForOwner(filePath string, ownerID string) (*Model, error) {
	ownerID = NormalizeOwnerID(ownerID)
	storePath := localStorePath(filePath, ownerID)
	allowLegacyImport := true
	if ownerID != DesktopOwnerID {
		allowLegacyImport = false
	}
	store, err := openUserModelStore(storePath, allowLegacyImport)
	if err != nil {
		return nil, err
	}
	profile, err := loadUserProfile(store.db)
	if err != nil {
		_ = store.db.Close()
		return nil, err
	}
	model := &Model{profile: profile, filePath: storePath, ownerID: ownerID, store: store}
	// 登记主人（§19.120）：任务级画像退休时要认出这份存储属于谁。
	//
	// **失败不拦启动**：登记只是「退休时认得出主人」用的索引，缺了它
	// 这份画像照样能用（只是认不出来，不会被回收）。这个包整包不记日志，
	// 登记写不进去会体现在随后的读写上。
	_ = ensureOwnerMeta(model.store.db, ownerID)
	// 载入即结算过期：过期维度置信度归零、值保留但不再进提示词。
	model.ExpireStale(time.Now())
	// 迁移（§19.75）：存量画像里多值维度存着的整串取值，按新写入那把尺子
	// 拆开 —— 存量与新写入必须落成同一份画像。
	//
	// **在写那条路上**：只读诊断那条路（openUserModelStoreReadOnly）不迁移
	// —— 诊断是读，不是写（§19.61）。
	//
	// **尊重总开关**：off 模式下画像一个字都不写（§18.1），迁移也不做。
	//
	// 放在过期结算**之后**：落盘那份要连结算一起落（§19.73）—— 落一份
	// 没结算过的东西，等于把过期又写回磁盘。
	if ProfileModeCollects() {
		// **拆在前、归一在中、补在后**：拆分出来的新取值也要有时刻（§19.76）。
		split := migrateLegacySplitValues(&model.profile)
		// 存量归一（§19.77）：同一把尺子（§19.44 的 normalizeProfileValue），
		// 存量与新写入必须落成同一份画像。
		normalized := migrateLegacyNormalization(&model.profile)
		stamped := stampLegacyValueTimes(&model.profile, time.Now())
		if split || normalized || stamped {
			_ = model.Save()
		}
	}
	return model, nil
}

// ownerModelPathForOwner derives the per-owner store path from the base path.
// The owner id is hashed so a path-like owner id cannot escape the data dir.
func ownerModelPathForOwner(filePath string, ownerID string) string {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return filePath
	}
	ext := filepath.Ext(filePath)
	base := strings.TrimSuffix(filePath, ext)
	sum := sha256.Sum256([]byte(ownerID))
	return base + ".owner-" + hex.EncodeToString(sum[:8]) + ext
}

// OwnerID returns the owner this model belongs to.
func (m *Model) OwnerID() string {
	if m == nil {
		return ""
	}
	return m.ownerID
}

// FilePath returns the store path this model is backed by.
func (m *Model) FilePath() string {
	if m == nil {
		return ""
	}
	return m.filePath
}

// GetProfile returns a snapshot of the current profile.
func (m *Model) GetProfile() Profile {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p := m.profile
	for _, dim := range p.dimensions() {
		dim.Evidence = copyEvidence(dim.Evidence)
		dim.Values = copyStrings(dim.Values)
		dim.ValueUpdatedAt = copyValueUpdatedAt(dim.ValueUpdatedAt)
		dim.ExpiredAt = copyTimePointer(dim.ExpiredAt)
		dim.ClearedAt = copyTimePointer(dim.ClearedAt)
		dim.ValueClearedAt = copyValueUpdatedAt(dim.ValueClearedAt)
	}
	return p
}

// dimensions returns pointers to every dimension field, for bulk operations.
func (p *Profile) dimensions() []*Dimension {
	return []*Dimension{
		&p.CommunicationStyle,
		&p.WorkPatterns,
		&p.DeliveryPreferences,
		&p.DomainExpertise,
		&p.TechnicalLevel,
		&p.PreferredLanguages,
		&p.ToolPreferences,
		&p.CurrentGoals,
		&p.Taboos,
		&p.CollaborationRhythm,
	}
}

// maxEvidencePerDimension is the maximum number of evidence entries retained
// per dimension. Older entries are dropped to prevent unbounded memory growth.
const maxEvidencePerDimension = 50

// trimEvidence caps the evidence slice to the most recent maxEvidencePerDimension entries.
func trimEvidence(ev []Evidence) []Evidence {
	if len(ev) <= maxEvidencePerDimension {
		return ev
	}
	return ev[len(ev)-maxEvidencePerDimension:]
}

// copyStrings returns a copy of the slice.
func copyStrings(src []string) []string {
	if src == nil {
		return nil
	}
	dst := make([]string, len(src))
	copy(dst, src)
	return dst
}

// copyTimePointer returns a copy of the pointed-to time.
func copyTimePointer(src *time.Time) *time.Time {
	if src == nil {
		return nil
	}
	value := *src
	return &value
}

// copyEvidence returns a copy of the evidence slice.
func copyEvidence(src []Evidence) []Evidence {
	if src == nil {
		return nil
	}
	dst := make([]Evidence, len(src))
	copy(dst, src)
	return dst
}

// UpdateDimension applies dialectic reconciliation when new evidence arrives.
//
// 互斥的取值冲突 → 降置信度并取新值；非互斥的补充 → 并入 Values 并升置信度。
// 「先说 Go 后说 Python」是补充不是矛盾，画像不该反复横跳（§12.2）。
//
// 用户亲口确认过的维度（UserConfirmed）永不被自动推断覆盖 ——
// 自动推断只补一条证据，不动结论（§2.4 第 2 条）。
func (m *Model) UpdateDimension(dimension string, newValue string, evidence Evidence) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	name := CanonicalDimensionName(dimension)
	dim := m.getDimension(name)
	if dim == nil {
		return fmt.Errorf("unknown dimension: %s", dimension)
	}
	newValue = strings.TrimSpace(newValue)
	if newValue == "" {
		return fmt.Errorf("dimension %s: empty value", dimension)
	}
	// 归一（§19.44）：这一维的取值按维度种类归一后再进来 —— LLM 批量路回
	// 「golang」与关键词路的「Go」是同一个东西，不归一画像里就有两条。
	newValue = normalizeProfileValue(name, newValue)
	meta, _ := DimensionMeta(name)

	if dim.UserConfirmed {
		// 用户说过的话压过模型推断：只补证据，不动结论。
		dim.Evidence = trimEvidence(append(dim.Evidence, evidence))
		return nil
	}

	if meta.Multi {
		// 取值集合按「有效取值」算：老画像（从旧 JSON 导入的）多值维度只有
		// Value、Values 是空的 —— 按 Values 走会把那份 Value 直接丢掉，
		// 用户的「偏好 Go」当场消失（§12.2：多值维度取并集）。
		existing := dimensionValueSet(*dim)
		hadValues := len(existing) > 0
		// 一条取值就是一条（§19.72）：模型一句「偏好语言: Go, Python」是
		// **两条**取值。整串塞进去的话，画像里会有一条叫「Go, Python」的
		// 取值 —— 之后再写「Python」就成两条（同一件事记了两遍），互斥档位
		// 也会被整串当成一档（§19.64）。
		// 取值级时刻（§19.76）：每一条并进来的取值都算「刚刚被提到」。
		// 维度级时间戳被**任何**一次写入刷新，于是老取值跟着保鲜 ——
		// 取值级时刻治的就是那个。
		now := time.Now()
		for _, part := range splitProfileValue(name, newValue) {
			if index, conflict := exclusiveConflict(existing, part, meta.ExclusiveGroups); conflict {
				// 互斥取值：换掉那一档，置信度下降。
				//
				// **整档一起换**（§19.64）：同一档可能不止一个取值（「上午」与
				// 「早上」是同一档，两个都在）。只换掉一个的话，剩下的那个与新值
				// 仍然打架 —— 画像里就还是有两档作息。
				tier := exclusiveGroupIndex(existing[index], meta.ExclusiveGroups)
				existing = sortValues(append(dropExclusiveTier(existing, tier, meta.ExclusiveGroups), part))
				dim.noteValueUpdated(part, now)
				dim.Confidence = dim.Confidence * 0.5
			} else {
				// 补充：并入取值集合，证据变多，置信度往上走一点。
				existing = sortValues(mergeValues(existing, part))
				dim.noteValueUpdated(matchingStoredValue(existing, part), now)
				if !hadValues {
					// 第一条取值：与单值维度同口径，从 0.5 起步。
					dim.Confidence = 0.5
				} else {
					dim.Confidence = dim.Confidence + (1.0-dim.Confidence)*0.1
					if dim.Confidence > 1.0 {
						dim.Confidence = 1.0
					}
				}
			}
			hadValues = true
		}
		dim.Values = existing
		// 取值回来了 → 那些取值的墓碑撤掉（§19.109）：「它被撤掉了」这件
		// 事不再成立，否则这一条会被自己的墓碑挡住。
		clearValueTombstones(name, dim, dim.Values)
		dim.Value = primaryValue(dim.Values)
		// 换档被摘掉的那几条（互斥）：它们的时刻条目一并摘掉 ——
		// 这张表只增不减的话，它比画像本身还长。
		dim.pruneValueUpdatedAt(dim.Values)
		dim.UpdatedAt = now
		dim.ExpiredAt = nil
		// 这一维又有取值了 → 之前那次删除不再成立（ClearedAt 撤掉）。
		dim.ClearedAt = nil
		dim.Evidence = trimEvidence(append(dim.Evidence, evidence))
		return nil
	}

	if dim.Value == "" {
		// No existing value — set directly
		dim.Value = newValue
		dim.Confidence = 0.5
		dim.UpdatedAt = time.Now()
		dim.ExpiredAt = nil
		dim.ClearedAt = nil
		dim.Evidence = trimEvidence(append(dim.Evidence, evidence))
		return nil
	}

	if dim.Value == newValue || sameExclusiveGroup(dim.Value, newValue, meta.ExclusiveGroups) {
		// Reinforcement — same value or same tier ("senior" vs "expert")
		dim.Value = newValue
		dim.Confidence = dim.Confidence + (1.0-dim.Confidence)*0.1
		if dim.Confidence > 1.0 {
			dim.Confidence = 1.0
		}
		dim.UpdatedAt = time.Now()
		dim.ExpiredAt = nil
		dim.ClearedAt = nil
		dim.Evidence = trimEvidence(append(dim.Evidence, evidence))
		return nil
	}

	// Contradiction — dialectic reconciliation
	// Thesis (existing) + Antithesis (new) → Synthesis (updated with lower confidence)
	dim.Value = newValue
	dim.Confidence = dim.Confidence * 0.5
	dim.UpdatedAt = time.Now()
	dim.ExpiredAt = nil
	dim.ClearedAt = nil
	dim.Evidence = trimEvidence(append(dim.Evidence, evidence))
	return nil
}

// CorrectDimension sets a dimension to a user-confirmed value (confidence=1.0).
//
// 用户亲口说的：永不被自动推断覆盖，也不会过期。
// 多值维度按用户给的这一条为结论（不再与旧值并集）—— 用户说「以后用 Python」
// 就是「以后用 Python」，不是「Python 加上原来那些」。
func (m *Model) CorrectDimension(dimension string, value string) error {
	return m.CorrectDimensionWithEvidence(dimension, value, Evidence{})
}

// CorrectDimensionWithEvidence 是 CorrectDimension 的带证据版本。
//
// 证据是**调用方给的**（用户原话 + 信号来源）：纠正这条路（采集端的纠正、
// 回流里的直接纠正、工具纠正）留下的应该是「用户明确纠正: 把登录做完」这样
// 的原话，而不是变更层自己合成的 "User explicitly set to: X" —— 后者把用户
// 原话与信号来源（correction / feedback / user）全顶掉了，画像里就看不出这条
// 结论是从哪来的（§19.71）。
//
// 没给证据时（老调用方）仍然记合成的那句：一条没有出处的结论比一条出处不对
// 的结论更难查。
func (m *Model) CorrectDimensionWithEvidence(dimension string, value string, evidence Evidence) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	name := CanonicalDimensionName(dimension)
	dim := m.getDimension(name)
	if dim == nil {
		return fmt.Errorf("unknown dimension: %s", dimension)
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return fmt.Errorf("dimension %s: empty value", dimension)
	}
	// 归一（§19.44）：用户明说「以后用 python」与画像里存着的「Python」是
	// 同一个值 —— 用户亲口说的那句话也要走同一把尺子。
	value = normalizeProfileValue(name, value)
	meta, _ := DimensionMeta(name)

	if meta.Multi {
		dim.Values = splitUserValues(name, value)
		dim.Value = primaryValue(dim.Values)
	} else {
		dim.Value = value
		dim.Values = nil
	}
	// 取值换成了新的 → 它们的墓碑撤掉（§19.109）。
	clearValueTombstones(name, dim, dim.Values)
	clearValueTombstones(name, dim, []string{dim.Value})

	// 取值级时刻（§19.76）：这一维的取值整体换成了新的，每一条都算
	// 「刚刚被提到」。
	now := time.Now()
	for _, part := range dim.Values {
		dim.noteValueUpdated(part, now)
	}
	dim.pruneValueUpdatedAt(dim.Values)
	dim.Confidence = 1.0
	dim.UserConfirmed = true
	dim.UpdatedAt = now
	dim.ExpiredAt = nil
	// 用户又给了这一维的值 → 删除标记撤掉（这一维现在有东西了）。
	dim.ClearedAt = nil
	if strings.TrimSpace(evidence.Observation) == "" {
		evidence = Evidence{
			Observation: fmt.Sprintf("User explicitly set to: %s", value),
			Timestamp:   time.Now(),
			Source:      "user",
		}
	}
	if evidence.Timestamp.IsZero() {
		evidence.Timestamp = time.Now()
	}
	dim.Evidence = trimEvidence(append(dim.Evidence, evidence))
	return nil
}

// ResetDimension clears a dimension back to empty state.
//
// 删除要**留痕**（§4.5）：清空值与证据，但记下删除时刻（ClearedAt）。
// 没有这个标记的话，「用户删了」与「这台机器从来没有过这一维」在云端
// 文档里分不开 —— 另一台机器拉回来时只处理文档里有的维度，用户在 A 上
// 删掉的偏好在 B 上会原封不动。
func (m *Model) ResetDimension(dimension string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	name := CanonicalDimensionName(dimension)
	if m.getDimension(name) == nil {
		return fmt.Errorf("unknown dimension: %s", dimension)
	}
	m.resetDimensionLocked(name)
	return nil
}

// resetDimensionLocked 是 ResetDimension 的锁内版本。
//
// 锁不可重入（RWMutex）：已经拿着写锁的时候不能再调 ResetDimension ——
// 那是自己等自己。
func (m *Model) resetDimensionLocked(name string) {
	dim := m.getDimension(name)
	if dim == nil {
		return
	}

	dim.Value = ""
	dim.Values = nil
	dim.Confidence = 0
	dim.Evidence = nil
	dim.UserConfirmed = false
	dim.UpdatedAt = time.Time{}
	// 整条维度删了 → 取值级时刻表与逐值墓碑一并清掉，免得旧取值残留或上云。
	dim.ValueUpdatedAt = nil
	dim.ValueClearedAt = nil
	dim.ExpiredAt = nil
	clearedAt := time.Now()
	dim.ClearedAt = &clearedAt
}

// valueMatchKey 说一条取值在「同一件事」的判据下是哪个键。
//
// 雷区按**折词后的关键词**算：消费端（guiapp/bubao_profile_recall.go）就是拿
// 那个关键词去卡候选文案的 —— 墓碑必须按同一把尺子算，撤掉了却还照样被挡，
// 用户等于没撤（§19.109）。
//
// 其余维度按取值本身算（自由文本，没有别名表）。
func valueMatchKey(dimension string, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if dimension == DimensionTaboos {
		return TabooObjectKeyword(value)
	}
	return value
}

// clearValueTombstones 撤掉这些取值的墓碑。
//
// 取值回来了，「它被撤掉了」这件事就不再成立 —— 墓碑留着的话，这一条会被
// 自己的墓碑挡住（合并时按墓碑对账，§19.109）。
func clearValueTombstones(dimension string, dim *Dimension, values []string) {
	if dim == nil || len(dim.ValueClearedAt) == 0 {
		return
	}
	for _, value := range values {
		key := valueMatchKey(dimension, value)
		if key == "" {
			continue
		}
		delete(dim.ValueClearedAt, key)
	}
	if len(dim.ValueClearedAt) == 0 {
		dim.ValueClearedAt = nil
	}
}

// ApplyTabooLift 撤掉一条雷区（用户明说「那条不算数了」）。
//
// 返回值：撤掉了没有 —— 画像里本来就没有那一条时是 false。
//
// 判据（§19.109）：只认**用户明说**的解除，而且只撤**同一个取值**
// （按匹配键算）：「以后可以用 Python 了」撤掉的是「Python」那条，
// 「Python 写测试」那条不动 —— 撤错一条用户明说的禁令，代价太大。
func (m *Model) ApplyTabooLift(value string, evidence Evidence) bool {
	key := valueMatchKey(DimensionTaboos, value)
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.removeValuesLocked(DimensionTaboos, func(_ string, itemKey string) bool {
		return itemKey == key
	}, evidence)) > 0
}

// removeValuesLocked 撤掉匹配的那些取值，并给撤掉的那些留墓碑。
//
// **通用的一把尺子**：解除（§19.109）与逐值删除（§19.111）是同一件事 ——
// 「这一条不要了」，只是触发它的说法不同（用户改口 vs 用户用工具点名删）。
//
// 墓碑按**匹配键**记（§19.109）：一条键可能对应好几条取值（画像里既有
// 「PDF」又有「生成 PDF」），它们折出来是同一个词，消费端卡的是同一个词 ——
// 撤掉了还照样被挡等于没撤。
//
// 返回被撤掉的那些取值；一条都没撤到时返回 nil（**不留证据**：没这一条就
// 什么都不做，不凭空造一条，也不留下对不上的证据）。
func (m *Model) removeValuesLocked(dimension string, matches func(value string, key string) bool, evidence Evidence) []string {
	dim := m.getDimension(dimension)
	if dim == nil {
		return nil
	}
	values := dimensionValueSet(*dim)
	kept := make([]string, 0, len(values))
	removed := make([]string, 0, len(values))
	clearedKeys := map[string]bool{}
	for _, item := range values {
		key := valueMatchKey(dimension, item)
		if !matches(item, key) {
			kept = append(kept, item)
			continue
		}
		removed = append(removed, item)
		clearedKeys[key] = true
	}
	if len(removed) == 0 {
		return nil
	}
	now := time.Now()
	dim.Values = sortValues(kept)
	dim.Value = primaryValue(dim.Values)
	dim.pruneValueUpdatedAt(dim.Values)
	if len(dim.Values) == 0 {
		// 删光最后一条取值时解除确认锁与残留置信度，避免空维度永久挡住后续学习。
		dim.UserConfirmed = false
		dim.Confidence = 0
	}
	if dim.ValueClearedAt == nil {
		dim.ValueClearedAt = make(map[string]time.Time)
	}
	for key := range clearedKeys {
		dim.ValueClearedAt[key] = now
	}
	dim.UpdatedAt = now
	dim.Evidence = trimEvidence(append(dim.Evidence, evidence))
	return removed
}

// liftableByCorrectionDimensions 是「正向纠正能撤掉雷区」的维度白名单。
//
// 只收**东西类**的维度（语言、工具、交付形态）：用户点名一个东西说「以后
// 用它」，说的是「这个东西我不禁了」。沟通方式与办事偏好说的是**怎么干**
// （「先跑通」「别啰嗦」），那些短语撞上一条雷区多半是巧合 —— 撤错一条用户
// 明说的禁令，代价太大（§19.109）。
var liftableByCorrectionDimensions = map[string]bool{
	DimensionPreferredLanguages:  true,
	DimensionToolPreferences:     true,
	DimensionDeliveryPreferences: true,
}

// liftTabooForCorrection 撤掉与这条纠正**同一个取值**的那条雷区。
//
// 画像同时说「禁用 Python」与「偏好 Python」是自相矛盾（§17.1 的第三类
// 离谱项），而雷区是永不过期的硬过滤 —— 那条禁令挂着，用户等于没法用那个
// 语言（§19.109）。
//
// 只认**同一个取值**：「以后都用 Go 了」不解除 Python 的禁令 —— 那是另一
// 件事，不是改口。
func (m *Model) liftTabooForCorrection(dimension string, value string, evidence Evidence) bool {
	if !liftableByCorrectionDimensions[dimension] {
		return false
	}
	value = normalizeProfileValue(dimension, value)
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.removeValuesLocked(DimensionTaboos, func(_ string, key string) bool {
		if key == value {
			return true
		}
		// 别名也算同一个东西：「golang」与「Go」是同一条（§19.44 的归一
		// 尺子）—— 雷区那边存的是用户原话，这边认的是归一后的名字。
		return normalizeProfileValue(dimension, key) == value
	}, evidence)) > 0
}

// RemoveValueResult 说一次逐值删除的结果。
type RemoveValueResult struct {
	// Dimension 是规范维度名。
	Dimension string
	// Removed 是被删掉的取值。一个匹配键可能对应好几条取值（画像里既有
	// 「PDF」又有「生成 PDF」）—— 删的是**那一个键**下的全部。
	Removed []string
	// Remaining 是这一维剩下的取值（单值维度被清空后是空的）。
	Remaining []string
	// Cleared 说这一维被**整条**清空了 —— 单值维度只有一条取值，删掉它
	// 就是清掉整条（与 reset 同一件事，维度级删除标记记着）。
	Cleared bool
}

// removeValueMatcher 说被要求删掉的那一条与画像里某条取值是不是同一个。
//
// **两把尺子叠着用**（§19.65 的同一件事）：
//
//   - **匹配键**（valueMatchKey）：雷区按折词后的关键词算 —— 消费端
//     （guiapp/bubao_profile_recall.go）拿那个词卡候选文案，删掉了却还照样
//     被挡等于没删。
//   - **归一**（normalizeProfileValue）：画像里存着「Go」，用户说的可能是
//     「golang」—— 那是同一条。
func removeValueMatcher(dimension string, value string) func(stored string, key string) bool {
	requestKey := valueMatchKey(dimension, value)
	requestNorm := normalizeProfileValue(dimension, requestKey)
	return func(_ string, key string) bool {
		if key == requestKey {
			return true
		}
		return normalizeProfileValue(dimension, key) == requestNorm
	}
}

// RemoveDimensionValue 删掉一个维度里的**某一条**取值（§19.111）。
//
// 这是「直接删掉」那条通路：用户明说「把雷区里 PDF 那条删掉」，模型用工具
// 调它 —— 以前只有 reset（整条维度清空）与「改口解除」（§19.109）。
//
// 三条判据：
//
//   - **只删用户点名的那一条**：匹配键 + 归一（removeValueMatcher）。
//   - **删了要留墓碑**：跨端合并取并集（§12.2），没有墓碑的话，用户在 A 上
//     删掉的那条会被 B 推回来时复活（§19.109 的那把尺子）。
//   - **没这一条就什么都不做**：不删别的、不留对不上的证据。
//
// 单值维度只有一条取值：删掉它 = 清掉整条（维度级删除标记 ClearedAt 记着，
// 与 reset 同一件事）。
func (m *Model) RemoveDimensionValue(dimension string, value string, evidence Evidence) (RemoveValueResult, error) {
	name := CanonicalDimensionName(dimension)
	if name == "" {
		return RemoveValueResult{}, fmt.Errorf("unknown dimension: %s", dimension)
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return RemoveValueResult{}, fmt.Errorf("dimension %s: empty value", dimension)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	dim := m.getDimension(name)
	if dim == nil {
		return RemoveValueResult{}, fmt.Errorf("unknown dimension: %s", dimension)
	}
	if evidence.Timestamp.IsZero() {
		evidence.Timestamp = time.Now()
	}
	meta, _ := DimensionMeta(name)
	matcher := removeValueMatcher(name, value)

	if !meta.Multi {
		// 单值维度只有一条取值：删掉它就是清掉整条（与 reset 同一件事）。
		values := dimensionValueSet(*dim)
		matched := false
		for _, item := range values {
			if matcher(item, valueMatchKey(name, item)) {
				matched = true
				break
			}
		}
		if !matched {
			return RemoveValueResult{Dimension: name, Remaining: values}, nil
		}
		m.resetDimensionLocked(name)
		return RemoveValueResult{Dimension: name, Removed: values, Cleared: true}, nil
	}

	removed := m.removeValuesLocked(name, matcher, evidence)
	remaining := dimensionValueSet(*m.getDimension(name))
	return RemoveValueResult{Dimension: name, Removed: removed, Remaining: remaining}, nil
}

// reconcileValueTombstones 把两边的逐值墓碑对账一遍（§19.109）。
//
// 逐值删除要跟着画像走 —— 少了这一步，用户在 A 上撤掉的雷区会被 B 推回来
// 时复活（多值维度合并取并集，§12.2）：
//
//   - 本机墓碑拦下对方推来的同一条取值 —— 除非对方那条**更晚**（那说明
//     用户在那边又提起了它，那条该回来）；
//   - 对方墓碑撤掉本机还留着的那条 —— 用户在别处撤了，这台机器也得跟着撤。
//
// 返回：本机留下的取值、对方留下的取值、合成后的墓碑表。
func reconcileValueTombstones(dimension string, local Dimension, incoming Dimension) ([]string, []string, map[string]time.Time) {
	var tombstones map[string]time.Time
	mergeTombstone := func(raw string, at time.Time) {
		key := valueMatchKey(dimension, raw)
		if key == "" {
			return
		}
		if tombstones == nil {
			tombstones = make(map[string]time.Time)
		}
		if current, ok := tombstones[key]; !ok || at.After(current) {
			tombstones[key] = at
		}
	}
	for key, at := range local.ValueClearedAt {
		mergeTombstone(key, at)
	}
	for key, at := range incoming.ValueClearedAt {
		mergeTombstone(key, at)
	}
	localValues := dimensionValueSet(local)
	incomingValues := dimensionValueSet(incoming)
	//
	keptIncoming := make([]string, 0, len(incomingValues))
	for _, value := range incomingValues {
		key := valueMatchKey(dimension, value)
		at, blocked := tombstones[key]
		if !blocked {
			keptIncoming = append(keptIncoming, value)
			continue
		}
		if valueMentionTime(incoming, value).After(at) {
			// 对方那条**更晚**：用户在那边又提起了它 —— 那条回来，墓碑撤掉。
			delete(tombstones, key)
			keptIncoming = append(keptIncoming, value)
		}
	}
	//
	keptLocal := make([]string, 0, len(localValues))
	for _, value := range localValues {
		key := valueMatchKey(dimension, value)
		at, cleared := tombstones[key]
		if !cleared {
			keptLocal = append(keptLocal, value)
			continue
		}
		if valueMentionTime(local, value).After(at) {
			// 本机这条更晚：用户在这边又提起了它 —— 本机留着，墓碑撤掉。
			delete(tombstones, key)
			keptLocal = append(keptLocal, value)
			continue
		}
		// 墓碑更晚（或这条没有取值级时刻）→ 本机这条跟着撤。
	}
	return keptLocal, keptIncoming, tombstones
}

// valueMentionTime 说这一条取值最后一次被提到的时刻。
//
// **只看取值级时刻表**，不用维度级时间戳兜底：维度级时间戳被**任何**一次
// 写入刷新，对方推来一份刚改过的画像，那条取值看起来就像「刚刚才被提到」
// —— 墓碑拦不住它，用户撤掉的雷区当场复活（§19.109）。
//
// 没有取值级时刻 → 零值（当作很久以前）：那时墓碑说了算 —— 宁可漏掉一次
// 复活，也不把用户明说撤掉的禁令又挂回去。
func valueMentionTime(dim Dimension, value string) time.Time {
	return dim.ValueUpdatedAt[value]
}

// Save persists dimensions and evidence rows in one transaction.
//
// 落盘前先结算一次过期（§19.73）：过期是**运行期**的事实 —— 一条维度过了
// TTL 就要当场归零置信度、写上过期标记，不用等下次重启。以前只在载入时
// 结算（`NewModelForOwner`），于是开着机器跑上几个月，画像里那条早就过了
// TTL 的结论还带着原来的置信度，上云那份文档也把它当成一条新鲜的结论。
//
// 结算放在**写**这条路上，不放在读的路上：诊断、预览、导出必须用只读那把
// 尺子（§19.61）—— 读的时候改状态等于「读的时候写」。
func (m *Model) Save() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.store == nil || m.store.db == nil {
		return fmt.Errorf("user model store is closed")
	}
	m.expireStaleLocked(time.Now())
	return saveUserProfile(m.store.db, m.profile)
}

// Close releases the SQLite connection without changing the profile.
func (m *Model) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.store == nil || m.store.db == nil {
		return nil
	}
	err := m.store.db.Close()
	m.store.db = nil
	return err
}

// FormatForPrompt returns the profile formatted for system prompt injection.
// Only non-empty, non-expired dimensions are included.
func (m *Model) FormatForPrompt() string {
	m.mu.RLock()
	profile := m.profile
	m.mu.RUnlock()
	return FormatProfileForPrompt(profile)
}

// FormatProfileForPrompt formats a Profile snapshot for system prompt
// injection. Only non-empty, non-expired dimensions (and fresh values within
// per-dimension caps) are included.
func FormatProfileForPrompt(profile Profile) string {
	var sb strings.Builder
	sb.WriteString("## User Profile\n\n")

	hasContent := false
	now := time.Now()
	for _, name := range DimensionNames {
		dim, ok := ProfileDimension(profile, name)
		if !ok {
			continue
		}
		if dim.IsExpired(now, DimensionTTL(name)) {
			// 过期：置信度归零、值保留，但不再进提示词。
			continue
		}
		// 取值级时效与条数上限（§19.76、§19.77）：过期的取值不再进提示词，
		// 超量的只留最近提到的那些 —— 值保留、仍可查（§15.3 的「过期不等于
		// 删除」）。两件事同一把尺子（§19.65）。
		fresh := dim.PromptValues(now, DimensionTTL(name))
		if len(fresh) == 0 {
			continue
		}
		text := strings.Join(fresh, "、")
		hasContent = true
		confirmed := ""
		if dim.UserConfirmed {
			confirmed = " [confirmed]"
		}
		label := dimensionMetas[name].Label
		sb.WriteString(fmt.Sprintf("- **%s**: %s (confidence: %.2f)%s\n", label, text, dim.Confidence, confirmed))
	}

	if !hasContent {
		return ""
	}

	return sb.String()
}

// ParseProfileSyncDocument decodes a Hub cloud profile document JSON
// (`{"dimensions": {...}}`) into a Profile struct for read-only consumers such
// as MaClawSrv cloud agents. Legacy aliases are normalized and cleared
// dimensions / per-value tombstones are honored before returning.
func ParseProfileSyncDocument(raw []byte) (Profile, error) {
	var doc struct {
		Dimensions map[string]Dimension `json:"dimensions"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return Profile{}, err
	}
	var p Profile
	for name, dim := range doc.Dimensions {
		canonical := CanonicalDimensionName(name)
		if canonical == "" {
			continue
		}
		dim = normalizeDimensionValues(canonical, dim)
		if dim.ClearedAt != nil && (dim.UpdatedAt.IsZero() || !dim.UpdatedAt.After(*dim.ClearedAt)) {
			continue
		}
		if len(dim.ValueClearedAt) > 0 {
			kept, _, _ := reconcileValueTombstones(canonical, dim, Dimension{ValueClearedAt: dim.ValueClearedAt})
			dim.Values = kept
			if len(kept) == 0 {
				dim.Value = ""
			} else if !IsMultiDimension(canonical) {
				dim.Value = kept[0]
			} else {
				dim.Value = strings.Join(kept, "、")
			}
		}
		if strings.TrimSpace(dim.DisplayValue()) == "" {
			continue
		}
		switch canonical {
		case DimensionCommunicationStyle:
			p.CommunicationStyle = dim
		case DimensionWorkPatterns:
			p.WorkPatterns = dim
		case DimensionDeliveryPreferences:
			p.DeliveryPreferences = dim
		case DimensionDomainExpertise:
			p.DomainExpertise = dim
		case DimensionTechnicalLevel:
			p.TechnicalLevel = dim
		case DimensionPreferredLanguages:
			p.PreferredLanguages = dim
		case DimensionToolPreferences:
			p.ToolPreferences = dim
		case DimensionCurrentGoals:
			p.CurrentGoals = dim
		case DimensionTaboos:
			p.Taboos = dim
		case DimensionCollaborationRhythm:
			p.CollaborationRhythm = dim
		}
	}
	return p, nil
}

// FormatHumanLayer renders the 8 human-layer dimensions as short Chinese clauses.
//
// 人层是「这个人怎么干活」，渲染成一句句人话（§10.2）：
// 「沟通方式：说话简短，先给结论」。过期维度不进这一段。
func (m *Model) FormatHumanLayer() string {
	m.mu.RLock()
	profile := m.profile
	m.mu.RUnlock()
	return FormatHumanLayerFromProfile(profile)
}

// FormatHumanLayerFromProfile renders a Profile snapshot as short Chinese
// human-layer clauses (same shape as Model.FormatHumanLayer). Used by Hub
// mobile/web injection where only the synced document is available.
func FormatHumanLayerFromProfile(profile Profile) string {
	now := time.Now()
	parts := make([]string, 0, len(LayerDimensions))
	for _, layer := range LayerDimensions {
		values := make([]string, 0, len(layer.Members))
		for _, member := range layer.Members {
			dim, ok := ProfileDimension(profile, member)
			if !ok || dim.IsExpired(now, DimensionTTL(member)) {
				continue
			}
			fresh := dim.PromptValues(now, DimensionTTL(member))
			if len(fresh) == 0 {
				continue
			}
			values = append(values, strings.Join(fresh, "、"))
		}
		if len(values) == 0 {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s：%s", layer.Label, strings.Join(values, "、")))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " | ")
}

// dimensionValueSet 取一个维度的有效取值集合。
//
// 多值维度正常有 Values；但老画像（从旧 JSON 导入的）只有 Value，Values
// 是空的。合并与更新都按 Values 走的话，那份 Value 就被丢掉了 —— 两个
// 都是老画像的机器一合并，那条维度直接变成空的：用户的偏好当场消失，
// 还没有任何人说过话。
func dimensionValueSet(dim Dimension) []string {
	if len(dim.Values) > 0 {
		return copyStrings(dim.Values)
	}
	value := strings.TrimSpace(dim.Value)
	if value == "" {
		return nil
	}
	return []string{value}
}

// DisplayValue is what a dimension reads as: the multi-value set when it has
// one, otherwise the single value.
func (d *Dimension) DisplayValue() string {
	if d == nil {
		return ""
	}
	if len(d.Values) > 0 {
		return strings.Join(d.Values, "、")
	}
	return strings.TrimSpace(d.Value)
}

// SupersededByClear reports whether a candidate observation recorded at
// observedAt is superseded by a user-initiated dimension clear (ClearedAt) or
// value removal tombstone (ValueClearedAt). A zero observedAt is treated as
// not newer than any recorded clear.
func (d Dimension) SupersededByClear(dimension, value string, observedAt time.Time) bool {
	canonical := CanonicalDimensionName(dimension)
	if canonical == "" {
		return false
	}
	if d.ClearedAt != nil && (observedAt.IsZero() || !observedAt.After(*d.ClearedAt)) {
		return true
	}
	if len(d.ValueClearedAt) > 0 {
		normVal := normalizeProfileValue(canonical, value)
		key := valueMatchKey(canonical, normVal)
		for tombKey, tombAt := range d.ValueClearedAt {
			if strings.EqualFold(tombKey, key) || strings.EqualFold(tombKey, normVal) || valueMatchKey(canonical, tombKey) == key {
				if observedAt.IsZero() || !observedAt.After(tombAt) {
					return true
				}
			}
		}
	}
	return false
}

// valueTimestamp 说这一条取值最后一次被提到是什么时候。
//
// **老画像没有取值级时刻**：回落到维度级 UpdatedAt —— 与今天的行为一致
// （维度什么时候变的，这条取值就算什么时候的）。
func (d *Dimension) valueTimestamp(value string) time.Time {
	if d == nil {
		return time.Time{}
	}
	if at, ok := d.ValueUpdatedAt[value]; ok && !at.IsZero() {
		return at
	}
	return d.UpdatedAt
}

// matchingStoredValue returns the exact stored spelling in values that matches
// target case-insensitively, so per-value timestamps stay aligned with Values
// after EqualFold deduplication.
func matchingStoredValue(values []string, target string) string {
	for _, item := range values {
		if strings.EqualFold(item, target) {
			return item
		}
	}
	return target
}

// noteValueUpdated 记下这一条取值刚刚被提到。
func (d *Dimension) noteValueUpdated(value string, at time.Time) {
	if d == nil || value == "" || at.IsZero() {
		return
	}
	if d.ValueUpdatedAt == nil {
		d.ValueUpdatedAt = make(map[string]time.Time)
	}
	d.ValueUpdatedAt[value] = at
}

// pruneValueUpdatedAt 把不在取值集合里的那些时刻条目摘掉。
//
// 换档（互斥）会把一档的取值整个摘掉 —— 它们的时刻条目留着，这张表就只增不减。
func (d *Dimension) pruneValueUpdatedAt(values []string) {
	if d == nil || len(d.ValueUpdatedAt) == 0 {
		return
	}
	keep := make(map[string]bool, len(values))
	for _, value := range values {
		keep[value] = true
	}
	for value := range d.ValueUpdatedAt {
		if !keep[value] {
			delete(d.ValueUpdatedAt, value)
		}
	}
}

// FreshValues 返回这一维现在还成立的取值（过期的那些不算）。
//
// **过期不等于删除**（§15.3）：过期的取值留在库里、仍可查，只是不再进提示词
// —— 维度级过期是这么做的，取值级也一样。
//
// 用户确认过的维度永不过期（D18）；TTL=0 的维度（雷区）也一样。
func (d *Dimension) FreshValues(now time.Time, ttl time.Duration) []string {
	if d == nil {
		return nil
	}
	values := dimensionValueSet(*d)
	if len(values) == 0 {
		return nil
	}
	if d.UserConfirmed || ttl <= 0 || len(d.ValueUpdatedAt) == 0 {
		// **没有取值级时刻表 → 这一维按维度级时效走**：单值维度与老画像
		// 都是这一条（单值维度的时效文档里写得很清楚，§15.3）。
		return values
	}
	fresh := make([]string, 0, len(values))
	for _, value := range values {
		at := d.valueTimestamp(value)
		if at.IsZero() || now.Sub(at) <= ttl {
			fresh = append(fresh, value)
		}
	}
	return fresh
}

// maxPromptValues 是一条维度最多进提示词与推荐几条取值（§19.77）。
//
// 会话额度是每维 5 个**单次会话**的取值（§19.3）；跨会话看的是长期 ——
// 10 条装得下一个人真正常用的语言/工具/领域，又不至于把上下文撑爆。
//
// **用户明说的不设上限**：user_confirmed（用户亲口确认过）与雷区（TTL=0，
// 用户亲口说的「别做 X」）少一条都可能出事 —— 助手会开始做被砍掉的那件事。
const maxPromptValues = 10

// PromptValues 返回这一维现在该进提示词与推荐的取值。
//
// **同一把尺子**（§19.65），两件事一起做：
//
//   - 按**取值级**时效滤掉过期的（§19.76）：每条取值按自己的时刻算；
//   - 按条数上限取最近提到的那些（§19.77）。
//
// 限的是**进模型上下文**的条数，库里那些一条都不删（过期不等于删除，
// §15.3）：诊断面与工具查看仍看得到全部，上云那份文档也带全部。
//
// **没有取值级时刻表 → 不截断**：判断不了哪条最近，截断就是瞎砍。
func (d *Dimension) PromptValues(now time.Time, ttl time.Duration) []string {
	if d == nil {
		return nil
	}
	fresh := d.FreshValues(now, ttl)
	if len(fresh) <= maxPromptValues {
		return fresh
	}
	if d.UserConfirmed || ttl <= 0 || len(d.ValueUpdatedAt) == 0 {
		// 用户明说的（确认过的、雷区）一条都不能少；没有取值级时刻表的
		// 判不出哪条最近，砍就是瞎砍。
		return fresh
	}
	// 按取值级时刻倒序：最近提到的排前面。时刻相同按取值名排 —— 要稳定。
	type stampedValue struct {
		value string
		at    time.Time
	}
	entries := make([]stampedValue, 0, len(fresh))
	for _, value := range fresh {
		entries = append(entries, stampedValue{value: value, at: d.valueTimestamp(value)})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if !entries[i].at.Equal(entries[j].at) {
			return entries[i].at.After(entries[j].at)
		}
		return entries[i].value < entries[j].value
	})
	kept := make(map[string]bool, maxPromptValues)
	for i := 0; i < len(entries) && i < maxPromptValues; i++ {
		kept[entries[i].value] = true
	}
	// 输出仍是原来的顺序：上限只管条数，不改呈现。
	out := make([]string, 0, len(kept))
	for _, value := range fresh {
		if kept[value] {
			out = append(out, value)
		}
	}
	return out
}

// copyValueUpdatedAt 复制取值级时刻表（不共享同一张 map）。
func copyValueUpdatedAt(src map[string]time.Time) map[string]time.Time {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]time.Time, len(src))
	for value, at := range src {
		dst[value] = at
	}
	return dst
}

// IsExpired says whether an automatically inferred dimension has gone stale.
//
// 用户确认过的永不过期（D18）。过期不等于删除：置信度归零、值保留（仍可查），
// 只是不再进提示词。
func (d *Dimension) IsExpired(now time.Time, ttl time.Duration) bool {
	if d == nil || d.UserConfirmed {
		return false
	}
	if d.ExpiredAt != nil {
		return now.After(*d.ExpiredAt)
	}
	if ttl > 0 && !d.UpdatedAt.IsZero() {
		return now.After(d.UpdatedAt.Add(ttl))
	}
	return false
}

// ExpireStale marks automatically inferred dimensions past their TTL.
//
// 过期不等于删除：置信度归零、值保留（仍可查），只是不再进提示词。
// 用户确认过的维度不动（§15.3）。
func (m *Model) ExpireStale(now time.Time) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.expireStaleLocked(now)
}

// expireStaleLocked 是 ExpireStale 的锁内版本 —— 落盘那条路上已经拿着写锁，
// 不能再调 ExpireStale（RWMutex 不可重入，调一次就是自己等自己）。
func (m *Model) expireStaleLocked(now time.Time) int {
	expired := 0
	for _, name := range DimensionNames {
		dim := m.getDimension(name)
		if dim == nil || dim.UserConfirmed || dim.ExpiredAt != nil {
			continue
		}
		ttl := DimensionTTL(name)
		if ttl <= 0 || dim.UpdatedAt.IsZero() {
			continue
		}
		if now.Sub(dim.UpdatedAt) > ttl {
			deadline := dim.UpdatedAt.Add(ttl)
			dim.ExpiredAt = &deadline
			dim.Confidence = 0
			expired++
		}
	}
	return expired
}

// getDimension returns a pointer to the named dimension field on the Profile struct.
// Returns nil if the dimension name is not recognized. Old names still work.
func (m *Model) getDimension(name string) *Dimension {
	return profileDimensionByName(&m.profile, name)
}

// ProfileDimension returns one dimension of a profile snapshot by name.
func ProfileDimension(profile Profile, name string) (Dimension, bool) {
	target := profileDimensionByName(&profile, name)
	if target == nil {
		return Dimension{}, false
	}
	out := *target
	out.Evidence = copyEvidence(target.Evidence)
	out.Values = copyStrings(target.Values)
	out.ValueUpdatedAt = copyValueUpdatedAt(target.ValueUpdatedAt)
	out.ValueClearedAt = copyValueUpdatedAt(target.ValueClearedAt)
	out.ExpiredAt = copyTimePointer(target.ExpiredAt)
	out.ClearedAt = copyTimePointer(target.ClearedAt)
	return out, true
}

// profileDimensionByName returns the profile field backing one dimension name.
func profileDimensionByName(profile *Profile, name string) *Dimension {
	canonical := CanonicalDimensionName(name)
	if canonical == "" || profile == nil {
		return nil
	}
	switch canonical {
	case DimensionCommunicationStyle:
		return &profile.CommunicationStyle
	case DimensionWorkPatterns:
		return &profile.WorkPatterns
	case DimensionDeliveryPreferences:
		return &profile.DeliveryPreferences
	case DimensionDomainExpertise:
		return &profile.DomainExpertise
	case DimensionTechnicalLevel:
		return &profile.TechnicalLevel
	case DimensionPreferredLanguages:
		return &profile.PreferredLanguages
	case DimensionToolPreferences:
		return &profile.ToolPreferences
	case DimensionCurrentGoals:
		return &profile.CurrentGoals
	case DimensionTaboos:
		return &profile.Taboos
	case DimensionCollaborationRhythm:
		return &profile.CollaborationRhythm
	default:
		return nil
	}
}

// SetDimension assigns a whole dimension value (used by sync and tests).
func (m *Model) SetDimension(dimension string, dim Dimension) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	name := CanonicalDimensionName(dimension)
	target := m.getDimension(name)
	if target == nil {
		return fmt.Errorf("unknown dimension: %s", dimension)
	}
	*target = dim
	return nil
}

// DimensionSnapshot returns one dimension by name.
func (m *Model) DimensionSnapshot(dimension string) (Dimension, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	name := CanonicalDimensionName(dimension)
	dim := m.getDimension(name)
	if dim == nil {
		return Dimension{}, false
	}
	out := *dim
	out.Evidence = copyEvidence(dim.Evidence)
	out.Values = copyStrings(dim.Values)
	out.ValueUpdatedAt = copyValueUpdatedAt(dim.ValueUpdatedAt)
	out.ExpiredAt = copyTimePointer(dim.ExpiredAt)
	out.ClearedAt = copyTimePointer(dim.ClearedAt)
	out.ValueClearedAt = copyValueUpdatedAt(dim.ValueClearedAt)
	return out, true
}

// MergeDimension merges an incoming dimension into the stored one.
//
// 跨端合并按维度做，不整份覆盖（§4.5）：
//   - user_confirmed 的一方胜出，永不被自动推断覆盖；
//   - 多值维度取并集；
//   - 互斥取值取新的并降置信度。
func (m *Model) MergeDimension(dimension string, incoming Dimension) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	name := CanonicalDimensionName(dimension)
	dim := m.getDimension(name)
	if dim == nil {
		return fmt.Errorf("unknown dimension: %s", dimension)
	}
	meta, _ := DimensionMeta(name)

	// 归一（§19.44）：两边按同一把尺子算 —— 对方推来的「golang」与本机的
	// 「Go」是同一个东西。不归一的话，合并会把它当成一个新取值并进来
	// （画像里于是有两条）；单值维度还会被当成值冲突，置信度直接砍半。
	incoming = normalizeDimensionValues(name, incoming)
	// 对方那份的时刻表**自己一份**：这一轮要往里合，别把调用方的那张表改了。
	incoming.ValueUpdatedAt = copyValueUpdatedAt(incoming.ValueUpdatedAt)
	*dim = normalizeDimensionValues(name, *dim)
	// 拆分（§19.72）：对方推来的可能还是整串 —— 老客户端推的，或云端存着
	// 升级前的那份。合并也是一条写入口，同一把尺子（§19.65）：一条取值就是
	// 一条。这一条以前漏了（§19.72 的表里没有合并那一路，正文却写着
	// 「与采集、纠正、合并同一把尺子」—— 见 §19.75）。
	splitDimensionValues(&incoming, name)
	splitDimensionValues(dim, name)

	// 逐值墓碑先对账（§19.109）：撤掉的那一条要跟着画像走 —— 少了这一步，
	// 用户在 A 上撤掉的雷区会被 B 推回来时复活（多值维度取并集，§12.2）。
	// 注意：此时不提前把 incoming.ValueUpdatedAt 混进 dim，避免提前返回分支
	// 被污染，也保证对账时双方各自按自己的取值时刻比较。
	localValues, incomingValues, tombstones := reconcileValueTombstones(name, *dim, incoming)
	dim.ValueClearedAt = tombstones
	incoming.ValueClearedAt = tombstones
	if meta.Multi {
		dim.Values = sortValues(localValues)
		dim.Value = primaryValue(dim.Values)
		incoming.Values = sortValues(incomingValues)
		incoming.Value = primaryValue(incoming.Values)
	} else {
		// 单值维度：墓碑拦下对方那条 → 对方那条不算数。
		if len(localValues) == 0 {
			dim.Value = ""
		}
		if len(incomingValues) == 0 {
			incoming.Value = ""
		}
	}
	if dim.DisplayValue() == "" {
		dim.UserConfirmed = false
		dim.Confidence = 0
	}
	if incoming.DisplayValue() == "" {
		incoming.UserConfirmed = false
		incoming.Confidence = 0
	}

	// 哪一边赢（§4.5）：置信度高的赢，相同则 UpdatedAt 新的赢。
	//
	// 这一条要在改任何值之前算出来 —— 值冲突时只有赢的那一份留下。以前是
	// 无条件取对方那份：对方先推、本机后改是很常见的顺序，于是本机刚改的
	// 结论被旧的盖掉，连「什么时候改的」都被抹掉。
	localWins := dim.Confidence > incoming.Confidence ||
		(dim.Confidence == incoming.Confidence && dim.UpdatedAt.After(incoming.UpdatedAt))

	// 过期状态也参与合并（§15.3）。
	//
	// 以前合并完全不看过期：本机这条已经过期（标记还在、置信度被归零），
	// 对方推来一条新鲜的，合并后**过期标记还在** —— 而 IsExpired 只看
	// 标记与 TTL，于是对方刚推来的新值在本机永远不进提示词。跨端同步
	// 看起来成功了，画像却一直没生效。
	now := time.Now()
	ttl := DimensionTTL(name)
	localExpired := dim.IsExpired(now, ttl)
	incomingExpired := incoming.IsExpired(now, ttl)

	// **删除也参与合并**（§4.5）：删掉这件事要跟着画像走。
	//
	// 没有这一条，删除永远只停在那台机器上：用户在这台机器上把一条偏好
	// 删了，另一台机器拉回来时本机那条旧值原封不动 —— 用户等于没删。
	//
	// 判据是**谁更晚**：「删过」与「有值」这两件事按时刻决胜负，跟 §4.5
	// 「值冲突取新的」同一把尺子。
	//
	//   - 本机删过、对方还有值：对方那条更晚 → 对方赢（用户在别处又给了
	//     值）；本机删除更晚 → 保持删除，不收对方那条旧的。
	//   - 对方删过、本机还有值：本机那条更晚 → 保留本机；否则跟着删。
	//   - 两边都删过：留更晚的那次删除时刻。
	localCleared := dim.ClearedAt != nil
	incomingCleared := incoming.ClearedAt != nil
	if localCleared || incomingCleared {
		if localCleared && !incomingCleared && incoming.DisplayValue() != "" {
			if incoming.UpdatedAt.After(*dim.ClearedAt) {
				// 对方那条更晚 → 对方赢。
				merged := incoming
				merged.Evidence = trimEvidence(mergeEvidence(dim.Evidence, incoming.Evidence))
				*dim = merged
				return nil
			}
			// 本机删除更晚 → 保持删除，不收对方那条旧的。
			return nil
		}
		if incomingCleared && !localCleared {
			clearedAt := *incoming.ClearedAt
			if dim.UpdatedAt.IsZero() || !dim.UpdatedAt.After(clearedAt) {
				// 本机这条没有更晚的结论 → 跟着删。
				dim.Value = ""
				dim.Values = nil
				dim.Confidence = 0
				dim.Evidence = nil
				dim.UserConfirmed = false
				dim.UpdatedAt = clearedAt
				dim.ValueUpdatedAt = nil
				dim.ValueClearedAt = nil
				dim.ExpiredAt = nil
				dim.ClearedAt = &clearedAt
				return nil
			}
			// 本机这条比删除更晚 → 保留本机结论，不采纳对方的删除。
			return nil
		}
		if localCleared && incomingCleared {
			// 两边都删过：留更晚的那次删除时刻。
			if incoming.ClearedAt.After(*dim.ClearedAt) {
				clearedAt := *incoming.ClearedAt
				dim.ClearedAt = &clearedAt
			}
			return nil
		}
	}

	if incoming.UserConfirmed && !dim.UserConfirmed {
		// 用户亲口说的压过一切。
		merged := incoming
		merged.Evidence = trimEvidence(mergeEvidence(dim.Evidence, incoming.Evidence))
		// 取用户确认的那一份，**不并入本机旧的自动推断取值**：用户说
		// 「以后只用 Python」，本机残留的 Go 不该跟着回来（§4.5：用户
		// 确认过的维度永不被自动推断覆盖）。
		merged.ExpiredAt = nil
		*dim = merged
		return nil
	}
	if dim.UserConfirmed && !incoming.UserConfirmed {
		// 本地是用户确认的，保留，只补证据。
		dim.Evidence = trimEvidence(mergeEvidence(dim.Evidence, incoming.Evidence))
		return nil
	}
	if dim.UserConfirmed && incoming.UserConfirmed {
		// 两边都是用户确认的：值不一样时取更新的一条，证据都留着。
		dim.Evidence = trimEvidence(mergeEvidence(dim.Evidence, incoming.Evidence))
		if incoming.UpdatedAt.After(dim.UpdatedAt) {
			dim.Value = incoming.Value
			dim.Values = copyStrings(incoming.Values)
			dim.UpdatedAt = incoming.UpdatedAt
			dim.ValueUpdatedAt = copyValueUpdatedAt(incoming.ValueUpdatedAt)
			dim.pruneValueUpdatedAt(dim.Values)
		}
		return nil
	}

	// 本机这条根本没有取值、对方有 → 取对方那份（§4.5「一边有、一边无 →
	// 取有的」）。
	//
	// 这一条要在过期判定之前：过期只决定「谁的结论算数」，不是「要不要收下」。
	// 对方那份已经过期的也要收下 —— 过期不等于删除（§15.3：值保留、仍可查）。
	if dim.DisplayValue() == "" && incoming.DisplayValue() != "" {
		merged := incoming
		merged.Evidence = trimEvidence(mergeEvidence(dim.Evidence, incoming.Evidence))
		*dim = merged
		return nil
	}

	// 过期的那一份只补证据，不参与取值与置信度（§15.3）。
	//
	// 两边都活着时走下面的正常合并；只有一边活着时，活着的那份说了算 ——
	// 陈旧的结论不是「矛盾」，不该覆盖本机，也不该把置信度打对折。
	if localExpired != incomingExpired {
		evidence := trimEvidence(mergeEvidence(dim.Evidence, incoming.Evidence))
		if localExpired {
			// 本机这份过期、对方还活着：取对方那份，并**解除本机的过期标记**。
			//
			// 不解除的话，对方刚推来的新值在本机永远不进提示词（§15.3：过期
			// 维度不进提示词）。本机那些过期取值也不跟着复活 —— 复活了就
			// 会跟着进提示词，等于把陈旧结论又用了一遍。
			merged := incoming
			merged.Evidence = evidence
			merged.ExpiredAt = nil
			*dim = merged
			return nil
		}
		// 本机还活着、对方那份过期：保留本机结论，只补证据。
		dim.Evidence = evidence
		dim.ExpiredAt = nil
		return nil
	}

	if meta.Multi {
		// 两边都按「有效取值」算：老画像那条只有 Value，按 Values 走会被抹空。
		localValues := dimensionValueSet(*dim)
		// 合并后 dim.UpdatedAt 可能被对方推进；先给本机尚未单独计时的取值补上
		// 原维度时刻，避免陈旧本机取值跟着对方新时刻一起续命。
		if !dim.UpdatedAt.IsZero() {
			for _, value := range localValues {
				if _, ok := dim.ValueUpdatedAt[value]; !ok {
					dim.noteValueUpdated(value, dim.UpdatedAt)
				}
			}
		}
		values := append([]string(nil), localValues...)
		conflicted := false
		for _, value := range dimensionValueSet(incoming) {
			if index, conflict := exclusiveConflict(values, value, meta.ExclusiveGroups); conflict {
				// 互斥的那一档也按「赢的那一份」来（§4.5）：对方拉回来的那份
				// 不一定更新。
				conflicted = true
				if !localWins {
					// 整档一起换（§19.64）：那一档可能不止一个取值。
					tier := exclusiveGroupIndex(values[index], meta.ExclusiveGroups)
					values = append(dropExclusiveTier(values, tier, meta.ExclusiveGroups), value)
				}
				continue
			}
			values = mergeValues(values, value)
		}
		dim.Values = sortValues(values)
		dim.Value = primaryValue(dim.Values)
		for _, value := range dimensionValueSet(incoming) {
			at := incoming.valueTimestamp(value)
			if at.IsZero() {
				continue
			}
			key := matchingStoredValue(dim.Values, value)
			if current, ok := dim.ValueUpdatedAt[key]; !ok || at.After(current) {
				dim.noteValueUpdated(key, at)
			}
		}
		dim.pruneValueUpdatedAt(dim.Values)
		if incoming.Confidence > dim.Confidence {
			dim.Confidence = incoming.Confidence
		}
		if conflicted {
			// 互斥的那一档撞上了：降置信度（§4.5）。不互斥的取值是补充，
			// 不是矛盾 —— 那是并集，置信度照旧往上走。
			dim.Confidence = dim.Confidence * 0.5
		}
		dim.Evidence = trimEvidence(mergeEvidence(dim.Evidence, incoming.Evidence))
		if incoming.UpdatedAt.After(dim.UpdatedAt) {
			dim.UpdatedAt = incoming.UpdatedAt
		}
		return nil
	}

	if dim.Value == "" {
		*dim = incoming
		dim.Evidence = trimEvidence(copyEvidence(incoming.Evidence))
		return nil
	}
	if incoming.Value == "" {
		dim.Evidence = trimEvidence(mergeEvidence(dim.Evidence, incoming.Evidence))
		return nil
	}
	if dim.Value == incoming.Value {
		if incoming.Confidence > dim.Confidence {
			dim.Confidence = incoming.Confidence
		}
		dim.Evidence = trimEvidence(mergeEvidence(dim.Evidence, incoming.Evidence))
		if incoming.UpdatedAt.After(dim.UpdatedAt) {
			dim.UpdatedAt = incoming.UpdatedAt
		}
		return nil
	}
	// 值冲突（非 confirmed）：取赢的那一份（置信度高的，相同则 UpdatedAt 新的），
	// 并降低置信度（§4.5，沿用 UpdateDimension 矛盾分支的语义）。
	//
	// 不比的话，对方拉回来的那份永远赢 —— 对方先推、本机后改是很常见的顺序，
	// 于是本机刚改的结论被旧的盖掉，连「什么时候改的」都被抹掉。
	winnerConfidence := dim.Confidence
	if !localWins {
		dim.Value = incoming.Value
		dim.UpdatedAt = incoming.UpdatedAt
		winnerConfidence = incoming.Confidence
	}
	dim.Confidence = winnerConfidence * 0.5
	dim.Evidence = trimEvidence(mergeEvidence(dim.Evidence, incoming.Evidence))
	return nil
}

// mergeEvidence merges two evidence lists, keeping the newest maxEvidencePerDimension.
func mergeEvidence(left []Evidence, right []Evidence) []Evidence {
	seen := map[string]bool{}
	out := make([]Evidence, 0, len(left)+len(right))
	for _, ev := range append(append([]Evidence(nil), left...), right...) {
		key := ev.Observation + "|" + ev.Source
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, ev)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Timestamp.Before(out[j].Timestamp) })
	return out
}

// primaryValue returns the single value a multi-value dimension reads as.
func primaryValue(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

// splitUserValues splits an explicit user value into a multi-value set.
//
// 只按明确的分隔符切（「、」「，」「,」「;」「；」），不按「和」切 ——
// 「Go 和 Rust 团队」切错了比不切更糟。
//
// **'/' 不是分隔符**（§19.72）：它出现在单个取值里面 —— C/C++、C#、
// CI/CD、.NET。拿它当分隔符会把一个取值劈成两个，而劈出来的每一条都是
// 画像里的一条**错结论**。宁可少拆，不可错拆。
func splitUserValues(dimension string, value string) []string {
	parts := strings.FieldsFunc(value, func(r rune) bool {
		switch r {
		case '、', '，', ',', ';', '；', '\n':
			return true
		}
		return false
	})
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		part = normalizeProfileValue(dimension, strings.TrimSpace(part))
		if part == "" {
			continue
		}
		values = mergeValues(values, part)
	}
	if len(values) == 0 {
		fallback := strings.TrimSpace(value)
		if normalized := normalizeProfileValue(dimension, fallback); normalized != "" {
			fallback = normalized
		}
		return []string{fallback}
	}
	return sortValues(values)
}

// splitProfileValue 把一条取值拆成「几条取值」（§19.72）。
//
// 多值维度的集合里，成员是**单个取值**：一句「偏好语言: Go, Python」要落成
// 两条，不是一条叫「Go, Python」的取值。单值维度不拆 —— 一条就是一条
// （技术水平那种「资深、专家」由档位归一收成一个名字，§19.44）。
//
// 这是**拆分**那把尺子；归一那把尺子是 normalizeProfileValue（§19.44）。
// 两把尺子都在变更层，写入口共用（采集、纠正、工具、合并、回流）。
func splitProfileValue(dimension string, value string) []string {
	meta, ok := DimensionMeta(dimension)
	if !ok || !meta.Multi {
		return []string{value}
	}
	return splitUserValues(dimension, value)
}

// splitDimensionValues 把一个维度快照里存着的整串取值按拆分尺子拆开。
//
// 返回 true 表示这一维被改动了。
//
// **跨端合并要用**：对方推来的可能还是整串（「Go, Python」）—— 老客户端推的，
// 或者云端存着升级前的那份。合并也是一条写入口，同一把尺子（§19.65、§19.72）：
// 一条取值就是一条。§19.72 的表里**漏了合并这一路**，正文却写着「与采集、纠正、
// 合并同一把尺子」—— 合并那条路以前只归一不拆分（§19.75）。
//
// **单值维度不拆**：一条就是一条（§19.72）。
//
// **不刷新时间戳**：拆整串不是新证据。
func splitDimensionValues(dim *Dimension, dimension string) bool {
	if dim == nil {
		return false
	}
	meta, ok := DimensionMeta(dimension)
	if !ok || !meta.Multi {
		return false
	}
	// 有效取值集合：老画像可能只有 Value、Values 是空的（§12.2）。
	existing := dimensionValueSet(*dim)
	if len(existing) == 0 {
		return false
	}
	// 先看有没有整串：没有整串就不动。
	split := make([]string, 0, len(existing))
	blob := false
	for _, value := range existing {
		parts := splitProfileValue(dimension, value)
		if len(parts) > 1 {
			blob = true
		}
		for _, part := range parts {
			split = mergeValues(split, part)
		}
	}
	if !blob {
		return false
	}
	dim.Values = sortValues(split)
	dim.Value = primaryValue(dim.Values)
	// 取值级时刻（§19.76）：整串被拆开时，那条整串的时刻**分给拆出来的
	// 每一条** —— 它们是同一次提及。整串那个键顺手删掉（它已经不在取值
	// 集合里了，留着就是一张只增不减的表）。
	//
	// 不分的话：拆出来的那两条没有自己的时刻，回落维度级 UpdatedAt ——
	// 于是「三年前说的那条」在拆分那一刻又变成了「刚刚说的」。
	if len(dim.ValueUpdatedAt) > 0 {
		for _, original := range existing {
			parts := splitProfileValue(dimension, original)
			if len(parts) <= 1 {
				continue
			}
			at, ok := dim.ValueUpdatedAt[original]
			if !ok {
				continue
			}
			delete(dim.ValueUpdatedAt, original)
			for _, part := range parts {
				if _, exists := dim.ValueUpdatedAt[part]; !exists {
					dim.ValueUpdatedAt[part] = at
				}
			}
		}
	}
	return true
}
