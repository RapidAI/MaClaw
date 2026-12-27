package guiapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/memory"
)

// 布宝管理这台电脑上的一切数据。
//
// 布宝以前能管的只有「任务」：派活、查状态、停、删。工作台上还有别的东西
// 也归它管 —— 配置、Skill、MCP、会话、记忆、知识库、排期。图里那一幕正是
// 这个缺口：布宝替用户派了一个跨两台机器的清理任务，任务挂在「事项」下，
// 说明里刻意不点名；用户随后问「完成没」「还没清除?」。这些都发生在布宝
// 管的那些东西上 —— 排期在跑、任务在远端、内容在记忆和知识库里。
//
// 这里的做法**不是**给每一域各造一套新接口，而是把各域**已经存在**的
// 后端能力收进一个统一的面：
//
//   - 目录（BubaoDataCatalog）：布宝知道自己能管什么、能做哪几件事。
//   - 读（BubaoDataRead）：读某一件东西的现状。
//   - 写（BubaoDataWrite）：改某一件东西。
//
// 写入口只认目录里登记过的动作，没登记的一律拒 —— 布宝不能通过这个面
// 调到目录之外的能力。各域的动作落到既有后端方法上（PatchConfigFields、
// InstallSkill、RegisterMCPServer、SaveMemory、KnowledgeSaveText…），
// 不另写一份业务逻辑，也不另造一套「布宝专属的删除」。
//
// 安全门照旧：删除/密钥/部署/花钱这四类动作要人过（目录里的
// RequiresConfirm），布宝替用户省掉的是盯着的功夫，不是安全门。

// BubaoDataAction 是布宝能在一个域里做的一件事。
type BubaoDataAction struct {
	// ID 是动作名（写入口用它分派）。
	ID string `json:"id"`
	// Domain 是这件事归哪个域管。
	Domain string `json:"domain"`
	// Title 是给人看的一句。
	Title string `json:"title"`
	// Summary 是这句话做什么。
	Summary string `json:"summary"`
	// RequiresConfirm 标着这件事要人点头（删除、密钥、部署、花钱）。
	RequiresConfirm bool `json:"requires_confirm"`
	// Destructive 标着这件事会毁掉东西（不可逆）。
	Destructive bool `json:"destructive"`
}

// BubaoDataDomain 是一域数据。
type BubaoDataDomain struct {
	// ID 是域名。
	ID string `json:"id"`
	// Title 是给人看的一句。
	Title string `json:"title"`
	// Summary 是这一域管什么。
	Summary string `json:"summary"`
	// Actions 是这一域里布宝能做的事。
	Actions []BubaoDataAction `json:"actions"`
}

// BubaoDataCatalog 是布宝能管的一切。
//
// 它是**静态**的：目录写在这里，不是现读各域拼出来的 —— 拼出来的话，某域
// 读不出来时目录就少一块，布宝会以为自己管不了那件事。
func BubaoDataCatalog() []BubaoDataDomain {
	return []BubaoDataDomain{
		{
			ID:      "task",
			Title:   "任务",
			Summary: "这台电脑上交待出去的每一件活：名字、说明、跑在哪、用什么模型、停不停、删不删。",
			Actions: []BubaoDataAction{
				{ID: "task.list", Domain: "task", Title: "列出任务", Summary: "读一遍任务清单。"},
				{ID: "task.read", Domain: "task", Title: "读任务", Summary: "读一件活的详情：状态、说明、跑的地点。"},
				{ID: "task.progress", Domain: "task", Title: "查任务进度", Summary: "读一件活做到哪一步了：每步状态、当前在做什么、停在哪、多久没新活动、未结异常；传 targets 可一次查多件（最多 8 件并发取，超出折叠）。"},
				{ID: "task.rename", Domain: "task", Title: "给任务改名", Summary: "换一个显示名；给空名就是恢复自动名。"},
				{ID: "task.edit", Domain: "task", Title: "改任务信息", Summary: "改这件活的说明、工作目录、模型、远端目标。"},
				{ID: "task.retry", Domain: "task", Title: "重试任务", Summary: "任务失败或停下时，让它按上一轮的原因再跑一遍。"},
				{ID: "task.improve", Domain: "task", Title: "改进任务", Summary: "拿用户当初的要求量结果，差在哪就让任务再改一轮。"},
				{ID: "task.command", Domain: "task", Title: "给任务发命令", Summary: "向指定任务发送新指令或补充要求（content 填指令内容；任务空闲时启动新一轮，运行中自动转为插话，暂停态则注入并恢复）。"},
				{ID: "task.steer", Domain: "task", Title: "给运行中任务插话/纠偏", Summary: "向正在运行的任务注入指令（content 填内容；kind 可选 append 补充 / redirect 纠偏改方向 / next_round 下一轮执行 / preempt 紧急抢占）。"},
				{ID: "task.pause", Domain: "task", Title: "暂停任务", Summary: "在步骤边界暂停正在运行的任务，保留当前上下文与 run_id，可随时恢复（content 可选填暂停原因）。"},
				{ID: "task.resume", Domain: "task", Title: "继续/恢复任务", Summary: "恢复已暂停的任务，或让已停止/空闲的任务继续执行（content 可选填补充指令）。"},
				{ID: "task.stop", Domain: "task", Title: "停掉这一轮", Summary: "停掉正在跑的那一轮；任务和产出物都留着。"},
				{ID: "task.delete", Domain: "task", Title: "删除任务", Summary: "删掉这一件活；托管目录连产出物一起没。", RequiresConfirm: true, Destructive: true},
			},
		},
		{
			ID:      "schedule",
			Title:   "排期",
			Summary: "本机调度器里的定时任务：什么时候跑、做什么、停不停、删不删。",
			Actions: []BubaoDataAction{
				{ID: "schedule.list", Domain: "schedule", Title: "列出排期", Summary: "读一遍排期清单。"},
				{ID: "schedule.update", Domain: "schedule", Title: "改排期", Summary: "改钟点、间隔或要做的事。"},
				{ID: "schedule.pause", Domain: "schedule", Title: "暂停排期", Summary: "按住这一条，不再到点起来。"},
				{ID: "schedule.resume", Domain: "schedule", Title: "恢复排期", Summary: "放开这一条，到点照常起来。"},
				{ID: "schedule.delete", Domain: "schedule", Title: "删除排期", Summary: "删掉这一条排期。", RequiresConfirm: true, Destructive: true},
			},
		},
		{
			ID:      "config",
			Title:   "配置",
			Summary: "应用的设置：界面、语言、模型分配、开关等等。",
			Actions: []BubaoDataAction{
				{ID: "config.read", Domain: "config", Title: "读配置", Summary: "读一遍当前设置（密钥只显示有没有配，不显示值）。"},
				{ID: "config.schema", Domain: "config", Title: "读配置字段表", Summary: "列出所有设置字段：类型、所属面板、改不改得、是不是密钥。"},
				{ID: "config.patch", Domain: "config", Title: "改配置", Summary: "按字段改设置；写完会读回来核对，不对就改回去。"},
			},
		},
		{
			ID:      "skill",
			Title:   "Skill",
			Summary: "装着的技能包：装新的、删旧的、看装了什么。",
			Actions: []BubaoDataAction{
				{ID: "skill.list", Domain: "skill", Title: "列出 Skill", Summary: "读一遍装着的技能。"},
				{ID: "skill.install", Domain: "skill", Title: "安装 Skill", Summary: "装一个技能包。"},
				{ID: "skill.delete", Domain: "skill", Title: "删除 Skill", Summary: "删掉一个技能。", RequiresConfirm: true, Destructive: true},
			},
		},
		{
			ID:      "mcp",
			Title:   "MCP",
			Summary: "接进来的 MCP 服务器：本地起一个、或者指向一个远端端点。",
			Actions: []BubaoDataAction{
				{ID: "mcp.list", Domain: "mcp", Title: "列出 MCP", Summary: "读一遍接进来的服务器。"},
				{ID: "mcp.register", Domain: "mcp", Title: "接入 MCP", Summary: "接一个服务器进来（本地命令或远端端点）。"},
				{ID: "mcp.update", Domain: "mcp", Title: "改 MCP", Summary: "改一个服务器的参数。"},
				{ID: "mcp.unregister", Domain: "mcp", Title: "断开 MCP", Summary: "断开一个服务器。", RequiresConfirm: true},
			},
		},
		{
			ID:      "session",
			Title:   "会话",
			Summary: "存下来的对话：翻出来看、改掉某一段、或者删掉整场。",
			Actions: []BubaoDataAction{
				{ID: "session.list", Domain: "session", Title: "列出会话", Summary: "读一遍会话清单。"},
				{ID: "session.read", Domain: "session", Title: "读会话", Summary: "读一场会话的全文。"},
				{ID: "session.search", Domain: "session", Title: "搜会话", Summary: "在存下来的会话里搜。"},
				{ID: "session.delete", Domain: "session", Title: "删除会话", Summary: "删掉一场会话的存档。", RequiresConfirm: true, Destructive: true},
				{ID: "session.history.list", Domain: "session", Title: "列出历史场次", Summary: "读一遍布宝工作台的对话历史场次。"},
				{ID: "session.history.read", Domain: "session", Title: "读历史场次", Summary: "读一场历史场次的全文。"},
				{ID: "session.history.delete", Domain: "session", Title: "删除历史场次", Summary: "删掉一场历史场次的存档。", RequiresConfirm: true, Destructive: true},
			},
		},
		{
			ID:      "memory",
			Title:   "记忆",
			Summary: "这台电脑记得的事：加一条、改一条、删一条。",
			Actions: []BubaoDataAction{
				{ID: "memory.list", Domain: "memory", Title: "列出记忆", Summary: "读一遍记忆。"},
				{ID: "memory.save", Domain: "memory", Title: "加记忆", Summary: "记下一件新的事。"},
				{ID: "memory.update", Domain: "memory", Title: "改记忆", Summary: "改一条已经记着的事。"},
				{ID: "memory.delete", Domain: "memory", Title: "删除记忆", Summary: "删掉一条记忆。", RequiresConfirm: true, Destructive: true},
			},
		},
		{
			ID:      "knowledge",
			Title:   "知识库",
			Summary: "收进来的资料与图片：搜索、搜图、看详情、列出、存文字、存网页、导入文件或图片、改元数据、删一份。",
			Actions: []BubaoDataAction{
				{ID: "knowledge.list", Domain: "knowledge", Title: "列出知识库", Summary: "按条件列出知识库里的资料（可用 query 过滤）。"},
				{ID: "knowledge.search", Domain: "knowledge", Title: "搜索知识库", Summary: "按关键词检索知识库（含本地资料、图片描述与企业知识库）。"},
				{ID: "knowledge.image_search", Domain: "knowledge", Title: "搜索知识库图片", Summary: "按关键词搜索已导入的图片并展示缩略图。"},
				{ID: "knowledge.get", Domain: "knowledge", Title: "查看知识库详情", Summary: "读取指定知识库条目的摘要和内容片段。"},
				{ID: "knowledge.save", Domain: "knowledge", Title: "存进知识库", Summary: "把一段文字存进知识库。"},
				{ID: "knowledge.save_url", Domain: "knowledge", Title: "收藏网页到知识库", Summary: "抓取公开网址的正文存进知识库（content 或 fields.url 填网址）。"},
				{ID: "knowledge.import_file", Domain: "knowledge", Title: "导入文件或图片到知识库", Summary: "把本地文档、图片或目录导入知识库（targets 或 working_dir 填路径）。"},
				{ID: "knowledge.update", Domain: "knowledge", Title: "改知识库条目", Summary: "改一份资料的标题、主题提示或标签。"},
				{ID: "knowledge.delete", Domain: "knowledge", Title: "删除知识库条目", Summary: "删掉一份资料。", RequiresConfirm: true, Destructive: true},
			},
		},
		{
			ID:      "incident",
			Title:   "异常",
			Summary: "布宝经手的异常台账：任务失败、配置没改成、运维动作报错，都记在这里，处理完可以标掉。",
			Actions: []BubaoDataAction{
				{ID: "incident.list", Domain: "incident", Title: "列出异常", Summary: "读一遍异常台账（可按 open / resolved 过滤）。"},
				{ID: "incident.read", Domain: "incident", Title: "读异常", Summary: "读一条异常的细节和出现次数。"},
				{ID: "incident.resolve", Domain: "incident", Title: "处理异常", Summary: "把一条异常标成已处理。"},
			},
		},
	}
}

