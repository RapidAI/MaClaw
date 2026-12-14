# 远程命令结果分类对照表（P1）

日期：2026-12-14
状态：P1-1（共享分类）、P1-3（防回归）已落地；P1-4（完成判定收紧）已单独立项落地，见 §3；**P1-2（Hub 侧收窄"结果未定"）仍卡在安全评审门上**，见 §4
关联计划：`docs/design/ssh-availability-incident-review-and-improvement-plan-zh.md` §9.1

## 1. 为什么要这张表

桌面端与 Hub 端跑的是**同一个等待实现**（`corelib/remote/ssh_manager.go` 的 `WaitForOutputContext`：期限到时发 Ctrl+C，并把这件事写进捕获到的输出里），但两端读这段输出的方式不同，于是同一个物理事件在两端得到了不同的判定：

| 物理事件 | 桌面端（GUI） | Hub（headless） | 框架设计基线 |
|---|---|---|---|
| 命令根本没写出去（无会话 / 前置校验失败） | 可撤回（`semanticEffectNotStarted` → 工具仍可用） | `host_ssh_session_unavailable` → **结果未定** | — |
| 写入前掉线 | 可撤回（`semanticSSHInPlaceLostBeforeWrite`） | `host_ssh_session_disconnected` → **结果未定** | — |
| 等待期限到期，宿主已发 Ctrl+C 且 prompt 已回收 | **已结算失败**（`trusted_ssh_timeout` → `[system rejected]`） | `host_ssh_timeout` → **结果未定** | "超时/断连 = unknown"（`semantic-tool-routing-design-zh.md:1347`） |
| 中断后 shell 仍忙 / 传输不可用 | 结果未定（`trusted_ssh_outcome_unobserved` → `[system unknown]`） | `host_ssh_outcome_unobserved` → 结果未定 | 同上 |
| **期限到期时 shell prompt 已经回来（未发中断）** | **结果未定**（`trusted_ssh_outcome_unobserved` → `[system unknown]`） | `host_ssh_outcome_unobserved` → 结果未定 | 红线：未发中断的期限到期不得判为已结算 |

三条口径、两套物理依据。**按错误码的名字对齐是危险的方向**：如果有人把桌面端的超时按名字改成"未知"，或者反过来让 Hub 按名字把"未发出中断的期限到期"当成已结算，都会把一条可能还在远端运行的命令当成可以重跑。

## 2. 共享的判据（P1-1，已落地）

`corelib/remote/ssh_outcome.go` 的 `ClassifySSHWaitOutcome(lines, status, waitErr)` 只回答一个问题：**这条远程命令到底怎么了**。它不决定宿主该拿它怎么办——取消语义仍由各宿主自己掌握。

```go
type SSHCommandOutcome int

const (
    SSHOutcomeUnobserved  SSHCommandOutcome = iota // 没人能证明命令跑没跑（零值：忘了赋值时不能读成"已完成"）
    SSHOutcomeSettled                               // 命令跑完了，结果已知
    SSHOutcomeInterrupted                           // 宿主发了 Ctrl+C，prompt 回来了：命令被停下，结算为失败
)
```

**没有"未开始"这一类**：命令有没有离开宿主，是写命令那一步知道的，等待看不到；一个没人能产出的分类只会成为下一端映射时的陷阱（原来的 `SSHOutcomeNotStarted` 没有任何 producer，两端的 `default` 分支还把它兜底成了成功）。两端各自的"未开始"由调用方在等待之前决定：桌面端 `semanticEffectNotStarted`、Hub 端 `host_ssh_session_unavailable`。

**契约：等待实现是事实的权威**。它每次放弃等待都会在捕获文本的**最后一行**追加一条 notice，所以"没有 notice"意味着等待看到了完成信号。判读顺序：

1. 会话已经退出或报错 → `unobserved`（命令在会话消失前写下去了，跑没跑不可知）。
2. 等待被取消（不是期限到期）→ 取消对命令只字未提，文本原样交回，各宿主保留自己的取消语义。
3. 末行**整行等于** `SSHWaitTimeoutShellBusyNotice`（"中断后 shell 仍未返回"）→ `unobserved`（中断发出去了，但 prompt 没回来，远端可能还在跑）。
4. 末行**整行等于** `SSHWaitTimeoutInterruptedNotice` / `SSHWaitTimeoutInterruptedNoOutputNotice`（"已发送 Ctrl+C 中断"）→ `interrupted`（中断送达、prompt 回收，命令被停下，结算为**失败**）。
5. 末行**整行等于** `SSHWaitDeadlinePromptBackNotice`（"等待期限到达，shell prompt 已返回（未发送中断）"）→ `unobserved`（期限到了但**没有发中断**：命令可能还在远端跑，按红线不得判为已结算）。
6. 其余 → `settled`。

