# 虚拟仓库：右键菜单扩展、变量映射环境注入与界面现代化改造开发方案

> 日期：2026-12-30（已对照源码完成架构 Review 与修订）  
> 适用范围：MaClaw Desktop GUI（Go 后端 `guiapp/` + React/TypeScript 前端 `guiapp/frontend/`）  
> 关联既有文档：`docs/virtual-repository-utility-development-plan-zh.md`

---

## 1. 背景与目标

当前 MaClaw GUI 的「虚拟仓库」已具备本地/远程 SSH 机器映射、虚拟目录树、Git/SVN 批量操作与一键启动编程任务能力，但在实际多机/跨平台（如本机 Windows + 远程 Linux 编译机）研发场景中存在三类短板：

1. **右键入口过少，高频操作路径偏深**：左侧虚拟仓库列表项右键菜单仅包含「删除虚拟仓库」，添加机器映射必须切入右侧查找按钮。
2. **缺少与机器映射绑定的路径变量映射能力**：C/C++（CMake）、跨平台构建等项目常依赖 `CMAKE_INSTALL_PREFIX`、`CMAKE_PREFIX_PATH`、`VCPKG_ROOT`、`PKG_CONFIG_PATH` 等指向不同机器实际目录的环境变量；当前无法在虚拟仓库中按机器维度配置并自动注入 Agent 工具执行环境。
3. **界面层次、布局与视觉风格待优化**：
   - 顶部两层工具栏堆积 12+ 个平级按钮，高频主操作（启动编程任务）不够突出，低频/危险操作缺少收纳。
   - 右侧「机器/根映射」行采用 5 列硬编码单行 Grid，在常规窗口宽度下横向拥挤，最右侧「移除」按钮已被裁切溢出（显示为 `移...`）。
   - KPI 概览卡片存在文案缺陷（如 `个映射` 缺少主语）且状态缺少语义色区分。
   - 打开仓库后右下角仍展示无意义的静态占位提示（「仓库操作：从左侧打开仓库…」），浪费核心展示空间。

本方案目标：**补齐右键菜单入口 + 建立与机器映射强绑定的变量映射及 Agent 环境变量注入机制 + 完成虚拟仓库工作区的现代化 UI/UX 重构**。

---

## 2. 右键菜单与快捷入口设计

### 2.1 左侧「仓库列表项」右键菜单（及悬浮 `···` 快捷按钮）

在左侧每个可用虚拟仓库卡片上，既支持鼠标右键 / `Shift+F10` / `ContextMenu` 键呼出菜单，也在卡片悬浮或聚焦时展示右上角 `···` 按钮（点击展开同一菜单）：

| 分组 | 菜单项 | 说明 |
| :--- | :--- | :--- |
| 操作组 | **启动编程任务** | 单机器映射直接启动；多机器映射弹出目标选择弹窗 |
| 配置组（分隔线后） | **机器映射** | 与右侧「添加机器映射」弹窗完全一致 |
| 配置组 | **变量映射** | 打开「变量映射」弹窗，默认预选当前仓库活跃机器映射（或唯一机器映射） |
| 配置组 | **迁移根目录** | 复用现有迁移根目录弹窗 |
| 危险组（分隔线后） | **删除虚拟仓库** | 红色危险项，复用现有删除确认逻辑（仅删除定义与凭据引用，绝不删除磁盘文件） |

> 注：对于 `unbound` 或 `root_repair` 状态的仓库，保留绑定/修复入口，禁用依赖已就绪本地根的右键变更项，并在 tooltip 给出清晰原因。

### 2.2 非当前仓库右键打开弹窗的竞态保护

当前前端 `openAddMachineMapping` 强依赖当前已加载的 `repo` 和 `machineMappings` 状态。如果用户当前打开的是仓库 A，却在左侧列表右键点击仓库 B 的「机器映射」或「变量映射」，必须避免错绑到仓库 A 或出现空下拉框：

- 抽出统一协调器 `openRepositoryScopedDialog(item, targetMode)`：
  1. 若 `item.id === repo?.id` 且 `machineMappingsLoaded && machineMappings.length > 0`，直接打开目标弹窗。
  2. 否则先切换仓库（若非当前仓库）并记录 `repositorySessionRef.current` token；对于 `env-mapping`，在未加载或列表为空时主动拉取 `ListVirtualRepositoryMappings(targetRepo.id)`，写入前递增 `machineMappingsRequestRef.current` 防止旧请求回写覆盖。
  3. 仅当 session token 仍匹配且加载未报错时，再打开 `mapping-target` / `env-mapping` / `migration` 弹窗，并使用最新映射列表作为默认预选项。