// BubaoDataCatalog 是布宝能管的一切（绑定入口）。
func (a *App) BubaoDataCatalog() []BubaoDataDomain {
	return BubaoDataCatalog()
}

// bubaoDataAction 找目录里登记过的动作。
//
// 找不到就是没登记 —— 没登记的动作布宝不许调：这是这个面唯一的准入规则。
func bubaoDataAction(id string) (BubaoDataAction, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return BubaoDataAction{}, false
	}
	for _, domain := range BubaoDataCatalog() {
		for _, action := range domain.Actions {
			if action.ID == id {
				return action, true
			}
		}
	}
	return BubaoDataAction{}, false
}

// BubaoDataReadRequest 是读哪一件东西。
type BubaoDataReadRequest struct {
	// Action 是目录里的动作名（task.list / memory.list …）。
	Action string `json:"action"`
	// ID 是读哪一件（任务目录、会话 id、记忆 id …）。
	ID string `json:"id,omitempty"`
	// Query 是搜索词（session.search 用）。
	Query string `json:"query,omitempty"`
	// Category 是分类（memory.list 用）。
	Category string `json:"category,omitempty"`
	// Limit 是读多少条。
	Limit int `json:"limit,omitempty"`
	// Detail 是读多细（task.progress 用）：summary 或 detail。
	Detail string `json:"detail,omitempty"`
	// Targets 是一次查多件（task.progress 用）：最多 8 件，超出折叠。
	Targets []string `json:"targets,omitempty"`
}

// BubaoDataWriteRequest 是改哪一件东西。
type BubaoDataWriteRequest struct {
	// Action 是目录里的动作名。
	Action string `json:"action"`
	// ID 是改哪一件。
	ID string `json:"id,omitempty"`
	// Name 是新名字（task.rename / task.edit 用）。
	Name string `json:"name,omitempty"`
	// Description 是新说明（task.edit 用）。
	Description string `json:"description,omitempty"`
	// WorkingDir 是新工作目录（task.edit 用）。
	WorkingDir string `json:"working_dir,omitempty"`
	// Provider 与 Model 是新模型（task.edit 用）。
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	// SSHHost / SSHUser / SSHPort / SSHWorkDir 是新的远端目标（task.edit 用）。
	SSHHost    string `json:"ssh_host,omitempty"`
	SSHUser    string `json:"ssh_user,omitempty"`
	SSHPort    int    `json:"ssh_port,omitempty"`
	SSHWorkDir string `json:"ssh_work_dir,omitempty"`
	// Content 是新内容（memory.save / memory.update / knowledge.save 用）。
	Content string `json:"content,omitempty"`
	// Tags 是新标签（memory 用）。
	Tags []string `json:"tags,omitempty"`
	// Category 是分类（memory 用）。
	Category string `json:"category,omitempty"`
	// Fields 是要改的字段（config.patch / schedule.update / mcp.update 用）。
	Fields map[string]interface{} `json:"fields,omitempty"`
	// Entry 是 MCP 服务器的登记内容（mcp.register 用）。
	Entry map[string]interface{} `json:"entry,omitempty"`
	// Kind 是哪一类（mcp.register / knowledge.save 用）。
	Kind string `json:"kind,omitempty"`
	// Targets 是批量目标路径或 ID（knowledge.import_file 用）。
	Targets []string `json:"targets,omitempty"`
	// Confirm 是人点过头了没有。
	//
	// 要确认的动作（删除、密钥、部署、花钱）没有这一位就不许做 ——
	// 这一位是**人**给的，布宝自己填不了。
	Confirm bool `json:"confirm,omitempty"`
}

// BubaoDataWriteResult 是一次改动的结果。
type BubaoDataWriteResult struct {
	// Action 是做了哪件事。
	Action string `json:"action"`
	// OK 是做成了。
	OK bool `json:"ok"`
	// Message 是给用户看的一句（做成了说什么、没做成说什么）。
	Message string `json:"message"`
	// Changed 是改动之后的现状（能读回来的都读回来）。
	Changed map[string]interface{} `json:"changed,omitempty"`
}

