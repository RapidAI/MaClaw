package agentservice

import "strings"

// scheduleFiringMustNotRearm stops a timer's own round from registering or
// editing that timer. The model did this after handing over the weather PDF
// (Bot 4, 15:21). A second write moves the next slot or replaces the standing
// order. Listing and cancelling/deleting are allowed so watch-until-done
// timers can retire themselves once the watched job finishes or is superseded.
func scheduleFiringMustNotRearm(meta map[string]string, args map[string]interface{}) string {
	if !strings.EqualFold(strings.TrimSpace(meta["bot_origin"]), "schedule") {
		return ""
	}
	if scheduleToolAllowedDuringFiring(args) {
		return ""
	}
	return "这一轮是定时器已经到点的一轮。定时任务已经在跑，不要再登记或修改。把这一轮要求交给这个人的东西做完；如果这是一次性跟进任务且已完成或已过时，可以取消。"
}

func scheduleToolAllowedDuringFiring(args map[string]interface{}) bool {
	action := ""
	if args != nil {
		action, _ = args["action"].(string)
		if ta, _ := args["task_action"].(string); strings.TrimSpace(ta) != "" {
			switch strings.ToLower(strings.TrimSpace(ta)) {
			case "create", "add", "new", "update", "edit", "modify":
				return false
			case "list", "ls", "show", "all", "list_targets", "cancel", "delete", "del", "remove", "rm":
				action = ta
			}
		}
	}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "list", "ls", "show", "all", "list_targets", "cancel", "delete", "del", "remove", "rm":
		return true
	default:
		return false
	}
}
