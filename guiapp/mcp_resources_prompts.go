package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"net/url"
	"path/filepath"
	"strings"
)

func (h *mcpHTTP) recordResourceReadAccess(ctx context.Context, uri, projectPath string) {
	if h == nil || h.api == nil {
		return
	}
	if recorder, ok := h.api.(interface {
		recordMCPAccess(ctx context.Context, action, task, projectPath string)
	}); ok {
		recorder.recordMCPAccess(ctx, "read_resource", uri, projectPath)
	}
}

func (h *mcpHTTP) listResources(ctx context.Context) (any, *mcpRPCError) {
	resources := []map[string]any{
		{
			"uri":         "maclaw://capabilities",
			"name":        "MacLaw 能力与接口版本",
			"description": "当前 MacLaw MCP 接口版本、支持功能、模型配置和浏览器测试能力摘要",
			"mimeType":    "application/json",
		},
		{
			"uri":         "maclaw://models",
			"name":        "可用服务商与模型目录",
			"description": "本机已配置的 LLM 服务商和模型列表（脱敏，不含密钥）",
			"mimeType":    "application/json",
		},
		{
			"uri":         "maclaw://tasks",
			"name":        "本机最近任务列表",
			"description": "当前这台电脑上的最近任务状态摘要",
			"mimeType":    "application/json",
		},
	}

	// Also surface concrete, pre-encoded URIs for recent tasks so external
	// clients do not have to guess Windows path percent-encoding rules.
	if h.api != nil {
		if tasks, err := h.api.mcpListTasks(ctx); err == nil {
			const maxTaskResources = 20
			for i, task := range tasks {
				if i >= maxTaskResources {
					break
				}
				pp := strings.TrimSpace(task.ProjectPath)
				if pp == "" {
					continue
				}
				q := url.Values{}
				q.Set("project_path", pp)
				label := strings.TrimSpace(task.Name)
				if label == "" {
					label = filepath.Base(pp)
				}
				if label == "" || label == "." {
					label = pp
				}
				desc := fmt.Sprintf("任务状态：%s（目录：%s）", task.Status, pp)
				resources = append(resources, map[string]any{
					"uri":         "maclaw://task?" + q.Encode(),
					"name":        fmt.Sprintf("任务：%s", label),
					"description": desc,
					"mimeType":    "application/json",
				})
			}
		}
	}

	return map[string]any{"resources": resources}, nil
}

func (h *mcpHTTP) listResourceTemplates() (any, *mcpRPCError) {
	templates := []map[string]any{
		{
			"uriTemplate": "maclaw://task?project_path={project_path}",
			"name":        "任务状态详情",
			"description": "按 URL 编码后的 project_path 读取任务状态、模型、轮次与步骤结果",
			"mimeType":    "application/json",
		},
		{
			"uriTemplate": "maclaw://task/log?project_path={project_path}&run_id={run_id}",
			"name":        "任务执行日志",
			"description": "读取指定任务（可选 run_id）的进展日志、工具调用与错误记录",
			"mimeType":    "application/json",
		},
		{
			"uriTemplate": "maclaw://task/artifacts?project_path={project_path}",
			"name":        "任务工作目录产物清单",
			"description": "列出指定任务工作目录中的文件列表、大小和 SHA-256 哈希",
			"mimeType":    "application/json",
		},
		{
			"uriTemplate": "maclaw://task/artifact?project_path={project_path}&path={path}",
			"name":        "任务工作目录文件内容",
			"description": "只读获取任务工作目录内指定相对路径文件的内容（受工作目录安全边界校验）",
			"mimeType":    "text/plain",
		},
	}
	return map[string]any{"resourceTemplates": templates}, nil
}

func mcpJSONResourceContent(uri string, payload any) (map[string]any, *mcpRPCError) {
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, &mcpRPCError{Code: -32603, Message: fmt.Sprintf("marshal resource %s: %v", uri, err)}
	}
	return map[string]any{
		"contents": []map[string]any{
			{
				"uri":      uri,
				"mimeType": "application/json",
				"text":     string(data),
			},
		},
	}, nil
}