// BubaoDataRead 读某一件东西。
//
// 读不到就说读不到 —— 布宝不拿一份空清单当「读到了」。
func (a *App) BubaoDataRead(req BubaoDataReadRequest) (map[string]interface{}, error) {
	action, ok := bubaoDataAction(req.Action)
	if !ok {
		return nil, fmt.Errorf("布宝不认识这个动作：%s", strings.TrimSpace(req.Action))
	}
	switch action.ID {
	case "task.list":
		return a.bubaoDataReadTaskList(req.Limit)
	case "task.read":
		return a.bubaoDataReadTask(req.ID)
	case "task.progress":
		return a.bubaoDataReadTaskProgress(req.ID, req.Detail, req.Targets)
	case "schedule.list":
		return a.bubaoDataReadScheduleList()
	case "config.read":
		return a.bubaoDataReadConfigQuery(req.Query)
	case "config.schema":
		return a.bubaoDataReadConfigSchema()
	case "incident.list":
		return a.bubaoDataReadIncidentList(req.Query, req.Limit)
	case "incident.read":
		return a.bubaoDataReadIncident(req.ID)
	case "skill.list":
		return a.bubaoDataReadSkillList()
	case "mcp.list":
		return a.bubaoDataReadMCPList()
	case "session.list":
		return a.bubaoDataReadSessionList(req.Limit)
	case "session.read":
		return a.bubaoDataReadSession(req.ID)
	case "session.search":
		return a.bubaoDataReadSessionSearch(req.Query, req.Limit)
	case "session.history.list":
		return a.bubaoDataReadChatSessionList(req.Limit)
	case "session.history.read":
		return a.bubaoDataReadChatSession(req.ID)
	case "memory.list":
		return a.bubaoDataReadMemory(req.Category, req.Query, req.Limit)
	case "knowledge.list":
		return a.bubaoDataReadKnowledge(req.Query, req.Limit)
	case "knowledge.search":
		return a.bubaoDataSearchKnowledge(req.Query, req.Limit)
	case "knowledge.image_search":
		return a.bubaoDataSearchKnowledgeImages(req.Query, req.Limit)
	case "knowledge.get":
		return a.bubaoDataGetKnowledge(req.ID, req.Limit)
	default:
		return nil, fmt.Errorf("这个动作不能读：%s", action.ID)
	}
}

// BubaoDataWrite 改某一件东西。
//
// 只认目录里登记过的动作；要确认的动作没有确认就不做。
func (a *App) BubaoDataWrite(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	action, ok := bubaoDataAction(req.Action)
	if !ok {
		return BubaoDataWriteResult{Action: req.Action}, fmt.Errorf("布宝不认识这个动作：%s", strings.TrimSpace(req.Action))
	}
	if action.RequiresConfirm && !req.Confirm {
		return BubaoDataWriteResult{
			Action:  action.ID,
			Message: "这一步要你点头：布宝不能自己替你做。",
		}, fmt.Errorf("这个动作需要确认：%s", action.ID)
	}
	// 密钥类配置改动要人确认：config.patch 本身不是危险动作（普通设置直接改），
	// 但碰到密钥键就要过门 —— 这一位同样是**人**给的。
	if !req.Confirm && bubaoDataWriteNeedsSecretConfirm(action.ID, req) {
		return BubaoDataWriteResult{
			Action:  action.ID,
			Message: "这一步要你点头：改动密钥类配置需要你确认。",
		}, fmt.Errorf("这个动作需要确认：%s", action.ID)
	}
	result, err := a.bubaoDataApply(action, req)
	if err != nil {
		return BubaoDataWriteResult{Action: action.ID}, err
	}
	result.Action = action.ID
	if result.Message == "" {
		result.Message = "改好了。"
	}
	result.OK = true
	return result, nil
}

// bubaoDataApply 把动作落到各域**已有**的后端能力上。
//
// 每一处都调用既有方法，不另写一份业务逻辑：布宝动的和用户在面板上动的是
// 同一件事，走的是同一段代码。
func (a *App) bubaoDataApply(action BubaoDataAction, req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	switch action.ID {
	case "task.rename":
		return a.bubaoDataApplyTaskRename(req)
	case "task.edit":
		return a.bubaoDataApplyTaskEdit(req)
	case "task.retry":
		return a.bubaoDataApplyTaskRetry(req)
	case "task.improve":
		return a.bubaoDataApplyTaskImprove(req)
	case "task.command":
		return a.bubaoDataApplyTaskCommand(req)
	case "task.steer":
		return a.bubaoDataApplyTaskSteer(req)
	case "task.pause":
		return a.bubaoDataApplyTaskPause(req)
	case "task.resume":
		return a.bubaoDataApplyTaskResume(req)
	case "task.stop":
		return a.bubaoDataApplyTaskStop(req)
	case "task.delete":
		return a.bubaoDataApplyTaskDelete(req)
	case "schedule.update":
		return a.bubaoDataApplyScheduleUpdate(req)
	case "schedule.pause":
		return a.bubaoDataApplySchedulePause(req, true)
	case "schedule.resume":
		return a.bubaoDataApplySchedulePause(req, false)
	case "schedule.delete":
		return a.bubaoDataApplyScheduleDelete(req)
	case "config.patch":
		return a.bubaoDataApplyConfigPatch(req)
	case "skill.install":
		return a.bubaoDataApplySkillInstall(req)
	case "skill.delete":
		return a.bubaoDataApplySkillDelete(req)
	case "mcp.register":
		return a.bubaoDataApplyMCPRegister(req)
	case "mcp.update":
		return a.bubaoDataApplyMCPUpdate(req)
	case "mcp.unregister":
		return a.bubaoDataApplyMCPUnregister(req)
	case "session.delete":
		return a.bubaoDataApplySessionDelete(req)
	case "session.history.delete":
		return a.bubaoDataApplyChatSessionDelete(req)
	case "memory.save":
		return a.bubaoDataApplyMemorySave(req)
	case "memory.update":
		return a.bubaoDataApplyMemoryUpdate(req)
	case "memory.delete":
		return a.bubaoDataApplyMemoryDelete(req)
	case "knowledge.save":
		return a.bubaoDataApplyKnowledgeSave(req)
	case "knowledge.save_url":
		return a.bubaoDataApplyKnowledgeSaveURL(req)
	case "knowledge.import_file":
		return a.bubaoDataApplyKnowledgeImportFile(req)
	case "knowledge.update":
		return a.bubaoDataApplyKnowledgeUpdate(req)
	case "knowledge.delete":
		return a.bubaoDataApplyKnowledgeDelete(req)
	case "incident.resolve":
		return a.bubaoDataApplyIncidentResolve(req)
	default:
		return BubaoDataWriteResult{}, fmt.Errorf("这个动作没有落到后端：%s", action.ID)
	}
}

// --- 任务 ---

// bubaoDataReadTaskList 读任务清单。
func (a *App) bubaoDataReadTaskList(limit int) (map[string]interface{}, error) {
	if limit <= 0 {
		limit = 200
	}
	rows := a.ListTasks(limit)
	paths := make([]string, 0, len(rows))
	for _, row := range rows {
		paths = append(paths, row.ProjectPath)
	}
	msgCounts := a.bubaoTaskChatMessageCounts(paths)
	items := make([]map[string]interface{}, 0, len(rows))
	for _, row := range rows {
		key := normalizeProjectSessionPath(row.ProjectPath)
		msgCount := msgCounts[key]
		item := map[string]interface{}{
			"id":            row.ProjectPath,
			"name":          row.Name,
			"project_path":  row.ProjectPath,
			"working_dir":   row.WorkingDir,
			"status":        bubaoTaskStatusFromRow(a, key, row),
			"has_output":    row.HasOutput,
			"message_count": msgCount,
			"has_chat":      msgCount > 0,
			"pinned":        row.Pinned,
			"created_at":    row.CreatedAt,
			"last_activity": row.LastActivity,
			"tags":          row.Tags,
		}
		// 状态跟板面同一套口径：用户先信界面那一个。
		//
		// 清单这一行只有 workflow 快照和产出物两个事实，界面的状态词是从
		// 这两样推出来的（taskStatusBucketFor）。这里给的是**事实**，
		// 状态词由读的人按同一把尺子推 —— 两边用同一份事实推，不会打架。
		if row.ActiveWorkflow != nil {
			item["workflow_status"] = row.ActiveWorkflow.Status
			item["workflow_phase"] = row.ActiveWorkflow.Phase
			item["pending_review"] = row.ActiveWorkflow.PendingReview
		}
		items = append(items, item)
	}
	return map[string]interface{}{"items": items, "count": len(items)}, nil
}

