# LLM 提示缓存服务改进设计（共享实现、命中日志与默认开启）

## 1. 背景

本机 `~/.maclaw/logs/maclaw.log` 中的 `[llm_cache]` 记录此前只有跳过事件：17 次
`config_disabled_or_unavailable`、3 次 `official_hub_bypass`，没有任何 `hit` /
`miss` / `stored`。本地缓存默认关闭且 `~/.maclaw/llm_prompt_cache` 目录不存在，
缓存命中率为 0。

同时对本地缓存、Hub、HubCenter、CodegenProxy 的代码审查发现：

- 缓存键规范化、可缓存判定在多处重复实现，规则不一致。
- `hub/internal/llmcache/cache.go` 复制了一套完整的内存 LRU + 两级缓存逻辑。
- 带 `logprobs` / `top_logprobs` 的请求可能被缓存，但命中后合成的 SSE 不包含
  logprobs，返回结构与请求不一致。
- 持久层返回刚过期的条目时仍会被提升进内存并返回。
- 本地缓存 singleflight 的等待者在 leader 失败时直接复用错误，而不是自行回源。
- 缺少统一、可 grep 的逐请求命中状态日志。
- GUI 默认配置仍关闭缓存服务。

## 2. 目标与原则

1. **一份代码，多处复用**：缓存键、参数规范化、可缓存判定、响应可存储判定和两级
   缓存引擎只保留一份实现；Hub、HubCenter、本地、CodegenProxy 只做适配与接入。
2. **正确性优先**：不能复现的请求不缓存；过期、无效或会破坏响应结构的条目不返回、
   不写入。
3. **提升命中率**：消除不影响结果的差异（`cache_control`、单文本块表示差异、默认
   确定性参数等）造成的裂键。
4. **可观测性**：缓存启用时每一层以统一格式记录每次请求的命中状态与原因，且不记录
   prompt / completion 内容。
5. **共享默认值**：桌面端、Hub、HubCenter 的缓存默认配置同源，避免漂移。

## 3. 单一实现与职责边界

| 能力 | 唯一实现位置 | 复用方 |
| --- | --- | --- |
| 可缓存判定（含 `logprobs` 拒绝）、参数规范化、缓存键生成、响应可存储判定 | `corelib/llm_prompt_cache.go` | 本地缓存、Hub、HubCenter、CodegenProxy |
| 两级缓存引擎（内存 LRU + 持久层接口、过期处理、租户/范围清理） | `corelib/llmpool/cache.go` | Hub 通过轻量适配层复用；HubCenter、CodegenProxy 直接使用 |
| 本地文件型响应缓存与 singleflight | `corelib/llm_prompt_response_cache.go` | 桌面端本地缓存 |
| 统一 `[llm_cache]` 状态日志格式 | `corelib/llm_prompt_cache_log.go` | 本地、Hub、HubCenter、CodegenProxy |

`hub/internal/llmcache/cache.go` 仅做 `store.LLMPromptCacheEntry` ↔
`llmpool.CacheEntry` 转换与租户清理规则，保留 `Config` / `Status` 类型别名以兼容
现有调用方与测试。

## 4. 改进内容

### 4.1 正确性与缓存质量

- **拒绝无法复现的请求**：`logprobs=true` 或 `top_logprobs > 0` 在
  `LLMPromptCacheable` 中返回不可缓存（reason=`logprobs`）。
- **丢弃过期持久层条目**：`llmpool.Cache.Get` 发现持久层条目已过期时删除并返回
  miss；`Put` 跳过已过期条目。
- **singleflight 失败不扩散**：leader 失败时等待者不再直接复用错误，而是循环等待并
  接棒，由其中一个等待者成为新 leader 继续填充并写入缓存；只有等待超时才各自
  独立回源，避免 N 个等待者同时惊群。
- **HubCenter 写缓存前校验响应**：使用共享 `LLMPromptCacheShouldStore`，非 2xx、
  空响应、非法 JSON、工具调用响应、超过大小上限的响应记录 `store_skipped` 并跳过
  写入，避免缓存污染。
- **共享响应形态校验**：`LLMPromptCacheShouldStore` 合并为一次 JSON 解析，并只接受
  可识别的补全响应包络（非空 `choices`、Responses API 非空 `output` 或 Anthropic
  `type=message`）；HTTP 200 返回的错误对象、空 choices 等返回 `invalid_response`，
  防止把上游软错误缓存后污染后续命中。
