# MBot 存算分离架构改进方案（FS 是 State，OS 是 Compute）

- **版本**：v2.0（全链路端到端已打通：`desktopd` → `Hub` → `MaClawSrv` → `guiapp` Go → `guiapp/frontend` 离线云端工作区浏览表格）
- **日期**：2027-01-02
- **状态**：End-to-End Implemented（仅剩 Linux CI 实跑软链逃逸测试、可选乐观并发校验与跨 Hub HubBus 票据联调）
- **参考来源**：Manus 工程师 Max Xu《FS 是 State，OS 是 Compute：下一代存算分离 Agent Sandbox Infra 的架构思考》及本仓库 `desktopd`、`hub/internal/desktoppool`、`hub/internal/botfiles`、`MaClawSrv`、`corelib/desktop` 源码实查。
- **关联规范**（严格遵守仓库 [AGENTS.md](../AGENTS.md) 全局硬性规范）：
  1. **禁止 JSON 持久化与检索**：严禁新增 `.json` / `.jsonl` 文件持久化业务状态或索引，严禁在 SQLite 中使用整对象 JSON Blob 或 `json_extract` / `json_each` 检索；所有持久化元数据统一使用强类型 SQLite 关系表，已有 `.json` 仅允许作为一次性只读迁移源并归档；
  2. **禁止自然语言关键字/正则做语义判断**：所有能力路由、读写边界、状态机流转一律走结构化枚举/能力位/协议字段；
  3. **跨 Hub 协作强制走 HubBus**：控制面（工作区授权、跨 Hub 产物引用、票据签发）走 HubBus，数据面（大文件/工作区下载）直连源 Hub 优先、NAT 降级中转。

---

## 1. 背景与现网审计结论

### 1.1 现网已经做对的部分（存算分离的雏形）

经逐文件审计源码，MBot 已经在多个关键点上走向了“状态与计算解耦”：

1. **按操作类型区分唤醒策略**：[hub/internal/desktoppool/pool.go](../hub/internal/desktoppool/pool.go) 中 `TurnWakes` 已明确 `WakeMemory` / `WakeSendToUser` / `WakeProgress` / `WakeMessage` / `WakeSchedule` 不唤醒停止的桌面容器；`WakeFile` 与 `WakeBash` 也已不再强拉起 GUI 桌面（Xvfb + Chromium）。
2. **GUI 与无头工具容器拆离**：[desktopd/workspace.go](../desktopd/workspace.go) 已引入 `maclaw-work-<userKey>` 无头兄弟容器，在 GUI 桌面休眠期间承接 `bash` / `file` 调用，并共享挂载 [corelib/desktop/desktop.go](../corelib/desktop/desktop.go) 定义的 4 个私有卷（`maclaw-desktops-*`、`/home/desktop`、`opt`、`usr-local`）与 4 个包卷（`usr`、`etc`、`dpkg`、`apt`）。
3. **跨容器共享目录与 Run 级隔离**：[MaClawSrv/desktop_workdir.go](../MaClawSrv/desktop_workdir.go) 将每次 run 的工作区收口到 `/home/desktop/work/<bot>/<run>`；[MaClawSrv/desktop_scratch.go](../MaClawSrv/desktop_scratch.go) 将跨容器临时目录收口到共享卷 `/desktops/.scratch/maclaw-<bot>/run-<run>`。
4. **异构执行体能力契约**：[corelib/desktop/session_capabilities.go](../corelib/desktop/session_capabilities.go) 已建立 `SessionCapabilities` 单一真相源，区分 Linux 容器桌面、`host` 宿主机 GUI 与 Android 容器能力。
5. **结构化知识状态独立常驻**：[mbot-project-notes-design-zh.md](mbot-project-notes-design-zh.md) 将项目规则/笔记直接收口在 `MaClawSrv` 的 `knowledge.db`（SQLite），完全独立于桌面容器生命周期。

### 1.2 现网仍存在的 4 个核心架构缺口

对照“**FS 是 State（离线可读写、一等公民），OS 是 Compute（按需附着、用完即还）**”的设计原则，现网仍有 4 处明显瓶颈：