// bubaoDataReadTask 读一件活的详情。
//
// 状态走 MCP 任务视图（和 BubaoTaskStatus 同一把尺子）：板面上的「进行中」
// 是前端快照，可能滞后。
func (a *App) bubaoDataReadTask(projectPath string) (map[string]interface{}, error) {
	path := normalizeProjectSessionPath(projectPath)
	if path == "" {
		return nil, errors.New("没有找到这个任务")
	}
	out := map[string]interface{}{"id": path, "project_path": path}
	row := ProjectSearchResult{}
	if rows := a.ListTasks(500); len(rows) > 0 {
		for _, item := range rows {
			if normalizeProjectSessionPath(item.ProjectPath) != path {
				continue
			}
			row = item
			break
		}
	}
	msgCounts := a.bubaoTaskChatMessageCounts([]string{path})
	msgCount := msgCounts[path]
	out["has_output"] = row.HasOutput
	out["message_count"] = msgCount
	out["has_chat"] = msgCount > 0
	out["pinned"] = row.Pinned
	out["created_at"] = row.CreatedAt
	out["last_activity"] = row.LastActivity
	out["tags"] = row.Tags
	// 这件活现在的样子：名字、说明、工作目录、模型、远端目标。
	//
	// 模型和远端目标是从既有后端能力里读回来的（GetTaskLLMChoice /
	// GetRemoteCodingTaskMeta）—— 弹窗里显示的就是真的那几栏，不是空的。
	state := a.bubaoDataTaskState(path, row)
	out["name"] = state.Name
	out["working_dir"] = state.WorkingDir
	out["provider"] = state.Provider
	out["model"] = state.Model
	if state.Description != "" {
		out["description"] = state.Description
	}
	if state.SSHHost != "" {
		out["ssh_host"] = state.SSHHost
		out["ssh_user"] = state.SSHUser
		out["ssh_port"] = state.SSHPort
		out["ssh_work_dir"] = state.SSHWorkDir
	}
	// 状态：权威视图读得到就写读到的，读不到就说读不到。
	if view, known := a.mcpViewFromRegistry(path); known {
		out["status"] = bubaoTaskStateWord(view.Status)
		out["location"] = view.Location
		out["mode"] = view.Mode
		if text := strings.TrimSpace(view.Text); text != "" {
			out["text"] = clipBubaoRunes(text, 1200)
		}
		if errText := strings.TrimSpace(view.Error); errText != "" {
			out["error"] = clipBubaoRunes(errText, 600)
		}
		out["running"] = view.Status == mcpStatusRunning
	} else {
		out["status"] = "unknown"
		out["running"] = false
	}
	return out, nil
}

// bubaoDataApplyTaskRename 改显示名。
//
// 空名＝恢复自动名（后端就是这么定的）。
func (a *App) bubaoDataApplyTaskRename(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	path := normalizeProjectSessionPath(req.ID)
	if path == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这个任务")
	}
	name := a.RenameTask(path, strings.TrimSpace(req.Name))
	if name == "" {
		return BubaoDataWriteResult{}, errors.New("改名没有改成")
	}
	return BubaoDataWriteResult{
		Message: "名字改好了。",
		Changed: map[string]interface{}{"name": name},
	}, nil
}

// bubaoDataApplyTaskStop 停掉这一轮。
func (a *App) bubaoDataApplyTaskStop(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	path := bubaoDataTaskPath(req.ID)
	if path == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这个任务")
	}
	if _, err := a.BubaoStopTask(path); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "这一轮停掉了；任务和产出物都留着。",
		Changed: map[string]interface{}{"status": "已暂停"},
	}, nil
}

// 任务控制动作的测试接缝：默认直连既有后端能力，不另写业务逻辑。
var (
	bubaoDataSendTaskCommandFn = func(a *App, projectPath, command string) (map[string]any, error) {
		return a.BubaoSendTaskCommand(projectPath, command)
	}
	bubaoDataSteerTaskFn = func(a *App, projectPath, text, kind string) (BubaoSteerResult, error) {
		return a.BubaoSteerTaskWithMode(projectPath, text, kind)
	}
	bubaoDataPauseTaskFn = func(a *App, projectPath, reason string, timeoutSec int) (BubaoPauseState, error) {
		return a.BubaoPauseTask(projectPath, reason, timeoutSec)
	}
	bubaoDataResumeTaskFn = func(a *App, projectPath string) (BubaoPauseState, error) {
		return a.BubaoResumeTask(projectPath)
	}
)

// bubaoDataTaskPath 保留 MBot 路径的原始形态，其它路径按规范化项目路径处理。
func bubaoDataTaskPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if _, _, isMbot := parseBubaoMbotPath(trimmed); isMbot {
		return trimmed
	}
	return normalizeProjectSessionPath(trimmed)
}

// bubaoDataApplyTaskCommand 给指定任务发命令（根据运行态自动选择续跑、插话或恢复）。
func (a *App) bubaoDataApplyTaskCommand(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	path := bubaoDataTaskPath(req.ID)
	if path == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这个任务")
	}
	cmd := strings.TrimSpace(req.Content)
	if cmd == "" {
		return BubaoDataWriteResult{}, errors.New("要发给任务的指令是空的")
	}
	// 处于步骤边界暂停态：先注入新指令再恢复，保留同一 run_id 与上下文。
	if bubaoLocalPauseStateForPath(path).Paused {
		_, steerErr := bubaoDataSteerTaskFn(a, path, cmd, req.Kind)
		if steerErr != nil {
			return BubaoDataWriteResult{}, fmt.Errorf("新指令没能注入暂停中的任务：%w", steerErr)
		}
		if _, err := bubaoDataResumeTaskFn(a, path); err != nil {
			return BubaoDataWriteResult{}, fmt.Errorf("指令已注入，但恢复任务失败：%w", err)
		}
		return BubaoDataWriteResult{
			Message: "已把指令注入并恢复该任务继续执行。",
			Changed: map[string]interface{}{"status": "进行中"},
		}, nil
	}
	// 正在运行中：走分级插话通道，避免被 mcpSendCommand 拒绝。
	if view, known := a.mcpViewFromRegistry(path); known && view.Status == mcpStatusRunning {
		res, err := bubaoDataSteerTaskFn(a, path, cmd, req.Kind)
		if err != nil {
			return BubaoDataWriteResult{}, err
		}
		msg := strings.TrimSpace(res.Note)
		if msg == "" {
			msg = "已把指令发给正在运行的任务。"
		}
		return BubaoDataWriteResult{
			Message: msg,
			Changed: map[string]interface{}{"status": "进行中", "steer_kind": res.Kind, "steer_status": res.Status},
		}, nil
	}
	if _, err := bubaoDataSendTaskCommandFn(a, path, cmd); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "已把指令发给这个任务，正在继续执行。",
		Changed: map[string]interface{}{"status": "进行中"},
	}, nil
}

// bubaoDataApplyTaskSteer 给运行中任务分级插话（append / redirect / next_round / preempt）。
func (a *App) bubaoDataApplyTaskSteer(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	path := bubaoDataTaskPath(req.ID)
	if path == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这个任务")
	}
	content := strings.TrimSpace(req.Content)
	if content == "" {
		return BubaoDataWriteResult{}, errors.New("插话内容是空的")
	}
	kind := normalizeBubaoSteerKind(req.Kind)
	res, err := bubaoDataSteerTaskFn(a, path, content, kind)
	if err != nil {
		if errors.Is(err, errBubaoSteerNotRunning) && kind != BubaoSteerKindNextRound {
			if _, sendErr := bubaoDataSendTaskCommandFn(a, path, content); sendErr == nil {
				return BubaoDataWriteResult{
					Message: "这件任务当前没在跑，已直接作为新一轮指令发送执行。",
					Changed: map[string]interface{}{"status": "进行中"},
				}, nil
			}
		}
		return BubaoDataWriteResult{}, err
	}
	msg := strings.TrimSpace(res.Note)
	if msg == "" {
		msg = "已把调整指令发给这个任务。"
	}
	return BubaoDataWriteResult{
		Message: msg,
		Changed: map[string]interface{}{"status": "进行中", "steer_kind": res.Kind, "steer_status": res.Status},
	}, nil
}

// bubaoDataApplyTaskPause 在步骤边界暂停正在运行的任务。
func (a *App) bubaoDataApplyTaskPause(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	path := bubaoDataTaskPath(req.ID)
	if path == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这个任务")
	}
	reason := strings.TrimSpace(req.Content)
	if reason == "" {
		reason = "用户暂停"
	}
	st, err := bubaoDataPauseTaskFn(a, path, reason, 0)
	if err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "已暂停这件任务，保留当前上下文，随时可以继续。",
		Changed: map[string]interface{}{"status": "已暂停", "paused": st.Paused, "held": st.Held},
	}, nil
}

