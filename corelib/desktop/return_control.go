package desktop

import (
	"regexp"
	"strings"
)

// Return-control text is a protocol label, not an instruction inferred from
// prose. Hub admission and the desktop executor both use this one parser so a
// new client-side hand-back label cannot be recognized by one side and
// ignored by the other.
var returnControlMessageRe = regexp.MustCompile(`(?i)^(?:我已经在桌面上完成了需要我做的操作（登录/验证），桌面交还给你，请继续刚才的任务|登录或验证已在当前桌面浏览器完成，请沿用这个登录状态继续|我已完成这一步，请继续|我已完成這一步，請繼續|登录完成，继续|登入完成，繼續|验证完成，继续|驗證完成，繼續|已发布，继续|已發布，繼續|完成，继续|完成，繼續|login done, continue|verified, continue|published, continue|done, continue|桌面交还给你|请继续刚才的任务|hand(?:ed)? (?:the desktop )?back)[。.!！]?$`)

// IsReturnControlMessage reports whether the whole message is one of the
// desktop hand-back button labels. A sentence that merely contains such a
// label (for example “登录完成，继续发帖”) is user instruction, not the
// hand-back event itself.
func IsReturnControlMessage(content string) bool {
	return returnControlMessageRe.MatchString(strings.TrimSpace(content))
}
