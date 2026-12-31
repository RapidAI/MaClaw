# gemini-desktop-acp

把本机 **Gemini 桌面端**（Windows 的 `Gemini.exe` / macOS 的 `Gemini.app`，使用其已登录账号与额度，不需要 API Key）封装成可供其它程序调用的 stdio 子进程。同一个可执行文件同时支持 **ACP**（默认，供 MaClaw 等 Agent 客户端）和 **MCP**（`-mcp`，供 bot / 其它 MCP 客户端），两者共享同一套内存任务队列：

- 递交的任务进入进程内队列，由**单个** Gemini 窗口按提交顺序**串行**执行（跨进程用 Windows 命名互斥量 `Local\MaClaw.GeminiDesktopACP.Turn` 串行化，`-lock-wait` 控制等待上限）。
- 任务状态**只保存在内存**（不落盘）：按 taskId 查询、列表、等待、取消；最近 200 条终态任务保留，队列容量 64。
- stdout 只输出协议 NDJSON；日志全部走 stderr。进程收到 Ctrl+C / SIGTERM 时会取消进行中的任务并优雅退出。

## 帮助信息

直接运行 `gemini-desktop-acp.exe`（不带任何参数）、`gemini-desktop-acp -h`、`-help` 或 `gemini-desktop-acp help` 都会输出完整帮助：参数列表、ACP/MCP 两种模式的方法与工具、任务快照字段、调用示例和注意事项。程序遇到无法识别的参数或非法参数值时也会在 stderr 提示用 `-h` 查看帮助。