// bubaoDataApplyTaskResume 恢复已暂停的任务，或让已停止/空闲的任务继续执行。
func (a *App) bubaoDataApplyTaskResume(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	path := bubaoDataTaskPath(req.ID)
	if path == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这个任务")
	}
	extra := strings.TrimSpace(req.Content)
	// 若当前处于暂停门或 MBot 任务，先尝试原地恢复同一 run_id。
	_, _, isMbot := parseBubaoMbotPath(path)
	if isMbot || bubaoLocalPauseStateForPath(path).Paused {
		steerInjected := false
		steerNote := ""
		if extra != "" && !isMbot {
			if _, steerErr := bubaoDataSteerTaskFn(a, path, extra, BubaoSteerKindAppend); steerErr != nil {
				steerNote = "（但补充指令未能注入：" + steerErr.Error() + "）"
			} else {
				steerInjected = true
			}
		}
		st, err := bubaoDataResumeTaskFn(a, path)
		if err == nil {
			return BubaoDataWriteResult{
				Message: "任务已恢复继续执行。" + steerNote,
				Changed: map[string]interface{}{"status": "进行中", "outcome": st.Outcome},
			}, nil
		}
		if isMbot {
			return BubaoDataWriteResult{}, err
		}
		if steerInjected {
			return BubaoDataWriteResult{}, fmt.Errorf("补充指令已注入，但恢复任务失败：%w", err)
		}
	}
	// 非暂停态（已停止/已完成/失败/空闲）：直接发续跑指令。
	cmd := extra
	if cmd == "" {
		cmd = "请继续完成刚才的任务"
	}
	if _, err := bubaoDataSendTaskCommandFn(a, path, cmd); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "已让这个任务继续执行。",
		Changed: map[string]interface{}{"status": "进行中"},
	}, nil
}

// bubaoDataApplyTaskDelete 删掉这一件活。
//
// 先停再删：还在跑的那一轮停下来，目录删了它也不会再落盘。
func (a *App) bubaoDataApplyTaskDelete(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	path := normalizeProjectSessionPath(req.ID)
	if path == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这个任务")
	}
	if _, err := a.BubaoStopTask(path); err != nil {
		// 不是 MCP 任务：没有 MCP 轮次可停，删除照做。
	}
	if err := a.DeleteTask(path); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "删掉了。",
		Changed: map[string]interface{}{"status": "已取消"},
	}, nil
}

// --- 排期 ---

func (a *App) bubaoDataReadScheduleList() (map[string]interface{}, error) {
	tasks := a.ListScheduledTasks()
	items := make([]map[string]interface{}, 0, len(tasks))
	for _, task := range tasks {
		items = append(items, map[string]interface{}{
			"id":               task.ID,
			"name":             task.Name,
			"action":           task.Action,
			"hour":             task.Hour,
			"minute":           task.Minute,
			"day_of_week":      task.DayOfWeek,
			"day_of_month":     task.DayOfMonth,
			"interval_minutes": task.IntervalMinutes,
			"start_date":       task.StartDate,
			"end_date":         task.EndDate,
			"task_type":        task.TaskType,
			"status":           task.Status,
			"next_run_at":      task.NextRunAt,
			"last_run_at":      task.LastRunAt,
			"run_count":        task.RunCount,
		})
	}
	return map[string]interface{}{"items": items, "count": len(items)}, nil
}

func (a *App) bubaoDataApplyScheduleUpdate(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这一条排期")
	}
	fields := req.Fields
	if len(fields) == 0 {
		return BubaoDataWriteResult{}, errors.New("没有要改的内容")
	}
	if err := a.UpdateScheduledTask(id, fields); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "排期改好了。",
		Changed: map[string]interface{}{"id": id},
	}, nil
}

func (a *App) bubaoDataApplySchedulePause(req BubaoDataWriteRequest, pause bool) (BubaoDataWriteResult, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这一条排期")
	}
	var err error
	if pause {
		err = a.PauseScheduledTask(id)
	} else {
		err = a.ResumeScheduledTask(id)
	}
	if err != nil {
		return BubaoDataWriteResult{}, err
	}
	message := "排期恢复好了。"
	status := "active"
	if pause {
		message = "排期按住了。"
		status = "paused"
	}
	return BubaoDataWriteResult{
		Message: message,
		Changed: map[string]interface{}{"id": id, "status": status},
	}, nil
}

func (a *App) bubaoDataApplyScheduleDelete(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这一条排期")
	}
	if err := a.DeleteScheduledTask(id); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "排期删掉了。",
		Changed: map[string]interface{}{"id": id},
	}, nil
}

// --- 配置 ---

func (a *App) bubaoDataReadConfig() (map[string]interface{}, error) {
	return a.bubaoDataReadConfigQuery("")
}

// bubaoDataReadConfigQuery 读配置；query 非空时只留顶层键名包含这些词的项
// （逗号或空白分隔），免得把整份 200 多项的设置一次灌给模型。
//
// 密钥类字段一律脱敏：读得到「配没配」，读不到密钥本身。
func (a *App) bubaoDataReadConfigQuery(query string) (map[string]interface{}, error) {
	cfg, err := a.LoadConfigForUI()
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	out := map[string]interface{}{}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	bubaoDataRedactConfigMap(out)
	if tokens := bubaoDataQueryTokens(query); len(tokens) > 0 {
		filtered := map[string]interface{}{}
		for key, value := range out {
			lower := strings.ToLower(key)
			for _, token := range tokens {
				if strings.Contains(lower, token) {
					filtered[key] = value
					break
				}
			}
		}
		out = filtered
	}
	return map[string]interface{}{"config": out}, nil
}

// bubaoDataApplyConfigPatch 按字段改设置。
//
// 落到 PatchConfigFields —— 它只认白名单里的键，不在白名单里的键会被拒。
// 布宝不能通过这个面改白名单外的设置。
// bubaoDataApplyConfigPatch 按字段改设置。
//
// 落到 PatchConfigFields，但多走一步：写前快照 → 写后读回逐键核对 → 不对
// 的键改回去 → 记异常台账。布宝不能说「改好了」而面板上没变。
func (a *App) bubaoDataApplyConfigPatch(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	if len(req.Fields) == 0 {
		return BubaoDataWriteResult{}, errors.New("没有要改的配置")
	}
	changed, err := a.bubaoDataConfigPatchVerified(req.Fields)
	if err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "配置改好了。",
		Changed: changed,
	}, nil
}

// --- Skill ---

func (a *App) bubaoDataReadSkillList() (map[string]interface{}, error) {
	skills := a.ListSkillsWithInstallStatus("", "", "")
	items := make([]map[string]interface{}, 0, len(skills))
	for _, skill := range skills {
		items = append(items, map[string]interface{}{
			"name":        skill.Name,
			"description": skill.Description,
			"type":        skill.Type,
			"value":       skill.Value,
			"installed":   skill.Installed,
		})
	}
	return map[string]interface{}{"items": items, "count": len(items)}, nil
}

// bubaoDataApplySkillInstall 装一个技能。
//
// 三个字段各有各的意思（InstallSkill 的签名就是这么定的）：
//
//   - Name 是技能名。
//   - Description 是这个技能是干什么的（**不是**类型）。
//   - Content 是技能包：zip/rar 是包路径，address 是 "包@来源"。
//   - Fields["skill_type"] 是类型：zip / address / knowledge。
//   - Fields["location"] 是装在哪：user / project（不填＝用户级）。
//
// 类型不填时按内容推：路径像包就是 zip，带 @ 就是 address。
func (a *App) bubaoDataApplySkillInstall(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return BubaoDataWriteResult{}, errors.New("技能名不能为空")
	}
	value := strings.TrimSpace(req.Content)
	if value == "" {
		return BubaoDataWriteResult{}, errors.New("技能包不能为空")
	}
	skillType := bubaoDataString(req.Fields, "skill_type")
	if skillType == "" {
		skillType = bubaoSkillTypeForValue(value)
	}
	location := bubaoDataString(req.Fields, "location")
	if location == "" {
		location = "user"
	}
	projectPath := bubaoDataString(req.Fields, "project_path")
	if err := a.InstallSkill(name, req.Description, skillType, value, location, projectPath, ""); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "技能装好了。",
		Changed: map[string]interface{}{"name": name, "type": skillType},
	}, nil
}