### 2.3 中间「虚拟目录树根节点」右键菜单

在现有「新建目录 / 添加仓库映射 / 刷新状态」之后追加分隔线与仓库级配置项，保持左右入口一致（删除虚拟仓库统一保留在左侧仓库列表菜单，避免目录树误删）：
- 新建目录
- 添加仓库映射
- 刷新状态
- *(分隔线)*
- **机器映射**
- **变量映射**

---

## 3. 变量映射：数据模型、持久化与同步

### 3.1 数据模型（挂载于 `VirtualRepositoryMapping`）

变量映射的路径与具体的机器映射强绑定（同一变量名在不同机器映射下可映射到各自机器的实际路径）。因此将变量映射直接作为 `VirtualRepositoryMapping` 的子切片存储于 `virtual-repositories-index.json` 中，**绝不写入跨机共享的 `.vrepo/manifest.json`**。

```go
// guiapp/virtual_repository.go

type VirtualRepositoryEnvVar struct {
	Name        string `json:"name"`                  // 环境变量名，如 CMAKE_INSTALL_PREFIX
	Path        string `json:"path"`                  // 该机器上的实际路径
	Description string `json:"description,omitempty"` // 可选说明，如“CMake 安装前缀”
}

type VirtualRepositoryMapping struct {
	ID            string                    `json:"id"`
	Label         string                    `json:"label"`
	Kind          string                    `json:"kind"`
	RootPath      string                    `json:"root_path"`
	Host          string                    `json:"host,omitempty"`
	Port          int                       `json:"port,omitempty"`
	User          string                    `json:"user,omitempty"`
	IsDefault     bool                      `json:"is_default,omitempty"`
	EnvVars       []VirtualRepositoryEnvVar `json:"env_vars,omitempty"`
	LastStatus    string                    `json:"last_status,omitempty"`
	LastError     string                    `json:"last_error,omitempty"`
	LastCheckedAt *time.Time                `json:"last_checked_at,omitempty"`
}
```

**关键防误擦除约束（`UpdateVirtualRepositoryMapping` 保护）：**
- 现有 `guiapp/virtual_repository_mapping.go:565` 在编辑机器映射时执行 `*stored = mapping` 整结构体覆盖，而机器映射编辑弹窗的请求 payload 不含 `env_vars`。
- **必须在 `UpdateVirtualRepositoryMapping` 中显式保留既有变量映射**：
  ```go
  mapping.EnvVars = cloneVirtualRepositoryEnvVars(stored.EnvVars)
  ```
  防止用户修改机器映射名称或 SSH 密码时静默清空该机器下的所有变量映射。
- `cloneVirtualRepositoryMappings` 必须深拷贝 `EnvVars` 切片。

### 3.2 Hub 同步协议版本与合并规范（防旧端擦除）

对照 `guiapp/virtual_repository_sync.go:29-34, 847-854`，MaClaw 的 Hub 同步采用双向合并回写模型：**如果旧版本（v2）客户端读取含未知字段的云端文档并合并回写，会因 `encoding/json` 忽略 `env_vars` 而将其全网抹除**。因此必须沿用 v1→v2 的非对称版本保护机制：

1. 将 `virtualRepositorySyncVersion` 从 `2` 升级为 **`3`**。
2. 云端读取兼容：`cloud.Version` 接受 `1`、`2`、`3` 并统一升级为 `virtualRepositorySyncVersion (3)`；旧版 v1/v2 客户端遇到 v3 文档将按既有版本校验安全拒收，绝不静默擦除 `env_vars`。
3. 在 `virtualRepositorySyncMapping` 新增 `EnvVars []VirtualRepositoryEnvVar`（仅 `remote_ssh` 映射进入同步包；`local` 映射及其 `EnvVars` 始终保持设备私有，绝不上传 Hub）。
4. **规范化哈希与排序**：在生成 `virtualRepositorySyncMapping` 和计算 `ItemHashes` 前，对 `EnvVars` 按 `Name` 字典序规范化排序，避免元素顺序差异触发虚假同步冲突。
5. **级联清理**：移除机器映射时，其 `EnvVars` 随映射记录及 `vmap:` tombstone 一同清理，不留孤儿数据。

### 3.3 校验与安全约束

后端在保存变量映射及同步合入时执行统一校验：