| 编号 | 现网位置 | 现状与问题 | 业务/成本影响 |
| :--- | :--- | :--- | :--- |
| **G1** | [desktopd/container_ops.go](../desktopd/container_ops.go) `ReadFile` / `ReadBytes` / `ReadDesktopLink` / `WriteFile` / `EditFile` / `ListFile` / `UploadFile` | 纯文件读写及用户入站附件上传（`POST /v1/desktops/upload` → `desktop.MaterialsRoot`，即 `/home/desktop/素材`）仍必须经过 `toolContainer()` + `docker exec`，即使 GUI 已休眠，也必须启动或常驻 `maclaw-work-<key>` 容器并拉起子进程。 | 读一个产物、收一个用户附件或改一个配置都要维持容器运行；高频小文件读写受 `docker exec` + Python 启动开销拖累。 |
| **G2** | [desktopd/sleep.go](../desktopd/sleep.go) `WorkspaceIdleDefault = 24 * time.Hour` 与 [desktopd/workspace.go](../desktopd/workspace.go) `reapWorkspaces` | ① 无头工作区容器默认保活 **24 小时**（而 GUI 桌面只需 20 分钟），实际上用户文件与已安装包都在持久卷上；② `reapWorkspaces` 目前只检查 `workspaceUse` 时间戳与 `userBusy`（同步调用计数），**未检查容器内是否仍有后台长驻子进程（如 `longjob` / dev server / 后台构建）**，直接缩短超时存在误杀风险。 | 一方面空闲 `maclaw-work-*` 长期占用宿主机内存与网络命名空间；另一方面缺少进程级活跃判断，不敢激进回收。 |
| **G3** | [hub/internal/botfiles/store.go](../hub/internal/botfiles/store.go) 与 Run Workspace 割裂 | ① `botfiles` 仍以 `Dir/<id>/meta.json` 持久化元数据（违反全局 SQLite 规范）；② 交付中转（72h）与 Run 持久工作区（`/home/desktop/work/<bot>/<run>`）缺乏统一索引，GUI 在桌面休眠时无法零唤醒浏览/预览/下载 Bot 的工作区文件。 | 元数据检索依赖扫盘读 JSON；用户查看历史产物或交接工作区时体验割裂。 |
| **G4** | [desktopd/sleep.go](../desktopd/sleep.go) 对象存储休眠同步与离线读写边界 | 当启用 Stage-2 对象存储休眠（`SleepMeta` + `Generation`）后，若容器休眠期间发生离线卷写入，缺乏本地 `volume_generation` 变更标记与刷盘协同。 | 存在“离线改了文件但休眠元数据未感知”或竞态覆盖的潜在风险。 |

---

## 2. 目标架构：State 与 Compute 分层模型

```mermaid
flowchart TB
    subgraph State["一等公民 State 层（常驻、零容器可读写）"]
        S1["结构化状态 (SQLite)<br/>service.db / knowledge.db / botfiles.db"]
        S2["用户与工作区持久卷 (Volume FS)<br/>maclaw-home-&lt;key&gt; (/home/desktop)<br/>maclaw-desktops-&lt;key&gt; (/desktops)"]
        S3["对象存储冷备与中转载荷<br/>Sleep Volume Snapshots / Bot File Blobs"]
    end

    subgraph Control["控制面与一致性格栅"]
        C1["desktopd Volume-Direct FS<br/>(Linux直连探针 + 软链防逃逸 + 已有用户/文件锁 + Gen)"]
        C2["SessionCapabilities / Compute Router<br/>按工具类型决定是否附着 Compute"]
        C3["HubBus 控制面 + DataGrantTicket<br/>跨 Hub 产物与工作区共享"]
    end

    subgraph Compute["按需附着 Compute 层（用完即休眠，不承载唯一状态）"]
        P1["Headless Bash Workspace<br/>(maclaw-work-*, 无活跃后台进程 15m 休眠)"]
        P2["Linux GUI Desktop<br/>(maclaw-desktop-*, 空闲 20m 休眠)"]
        P3["Android Redroid Container<br/>(redroid-*, 按需启停)"]
        P4["Host Personal GUI<br/>(guiapp desktop_type=host)"]
    end

    C1 --> S2
    C2 --> C1
    C2 --> P1
    C2 --> P2
    C2 --> P3
    C2 --> P4
    P1 -.挂载同一卷.-> S2
    P2 -.挂载同一卷.-> S2
    C3 --> S1
    C3 --> S3
```

### 核心不变量（Architecture Invariants）

1. **纯文件操作零容器化（支持环境自动降级）**：在具备宿主机卷直连条件的 Linux Docker 节点上，位于持久卷白名单路径内（`/home/desktop/...`、`/desktops/.scratch/...`）的 `ReadFile` / `ReadBytes` / `ReadDesktopLink` / `WriteFile` / `EditFile` / `ListFile` 以及大文件流式上传，**不启动任何容器**（既不唤醒 `maclaw-desktop-*`，也不唤醒 `maclaw-work-*`）；不具备直连条件时（Windows/macOS 开发机、远程 `DOCKER_HOST`、未挂载卷目录、卷外路径或 `s.Machines != nil`）**静默且确定性地回退至既有 `toolContainer()` 路径**。
2. **安全语义 100% 等价**：`ReadDesktopLink`（`/desktop-file`）在直连路径下必须严格保持 `DeliverableContainerPath` 契约（解析软链后二次校验非隐藏目录、严格位于 `work/`、`Desktop/` 或 `桌面/` 之下），严禁放宽任何访问边界。
3. **Compute 回收不误杀后台任务**：`maclaw-work-*` 仅在无同步调用（`!userBusy`）**且**容器内无活跃业务子进程（仅剩 `workspaceHold` 的 `sh`/`sleep`）时，才按缩短后的空闲超时（`15m`）停止。
4. **拒绝残缺模拟 Shell**：不实现用户态 fake bash；命令执行必须附着真实容器；不具备 `SupportsBash` 的端（`host` / `android`）继续按 `SessionCapabilities` 门控。
5. **元数据全面 SQLite 化**：`botfiles` 彻底清除 `meta.json`，迁移至强类型 SQLite 关系表。