// bubaoSkillTypeForValue 从技能包的内容推类型。
//
// zip 是包路径，address 带 @。推不出来时按 zip 走（那是最常见的一种），
// 但让后端去校验 —— 猜错类型会被后端拒，比装错一个好。
func bubaoSkillTypeForValue(value string) string {
	value = strings.TrimSpace(value)
	if strings.Contains(value, "@") {
		return "address"
	}
	return "zip"
}

// bubaoDataApplySkillDelete 删一个技能。
func (a *App) bubaoDataApplySkillDelete(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = strings.TrimSpace(req.ID)
	}
	if name == "" {
		return BubaoDataWriteResult{}, errors.New("技能名不能为空")
	}
	if err := a.DeleteSkill(name, ""); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "技能删掉了。",
		Changed: map[string]interface{}{"name": name},
	}, nil
}

// --- MCP ---

func (a *App) bubaoDataReadMCPList() (map[string]interface{}, error) {
	remote := a.ListMCPServers()
	local := a.ListLocalMCPServers()
	items := make([]map[string]interface{}, 0, len(remote)+len(local))
	for _, server := range remote {
		items = append(items, map[string]interface{}{
			"kind":         "remote",
			"id":           server.ID,
			"name":         server.Name,
			"endpoint_url": server.EndpointURL,
			"auth_type":    server.AuthType,
			"source":       server.Source,
		})
	}
	for _, server := range local {
		items = append(items, map[string]interface{}{
			"kind":     "local",
			"id":       server.ID,
			"name":     server.Name,
			"command":  server.Command,
			"args":     server.Args,
			"disabled": server.Disabled,
		})
	}
	return map[string]interface{}{"items": items, "count": len(items)}, nil
}

// bubaoDataApplyMCPRegister 接一个服务器进来。
func (a *App) bubaoDataApplyMCPRegister(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	entry := req.Entry
	if len(entry) == 0 {
		return BubaoDataWriteResult{}, errors.New("没有要登记的服务器内容")
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = "local"
	}
	if kind == "local" {
		server := corelib.LocalMCPServerEntry{
			ID:        bubaoDataString(entry, "id"),
			Name:      bubaoDataString(entry, "name"),
			Command:   bubaoDataString(entry, "command"),
			Args:      bubaoDataStrings(entry, "args"),
			Env:       bubaoDataStringMap(entry, "env"),
			Disabled:  bubaoDataBool(entry, "disabled"),
			AutoStart: bubaoDataBool(entry, "auto_start"),
			CreatedAt: bubaoDataString(entry, "created_at"),
			Source:    corelib.MCPSourceManual,
		}
		if server.Command == "" {
			return BubaoDataWriteResult{}, errors.New("本地 MCP 要有启动命令")
		}
		if err := a.RegisterLocalMCPServer(server); err != nil {
			return BubaoDataWriteResult{}, err
		}
		return BubaoDataWriteResult{
			Message: "MCP 接进来了。",
			Changed: map[string]interface{}{"id": server.ID, "name": server.Name},
		}, nil
	}
	server := corelib.MCPServerEntry{
		ID:          bubaoDataString(entry, "id"),
		Name:        bubaoDataString(entry, "name"),
		EndpointURL: bubaoDataString(entry, "endpoint_url"),
		AuthType:    bubaoDataString(entry, "auth_type"),
		AuthSecret:  bubaoDataString(entry, "auth_secret"),
		Headers:     bubaoDataStringMap(entry, "headers"),
		CreatedAt:   bubaoDataString(entry, "created_at"),
		// 布宝登记的就是人登记的：标 manual，别让它看起来像市场下发的。
		Source: corelib.MCPSourceManual,
	}
	if server.EndpointURL == "" {
		return BubaoDataWriteResult{}, errors.New("远端 MCP 要有端点地址")
	}
	if err := a.RegisterMCPServer(server); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "MCP 接进来了。",
		Changed: map[string]interface{}{"id": server.ID, "name": server.Name},
	}, nil
}

// bubaoDataApplyMCPUpdate 改一个服务器的参数。
func (a *App) bubaoDataApplyMCPUpdate(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	entry := req.Entry
	if len(entry) == 0 {
		return BubaoDataWriteResult{}, errors.New("没有要改的内容")
	}
	id := bubaoDataString(entry, "id")
	if id == "" {
		id = strings.TrimSpace(req.ID)
	}
	if id == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这个 MCP")
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = "local"
	}
	if kind == "local" {
		server := corelib.LocalMCPServerEntry{
			ID:        id,
			Name:      bubaoDataString(entry, "name"),
			Command:   bubaoDataString(entry, "command"),
			Args:      bubaoDataStrings(entry, "args"),
			Env:       bubaoDataStringMap(entry, "env"),
			Disabled:  bubaoDataBool(entry, "disabled"),
			AutoStart: bubaoDataBool(entry, "auto_start"),
			CreatedAt: bubaoDataString(entry, "created_at"),
		}
		if err := a.UpdateLocalMCPServer(server); err != nil {
			return BubaoDataWriteResult{}, err
		}
		return BubaoDataWriteResult{
			Message: "MCP 改好了。",
			Changed: map[string]interface{}{"id": id},
		}, nil
	}
	server := corelib.MCPServerEntry{
		ID:          id,
		Name:        bubaoDataString(entry, "name"),
		EndpointURL: bubaoDataString(entry, "endpoint_url"),
		AuthType:    bubaoDataString(entry, "auth_type"),
		AuthSecret:  bubaoDataString(entry, "auth_secret"),
		Headers:     bubaoDataStringMap(entry, "headers"),
		CreatedAt:   bubaoDataString(entry, "created_at"),
	}
	if err := a.UpdateMCPServer(server); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "MCP 改好了。",
		Changed: map[string]interface{}{"id": id},
	}, nil
}

// bubaoDataApplyMCPUnregister 断开一个服务器。
func (a *App) bubaoDataApplyMCPUnregister(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这个 MCP")
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "local" {
		if err := a.UnregisterLocalMCPServer(id); err != nil {
			return BubaoDataWriteResult{}, err
		}
		return BubaoDataWriteResult{
			Message: "MCP 断开了。",
			Changed: map[string]interface{}{"id": id},
		}, nil
	}
	if err := a.UnregisterMCPServer(id); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "MCP 断开了。",
		Changed: map[string]interface{}{"id": id},
	}, nil
}

// --- 会话 ---

func (a *App) bubaoDataReadSessionList(limit int) (map[string]interface{}, error) {
	if limit <= 0 {
		limit = 50
	}
	sessions, err := a.ListSessionHistory(limit)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]interface{}, 0, len(sessions))
	for _, item := range sessions {
		items = append(items, map[string]interface{}{
			"id":        item.SessionID,
			"topic":     item.Topic,
			"platform":  item.Platform,
			"timestamp": item.Timestamp,
			"snippet":   item.Snippet,
			"text_len":  item.TextLen,
		})
	}
	return map[string]interface{}{"items": items, "count": len(items)}, nil
}

func (a *App) bubaoDataReadSession(sessionID string) (map[string]interface{}, error) {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return nil, errors.New("没有找到这场会话")
	}
	text, err := a.GetSessionFullText(id)
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{"id": id, "text": text}, nil
}

func (a *App) bubaoDataReadSessionSearch(query string, limit int) (map[string]interface{}, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, errors.New("没有要搜的词")
	}
	if limit <= 0 {
		limit = 20
	}
	results, err := a.SearchSessionHistory(q, limit)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]interface{}, 0, len(results))
	for _, item := range results {
		items = append(items, map[string]interface{}{
			"id":        item.SessionID,
			"topic":     item.Topic,
			"platform":  item.Platform,
			"timestamp": item.Timestamp,
			"snippet":   item.Snippet,
		})
	}
	return map[string]interface{}{"items": items, "count": len(items)}, nil
}

// bubaoDataApplySessionDelete 删掉一场会话的存档。
func (a *App) bubaoDataApplySessionDelete(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这场会话")
	}
	if err := a.DeleteSession(id); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "会话删掉了。",
		Changed: map[string]interface{}{"id": id},
	}, nil
}

// --- 记忆 ---