- **变量名校验**：
  - 去除首尾空白后非空，长度 `<= 128`。
  - 必须匹配正则 `^[A-Za-z_][A-Za-z0-9_]*$`。
  - **高危/系统核心变量黑名单**（大小写不敏感匹配，禁止覆盖）：
    `PATH`, `PATHEXT`, `HOME`, `USERPROFILE`, `HOMEDRIVE`, `HOMEPATH`, `SYSTEMROOT`, `WINDIR`, `COMSPEC`, `TEMP`, `TMP`, `TMPDIR`, `LD_PRELOAD`, `DYLD_INSERT_LIBRARIES`, `IFS`, `SHELL`, `SSH_AUTH_SOCK`, `GIT_SSH_COMMAND`。
    *(注：刻意不禁用 `PKG_CONFIG_PATH`、`CMAKE_PREFIX_PATH`、`LD_LIBRARY_PATH` 等常规构建/运行库搜索变量，避免误伤 C/C++ 编译调试场景。)*
- **路径值校验**：
  - 去除首尾空白后非空，长度 `<= 4096`（复用 `virtualRepositoryFieldMaxLength`）。
  - 禁止包含 `\r`、`\n`、`\x00` 等控制字符，防止命令或环境行注入。
  - **不强制要求目标路径在保存时已存在**（例如 `CMAKE_INSTALL_PREFIX` 指向的安装目录往往在首次 `cmake --install` 时才由构建系统创建）。
  - 本地映射仅在单路径（不含 `filepath.ListSeparator`）时执行 `filepath.Clean`，避免破坏 `CMAKE_PREFIX_PATH` / `PKG_CONFIG_PATH` 等多路径列表；远程映射保留 POSIX 路径风格（支持绝对路径与 `~/` 前缀）。
- **唯一性与数量上限**：
  - 单条机器映射下最多 100 个变量映射。
  - 同一机器映射下变量名唯一：本地 Windows 映射按 `strings.EqualFold` 判重，远程 SSH 映射按精确大小写判重；编辑改名时通过 `original_name` 精确替换。

### 3.4 后端 Wails API 契约

在 `guiapp/virtual_repository_env.go`（新建，独立于 33KB 的 `virtual_repository_mapping.go`）实现：

1. `SaveVirtualRepositoryEnvVar(inputJSON string) (string, error)`
   - 入参 JSON：
     ```json
     {
       "repository_id": "vrepo-xxx",
       "mapping_id": "default",
       "original_name": "",
       "env_var": {
         "name": "CMAKE_INSTALL_PREFIX",
         "path": "E:\\install\\mousika",
         "description": "CMake 安装目录"
       }
     }
     ```
   - 行为：加锁校验仓库与 `mapping_id` → 校验变量名/黑名单/路径/去重 → 新增或更新并排序 → 持久化 `virtual-repositories-index.json` → `markVirtualRepositorySyncMutation()`（若为 `remote_ssh` 映射触发 `scheduleVirtualRepositorySync()`）→ 返回更新后的 `[]VirtualRepositoryMapping` JSON。
2. `DeleteVirtualRepositoryEnvVar(repositoryID, mappingID, name string) (string, error)`
   - 行为：从指定机器映射移除对应变量 → 持久化 → 远程映射触发 Hub 同步 → 返回更新后的 `[]VirtualRepositoryMapping` JSON。
3. 现有 `ListVirtualRepositoryMappings(repositoryID string)` 自动返回包含 `env_vars` 的完整结构，前端无需额外发请求。

### 3.5 已登录 GitHub / GitLab 账号凭据复用（方案 A）

让 Git 子仓库默认直接选用设置中已登录的 GitHub / GitLab 账号进行检出、同步、提交与推送，不再要求手工输入用户名/密码，同时保留 SVN 凭据与「其他自定义 Git 凭据」以兼容第三方 Git 与存量配置：

1. **内置逻辑引用 ID（不复制密文）**：
   - `account:github` → 执行时动态读取 `a.loadGitHubCredential()`（使用 `DisplayName` / `Login` / `Scopes`），强制限定 HTTPS 协议与 `github.com` 作用域，校验 `AccessToken` 非空且含 `repo` 权限，认证使用 `x-access-token` + `AccessToken`。
   - `account:gitlab` → 执行时动态读取 `a.gitlabCredential()` 并通过 `a.ensureFreshGitLabCredential` 自动续期即将过期的 OAuth 令牌；`BaseURL` 为空时默认回退至 `oauth.GitLabDefaultOrigin`，强制限定 HTTPS 协议与站点域名，校验 `write_repository` 或 `api` 权限，认证使用 `oauth2` + `AccessToken`。
   - 仅允许绑定到 `git` 类型子仓库（SVN 仍使用用户名/密码凭据）；`SetRepositoryCredentialBinding` 绑定当下即校验节点真实 `RemoteURL` 协议与域名；`pruneRepositoryCredentialBindingsLocked` 预置 `account:github` / `account:gitlab` → `git` 映射，防止保存仓库时误删绑定。
