package guiapp

// 阶段三 · 回流的接线（§10.4）：用户接下 / 跳过了哪一类建议，落成画像里的证据。
//
// 回流只写证据不写结论：一条跳过只是置信度 +0.1，不进雷区（D15）。

import "strings"

// bubaoProfileClassWorkPattern 是那一类建议背后的「办事偏好」。
//
// 落进画像的必须是**一句办事方式**，不是内部类别键 ——「schedule」写进
// 画像，提示词里会冒出一串用户看不懂的东西。
//
// 接受与跳过用同一套说法：同一条证据要能比方向 —— 连续几次接下同一类、
// 连续几次跳过同一类，说的是同一件事的正反面。
func bubaoProfileClassWorkPattern(class string) string {
	switch strings.TrimSpace(class) {
	case bubaoProfileClassSchedule:
		return "反复做的活交给定时任务"
	case bubaoProfileClassFinish:
		return "先把手上这些收尾"
	case bubaoProfileClassCloseout:
		return "冷掉的活及时交接"
	case bubaoProfileClassVisibleResult:
		return "先做出能看的结果"
	case bubaoProfileClassRecentVisible:
		return "先动最近还在动的那个"
	case bubaoProfileClassContentPiece:
		return "把素材整理成对外发布稿"
	case bubaoProfileClassNewsBrief:
		return "顺手整理新闻简报"
	default:
		return ""
	}
}