---

## 3. 分模块详细设计

### 3.1 Phase 1：`desktopd` 无容器卷直连 File API + 安全回收增强

- **目标模块**：`desktopd/volume_fs.go`（新增）、`desktopd/volume_fs_test.go`（新增）、`desktopd/container_ops.go`、`desktopd/workspace.go`、`desktopd/sleep.go`

#### 3.1.1 卷直连前置探针（跨平台 / 容器化部署零故障）
`docker volume inspect --format '{{.Mountpoint}}'` 返回的是 Docker 宿主机路径（如 `/var/lib/docker/volumes/maclaw-home-<key>/_data`）。该路径仅在 `desktopd` 与 Docker daemon 共享同一 Linux 文件系统命名空间时可直接访问。

因此新增确定性探针 `s.resolveVolumeMount(ctx, volumeName) (string, bool)`：
1. 环境开关：`DESKTOPD_VOLUME_DIRECT_FS` 默认开启（`"0"` / `"false"` / `"off"` 显式关闭）；
2. 前置条件检查：`runtime.GOOS == "linux"`、`s.Machines == nil`、`s.RunCommand == nil`（单测注入 fake `RunCommand` 时不误走真实宿主机 FS，除非显式注入 `VolumeRoot` 测试钩子）；
3. 查询并校验挂载点：`docker volume inspect --format '{{.Mountpoint}}' <volumeName>` → `os.Stat(mp)` 存在且 `IsDir()`；结果按 `volumeName` 缓存（卷被删/重建时失效）；
4. 任一条件不满足（Windows/macOS Docker Desktop、远程 `DOCKER_HOST`、容器化 `desktopd` 未挂载 `/var/lib/docker/volumes`、或新用户卷尚未创建）→ 返回 `("", false)`，**无缝回退至既有 `toolContainer()` 路径**。

#### 3.1.2 路径映射、软链防逃逸与属主继承
仅对以下持久卷路径放行直连：

| 容器逻辑路径前缀 | 对应 Docker Volume | 放行范围 |
| :--- | :--- | :--- |
| `/home/desktop`（及子路径） | `maclaw-home-<userKey>` | 全子树（`ReadDesktopLink` 额外叠加 `DeliverableContainerPath` 门禁；`UploadFile` 仅限 `desktop.MaterialsRoot` 即 `/home/desktop/素材/` 子树） |
| `/desktops/.scratch`（及子路径） | `maclaw-desktops-<userKey>` | 仅 `.scratch/` 子树（不开放浏览器 profile 内部锁文件直写） |

> **关键键约束（`BotUserSep` 归一化）**：实查 [corelib/desktop/botdesktop.go](../corelib/desktop/botdesktop.go)，隔离模式 Bot 的请求 `user_id` 形如 `<owner>::desk::<bot_id>`。Volume-Direct FS 必须先经 `normalize(Spec{TenantID, UserID})` 剥离 `BotID` 后，再使用归一化后的 `spec.TenantID` + `spec.UserID` 计算 `desktop.UserKey` 解析卷名，严禁对原始 `userID` 哈希，否则会算错卷名。

**安全与兼容性铁律**：
1. **软链逃逸阻断（读/写双覆盖）**：
   - 读操作（`ReadFile` / `ReadBytes` / `ReadDesktopLink` / `ListFile`）：对目标路径调用 `filepath.EvalSymlinks`，校验解析后的宿主机真实路径严格等于或位于 `mountpoint + "/"` 之下；若为 `ReadDesktopLink`，将解析后的相对路径映射回容器逻辑路径后再跑一遍 `desktop.DeliverableContainerPath`，彻底阻断软链跳出 `work/` / `Desktop/` 或跳入隐藏目录（如 `.ssh`、`.config`）；
   - 写操作（`WriteFile` / `EditFile` / `UploadFile`）：在 `os.MkdirAll` 之前，先对**最长已存在祖先路径**做 `EvalSymlinks` 校验确保严格位于 `mountpoint` 之下（阻断中间目录软链跳转），新建的每一级子目录均按卷根目录 `uid:gid` 执行 `Chown`；若目标文件本身已存在，先 `os.Lstat` 拒绝符号链接目标；写入采用**同目录临时文件 + `Rename` 原子替换**，避免半写文件被并发读到。
