package guiapp

import (
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/pptx"
)

// toolOffice dispatches office tool calls by action parameter.
// Read paths are shared with corelib/agent (native multi-format extractors).
func (h *IMMessageHandler) toolOffice(args map[string]interface{}) string {
	if args == nil {
		args = map[string]interface{}{}
	}
	contextTokens := runtimeContextTokensFromToolArgs(args)
	delete(args, registeredToolContextTokensField)
	if contextTokens <= 0 {
		contextTokens = h.getMaclawLLMConfig().EffectiveContextTokens()
	}
	ownerID, hasRuntimeOwner := h.consumeRuntimePolicyOwnerIDFromToolArgsOrCurrentState(args)
	if hasRuntimeOwner && ownerID == "" {
		return "office failed: runtime owner is missing; isolated runtime will not fall back to desktop working directory"
	}
	action := stringVal(args, "action")
	// Normalize path alias before dispatch so shared handlers see file_path.
	if stringVal(args, "file_path") == "" {
		if p := stringVal(args, "path"); p != "" {
			args["file_path"] = p
		}
	}
	// Resolve paths against the *session* workdir (task tab →
	// …/tasks/<slug>-<id>/workspace), not the global EffectiveWorkspaceDir.
	// The shared file resolver also validates bot-profile directory boundaries
	// after absolute and home-relative paths have been normalized.
	if p := stringVal(args, "file_path"); p != "" {
		resolved, err := h.resolveOfficeFilePathForOwner(p, ownerID)
		if err != nil {
			return "office failed: " + err.Error()
		}
		args["file_path"] = resolved
	}

	switch action {
	case "generate_pdf":
		return h.toolGeneratePDF(args)
	case "read_document", "read", "read_doc", "read_docx", "read_pdf", "read_word":
		return agent.ToolReadDocumentWithContext(args, contextTokens)
	case "read_excel":
		return agent.ToolReadExcel(args)
	case "write_excel":
		return agent.ToolWriteExcel(args)
	case "read_pptx":
		return agent.ToolReadPPTX(args)
	case "write_pptx", "generate_pptx":
		text, err := agent.WritePPTXDetailed(args)
		if err != nil {
			log.Printf("[office] write_pptx failed owner=%q file=%q err=%v", ownerID, stringVal(args, "file_path"), err)
		}
		return text
	case "preview_pptx":
		return agent.ToolPreviewPPTX(args)
	case "import_ppt_template", "register_ppt_template":
		return h.toolImportPPTTemplate(args)
	case "write_docx", "generate_docx", "write_word", "generate_word":
		return agent.ToolWriteDocx(args)
	default:
		return fmt.Sprintf("未知的 office action: %q。支持的 action: generate_pdf, read_document, read_doc, read_docx, read_pdf, read_excel, write_excel, read_pptx, write_pptx, write_docx, preview_pptx, import_ppt_template", action)
	}
}

func (h *IMMessageHandler) toolImportPPTTemplate(args map[string]interface{}) string {
	if h == nil || h.app == nil {
		return "office failed: 当前运行环境不支持导入 PPT 模板（请改用 MaClaw GUI 客户端）"
	}
	filePath := strings.TrimSpace(stringVal(args, "file_path"))
	if filePath == "" {
		return "office failed: import_ppt_template 需要提供 file_path（.pptx 文件路径）"
	}
	lang := strings.TrimSpace(stringVal(args, "lang"))
	if lang == "" {
		lang = h.app.CurrentLanguage
	}
	var (
		card PPTStyleCard
		err  error
	)
	if dataMap, ok := args["data"].(map[string]interface{}); ok && dataMap["slots"] != nil {
		var payload struct {
			Label    string               `json:"label"`
			Summary  string               `json:"summary"`
			Keywords []string             `json:"keywords"`
			Slots    pptx.ImportedSlotMap `json:"slots"`
		}
		rawData, merr := json.Marshal(dataMap)
		if merr != nil {
			return "office failed: import_ppt_template data 无效: " + merr.Error()
		}
		if uerr := json.Unmarshal(rawData, &payload); uerr != nil {
			return "office failed: import_ppt_template data.slots 无效: " + uerr.Error()
		}
		card, err = h.app.ImportPPTStyleWithSlots(filePath, payload.Label, payload.Summary, payload.Keywords, payload.Slots)
	} else {
		card, err = h.app.ImportPPTStyle(filePath, lang)
	}
	if err != nil {
		return "office failed: " + err.Error()
	}
	payload := map[string]interface{}{
		"id":       card.ID,
		"label":    card.Label,
		"summary":  card.Summary,
		"keywords": card.Keywords,
		"usage":    fmt.Sprintf(`已注册为导入模板 id=%q，后续直接调用 office(action="write_pptx", data={"theme":%q, ...}) 即可套版。`, card.ID, card.ID),
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

func runtimeContextTokensFromToolArgs(args map[string]interface{}) int {
	if args == nil {
		return 0
	}
	switch value := args[registeredToolContextTokensField].(type) {
	case int:
		return value
	case int64:
		return int(value)
	case float64:
		return int(value)
	case float32:
		return int(value)
	default:
		return 0
	}
}

// resolveOfficeFilePathForOwner resolves and authorizes an Office path using
// the same owner-scoped boundary as read_file/write_file.  Office reads and
// write_excel must not become an alternate route around a bot profile's local
// directory restrictions.
func (h *IMMessageHandler) resolveOfficeFilePathForOwner(p, ownerID string) (string, error) {
	return h.resolveFileToolPathForOwner(p, ownerID)
}

// officeResolvedPath is a test helper: returns how office would resolve path
// for a given session owner without invoking document parsers.
func (h *IMMessageHandler) officeResolvedPathForOwner(path, ownerID string) string {
	resolved, err := h.resolveOfficeFilePathForOwner(path, ownerID)
	if err != nil {
		return ""
	}
	return filepath.Clean(resolved)
}