- **Hub 损坏缓存降级为未命中**：缓存读取报错、缓存条目 JSON 损坏或旧条目已不符合
  当前存储策略（如旧工具调用/非 2xx 条目）时不再让 LLM 请求失败，而是删除该条目
  并按 miss 回源。
- **CodegenProxy 大响应不再被截断**：可缓存的非流式响应超过 2MB 上限时，不再把
  读取上限内的截断内容写给客户端；改为完整透传剩余响应体（模型别名改写路径在
  10MB 界内合并改写），跳过写入并记录 `too_large`，同时从尾部正确补提取用量。
- **CodegenProxy 只缓存 chat.completion 形态**：拒绝缺少非空 `choices` 的 200 JSON
  （如错误对象或 Responses 形态），避免错误负载进入精确匹配缓存。
- **本地默认启用**：`DefaultLLMPromptCacheConfig().Enabled` 改为 `true`；配置
  解析时先播种默认值，部分 `llm_prompt_cache` 配置仍默认启用，显式
  `"enabled": false` 保持关闭。
- **前端默认启用**：`LLMCacheSettingsPanel` 的默认配置 `enabled` 同步改为
  `true`，配置字段缺失时保存补丁也保持启用。

### 4.2 命中率与规范化

- 规范化递归剥离 `cache_control`（Anthropic system/content/tools 断点提示不改变
  补全结果，不应导致裂键）。
- 将单个纯文本块的 `content` / `system` 数组折叠为等价字符串，兼容不同 SDK 的
  序列化差异；多段或非文本内容保持数组语义。
- HubCenter 改用 `corelib.LLMPromptCacheable` + `NormalizeLLMPromptCacheBody`
  生成服务组缓存键：不可缓存请求返回空 key，读写两个方向都跳过。
- HubCenter 读写在统一使用请求级 `model` 生成缓存键：此前写入使用路由解析后的
  `logicalModel`，官方档位或质量回退路由使两者不一致时条目会写在一个永远查不到
  的键下，命中率恒为 0。
- Hub 的缓存默认值（TTL、内存/磁盘上限、规范化开关等）改为从
  `corelib.DefaultLLMPromptCacheConfig()` 派生，桌面端 / Hub / HubCenter 共享同一
  组默认值。

### 4.3 效率与资源治理

- Hub 删除重复 LRU 实现，改为复用 `corelib/llmpool.Cache`。
- `llmpool.Cache` 新增 `TrimDiskToBytes` 与 `PurgeMatching`，供 Hub 租户清理等
  场景复用。
- 本地缓存 `pruneDisk` 改为仅读取文件元数据按大小/修改时间淘汰，并顺带清理残留
  临时文件；过期清理由 `DeleteExpired` / `Maintain`（写入时节流 `MaybeMaintain`）
  与读取命中时的过期删除负责，避免每次写入都全量 JSON 解析目录。
- Hub 请求链路用 `hubPromptCachePlan` 收敛每请求的缓存判定、键生成与规范化请求体：
  forward 阶段只判定一次并复用键记录 hit/miss/skip，execute 在应用输出上限后复用
  计划做内层查询与写入，运行时指标不再按判定次数重复累计，也不重复规范化大消息数组。
- `llmpool.Cache.Put` 先克隆内存副本再把独立克隆交给持久层，去掉重复克隆的同时避免
  `getMemory` 修改 `AccessedAt` / `HitCount` 与持久化写入竞争；`Get` 命中时也复用同一
  时间戳判断过期。

### 4.4 可观测性：统一 `[llm_cache]` 状态日志

格式（`corelib.LogLLMPromptCacheEvent`）：

```text
[llm_cache] component=local|hub|hubcenter|codegenproxy event=... hit=true|false
protocol=... provider="..." model="..." requested_model="..." group="..." tenant="..."
request="..." key=... stream=... bytes=... reason=...
```

- 字段值会清洗换行/引号并限制长度，key 自动截断；不记录 prompt/completion 内容。
- 事件包括 `hit`、`shared_hit`、`miss`、`skip`、`stored`、`store_skipped`、
  `store_failed`。
