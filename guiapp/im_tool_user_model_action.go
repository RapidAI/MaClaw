package guiapp

import "strings"

type userModelAction string

const (
	userModelActionUnknown userModelAction = ""
	userModelActionView    userModelAction = "view"
	userModelActionCorrect userModelAction = "correct"
	userModelActionReset   userModelAction = "reset"
	// userModelActionRemove 删掉**某一条**取值（§19.111）：reset 是整条维度
	// 清空，这一条是「把雷区里 PDF 那条删掉」，别的取值留着。
	userModelActionRemove userModelAction = "remove"
)

func normalizeUserModelAction(action string) userModelAction {
	switch userModelAction(strings.ToLower(strings.TrimSpace(action))) {
	case userModelActionView:
		return userModelActionView
	case userModelActionCorrect:
		return userModelActionCorrect
	case userModelActionReset:
		return userModelActionReset
	case userModelActionRemove:
		return userModelActionRemove
	case "delete":
		// 别名：模型很可能照着「删掉」的字面写 delete（§19.111）。
		// 认它比回一句「未知 action」让模型重试一遍省事。
		return userModelActionRemove
	default:
		return userModelAction(strings.TrimSpace(action))
	}
}