notice 只在**末行**读，而且**整行必须等于**某个 notice 常量才算 notice：等待实现把它追加在最后，远端命令自己打印一句"[maclaw] 命令执行超时"或把 notice 文本嵌在更长的行里，都不能左右分类。

**等待实现的契约是"每次放弃等待都留一条 notice"**。这条契约曾经在一处破过：期限到期时 shell prompt 已经回来了，等待实现既不发中断也不写 notice 就返回——那条路径和"命令跑完了"在外部完全一样，于是"没有 notice"就不再等于"等待看到了完成信号"，红线（未发出中断的期限到期不得判为已结算）在桌面端被违反成"成功"。现在等待实现在这条路径上追加 `SSHWaitDeadlinePromptBackNotice`，分类器据实记为 `unobserved`，两端一致。

两端各自把自己的分类映射成自己的错误码：桌面端 `trustedSSHWaitResult`（`guiapp/semantic_ssh.go`）与 Hub 端 `hostSSHWaitOutcomeCode`（`corelib/agentservice/dynamic_host_ssh.go`）。两端都不再用 `default` 兜底成成功：认不出来的 outcome 一律按"不可观察"记账。Hub 端区分"断连"与"可能还在跑"时看的是**会话状态**，不是"等待有没有失败"——后者对两种事件都为真。Hub 端也不再用 `ctx.Err()` 二次推导"等待放弃了"：那是分类器已经读过的事实，Hub 端自己再推一次就会和等待实现的判断打架（同一个物理事件，桌面端报成功、Hub 端报超时）。Hub 端只保留"等待被调用方取消"这一格的保守口径。

## 3. 红线与防回归（P1-3，已落地）

> **未发出中断的期限到期，不得判为已结算。**

理由：已结算意味着宿主可以递出下一条命令；如果上一条其实还在远端跑，这就是一次重复执行。

落地方式：

- `corelib/remote/ssh_outcome_test.go`：逐个物理事件断言分类；负向断言——shell 仍忙、会话已结束**不得**读成已结算；另有一条断言"命令自己打印了 notice 文本"不得左右分类。
- `corelib/agentservice/dynamic_host_ssh_outcome_test.go`：Hub 端的映射钉住"两条都按未知记账"（授权消费掉、不邀请重试），直到 P1-2 放行；并钉住"认不出来的 outcome 不是成功"。
- `guiapp/semantic_ssh_outcome_taxonomy_test.go`：桌面端的映射钉住"已中断 = 已结算失败"、"不可观察 = 结果未定"，并检查两者在模型看到的文字里分开（`[system rejected]` vs `[system unknown]`）；另有一条断言"认证失败不得把结果未定收窄成已结算"。

### 完成判定收紧（本轮单独立项落地）与仍然存在的残留

本轮把"命令已结束"的判定从旧判据（末字符 `$ # > %`，且前缀含 `@ : ~` 任一）收紧为**结构规则**：

- 前缀含 `user@host` 形态的 `@`；
- 前缀含家目录形态的 `~`；
- 前缀是绝对路径（以 `/` 开头）且 prompt 字符是 `#` 或 `$`；
- 整行只有单个 `$` / `#` / `%`。

裸 `>` 仍然是 bash PS2 续行提示符，不算完成信号。收紧后 `build: 50%`、`price: 100$`、`progress: 42%` 这类**命令自己的输出**不再被读成"命令已完成"（旧判据下它们都通过，因为前缀含 `:`）。

判据随会话自感知：本会话在登录横幅里展示过带结构的 prompt，就走结构规则；**从未展示过的会话保留旧的宽松判据**（`looksLikeLooseShellPrompt`），避免非标准 prompt（如 `sh:/tmp$`）被读成"命令还没结束"。写过命令之后不再从输出里学 prompt 形态（`markCommandWritten` / `learnStructuredPromptLocked`）。

用例：`corelib/remote/ssh_prompt_structure_test.go`——结构规则的真假样例、兜底规则、会话自感知切换、"命令输出不得被学成会话 prompt"、以及端到端的完成信号。

**仍然存在的残留（按事实登记）**：