func (h *mcpHTTP) readResource(ctx context.Context, params json.RawMessage) (any, *mcpRPCError) {
	if h.api == nil {
		return nil, &mcpRPCError{Code: -32603, Message: "MCP 任务服务还没有准备好"}
	}
	var req struct {
		URI string `json:"uri"`
	}
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &mcpRPCError{Code: -32602, Message: "invalid params"}
		}
	}
	rawURI := strings.TrimSpace(req.URI)
	if rawURI == "" {
		return nil, &mcpRPCError{Code: -32602, Message: "uri is required"}
	}
	parsed, err := url.Parse(rawURI)
	if err != nil || !strings.EqualFold(parsed.Scheme, "maclaw") {
		return nil, &mcpRPCError{Code: -32602, Message: "unsupported resource uri"}
	}

	host := strings.ToLower(strings.TrimSpace(parsed.Host))
	subPath := strings.Trim(strings.ToLower(strings.TrimSpace(parsed.Path)), "/")
	q := parsed.Query()
	projectPath := strings.TrimSpace(q.Get("project_path"))

	switch host {
	case "capabilities":
		h.recordResourceReadAccess(ctx, rawURI, "")
		caps, err := h.api.mcpCapabilities(ctx)
		if err != nil {
			return nil, &mcpRPCError{Code: -32603, Message: err.Error()}
		}
		return mcpJSONResourceContent(rawURI, caps)

	case "models":
		h.recordResourceReadAccess(ctx, rawURI, "")
		catalog, err := h.api.mcpListModels(ctx)
		if err != nil {
			return nil, &mcpRPCError{Code: -32603, Message: err.Error()}
		}
		return mcpJSONResourceContent(rawURI, catalog)

	case "tasks":
		h.recordResourceReadAccess(ctx, rawURI, "")
		tasks, err := h.api.mcpListTasks(ctx)
		if err != nil {
			return nil, &mcpRPCError{Code: -32603, Message: err.Error()}
		}
		return mcpJSONResourceContent(rawURI, map[string]any{"tasks": tasks})

	case "task":
		if projectPath == "" {
			return nil, &mcpRPCError{Code: -32602, Message: "project_path query parameter is required"}
		}
		h.recordResourceReadAccess(ctx, rawURI, projectPath)
		switch subPath {
		case "":
			runID := strings.TrimSpace(q.Get("run_id"))
			view, err := h.api.mcpGetTask(ctx, projectPath, runID)
			if err != nil {
				return nil, &mcpRPCError{Code: -32002, Message: err.Error()}
			}
			return mcpJSONResourceContent(rawURI, view)

		case "log":
			runID := strings.TrimSpace(q.Get("run_id"))
			page, err := h.api.mcpReadLog(ctx, projectPath, runID, 0)
			if err != nil {
				return nil, &mcpRPCError{Code: -32002, Message: err.Error()}
			}
			return mcpJSONResourceContent(rawURI, page)

		case "artifacts":
			list, err := h.api.mcpListArtifacts(ctx, projectPath)
			if err != nil {
				return nil, &mcpRPCError{Code: -32002, Message: err.Error()}
			}
			return mcpJSONResourceContent(rawURI, list)

		case "artifact":
			relPath := strings.TrimSpace(q.Get("path"))
			if relPath == "" {
				return nil, &mcpRPCError{Code: -32602, Message: "path query parameter is required"}
			}
			body, err := h.api.mcpReadArtifact(ctx, projectPath, relPath, false)
			if err != nil {
				return nil, &mcpRPCError{Code: -32002, Message: err.Error()}
			}
			mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(relPath)))
			if mimeType == "" {
				if strings.EqualFold(body.Encoding, "base64") {
					mimeType = "application/octet-stream"
				} else {
					mimeType = "text/plain"
				}
			}
			item := map[string]any{
				"uri":      rawURI,
				"mimeType": mimeType,
			}
			if strings.EqualFold(body.Encoding, "base64") && body.Content != "" {
				item["blob"] = body.Content
			} else if body.Text != "" {
				item["text"] = body.Text
			} else {
				item["text"] = body.Content
			}
			return map[string]any{"contents": []map[string]any{item}}, nil

		default:
			return nil, &mcpRPCError{Code: -32002, Message: "resource not found"}
		}

	default:
		return nil, &mcpRPCError{Code: -32002, Message: "resource not found"}
	}
}