func (a *App) bubaoDataReadMemory(category, keyword string, limit int) (map[string]interface{}, error) {
	entries := a.ListMemories(category, keyword)
	if limit > 0 && len(entries) > limit {
		entries = entries[:limit]
	}
	items := make([]map[string]interface{}, 0, len(entries))
	for _, entry := range entries {
		items = append(items, map[string]interface{}{
			"id":         entry.ID,
			"content":    entry.Content,
			"title":      entry.Title,
			"category":   string(entry.Category),
			"tags":       entry.Tags,
			"updated_at": entry.UpdatedAt,
		})
	}
	return map[string]interface{}{"items": items, "count": len(items)}, nil
}

func (a *App) bubaoDataApplyMemorySave(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	content := strings.TrimSpace(req.Content)
	if content == "" {
		return BubaoDataWriteResult{}, errors.New("要记的内容是空的")
	}
	if err := a.SaveMemory(content, req.Category, req.Tags); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "记下了。",
		Changed: map[string]interface{}{"content": content},
	}, nil
}

// bubaoDataApplyMemoryUpdate 改一条记忆。
//
// 分类和标签没说的那一半**留着原来的**：后端的记忆更新是整条覆盖（内容、
// 分类、标签一起写），只改内容顺手把分类和标签抹了，是拿没打算改的东西
// 丢了 —— 空的字段＝不改那一项。
func (a *App) bubaoDataApplyMemoryUpdate(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这条记忆")
	}
	content := strings.TrimSpace(req.Content)
	if content == "" {
		return BubaoDataWriteResult{}, errors.New("要改的内容是空的")
	}
	category := strings.TrimSpace(req.Category)
	tags := req.Tags
	if current, found := a.bubaoDataMemoryEntry(id); found {
		if category == "" {
			category = string(current.Category)
		}
		if len(tags) == 0 {
			tags = current.Tags
		}
	}
	if err := a.UpdateMemory(id, content, category, tags); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "记忆改好了。",
		Changed: map[string]interface{}{"id": id, "category": category},
	}, nil
}

// bubaoDataMemoryEntry 按 ID 找一条记忆（列表里翻一下）。
func (a *App) bubaoDataMemoryEntry(id string) (memory.Entry, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return memory.Entry{}, false
	}
	for _, entry := range a.ListMemories("", "") {
		if strings.TrimSpace(entry.ID) == id {
			return entry, true
		}
	}
	return memory.Entry{}, false
}

func (a *App) bubaoDataApplyMemoryDelete(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这条记忆")
	}
	if err := a.DeleteMemory(id); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "记忆删掉了。",
		Changed: map[string]interface{}{"id": id},
	}, nil
}

// --- 知识库 ---

func (a *App) bubaoDataReadKnowledge(query string, limit int) (map[string]interface{}, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	opts := knowledgeListOptionsForBubao()
	opts.Query = strings.TrimSpace(query)
	opts.Limit = limit
	sources, err := a.KnowledgeListSources(opts)
	if err != nil {
		return nil, err
	}
	if len(sources) > limit {
		sources = sources[:limit]
	}
	items := make([]map[string]interface{}, 0, len(sources))
	for _, source := range sources {
		safe := knowledge.ProjectImageSourceForTool(source)
		item := map[string]interface{}{
			"id":         safe.ID,
			"title":      safe.Title,
			"kind":       safe.Kind,
			"uri":        safe.URI,
			"status":     safe.Status,
			"topic_hint": safe.TopicHint,
			"labels":     safe.Labels,
		}
		if !safe.UpdatedAt.IsZero() {
			item["updated_at"] = safe.UpdatedAt.UTC().Format("2006-01-02 15:04")
		}
		items = append(items, item)
	}
	return map[string]interface{}{"items": items, "count": len(items)}, nil
}

func (a *App) bubaoDataSearchKnowledge(query string, limit int) (map[string]interface{}, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("搜索关键词是空的")
	}
	if limit <= 0 {
		limit = 8
	}
	if limit > 20 {
		limit = 20
	}
	results, err := a.KnowledgeSearch(knowledge.SearchOptions{
		Query:       query,
		SearchScope: "all",
		Limit:       limit,
	})
	if err != nil {
		return nil, err
	}
	results = knowledge.ProjectImageSearchResultsForTool(results)
	items := make([]map[string]interface{}, 0, len(results))
	for _, r := range results {
		title := strings.TrimSpace(r.Source.Title)
		if title == "" {
			title = knowledge.FormatSourceLabel(r)
		}
		snippet := strings.TrimSpace(knowledge.BestContentText(r))
		if len([]rune(snippet)) > 500 {
			snippet = string([]rune(snippet)[:500]) + "..."
		}
		item := map[string]interface{}{
			"source_id":   r.Source.ID,
			"title":       title,
			"kind":        r.Source.Kind,
			"result_type": r.ResultType,
			"score":       r.Score,
			"citation":    r.Citation,
			"snippet":     snippet,
		}
		if r.Media != nil && knowledge.IsSafeImageAssetID(r.Media.AssetID) {
			item["media_asset_id"] = r.Media.AssetID
		}
		items = append(items, item)
	}
	return map[string]interface{}{"query": query, "items": items, "count": len(items)}, nil
}

func (a *App) bubaoDataSearchKnowledgeImages(query string, limit int) (map[string]interface{}, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("搜索关键词是空的")
	}
	if limit <= 0 {
		limit = 5
	}
	if limit > 10 {
		limit = 10
	}
	results, err := a.KnowledgeSearchImages(knowledge.ImageSearchOptions{
		SearchOptions: knowledge.SearchOptions{
			Query:       query,
			SearchScope: "all",
			Limit:       limit,
		},
	})
	if err != nil {
		return nil, err
	}
	assetBaseDir := filepath.Join(a.GetDataDir(), "knowledge_assets")
	items := make([]map[string]interface{}, 0, len(results))
	markers := make([]string, 0, len(results))
	for _, r := range results {
		if r.NodeType != knowledge.NodeTypeImage && r.Source.Kind != knowledge.SourceKindImage {
			continue
		}
		title := knowledge.SafeImageDisplayText(r.NodeTitle)
		if title == "" {
			title = knowledge.SafeImageDisplayText(r.Source.Title)
		}
		if title == "" {
			title = "知识库图片"
		}
		desc := strings.TrimSpace(knowledge.BestContentText(r))
		if len([]rune(desc)) > 400 {
			desc = string([]rune(desc)[:400]) + "..."
		}
		assetID := ""
		if r.Media != nil && knowledge.IsSafeImageAssetID(r.Media.AssetID) {
			assetID = r.Media.AssetID
		} else if knowledge.IsSafeImageAssetID(r.Source.ID) {
			assetID = r.Source.ID
		}
		item := map[string]interface{}{
			"source_id":   r.Source.ID,
			"asset_id":    assetID,
			"title":       title,
			"description": desc,
			"citation":    knowledge.FormatImageCitationLabel(r),
			"score":       r.Score,
		}
		if embed := knowledge.EmbedImageThumbForSearchResult(r, assetBaseDir); embed != nil {
			if marker := knowledge.FormatKBImageMarker(embed); marker != "" {
				markers = append(markers, marker)
				item["has_thumbnail"] = true
			}
		}
		items = append(items, item)
	}
	out := map[string]interface{}{"query": query, "items": items, "count": len(items)}
	if len(markers) > 0 {
		out["display_markers"] = markers
	}
	return out, nil
}

func (a *App) bubaoDataGetKnowledge(id string, limit int) (map[string]interface{}, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("没有指定资料 ID")
	}
	if limit <= 0 {
		limit = 8
	}
	if limit > 30 {
		limit = 30
	}
	digest, err := a.KnowledgeSourceDigest(id, 0, 5, 5, 0)
	if err != nil {
		return nil, err
	}
	safe := knowledge.ProjectImageSourceForTool(digest.Source)
	nodes, _ := a.KnowledgePreviewNodesBySource(id, limit)
	nodeItems := make([]map[string]interface{}, 0, len(nodes))
	for _, n := range nodes {
		preview := strings.TrimSpace(n.Text)
		if len([]rune(preview)) > 500 {
			preview = string([]rune(preview)[:500]) + "..."
		}
		entry := map[string]interface{}{
			"id":      n.ID,
			"type":    n.Type,
			"title":   n.Title,
			"page":    n.Page,
			"preview": preview,
		}
		if n.ImageAssetID != "" {
			entry["image_asset_id"] = n.ImageAssetID
		}
		nodeItems = append(nodeItems, entry)
	}
	summary := ""
	for _, card := range digest.Cards {
		if s := strings.TrimSpace(card.Summary); s != "" {
			summary = s
			break
		}
	}
	return map[string]interface{}{
		"id":         safe.ID,
		"title":      safe.Title,
		"kind":       safe.Kind,
		"uri":        safe.URI,
		"status":     safe.Status,
		"topic_hint": safe.TopicHint,
		"labels":     safe.Labels,
		"summary":    summary,
		"topics":     digest.Topics,
		"node_count": digest.NodeCount,
		"card_count": digest.CardCount,
		"fact_count": digest.FactCount,
		"nodes":      nodeItems,
	}, nil
}