1. **刻意模仿本会话 prompt 形状的输出仍无法区分。** 命令若自己打印 `root@server:~#`，结构规则照样放行——判定只能看形状，看不到意图。
2. **从未展示过结构化 prompt 的会话仍用宽松判据**，该会话里 `build: 50%` 之类的输出仍可能被读成完成。
3. **命令的末行若整行等于某个 notice 常量，仍能左右分类。** 精确匹配挡住了"文本里提到 notice"这一绝大多数情况，但"逐字打印出同一条 notice"仍与等待实现自己写的无法区分。notice 是宿主与远端共用的约定文本，远端照抄是可能的——这是设计上的残留，不是实现漏洞。
4. 判定只看最后一行与未完成的半行；命令输出中间出现的 prompt 形状行不参与判定（与旧行为一致）。

### 已关闭：红线在桌面端曾被违反成"成功"（2026-12-14 第二轮评审）

原第 3 条残留写的是：红线"未发出中断的期限到期不得判为已结算"在**结构上**仍留有一格——期限到期时 shell prompt 已经回来了，等待实现既不发中断也不写 notice 就直接返回，分类器据此判"其余 → settled"。**第二轮独立评审实测复现了这条路径，并发现它在桌面端不是"判为已结算"，而是判为"成功"**：`guiapp/semantic_ssh.go` 的 `trustedSSHWaitResult` 走 `SSHOutcomeSettled` 分支，把输出原样交给模型；同一物理事件在 Hub 端却因为调用点多推了一次 `ctx.Err()` 被报成 `host_ssh_timeout`（结果未定）——**两端判定不一致，且与等待实现自己的注释（"the command finished; do not interrupt it and do not report a timeout"）矛盾**。

修法（等待实现自己记下退出理由，两端都只信分类器）：

1. 等待实现新增 `SSHWaitDeadlinePromptBackNotice`；期限到期且 prompt 已经回来时（`ssh_manager.go` 的 `finishDeadline` 与循环的期限分支），它把这条 notice 追加到捕获文本末行——**"每次放弃等待都留一条 notice"这条契约从此字面成立**。
2. 分类器新增这一格 → `unobserved`。按红线，"未发出中断的期限到期"不得判为已结算：命令可能还在远端跑。
3. Hub 端不再用 `ctx.Err()` 二次推导"等待放弃了"，只保留"等待被调用方取消"这一格的保守口径——分类器已经读过那份证据，自己再推一次就会与等待实现的判断打架。
4. 分类器读 notice 改为**末行整行等于**某个 notice 常量才算（此前是"末行包含"）：远端命令把 notice 文本印在更长的行里（`grep` 结果、日志尾巴）不再能左右分类。

**对已结算集合的影响：桌面端变窄，Hub 端不变。** 桌面端在"期限到期 + 未发中断"这一格从"成功"改判"结果未定"（`[system unknown]`），Hub 端维持"结果未定"。变窄的方向是保守的：它不可能让一条可能还在远端跑的命令被当成已完成。

**代价（如实登记）**：命令在期限前**不足一个稳定窗口**内结束时，等待实现来不及确认输出已稳定就撞上期限，桌面端现在报"结果未定"而不是返回输出。窗口约 600ms（两轮 300ms 轮询）。落在窗口里的命令本来就在超时边缘；换来的是这条路径不再被当成"已结算成功"。命令在期限前正常结束的路径（等待实现确认了输出稳定）照旧判为 `settled`，桌面端照旧返回输出。

**Hub 端错误码的诊断含义**："shell 仍忙 / 传输不可用"这一格的码由 `host_ssh_timeout` 改为 `host_ssh_outcome_unobserved`（与本表 §1 一致）。两个码都在"结果未定"名单里，**授权消费与"不邀请重试"的行为完全不变**；改的只是"运维读到这个码时能不能分辨是会话断了还是 shell 没回来"。

### 收紧是否引入回归：三树对照（2026-12-14 合并前实测）

对 `guiapp` 宽集群（`TestSemantic|TestIMSemantic|TestDirectory|TestPetition|TestToolsSearch|TestRetired`）在本分支最终状态、回退本轮全部改动后的原始树、以及干净检出的 `origin/main` 三棵树上各跑一遍，失败清单**逐项完全相同**（26 项）——本轮改动零新增失败。

那 26 项是 main 上既有的整簇顺序依赖问题：同一批用例单独跑会红，整簇跑时记账状态在用例之间互相污染。与本轮的分类收紧、完成判定收紧、凭据脱敏、退休事实记账都无关，因此未做改动。

其中与本轮最相关的两项（`TestSemanticFailedRetiredToolDenialDoesNotClaimSuccess` "已用尽家族必须继续拒绝"、`TestSemanticCodingRepeatStopsAtTheDeclaredBudget` "预算用尽后能力必须离开表面"）在 `origin/main` 上同样失败，可据此排除本轮 P2 退休记账引入的可能。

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
