package guiapp

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

var semanticUserProfileSecretKeyPattern = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])sk-[a-z0-9_-]{16,}`)

const (
	semanticTrustedUserProfileAdapter        = "semantic_manage_user_profile"
	semanticTrustedUserProfileImplementation = "trusted-user-profile-manage-v1"
)

func semanticUnpublishedLegacyUserProfileProvider(registered RegisteredTool) bool {
	for _, provision := range registered.CapabilityProvisions {
		if provision.Capability == tool.CapabilityProfileManageUser {
			return true
		}
	}
	return false
}

func semanticTrustedUserProfileDefinition() map[string]interface{} {
	return map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        semanticTrustedUserProfileAdapter,
			"description": "View, correct, reset, or remove a single value from the current principal's user profile.",
			"parameters":  semanticTrustedUserProfileInvocationSchema(),
		},
	}
}

func semanticTrustedUserProfileInvocationSchema() map[string]interface{} {
	dims := make([]string, len(user.DimensionNames))
	copy(dims, user.DimensionNames)
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"action": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"view", "correct", "reset", "remove"},
				"description": "Operation: view, correct, reset, or remove.",
			},
			"dimension": map[string]interface{}{
				"type":        "string",
				"enum":        dims,
				"description": "Canonical profile dimension name (required for correct, reset, and remove).",
			},
			"value": map[string]interface{}{
				"type":        "string",
				"description": "Dimension value (required for correct and remove).",
			},
		},
		"required":             []string{"action"},
		"additionalProperties": false,
	}
}

func semanticTrustedUserProfileArgsAllowed(args map[string]interface{}) (action, dimension, value string, err error) {
	if len(args) == 0 || len(args) > 3 {
		return "", "", "", fmt.Errorf("trusted_user_profile_arguments_rejected")
	}
	for key, raw := range args {
		s, ok := raw.(string)
		if !ok {
			return "", "", "", fmt.Errorf("trusted_user_profile_arguments_rejected")
		}
		switch key {
		case "action":
			action = strings.ToLower(strings.TrimSpace(s))
		case "dimension":
			dimension = strings.TrimSpace(s)
		case "value":
			value = strings.TrimSpace(s)
		default:
			return "", "", "", fmt.Errorf("trusted_user_profile_arguments_rejected")
		}
	}
	switch action {
	case "view":
		if dimension != "" || value != "" {
			return "", "", "", fmt.Errorf("trusted_user_profile_arguments_rejected")
		}
	case "correct", "remove":
		if dimension == "" || value == "" {
			return "", "", "", fmt.Errorf("trusted_user_profile_arguments_rejected")
		}
		if _, ok := user.DimensionMeta(user.CanonicalDimensionName(dimension)); !ok {
			return "", "", "", fmt.Errorf("trusted_user_profile_dimension_rejected")
		}
	case "reset":
		if dimension == "" || value != "" {
			return "", "", "", fmt.Errorf("trusted_user_profile_arguments_rejected")
		}
		if _, ok := user.DimensionMeta(user.CanonicalDimensionName(dimension)); !ok {
			return "", "", "", fmt.Errorf("trusted_user_profile_dimension_rejected")
		}
	default:
		return "", "", "", fmt.Errorf("trusted_user_profile_action_rejected")
	}
	return action, user.CanonicalDimensionName(dimension), value, nil
}

func (h *IMMessageHandler) administerTrustedUserProfile(principalID, action, dimension, value string) (string, error) {
	if h == nil {
		return "", fmt.Errorf("trusted_user_profile_unavailable")
	}
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return "", fmt.Errorf("trusted_user_profile_principal_required")
	}
	if h.semanticTrustedUserProfile != nil {
		return h.semanticTrustedUserProfile(principalID, action, dimension, value)
	}
	if user.ResolveProfileMode() == user.ProfileModeOff {
		return fmt.Sprintf("用户画像功能当前处于关闭状态（%s=off），未读取或修改任何画像数据。", user.ProfileModeEnvVar), nil
	}
	model := h.getUserModel(principalID)
	if model == nil {
		return "", fmt.Errorf("trusted_user_profile_unavailable")
	}
	args := map[string]interface{}{
		"action":    action,
		"dimension": dimension,
		"value":     value,
	}
	switch action {
	case "view":
		return h.userModelView(model), nil
	case "correct":
		return h.userModelCorrect(model, args), nil
	case "reset":
		return h.userModelReset(model, args), nil
	case "remove":
		return h.userModelRemove(model, args), nil
	default:
		return "", fmt.Errorf("trusted_user_profile_action_rejected")
	}
}

func semanticTrustedUserProfileResultProjection(text string) (string, error) {
	if strings.Contains(text, "[voice_base64") || strings.Contains(text, "[file_base64") {
		return "", fmt.Errorf("trusted_user_profile_delivery_token")
	}
	if semanticUserProfileSecretKeyPattern.MatchString(text) {
		return "", fmt.Errorf("trusted_user_profile_secret_leaked")
	}
	lower := strings.ToLower(text)
	for _, leaked := range []string{"api_key", "llm_key", "llm_url"} {
		if strings.Contains(lower, leaked) {
			return "", fmt.Errorf("trusted_user_profile_secret_leaked")
		}
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("trusted_user_profile_empty")
	}
	return text, nil
}