2. **新增账号状态查询接口**：`ListVirtualRepositoryAccountCredentials() (string, error)`，仅返回非敏感账号摘要（`id`、`provider`、`login`、`display_name`、`origin`、`host`、`connected`、`usable`、`reason`），令牌永不越过 WebView 边界。
3. **提交作者信息兜底**：本地（`executeGitVirtualRepositoryOperationWithAuthor`，保持原 7 参数函数向后兼容）与远程 SSH（`virtual_repository_remote.go`）使用已登录账号执行 `git commit` 时，仅在目标仓库及全局均未配置 `user.name` / `user.email` 时自动以账号信息兜底，绝不覆盖用户已有配置。
4. **Hub 同步兼容**：`virtual_repository_sync.go` 校验 `Bindings` 与处理冲突「保留本地副本」时均放行 `account:github` / `account:gitlab` 逻辑引用。
5. **前端交互（方案 A）**：
   - Git 子仓库弹窗中「凭据」下拉框按「已登录平台账号（置顶）」+「其他自定义凭据」分组；仅针对 HTTP(S) 地址自动匹配，并通过 `credential_auto_matched` 标记支持改贴其他 URL 时自动重匹配或清空，同时尊重用户手选；编辑已有节点时不覆盖未改动的已有绑定；若 SSH 地址误配平台账号则内联提示。
   - 「仓库凭据」管理弹窗顶部新增只读的「已登录平台账号」卡片，下方保留 SVN 与其他/高级自定义凭据管理。

---

## 4. 开发时 Agent 工具执行环境注入机制

核心设计原则：**双层持久化绑定 `(vrepo_id, mapping_id)` + 执行期动态解析最新变量映射 + 进程级隔离不污染全局环境**。

### 4.1 任务与虚拟仓库映射的双层持久化关联

对齐 MaClaw 现有的任务持久化体系（`app_project_search.go` 的任务标签 + `coding_env_session.go` 的 `stickyCodingWorkbenchMemory`），避免另起炉灶：

1. **任务记录标签（`memoryStore`）**：
   - 新增辅助函数 `buildVirtualRepositoryTaskMetaTags(repoID, mappingID string)`，生成 `vrepo_id:<id>` 与 `vrepo_mapping_id:<id>`（经 `sanitizeTaskMetadataTagValue` 清洗）。
   - `StartVirtualRepositoryCodingTask` 创建本地任务或创建/复用远程任务（`FindRemoteCodingTaskByMeta` 可能命中已有远程任务）时，均将最新的 `vrepo_id`、`vrepo_mapping_id` 写入/刷新到任务标签。
2. **Sticky 编程会话持久化（`stickyCodingWorkbenchMemory`）**：
   - 在 `guiapp/coding_env_session.go` 的 `stickyCodingWorkbenchMemory` 结构体中新增：
     ```go
     VRepoID        string `json:"vrepo_id,omitempty"`
     VRepoMappingID string `json:"vrepo_mapping_id,omitempty"`
     ```
   - 在 `PrepareLocalCodingEnvironment` / `prepareRemoteCodingEnvironmentWithRequestKind` 绑定虚拟仓库来源时写入，并在 `rearmStickyLocalCodingEnvironment`、`rearmStickyRemoteCodingEnvironment`、`recoverStickyRemoteCodingSSHSession` 以及 `coding_workbench_slash.go` 入口全链路透传保留。
   - 若 sticky memory 中缺失（例如旧任务刚刷新标签），可回退从任务记录标签读取。
3. **动态解析函数**：
   ```go
   func (a *App) resolveVirtualRepositoryTaskEnvVars(repositoryID, mappingID string) []VirtualRepositoryEnvVar
   ```
   每次启动新一轮 `CodingSubAgent` / `RemoteCodingSubAgent` 时实时从索引读取最新 `EnvVars`。用户中途在虚拟仓库里修改或新增变量后，无需重建任务，下一轮执行即刻生效；任务关闭重开或 App 重启也能自动恢复注入。

### 4.2 本地开发（`coding_dev`）注入链路

