package user

import (
	"strings"
	"time"
)

// 取值种类（valueKind）决定一条取值归一成什么。
//
// 归一只有这一把尺子（§19.44）：采集（关键词路与 LLM 批量路）、纠正、
// 工具落库、跨端合并、回流 —— 五扇门共用同一个判据。多一处归一的意思是
// 「同一个东西在画像里有两条」：关键词路存「Go」，LLM 路存「golang」。
type valueKind int

const (
	// valueKindFree 是自由文本维度：不归一（沟通方式、办事偏好、领域专长……）。
	valueKindFree valueKind = iota
	// valueKindLanguage 是语言维度：golang → Go、javascript → JavaScript。
	valueKindLanguage
	// valueKindTool 是工具维度：vscode → VS Code。
	valueKindTool
	// valueKindExpertiseLevel 是技术水平维度：档位说法 → 规范档位名。
	valueKindExpertiseLevel
)

// expertiseTierNames 是水平三档的规范名。
//
// 顺序照维度表里技术水平的互斥分组顺序：入门档 / 中级档 / 资深档。
// 分组多了一档而这张表没跟上时，归一原样返回 —— 不猜、不崩。
var expertiseTierNames = []string{"beginner", "intermediate", "senior"}

// normalizeProfileValue 按维度种类归一一条取值。
//
// 这是唯一的取值归一口径（§19.44）。所有写入口都走它：采集（关键词路
// 与 LLM 批量路）、纠正、工具落库、跨端合并、回流。
//
// 归一是**幂等**的：已归一的取值再过一次还是同一个，所以采集端与变更层
// 各自归一一次不会打架。
func normalizeProfileValue(dimension string, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	meta, ok := DimensionMeta(dimension)
	if !ok {
		return value
	}
	switch meta.kind {
	case valueKindLanguage:
		return normalizeLangName(value)
	case valueKindTool:
		return normalizeToolName(value)
	case valueKindExpertiseLevel:
		return canonicalExpertiseTier(value)
	default:
		return value
	}
}

// normalizeProfileValues 归一一组取值（多值维度用）。
func normalizeProfileValues(dimension string, values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		normalized := normalizeProfileValue(dimension, value)
		if normalized == "" {
			continue
		}
		out = append(out, normalized)
	}
	return out
}

// normalizeDimensionValues 把一个维度快照里的取值按维度种类归一。
//
// 跨端合并要用：两边按同一把尺子算，「golang」与「Go」才是同一个东西。
// 同时同步重键 ValueUpdatedAt 并去重 Values，免得归一后时刻表对不上键。
func normalizeDimensionValues(dimension string, dim Dimension) Dimension {
	dim.Value = normalizeProfileValue(dimension, dim.Value)
	if len(dim.Values) > 0 {
		normalized := normalizeProfileValues(dimension, dim.Values)
		dedup := make([]string, 0, len(normalized))
		for _, v := range normalized {
			dedup = mergeValues(dedup, v)
		}
		dim.Values = sortValues(dedup)
		dim.Value = primaryValue(dim.Values)
	}
	if len(dim.ValueUpdatedAt) > 0 {
		rekeyed := make(map[string]time.Time, len(dim.ValueUpdatedAt))
		for raw, at := range dim.ValueUpdatedAt {
			key := normalizeProfileValue(dimension, raw)
			if key == "" {
				continue
			}
			if prev, ok := rekeyed[key]; !ok || at.After(prev) {
				rekeyed[key] = at
			}
		}
		dim.ValueUpdatedAt = rekeyed
	}
	if len(dim.ValueClearedAt) > 0 {
		rekeyed := make(map[string]time.Time, len(dim.ValueClearedAt))
		for raw, at := range dim.ValueClearedAt {
			key := normalizeProfileValue(dimension, raw)
			if key == "" {
				continue
			}
			if prev, ok := rekeyed[key]; !ok || at.After(prev) {
				rekeyed[key] = at
			}
		}
		dim.ValueClearedAt = rekeyed
	}
	return dim
}

// canonicalExpertiseTier 把技术水平的一条取值归一成规范档位名。
//
// 档位从**互斥分组**认（维度表那份）：「入门」「新手」「初级」「junior」
// 是一档，「中级」是一档，「资深」「高级」「专家」「senior」「expert」
// 是一档 —— 与 §12.2 的分档完全一致。
//
// 规范名用英文档位（beginner / intermediate / senior）：两条关键词路
// （classifyExpertiseLevel 与 classifyChineseExpertiseLevel）给的就是
// 这三个名字，文档里的例子也是（「senior」后说「expert」同档、加强）。
//
// **不按分组泛化到别的维度**：协作节奏那一维同一档的多个说法要两条都留
// （「上午」与「早上」都是，§19.64）—— 归一只能落在「这一维的取值就是
// 档位」的那一维上。
func canonicalExpertiseTier(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	groups := dimensionMetas[DimensionTechnicalLevel].ExclusiveGroups
	index := exclusiveGroupIndex(value, groups)
	if index < 0 || index >= len(expertiseTierNames) {
		return value
	}
	return expertiseTierNames[index]
}
