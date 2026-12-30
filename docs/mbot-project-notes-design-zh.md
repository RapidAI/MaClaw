# MBot 项目笔记（Project Notes）设计文档

- **版本**：v1.2（完成两轮架构 Review 与工程边界加固）
- **日期**：2026-12-30
- **状态**：Ready for Implementation（可直接进入 Phase 1）
- **关联规范**：
  - 严格遵守仓库 [AGENTS.md](../AGENTS.md) 全局规范：
    1. 禁止使用 `.json` / `.jsonl` 文件持久化或在 SQLite 中使用整对象 JSON Blob / `json_extract` 检索；
    2. 禁止使用自然语言关键字/正则匹配来做语义判断（规则识别、冲突判定、摘要归类一律走结构化工具调用与大模型语义判断）；
    3. 所有跨 Hub 协作与同步必须经由 HubBus。

---

## 1. 背景与目标

### 1.1 痛点
在多轮、多 Bot 协同推进真实研发与日常项目时（例如同一项目由开发 Bot 写代码打包、真机 Bot 做端侧实测、发版 Bot 处理 GitHub Release），用户会在对话中不断拍板**高价值的项目规则与踩坑结论**，例如：
- 排版/产品约束：「算法块连同标题行整块保留原文不动」「所有按钮采用半透明毛玻璃样式」；
- 工程/环境约束：「Gradle 堆内存必须压到 3G 以内，否则容器 OOM」「发版直接走 GitHub Actions，不再本地打包」；
- 发布/签名约束：「Android 正式包与 CI 统一使用 `diamond_dream_release.jks`」。

当前存在三类体验缺口：
1. **跨轮次遗忘与反复确认**：新会话或长任务重启后，Bot 容易忘记先前定下的硬规则，反复询问用户或走回老坑；
2. **多 Bot 口径割裂**：规则沉淀在单个 Bot 的聊天历史或私密记忆中，同项目的测试 Bot / 接手 Bot 看不到，导致验收标准不一致或改动互相覆盖；
3. **黑盒不可见**：普通隐式记忆用户看不到也改不了，一旦记偏无法纠错。

### 1.2 目标
为 MBot 提供**显式、透明、可编辑、按项目共享**的「项目笔记（Project Notes）」机制：
- **自动沉淀**：Bot 在对话中识别到用户拍板的项目决策、约束或关键踩坑结论时，主动调用结构化工具写入，并在聊天里轻提示一句（如「已把『算法块整块保留原文不动』记入项目笔记」）；
- **项目共享 + Bot 兜底**：项目级笔记归属到逻辑项目，参与该项目的所有 MBot 实时共享读写；无项目归属的个人事务 Bot（如定时发论文、购物助手）落到 Bot 专属笔记；
- **人机共治**：用户在 Bot 详情页与资料库中随时可看、可置顶、可编辑、可删除，且用户手动编辑的置顶规则受保护，不被 Bot 静默覆盖；
- **复用内核、单库事务**：直接复用 `corelib/knowledge` 存储与检索引擎，零重复造轮子且避免跨库双写不一致。

---

## 2. 架构决策与边界

### 2.1 为什么复用 `corelib/knowledge`，而不直接塞进 `hub/internal/digitalasset`？
经核查现有源码：
- `hub/internal/digitalasset`（`hub/internal/digitalasset/types.go`、`knowledge_host.go`）是**企业租户级数字资产库**：
  1. 默认关闭（`DefaultTenantSettings().Enabled == false`），未开通企业数字资产的租户无法使用；
  2. ACL 仅支持 `all_members` 与 `departments`（`acl_users_json` 已废弃忽略），个人私有项目笔记落进去会导致同租户其他成员可见，存在隐私越权风险；
  3. 每个 Library 独占一个 SQLite 文件，且受 `MaxLibraries = 50`、`MaxOpenLibraries = 16` 与单库全局互斥锁限制，不适合按用户项目高频创建。
- `corelib/knowledge`（`corelib/knowledge/collections.go`、`text.go`、`vector_search.go`、`context_pack.go`）已原生内置：
  1. `owner_user` 隔离维度；
  2. `CollectionKindProject = "project"`、`knowledge_collections`、`knowledge_collection_members`；
  3. SQLite 关系表 + FTS 全文检索 + 多语言向量语义检索 + `context_pack` 上下文打包。

