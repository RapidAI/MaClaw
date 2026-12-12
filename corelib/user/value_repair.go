package user

// repairCompositeValues 把老画像里**整串塞进去的取值**拆成一条条（§19.75）。
//
// 老画像是在「一条取值就是一条」（§19.72）之前写下的：模型一句「偏好语言:
// Go, Python」被整串存成一条叫「Go, Python」的取值。§19.72 之后新写入的都
// 是分开的，但**已经存进去的那些**没人回溯处理 —— 于是画像里那条「Go,
// Python」还在，之后再写「Python」就变成两条（同一件事记了两遍），互斥档位
// 也会被整串当成一档（§19.64）。
//
// 拆完落盘（调用方负责），老画像下次载入就是分开的那几条。
//
// 只拆多值维度：单值维度（沟通方式、技术水平……）那一条就是用户自己的话，
// 拆开只取一半会把意思改窄（§19.72）。
func (m *Model) repairCompositeValues() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.repairCompositeValuesLocked()
}

// repairCompositeValuesLocked 是 repairCompositeValues 的锁内版本。
func (m *Model) repairCompositeValuesLocked() int {
	repaired := 0
	for _, name := range DimensionNames {
		dim := m.getDimension(name)
		if dim == nil {
			continue
		}
		meta, ok := DimensionMeta(name)
		if !ok || !meta.Multi {
			continue
		}
		values := dimensionValueSet(*dim)
		if len(values) == 0 {
			continue
		}
		split := make([]string, 0, len(values))
		changed := false
		for _, value := range values {
			parts := splitProfileValue(name, value)
			if len(parts) != 1 || parts[0] != value {
				changed = true
			}
			for _, part := range parts {
				split = mergeValues(split, part)
			}
		}
		if !changed && len(split) == len(values) {
			continue
		}
		split = sortValues(capDimensionValues(split))
		dim.Values = split
		dim.Value = primaryValue(split)
		repaired++
	}
	return repaired
}
