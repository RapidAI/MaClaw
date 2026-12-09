# MaClaw Help 不可用 —— 根因诊断报告

诊断时间：2026-12-09 11:20–11:40 (CST)
排查范围：本地 `~/.maclaw` + hub.mypapers.top (SSH 只读排查，未做任何修改/重启)

---

## 一、结论（一句话）

MaClaw Help 的工具面在"提示词/可见工具"与"执行授权"两套命名空间之间错配：
模型被告知并调用的是旧工具名 `knowledge_search` / `ripgrep`，
但受管语义面（dynamic semantic surface）只认**本轮计划签发的授权名**。
该轮计划因为意图被分类成 `config_manage`，只签发了 `manage_config` 一个授权，
于是 `knowledge_search`、`ripgrep` 全部落到兜底分支，返回
`Error: unknown semantic tool knowledge_search`。

**Help 员工本身没坏，工具执行被整轮拒绝**——所以它只能如实回答"调用报错"。

---

## 二、错误证据（服务端原始日志）

会话：`sess_a1568542-5723-4bca-a677-33c6be33d6fb`
实例：`inst_93ec5d5a-f5b3-4123-ae22-dd28991512a7`
日志：`/data/soft/maclaw_srv/data/logs/maclaw_srv.log`

| 时间 | 工具 | 结果 |
|---|---|---|
| 11:19:43 | knowledge_search | ❌ `Error: unknown semantic tool knowledge_search` |
| 11:19:45 | knowledge_search | ❌ 同上 |
| 11:19:48 | ripgrep | ❌ `Error: unknown semantic tool ripgrep` |
| 11:19:50 | knowledge_search | ❌ 同上 |
| 11:19:52 | knowledge_search | ❌ 同上 |
| 11:19:56 | ripgrep | ❌ 同上 |
| 11:20:01 | knowledge_search | ❌ 同上 |
| 11:20:03 | ripgrep | ❌ 同上 |
| 11:20:06 | knowledge_search | ❌ 同上 |
| 11:20:08 | knowledge_search | ❌ 同上 |
| 11:20:14 | knowledge_search | ❌ 同上 |

整轮 13 次迭代，**5 个工具无一执行成功**，与截图里"知识库检索和源码/文档镜像都不可用"完全吻合。

---

## 三、完整因果链

### 1. 意图分类把问题判错了

```
[UnifiedIntentClassifier] Layer 2 ambiguous; escalating to tree:
    text_len=269 primary=delegate_task conf=0.80
[UnifiedIntentClassifier] result: text_len=269 primary=config_manage conf=0.88
    layer=3 reason=tree-after-embedding: config_manage (0.880)
```

用户问"怎么添加服务商？"（服务商 = LLM provider），
被归类为 `config_manage`（改自己的 provider 配置），而不是"查知识库/读文档"。

### 2. 意图映射成的能力里没有 knowledge/file read

`ReviewedDynamicIntentCapabilityNeedRules`（`corelib/agentservice/reviewed_dynamic_capabilities.go:763`）:

| 意图 | 映射能力 |
|---|---|
| `config_manage` | `config.manage.self` |
| `knowledge_read` | `knowledge.read.local` |
| `file_read` | `file.read.local` |

`config_manage` 只映射出 `config.manage.self`。

### 3. 实际签发的计划（来自持久化授权库，权威记录）

`data/semantic-routing/semantic-execution.db` → `semantic_route_states.plan_json`
（route_key `2bb8ac23…`，turn `msg_2692741d…`）:

```json
"Selections": [{
  "ID": "selection:need:config.manage.self:82581ae131c1",
  "AdapterName": "host_config_manage_self",
  "FitProof": { "MatchedCapability": "config.manage.self" }
}]
"EvidenceIDs": ["intent:config_manage"]
```

**整个计划只有 1 个选择项：`config.manage.self`。**
`knowledge.read.local`、`file.read.local` 都没进计划。

### 4. 授权名 ≠ 模型调用的名（关键错配点）

授权表（`corelib/agentservice/dynamic_semantic_routing.go:967` 的 `surface.grants`）
的键是 `RenderedSemanticFunctionName(adapter, token)`（`corelib/tool/semantic_surface_host.go:196`）：

| adapter | 授权表里的键（模型应调的名字） |
|---|---|
| `host_config_manage_self` | `manage_config` |
| `host_knowledge_read_local` | `knowledge_search` |
| `host_fs_read_local` | `read_file` |

本轮只签发了 `host_config_manage_self`，所以授权表里**只有 `manage_config` 这一个键**。

### 5. 执行分发：名字对不上 → 直接拒绝

`corelib/agentservice/core_agent_executor.go:3036-3051`：

```go
if c != nil && c.dynamicSemanticManaged && c.dynamicSemanticSurface != nil {
    if result, handled := c.dynamicSemanticSurface.Execute(..., name, argsJSON, callID); handled {
        ...
    }
    return agent.ToolExecutionResult{
        Result: fmt.Sprintf("Error: unknown semantic tool %s", name), ...
    }
}
```

`Execute` 用 `s.grants[functionName]` 查表（`dynamic_semantic_routing.go:1076`）。
`knowledge_search` 不在表里 → `handled=false` → 走兜底 → **"unknown semantic tool"**。

### 6. 为什么模型会去调那些没有授权的工具

Help 员工的工具面是**写死的 5 个旧工具名**（`online_help_tools.go:57`）：

```go
case "knowledge_search", "read_file", "list_directory", "ripgrep", "glob":
    return true
```