### 2.2 数据主源（Source of Truth）与部署边界
- **主源位于 `MaClawSrv`**：MBot 是 7×24 运行在 `MaClawSrv` 上的云端数字助理，GUI 离线时 Bot 仍需持续读写项目笔记。因此项目笔记的权威存储位于 `MaClawSrv` 数据目录下的 **`knowledge.db`**（通过 `corelib/knowledge.SQLiteStore` 管理，与 `service.db` 同级）。
- **单库共置（杜绝跨库双写）**：业务索引表（`mbot_projects`、`mbot_project_aliases`、`mbot_note_entries`、`mbot_session_projects`）**直接建在同一个 `knowledge.db` 内**，与 `knowledge_sources` / `knowledge_collections` 共享同一 SQLite 连接与事务边界，彻底消除双库部分成功、悬空 `source_id` 问题。
- **多租户隔离键**：向 `corelib/knowledge` 传入的 `owner_user` 统一编码为可读且无碰撞的转义复合键 `url.PathEscape(tenant_id) + "/" + url.PathEscape(user_id)`（避免 NUL 字节在日志、CLI 与部分驱动中被截断），确保同库下跨租户、跨用户绝对隔离，同一用户下全部 MBot（桌面/手机/平板）毫秒级共享。
- **与现有隐式记忆（`agentservice/memory`）的分工**：
  - `agentservice/memory` 负责后台异步抽取的通用对话事实（弱约束、隐式）；
  - `project_notes` 负责显式、人机共治、按项目多 Bot 共享的硬规则/决策/坑点（强约束、透明可编辑置顶）；
  - **优先级契约**：当两者内容冲突时，**以 `project_notes` 为准**（在 L1 注入段首显式声明）。
- **前端「资料库」边界**：GUI 本机「资料库」仍管理本机资料；「MBot 项目笔记」在 GUI 中以远程数据源（`GUI → Hub → MaClawSrv`）挂载在 Bot 详情 Tab 与「资料库 → MBot 项目笔记」分组中，不混淆本机与云端主源。
- **跨 Hub / 团队共享（按需）**：当用户显式将某项目共享给跨 Hub 协作团队时，通过 **HubBus**（`doc_group` / `asset_share`）同步，绝不默认写入租户公共 `digitalasset`。

### 2.3 两层作用域模型

| 作用域 | `scope_type` | `scope_id` | 读写范围 | 典型场景 |
| :--- | :--- | :--- | :--- | :--- |
| **项目笔记（主）** | `project` | `mbot_projects.id` | 该用户下所有操作该项目的 MBot **共享读写** | 架构约束、UI/排版规则、构建参数、签名/发版规范、已知踩坑结论 |
| **Bot 笔记（辅）** | `bot` | `bot_id` | 仅该 Bot 自身读写 | 角色语气偏好、无项目归属的个人工作流规则（如定时发论文过滤规则、常用收货偏好） |

### 2.4 逻辑项目标识、零摩擦自动绑定与项目合并
1. **逻辑项目 + 多别名映射**：一个逻辑项目可绑定多个强类型别名：
   - `repo`：如 `znsoftm/diamond_dream`（最高优先级）；
   - `name`：如 `钻石迷情`、`Diamond Dream`；
   - `workspace_dir`：如 `/home/desktop/work/diamond_dream`。
2. **零摩擦项目绑定（覆盖开发 Bot 与非开发端侧 Bot）**：
   - **路径 A（工具自动绑定）**：会话调用 `repo` 工具（`clone` / `issues` / `pr` / `push` / `release`）时，自动写入 `mbot_session_projects(session_id → project_id)`；
   - **路径 B（跨 Bot 委派透传）**：Bot 1 通过协作/委派将任务交给手机测试 Bot 5 时，结构化 metadata 透传 `project_id`，目标会话直接继承绑定；
   - **路径 C（冷启动语义自绑定，零关键字匹配）**：对尚未绑定项目的新会话，动态上下文注入极简的「当前用户已有项目目录」（仅 `project_id` + `display_name` + `primary_repo`，通常 < 150 tokens），由大模型根据对话语义主动调用 `project_note(action="bind", project=...)` 或 `list` 锁定项目并持久化绑定，绝不在宿主代码中用自然语言关键字/正则猜项目名。
