package user

// 存量整串取值的迁移（§19.75）。
//
// §19.72 起新写入的取值按拆分尺子落成「一条取值就是一条」：一句
// 「偏好语言: Go, Python」落成两条，不是一条叫「Go, Python」的取值。
// 但**存量画像里已经存着的那些没被追溯** —— 同一句话，说在升级前后落成
// 两份不同的画像。
//
// 整串不是显示问题，是**画像里的一条错结论**：
//
//   - 去重失效：之后单独说「Python」，画像里就有「Go, Python」与
//     「Python」两条 —— 同一件事记了两遍；
//   - 互斥档位判错：「上午、晚上」这种整串被当成**一档**，而它其实是两档
//     打架（§19.64 的「整档一起换」判不了它）；
//   - 渲染出来是一条「Go, Python」，不是「Go、Python」。
//
// 迁移用的是**同一把尺子**（§19.72 的 splitProfileValue）—— 不新造一把：
// 存量与新写入必须落成同一份画像，否则迁移只是把不一致换了个地方。
//
// **只对含整串的多值维度动**：没有整串的维度一律不碰。迁移不是「重整
// 画像」，是把**同一种病**的老数据治一遍 —— 治不到的地方留原样。
//
// **不动时间戳与置信度**：迁移不是新证据。刷新 UpdatedAt 等于给存量的
// 老取值续命 —— 那正是「僵尸结论」的做法（§15.3）。

// migrateLegacySplitValues 把存量画像里多值维度的整串取值拆开。
//
// 返回 true 表示这份画像被改动了 —— 调用方据此决定要不要落盘。
func migrateLegacySplitValues(profile *Profile) bool {
	if profile == nil {
		return false
	}
	changed := false
	for _, name := range DimensionNames {
		meta, ok := DimensionMeta(name)
		if !ok || !meta.Multi {
			// 单值维度一条就是一条（§19.72），没有整串这个病。
			continue
		}
		dim := profileDimension(profile, name)
		if dim == nil {
			continue
		}
		if splitDimensionValues(dim, name) {
			changed = true
		}
	}
	return changed
}
