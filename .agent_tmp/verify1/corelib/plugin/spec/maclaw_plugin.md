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
go_module:
  module: example.com/echo
  entry: .
  go: "1.22"
```

`type` 必须是 `go_module`。`go_module.module` 与 `go.mod` 的 module 行一致。`entry` 是 `go build` 的包路径，通常是 `.`。

## stdio 协议

sidecar 与宿主用一行一个 JSON 的 stdio 对话，按 `id` 配对。方法有 `list_tools`、`call_tool`、`health`、`hook_event`、`shutdown`。可选界面只监听 `127.0.0.1:0`，并用 `ui_ready` 上报端口。

`list_tools` 返回工具名、说明和输入 schema。`call_tool` 带 `name` 与 `args`，成功时 `ok` 为 true 并带 `text`。`hook_event` 只观察，不带参数正文，也不能改变结果。

## 基础权限与高级权限

不声明高级权限时，插件可以注册工具、在宿主已经允许调用之后接收观察者 `hook_event`，并可选显示回环预览页。

高级权限要逐项声明，并且只有被授予之后才会被调用：

- `prompt.append`：向系统提示追加一段文字
- `tool.deny`：否决一次宿主已经允许的调用
- `tool.rewrite_args`：改写调用参数
- `tool.rewrite_result`：改写模型看见的结果文字
- `session.context`：注入一段短的会话摘录
- `coding.tools`：让编程回合可以选用这个插件的工具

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

`<working_dir>` 是任务记录上的工作目录。`plugintest` 把源码复制到临时目录，编译出一个临时进程，按协议列出工具并调用一次，然后结束该进程。这个进程不登记进正在运行的 MaClaw。不要在插件目录里执行 `go run` 仓库路径。
