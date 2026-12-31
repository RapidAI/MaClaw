package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
)

// printHelp writes the full usage reference (flags, ACP/MCP interfaces, task
// fields and examples) to w. It is shown when the program is started with no
// arguments, with -h/-help, or with the "help" argument.
func printHelp(w io.Writer, fs *flag.FlagSet) {
	var flags bytes.Buffer
	fs.SetOutput(&flags)
	fs.PrintDefaults()
	fs.SetOutput(io.Discard)
	fmt.Fprintf(w, helpTemplate, version, flags.String())
}

const helpTemplate = `gemini-desktop-acp %s — 通过本机 Gemini 桌面端（Windows / macOS 已登录账号与额度，无需 API Key）执行任务的 stdio 后端

用法：
  gemini-desktop-acp                    直接运行：显示本帮助
  gemini-desktop-acp -h | -help | help  显示本帮助
  gemini-desktop-acp -version           打印版本
  gemini-desktop-acp -doctor            检查 Gemini 桌面端窗口状态后退出
  gemini-desktop-acp [参数]             ACP 模式（stdio NDJSON，供 MaClaw 等 ACP 客户端）
  gemini-desktop-acp -mcp [参数]        MCP 模式（stdio NDJSON，供 bot / 其它 MCP 客户端）

参数：
%s
运行模式与接口：

  ACP 模式（默认，不加 -mcp）：
    标准方法  initialize
              session/new（返回 models：auto/helium/neon/carbon 与 configOptions 的 mode：task/chat）
              session/set_model、session/set_config_option（configId=model 或 mode）
              session/prompt（流式 session/update；内部作为任务执行）
              session/cancel（取消该会话正在执行的任务）
    扩展方法  gemini/task_submit {prompt, mode?, folder?, model?} → 任务快照
              gemini/task_status {taskId}                       → 任务快照
              gemini/task_list   {limit?, status?}              → {tasks, stats}
              gemini/task_wait   {taskId, timeoutMs?}           → {task, timedOut}
              gemini/task_cancel {taskId}                       → 任务快照（幂等）
              gemini/desktop_status {}                          → 桌面端状态 + 队列统计
              gemini/desktop_stop {}                            → 停止桌面端当前生成 {stopped}
              gemini/desktop_new_chat {}                        → 新建空白 Gemini 对话 {newChat}

  MCP 模式（-mcp）：
    协议方法  initialize、ping、tools/list、tools/call、resources/list、
              resources/templates/list、prompts/list、notifications/cancelled
    工具      gemini_start_task      异步提交任务，立即返回任务快照（含 taskId）
              gemini_task_status     查询任务状态与结果（JSON 快照）
              gemini_task_list       任务列表（最新在前）与队列统计
              gemini_task_wait       等待任务结束（timeoutMs 可设；成功返回回复文本）
              gemini_task_cancel     取消排队/运行中的任务（幂等）
              gemini_prompt          同步提交并等待，成功直接返回回复文本
              gemini_desktop_status  桌面端窗口 UI 状态 + 队列统计
              gemini_desktop_stop    停止桌面端当前生成（点击停止按钮）
              gemini_desktop_new_chat 新建空白 Gemini 对话（串行、有任务或生成中时拒绝）

任务快照字段：
  taskId, status（queued / running / succeeded / failed / cancelled）,
  stage（queued → starting → idle → new_chat → mode → folder → model → composer
         → sent → reply_ready → emitted → 终态）,
  mode, folder, model, promptPreview, createdAt, startedAt, finishedAt,
  elapsedMs, queuePosition（仅排队时）, result, error

示例：
  # 检查 Gemini 桌面端窗口是否可用
  gemini-desktop-acp -doctor
  # ACP 任务模式（指定默认工作目录；MaClaw 的 ACP 提供商即以此方式调用）
  gemini-desktop-acp -mode task -folder D:\workprj\aicoder
  # ACP 对话模式（不连接工作目录）
  gemini-desktop-acp -mode chat
  # MCP 模式（bot / MCP 客户端配置示例）
  {"mcpServers":{"gemini-desktop":{"command":"D:\\path\\gemini-desktop-acp.exe",
   "args":["-mcp","-mode","task","-folder","D:\\workprj\\aicoder"]}}}
  # MCP 工具调用示例
  tools/call gemini_start_task  {"prompt":"总结这个仓库的目录结构","folder":"D:\\workprj\\aicoder"}
  tools/call gemini_task_status {"taskId":"gtask_..."}
  tools/call gemini_task_wait   {"taskId":"gtask_...","timeoutMs":600000}

说明：
  - 任务状态只保存在本进程内存（不落盘），进程退出即丢失；队列容量 64，保留最近 200 条终态任务。
  - 同一个 Gemini 窗口按提交顺序串行执行；跨进程串行：Windows 用命名互斥量 Local\MaClaw.GeminiDesktopACP.Turn，macOS 用临时目录文件 flock，-lock-wait 控制等待上限。
  - 任务取消、超时或发送后异常退出时会自动点击停止按钮；Gemini 被手动停止且未产生回复时任务会尽快失败，不会干等到超时。
  - 任务模式（mode=task）需要工作目录：请求的 folder（ACP 即 session/new 的 cwd）优先，否则用启动参数 -folder；对话模式（mode=chat）不需要。
  - stdout 仅输出协议 NDJSON（ACP 或 MCP），所有日志输出到 stderr；macOS 可设 GEMINI_DESKTOP_ACP_DEBUG=1/2 输出 AX 状态与控件树日志（macOS 需在「系统设置 → 隐私与安全性 → 辅助功能」勾选本程序或启动它的 MaClaw）。
  - 完整文档：cmd/gemini-desktop-acp/README.md
`