1. **Context 透传**：定义内部 `context.Context` key 携带 `taskExtraEnv map[string]string`，在 `guiapp/im_entry_execution.go` 进入 `runCodingTemplateSubAgent` 时根据 `(vrepo_id, vrepo_mapping_id)` 动态解析并注入 `ctx`。
2. **环境合并函数**：实现 `mergeCodingExtraEnv(baseEnv []string, extra map[string]string) []string`：
   - 以 `codingCommandEnv()`（已包含 MSVC / CMake / Go / Python / PATH 基线）为基础。
   - 按键合并 `extra`：Windows 下使用 `strings.EqualFold` 就地替换已有键（防止出现同键不同大小写的重复环境变量），Unix 下精确替换；未命中的按键名排序追加到末尾。
   - **绝不调用 `os.Setenv`**，确保多任务并发安全隔离。
3. **覆盖本地所有子进程执行点**：
   - `guiapp/coding_subagent_command_tools.go`：`runCodingBash`（`cmd.Env = mergeCodingExtraEnv(codingCommandEnv(), codingExtraEnvFromContext(parent))`）
   - `guiapp/coding_subagent_verify.go`：编译/测试验证门禁子进程（共享同一 `mergeCodingExtraEnv`）

### 4.3 远程 SSH 开发（`remote_coding_dev`）注入链路

1. 在 `remoteCodingTemplateContext` 新增 `VRepoID`、`VRepoMappingID` 字段；在 `guiapp/workflow_v2_integration.go` 的 `defaultRemoteCodingTemplateRunner` 中动态解析出 `envVars`，注入 `RemoteCodingSubAgent.extraEnv` 与 `envTaskContext`。
2. **统一落点拦截**：在 `guiapp/remote_coding_subagent.go` 的 `execSSH`（覆盖 `sshExecRuntimeBoundContext` 与 `sshExec`）与 `execSSHBackground` 两处远端命令入口统一前置调用 `wrapRemoteCommandWithExtraEnv(command string, env map[string]string) string`（只读文件预览通道 `execPreviewChannel` 保持独立不受影响）：
   - 对每个合法键名按键名排序构造 POSIX 安全导出语句：
     - 普通绝对/相对路径：`export KEY='escaped_val'`（单引号转义为 `'\''`）
     - 以 `~/` 开头的路径：`export KEY="$HOME"'/rest'`（避免单引号阻止 `~` 展开导致 `cmake` 拿到字面 `~/...`）
   - 拼接形式：`export K1='V1' K2='V2'; <command>`。
   - 每次执行动态拼接，SSH 断线重连后无需重新初始化远端 shell 状态即可继续生效。

### 4.4 Agent 工作区上下文提示（避免模型盲猜路径）

在构建本地与远程 `CodingSubAgent` 的系统/工作区上下文时，若当前绑定的机器映射存在 `EnvVars`，注入简洁清单（同时标明当前系统引用方式）：

```text
[Virtual Repository Environment Variables]
以下路径变量已自动注入当前命令执行环境，编译、安装或执行脚本（如 CMake）时请直接引用环境变量，无需硬编码路径：
- CMAKE_INSTALL_PREFIX = E:\install\mousika (CMake 安装目录)
```

---

## 5. 虚拟仓库操作界面现代化重构方案

目标：对齐 MaClaw GUI 既有设计语言（`--theme-*` / `--mc-*` CSS 变量，明暗主题自适应），解决按钮墙、行溢出截断、KPI 文案缺陷与版面浪费，同时**守住既有可访问性角色与测试契约**。

### 5.1 整体信息架构与布局重构

```text
┌──────────────────────────────────────────────────────────────────────────────────┐
│ ← 返回工具  虚拟仓库        [● Git 已就绪] [● SVN 已就绪]  [同步] [打开] [凭据] [+ 新建] │  ← 精简全局顶栏（单行）
├───────────────┬───────────────────┬──────────────────────────────────────────────┤
│ 仓库 (N)      │ 目录树            │ mousika本地  [本机]  E:\testroot  [复制][打开] │  ← 仓库上下文顶栏（Sticky）
│ [🔍 搜索...]  │ [+ 目录][+ 映射]  │         [▶ 启动编程任务] [刷新] [同步] [提交/推送] [···] │
│               │                   ├──────────────────────────────────────────────┤
│ ┌───────────┐ │ ▾ 📁 mousika本地  │ ┌────────┐ ┌────────┐ ┌────────┐ ┌────────┐  │
│ │mousika本..│ │   └ 📁 common     │ │健康状态│ │子仓库  │ │机器映射│ │变量映射│  │  ← 4 格语义化 KPI 卡片
│ │本机   ··· │ │                   │ │● 需处理│ │   1    │ │   1    │ │   2    │  │
│ │E:\testroot│ │                   │ └────────┘ └────────┘ └────────┘ └────────┘  │
│ │1仓库·1机·2变│ │                 │                                              │
│ └───────────┘ │                   │ 机器 / 根映射                    [+ 添加机器映射] │
│               │                   │ ┌──────────────────────────────────────────┐ │
│               │                   │ │ ● 🖥 本机  Local  [默认]  · 2 个变量      │ │  ← 双行自适应卡片
│               │                   │ │   E:\testroot         [启动开发][验证][编辑][···]│
│               │                   │ └──────────────────────────────────────────┘ │
│               │                   │                                              │
│               │                   │ 变量映射  [全部][本机]          [+ 添加变量映射] │  ← 取代原静态占位区
│               │                   │ ┌──────────────────────────────────────────┐ │
│               │                   │ │ CMAKE_INSTALL_PREFIX  [本机]             │ │
│               │                   │ │ E:\install\mousika · 安装目录   [复制][编辑][删]│
│               │                   │ └──────────────────────────────────────────┘ │
└───────────────┴───────────────────┴──────────────────────────────────────────────┘
```