- 本地缓存原有事件日志补充 `component=local` 与显式 `hit=`；`skip` 也补齐
  `hit=false`。
- Hub、HubCenter 接入命中、未命中、跳过、写入、写入跳过与写入失败日志；Hub 对不可
  缓存请求记录 `skip` 及共享判定给出的原因。
- CodegenProxy chat / responses 的命中、共享命中、未命中、跳过与写入接入统一格式；
  保留旧 `cache store skipped` 文本以兼容 TigerProxy 日志过滤。

### 4.5 默认开启语义

- 新安装与未显式关闭的配置默认启用缓存。
- 旧版本已显式持久化 `enabled: false` 的配置当前保持关闭（尊重显式选择，不自动
  覆盖）；如需为旧安装一次性开启，应增加带迁移标记的迁移逻辑（见第 7 节）。

## 5. 本次复审补齐的缺口

在按上述设计逐项对照当前工作区后，补齐了：

1. 前端 `LLMCacheSettingsPanel.tsx` 默认 `enabled: true`（此前后端已改，前端仍为
   `false`）。
2. HubCenter 写缓存前补齐共享响应可存储判定与 `store_skipped` 日志。
3. Hub 对不可缓存请求补齐 `skip` 状态日志（含具体 reason）。
4. Hub 默认缓存配置改为从 corelib 默认值派生，消除默认值漂移。
5. 对应的回归测试：前端默认启用保存测试、HubCenter 工具调用响应不缓存测试、Hub
   默认值与 corelib 同源测试。

### 5.1 默认开启安全性复审（确认不影响现有 LLM 请求）

针对「默认打开缓存服务不会影响现在的 LLM 请求」逐端复核并修复：

1. **本地（guiapp）跨模型命中**：`localLLMCacheScope` 原来在默认
   `IgnoreModelField=true` 时完全不包含 `cfg.Model`，同一 provider URL 下切换模型
   会命中旧模型缓存。现改为键作用域**始终包含配置模型**，`IgnoreModelField` 只影响
   请求体中的 `model` 字段是否剥离。
2. **Hub 输出上限与缓存键**：`forwardAuthorizedModelRequestWithCache` 现在先应用
   `applySelectedModelOutputCeiling` 再做 `planHubPromptCache`，使外层查缓存、日志与
   内层写缓存使用同一规范化键。
3. **CodegenProxy**：chat 与 `/responses` 统一使用 `promptCacheOptions()`
   （`IgnoreUserField=true`、`IgnoreMetadataField=true`）解析键，消除 user/metadata
   噪声导致的键漂移；chat 路由只解析一次 JSON 并以 `stream` 布尔字段判断流式，不再
   用 `"stream":true` 子串探测（提示词引用该文本会误判）；chat 与 responses 命中路径
   先用 `validatePromptCacheChatPayload` 校验，非法条目删除后按 miss 继续。
4. **HubCenter**：读取缓存后先 `LLMPromptCacheShouldStore(..., http.StatusOK)`
   校验，非法条目删除并记录 `invalid_cached_response:<reason>` 按 miss 处理。
5. **共享采样判定**：`best_of>1`（`multi_choice`）与 `top_k>0`（`top_k`）绕过缓存，
   `NormalizeDeterministicParams` 不再剥离 `best_of`。
6. **本地磁盘缓存清理**：`pruneDisk` 保护本次刚写入的文件不被自身误删；陈旧临时文件
   仅在超过 1 小时后清理，避免删除并发写入中的临时文件；`writeDisk` 超过
   `DiskMaxBytes` 直接放弃写入。

### 5.2 增量复审（性能与边界加固）

1. **Hub 单次计划复用**：`forwardAuthorizedModelRequestWithCache` 把已算好的
   `hubPromptCachePlan` 直接交给 `executeAuthorizedModelRequestWithPlan`，缓存未命中时
   不再二次应用输出上限、二次规范化请求体和二次 SHA-256，只在 fallback 换模型时重算。
2. **响应形态校验轻量化**：`LLMPromptCacheShouldStoreWithLimit` 改为解码只含
   `choices[].finish_reason` / `message.tool_calls` / `output[].type` / `type` /
   `content` 的轻量结构体，避免为最大 2 MB 的响应构造完整 `map[string]any`。