2. **动态继承桌面用户属主（对齐 `materialChownArgs` 契约）**：
   - 实查 [desktopd/container_ops.go](../desktopd/container_ops.go) `UploadFile` 与 `materialChownArgs`，`docker exec` 默认以 `root` 运行，但 `/home/desktop`（含 `~/素材` 与产物目录）归属桌面用户，写入后必须移交属主否则容器内桌面应用无权编辑。直连路径新建目录/文件时，直接读取卷根目录 `mountpoint` 的 `syscall.Stat_t`（`Uid` / `Gid`）并执行 `Chown`（标准权限：目录 `0755`、文件 `0644`），且在写盘失败/取消清理分支同样归还已建父目录属主，100% 兼容 `TestUploadFileFailsWhenChownFails`。
3. **截断、格式、错误码与宿主机路径脱敏契约（100% 对齐现网）**：
   - `ReadFile` 最多读取 `desktop.FileReadMax + 1` 字节，超限调用 `desktop.CapHead`，空文件返回 `"(empty file)"`；
   - `ReadBytes` / `ReadDesktopLink` 超过 `desktop.FileBytesMax` 整文件拒绝；
   - `WriteFile` / `EditFile` 超过 `desktop.FileContentMax` 拒绝，`EditFile` 复用 `desktop.ApplyEdit`；
   - `ListFile`（`POST /v1/desktops/file` `action=list`）保持与 `desktop_supervisor.py`（`ls -la`）兼容的文本列表输出（`filePath + "\n" + entries`，空目录返回 `"(empty)"`）；同时为 Phase 2 GUI 工作区浏览提供**原生结构化目录项**（`name / path / is_dir / size / mtime_unix`），避免前端或 Hub 反解析 `ls -la` 文本；
   - **错误码对齐 `writeOp`**（实查 [desktopd/http.go](../desktopd/http.go)）：路径非法、软链逃逸、`DeliverableContainerPath` 拒绝、超长/超大一律包装 `ErrInvalid`（`400`）；文件不存在、I/O 失败等运行时错误保持与容器路径一致的错误包装（`502`）；
   - **零宿主机路径泄漏**：所有直连 `os.PathError` 在返回前必须将宿主机挂载点前缀（`/var/lib/docker/volumes/.../_data`）还原为容器逻辑路径（`/home/desktop` 或 `/desktops/.scratch`），严禁将宿主机内部路径暴露给 LLM、Hub 或前端。
4. **入站大文件流式上传零容器化（`UploadFile` 原子发布契约）**：
   - 实查 [desktopd/container_ops.go](../desktopd/container_ops.go) 与 [desktopd/upload_case_test.go](../desktopd/upload_case_test.go)，`POST /v1/desktops/upload` 是用户/Hub 向 `desktop.MaterialsRoot`（`/home/desktop/素材`）流式传入附件。直连实现必须严格保留以下原子语义：
     - 拒绝 `.partial` 后缀目标路径，校验 `0 <= size <= desktop.UploadHardMax`；
     - 流式写入 `<target>.partial` 并用 `countingReader` 校验精确字节数 `counted.n == size`；字节不足或中途出错时删除 `.partial` 并归还已建父目录属主；
     - 字节完整落盘后，即使客户端取消请求也必须完成 `Chown` + `os.Rename(partial, target)` 原子发布（与 `TestUploadFilePublishesAfterTheCallerCancels` 契约一致）；
   - 出站大文件交付（`MaClawSrv/desktop_deliver_large.go` → Hub `botfiles`）亦可在后续复用卷直读流式上传，进一步减少容器唤醒。

#### 3.1.3 对齐现网锁体系与休眠 Generation 协同
实查 [desktopd/container_ops.go](../desktopd/container_ops.go) 与 [desktopd/sleep.go](../desktopd/sleep.go)，复用现有锁模型，**零新增锁层级、零死锁风险**：
- `ReadFile` / `ReadBytes` / `ReadDesktopLink` / `ListFile`：继续在 **`s.withUserReadContext(ctx, tenantID, userID, ...)`** 内执行；
- `WriteFile` / `EditFile` / `UploadFile`：继续在 **`s.withUserFileContext(ctx, tenantID, userID, filePath, ...)`** 内执行（细粒度单文件互斥 + 用户读锁）；
- `Sleep` / `Stop` / `Ensure` / `reapWorkspaces`：继续持有独占用户锁 **`s.withUserContext(ctx, tenantID, userID, ...)`**，天然与所有直连文件读写互斥；
- **休眠变更感知与离线脏卷回写（闭环跨节点迁移一致性）**：
  - 实查 [desktopd/sleep.go](../desktopd/sleep.go)，`prepareSleep` 仅在运行中 GUI 桌面进入休眠时触发 `syncFourVolumes`。若启用了 `Stage2Sleep` 且桌面已休眠，离线直连写入（`WriteFile` / `EditFile` / `UploadFile`）会使本地卷领先于对象存储快照；若此时发生跨节点迁移，离线改动可能丢失。
  - **机制闭环**：直连写入成功时递增 `s.volumeDirtyGen[tenant\x00user]`；当 `s.Stage2Sleep && s.VolumeSync != nil` 且 `volumeDirtyGen > lastSyncedGen` 时，后台 reaper 周期在 `withUserContext` 独占锁下直接触发一次无容器 `syncFourVolumes` 并推进 `lastSyncedGen`（**不唤醒桌面容器**），彻底封堵跨节点离线丢数据风险；