func (h *mcpHTTP) listPrompts() (any, *mcpRPCError) {
	prompts := []map[string]any{
		{
			"name":        "create_coding_task",
			"description": "在指定项目目录创建并推进一个 MacLaw 编码任务的标准工作流提示词",
			"arguments": []map[string]any{
				{"name": "project_path", "description": "项目工作目录绝对路径", "required": true},
				{"name": "goal", "description": "本次需要完成的开发或修复目标", "required": true},
				{"name": "mode", "description": "可选任务模式（如 coding 或 chat）", "required": false},
			},
		},
		{
			"name":        "diagnose_task_failure",
			"description": "读取任务状态与执行日志，定位失败根因并给出修复建议",
			"arguments": []map[string]any{
				{"name": "project_path", "description": "任务对应的项目工作目录路径", "required": true},
				{"name": "run_id", "description": "可选执行轮次 ID", "required": false},
			},
		},
		{
			"name":        "review_task_artifacts",
			"description": "列出并审查指定任务工作目录中的变更与产物，检查遗漏与风险",
			"arguments": []map[string]any{
				{"name": "project_path", "description": "任务对应的项目工作目录路径", "required": true},
			},
		},
	}
	return map[string]any{"prompts": prompts}, nil
}

func (h *mcpHTTP) getPrompt(params json.RawMessage) (any, *mcpRPCError) {
	var req struct {
		Name      string            `json:"name"`
		Arguments map[string]string `json:"arguments"`
	}
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &mcpRPCError{Code: -32602, Message: "invalid params"}
		}
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, &mcpRPCError{Code: -32602, Message: "prompt name is required"}
	}
	arg := func(key string) string {
		if req.Arguments == nil {
			return ""
		}
		return strings.TrimSpace(req.Arguments[key])
	}

	switch name {
	case "create_coding_task":
		projectPath := arg("project_path")
		goal := arg("goal")
		mode := arg("mode")
		if projectPath == "" || goal == "" {
			return nil, &mcpRPCError{Code: -32602, Message: "project_path and goal are required"}
		}
		if mode == "" {
			mode = "coding"
		}
		text := fmt.Sprintf(
			"请使用 MacLaw 的 create_task 工具在工作目录 `%s` 中创建一个 `%s` 任务，目标如下：\n\n%s\n\n创建后跟踪任务状态（get_task / read_log），若需要确认再回报给我。",
			projectPath, mode, goal,
		)
		return map[string]any{
			"description": "创建并跟踪 MacLaw 编码任务",
			"messages": []map[string]any{
				{
					"role":    "user",
					"content": map[string]any{"type": "text", "text": text},
				},
			},
		}, nil

	case "diagnose_task_failure":
		projectPath := arg("project_path")
		runID := arg("run_id")
		if projectPath == "" {
			return nil, &mcpRPCError{Code: -32602, Message: "project_path is required"}
		}
		runNote := ""
		if runID != "" {
			runNote = fmt.Sprintf("（指定 run_id: `%s`）", runID)
		}
		text := fmt.Sprintf(
			"请排查项目 `%s`%s 的任务失败原因：先读取任务状态（get_task 或 maclaw://task 资源）和执行日志（read_log 或 maclaw://task/log 资源），总结失败步骤、根因，并判断是否适合通过 retry_steps 重试或直接修复。",
			projectPath, runNote,
		)
		return map[string]any{
			"description": "排查 MacLaw 任务失败根因",
			"messages": []map[string]any{
				{
					"role":    "user",
					"content": map[string]any{"type": "text", "text": text},
				},
			},
		}, nil

	case "review_task_artifacts":
		projectPath := arg("project_path")
		if projectPath == "" {
			return nil, &mcpRPCError{Code: -32602, Message: "project_path is required"}
		}
		text := fmt.Sprintf(
			"请审查项目 `%s` 的任务产物：先获取产物列表（list_artifacts 或 maclaw://task/artifacts 资源），抽查关键变更文件内容（read_artifact 或 maclaw://task/artifact 资源），指出潜在缺陷、遗漏测试或改进建议。",
			projectPath,
		)
		return map[string]any{
			"description": "审查 MacLaw 任务工作目录产物",
			"messages": []map[string]any{
				{
					"role":    "user",
					"content": map[string]any{"type": "text", "text": text},
				},
			},
		}, nil

	default:
		return nil, &mcpRPCError{Code: -32602, Message: fmt.Sprintf("unknown prompt: %s", name)}
	}
}