3. **缓存键指纹单次编码**：`LLMPromptCacheKeyFromNormalized` 直接拼出与
   `json.Marshal(map[string]any{...})` 字节一致的指纹并哈希，去掉对整包规范化请求体的
   第二次序列化拷贝；新增等价性测试固定输出。
4. **本地空目录保护**：`LLMPromptResponseCache` 在 `dir` 为空时只使用内存层，
   `Delete` / `readDisk` / `touchDisk` / `writeDisk` / `pruneDisk` 均不再触碰进程
   当前工作目录。
5. **HubCenter 缓存 TTL**：写入条目时设置 `ExpiresAt = now + 共享默认 TTL（1800s）`，
   长时间运行的 HubCenter 不再无限期返回同一份缓存回答。
6. **租户缓存键日志**：`tenant:<id>:llm_resp_<hash>` 形式的键保留前缀与尾部哈希，
   避免此前截断到 16 字节后无法区分不同条目。

### 5.3 第三轮复审（重试缓存与列表查询）

1. **CodegenProxy `/responses` 压缩重试不缓存**：`handleOpenAIResponses` 在压缩重试
   替换请求体后置 `retried = true`，非流式写缓存条件增加 `!retried`，流式通过
   `allowCacheStore=false` 禁止把重试结果写入原始请求键。此前重试成功后会把压缩
   请求的响应存到原始请求的 `cacheKey` 下，后续相同原始请求会命中错误回答。
2. **Hub 缓存列表不再读取 payload**：`llmPromptCacheRepo.ListRecent` 的 SELECT 去掉
   `payload` 列，`ListRecent` 只返回元数据（`Payload` 为 nil）；管理端 entries 列表
   仍只需元数据，完整响应通过 `Get` 获取，避免单次列表读取最多 100×2MB 的 BLOB。

本轮新增测试：

- `corelib/codegenproxy/responses_retry_cache_test.go`：
  `TestOpenAIResponsesCompactRetryDoesNotStorePromptCache`（覆盖非流式与流式，
  重复请求均 MISS 且每次触发一次压缩重试）
- `hub/internal/store/sqlite/llm_prompt_cache_list_test.go`：
  `TestLLMPromptCacheRepositoryListRecentOmitsPayload`

本轮验证（全部通过）：

- `go test ./corelib/codegenproxy -count=1 -timeout 10m`
- `go test ./hub/internal/store/sqlite -count=1 -timeout 10m`
- `go test ./hub/internal/llmcache -count=1 -timeout 5m`
- `go test ./hub/internal/httpapi -run 'TestLLMPromptCache|TestPromptCache|TestHubLLMPromptCache|TestGetHubLLMPromptCache' -count=1 -timeout 15m`

### 5.4 第四轮修复（管理端只读、计数、大小上限与降级）

1. **Hub 管理端详情不再伪造命中**：新增可选的 `llmPromptCacheRepo.Peek`（读取条目但不更新
   `hit_count` / `accessed_at`，仍会清理已过期条目），`GetHubLLMPromptCacheEntryHandler`
   优先使用 `Peek`，兼容未实现该方法的仓库回退到 `Get`。
2. **`llmpool.Cache.DeleteExpired` 返回两层合计删除数**：`deleteExpiredMemory` 返回内存层
   删除数量，`DeleteExpired` 在接入仓库时返回内存数 + 磁盘数，未接入仓库时返回内存数，
   与 `Purge` 语义一致。
3. **本地响应缓存执行单条目 2MB 上限**：`LLMPromptResponseCache.Set` 拒绝超过
   `DefaultLLMPromptCacheMaxResponseBytes` 的响应；本地非流式/流式路径在存储前也检查
   大小并记录 `store_too_large` / `store_skipped`，避免 2MB 以上响应占用默认 8MB/64MB 配额。
4. **Hub 缓存计划错误降级**：`planHubPromptCache` 在缓存键派生失败时返回
   `cacheable=false`（`reason=key_error:...`）而不是向调用方返回错误，保证缓存故障不会
   让上游 LLM 请求失败；指标按 bypass 计数。
5. **HubCenter 缓存日志保留流式标记**：`ProxyRequest` 在剥离 `stream` 字段前记录
   `requestedStream`，`logHubCenterPromptCacheEvent` 通过 `proxyRequestStreaming` 读取该
   字段并兼容请求体标记，日志 `stream=` 不再恒为 false。
