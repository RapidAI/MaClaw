package user

import (
	"strings"
	"time"
)

// 存量取值的归一（§19.77）。
//
// §19.44 那把归一尺子（normalizeProfileValue）只管**新写入**的那些：用户今天
// 说「以后用 senior」，写进去的是规范档位名；但升级前存着的「高级」「golang」
// 没人追溯过 —— 同一件事在画像里有两种写法：互斥档位判起来两边不算同一档，
// 语言的别名（「golang」与「Go」）也变成两条记录。
//
// §19.75 那一轮补的是**拆分**那把尺子（一条取值就是一条）；这一轮补的是
// **归一**那把尺子。两把尺子并列，都在变更层（§19.72），存量上也要各跑一遍。
//
// **不刷新时间戳与置信度**：迁移不是新证据（与 §19.75 同一判据）。

// migrateLegacyNormalization 把存量画像里没归一过的取值按 §19.44 那把尺子
// 归一 —— 单值维度与多值维度都算。
//
// 返回 true 表示这份画像被改动了 —— 调用方据此决定要不要落盘。
func migrateLegacyNormalization(profile *Profile) bool {
	if profile == nil {
		return false
	}
	changed := false
	for _, name := range DimensionNames {
		meta, ok := DimensionMeta(name)
		if !ok {
			continue
		}
		dim := profileDimension(profile, name)
		if dim == nil {
			continue
		}
		if meta.Multi {
			if normalizeLegacyMultiValues(dim, name) {
				changed = true
			}
			continue
		}
		value := strings.TrimSpace(dim.Value)
		if value == "" {
			continue
		}
		normalized := normalizeProfileValue(name, value)
		if normalized == value {
			continue
		}
		dim.Value = normalized
		changed = true
	}
	return changed
}

// normalizeLegacyMultiValues 归一一个多值维度里的全部取值，顺带处理两件事：
//
//   - **归一后两条并成一条**（「golang」与「Go」）：留一条，时刻取较晚的那条；
//   - **时刻表跟着改名**（§19.76）：取值级时刻表的键是取值本身 —— 取值改名
//     了，时刻要跟着走，否则那条取值在新名字下没有时刻（回落维度级，于是
//     「三年前说的那条」在改名那一刻又变成「刚说的」）。
func normalizeLegacyMultiValues(dim *Dimension, name string) bool {
	values := dimensionValueSet(*dim)
	if len(values) == 0 && len(dim.ValueClearedAt) == 0 {
		return false
	}
	changed := false
	kept := make([]string, 0, len(values))
	times := make(map[string]time.Time)
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		normalized := normalizeProfileValue(name, value)
		if normalized == "" {
			changed = true
			continue
		}
		if normalized != value {
			changed = true
		}
		at, ok := dim.ValueUpdatedAt[value]
		if !ok {
			at, ok = dim.ValueUpdatedAt[normalized]
		}
		if ok && !at.IsZero() {
			if current, exists := times[normalized]; !exists || at.After(current) {
				times[normalized] = at
			}
		}
		if seen[normalized] {
			continue
		}
		seen[normalized] = true
		kept = append(kept, normalized)
	}
	cleared := make(map[string]time.Time, len(dim.ValueClearedAt))
	for raw, at := range dim.ValueClearedAt {
		key := normalizeProfileValue(name, raw)
		if key == "" {
			changed = true
			continue
		}
		if key != raw {
			changed = true
		}
		if prev, exists := cleared[key]; !exists || at.After(prev) {
			cleared[key] = at
		}
	}
	if !changed {
		return false
	}
	dim.Values = sortValues(kept)
	dim.Value = primaryValue(dim.Values)
	if len(dim.ValueUpdatedAt) > 0 {
		dim.ValueUpdatedAt = times
	}
	if len(dim.ValueClearedAt) > 0 {
		dim.ValueClearedAt = cleared
	}
	return true
}