// bubaoDataApplyKnowledgeSave 把一段内容存进知识库。
func (a *App) bubaoDataApplyKnowledgeSave(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	content := strings.TrimSpace(req.Content)
	if content == "" {
		return BubaoDataWriteResult{}, errors.New("要存的内容是空的")
	}
	source, err := a.KnowledgeSaveText(knowledgeTextSaveRequestForBubao(
		content,
		req.Name,
		req.Category,
		knowledgeSourceKindForBubaoWithTopLevel(req.Kind, req.Fields),
		req.Tags,
	))
	if err != nil {
		return BubaoDataWriteResult{}, err
	}
	a.triggerKnowledgeCloudSync()
	return BubaoDataWriteResult{
		Message: "存进知识库了。",
		Changed: map[string]interface{}{"id": source.ID, "title": source.Title},
	}, nil
}

// bubaoDataApplyKnowledgeSaveURL 把公开网页存进知识库。
func (a *App) bubaoDataApplyKnowledgeSaveURL(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	rawURL := strings.TrimSpace(req.Content)
	if rawURL == "" {
		rawURL = bubaoDataString(req.Fields, "url")
	}
	if rawURL == "" {
		return BubaoDataWriteResult{}, errors.New("没有提供要收藏的网址")
	}
	labels := append([]string(nil), req.Tags...)
	if len(labels) == 0 {
		labels = bubaoDataStrings(req.Fields, "labels")
	}
	topicHint := strings.TrimSpace(req.Category)
	if topicHint == "" {
		topicHint = strings.TrimSpace(req.Description)
	}
	source, err := a.KnowledgeSaveURL(rawURL, knowledge.SaveScopePersonal, topicHint, "", labels, len(labels) == 0)
	if err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "网页存进知识库了。",
		Changed: map[string]interface{}{"id": source.ID, "title": source.Title, "uri": source.URI},
	}, nil
}

// bubaoDataApplyKnowledgeImportFile 导入本地文件、图片或目录到知识库。
func (a *App) bubaoDataApplyKnowledgeImportFile(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	paths := make([]string, 0, len(req.Targets)+2)
	seen := make(map[string]struct{})
	addPath := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" {
			return
		}
		if _, dup := seen[p]; dup {
			return
		}
		seen[p] = struct{}{}
		paths = append(paths, p)
	}
	for _, t := range req.Targets {
		addPath(t)
	}
	addPath(req.WorkingDir)
	addPath(bubaoDataString(req.Fields, "path"))
	for _, p := range bubaoDataStrings(req.Fields, "paths") {
		addPath(p)
	}
	if len(paths) == 0 {
		addPath(req.Content)
	}
	if len(paths) == 0 {
		return BubaoDataWriteResult{}, errors.New("没有指定要导入的文件或目录路径")
	}
	labels := append([]string(nil), req.Tags...)
	if len(labels) == 0 {
		labels = bubaoDataStrings(req.Fields, "labels")
	}
	topicHint := strings.TrimSpace(req.Category)
	if topicHint == "" {
		topicHint = strings.TrimSpace(req.Description)
	}
	allExts := make([]string, 0, len(knowledge.DefaultIncludeExts)+len(knowledge.ImageIncludeExts))
	allExts = append(allExts, knowledge.DefaultIncludeExts...)
	allExts = append(allExts, knowledge.ImageIncludeExts...)

	var filePaths []string
	var dirPaths []string
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return BubaoDataWriteResult{}, fmt.Errorf("找不到路径：%s", filepath.Base(p))
		}
		if info.IsDir() {
			dirPaths = append(dirPaths, p)
		} else {
			filePaths = append(filePaths, p)
		}
	}

	imported, skipped, dupes, failed := 0, 0, 0, 0
	for _, dir := range dirPaths {
		res, err := a.KnowledgeImportDirectory(knowledge.DirectoryImportRequest{
			RootPath:    dir,
			SaveScope:   knowledge.SaveScopePersonal,
			TopicHint:   topicHint,
			Labels:      labels,
			AutoLabels:  len(labels) == 0,
			Recursive:   true,
			IncludeExts: allExts,
		})
		if err != nil {
			return BubaoDataWriteResult{}, err
		}
		imported += res.ImportedFiles
		skipped += res.SkippedFiles
		dupes += res.DuplicateFiles
		failed += res.FailedFiles
	}
	if len(filePaths) > 0 {
		res, err := a.KnowledgeImportFiles(a.knowledgeContext(), knowledge.DirectoryImportRequest{
			SaveScope:   knowledge.SaveScopePersonal,
			TopicHint:   topicHint,
			Labels:      labels,
			AutoLabels:  len(labels) == 0,
			IncludeExts: allExts,
		}, filePaths)
		if err != nil {
			return BubaoDataWriteResult{}, err
		}
		imported += res.ImportedFiles
		skipped += res.SkippedFiles
		dupes += res.DuplicateFiles
		failed += res.FailedFiles
	}
	if imported > 0 {
		a.triggerKnowledgeCloudSync()
	}
	msg := fmt.Sprintf("导入完成：新增 %d 份", imported)
	if dupes > 0 {
		msg += fmt.Sprintf("，已存在跳过 %d 份", dupes)
	}
	if skipped > 0 {
		msg += fmt.Sprintf("，不支持跳过 %d 份", skipped)
	}
	if failed > 0 {
		msg += fmt.Sprintf("，失败 %d 份", failed)
	}
	msg += "。"
	return BubaoDataWriteResult{
		Message: msg,
		Changed: map[string]interface{}{
			"imported":  imported,
			"duplicate": dupes,
			"skipped":   skipped,
			"failed":    failed,
		},
	}, nil
}

// bubaoDataApplyKnowledgeUpdate 改一份资料的元数据。
func (a *App) bubaoDataApplyKnowledgeUpdate(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这份资料")
	}
	hasTopLevel := strings.TrimSpace(req.Name) != "" || strings.TrimSpace(req.Description) != "" || len(req.Tags) > 0
	if len(req.Fields) == 0 && !hasTopLevel {
		return BubaoDataWriteResult{}, errors.New("没有要改的内容")
	}
	source, err := a.KnowledgeUpdateSourceMetadata(knowledgeSourceUpdateRequestForBubao(id, req))
	if err != nil {
		return BubaoDataWriteResult{}, err
	}
	a.triggerKnowledgeCloudSync()
	return BubaoDataWriteResult{
		Message: "资料改好了。",
		Changed: map[string]interface{}{"id": source.ID, "title": source.Title},
	}, nil
}

// bubaoDataApplyKnowledgeDelete 删一份资料。
func (a *App) bubaoDataApplyKnowledgeDelete(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这份资料")
	}
	if err := a.KnowledgeDeleteSource(id); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "资料删掉了。",
		Changed: map[string]interface{}{"id": id},
	}, nil
}

// --- 小工具 ---

func bubaoDataString(entry map[string]interface{}, key string) string {
	value, ok := entry[key]
	if !ok || value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case float64:
		return strconv.Itoa(int(typed))
	case int:
		return strconv.Itoa(typed)
	case bool:
		if typed {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func bubaoDataStrings(entry map[string]interface{}, key string) []string {
	value, ok := entry[key]
	if !ok || value == nil {
		return nil
	}
	switch typed := value.(type) {
	case []string:
		return typed
	case []interface{}:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

func bubaoDataStringMap(entry map[string]interface{}, key string) map[string]string {
	value, ok := entry[key]
	if !ok || value == nil {
		return nil
	}
	switch typed := value.(type) {
	case map[string]string:
		return typed
	case map[string]interface{}:
		out := make(map[string]string, len(typed))
		for name, item := range typed {
			if text, ok := item.(string); ok {
				out[name] = text
			}
		}
		return out
	default:
		return nil
	}
}

func bubaoDataBool(entry map[string]interface{}, key string) bool {
	value, ok := entry[key]
	if !ok || value == nil {
		return false
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return strings.EqualFold(strings.TrimSpace(typed), "true")
	default:
		return false
	}
}
