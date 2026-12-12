package user

import "strings"

// maxValuesPerDimension 是**一个维度**一生里能有多少条取值（§19.75）。
//
// 会话额度（每会话 5 条，evidence.go）挡的是「一轮里写太多」；这一条挡的是
// 「攒着攒着攒成一堆」—— 一条 LLM 输出拆出 20 个取值也照收，画像里于是有
// 20 条语言偏好，其中没有一条是用户真说过的（§19.70 起一直记着的那个缺口）。
//
// 三条规矩：
//
//  1. **只挡自动推断**：用户亲口说的（纠正那条路）永不被上限挡住 —— 用户说
//     「别再搞竞品分析」是要记下来的，不是一句该被上限挡掉的话。
//  2. **满了不挤掉旧的**：新值进不来就不进。挤掉旧值是在替用户做决定
//     （哪条偏好「不重要」），而画像只能证明「用户说过这些话」—— 宁可少记，
//     不可错记。
//  3. **不占地方的不挡**：取值已经在集合里（加强）、或者顶掉一个互斥档
//     （换结论，两条变一条）都不占地方。
const maxValuesPerDimension = 12

// valueInSet 说一组取值里有没有这一条（大小写不敏感）。
func valueInSet(values []string, value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	for _, item := range values {
		if strings.EqualFold(strings.TrimSpace(item), value) {
			return true
		}
	}
	return false
}

// dimensionCapBlocks 说这一条新取值要不要被维度级上限挡掉。
//
// 只挡**自动推断加进来的新取值**：已经在集合里（加强）、顶掉一个互斥档
// （换结论）、或者维度还没满 —— 都不挡。
func dimensionCapBlocks(existing []string, part string, meta dimensionMeta) bool {
	if !meta.Multi {
		return false
	}
	if len(existing) < maxValuesPerDimension {
		return false
	}
	if valueInSet(existing, part) {
		return false
	}
	if _, conflict := exclusiveConflict(existing, part, meta.ExclusiveGroups); conflict {
		return false
	}
	return true
}

// capDimensionValues 把一组取值收到上限之内（多的从末尾丢）。
//
// 用在**跨端合并**那条路上：两边的取值并起来可能超上限，这时保住先放进去的
// 那些 —— 调用方按「谁赢谁先放」的顺序摆好（§4.5 的口径：置信度高的赢，
// 相同则 UpdatedAt 新的赢）。
func capDimensionValues(values []string) []string {
	if len(values) <= maxValuesPerDimension {
		return values
	}
	return values[:maxValuesPerDimension]
}