3. **项目合并（`MergeProjects(fromID, intoID)`）**：
   - 解决“先按项目名建笔记、后建 GitHub 仓库导致分裂成两个项目”的真实痛点：在单事务内将 `fromID` 的 `aliases`、`note_entries`、`session_projects` 与 `knowledge_collection_members` 全部迁入 `intoID` 并删除空壳 `fromID`。

---

## 3. 数据模型设计（SQLite 强类型关系表）

所有表均位于 `MaClawSrv` 的 `knowledge.db`，与 `corelib/knowledge` 既有表同库事务；严格使用强类型关系列，无 `.json` 文件、无整对象 JSON Blob、无 `json_extract`。

```sql
-- 1. 逻辑项目主表（1:1 映射 corelib/knowledge.knowledge_collections）
CREATE TABLE IF NOT EXISTS mbot_projects (
    id              TEXT PRIMARY KEY,
    tenant_id       TEXT NOT NULL,
    user_id         TEXT NOT NULL,
    display_name    TEXT NOT NULL,
    collection_id   TEXT NOT NULL,
    primary_repo    TEXT NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_mbot_projects_owner
    ON mbot_projects(tenant_id, user_id, updated_at DESC);

-- 2. 项目别名映射表（支持 repo / name / workspace_dir 多入口命中同一项目）
CREATE TABLE IF NOT EXISTS mbot_project_aliases (
    id              TEXT PRIMARY KEY,
    project_id      TEXT NOT NULL,
    tenant_id       TEXT NOT NULL,
    user_id         TEXT NOT NULL,
    alias_kind      TEXT NOT NULL,        -- 'repo' | 'name' | 'workspace_dir'
    alias_norm      TEXT NOT NULL,        -- 归一化值（trim + lower）
    alias_raw       TEXT NOT NULL,
    created_at      INTEGER NOT NULL,
    FOREIGN KEY (project_id) REFERENCES mbot_projects(id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_mbot_project_aliases_unique
    ON mbot_project_aliases(tenant_id, user_id, alias_kind, alias_norm);
CREATE INDEX IF NOT EXISTS idx_mbot_project_aliases_project
    ON mbot_project_aliases(project_id);

-- 3. 会话-项目自动绑定表（避免模型每次手填 project）
CREATE TABLE IF NOT EXISTS mbot_session_projects (
    session_id      TEXT PRIMARY KEY,
    tenant_id       TEXT NOT NULL,
    user_id         TEXT NOT NULL,
    project_id      TEXT NOT NULL,
    bound_by        TEXT NOT NULL,        -- 'repo_tool' | 'note_tool' | 'user'
    updated_at      INTEGER NOT NULL,
    FOREIGN KEY (project_id) REFERENCES mbot_projects(id) ON DELETE CASCADE
);

-- 4. 笔记业务元信息表（承载分类、置顶、乐观锁、用户编辑保护、版本演化）
CREATE TABLE IF NOT EXISTS mbot_note_entries (
    id              TEXT PRIMARY KEY,
    tenant_id       TEXT NOT NULL,
    user_id         TEXT NOT NULL,
    scope_type      TEXT NOT NULL,        -- 'project' | 'bot'
    scope_id        TEXT NOT NULL,        -- project_id 或 bot_id
    source_id       TEXT NOT NULL,        -- 对应 knowledge_sources.id（归档/替换后清空索引）
    category        TEXT NOT NULL,        -- 'rule' | 'decision' | 'pitfall' | 'reference'
    title           TEXT NOT NULL,
    title_norm      TEXT NOT NULL,        -- 同作用域同名去重提示用
    summary         TEXT NOT NULL,        -- 单句精炼摘要（<=160字），用于 L1 稳定注入
    pinned          INTEGER NOT NULL DEFAULT 0,
    status          TEXT NOT NULL DEFAULT 'active', -- 'active' | 'superseded' | 'archived'
    superseded_by   TEXT NOT NULL DEFAULT '',
    version         INTEGER NOT NULL DEFAULT 1,     -- 乐观锁版本号
    edited_by       TEXT NOT NULL DEFAULT 'bot',    -- 'bot' | 'user'
    source_bot_id   TEXT NOT NULL DEFAULT '',
    source_run_id   TEXT NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_mbot_note_entries_scope_active
    ON mbot_note_entries(tenant_id, user_id, scope_type, scope_id, status, pinned DESC, created_at ASC);
CREATE INDEX IF NOT EXISTS idx_mbot_note_entries_title
    ON mbot_note_entries(tenant_id, user_id, scope_type, scope_id, status, title_norm);
```