6. **Hub 管理端租户列表避免饥饿**：`llmPromptCacheRepo.ListRecentForTenant` 在 SQL 中按
   `tenant:<id>:` 前缀范围（默认租户用 `NOT LIKE 'tenant:%'`）查询最近条目，
   `GetHubLLMPromptCacheEntriesHandler` 对租户管理员或有 `tenant_id` 筛选的全局管理员
   优先调用该方法，避免繁忙租户占满固定 100 条窗口挤掉其他租户条目。

本轮新增测试：

- `corelib/llmpool/cache_test.go`：`TestCacheDeleteExpiredCountsBothLayers`
- `corelib/llm_prompt_response_cache_test.go`：`TestLLMPromptResponseCacheSetRejectsOversizedBody`
- `guiapp/local_llm_cache_test.go`：`TestLocalLLMCacheSkipsOversizedResponse`
- `hub/internal/store/sqlite/llm_prompt_cache_repo_test.go`：
  `TestLLMPromptCacheRepositoryPeekDoesNotMutateStats`、`TestLLMPromptCacheRepositoryListRecentForTenant`
- `hub/internal/httpapi/hub_llm_handlers_test.go`：详情测试补充统计不变断言、
  `TestGetHubLLMPromptCacheEntriesHandlerTenantListNotStarved`
- `hub/internal/httpapi/llm_prompt_cache_test.go`：`TestPlanHubPromptCacheDegradesKeyErrorToSkip`
- `hubcenter/internal/llmservice/prompt_cache_key_test.go`：`TestProxyRequestStreamingSurvivesStreamFieldRemoval`

本轮验证（全部通过）：

- `go test ./corelib/llmpool -run "TestCache" -count=1 -timeout 5m`
- `go test ./corelib -run "TestLLMPromptCache|TestLLMPromptResponseCache" -count=1 -timeout 10m`
- `go test ./hub/internal/store/sqlite -run "TestLLMPromptCacheRepository" -count=1 -timeout 10m`
- `go test ./hubcenter/internal/llmservice -run "TestProxyRequestStreaming|TestHandleProxyRequest|TestBuildServiceGroupCacheKey" -count=1 -timeout 10m`
- `go test ./hub/internal/httpapi -run "TestPlanHubPromptCache|TestGetHubLLMPromptCache|TestLLMPromptCache|TestPromptCache|TestHubLLMPromptCache" -count=1 -timeout 15m`
- `go test ./guiapp -run "TestLocalLLMCache" -count=1 -timeout 20m`
- `git diff --check` 无输出

## 6. 验证记录

已执行并通过：

- `go test ./corelib ./corelib/config ./corelib/llmpool ./hub/internal/llmcache ./hubcenter/internal/llmservice -count=1 -timeout 15m`
- `go test ./corelib/codegenproxy -count=1 -timeout 10m`（全包通过，含大响应透传与
  缓存响应形态测试）
- `go test ./hub/internal/httpapi -run 'TestLLMPromptCache|TestDefaultHubLLMPromptCacheConfigSharesCoreDefaults|TestPutCachedAuthorizedModelResponse|TestHubLLMPromptCache|TestGetHubLLMPromptCache|TestForwardAuthorizedModel' -count=1 -timeout 20m`
- `go test ./guiapp -run 'TestLocalLLMCache|TestSaveConfigMigratesLLMCacheDirOnChange|TestPatchConfig' -count=1 -timeout 20m`（连续两次通过）
- `vitest run src/components/settings/__tests__/LLMCacheSettingsPanel.test.tsx`（9 项通过）
- `vitest run src/components/ai/__tests__/AssistantQuickSettingsBar.test.tsx src/config/__tests__/settingsTabConfig.test.ts`（47 项通过）

新增/更新的测试文件：

- `corelib/llm_prompt_cache_shared_test.go`
- `corelib/llm_prompt_cache_log_test.go`
- `corelib/llmpool/cache_test.go`
- `corelib/llm_prompt_cache_test.go`
- `hub/internal/llmcache/cache_expired_test.go`
- `hubcenter/internal/llmservice/prompt_cache_key_test.go`（含读写键一致性回归测试
  `TestHandleProxyRequestCacheHitWhenRouteLogicalModelDiffers`，已验证旧写入键下会失败）