- **可选乐观并发校验**：为后续 GUI 在线编辑预留可选参数 `expected_mtime_ns` / `expected_sha256`，不匹配时返回结构化 `ErrFileConflict`。

#### 3.1.4 安全缩短无头工作区空闲回收（先补进程检测，再降超时）
实查 [desktopd/workspace.go](../desktopd/workspace.go) 发现，`reapWorkspaces` 目前仅检查 `workspaceUse` 时间戳与 `userBusy`，**不检测后台长驻进程**（如 `longjob`、dev server、后台构建），而 `desktopd/container_ops.go` 明确约定非屏幕 `bash` 留在 `maclaw-work-*` 中以保持其 `/tmp` 与 PID 可见。

因此分两步安全落地：
1. **增加活跃子进程检测 `workspaceHasActiveProcs(ctx, containerName)`**：
   - 在 `reapWorkspaces` 准备停止超时工作区前，执行 `docker top <name> -eo pid,comm,args`（或同等轻量命令），过滤掉容器自身 hold 进程（`PID 1` 的 `sh -c trap ... sleep infinity & wait` 及其 `sleep infinity` 子进程）；
   - 若存在任意其他存活进程，视为工作区仍有后台任务在运行，**跳过本次回收并刷新 `workspaceUse`**；
   - 若 `docker top` 调用本身失败，采取 **Fail-Safe（不回收）**，避免误杀。
2. **下调默认空闲超时**：
   - 在 Volume-Direct FS 与 `workspaceHasActiveProcs` 均通过单测后，将 [desktopd/sleep.go](../desktopd/sleep.go) 中 `WorkspaceIdleDefault` 从 `24 * time.Hour` 下调为 **`15 * time.Minute`**（仍保留 `DESKTOPD_WORKSPACE_MAX_IDLE` 环境变量随时覆写）；
   - 纯文件操作走直连时，不再调用 `noteToolUse` 刷新 `maclaw-work-*` 时间戳，彻底切断“读文件续命容器”的耦合。

#### 3.1.5 生产可观测性与灰度验证指标
为确保上线后可量化验证存算分离收益并快速定位降级原因，增加结构化诊断日志（严禁打印宿主机绝对挂载路径与文件内容）：
- `[desktopd] volume-fs hit op=<read|write|edit|list|bytes|link|upload> path=<logical_path> ms=<elapsed>`（采样或 debug 级）与回退原因计数（`disabled` / `non_linux` / `mountpoint_unavailable` / `outside_volume`）；
- `[desktopd] workspace-reap container=<name> action=<stopped|skipped_active_procs|skipped_busy> procs=<n>`：清晰记录工作区回收与后台进程保护命中情况；
- `[desktopd] volume-dirty-sync tenant=<t> user=<u> gen=<dirty>-><synced>`：记录 Stage-2 休眠态离线脏卷无容器回写。

---

### 3.2 Phase 2：`hub/internal/botfiles` SQLite 迁移 + 零唤醒 Workspace 视图

- **目标模块**：`hub/internal/botfiles/`、`hub/internal/httpapi/bot_files_handler.go`、`MaClawSrv/desktop_bot_files.go`、`guiapp/frontend`

#### 3.2.1 清除 `meta.json`，迁移至 SQLite 强类型关系表
当前 [hub/internal/botfiles/store.go](../hub/internal/botfiles/store.go) 使用 `Dir/<id>/meta.json` 存元数据，违反全局禁用 JSON 持久化规范且扫盘清理成本高。

在 `Store.Dir` 下初始化独立 SQLite 数据库 `botfiles.db`（开启 `WAL` 模式 + `busy_timeout = 5000ms`），建立强类型关系表：

```sql
CREATE TABLE IF NOT EXISTS bot_files (
    id              TEXT PRIMARY KEY,          -- 'bf_<23 hex>'
    tenant_id       TEXT NOT NULL,
    owner_user_id   TEXT NOT NULL,
    bot_id          TEXT NOT NULL DEFAULT '',
    bot_name        TEXT NOT NULL DEFAULT '',
    run_id          TEXT NOT NULL DEFAULT '',  -- 关联产出该文件的 run
    workspace_path  TEXT NOT NULL DEFAULT '',  -- 若来自工作区，记录源容器逻辑路径
    file_kind       TEXT NOT NULL DEFAULT 'relay', -- 'relay' (72h中转) | 'artifact' (持久交付产物)
    file_name       TEXT NOT NULL,
    mime_type       TEXT NOT NULL DEFAULT '',
    size_bytes      INTEGER NOT NULL,
    received_bytes  INTEGER NOT NULL DEFAULT 0,
    sha256          TEXT NOT NULL DEFAULT '',
    complete        INTEGER NOT NULL DEFAULT 0,
    upload_hash     TEXT NOT NULL,
    downloads       INTEGER NOT NULL DEFAULT 0,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    expires_at      INTEGER NOT NULL           -- 0 表示永不过期（artifact 按配额治理）
);

CREATE INDEX IF NOT EXISTS idx_bot_files_owner
    ON bot_files(tenant_id, owner_user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bot_files_bot
    ON bot_files(tenant_id, bot_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bot_files_expires
    ON bot_files(expires_at) WHERE expires_at > 0;
CREATE INDEX IF NOT EXISTS idx_bot_files_evict
    ON bot_files(complete, created_at ASC);
CREATE INDEX IF NOT EXISTS idx_bot_files_stale
    ON bot_files(complete, updated_at ASC) WHERE complete = 0;
```