---

## 4. 工具协议、并发保护与大模型交互

### 4.1 结构化工具 `project_note`
在 `corelib/agentservice` 注册工具 `project_note`（由 `MaClawSrv` 执行），**严禁宿主用自然语言关键字/正则去猜用户是否在要求记笔记**：

- `action`（枚举）：
  - `bind`：将当前会话显式绑定到某个逻辑项目（按 `project_id` / `repo` / `name` 解析，不存在时可创建），后续轮次自动享受该项目的 L1 注入；
  - `list`：列出当前项目（或当前 Bot）的 `active` 笔记（返回 `id`, `version`, `category`, `pinned`, `edited_by`, `title`, `summary`, `updated_at`）；
  - `search`：基于 `corelib/knowledge`（FTS + 向量）检索当前项目/Bot 的长笔记（仅召回 `status = 'active'` 条目）；
  - `save`：新增一条笔记（参数：`scope`=`project|bot`，`project` 可选，`category`=`rule|decision|pitfall|reference`，`title`，`summary`，`content`，`pinned`）。若同作用域下已存在相同 `title_norm` 的 `active` 条目，直接返回已有 `note_id` 与 `version` 提示模型改用 `update`，避免多 Bot 并发重复写入；
  - `update`：按 `note_id` + 可选 `expected_version` 更新已有笔记；
  - `supersede`：将旧笔记 `old_note_id` 标记为 `superseded`（同步移除其在 `corelib/knowledge` 的活跃检索索引，防止过时规则被 L2 召回），并写入新笔记建立 `superseded_by` 链；
  - `delete` / `restore`：按 `note_id` 归档（同步移除活跃检索索引，历史记录保留 30 天）或从 30 天历史中一键恢复（重建活跃检索索引）。

### 4.2 多 Bot 并发与用户手改保护
1. **乐观锁**：每次 `update` / `supersede` 递增 `version`；并发冲突时返回最新版本内容，避免后写静默覆盖先写；
2. **用户手改保护**：当某条笔记满足 `edited_by == 'user' && pinned == 1` 时，Bot 调用 `delete` / `supersede` / 覆盖式 `update` 会被工具拒绝并返回明确提示（引导 Bot 向用户确认，或补充一条非覆盖说明），保障用户显式拍板的硬规则不被误改。

### 4.3 提示词行为约定
- **何时主动写入**：用户拍板了可复用的项目规则/偏好，或 Bot 定位出高复发率的环境坑时，主动调用 `project_note`；
- **冲突治理**：每轮已注入的 L1 规则均附带 `note_id`，新决定与旧规则冲突时必须调用 `update` 或 `supersede(old_note_id)`；
- **轻提示、不打扰**：保存成功后在正常回复末尾附一句轻提示（如「已把『算法块整块保留原文不动』记入项目笔记。」），不额外发独立通知气泡。

---

## 5. 上下文注入与 Prompt Cache 稳定性

1. **缓存友好位置（关键优化）**：
   - L1 项目笔记**不得插入 `prompt_tokens_stable` 稳定前缀区**，必须注入在稳定系统提示之后、会话历史之前的动态上下文槽位（与 `retrieved` 同层），确保写入/更新笔记不会击穿整段 system prompt cache。
2. **确定性排序 + 预算硬上限**：
   - L1 仅查询 `status = 'active'` 且 `pinned = 1` 或 `category IN ('rule', 'decision')` 的条目；
   - 按 **`pinned DESC, created_at ASC, id ASC`** 确定性排序（不按 `updated_at` 抖动排序），硬上限 **15 条、总计 ≤ 1,500 tokens**，每条渲染为精简单行 `[note_id] (rule) 标题：摘要`；
   - 超出 L1 预算的条目或 `pitfall` / `reference` 详细内容不强塞，自动留给 L2 按需召回。
3. **L2 语义召回与过时规则隔离**：
   - `status = 'superseded' | 'archived'` 时，同步调用 `knowledge.DeleteSource(source_id)` 清理活跃全文/向量索引（审计摘要仍留在 `mbot_note_entries` 供 UI 查看/恢复）；
   - L2 通过 `corelib/knowledge` 的 `context_pack`（FTS + 向量检索）仅在当前 `project` / `bot` 集合内召回现行有效条目，彻底杜绝过时规则诈尸。

---

## 6. 安全、配额与容错边界