### 5.2 分区域改造要点

1. **全局顶栏与仓库操作区视觉分层**：
   - 顶栏第一行保留页面级能力（返回、标题、Git/SVN 紧凑状态胶囊、`同步配置`、`打开已有目录`、`新建虚拟仓库` 主按钮、以及当前仓库的 `迁移根目录`/`编辑连接`）。
   - 仓库操作区保留既有 `role="group"`（`Repository actions`）语义分组以确保可访问性与既有测试契约零回归；视觉上突出 **`启动编程任务`**（品牌主色实心样式 + 代码图标），将 `提交并推送` 等其余仓库操作收敛为次级/危险样式，全屏仅「新建虚拟仓库」与「启动编程任务」使用强强调主色。
2. **右侧概览区路径快捷操作**：
   - 右侧概览标题区展示仓库类型徽章、名称与等宽根路径，支持悬浮提示与一键复制。
3. **修复并升级 KPI 指标卡**：
   - 修正 `个映射` 文案为明确的 **子仓库映射**，升级为 4 列等宽卡片：**健康状态**（绿色正常 / 琥珀色需处理 / 红色异常 / 灰色待检）、**子仓库映射**、**机器映射**、**变量映射**（点击平滑滚动定位到变量映射区）。
4. **机器/根映射卡片重构（彻底根治 `移...` 裁切溢出）**：
   - 废弃原 5 列硬编码 `grid-template-columns: 14px minmax(86px, max-content) ...` 单行挤压布局，改为**双行弹性卡片**：
     - 信息行：展示状态灯 + 设备图标 + 名称 + 类型/默认微徽章 + 可点击筛选的 `N ENV` 变量计数标签 + 等宽完整路径（带悬浮 tooltip 与一键复制）。
     - 操作行：`启动本地开发 / 启动远程开发`、`验证路径 / 测试连接`、`变量映射`、`设为默认`、`编辑`、`移除` 直接展示于独立换行操作区，窄屏下自然换行左对齐，零裁切且保持一键直达。
5. **新增「变量映射」管理区块（取代原静态占位文案）**：
   - 头部：标题「变量映射」+ 简明用途说明 + 按机器映射筛选的 Pill 切换条（多映射时显示）+ `+ 添加变量映射` 按钮。
   - 列表项：`变量名`（等宽代码芯片，点击复制 `$VAR` / `%VAR%`）、`所属机器` 徽章、`实际路径`（等宽字体 + 备注）、`编辑` / `删除` 按钮。
   - 空状态：展示 `CMAKE_INSTALL_PREFIX` 示例提示 + 一键「添加变量映射」按钮。
6. **变量映射弹窗（`mode === 'env-mapping'`）**：
   - 字段：变量名（附常用 CMake/构建变量快捷填充芯片：`CMAKE_INSTALL_PREFIX`、`CMAKE_PREFIX_PATH`、`VCPKG_ROOT`、`PKG_CONFIG_PATH`）、所属机器映射下拉框、实际路径（本机带「选择目录」按钮，远程纯输入）、可选备注。
   - 前端实时格式预校验 + 后端权威校验，错误就近内联提示。
7. **配色、间距与可访问性契约保护**：
   - 严格复用 `--theme-page-bg` / `--theme-surface` / `--theme-surface-muted` / `--theme-border-subtle` / `--theme-primary` 等既有设计变量，自动兼容明暗主题。
   - 全屏仅「新建虚拟仓库」与「启动编程任务」使用强强调主色；路径、变量名、提交哈希统一使用 `ui-monospace` 等宽字体。
   - 保留核心按钮与弹窗的可访问性名称/角色（如「添加机器映射」「删除虚拟仓库」`role="menu"` `role="dialog"`），对于收进 `···` 菜单的按钮同步更新 `VirtualRepositoryWorkspace.test.tsx` 断言，确保 212KB 测试套件零回归。

