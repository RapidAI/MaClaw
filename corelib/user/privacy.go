package user

import (
	"regexp"
	"strings"
	"time"
)

// 本机路径的形态（§2.3 / §4.6 的人层不含本机路径）。
//
// 人层答的是「这个人怎么干活」，机层答的是「这台机器上有什么活」。目录、
// 项目名、文件名属于机层：跟着画像上云既不能跨端复用（换台机器就对不上），
// 又把目录结构交给了服务端。
var localPathPatterns = []*regexp.Regexp{
	// 盘符路径：C:\Users\x、D:/work/prj。
	//
	// 那个盘符字母必须**独立**（前面不是字母或数字）—— 否则 "http://x" 里的
	// "p:/" 会被当成盘符。中文接在前面没事：「把D:/work/x做完」要认出来。
	regexp.MustCompile(`(?i)(^|[^a-z0-9])[a-z]:[\\/][^\s"'<>|]*`),
	// UNC 路径：\\server\share\x
	regexp.MustCompile(`\\\\[^\\/:\s"'<>|]+\\[^\s"'<>|]*`),
	// 绝对 POSIX 路径：/home/me/x。至少两段，免得把「代码/文档」当成路径；
	// 中文紧贴在前面也要认得出（「别再改/home/me/secret」），同时排除
	// "http://a/b" 与普通英文词中斜杠。
	regexp.MustCompile(`(^|[\s"'(\[]|[^\x00-\x7f])(?:/[a-zA-Z0-9._-]+){2,}`),
	regexp.MustCompile(`(^|[\s"'(\[])(?:/[^\s"'<>/]+){2,}`),
	// 家目录相对路径：~/projects/x（允许中文紧贴，如「放到~/Desktop/x」）
	regexp.MustCompile(`(^|[\s"'(\[]|[^\x00-\x7f])~/[^\s"'<>|]*`),
}

// ContainsLocalPath says whether the text carries a local path.
//
// 判据只认「机器路径」的形态，不猜「像不像项目名」—— 画像里的一句人话
// （「代码/文档」「UI/UX」）不是路径，判错了就是白白丢掉一条画像。
func ContainsLocalPath(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	for _, pattern := range localPathPatterns {
		if pattern.MatchString(trimmed) {
			return true
		}
	}
	return false
}

// StripLocalPaths drops the values and evidence entries that carry a local path.
//
// 上云的那份人层不许带本机路径（§4.6）：维度取值与证据观测里带路径的那几条
// 剔掉；剔完这条维度没东西了，就返回 false（这条维度不上云）。
//
// 本地那份不动：用户亲口说的「别再改 D:/work/x」在本机仍然管用，只是不跟
// 着上云 —— 那条路径换台机器本来也对不上。
func StripLocalPaths(dim Dimension) (Dimension, bool) {
	cleaned := dim
	cleaned.Evidence = nil
	for _, ev := range dim.Evidence {
		if ContainsLocalPath(ev.Observation) {
			continue
		}
		cleaned.Evidence = append(cleaned.Evidence, ev)
	}
	if len(dim.Values) > 0 {
		kept := make([]string, 0, len(dim.Values))
		for _, value := range dim.Values {
			if ContainsLocalPath(value) {
				continue
			}
			kept = append(kept, value)
		}
		cleaned.Values = kept
		cleaned.Value = primaryValue(kept)
	} else if ContainsLocalPath(dim.Value) {
		cleaned.Value = ""
	}
	// 取值级时刻表也要过一遍路径筛：键是原始取值，带本机路径的键同样
	// 不能跟着上云（§4.6）。
	if len(dim.ValueUpdatedAt) > 0 {
		kept := make(map[string]time.Time, len(dim.ValueUpdatedAt))
		for key, at := range dim.ValueUpdatedAt {
			if ContainsLocalPath(key) {
				continue
			}
			kept[key] = at
		}
		if len(kept) > 0 {
			cleaned.ValueUpdatedAt = kept
		} else {
			cleaned.ValueUpdatedAt = nil
		}
	}
	// 逐值墓碑表也要过一遍路径筛（§19.109）：墓碑的键是折词后的关键词，
	// 而雷区取值里可能有本机路径（「别再改 D:/work/x」）—— 墓碑带着路径
	// 上云，等于把目录结构交给了服务端（§4.6）。
	if len(dim.ValueClearedAt) > 0 {
		kept := make(map[string]time.Time, len(dim.ValueClearedAt))
		for key, at := range dim.ValueClearedAt {
			if ContainsLocalPath(key) {
				continue
			}
			kept[key] = at
		}
		if len(kept) > 0 {
			cleaned.ValueClearedAt = kept
		} else {
			cleaned.ValueClearedAt = nil
		}
	}

	if cleaned.DisplayValue() == "" {
		cleaned.UserConfirmed = false
		cleaned.Confidence = 0
		cleaned.ValueUpdatedAt = nil
	}
	if cleaned.DisplayValue() == "" && len(cleaned.Evidence) == 0 && len(cleaned.ValueClearedAt) == 0 {
		return cleaned, false
	}
	return cleaned, true
}