- **幂等一次性迁移与性能收益**：`Store` 打开时扫描 `Dir/bf_*/meta.json`，在事务中执行 `INSERT OR IGNORE INTO bot_files (...)`，确认 `data` 文件存在且写入成功后，将旧 `meta.json` 改名为 `meta.json.migrated`（不触碰二进制载荷 `data` 与 `.sign-key`）；此后 `usedLocked()`（`SELECT COALESCE(SUM(size_bytes), 0)`）、`evictLocked()`（保持既有语义：**`WHERE complete = 1 ORDER BY created_at ASC`** 最早创建先淘汰）、`DeleteByBot` 与 `Sweep`（清理 `expires_at > 0 AND expires_at < now` 或 `complete = 0 AND updated_at < now - StaleUploadAfter`，跳过正在写入的 `s.writing[id]`，同步删除 SQLite 行与 `Dir/<id>` 目录）全部从 O(N) 扫盘读 JSON 降为 SQLite 索引查询，不再写任何 `.json`。
- **`expires_at = 0`（持久 `artifact`）签名与过期保护**：实查 [hub/internal/botfiles/store.go](../hub/internal/botfiles/store.go)，`Lookup()` 与 `SignedPath()` 目前无条件比较 `m.Expires`（零值会立即判过期）。引入 `expires_at = 0` 时，必须在 `Lookup()`、`SignedPath()` 与 `sweepLocked()` 显式以 `!m.Expires.IsZero()` 守卫，确保持久产物签名正常签发、不被误判 `ErrExpired`。
- **结构体字面量兼容与 Windows 文件锁约束**：实查 [hub/internal/httpapi/bot_admin_handler_test.go](../hub/internal/httpapi/bot_admin_handler_test.go) 存在 `&botfiles.Store{Dir: t.TempDir()}` 字面量构造，因此 `Store` 须采用懒加载 `ensureDB()` 保持零参构造兼容，并显式提供 `Close() error`（Hub 优雅退出时调用，单测通过 `t.Cleanup` 调用），防止 Windows CI 下 `t.TempDir()` 因 SQLite 句柄未关闭清理失败。

#### 3.2.2 零唤醒 Workspace 浏览 API（GUI 离线可读）
明确两类存储的语义边界：
- **Run Workspace（活工作区，位于 `desktopd` 持久卷）**：`/home/desktop/work/<bot>/<run>` 与 `/desktops/.scratch/maclaw-<bot>/run-<run>`；
- **Delivered Artifacts / Relay（交付快照，位于 Hub `bot_files`）**：通过 `deliver` 交付的正式文件与大文件中转。

在 Hub 新增两项只读代理接口（严格复用既有用户/租户鉴权与 `DeliverableContainerPath` 白名单校验）：
- `GET /api/v1/bots/:bot_id/workspace/tree?run_id=&path=` → 经 `desktoppool` 调 `desktopd` 结构化目录树直连接口（返回 `name / path / is_dir / size / mtime_unix` 数组，**不反解析 `ls -la` 文本、不唤醒桌面、不启动 `maclaw-work-*`**）；
- `GET /api/v1/bots/:bot_id/workspace/file?run_id=&path=` → 经 `desktoppool` 调 `desktopd` Volume-Direct `ReadDesktopLink` / 流式下载（受大小上限保护）。

---

### 3.3 Phase 3：Compute 按需附着契约统一与跨 Hub 产物共享（HubBus）

- **目标模块**：`corelib/desktop/session_capabilities.go`、`desktopd/capabilities.go`、`hub/internal/desktoppool/`、`corelib/hubbus/`

#### 3.3.1 扩展 `SessionCapabilities`（100% 向后兼容旧节点）
在 [corelib/desktop/session_capabilities.go](../corelib/desktop/session_capabilities.go) 新增两项结构化能力位：
- `SupportsVolumeDirectFS bool`：节点是否具备无容器卷直连文件能力（新版 Linux `desktopd` 实测挂载点可达后返回 `true`；旧版节点、`host` 与 `android` 自动推导为 `false`）；
- `SupportsHeadlessBash bool`：节点是否支持不唤醒 GUI 仅附着 `maclaw-work-*` 执行命令。