---

## 6. 分阶段实施路线与涉及文件

### Phase 1：后端数据结构、校验、API 与 Hub 同步（v3）
- `guiapp/virtual_repository.go`：新增 `VirtualRepositoryEnvVar`，扩展 `VirtualRepositoryMapping.EnvVars` 与深拷贝。
- `guiapp/virtual_repository_mapping.go`：在 `UpdateVirtualRepositoryMapping` 中显式保留 `stored.EnvVars`，防止编辑机器映射时误擦除。
- `guiapp/virtual_repository_env.go`（新建）：变量名/黑名单/路径校验、规范化排序与去重、`SaveVirtualRepositoryEnvVar`、`DeleteVirtualRepositoryEnvVar`、`resolveVirtualRepositoryTaskEnvVars`。
- `guiapp/virtual_repository_sync.go`：升级 `virtualRepositorySyncVersion = 3`（兼容读取 v1/v2/v3）、在 `virtualRepositorySyncMapping` 携带并校验规范化排序后的 `EnvVars`。
- `guiapp/virtual_repository_env_test.go`（新建）：覆盖增删改、大小写判重、黑名单拦截、编辑机器映射保留 `EnvVars`、删除机器映射级联清理、v2→v3 Hub 同步往返与防冲突排序测试。

### Phase 2：Agent 工具执行环境注入（本地 + 远程）
- `guiapp/coding_env_session.go`：`stickyCodingWorkbenchMemory` 新增 `VRepoID`、`VRepoMappingID` 并在 `rearm*` / `recover*` 链路保留。
- `guiapp/virtual_repository_coding_task.go` & `guiapp/app_project_search.go`：启动/复用编程任务时写入/刷新 `vrepo_id`、`vrepo_mapping_id` 标签并绑定 sticky context。
- `guiapp/coding_subagent_command_tools.go` & `guiapp/coding_subagent_verify.go`：通过 `context.Context` 透传并合并 `mergeCodingExtraEnv`，覆盖本地 bash 与验证门禁子进程。
- `guiapp/im_entry_execution.go`、`guiapp/workflow_v2_integration.go` & `guiapp/remote_coding_subagent.go`：本地与远程 `CodingSubAgent` 动态解析最新变量映射、远程 SSH 统一封装层安全 `export` 注入（含 `~/` 展开处理）、工作区提示词注入。
- 单元测试：覆盖本地环境变量注入/覆盖隔离、远程 SSH 单引号与 `~/` 安全转义、任务重启后恢复绑定、修改变量后动态生效。

### Phase 3：前端右键菜单、变量映射弹窗与界面重构
- `guiapp/frontend/src/components/pages/VirtualRepositoryWorkspace.tsx`：
  - 升级左侧仓库列表右键菜单（+ 悬浮 `···`）与目录树根节点右键菜单，接入 `openRepositoryScopedDialog` 竞态保护。
  - 新增 `env-mapping` 弹窗及变量映射管理区块（含按机器筛选、一键复制、快捷预设）。
  - 重构全局顶栏、右侧 Sticky 仓库操作栏、4 格语义化 KPI 卡片（修复 `个映射` 文案）、双行自适应机器映射卡片（修复 `移除` 溢出）。
- `guiapp/frontend/src/components/pages/VirtualRepositoryWorkspace.css`：全面优化布局网格、响应式断点、配色层次、卡片间距与动效。
- `guiapp/frontend/src/components/pages/__tests__/VirtualRepositoryWorkspace.test.tsx`：同步适配收纳按钮的既有测试，并补齐右键菜单、非当前仓库右键切换竞态、变量映射 CRUD、筛选与校验用例。

---

## 7. 验收清单