## 启动参数

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-mcp` | false | 以 **MCP** stdio 服务启动；不加则是 **ACP** stdio agent |
| `-mode` | `task` | 默认模式：`task`（连接工作目录）或 `chat`（对话，不需要目录） |
| `-folder` | 空 | 任务模式的默认工作目录；单次请求 / ACP 会话的 cwd 优先 |
| `-model` | 空 | 默认模型：`auto` / `helium` / `neon` / `carbon`；空或 `keep` 保持桌面端当前模型 |
| `-new-chat` | true | 每个任务新建一个 Gemini 对话 |
| `-wait-idle` | 30s | 桌面端正忙时的等待上限 |
| `-turn-timeout` | 5m | 单个任务等待回复的超时 |
| `-minimize-after-turn` | true | 回合前最小化的窗口在回合结束后重新最小化 |
| `-launch` | true | 找不到 Gemini 窗口时尝试启动桌面端 |
| `-gemini-exe` | 空 | 指定 Gemini.exe（默认 `%LOCALAPPDATA%\Google\Gemini\app-*\Gemini.exe`） |
| `-lock-wait` | 10m | 等待其它进程占用 Gemini 窗口的上限 |
| `-doctor` / `-version` | | 检查桌面端窗口并打印 UI 状态 / 打印版本 |

## MCP 模式（`-mcp`）

协议版本协商：`2025-06-18`、`2025-03-26`、`2024-11-05`（其它请求回退为 `2025-06-18`）；能力声明 `tools`；支持 `ping`、`tools/list`、`tools/call`，`resources/list`、`resources/templates/list`、`prompts/list` 返回空列表。每个请求独立处理，长时间等待（`gemini_task_wait` / `gemini_prompt`）不会阻塞 `ping`、状态查询或取消；支持 `notifications/cancelled`（按请求 id 取消挂起的请求：`gemini_task_wait` 被取消只中止等待、任务继续执行，`gemini_prompt` 被取消会同时请求取消对应任务）。

典型客户端配置（以通用 `mcpServers` 为例）：

```json
{
  "mcpServers": {
    "gemini-desktop": {
      "command": "D:\\workprj\\aicoder\\dist\\gemini-desktop-acp.exe",
      "args": ["-mcp", "-mode", "task", "-folder", "D:\\workprj\\aicoder"]
    }
  }
}
```

### 工具

| 工具 | 参数 | 说明 |
| --- | --- | --- |
| `gemini_start_task` | `prompt`（必填）、`mode`、`folder`、`model` | 异步提交任务，立即返回任务快照 JSON（含 `taskId`） |
| `gemini_task_status` | `taskId`（必填） | 返回任务快照 JSON |
| `gemini_task_list` | `limit`（默认 20，最大 100）、`status` | 最新在前的任务列表 + 队列统计 |
| `gemini_task_wait` | `taskId`（必填）、`timeoutMs`（0/省略 = 一直等） | 成功时 text 为 Gemini 回复，structuredContent 为 `{task, timedOut}`；失败/取消 `isError=true`；超时返回 `timedOut=true`（任务仍在继续） |
| `gemini_task_cancel` | `taskId`（必填） | 取消排队或运行中的任务（运行中会点击 Gemini 停止按钮）；对已结束任务幂等 |
| `gemini_prompt` | `prompt`（必填）、`mode`、`folder`、`model`、`timeoutMs`（默认 600000） | 同步提交并等待：成功时 text 就是 Gemini 回复文本，structuredContent 为快照；超时会请求取消并报告 `taskId` |
| `gemini_desktop_status` | 无 | 桌面端窗口 UI 状态（是否找到、是否最小化、是否生成中…）+ 任务队列统计 |
| `gemini_desktop_stop` | 无 | 立即点击停止按钮，中止桌面端当前正在进行的生成；正在执行的任务会尽快以「已停止生成」失败 |
| `gemini_desktop_new_chat` | 无 | 新建空白 Gemini 对话以重置上下文；经跨进程回合锁串行，有任务在跑或桌面端生成中时拒绝 |

工具结果统一为 `{content:[{type:"text",text:"..."}], isError:bool, structuredContent:{...}}`；任务快照文本与 `structuredContent` 内容一致（`gemini_prompt` 成功时 text 为纯回复文本）。未知工具返回 JSON-RPC 错误 `-32602`。

### 任务快照字段

`taskId`（`gtask_` 前缀）、`status`（`queued` / `running` / `succeeded` / `failed` / `cancelled`）、`stage`（进行中的阶段：`queued` → `starting` → `idle` → `new_chat` → `mode` → `folder` → `model` → `composer` → `sent` → `reply_ready` → `emitted`，终态即状态名）、`mode`、`folder`、`model`、`promptPreview`（前 80 字符）、`createdAt` / `startedAt` / `finishedAt`（UTC ISO8601 毫秒）、`elapsedMs`、`queuePosition`（仅 queued）、`result`（成功时的回复）、`error`（失败/取消原因）。

## ACP 模式（默认）

标准方法：`initialize`、`session/new`（返回 `models`：auto/helium/neon/carbon，以及 `configOptions` 中的 `mode`：task/chat）、`session/set_model`、`session/set_config_option`（`configId: "model"` 或 `"mode"`）、`session/prompt`（内部作为任务执行并流式发送 `session/update` 的 `agent_message_chunk`）、`session/cancel`（取消该会话正在执行的任务）。

### ACP 扩展方法（`gemini/*`）

| 方法 | 参数 | 结果 |
| --- | --- | --- |
| `gemini/task_submit` | `{prompt, mode?, folder?, model?}` | 任务快照 |
| `gemini/task_status` | `{taskId}` | 任务快照 |
| `gemini/task_list` | `{limit?, status?}` | `{tasks:[...], stats:{...}}` |
| `gemini/task_wait` | `{taskId, timeoutMs?}` | `{task, timedOut}`（异步处理，不阻塞其它请求） |
| `gemini/task_cancel` | `{taskId}` | 任务快照（幂等） |
| `gemini/desktop_status` | `{}` | `{desktop, tasks, version, mode, folder, model, desktopError?}` |
| `gemini/desktop_stop` | `{}` | `{stopped:bool}`（异步处理，不阻塞其它请求） |
| `gemini/desktop_new_chat` | `{}` | `{newChat:true}`（异步处理；有任务在跑或桌面端生成中时返回错误） |

ACP 的 `session/prompt` 与 `gemini/task_*` 共用同一个任务队列，因此外部程序可以一边通过 ACP 会话发 prompt，一边用扩展方法观察或取消队列中的任务。

## 控制与稳定性细节

- 发送后无论从哪条失败路径退出（取消、超时、发送失败、窗口关闭、状态读取持续失败）都会尝试点击 Gemini 停止按钮，避免共享窗口无人值守地继续生成。
- 观察到桌面端处于生成中之后，如果停止按钮消失却没有出现新的回复（被手动停止或生成中断），任务会在约 5 秒内失败并说明原因，不等到回合超时。
- 状态轮询连续失败超过 30 秒会带着真实错误提前失败；对只读/幂等操作（`status`、`folder_menu`、`reply_text`、`clip_get` 等），sidecar 进程若意外退出会自动重启并重试一次；会改变界面状态的操作绝不自动重放。
- 单个任务的异常 panic 会被捕获并记为任务失败，队列 worker 继续处理后续任务；跨进程互斥量获取期间协程固定在获取它的系统线程上，确保释放一定生效。
- sidecar 首次编译在进程内单飞并使用每进程独立的源文件，避免多进程同时首次运行时互相截断源码；显式切换模型时会验证按钮标签，未确认则收起菜单重试一次，仍未生效返回带期望/当前标签的错误，不会静默沿用旧模型。
- ACP/MCP 控制面方法（`desktop_status` / `desktop_stop` / `desktop_new_chat` 等）中的 panic 会被捕获并转换为协议错误，不会终结长期运行的 stdio 进程；`desktop_new_chat` 会先恢复/抬起被遮挡或最小化的窗口再等待新对话页渲染（原本最小化时结束后恢复最小化），等待其它进程回合锁超时会报告超时而不是取消。
- 关闭服务（stdin 结束或收到终止信号）时会先取消在途请求上下文与任务、再关闭 UIA sidecar，避免已发出的状态查询/新建对话/等待请求把进程收尾拖住；`-doctor` 等一次性运行结束时会显式关闭驱动进程。
- 读取回复后用独立短超时上下文恢复剪贴板：即使回合被取消、超时或发送更新失败也会还原为原内容（原先没有文本时清空剪贴板而不是留下哨兵/回复）；等待界面状态超时时会附带最近一次状态读取错误；sidecar 每次枚举 Gemini 进程后都会释放 Process 句柄。

## 环境要求

- Windows 10/11，已安装并登录 **Gemini for Windows** 桌面端（默认自动查找 `%LOCALAPPDATA%\Google\Gemini\app-*\Gemini.exe`）。
- 首次运行会用系统自带的 .NET Framework `csc.exe` 把内嵌的 UI 自动化 sidecar 编译到 `%LOCALAPPDATA%\maclaw-gemini-desktop-acp\`（可用 `GEMINI_DESKTOP_ACP_CACHE_DIR` 覆盖），之后复用缓存。
- 任务模式（`mode=task`）必须能确定工作目录：单次请求的 `folder` > 启动参数 `-folder`；目录必须存在，否则任务失败并说明原因。对话模式（`mode=chat`）不需要目录。

## macOS（Accessibility API，无 cgo）

macOS 版本通过系统 Accessibility API（CoreFoundation / ApplicationServices，经 `purego` 动态绑定，CGO_ENABLED=0）驱动 **Gemini for macOS** 桌面端，与外层 ACP/MCP 协议、任务队列、跨进程文件锁完全共用。

- **辅助功能授权**：需要在「系统设置 → 隐私与安全性 → 辅助功能」里勾选 `gemini-desktop-acp`（或启动它的 `MaClaw.app`；在终端里直接运行时勾选终端）；未授权时 `-doctor` / 任务会明确报错，首次检查还会触发系统授权提示。
- **应用查找**：默认查找 `/Applications/Gemini.app`，可用 `-gemini-exe` / `GEMINI_DESKTOP_APP` 指定 `.app` 路径；进程已由外部启动时可用 `GEMINI_DESKTOP_PID` 指定 pid（默认通过 `ps` 找名为 Gemini 的主进程，跳过 Helper）。
- **控件识别**：与 Windows 侧同样的 Gemini 网页控件名（中文/English）匹配 AX 属性（AXTitle / AXDescription / AXHelp / AXIdentifier / AXValue）；状态（busy/send/copy 数/输入框/模式开关/文件夹/模型）全部来自 AX 属性与结构。点击优先 AXPress，失败回退 CGEvent 鼠标点击。
- **输入框写入**：优先 `AXValue`，读回不一致时自动降级为「聚焦输入框 → Cmd+A → 剪贴板粘贴 Cmd+V」，并保存/恢复用户原剪贴板。
- **选择文件夹**：添加新文件夹时自动在原生打开面板里发送 `Cmd+Shift+G`、粘贴路径、两次回车确认。
- **调试日志**（全部输出到 stderr，不会打印 prompt/回复正文）：
  - `GEMINI_DESKTOP_ACP_DEBUG=1`：打印候选 pid/窗口、每次状态字段、激活策略与失败摘要；
  - `GEMINI_DESKTOP_ACP_DEBUG=2`：在上面基础上额外 dump 完整 AX 控件树（role/subrole/title/desc/help/value/id/bounds/state；输入框/正文文本只显示长度，不输出正文），用于适配 Gemini 桌面端实际控件名。
  - 建议先跑：`GEMINI_DESKTOP_ACP_DEBUG=2 gemini-desktop-acp -doctor` 观察窗口是否被找到、控件名是否匹配。
