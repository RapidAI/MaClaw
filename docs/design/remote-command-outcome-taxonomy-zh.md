# 远程命令结果分类对照表（P1）

日期：2026-12-14
状态：P1-1（共享分类）与 P1-3（防回归）已落地；**P1-2（Hub 侧收窄"结果未定"）仍卡在安全评审门上**，见 §4
关联计划：`docs/design/ssh-availability-incident-review-and-improvement-plan-zh.md` §9.1

## 1. 为什么要这张表

桌面端与 Hub 端跑的是**同一个等待实现**（`corelib/remote/ssh_manager.go` 的 `WaitForOutputContext`：期限到时发 Ctrl+C，并把这件事写进捕获到的输出里），但两端读这段输出的方式不同，于是同一个物理事件在两端得到了不同的判定：

| 物理事件 | 桌面端（GUI） | Hub（headless） | 框架设计基线 |
|---|---|---|---|
| 命令根本没写出去（无会话 / 前置校验失败） | 可撤回（`semanticEffectNotStarted` → 工具仍可用） | `host_ssh_session_unavailable` → **结果未定** | — |
| 写入前掉线 | 可撤回（`semanticSSHInPlaceLostBeforeWrite`） | `host_ssh_session_disconnected` → **结果未定** | — |
| 等待期限到期，宿主已发 Ctrl+C 且 prompt 已回收 | **已结算失败**（`trusted_ssh_timeout` → `[system rejected]`） | `host_ssh_timeout` → **结果未定** | "超时/断连 = unknown"（`semantic-tool-routing-design-zh.md:1347`） |
| 中断后 shell 仍忙 / 传输不可用 | 结果未定（`trusted_ssh_outcome_unobserved` → `[system unknown]`） | `host_ssh_outcome_unobserved` → 结果未定 | 同上 |

三条口径、两套物理依据。**按错误码的名字对齐是危险的方向**：如果有人把桌面端的超时按名字改成"未知"，或者反过来让 Hub 按名字把"未发出中断的期限到期"当成已结算，都会把一条可能还在远端运行的命令当成可以重跑。

## 2. 共享的判据（P1-1，已落地）

`corelib/remote/ssh_outcome.go` 的 `ClassifySSHWaitOutcome(lines, status, waitErr)` 只回答一个问题：**这条远程命令到底怎么了**。它不决定宿主该拿它怎么办——取消语义仍由各宿主自己掌握。

```go
type SSHCommandOutcome int

const (
    SSHOutcomeSettled    SSHCommandOutcome = iota // 命令跑完了，结果已知
    SSHOutcomeNotStarted                         // 命令根本没离开宿主
    SSHOutcomeInterrupted                        // 宿主发了 Ctrl+C，prompt 回来了：命令被停下，结算为失败
    SSHOutcomeUnobserved                          // 没人能证明命令跑没跑
)
```

判读顺序（与等待实现回传的事实一一对应）：

1. 会话已经退出或报错 → `unobserved`（命令在会话消失前写下去了，跑没跑不可知）。
2. 输出里带 `SSHWaitTimeoutShellBusyNotice`（"中断后 shell 仍未返回"）→ `unobserved`（中断发出去了，但 prompt 没回来，远端可能还在跑）。
3. 输出里带 `SSHWaitTimeoutNotice`（"命令执行超时"）→ `interrupted`（中断送达、prompt 回收，命令被停下，结算为**失败**）。
4. 期限到期且没有任何证据 → `interrupted`（等待实现发中断前就放弃了，命令被停下但没有留下尾巴）。
5. 其余 → `settled`。

两端各自把自己的分类映射成自己的错误码：桌面端 `trustedSSHWaitResult`（`guiapp/semantic_ssh.go`）与 Hub 端 `hostSSHWaitOutcomeCode`（`corelib/agentservice/dynamic_host_ssh.go`）。

## 3. 红线与防回归（P1-3，已落地）

> **未发出中断的期限到期，不得判为已结算。**

理由：已结算意味着宿主可以递出下一条命令；如果上一条其实还在远端跑，这就是一次重复执行。

落地方式：

- `corelib/remote/ssh_outcome_test.go`：四个物理事件逐个断言分类；另有一条负向断言——shell 仍忙、会话已结束两种情况**不得**读成已结算。
- `corelib/agentservice/dynamic_host_ssh_outcome_test.go`：Hub 端的映射钉住"两条都按未知记账"（授权消费掉、不邀请重试），直到 P1-2 放行。
- `guiapp/semantic_ssh_outcome_taxonomy_test.go`：桌面端的映射钉住"已中断 = 已结算失败"、"不可观察 = 结果未定"，并检查两者在模型看到的文字里分开（`[system rejected]` vs `[system unknown]`）。

## 4. P1-2：Hub 侧收窄"结果未定"（**待安全评审**）

### 要改什么

`corelib/agentservice/dynamic_host_ssh.go` 的 `hostSSHWaitOutcomeCode`：

```go
case remote.SSHOutcomeInterrupted:
    // 放行后改为：
    return "host_ssh_interrupted"   // 已结算失败：中断送达、prompt 已回收
```

并把 `host_ssh_interrupted` 从 `dynamicHostObservedExternalUnknown` 的名单里移出（它是已结算的失败，不是未知），同时把 `host_ssh_session_unavailable` 与写入前的 `host_ssh_session_disconnected` 改回"未开始"（可撤回）。

### 论证

**放宽的唯一依据是宿主自己产生的中断证据**：共享分类能区分"中断送达且 prompt 回收"与"中断未送达 / prompt 未回收"，两者的物理事实不同。Hub 端之所以今天一律判未知，是因为它先判期限到期就把 notice 丢掉了——证据本来就在它手里。

**边界**：只放宽"已发中断且 prompt 回收"这一种。shell 仍忙、传输不可用、期限到期而无证据，一律保持未知。

**收益**：Hub 端的一次超时不再白烧授权，也不再对模型说"没人能证明命令没在跑"——命令已经被 Ctrl+C 停下并交还了 prompt，那是**已结算的失败**。

**代价**：Hub 端在这种情况下允许模型发下一条命令。已结算失败的语义本来就是"可以再试"，与桌面端今天的行为一致。

### 验收标准（放行后）

1. `host_ssh_interrupted` 是已结算失败，Hub 端的下一次调用不被"结果未定"拦住。
2. `host_ssh_session_unavailable` / 写入前的 `host_ssh_session_disconnected` 不再计入未知（可撤回）。
3. 负向断言保持红："未发出中断的期限到期"判为已结算 → 测试必须失败。
4. `corelib/agentservice`、`guiapp` 两个包的既有契约保持绿。

### 未决

评审需要一名安全评审人签字（责任占位）。**在签字之前，本项不动**：Hub 端保持今天的保守口径。

## 5. 与 §8 的关系

设计文档 §8.5 曾写"ssh 的超时/掉线一律判未知"。按本表的物理事实，那句话只对"不可观察"的一半成立：桌面端的超时是**已结算失败**（宿主已发 Ctrl+C 并收回 prompt），只有"中断后 shell 仍忙 / 传输不可用 / 掉线"才是结果未定。§8.5 已按事实改写。