- [x] 左侧虚拟仓库右键菜单与目录树根节点右键菜单均包含「机器映射」与「变量映射」，右键非当前仓库时能安全切换并打开对应弹窗。
- [x] 添加变量映射时支持输入变量名、选择机器映射、输入/选择该机器上的实际路径；同名变量可在不同机器映射下配置不同路径；路径尚未创建时不阻塞保存。
- [x] 编辑机器映射名称或 SSH 密码不会清空该机器下的变量映射；删除某机器映射时其变量映射级联清理。
- [x] 本地变量映射保持设备私有；远程 SSH 变量映射经 v3 协议随 Hub 同步且不被旧版客户端静默擦除。
- [x] 本地开发与远程 SSH 开发中，Agent 执行编译/shell 命令（如 `cmake` 读取 `CMAKE_INSTALL_PREFIX`）可直接获取到绑定机器映射的环境变量，不污染宿主进程环境，且重启任务或中途修改变量后均能生效。
- [x] Git 子仓库默认支持直接绑定设置中已登录的 GitHub/GitLab 账号凭据（`account:github` / `account:gitlab`），并按 HTTPS 仓库地址自动匹配；自定义凭据与 SVN 凭据作为次级能力保留。
- [x] 界面在 1280×800 及更窄窗口下无按钮裁切溢出，KPI 文案准确，明暗主题均保持现代、清晰、专业风格。
- [ ] 在本机终端执行 `go test ./guiapp -run "TestVirtualRepository"`、`npx tsc --noEmit` 与 Vitest 前端测试完成最终自动化回归。

---

## 8. 多轮代码 Review 与风险收口总表

| 轮次 | 问题类别 | 关键修复点 |
| :--- | :--- | :--- |
| Round 2 | 前后端契约 | 统一变量映射 JSON 字段为 `path`；修复 `saveNode` 编辑节点时静默清空已有凭据绑定 |
| Round 2 | 协议与路径边界 | 限制 `account:*` 仅用于 HTTP(S) 地址并增加前后端提示/拦截；多路径变量跳过 `filepath.Clean` |
| Round 2 | 竞态与测试契约 | 补齐当前仓库未加载完映射时的右键补拉保护；收敛悬停 `···` 按钮 `aria-label` 并同步右键单测 |
| Round 3 | 编译与持久层 | 修正 `cred.Name` → `cred.DisplayName` 编译错误；修复 `pruneRepositoryCredentialBindingsLocked` 误删平台账号绑定并补充回归测试 |
| Round 3 | OAuth 与同步 | 接入 `ensureFreshGitLabCredential` 自动续期与 `GitLabDefaultOrigin` 兜底；绑定当下校验 `RemoteURL`；同步冲突副本保留 `account:*` 绑定 |
| Round 3 | Git 提交体验 | 补齐本地与远程 SSH 提交作者信息兜底（仅未配置 `user.name`/`user.email` 时生效），保持旧函数签名兼容 |
| Round 4 | 前端交互打磨 | `openRepositoryScopedDialog` 补拉映射时递增 `machineMappingsRequestRef` 防乱序回写；`copyEnvVarRef` 区分 Windows 与 POSIX 宿主；`credential_auto_matched` 支持改贴 URL 时自动重匹配或清空 |
| Round 5 | 重启恢复与视觉层级 | 本地编程任务创建接入 `createTaskWithModeWithTags` 持久化 `vrepo_id`/`vrepo_mapping_id`；`resolveStickyVirtualRepositoryEnvVars` 增加从任务记录 `Tags` 回退解析；「启动编程任务」升级为品牌主色实心主按钮、「提交并推送」收敛为次级样式，严格对齐单屏双主色层级 |
| Round 6 | 斜杠验证与交互补全 | `/test` 与 `/bg verify` 本地验证门禁透传虚拟仓库环境变量；变量映射弹窗补齐变量名格式/长度/18 项系统保护变量黑名单前端实时校验；机器映射卡片路径支持悬浮提示与一键复制 |
| Round 7 | 远程验证与任务复用 | `updateRemoteCodingTaskMeta` 复用已有远程任务时先剔除旧 `vrepo_id`/`vrepo_mapping_id` 标签再写入最新绑定，同时 `parseVirtualRepositoryTaskMetaTags` 采用末项优先兜底；`executeRemoteStepVerify` 新增 `resolveRemoteSessionVirtualRepositoryEnvVars` 自动注入，完整覆盖远程步进验证、修复验证与 `/bg verify` |
| Round 8 | 概览复制与文档对齐 | 右侧概览区仓库根路径补齐一键复制交互；核验 `virtual_repository_sync_test.go` 与 v3 协议兼容；同步校准设计文档第 5.2 节与实际落地的可访问性分组及双行卡片布局，消除文档与代码差异 |
| Round 9 | 防御性边界加固 | `resolveVirtualRepositoryAccountCredential` 在 GitLab OAuth 刷新后补充 `cred == nil` / 空令牌防护避免空指针异常；`SaveVirtualRepositoryEnvVar` / `DeleteVirtualRepositoryEnvVar` 仅对 `remote_ssh` 映射调用 `markVirtualRepositorySyncMutation`，避免本机私有变量变更触发无意义的 Hub 同步脏标记 |