`BuildTools` 对 Help 员工提前返回（`core_agent_executor.go:2562`），
不走语义计划的 `ClosedManagedDefinitionsForProfile`。
所以**模型看到的工具列表**里始终有这 5 个名字，
但**执行时**这些名字要过语义授权表——而授权表里只有本轮计划实际选中的能力。

> 这就是设计错配：**提示词侧用固定旧名，执行侧用计划授权名**。
> 二者在"意图分类恰好判对"时能对上（`knowledge_read` → `knowledge.read.local` → 键 `knowledge_search`），
> 一旦分类偏了，所有工具同时失灵——正是本次现象。

---

## 四、排除的其他可能（都已验证）

| 假设 | 结论 | 证据 |
|---|---|---|
| 本地 GUI 侧问题 | ❌ 排除 | 本地只有 `MaClaw_amd64` 进程，无 MaClawSrv；`~/.maclaw/logs` 里**零条** online_help 记录。Help 员工跑在服务端 |
| 知识库为空 | ❌ 排除 | 调用根本没进到 store，是授权层拒绝。空库会打 `[knowledge_search] empty result` 日志，本例无此行 |
| 源码镜像没发布 | ❌ 排除 | `help-sync.json`：`"mirror_ready": true`，`last_success_revision: 9732c13f…`，`help-source/` 实有 54 个目录（corelib/cmd/guiapp 都在） |
| 文档镜像没发布 | ⚠️ **确实缺，但只是次要问题** | `help-docs/` 目录不存在；该租户的 help-source schedule 在 `/schedules/tenant_232ef54b…` 返回 "schedule not found"（`hub_tenant_id` 是 `tenant_default`，按 srv 租户查不到） |
| 服务没起 / 版本太老 | ❌ 排除 | maclawsrv v12872 commit `f1ea3be8`，`/health` = ok；二进制里 `host_knowledge_read_local`、`knowledge.read.local:v1:host-knowledge` 都在 |
| 部署版本落后导致 | ❌ 排除 | `git diff f1ea3be8..HEAD -- corelib/agentservice corelib/tool` 只有 `aaf0ba49`（Hub bot 取消任务修复，与本链路无关） |
| 授权名用了轮换 token | ❌ 排除 | materializations 表的 `function_name` 列按设计存 `grant.Token`（`corelib/tool/semantic_execution_coordinator.go:333`），不代表模型看到的名字；真实键由 `RenderedSemanticFunctionName` 决定 |

---

## 五、真正的两个待修问题

**问题 A（主因，导致本次完全不可用）**
意图分类 `怎么添加服务商？` → `config_manage`，与"客服查资料"场景不匹配。
Help 员工的客服 prompt 明确要求用 `knowledge_search`/镜像工具，
但意图分类器不知道这些，回答"服务商怎么加"必然被判成"改自己的 provider 配置"。

**问题 B（结构性，会再次复发）**
Help 员工的工具面固定用旧名，执行面用计划授权名，中间没有对齐层。
只要意图分类不落在 `knowledge_read`/`file_read`，5 个工具会**同时**全部失灵。
`read_file`/`list_directory`/`ripgrep`/`glob` 在
`semanticModelFunctionNames` 里**没有**对应 adapter（该表只有 `host_fs_read_local` → `read_file`），
所以这 4 个名字在受管路径下**永远拿不到授权**，只有 `knowledge_search` 有对应 adapter。

**问题 C（配置，附带）**
文档镜像 `help-docs/` 从未发布；该租户的 help-source schedule 在 srv 侧查不到。

---

## 六、建议动作（按性价比排序，均需你确认后我再动手）

1. **让 Help 员工绕过意图分类的窄能力映射**（治本，推荐）
   Help 员工是固定 5 工具的只读客服，不该由通用意图分类决定它能用什么。
   在 `ensureDynamicSemanticInitialized` 或 `BuildTools` 的 Help 分支，
   为 Help 实例固定签发 `knowledge.read.local` + `file.read.local` 授权，
   让 `knowledge_search`/`read_file` 的授权键必然存在。

2. **给 `ripgrep`/`glob`/`list_directory` 补 adapter 映射**（治结构）
   在 `corelib/tool/semantic_model_name.go` 的 `semanticModelFunctionNames`
   里补上对应 host adapter → 这 3 个名字。否则即使问题 A 修好，
   Help 的 4 个文件工具仍拿不到授权。

3. **配置文档镜像**（治功能缺失）
   在 Hub 管理页"联机帮助"里配好文档仓（默认 `https://github.com/rapidai/maclaw-doc`），
   触发一次同步，发布 `help-docs/`。

4. **短期绕过**：在 Hub 管理页把 Help 员工的 LLM 服务组临时切到
   提示词直答模式（不走工具），让用户至少拿到文字回答。

---

## 七、附：本次排查用到的关键位置

| 内容 | 位置 |
|---|---|
| 服务端主日志 | `/data/soft/maclaw_srv/data/logs/maclaw_srv.log`（11:19–11:20 段） |
| 授权/计划权威库 | `/data/soft/maclaw_srv/data/semantic-routing/semantic-execution.db` |
| Help 实例 | `.../instances/inst_93ec5d5a-…/`（`bootstrap.json` / `help-sync.json` / `help-source/`） |
| 镜像同步状态 | `GET /api/v1/admin/help-source/ready`（需 `X-MaClaw-Admin-Secret`） |
| 工具面定义 | `corelib/agentservice/online_help_tools.go` |
| 授权名映射 | `corelib/tool/semantic_model_name.go:299` |
| 执行分发兜底 | `corelib/agentservice/core_agent_executor.go:3036-3051` |
| 意图→能力映射 | `corelib/agentservice/reviewed_dynamic_capabilities.go:763` |
