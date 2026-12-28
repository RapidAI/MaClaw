# MaClaw 插件编写说明

这份说明给人和外部工具阅读。它不需要登录，也不包含密钥。Hub 与桌面读的是同一份正文。地址是 `{HubURL}/docs/maclaw_plugin`。

插件是一个独立的 Go module。桌面在本机把源码编译成 sidecar 进程。不要把插件链接进 MaClaw.exe，也不要使用 Go 的 `plugin.Open`。

## 目录

在任务记录的 `working_dir` 里开发。这个目录必须是绝对路径，并且不能是 `data/tasks/<id>`，也不能是 `taskDir/workspace`。

一个插件目录至少包含：

```
go.mod
plugin.yaml
main.go
```

`go.mod` 声明本插件的 module，并 `require github.com/RapidAI/maclaw-plugin-sdk v0.0.0`。不要自己写 `replace`。宿主编译时会把 SDK 换成本机嵌入的那一份。

源码 zip 里要有 `go.mod`、`plugin.yaml` 和 Go 源码。不要放入 exe，不要放入 `bin/`。

## plugin.yaml

```yaml
manifest_version: 1
name: echo
version: "1.0.0"
description: "Echo a string"
type: go_module
sdk_api: v1
settings_schema:
  - key: prefix
    type: string          # string | number | boolean | select
    title: "Prefix"
    description: "Optional prefix"
    default: ""
  - key: api_token
    type: string
    title: "API Token"
    secret: true
go_module:
  module: example.com/echo
  entry: .
  go: "1.22"
  tool_timeout_sec: 30
  hooks:
    - pre_tool_call
    - post_tool_call
    - tool_result
    - turn_start
    - turn_end
    - session_start
    - session_end
```

`type` 必须是 `go_module`。`go_module.module` 与 `go.mod` 的 module 行一致。`entry` 是 `go build` 的包路径，通常是 `.`。

`settings_schema` 用于在管理页自动生成配置表单。运行时配置保存在本机 SQLite（`data/plugin.db`），与源码哈希解耦；用户修改配置会通过 `config_changed` 实时热推送到运行中的插件，无需重新编译。`secret: true` 字段在管理页自动掩码，不回显原文。

## SDK 与双向 stdio 协议

sidecar 与宿主用一行一个 JSON 的双向 NDJSON stdio 对话，按 `id` 复用。主要方法包括 `list_tools`、`list_commands`、`call_tool`、`cancel_call`、`run_command`、`config_changed`、`health`、`hook_event`、`host_call`、`shutdown` 与 `ui_ready`：

- 入口函数：`plugin.Serve(plugin.Plugin{ Config, Tools, Commands, Hooks, Grants })`
- **工具（`Tools`）**：声明 `Name`、`Description`、`InputSchema`、`Required`、`Call(ctx, args)`。`ctx` 在用户取消调用时自动 cancel；可在执行期间调用 `plugin.ReportProgress(ctx, text, percent)` 推送实时进度。
- **人类斜杠命令（`Commands`）**：声明 `Name`、`Description`、`InputHint`、`Run(ctx, inv)`。用户在聊天框输入 `/<name>` 或 `/<plugin>:<name>` 时直接执行，不消耗 LLM 回合；宿主保留命令始终优先。
- **实时配置（`Runtime`）**：通过 `plugin.RuntimeFrom(ctx)` 读取 `DataDir()`、`Setting(key)`、`Settings()`；或注册 `Config.OnConfigChanged` 接收热更新回调。
- **双向宿主服务（`Host`）**：通过 `plugin.HostFrom(ctx)` 调用：
  - `KVGet` / `KVSet` / `KVDelete` / `KVList`：按插件隔离的 SQLite 键值存储（单值 ≤64 KiB，总计 ≤4 MiB）。
  - `Notify(ctx, level, title, text)`：发送非阻塞桌面通知。
  - `SessionInfo(ctx, sessionID)`：读取只读会话/工作区元数据。
  - `InjectContext(ctx, sessionID, text)`：向下一轮会话注入上下文（需要 `session.context` 高级权限，上限 2 KiB）。
- **预览界面（`Config.UI`）**：可选界面只监听 `127.0.0.1:0`，并用 `ui_ready` 上报端口。宿主会通过 `postMessage({ type: "maclaw:theme", theme: "dark"|"light" })` 同步主题，并接受受控回传消息 `{ type: "maclaw:copy"|"maclaw:draft", text }`。

## 基础权限与高级权限

不声明高级权限时，插件可以注册工具与斜杠命令、使用隔离 KV 存储与通知、在宿主已经允许调用之后接收观察者 `hook_event`（支持 `pre_tool_call` / `post_tool_call` / `tool_result` / `turn_start` / `turn_end` / `session_start` / `session_end`，不含参数原文），并可选显示回环预览页。

高级权限要逐项声明，并且只有被授予之后才会被调用：

- `prompt.append`：向系统提示追加一段文字（上限 4 KiB）
- `tool.deny`：在宿主已经允许调用后检查工具名与参数，返回 `plugin.Allow()`、`plugin.Deny(reason)` 或 `plugin.Ask(reason)`（请求宿主向用户确认）
- `tool.rewrite_args`：改写调用参数（宿主复验参数契约与工作区路径禁闭）
- `tool.rewrite_result`：改写模型看见的结果文字，并可附加 `AdditionalContext`（上限 4 KiB）
- `session.context`：会话开头注入短文（上限 2 KiB），并解锁 `host.InjectContext`
- `coding.tools`：让编程回合可以选用这个插件的工具
- `turn.steer`：在回合结束前检查助手输出，可建议续步引导消息（上限 2 KiB）

宿主拒绝的调用不会交给插件。开发期不要假设这些高级权限已经打开。

## 已签名源码包

目录里的插件以已签名源码 zip 分发。桌面校验校验和、签名和批准的高级权限之后，才在本机编译。Hub 与 HubCenter 不编译插件。

本机选择的目录、git 或 zip 走本地安装。那一步会列出声明的权限，由这台电脑上的人确认。目录安装不能代替这次确认。

## 测试

开发期间禁止把插件安装或启用进正在运行的 MaClaw。

测试命令是 GUI 可执行文件旁边的：

```
plugintest -dir <working_dir>
```

`<working_dir>` 是任务记录上的工作目录。`plugintest` 把源码复制到临时目录，编译出一个临时进程，按协议验证工具、斜杠命令、KV 宿主服务、hook 与一次调用，然后结束该进程。也可以在桌面「安装插件」对话框中点击「沙箱测试」验证后再安装。这个进程不登记进正在运行的 MaClaw。不要在插件目录里执行 `go run` 仓库路径。