- `corelib/codegenproxy/cache_oversize_test.go` 与 `prompt_cache_flight_test.go`
  （大响应完整透传、非 chat.completion 形态拒绝存储）
- `hub/internal/httpapi/llm_prompt_cache_test.go`（损坏/无效缓存条目降级 miss 并删除、
  缓存读取异常降级 miss）
- `corelib/llm_prompt_cache_test.go`（HTTP 200 错误对象与空 choices 判定为
  `invalid_response`）
- `hub/internal/httpapi/llm_prompt_cache_test.go`
- `guiapp/local_llm_cache_test.go`
- `guiapp/frontend/src/components/settings/__tests__/LLMCacheSettingsPanel.test.tsx`
- `guiapp/local_llm_cache_test.go`（本轮新增 `TestLocalLLMCacheModelAlwaysScopesKey`、
  `TestLocalLLMCacheDoesNotServeAnotherModelFromCache`）
- `corelib/codegenproxy/prompt_cache_flight_test.go`（本轮新增
  `TestOpenAIChatPromptCacheIgnoresUserAndMetadata`、
  `TestOpenAIChatPromptCacheQuotedStreamTextStillCaches`、
  `TestValidatePromptCacheChatPayload`）
- `hubcenter/internal/llmservice/prompt_cache_key_test.go`（本轮新增
  `TestHandleProxyRequestDropsInvalidCachedPayload`）
- `corelib/llm_prompt_cache_test.go`（本轮新增 `TestLLMPromptCacheNormalizeDropsDefaultBestOf`）
- `corelib/llm_prompt_response_cache_test.go`（本轮新增 temp 文件时限与 protectedPath 保护测试）

本轮最终复跑结果（全部通过）：

- `go test ./corelib -run "TestLLMPromptCache|TestLLMPromptResponseCache" -count=1`
- `go test ./corelib/codegenproxy -count=1`
- `go test ./hubcenter/internal/llmservice -run "TestBuildServiceGroupCacheKey|TestHandleProxyRequest|TestHandleProxyRequestCacheHitWhenRouteLogicalModelDiffers" -count=1`
- `go test ./hub/internal/httpapi -run "TestLLMPromptCache|TestPromptCache|TestForwardAuthorizedModel|TestHubLLMPromptCache|TestGetHubLLMPromptCache" -count=1`
- `go test ./guiapp -run "TestLocalLLMCache" -count=1`
- `git diff --check` 无输出

增量复审补充测试：

- `corelib/llm_prompt_cache_test.go`：`TestLLMPromptCacheShouldStoreCompletionShapes`、
  `TestLLMPromptCacheKeyMatchesFingerprintJSON`
- `corelib/llm_prompt_response_cache_test.go`：`TestLLMPromptResponseCacheEmptyDirIsMemoryOnly`
- `corelib/llm_prompt_cache_log_test.go`：`TestFormatLLMPromptCacheLogEventKeepsTenantKeyTail`
- `hubcenter/internal/llmservice/prompt_cache_key_test.go`：缓存命中回归测试补
  `ExpiresAt` 断言

## 7. 边界与后续建议

- `IgnoreModelField` 默认仍为 `true`（沿用既有配置语义），但它现在只控制请求体
  中的 `model` 字段是否剥离；缓存键作用域始终包含配置模型，跨模型不会互相命中。
- HubCenter 内存缓存条目已按共享默认 TTL（1800s）写入 `ExpiresAt`，同时仍受
  256 条 / 16MB 的 LRU 上限约束；重启后缓存不保留，如需跨重启命中可接入
  `CacheRepository`。
- 旧配置中显式 `enabled: false` 不自动迁移；若确需旧安装默认开启，可参考
  `ApplySharedAgentLoopMigration` 增加带 `*_migrated` 标记的一次性迁移。
- HubCenter 缓存目前只使用 `llmpool.Cache` 的进程内内存层（未接持久化 repository），
  重启后缓存不保留；需要跨重启命中时可接入 `llmpool.CacheRepository`。
- 本地 `pruneDisk` 已改为元数据快速路径，过期文件清理依赖读取命中、
  `DeleteExpired` / `Maintain`；长期无写入且无读取的目录不会主动清理过期文件。