上层路由完全由结构化能力位驱动：
- **纯文件操作** + 路径在卷白名单内 + `SupportsVolumeDirectFS == true` → **State 层零容器直连**；
- **Shell / 编译 / 网络抓取** + `SupportsHeadlessBash == true` + GUI 未运行 → **按需附着 `maclaw-work-*`**；
- **浏览器 / 截图 / 键鼠交互** → **按需附着 `maclaw-desktop-*` / `host` / `android`**。

#### 3.3.2 跨 Hub 工作区/产物共享严格走 HubBus
跨 Hub 协作（如 Hub A 开发 Bot 将产物交接给 Hub B 测试 Bot）时：
- **控制面**：严格经 HubBus（`asset_share` / `collab`）完成四维权限校验，签发短时效 `DataGrantTicket` 与源 Hub `DirectURL`；
- **数据面**：目标 Hub/Bot 默认凭票据直连源 Hub 下载；源 Hub 位于 NAT 后不可直连时自动降级走 HubCenter 限流中转。

---

## 4. 风险矩阵与回滚开关

| 风险点 | 根因与防护措施 | 回滚开关 |
| :--- | :--- | :--- |
| 卷内符号链接指向宿主机敏感文件 | `EvalSymlinks` 后强制前缀校验 `mountpoint + "/"`；`ReadDesktopLink` 叠加 `DeliverableContainerPath` 拒绝隐藏目录与越界目录；写操作先 `Lstat` 拦截软链目标 | `DESKTOPD_VOLUME_DIRECT_FS=0` 一键回退 `docker exec` |
| 非 Linux 开发机或容器化 `desktopd` 无法访问 `/var/lib/docker/volumes` | `resolveVolumeMount` 探针校验 `GOOS==linux` + `os.Stat(mp).IsDir()`，不可达时静默回退 `toolContainer()`，零报错 | 自动降级，无需人工介入 |
| 宿主机写文件导致容器内权限不匹配 | 动态读取卷根目录 `stat` 的 `uid:gid` 按需 `Chown`（兼容当前 `root` 容器与未来非 root 镜像） | `DESKTOPD_VOLUME_DIRECT_FS=0` |
| 缩短 `WorkspaceIdleDefault` 误杀后台长任务 | `reapWorkspaces` 必须先通过 `workspaceHasActiveProcs`（`docker top` 过滤 hold 进程）确认无业务子进程；检测失败 Fail-Safe 不回收 | `DESKTOPD_WORKSPACE_MAX_IDLE=24h` 随时恢复 |
| 离线写盘与 Stage-2 `Sleep()` 刷盘竞态 / 跨节点丢写 | 复用既有 `withUserReadContext` / `withUserFileContext` / `withUserContext` 锁互斥；递增 `volumeDirtyGen`，reaper 对休眠态脏卷无容器触发 `syncFourVolumes` 推进 `lastSyncedGen` | `DESKTOPD_VOLUME_DIRECT_FS=0` |
| `botfiles` SQLite 迁移中断或 Windows 测试目录句柄占用 | 事务内 `INSERT OR IGNORE` 幂等导入，成功后改名 `meta.json.migrated`；`Store` 提供 `ensureDB()` 懒初始化 + `Close()` 显式释放句柄 | 保留只读回退期一个发布周期 |

---

## 5. 分阶段实施与验收标准

| 阶段 | 交付范围 | 核心单测与验收标准 |
| :--- | :--- | :--- |
| **Phase 1（优先，高 ROI）** | `desktopd` Volume-Direct FS（读/写/改/列/取字节/链接/流式上传）+ 软链防逃逸 + 动态属主继承 + `workspaceHasActiveProcs` 后台进程保护 + `WorkspaceIdleDefault` 降至 15m | 1. 桌面与 `maclaw-work-*` 均停止时，调用 `/v1/desktops/file`（`read/write/edit/list/bytes/link`）成功且**零容器启动**；<br>2. 软链逃逸（`../`、绝对软链、嵌套软链、隐藏目录软链）单测 100% 拒绝；<br>3. `maclaw-work-*` 存在后台 `sleep`/构建子进程时，`reapWorkspaces` 超过 15m 也不误杀；进程退出并空闲 15m 后正常回收；<br>4. 卷外路径及非 Linux 环境自动回退容器路径，既有 `file_case_test.go`、`workspace_test.go`、`sleep_test.go` 全绿。 |
| **Phase 2（规范与体验）** | `hub/internal/botfiles` SQLite 迁移（清零 `meta.json`）+ `bot_files` 关联 `run_id/workspace_path` + 零唤醒 Workspace 浏览 API + GUI 展示 | 1. 旧 `meta.json` 启动自动幂等迁入 `botfiles.db` 并改名归档；<br>2. 桌面休眠状态下，GUI 浏览/下载 Bot 工作区文件耗时 < 500ms 且零容器唤醒；<br>3. 新增/修改零 `.json` 持久化写入。 |
| **Phase 3（统一与跨 Hub）** | `SessionCapabilities` 扩展（`SupportsVolumeDirectFS` / `SupportsHeadlessBash`）+ 跨 Hub 产物引用走 HubBus `DataGrantTicket` | 1. 旧版 `desktopd` / `host` / `android` 节点 100% 向后兼容；<br>2. 跨 Hub 产物传递全程走 HubBus 控制面 + 直连/降级中转数据面。 |