1. **强租户+用户隔离**：所有 SQL 与 `corelib/knowledge` 查询均强制绑定 `(tenant_id, user_id)`；
2. **凭据防泄漏门禁**：`save` / `update` / `supersede` 入口统一接入凭据检测（复用 `redactCredentialText` / 凭据拒收规则）：
   - 严禁写入明文 API Key、OAuth Token、私钥内容、登录密码；
   - 允许记录非敏感引用（如 Secret 名称、keystore 文件路径、账号别名）；
3. **防刷与大小硬配额**：
   - 单条硬上限：`title ≤ 120` 字符、`summary ≤ 200` 字符、`content ≤ 8 KB`；
   - 单次 run 写入上限：同一 `run_id` 最多允许 `save / update / supersede` 累计 **5 次**（超出返回结构化限流提示，防止模型异常循环灌库）；
   - 单项目活跃笔记软上限 200 条（达 80% 时在工具返回值中提示清理/合并过时条目）；
4. **Fail-Open 容错契约**：
   - `knowledge.db` 开启 WAL 模式与 `busy_timeout = 5000ms`；
   - 若 `knowledge.db` 临时不可用或超时，L1/L2 上下文注入静默降级跳过并记 warning 日志，**绝不阻塞主对话或导致 MBot 任务失败**；
5. **跨 Hub 共享**：所有跨 Hub 同步均必须走 **HubBus** 控制面权限校验与审计，不得旁路直连 HTTP。

---

## 7. 控制面接口与前端 UI

### 7.1 `MaClawSrv` → `Hub` → `GUI` API
- `GET /api/v1/project-notes?project_id=&bot_id=&scope_type=&status=active&q=`：列表与语义检索；
- `POST /api/v1/project-notes`：用户手动新建笔记（写入 `edited_by = 'user'`）；
- `PATCH /api/v1/project-notes/:id`：用户编辑标题/摘要/正文/置顶（校验 `version` 乐观锁，标记 `edited_by = 'user'`）；
- `DELETE /api/v1/project-notes/:id`：用户归档/删除笔记（同时清理活跃检索索引）；
- `POST /api/v1/projects/:id/aliases`：添加或修改项目别名；
- `POST /api/v1/projects/merge`：合并两个逻辑项目（`from_project_id` → `into_project_id`）。

### 7.2 前端展示
- **Bot 详情面板**：新增 **「项目笔记」Tab**（与「详情 / 定时任务 / 任务 / 产物 / 中继文件 / 电脑」并列），分组展示当前 Bot 关联项目的共享笔记与 Bot 专属笔记，支持置顶、内联编辑、删除与查看历史替换链；
- **全局「资料库」**：新增「MBot 项目笔记」远程分组，按逻辑项目聚合展示，支持跨项目检索与项目合并。

---

## 8. 分阶段落地计划与验收标准

### Phase 1：存储、工具与注入闭环（`MaClawSrv` + `corelib`）
- 在 `MaClawSrv` 初始化 `knowledge.db`（复用 `corelib/knowledge.SQLiteStore`）并在同库建 4 张 `mbot_*` 关系表；
- 实现 `project_note` 工具（含同名去重提示、乐观锁、用户手改保护、凭据拒收）与 `repo` 工具的会话自动项目绑定；
- 实现 L1（缓存友好动态槽位 + 15 条/1500 tokens 上限）与 L2（仅活跃条目语义召回）注入；
- **验收**：
  1. Bot 1 写入某项目规则后，Bot 5 针对同项目名/仓库名开新轮次自动注入该规则；
  2. `supersede` 旧规则后，L1 与 L2 均不再出现旧规则；
  3. 用户手改置顶规则后，Bot 尝试覆盖/删除被拒；
  4. 写入含明文 Token/密码内容被拦截拒绝；
  5. `MergeProjects` 将按中文名与按仓库名分裂的两个项目无损合并，所有别名与笔记归并到同一集合。

### Phase 2：Hub 透传与前端管理界面（`Hub` + `guiapp/frontend`）
- 补齐 `Hub` API 代理与前端 Bot 详情「项目笔记」Tab + 资料库远程分组 + 项目合并入口。

### Phase 3：跨 Hub 团队项目共享（可选，基于 HubBus）
- 通过 HubBus `doc_group` / `asset_share` 通道支持将指定项目的笔记显式共享给跨 Hub 协作成员。