---

## 6. 实现对照与查缺补漏（v2.0，2027-01-02）

### 6.1 已落地并验证

| 项 | 实际落地文件 | 验证状态 |
| :--- | :--- | :--- |
| `desktopd` Volume-Direct FS（`read/write/edit/list/bytes/link/upload/stream` + `BotUserSep` 归一化 + 软链防逃逸 + 动态属主 + 错误路径脱敏） | `desktopd/volume_fs.go`、`desktopd/volume_fs_unix.go`、`desktopd/volume_fs_other.go`、`desktopd/container_ops.go`、`desktopd/http.go` | 单测通过；Linux `desktopd` 与测试二进制交叉编译通过 |
| `desktop.RunWorkDir` 路径单一真相源（`bot` 清洗 + `run[:12]` 截断 + 防 `.`/`..`） | `corelib/desktop/container_ops.go`、`corelib/desktop/workdir_test.go`、`MaClawSrv/desktop_workdir.go`、`hub/internal/httpapi/bot_workspace_handler.go` | 单测通过（`TestRunWorkDir`、`TestDesktopWorkdir*`） |
| `workspaceHasActiveProcs` 后台进程保护（精确匹配 PID 1 hold 进程）+ `WorkspaceIdleDefault = 15m` | `desktopd/workspace.go`、`desktopd/sleep.go`、`desktopd/idle_timeout_test.go`、`desktopd/workspace_test.go` | 单测通过 |
| Stage-2 休眠态离线脏卷无容器回写（`volumeDirtyGen` / `lastSyncedGen`） | `desktopd/volume_fs.go`、`desktopd/reaper.go`、`desktopd/service.go` | 专项单测通过（`TestSyncDirtySleepingVolumesFlushesWithoutWaking`） |
| `hub/internal/botfiles` SQLite 迁移（`botfiles.db` + 幂等 `meta.json` 归档 + `expires_at = 0` 守卫 + `CreateWithSource` + `upsertMeta` 溯源更新 + `Close()`） | `hub/internal/botfiles/store.go`、`store_sqlite_test.go`、`store_test.go`、`hub/internal/httpapi/bot_files_handler.go`、`hub/cmd/hub/main.go` | 单测通过（8/8）；`hub` 主程序编译通过 |
| 产物溯源全链路透传（`MaClawSrv` → `Hub SQLite` → `Hub API`） | `MaClawSrv/desktop_bot_files.go`（`botFileStoreFromDesktop` 传 `workspace_path` + `artifact`）、`hub/internal/httpapi/bot_files_handler.go`（`botFileInfo` 输出溯源字段） | 编译与单测通过 |
| Hub 零唤醒 Workspace 浏览与流式下载接口（含共享 Bot 回退 `/work/main`、空目录返回 `200 []`、`nosniff`、`Content-Disposition` 安全编码） | `hub/internal/desktoppool/pool.go`、`hub/internal/httpapi/bot_workspace_handler.go`、`bot_workspace_handler_test.go`、`hub/internal/httpapi/router.go` | 端到端单测通过 |
| `guiapp` Go 绑定 + `guiapp/frontend` 离线云端工作区浏览表格（挂载于「产出物」Tab 下方，含 `reqIdRef` 防竞态、上级/刷新、下载并打开） | `guiapp/desktop_bot_workspace.go`、`desktop_bot_workspace_test.go`、`App.d.ts` / `App.js`、`DesktopBotCloudWorkspace.tsx`、`DesktopBotCloudWorkspace.test.tsx`、`DesktopBotWorkspace.tsx` | Go 单测与 Vitest（2/2）通过 |
| `SessionCapabilities` / `Capabilities` 扩展（`VolumeDirectFS`、`HeadlessBash`） | `corelib/desktop/session_capabilities.go`、`corelib/desktop/capabilities.go`、`desktopd/capabilities.go` | 编译与 `go vet` 通过 |

### 6.2 剩余待后续迭代项

1. **Linux CI 实跑软链逃逸单测**：Windows 下无符号链接权限，`TestVolumeDirectFSBlocksSymlinkEscapeAndRedactsHostPath` 被跳过，需在 Linux CI 环境实跑确认（含中间目录软链与悬空软链写入）。
2. **乐观并发校验（`expected_mtime_ns` / `expected_sha256`）**：为后续 GUI 在线编辑工作区文件预留，当前 `WriteFile` / `EditFile` 尚未暴露该可选参数。
3. **跨 Hub HubBus `DataGrantTicket` 共享与能力位路由消费**：`SessionCapabilities` 新增字段已就绪，跨 Hub 产物共享票据通道与上层基于 `SupportsVolumeDirectFS` 的显式分流仍待后续联调。

