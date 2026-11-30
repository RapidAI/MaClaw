# 表格导入的数据管理层与业务本体

| 项 | 值 |
| --- | --- |
| 作者 | MaClaw |
| 日期 | 2026-11-30 |
| 状态 | Draft |
| 范围 | 桌面与本地服务共用的知识库 SQLite；不新增进程，不引入 Postgres |

## 概述

知识库已经能把 CSV / XLS / XLSX 写成 `kb_tables`、`kb_columns`、`kb_rows`、`kb_cells`，并用 `SearchStructured` 按单元格过滤出行。它不会做合计，不会把「销售额」认成某一列，也不会在刷新后保住列 id。本设计在**导入过该工作簿字节的那一份 SQLite** 上加两层：一层是盖在现有 `kb_*` 上的稳定数据集身份，一层是只指向这些数据集的业务本体（术语、连接、已确认指标）。四个调用面打开的是个人库：`guiapp/app_knowledge.go` 的 `openKnowledgeStore`。企业缓存是另一份文件，`enterpriseknowledge.KnowledgeDBPath` 指向 `enterprise_knowledge.db`。v1 不在那份文件里物化格子。

本体在导入事务提交之后自动起草。人确认指标之后，桌面助手、编程子代理、桌面 bot 和 MCP 在个人库上走同一条无过滤聚合。`group_by` 为空表示一个合计。v1 编不出的过滤返回明确的 `filter_unsupported`，已确认度量禁止退回文档检索去编一个数。只命中建议稿的普通句子仍可走散文检索。

已确认本体**文档**随现有知识分享和企业数字资产库发布，不另建资产类型。文档运输不创建 `kb_cells`。个人库基线的写入者是桌面 `App.ensureEnterpriseSyncAgent`（附带文件落地后经 `openKnowledgeStore` upsert）和 `KnowledgeImportHubShare`。电子表格提交在个人库基线的 `source_content_hash` 等于新来源 `content_hash` 时调用同一次 `RebindPublishedOntology`。`OntologyAsk` 只有在这次重新绑定已经把冻结列键对上个人库存活列时，才返回一个数。

文件仍是事实来源。没有单元格 CRUD，没有用户自建表，没有在写入时强制的主键/外键。NVIDIA Auto Ontology 只作为先例，不嵌入、不重写其仓库连接器。

## 背景与现状

### 三套不能混用的图

2026-10 修订（`docs/maclaw-knowledge-brain-design-zh.md`）已经把召回单位收成正文节点和表格行。卡片上的 `claim` 是主张，不是业务术语。`Fact`（`corelib/knowledge/types.go`）和 `kbFactGraphEdges`（`corelib/knowledge/structured_fact_graph.go`）是查询时从卡片主张投影出来的主谓宾，图边 id 由 `NewID("kgedge")` 现算，不是持久化的实体图。工具能力本体 `corelib/tool/capability_ontology.go` 的 `CapabilityKnowledgeReadLocal`（`knowledge.read.local`）回答「这个回合能调用什么」，不是「销售额是哪一列」。

这三套生命周期不同，本设计不合并管理页，也不把业务术语注册成能力。

### 今天的表是怎么写进去的

`prepareSpreadsheetImport` 读工作簿并预计算行文本，不碰 SQLite。`writePreparedSpreadsheet`（`corelib/knowledge/spreadsheet_import_v2.go`）在调用方事务里：

- 每张表 `NewID("ktbl")`，每列 `NewID("kcol")`，每行在准备阶段已经 `NewID("krow")`，每个非空单元格 `NewID("kcell")`。
- 行按 200 一批写入 `kb_rows` / `kb_rows_fts` / `kb_cells`。
- 列的 `aliases_json` 固定写成 `[]`，`stats_json` 固定写成 `{}`。`value_type` 由 `inferSpreadsheetColumnTypes` 按多数票决定。
- 列名规范化是 `normalizeSpreadsheetColumnName`：去首尾空白、转小写、非字母数字压成下划线。空表头变成 `Column N`，同一张表里规范化名冲突由 `normalizeSpreadsheetHeader` 追加 ` 2`。

刷新把上一版全部删掉。`deleteSourceDerivedRows`（`corelib/knowledge/store.go`，约 6287 行）按 `source_id` 删除 `kb_cells`、`kb_columns`、`kb_rows`、`kb_tables`，以及文档节点、卡片和事实。注释写明这是 2026-11-11 的 CSV 刷新回归修复：旧行留着会继续吐过期数据。目录里的 CSV/XLS/XLSX 不走 `import_parallel.go`。`canParallelLightImport` 只对 `SourceKindMarkdown` 和 `SourceKindText` 返回真。`ImportDirectory`（约 4924 行）和 `ImportFiles`（约 4941 行）都进入 `importScannedItems`（约 5126 行）。再次导入时 `replaceExisting` 为真，闭包 `bindReplacement`（约 5387 行）在约 5401 行调用 `deleteSourceDerivedRows`。同一事务稍后、约 5826 行才调用 `writePreparedSpreadsheet`。文件夹监视（`guiapp/knowledge_folder_watch.go`）也是这两个入口。`replaceSourceDerivedRowsWithSpreadsheet`（`url.go`，约 938 行）是另一条电子表格写入，它同样先整源删除。因此下一次导入必然重铸全部 id。本体如果绑在今天的 `kcol_*` 上，刷新后绑定全部悬空，或被静默指到新列。`DeleteSource`（约 1946 行，删除在约 1960 行）也调用 `deleteSourceDerivedRows`，那是来源本身被删除，列 id 应当消失。

`kb_rows.primary_key_text` 只是展示用的召回键（`findPrimaryKeyColumnIdx` 在姓名/标题/编号一类列里挑一列）。它不是稳定行 id，也不能当外键。

### 今天的检索回答不了度量

`SearchStructured`（`corelib/knowledge/structured_search.go`）默认 `limit` 20，上限 100。它走单元格过滤、`kb_rows_fts`、无空格脚本的 LIKE，以及可选的行向量 RRF。它不聚合、不跨表连接、不解析业务同义词。`StructuredCatalog` 列出当前主体看得到的表和列，上限默认 100、最大 1000，给设置页筛选用，不是给模型做目录浏览的主工具。

单元格上已经有可用的索引，本设计直接用，不另建分析库：

- `idx_kb_cells_number (table_id, column_id, number_value)`
- `idx_kb_cells_date (table_id, column_id, date_value)`
- `idx_kb_cells_exact (table_id, normalized_column_name, normalized_value)`
- `idx_kb_cells_col_number_row` / `idx_kb_cells_col_date_row` / `idx_kb_cells_col_bool_row`（按规范化列名，不按列 id，跨表会撞名，聚合不以它们为主）

### 成员与工具面

成员在 `knowledge_memberships`（`corelib/knowledge/membership.go`），种类是 `user` / `project` / `library`。桌面用户与 `desktop-user:<任务>` 收成同一个 `desktop-user` 键。`StructuredCatalog` 和 `SearchStructured` 都通过 `appendKBSourceFilters` 加这层过滤。数据集不单独挂成员，继承来源。

四个调用面今天都读同一知识库，但入口不同：

- GUI 助手：`registerKnowledgeTools` → `App.toolKnowledgeSearch`（`guiapp/tools_knowledge.go`）。托管语义回合不把这个大 schema 交给模型，而是收成 `semantic_read_trusted_knowledge`，只接受 `query`（`guiapp/semantic_knowledge_read.go`）。`semanticModelFunctionNames` 把 `host_knowledge_read_local` 映射成这一个名字 `knowledge_search`。
- 编程子代理：`codingSubAgentCallbacks.BuildTools` 和 `remoteCodingCallbacks.BuildTools` 必须在目标计划 / 只读询问 / 运行类提前返回**之前**追加知识工具。随后 `filterCodingInquiryTools`、`filterGoalPlanPhaseTools`、`filterCodingOperationalTools`、`filterRemoteCodingInquiryTools`、`filterRemoteCodingOperationalTools` 按名字白名单裁剪，`filterCodingStaticCompatibilitySurface` 再按 `codingStaticCompatibilityInventory` 裁一次。不在清单里的工具，即使先追加也会被丢掉。只读子角色还有 `codingSubAgentSpawnRoleTools`。
- 桌面 bot：`local_knowledge_search`（`MaClawSrv/desktop_local_task.go`）经 Hub 中继成 `mcp_call`，server=`maclaw`，tool=`knowledge_search`。短回合是 light profile。`coreAgentCallbacks.IsToolAllowedForPromptProfile`（`corelib/agentservice/core_agent_executor.go`）对 light 档案先放行若干具名例外，其中 `local_knowledge_search` 要求 hub bot 且 `runtimeToolExposed`。然后若 `dynamicSemanticManaged`，命中 `dynamicSemanticSurface.grants` 就走 `GrantSelectionIsLightPromptSafe`。grant 没有这个名字时，函数落到 `agent.IsLightTurnToolAllowed`。因此把名字加进 `LightTurnToolAllowlist` 会让每个能解析该工具的 light 宿主放行，grant 表不是唯一的门。漏了白名单，短问题会静默失去能力；只加白名单、不在工具实现里检查 `data_ontology_enabled`，则会在开关关闭时仍能执行。
- MCP：`mcpHTTP.callTool` 的 `knowledge_search` 分支调用 `App.mcpKnowledgeSearch`，内部再进 `toolKnowledgeSearch`。`localRelayMCPHost` 在 MCP 任务开关关闭时仍放行这一个名字（`isKnowledgeRead`）。`mcpHostRelayTool` 的白名单同样只列了它。Bearer 对回环和局域网都强制，没有回环免鉴权。

模型调用不能占着知识库写锁。`import_parallel.go` 把蒸馏放在删除旧行之前，注释写明崩溃不能把来源删空，模型调用也不能占锁。`import_lock_test.go` 锁住这个回归。行向量回填函数是 `BackfillTableRowEmbeddingsForSources`（定义在 `corelib/knowledge/vector_search.go`）。生产调用点只有两处：`scheduleImportPostWork`（`import_post.go`）和 `rebuild.go`。`embedding_metadata_cleanup_test.go` 也会调用它，那不是生产路径。`replaceSourceDerivedRowsWithSpreadsheet` 提交后调用的是 `BackfillNodeEmbeddingsForSources`（`url.go`），不调用行向量回填。本设计要模仿的是「提交成功后再排队」，不把行向量回填加进 `url.go`。

设置页 `KnowledgeSettingsPanel.tsx` 已有九个子页（`KnowledgeSubTab`），检索页在约 4269 行之后才渲染，文件本身远超四千行。结构化目录只读，没有单元格编辑器。本体编辑不能再塞进这个文件。

## 目标与非目标

### 目标

1. 数据集 id、幸存列 id 在刷新后不变。消失的列保留 id 并标为停用，绑定显示为断裂，不改指到别的列。
2. 术语、连接、指标只指向数据集和列。状态词沿用 `SourceLinkStatusSuggested` / `SourceLinkStatusConfirmed`（`suggested` / `confirmed`）。
3. 表格导入提交后自动起草术语和指标。指标永不由代码确认。连接只有有界 JOIN 返回至少一行才写入。
4. 人确认过的名称、同义词、说明、指标在重编译时保留。
5. 四个调用面在个人库上执行同一条已确认指标的同一条无过滤 SQL。`group_by` 为空表示一个合计。v1 不编译过滤谓词，也不生成带空占位符的语句。
6. 已确认指标加上 v1 编不出的过滤时，返回 `filter_unsupported`，禁止退回 `knowledge_search` 编数，也禁止丢掉过滤去做全表合计。只命中建议稿、或残留只是解释/定义提示的句子，返回 `not_measure` 且 `do_not_fall_back=false`。散文问题和单表固定过滤的 `SearchStructured` 不依赖已确认本体。
7. 关掉开关并丢掉本体表之后，`kb_*` 的读写和 `knowledge_search` 行为与现在一致。不发布本体时，现有知识分享和企业库同步的请求、包和冲突处理不变。
8. 已确认本体文档随知识库发布到 Hub：个人分享包和企业库附带对象都带走这份文档。收不到那份知识库的主体也收不到这份文档。数只在 `OntologyAsk` 打开的个人库里已经有同一内容哈希的格子时返回。企业缓存保存文档，不回答数。

### 非目标

- 不嵌入 NVIDIA Auto Ontology，不做 Ossie 导入导出，不做 Snowflake / Databricks 实时连接器。
- 不替换操作型数据库：无单元格 CRUD、无用户建表、无写入期 PK/FK、无表单。用户改文件再导入。刷新重写的是单元格的值。
- 不把本体指向文档节点、知识卡片或 SPO。不与事实图共用一个管理页。
- 不把业务术语写进 `BuiltinCapabilityOntology`。动态提供者不得把术语注册成能力。
- 不把 `kb_cells` 复制进第二份数据库，也不把格子物化进 `enterprise_knowledge.db`。把工作簿字节导入那份文件并在那里执行 `OntologyAsk`：v1 不做，建议以后也不做。工作簿字节会吃掉 50MB 分享上限，也会让企业快照的前缀删除和格子生命周期缠在一起。
- v1 不实现过滤谓词解析器。过滤题返回 `filter_unsupported` 或 `not_measure`，不留下 `AND f.normalized_value = ?` 这种空占位符。
- 不跨租户。成员模型不改。
- 不在导入事务里调用模型。
- 不为文档来源跑本体编译。
- 不重新嵌入每个单元格。行向量仍只由现有的行文本回填负责。
- 不新建与知识库无关的 Hub 资源类型，不把 `kb_cells` 再复制进本体附件，不让 Hub 或 MaClawSrv 执行订阅者的业务 SQL，也不在 Hub 保存数据源凭证。
- 不改变企业库快照的替换语义：`replace_snapshot` / `upsert_sources` 仍先删该库前缀来源再导入。本体覆盖层不塞进这条删除路径。

## 三层结构

```mermaid
flowchart TB
  subgraph src [层 1 知识来源 已有]
    KS[knowledge_sources]
    KM[knowledge_memberships]
    DN[document_nodes 与卡片主张]
  end
  subgraph data [层 2 数据管理 身份稳定 值仍在 kb_*]
    KT[kb_tables 数据集 id]
    KC[kb_columns 列 id]
    KR[kb_rows / kb_cells 每次刷新重写值]
  end
  subgraph onto [层 3 本体 只指向数据集]
    TERM[kb_ontology_terms 新]
    BIND[kb_ontology_term_bindings 新]
    JOIN[kb_ontology_joins 新]
    MET[kb_ontology_metrics 新]
  end
  KS --> KT
  KM -. 可见性继承来源 .-> KT
  KT --> KC --> KR
  TERM --> BIND --> KC
  JOIN --> KC
  MET --> KC
  DN -. 不作为术语绑定目标 .-> TERM
```

层 1 不变：文件、归属、成员、文档正文、引用。层 2 不复制单元格。层 3 里绑到数据集的行，外键指向 `kb_tables.id` 和 `kb_columns.id`。发布基线表和本地覆盖层没有指向 `knowledge_sources` 的外键，见发布一节。

## 数据管理：稳定身份

### 身份规则

数据集 id 就是 `kb_tables.id`。不另造一套会和表 id 分叉的数据集 id。稳定键是 `source_id + sheet_key`。

- `sheet_key`（新列）用与列名相同的 `normalizeSpreadsheetColumnName` 处理表名。CSV 只有一张表，表名沿用 `excelread` 给出的名字。
- 同一来源里 `sheet_key` 必须唯一。Excel 本身不允许重名表。若历史脏数据或规范化后相撞（`销售-1` 与 `销售_1`），第一次见到时按当时的表序追加 `_2`，写入后冻结。下次刷新按已存的 `sheet_key` 匹配，不再按遇到顺序重算后缀。
- 列的稳定键是新列 `kb_columns.column_key`。显示名仍是 `column_name`。`spreadsheetHeaders` 先 `strings.TrimSpace`，再把这个字符串交给 `normalizeSpreadsheetHeader`（`spreadsheet_import_v2.go`）。该函数按遇到顺序记 `seen[key]`，冲突时返回 `"<base> <n>"`。`writePreparedSpreadsheet` 把这个返回值插入 `kb_columns.column_name`。表头先是 `销售-1`、后是 `销售_1` 时，两行 `column_name` 分别是 `销售-1` 和 `销售_1 2`。`normalizeSpreadsheetColumnName("销售_1 2")` 是 `销售_1_2`。刷新若拿本轮原始表头去对 `column_name`，`销售_1` 对不上 `销售_1 2`，也对不上由显示名现算的 `销售_1_2`，未命中规则就会 `NewID("kcol")`。因此刷新不读 `column_name`，也不按本轮遇到顺序重算键。
- 新列 `kb_columns.raw_header`（新）保存 trim 之后、进入 `normalizeSpreadsheetHeader` 之前的表头。该函数不改写这一列。空表头在这里保持空串；`Column N` 只出现在 `column_name`。
- 第一次导入：`column_name` 仍是 `normalizeSpreadsheetHeader` 的返回值，这是显示名。`column_key` 从 `raw_header` 冻结，不从显示名冻结。`base = normalizeSpreadsheetColumnName(raw_header)`；`raw_header` 为空时，`base` 用本轮显示名（`Column N`）的规范化结果。同一张新表里这个 `base` 已被占用时，按第一次遇到的顺序追加 `_2`、`_3`，把完整键写入该行的 `column_key`。后缀写在行上，以后不按遇到顺序重算。`销售-1` 与 `销售_1` 的 `base` 都是 `销售_1`：先见到的键是 `销售_1`，后见到的键是 `销售_1_2`。后一列的显示名是 `销售_1 2`，它的键不从这串显示名现算。`normalized_name` 与冻结的 `column_key` 写成同一个值。单元格上的 `normalized_column_name` 也写这个冻结键。
- 以后刷新：用 trim 后的原始表头对 `raw_header`，不对 `column_name`，也不对现算的 `column_key`。命中唯一一行则复用 `kb_columns.id`，`column_key` 与 `raw_header` 保持不动。`column_name` 更新为本轮 `normalizeSpreadsheetHeader` 的显示名，身份不读它。对调之后，原始表头 `销售_1` 仍命中 `raw_header='销售_1'` 的那一行；本轮它的 `column_name` 可以变成 `销售_1`，不会因此拿到新的 `NewID("kcol")`，也不会把别人的冻结键 `销售_1_2` 改挂到这列表头上。
- 同一 `raw_header` 多于一条时，才用 `column_index` 做平局，并且只在它唯一命中一条 `active` 或 `disabled` 行时复用那条。没有任何旧行使用这个索引，或者索引仍然命中多条：分配新的 `NewID("kcol")`，对不上的旧列保持 `disabled`。不猜测。停用幸存列会使显示名在下一次刷新之后重复，所以匹配靠 `raw_header` 和已经写在行上的 `column_key`，不靠重新唯一化。
- 新表头对不上任何旧 `raw_header`：分配新的 `NewID("kcol")`，写入本轮 `raw_header`，并按上款相对该表已有键（含 `disabled`）冻结 `column_key`。
- 旧列在新表头里消失：`status='disabled'`，id、`raw_header` 和 `column_key` 保留，不删除行，避免本体外键悬空。该列不再写入新单元格。
- 消失的表同样 `status='disabled'`，其下列全部停用，行和单元格删除。id 与 `sheet_key` 保留。
- 表头集合与上次完全一致时，`NewID("ktbl")` 和 `NewID("kcol")` 的调用次数为 0。

行和单元格仍是全量重写。`krow` / `kcell` 每次刷新新分配。`primary_key_text` 不参与身份。删行会使该表已有的行向量失效。目录导入的提交后路径会调用 `BackfillTableRowEmbeddingsForSources`。`url.go` 的刷新路径不会，它调用的是 `BackfillNodeEmbeddingsForSources`。本设计不为了补上这句话而给 `url.go` 增加行向量回填。值可以变，确认过的本体、表 id、列 id 和 `column_key` 不变。

### 刷新怎么改

今天的顺序是「整源删除 `kb_*` → 插入新 id」。电子表格有两个写入者，对齐只改这两处：

- 目录与文件夹：`importScannedItems` 的 `bindReplacement`。仅当 `isSpreadsheetKind`（`SourceKindXLSX` / `SourceKindXLS` / `SourceKindCSV`）时，用下面的表/列对齐代替约 5401 行的 `deleteSourceDerivedRows`，然后仍由约 5826 行的 `writePreparedSpreadsheet` 写入，并带上存活的表 id 和列 id。`replacementBound` 在对齐后置位，约 5984 行的第二次 `bindReplacement` 直接返回，不再删列。
- 单文件刷新：`replaceSourceDerivedRowsWithSpreadsheet`。`spreadsheetPath != ""` 时同样先对齐，再经 `importSpreadsheetSourceV2` 进入 `writePreparedSpreadsheet`。空路径仍是文档/URL 替换，继续整源删除。

`import_parallel.go` 的 `prep.replaceExisting`（约 376 行）继续调用 `deleteSourceDerivedRows`。那条路径只有 Markdown 和纯文本，没有电子表格段，本设计不改它。`DeleteSource` 继续整份删除派生行。PDF、网页和种类改成非表格的来源，在 `bindReplacement` 里仍走 `deleteSourceDerivedRows`。

对齐与删除分成新函数 `alignSpreadsheetIdentity`（新），两个电子表格写入者都调用它，避免各写一套：

- 删掉该来源的文档节点、卡片、事实及其 FTS 和嵌入元数据，也删掉 `kb_rows`、`kb_cells`、`kb_rows_fts` 和行向量元数据。这保住 2026-11-11 的回归：上一版的行不得留下。
- 不 `DELETE` `kb_tables` 和 `kb_columns`。表和列按上一节的 `raw_header` / `column_key` 规则和下文五步对齐，消失的标 `disabled`。

同一写事务内，对每个将要写入的表：

1. 按 `source_id + sheet_key` 查找 `kb_tables`。没有则插入，id 新分配。有则更新标题、行数、列数、`schema_json`、`updated_at`，id 不变。若该行曾停用，恢复为 `active`。
2. 按上一节规则对齐 `kb_columns`。
3. 删除该 `table_id` 的 `kb_cells`、`kb_rows` 以及对应 `kb_rows_fts`。不删除列，不删除表。
4. 插入新行和新单元格，`column_id` 使用对齐后的 id。批大小仍是 200。
5. 本轮没有再出现的旧表 / 旧列标 `disabled`。

事务失败则整单回滚，与今天一样，不会留下半张新表配半张旧单元格。`writePreparedSpreadsheet` 改为接受已有表 id 和列 id；准备阶段继续只分配行 id 和单元格 id。目录替换把 `alignSpreadsheetIdentity` 的结果传进约 5826 行那次调用。对齐在这次调用之前完成，存活的表 id 和列 id 仍在库里。

来源种类从表格改成非表格时，仍允许 `deleteSourceDerivedRows` 删掉 `kb_*`。停用列上的本体绑定会因外键策略一并处理：绑到数据集的本体行使用 `ON DELETE SET NULL` 不可行（必须能显示断裂），因此那些行的外键用 `ON DELETE CASCADE` 挂在表和列上；列停用是更新不是删除。来源本身被 `DELETE` 时，沿 `knowledge_sources` 的现有级联删掉 `kb_tables`，挂在数据集上的本体行随数据集级联删除。`kb_ontology_published_baselines` 和 `kb_ontology_overlays` 没有这层外键，来源删除不会带走已发布文档。企业同步的前缀删除同样只级联 `dal_` 来源上的 `kb_*`，不级联基线表。

### 迁移

不提升 `knowledgeSchemaVersionV2`。沿用 `ensureCurrentKnowledgeMaintenance` 的补齐方式（`collections.go` 对 `knowledge_source_links.status` 的 `ALTER TABLE` 是先例）：缺列就加，加列不锁住一次全表单元格重写。

首次打开时：

- `kb_tables` 增加 `sheet_key TEXT`、`status TEXT NOT NULL DEFAULT 'active'`、`ontology_state TEXT NOT NULL DEFAULT 'data_ready'`（后一列给本体状态用，无本体时恒为 `data_ready`）。
- `kb_columns` 增加 `column_key TEXT`、`raw_header TEXT` 和 `status TEXT NOT NULL DEFAULT 'active'`。
- 回填 `sheet_key`：同一 `source_id` 内按 `kb_tables.created_at` 升序。`created_at` 能解析且彼此不同时，这个顺序就是表序，不按 `id` 排序。`created_at` 相同的行不用 `id`：`NewID` 是 `prefix_<unixnano>_<random>`，同一纳秒的后缀是随机的，不是表序。这些行改按 `sheet_name` 在该来源里的相对顺序冻结后缀；没有单独的表位置列时，按 `sheet_name` 字典序冻结，并在迁移日志里记下无法恢复工作簿原序。只有 `created_at` 缺失或无法解析、且 id 里的纳秒前缀彼此不同时，才用 `id` 作为顺序。
- 回填 `column_key`：直接复制该列已经存下的 `normalized_name`。那个值是首次导入时唯一化显示名的规范化结果。回填不重跑 `normalizeSpreadsheetHeader`，也不读当前工作表。
- 回填 `raw_header`：直接复制已经存下的 `column_name`。历史行没有进入 `normalizeSpreadsheetHeader` 之前的原始表头，不从末尾的 ` 2` 反推。因此回填后的 `raw_header` 可能是 `销售_1 2` 这种显示名。对调测试不走回填，它用新导入把真正的 trim 原文写进 `raw_header`。
- 建 `UNIQUE(source_id, sheet_key)`。回填冲突时按上一款的顺序追加 `_2`，写完再建立唯一索引。`column_key` 在一张表内也建唯一索引；回填时若历史 `normalized_name` 已经重复，保留先出现的那条，后一条分配新的 `column_key` 后缀并保持原 id，不合并两列。
- 不 `UPDATE` 任何 `kb_cells`。下一次刷新才用冻结键重写单元格上的 `normalized_column_name`。

下一次刷新才开始走对齐逻辑。第一次打开的成本是元数据回填，不是重写单元格。

### 可见状态

写在 `kb_tables.ontology_state`，设置页按数据集显示：

| 状态 | 含义 |
| --- | --- |
| `data_ready` | 行已提交。结构化检索可用。编译未开始，或开关关闭 |
| `draft_pending` | 已排队，模型尚未写完 |
| `draft_ready` | 建议术语已写入 |
| `draft_failed` | 这次编译失败。已确认版本保留。数据检索仍可用 |
| `confirmed` | 该数据集上至少有一条人确认过的术语或指标。建议草稿可以同时存在 |

导入界面在事务提交后即可搜索。本体状态异步变化，不挡住「数据已可读」。

## 本体数据模型

术语、绑定、连接、指标、编译和抑制是**新**表，建在导入该工作簿的那一份 SQLite 里，由新函数 `ensureDataOntologySchema` 执行 `CREATE TABLE IF NOT EXISTS`。开关关闭且这些表不存在时不创建。表已经存在时保留，避免一次打开把用户刚删掉的空表又建回来——见发布一节。开关关闭时刷新路径不读这些表。发布基线表 `kb_ontology_published_baselines` 和覆盖层 `kb_ontology_overlays` 在发布一节定义。作业表的确保函数不创建基线表，PR 2 也不创建它。基线表由 PR 9 的 `ensurePublishedOntologyBaselineTable`（新）单独创建：企业库文件在 `Open` / `EnsureStore` 时创建，即使 `data_ontology_enabled` 为 nil；个人库在写入基线时创建。这两张表没有指向 `knowledge_sources` 的外键。

```text
kb_ontology_terms
  id TEXT PRIMARY KEY                  -- NewID("kont")
  owner_key TEXT NOT NULL              -- MembershipUserKey，不是第二套成员
  tenant_id TEXT NOT NULL DEFAULT ''
  family_key TEXT NOT NULL             -- 同形表家族，算法见下
  name TEXT NOT NULL
  normalized_name TEXT NOT NULL        -- normalizeSpreadsheetColumnName(name)
  synonyms_json TEXT NOT NULL          -- JSON 字符串数组
  description TEXT NOT NULL DEFAULT ''
  status TEXT NOT NULL                 -- suggested | confirmed
  origin TEXT NOT NULL                 -- model | header_fallback | human
  edited INTEGER NOT NULL DEFAULT 0    -- 人改过名称/同义词/说明则为 1
  compile_id TEXT                      -- 最近一次写入这条建议稿的编译
  embedding BLOB                       -- 只嵌术语文本
  created_at TEXT NOT NULL
  updated_at TEXT NOT NULL

kb_ontology_term_bindings
  term_id TEXT NOT NULL
  dataset_id TEXT NOT NULL             -- kb_tables.id
  column_id TEXT NOT NULL              -- kb_columns.id
  source_id TEXT NOT NULL
  broken INTEGER NOT NULL DEFAULT 0
  PRIMARY KEY (term_id, dataset_id, column_id)

kb_ontology_joins
  id TEXT PRIMARY KEY                  -- NewID("konj")
  left_dataset_id TEXT NOT NULL
  left_column_id TEXT NOT NULL
  right_dataset_id TEXT NOT NULL
  right_column_id TEXT NOT NULL
  status TEXT NOT NULL                 -- 探针通过才插入，故为 confirmed
  broken INTEGER NOT NULL DEFAULT 0
  compile_id TEXT
  created_at TEXT NOT NULL
  updated_at TEXT NOT NULL

kb_ontology_metrics
  id TEXT PRIMARY KEY                  -- NewID("konm")
  term_id TEXT                         -- 指标自己的展示名也是一条术语，便于检索
  dataset_id TEXT NOT NULL             -- 粒度所在的数据集
  name TEXT NOT NULL
  normalized_name TEXT NOT NULL
  grain_json TEXT NOT NULL             -- {"dataset_id","group_by":[column_id...]}
  expr_json TEXT NOT NULL              -- 结构化表达式，不是可执行的自由 SQL
  status TEXT NOT NULL                 -- 机器只写 suggested；confirmed 只来自人
  edited INTEGER NOT NULL DEFAULT 0
  broken INTEGER NOT NULL DEFAULT 0
  broken_reason TEXT NOT NULL DEFAULT ''
  compile_id TEXT
  created_at TEXT NOT NULL
  updated_at TEXT NOT NULL

kb_ontology_compiles
  id TEXT PRIMARY KEY
  source_id TEXT NOT NULL
  dataset_id TEXT NOT NULL
  generation INTEGER NOT NULL
  status TEXT NOT NULL                 -- pending | ready | failed
  error TEXT NOT NULL DEFAULT ''
  started_at TEXT NOT NULL
  finished_at TEXT

kb_ontology_suppressions
  owner_key TEXT NOT NULL
  kind TEXT NOT NULL                   -- term | join | metric
  identity_key TEXT NOT NULL           -- 见下
  created_at TEXT NOT NULL
  PRIMARY KEY (owner_key, kind, identity_key)
```

术语向量的模型身份写入已有的 `knowledge_embedding_metadata`，新常量 `embeddingEntityOntologyTerm = "ontology_term"`。不新造向量表。

抑制键：

- 术语：`family_key + "\n" + normalized_header`。人拒绝后，重编译不得把同一表头的建议稿写回来。
- 连接：左右 `column_id` 排序后拼接。
- 指标：`dataset_id + "\n" + expr_json 的规范化形式`。

不增加 `rejected` 状态。`knowledge_source_links` 只有 `suggested` 和 `confirmed`。卡片侧已经用 `knowledge_card_suppressions` 表示「不要再带回来」。拒绝就是删除建议行并写入抑制，而不是第三套状态词。

`expr_json` 是结构化表达式，确认时和执行时都由程序生成 SQL。模型不得提交一段待执行的 SQL 字符串。

```go
// 新类型，放在 corelib/knowledge/ontology_expr.go。
type OntologyExpr struct {
    Op   string         `json:"op"` // sum avg min max count add sub mul div
    Col  *OntologyCol   `json:"col,omitempty"`
    Args []OntologyExpr `json:"args,omitempty"`
}
type OntologyCol struct {
    DatasetID string `json:"dataset_id"`
    ColumnID  string `json:"column_id"`
}
```

允许的形状只有：对一个数值列的 `sum`/`avg`/`min`/`max`/`count`，或这些聚合的四则组合。叶子必须是 `Col`。深度上限 6。出现任何别的 `op`、子查询、函数名、字符串 SQL，确认和执行都拒绝。

### 术语家族

同形才进同一家族。形状键是该数据集**活动**列的 `(normalized_name, value_type)` 按名字排序后的拼接，再 SHA-256 截成 16 字节十六进制，加上 owner_key 前缀。规则：

- 集合相等，不是子集。多一列或少一列都是另一个家族。
- `value_type` 不同则不相等。一边是字符串「状态」、一边是数字「状态」，不共享术语。
- 只在当前来源拥有者能读到的数据集之间归并（同一 `MembershipUserKey`，`tenant_id` 相等）。不跨租户。
- 家族共享的是建议术语的名称、同义词、说明。人确认的是这条术语文本（家族级）。指标确认是逐个绑定的：确认了 A 文件的 `SUM(金额)`，不会把 B 文件上的同名建议指标改成 `confirmed`。
- 连接仍然要各自做数据探针。同形不等于可连接。

### 成员与断裂

读术语、连接、指标时，每条绑定都要能穿过 `kb_tables.source_id → knowledge_sources`，并满足与 `StructuredCatalog` 相同的 `appendKBSourceFilters`（`UseMembership`、调用者的 `TenantID`、`SearchScope`）。主体读不到的来源，上面的术语不可见。一个术语若只绑了不可见列，整条不返回。绑了可见列和不可见列时，只返回可见绑定。

列 `status='disabled'` 或行已不存在时，绑定 `broken=1`。指标引用了断裂列时 `broken=1`，`broken_reason='column_disabled'`。执行期直接拒绝，不改 `expr_json` 去指别的列。

## 自动编译

只在一次表格导入**提交成功**且至少产生一个活动数据集时排队。`prepareSpreadsheetImport` 跳过空表；工作簿没有任何可写表则不编译。文档来源不编译。开关关闭不编译。

```mermaid
sequenceDiagram
  participant Imp as 导入事务
  participant DB as knowledge.db
  participant Q as 编译队列 新
  participant M as 轻量模型
  Imp->>DB: 对齐表和列 重写单元格
  Imp->>DB: COMMIT
  Note over Imp,DB: 此时 ontology_state = data_ready<br/>SearchStructured 已可用
  Imp->>Q: 提交后入队 每个数据集一个任务
  Q->>DB: ontology_state = draft_pending
  Q->>DB: 只读画像 SQL 然后立刻结束查询
  Q->>M: 表头加画像样本 不持有写锁
  M-->>Q: 建议术语 JSON
  Q->>DB: 短写事务 只写建议稿和术语向量
  Q->>DB: ontology_state = draft_ready 或 draft_failed
```

队列是库进程内的单工人（新类型 `ontologyCompileQueue`，文件 `corelib/knowledge/ontology_compile.go`）。同一来源的数据集串行。一个来源同时只有一个 generation。第二次导入对同一 `source_id` 递增 generation 并 `cancel` 上一轮 context。工人在画像之前、模型返回之后、写草稿之前各读一次 generation，不一致就丢弃，不写。进程重启后内存中的工人消失，已提交的数据仍是 `data_ready` 或上次写完的状态；不在启动时自动重跑，避免打开库就打模型。用户可在设置页对单个来源再次编译（新绑定 `KnowledgeRecompileOntology`，同样走队列）。

幂等：同一 `(family_key, normalized_header)` 的未编辑建议术语已存在则更新说明和画像关联，不插入第二行。人编辑过的（`edited=1`）或 `status=confirmed` 的名称、同义词、说明不改。新列或仍未绑定的列才新建建议术语。抑制表里有的键跳过。

### 画像 SQL

一个数据集一条聚合，不把表装进模型，也不按列循环扫描全表：

空单元格不会入库。`prepareSpreadsheetImport` 在 `value_type == empty` 时 `continue`，不会 `NewID("kcell")`。因此 `raw_value IS NULL` 的合计永远是 0，`COUNT(*)` 是非空单元格数，不是 `kb_tables.row_count`。画像按这个事实计数：

```sql
SELECT column_id,
       COUNT(*) AS n,
       MIN(number_value), MAX(number_value),
       MIN(date_value), MAX(date_value)
FROM kb_cells
WHERE table_id = ?
GROUP BY column_id
```

该列空单元格数 = `kb_tables.row_count - n`。没有格子的列，`n = 0`，空单元格数等于行数。送给模型的「行数」是 `row_count`，「非空数」是 `n`，两者都写明。数值的 min/max 可以由 `idx_kb_cells_number (table_id, column_id, number_value)` 辅助，日期由 `idx_kb_cells_date` 辅助。查询上下文超时 2 秒。超时则该数据集 `draft_failed`，不把 0 当成空值数。

每个活动列再取最多 8 个不同值，每个值截断到 40 个码位。谓词同时带 `table_id` 和 `column_id`。`idx_kb_cells_exact` 的前缀是 `(table_id, normalized_column_name, normalized_value)`，所以同时写下该列当前的 `normalized_column_name`（等于冻结的 `column_key`），让精确索引可用。`idx_kb_cells_col_*` 只按规范化列名、不带 `table_id`，不用作这条查询的主索引。

```sql
SELECT normalized_value
FROM kb_cells
WHERE table_id = ? AND column_id = ? AND normalized_column_name = ?
  AND normalized_value IS NOT NULL AND TRIM(normalized_value) <> ''
GROUP BY normalized_value
LIMIT 8
```

distinct 比例的分母是非空数 `n`。分子同样带 `table_id`：

```sql
SELECT COUNT(DISTINCT normalized_value)
FROM kb_cells
WHERE table_id = ? AND column_id = ?
```

画像写回该列已有的 `stats_json`（今天恒为 `{}`），在模型调用之外的短事务里写。`aliases_json` 继续只表示列别名，不存放术语，避免刷新列行时抹掉人写的同义词。

送给模型的是一个数据集一份 JSON：表名、每列的表头、冻结 `column_key`、`value_type`、空单元格数（`row_count - n`）、`row_count`、非空数 `n`、min/max、样本。输入上限 12000 字节。超出则每列只留 2 个样本，仍超出则只留表头、类型和 min/max。系统提示要求只输出 JSON 数组 `{column, name, description, synonyms}`，`column` 必须是画像里的 `column_key`。未知列丢弃。输出不是 JSON 则整次数据集视为模型失败。

这是一次数据集一次模型调用，不是一列一次，也不是整本工作簿一次。

### 模型不可用

模型超时（30 秒）、未配置或返回不可解析时：

- 不删除、不改写已确认术语、已确认指标、人编辑过的建议稿。
- 不写入新的模型建议稿。
- 该数据集若没有任何术语，可以为每个未绑定列写一条 `origin=header_fallback` 的建议术语，名称等于表头，说明为空。这只是让新列在界面上看得见。已有术语时不做这个回退，以免用表头盖掉上一轮较好的建议稿。
- `kb_ontology_compiles.status='failed'`，`ontology_state='draft_failed'`。
- `SearchStructured` 不受影响。

### 连接候选

候选列必须「看起来像键」并且探针返回至少一行。只靠取值重叠不够，否则「状态」「是否」会把无关表连在一起。

名字门：规范化名包含 `findPrimaryKeyColumnIdx` 已有的 `id` / `编号` / `code` / `编码`，或包含 `外键` / `fk`，或以 `_id` 结尾。两个数据集各出一列，且不是同一 `column_id`。

探针不是笛卡尔积。从左列取最多 500 个非空 `normalized_value`，对右列做 `EXISTS`，找到一行即停。两侧都写 `table_id`、`column_id` 和 `normalized_column_name`，这样 `idx_kb_cells_exact` 能按 `(table_id, normalized_column_name, normalized_value)` 查找。只写 `column_id` 时，`idx_kb_cells_number`、`idx_kb_cells_date` 和 `idx_kb_cells_exact` 都用不上，大表会扫 `kb_cells`。

```sql
SELECT 1
FROM (
    SELECT normalized_value AS v
    FROM kb_cells
    WHERE table_id = ? AND column_id = ? AND normalized_column_name = ?
      AND normalized_value IS NOT NULL AND TRIM(normalized_value) <> ''
    LIMIT 500
) a
WHERE EXISTS (
    SELECT 1 FROM kb_cells b
    WHERE b.table_id = ? AND b.column_id = ? AND b.normalized_column_name = ?
      AND b.normalized_value = a.v
)
LIMIT 1
```

上下文超时 2 秒。三种结果分开记，不把超时当成「数据对不上」：

- 返回至少一行：插入 `status='confirmed'`。这里的 confirmed 是数据探针确认，不是人点的确认。人仍可拒绝，拒绝进抑制表。
- 零行：不插入。这是真的对不上。
- 超时或扫描失败：不插入，记在 `kb_ontology_compiles.error` 为 `join_probe_not_attempted`。术语草稿仍可写成 `draft_ready`。这不是否定，也不把一条还不存在的连接标成 `broken=1`。

刷新时：左右列都还在且都是 `active`，并且探针返回至少一行，则保留这条连接，不换列。探针零行则 `broken=1`，不删除，界面显示「数据校验失败」。探针超时或扫描失败：已有连接保持原 `broken` 值，编译行记 `join_probe_not_attempted`，不把超时写成断裂。任一列消失或停用：`broken=1`，不把连接改指到另一列。仅当旧列对已经断裂、且另一对仍满足名字门并且探针返回至少一行时，才允许选中那一对并更新列 id。人抑制过的对永远不选。超时的候选对不当作新的确认连接。

### 指标草稿

机器只插入 `status='suggested'`。没有任何代码路径把指标更新成 `confirmed`。

只生成下面两类，多了就不猜：

1. 单列数值度量。列的 `value_type` 是 `number`，`column_key` 不命中上面的名字门（排除 id、编号），非空取值的 distinct 比例低于 0.9。分母是画像的非空数 `n`，分子是带 `table_id` 和 `column_id` 的 `COUNT(DISTINCT normalized_value)`。distinct 计数超时 2 秒则跳过该列，不把超时当成比例 0。表达式是 `{op:"sum", col:{dataset_id, column_id}}`。`grain_json` 固定写成 `{"dataset_id":"<本数据集>","group_by":[]}`。空数组表示这一列的一个合计，不表示按每一列分组，也不表示「该数据集的一行」要被展开成 GROUP BY。名称先用模型给该列起的术语名，没有则用表头。
2. 同一来源的文档节点，或 `knowledge_source_links` 里 `status='confirmed'` 的相邻来源正文，出现「表头甲 = 表头乙 - 表头丙」这种只含已画像列名和 `+ - * /` 的句子。解析成四则 `OntologyExpr`，每个叶子列必须在目录里。解析失败则跳过，不把整句存成 SQL。

两类都标记 `suggested`。重编译发现同表达式已有人确认的指标则不动。已有人编辑过的建议稿不动。列停用则把引用它的指标标 `broken`，不改表达式。

### 术语向量

建议稿写入或人编辑术语文本之后，嵌一次「名称 + 同义词 + 说明」。使用现有 embedder 的 `embedding.EmbedAs`，角色与卡片文本一致（文档侧用的是写入角色，不是查询角色）。元数据写入 `knowledge_embedding_metadata`。不调用行向量回填，不读 `kb_cells` 去做嵌入。embedder 缺失或是 noop 时跳过，检索退回精确匹配和 FTS。

术语 FTS 使用新虚表 `kb_ontology_terms_fts(term_id UNINDEXED, name, synonyms, description)`，分词走已有的 `segmentTextForFTS`。它只服务 `search_terms`，不参与 `Search` 的默认融合，避免术语名挤进文档召回。

## 覆盖判定与执行

`check_answerable` 不调用一个「让模型看着办」的步骤。算法固定如下。

v1 只回答一种题：恰好一条已确认、未断裂、`group_by` 为空的指标，问题在去掉该指标和停用词之后没有残留。不解析「法务」「2024-11」这种过滤值，不选择 `=` 或范围，也不把残留片段当成 `GROUP BY`。编不出的过滤题返回下面列出的码，不生成 SQL。

### 抽取

1. 把问题用 `normalizeSpreadsheetColumnName` 压成比较串 `Q`（保留汉字和数字）。
2. 只在调用者可见、`status=confirmed` 的指标名、指标同义词，以及 `status=confirmed` 且绑在 `value_type=number` 活动列上的术语里取比较串。长度至少 2。最长匹配优先，重叠的短片段丢掉。建议稿和 `header_fallback` 不参与这一步，两字建议术语出现在更长句子里也不构成度量命中。
3. 再用 `segmentTextForFTS` 的词与这些已确认比较串做整词相等匹配，补上第 2 步漏掉的拉丁词。
4. 第 2 步和第 3 步都没有已确认命中，并且 embedder 可用时，才把问题嵌一次（`embedding.RoleQuery`），与术语向量做余弦。阈值 0.82，最多 8 条。只采纳其中 `status=confirmed` 的指标或已确认数值术语。建议稿即使余弦更高也不把 `kind` 改成度量。精确比较串命中已确认指标时，跳过嵌入。
5. 停用词只在判定「残留是否为空」时删功能词，不决定这是不是度量题。固定清单：`的 了 是 有 多少 几 什么 吗 呢 啊 和 与 及 以及 帮我 请问 一下 查询 统计 合计 总共 平均 the a an of is are what how many much please`。清单不随业务增长。`哪些` 不在路由逻辑里。`是` 和 `什么` 在这张清单里，所以解释类判断必须在删除停用词之前看原句，否则「是什么」会被吃掉，句子会被误当成裸合计。

### 解释类残留

从原句去掉已确认命中片段之后，先找封闭短语，再删停用词。封闭短语是：`解释`、`是什么`、`含义`、`定义`、`条款`、`介绍`、`说明`、`这个字段`、`字段`、`请`，以及不区分大小写的 `explain`、`define`、`what is`、`meaning`。`请` 和 `这个字段` 只参加这一步，不加入路由停用词，也不用来判断有没有度量。

删完封闭短语和停用词之后，若不再有长度 ≥ 2 的汉字或长度 ≥ 3 的拉丁片段，则残留是解释/定义。`请解释销售额这个字段` 在命中已确认「销售额」之后剩「请解释这个字段」，短语盖住之后为空，这是解释。`销售额是什么` 在删停用词之前就认出「是什么」。`销售额多少` 没有这些短语，删掉停用词「多少」后为空，这是裸合计，不是解释。`合同里的金额条款` 若「金额」只是建议稿，根本进不了这一步。

### 何种问题算度量

`kind=measure` 只在命中至少一条已确认指标，或一条已确认且绑在 `value_type=number` 列上的术语时成立。建议稿、表头回退、未确认指标名都不成立。

没有这种命中：`kind=not_measure`，`do_not_fall_back=false`。若附近有建议指标或建议数值术语，放进 `nearest`，码仍是 `not_measure`，不用 `metric_not_confirmed`。宿主不拦截。`knowledge_search` 和 `SearchStructured` 照旧。`请解释销售额这个字段` 和 `合同里的金额条款` 在相关术语还只是建议稿时走这条。单表固定过滤（「部门等于法务的那些行」）也走这条，不要求已确认本体。

判定依据是「有没有命中已确认的指标或已确认的数值术语」。疑问词不参与。两字建议术语落在更长句子里不把整句封成度量。

### 覆盖

`covered=true` 当且仅当下面四条同时成立：

- 恰好一条 `status=confirmed`、`broken=0` 的指标被选中。指标名或同义词最长且长度 ≥ 2。
- 从原句去掉该命中和停用词之后，没有长度 ≥ 2 的汉字残留，也没有长度 ≥ 3 的拉丁残留。
- 该指标的 `grain_json.group_by` 是空数组。
- 该指标的叶子在本库有活动列，且本库有对应格子（见 `cells_not_in_store`）。

选中多于一条已确认指标：`covered=false`，`code=metric_ambiguous`，`do_not_fall_back=true`。列出候选 id 和名称。不猜，不执行。

只有已确认数值术语、没有已确认指标，并且残留为空：`covered=false`，`code=metric_not_confirmed`，`do_not_fall_back=true`。`nearest` 放该术语。不执行。人还没有确认计算公式，禁止退回文档检索编一个数。

已确认命中之后的残留是解释/定义：`kind=not_measure`，`code=not_measure`，`do_not_fall_back=false`。散文可以回答。不执行合计。

恰好一条已确认指标，但残留不是解释/定义：`covered=false`，`code=filter_unsupported`，`do_not_fall_back=true`。v1 没有谓词解析器，不知道残留是过滤值、范围还是分组键。不生成 SQL，不把过滤丢掉去做全表合计，也不调用 `knowledge_search`。

选中的已确认指标 `group_by` 非空：`covered=false`，`code=group_by_unsupported`，`do_not_fall_back=true`。不生成带 `GROUP BY` 的语句。分组上限 50 在 v1 不使用。

本库没有同一内容哈希的电子表格格子，或绑定 `broken=1`：`code=cells_not_in_store`，`do_not_fall_back=true`。见发布一节。企业缓存上的调用直接落在这个码，因为那份文件没有 `kb_cells`。

阈值就是 1。没有「0.7 也可以算」的第二档。这些码都是正常工具结果，不是 `ToolExecutionOutcomeError`。

### ask 的 SQL

只有 `covered=true` 才生成语句。程序从 `expr_json` 生成**一条**参数化语句，没有过滤值，没有 `GROUP BY`。每个 `Col` 必须同时满足：

- 出现在该主体的 `StructuredCatalog` 结果里（同一套成员过滤），并且
- 出现在本题命中的那条已确认指标的绑定里，并且
- `kb_columns.status='active'`，类型与运算相符（`sum/avg/min/max` 要求 `number`；`count` 计非空单元格）。

任一失败：不执行，`code=metric_sql_invalid` 或 `metric_column_disabled`，`do_not_fall_back=true`。

单列合计：

```sql
SELECT SUM(c.number_value)
FROM kb_cells c
WHERE c.table_id = ? AND c.column_id = ? AND c.number_value IS NOT NULL
```

这条用 `idx_kb_cells_number`。`count` 把 `SUM` 换成 `COUNT(*)`，谓词仍是 `table_id` 加 `column_id`。同一数据集上的四则运算是同一条 `SELECT` 里的标量聚合，叶子都检查过。减法示例：

```sql
SELECT SUM(CASE WHEN c.column_id = ? THEN c.number_value END)
     - SUM(CASE WHEN c.column_id = ? THEN c.number_value END)
FROM kb_cells c
WHERE c.table_id = ? AND c.column_id IN (?, ?) AND c.number_value IS NOT NULL
```

`add` / `mul` / `div` 用同样的形状，只换运算符。`div` 的分母聚合为 0 时返回 `metric_sql_invalid`，不执行除法。深度仍受 `OntologyExpr` 上限 6 约束。字面量只走占位符，占位符只有列 id 和表 id，没有过滤值。语句超时 3 秒。

表达式引用另一个数据集时，只有 `kb_ontology_joins` 为 `status=confirmed` 且 `broken=0` 才把连接放进这一条语句。连接条件是连接行上的两个列 id，按 `row_id` 挂回各自的度量列，键列的 `normalized_value` 相等：

```sql
SELECT SUM(m.number_value)
FROM kb_cells m
JOIN kb_cells jl
  ON jl.row_id = m.row_id AND jl.table_id = m.table_id AND jl.column_id = ?
JOIN kb_cells jr
  ON jr.table_id = ? AND jr.column_id = ? AND jr.normalized_value = jl.normalized_value
WHERE m.table_id = ? AND m.column_id = ? AND m.number_value IS NOT NULL
```

没有这样的已确认连接时，`code=join_not_confirmed`，`do_not_fall_back=true`，不执行。四则运算的另一侧同样先收成标量，再放进这一条语句；做不到时 `metric_sql_invalid`，不拼第二套方言。

返回给模型的是一个数、生成的 SQL 文本、步骤（术语 id、连接 id、指标 id）和引用（来源标题、`sheet_name`）。聚合不编造行号。不返回工作簿正文，不返回最多 100 行的 `SearchStructured` 水合行。v1 的 `Rows` 为空。

`not_measure` 的 `do_not_fall_back=false`。`filter_unsupported`、`group_by_unsupported`、`metric_not_confirmed`、`metric_ambiguous`、`cells_not_in_store` 以及执行期失败码的 `do_not_fall_back=true`。为真时不调用 `knowledge_search`，也不调用 `SearchStructured` 去编一个数。

### 单表过滤继续走旧入口

`SearchStructured` 的签名、默认 20、上限 100 不变。设置页现有的列过滤继续调用它。本体开关关闭时，这条路径没有分支。

## 管理界面

不新增应用，不给 `KnowledgeSettingsPanel` 加第十个顶层子页，也不把编辑器写进该文件。检索页里现有的结构化目录每一行增加一个按钮「数据本体」。点击后渲染**新**组件 `guiapp/frontend/src/components/settings/KnowledgeDataOntologyPanel.tsx`。父组件只传入 `sourceId` 和 `tableId`。

面板内容：

- 该来源的数据集列表：`sheet_name`、行数、`ontology_state`、活动列数、停用列数、断裂绑定数。
- 术语表：名称、同义词、说明、`suggested` 或 `confirmed`、绑定的表和列、断裂标记。
- 连接和指标，同样标出 `broken`。
- 「用这句话试」调用试运行绑定，展示 `check_answerable` 的覆盖结果；覆盖通过时再展示 SQL、数值和表/列引用。
- 确认、拒绝、编辑。编辑保存后后端重嵌术语。拒绝写抑制表。下一次编译不覆盖 `confirmed` 字段，也不复活被抑制的草稿。

新的 Go 绑定放在新文件 `guiapp/data_ontology_bindings.go`，避免继续膨胀 `app_knowledge.go`：

| 绑定（新） | 作用 |
| --- | --- |
| `KnowledgeListDatasets` | 一个来源下的数据集、列稳定性、断裂绑定 |
| `KnowledgeListOntology` | 术语、连接、指标 |
| `KnowledgeOntologyTry` | 「用这句话试」 |
| `KnowledgeUpdateOntologyTerm` | 编辑并重嵌。把 `edited` 置 1 |
| `KnowledgeConfirmOntologyTerm` | `suggested` → `confirmed` |
| `KnowledgeRejectOntologyTerm` | 删除建议稿并写抑制 |
| `KnowledgeConfirmOntologyMetric` | 唯一能把指标写成 `confirmed` 的入口。先跑表达式校验 |
| `KnowledgeRejectOntologyMetric` | 抑制 |
| `KnowledgeRejectOntologyJoin` | 抑制 |
| `KnowledgeRecompileOntology` | 手动重新排队 |

这些绑定走与 `KnowledgeStructuredCatalog` 相同的主体归一（`normalizeKnowledgeStructuredCatalogOptions` 那条成员路径）。前端测试放在 `guiapp/frontend/src/components/settings/__tests__/KnowledgeDataOntologyPanel.test.tsx`。`npx vitest` 的 cwd 必须是 `guiapp/frontend`，用例路径相对 `frontend/src`。

## 智能体怎么用

五个操作的名字和参数是固定的。实现是同一组存储方法：`OntologyReadiness`、`OntologySearchTerms`、`OntologyGetTerm`、`OntologyCheckAnswerable`、`OntologyAsk`（均新，包 `corelib/knowledge`）。四个调用面不许各写一份 SQL。

| 工具 | 参数 | 结果 |
| --- | --- | --- |
| `data_ontology_readiness` | 无 | 开关、可见数据集计数、各状态计数、已确认指标数 |
| `data_ontology_search_terms` | `query` 必填，`limit` 默认 8、最大 20 | 术语、状态、可见绑定、表名。不是列目录 |
| `data_ontology_get_term` | `term_id` 与 `dataset_id` 二选一 | 一条术语，或一个数据集上的术语（describe）。列只出现在绑定里。停用列以 `broken` 出现 |
| `data_ontology_check_answerable` | `question` 必填 | `kind`、`covered`、`coverage`、`matched`、`missing`、`nearest`、`reason` |
| `data_ontology_ask` | `question` 必填 | 见上一节。已确认过滤题是 `filter_unsupported` 且 `do_not_fall_back=true`。只命中建议稿是 `not_measure` 且 `do_not_fall_back=false` |

工具预算：一次判定加一次执行。未覆盖就停止。不把失败包装成可重试错误。

### 为什么不交给语义规划器做「是不是度量题」

语义规划器消费的是已经类型化的 `CapabilityNeed`（`corelib/tool/semantic_planner.go`）。工具头是离线训练的 49 类逻辑回归（`corelib/tool/toolhead.go`），新名字不在 `label_table` 里就不会被顶上来。`semanticModelFunctionNames` 把知识读取收成一个函数 `knowledge_search`。托管回合实际渲染的是 `semantic_read_trusted_knowledge`，schema 只有 `query`（`TestIMSemanticKnowledgeReadUsesClosedHostAdapter` 锁住了这一点）。

这层回答「要不要读知识库」，不回答「销售额是哪条已确认指标」。再造一个规划器，或用 `哪些/什么/吗` 去分流，都和现有禁令冲突。业务术语也不得注册进 `BuiltinCapabilityOntology`。

做法是显式工具加提示约定，而不是新规划器：

- 不新增能力 id 来表示每个业务术语。五个工具在遗留目录 `legacy_adapter_catalog.go` 里挂到**已有**的 `knowledge.read.local`，效果 `EffectReadOnly`，这样未登记的名字不会被 `annotateSemanticTool` 在非托管回合丢掉。它们不映射进 `semanticModelFunctionNames`，避免被折成 `knowledge_search`。
- 托管 GUI 回合：在发布知识读取面时，由新函数 `appendDataOntologyTools`（新文件 `guiapp/semantic_data_ontology.go`）追加授权。不修改 `semanticTrustedKnowledgeReadInvocationSchema`。追加的授权与该次 `knowledge.read.local` 选择同一主体、同一路线修订。开关关闭或没有活动数据集时不追加。
- 用户已确认：托管 GUI 的知识回合只追加 `data_ontology_check_answerable` 和 `data_ontology_ask`。五个工具不全部挂上托管面。`readiness`、`search_terms` 和 `get_term` 留在编程子代理、MCP 和设置页。`ask` 的返回里已经带有命中的术语和缺失片段，托管回合不需要再浏览目录。这是为了不把五份 schema 加进每一次散文知识检索。见 Key Decision 14。
- 提示约定写在这两个工具的 description 里，并在 `corelib/agent/prompt_blocks.go` 已有的「先记忆再知识库」段落加一句：这两个工具在列表里时，从表里要一个数必须先 `data_ontology_check_answerable` 再 `data_ontology_ask`；`do_not_fall_back=true` 的结果就是答案，禁止再用 `knowledge_search` 的正文算出一个数。`do_not_fall_back=false` 的 `not_measure` 不封锁散文。不增加疑问词表。
- 宿主拒绝是新函数 `refuseUngroundedMeasureAnswer`，写在 `corelib/agent/loop.go` 的 `RunLoop` 里、`finish` 闭包之中（闭包从约 1722 行开始，正常文本从 `finish(LoopResult{Text: finalText, ...})` 返回）。它改写的字段是 `agent.LoopResult.Text`。编程子代理也走 `agent.RunLoop`，可见文本就是这个 `Text`：`coding_subagent.go` 把它交给 `compactSubAgentModelSummary(result.Text)`，也放进 `codingToolExecutionResult{Text: result.Text}`。不在 `sharedAgentLoopCallbacks` 上另选一个汇合点。函数只看本回合已经返回的工具结果，不看问题用词。若 `check_answerable` 或 `ask` 已经给出 `kind=measure` 且 `covered=false`，而 `Text` 里出现了数字，且成功的 `ask` 结果里没有这个数，则用该次结果的 `missing` / `nearest` 替换这段数字结论。覆盖情况未知时（模型根本没调工具，或结果是 `not_measure`）不扫描数字，以免把「一共 3 个文件」或一段解释判死。

`LightTurnToolAllowlist`（`corelib/agent/light_tools.go`）加入 `data_ontology_check_answerable` 和 `data_ontology_ask`，这样已经授权的短回合不会被档案剥掉。grant 表也要有这两个名字，否则 `IsToolAllowedForPromptProfile` 在 grant 未命中后会落到 `IsLightTurnToolAllowed`：白名单里有名字就会放行。工具实现自己再检查：`data_ontology_enabled` 为 nil 或 false，或者没有活动数据集时，`data_ontology_check_answerable`、`data_ontology_ask` 和 `local_data_ask` 直接拒绝。`local_data_ask` 的 light 例外与 `local_knowledge_search` 一样，是函数前部的具名提前返回（hub bot 且模块已绑定），不是白名单落点。不把白名单条目删掉来「修」这个落点，那会让短回合看不见工具。

### 编程子代理

在 `codingSubAgentCallbacks.BuildTools` 里，紧挨 `knowledgeSearchToolDef()` 追加五个工具定义，位置在目标计划 / 询问 / 运行类 `return` 之前。`remoteCodingCallbacks.BuildTools` 同样在 2960 行附近追加。

同时把五个名字加进：

- `isCodingInquiryTool`、`isGoalPlanPhaseTool`、`isCodingOperationalTool`
- `isRemoteCodingInquiryTool`、`isRemoteCodingOperationalTool` 以及 `filterRemoteCodingOperationalTools` 的 switch
- `codingStaticCompatibilityInventory` 的 local 和 remote 两项，能力 `CapabilityKnowledgeReadLocal`，效果 `EffectReadOnly`，绑定域 `knowledge-owner`
- `codingSubAgentSpawnRoleTools` 的 explorer 和 reviewer
- `coding_subagent.go` 里所有把 `knowledge_search` 当成只读放行的 `case`（执行、只读姿态、静态兼容）

漏掉清单或白名单的任意一处，询问姿态会在提前返回时把工具裁掉。动态生命周期把 `BuildTools` 收成 nil 时，走上面的托管授权追加，不依赖静态腰带。

读范围与 `codingKnowledgeReadOptions` 相同：桌面拥有的会话用成员读，其他会话保持 `project_path` 约束。工具定义仍在姿态过滤之前追加。

### 桌面 bot

不把度量塞进 `local_knowledge_search`。那个工具的契约是片段检索，返回体一旦混进「答不了」，模型会把它当成检索失败再去搜文档。

新增同级运行时模块工具 `local_data_ask`（`MaClawSrv/desktop_local_task.go`）。参数只有 `question`。实现调用与 GUI 相同的 `OntologyAsk`，经中继打到 MCP 的 `data_ontology_ask`。它不在内部调用 `knowledge_search`。

`IsToolAllowedForPromptProfile` 增加与 `local_knowledge_search` 并列的提前返回：hub bot、模块已绑定、名字是 `local_data_ask`。这是具名例外，不是 grant 落点之后的白名单。`local_task` 的工具别名增加 `data_ontology_ask`，这样只持有 `local_task` 的调用也能到达同一实现。light 档案必须放行这个名字，否则短的「销售额多少」会丢掉能力。实现内部在开关为 nil 或 false 时拒绝，不因为白名单里有名字就执行。bot 的 SQL 跑在桌面个人库，不跑在 Hub 上，也不跑在没有格子的 `enterprise_knowledge.db` 上。

bot 侧不再暴露另外四个名字。`ask` 的载荷已经包含命中术语、缺失片段和 SQL。设置页和 MCP 仍提供全部五个，供人和完整工具带使用。

### MCP

`mcpToolDefinitions` 和 `callTool` 增加五个分支，处理函数新文件 `guiapp/mcp_data_ontology.go`，内部调用 `App` 上与 `mcpKnowledgeSearch` 相同的知识库打开方式和主体。五个名字都算知识读：

- `localRelayMCPHost` 的 `isKnowledgeRead` 从单个名字改成集合，MCP 任务开关关闭时仍可用。
- `mcpHostRelayTool` 白名单加入这五个名字。
- 不把 `StructuredCatalog` 暴露成 MCP 工具。模型通过术语到达列。

鉴权不变：Bearer 对回环和局域网都强制，`mcpOriginAllowed` 不放宽。

## 效率目标

这些数字来自查询形状和现有上限，不是假装测过的墙钟毫秒。

| 目标 | 依据 |
| --- | --- |
| 表头未变的再导入分配 0 个 `ktbl` / `kcol` id | 对齐规则。行和单元格 id 仍全部分配，因为值全量重写 |
| 已确认指标的裸合计是一条无过滤 SQL，精确命中时 0 次嵌入 | `idx_kb_cells_number` 上的参数化标量聚合。没有 `GROUP BY`，没有过滤占位符。嵌入只在没有已确认精确命中时做一次查询向量 |
| 一个数据集的画像是 1 条带 `table_id` 的 `GROUP BY column_id`，加每列 1 条带 `table_id` 的 `LIMIT 8` | 空单元格数是 `row_count - COUNT(*)`。超时各 2 秒。不把工作表送进模型 |
| 连接探针最多 500 个左值，两侧都带 `table_id`，`LIMIT 1` 即停 | 超时 2 秒记 `join_probe_not_attempted`，不插入、不标断裂。零行才是不插入的真否定 |
| 导入事务不包含模型调用 | 编译在两次提交之后排队：目录导入走 `scheduleImportPostWork`，URL/刷新走 `replaceSourceDerivedRowsWithSpreadsheet` 返回成功的那一刻。行向量回填只发生在前一条路径和 `rebuild.go`，不发生在 `url.go` |
| 模型上下文是命中的术语和认证过的 SQL | 不附带工作簿正文，不附带 `SearchStructured` 的最多 100 行 |
| `SearchStructured` 的 20/100 上限保持不变 | 只服务行过滤，不服务合计 |

用户能看到的延迟：文件导入的完成时刻等于今天的提交时刻（少了删列建列，多了按表头对齐，仍在同一事务）。本体是之后的状态变化。

## API 与界面变更

存储方法（新，`corelib/knowledge`）：

```go
func (s *SQLiteStore) OntologyReadiness(ctx context.Context, opts SearchOptions) (OntologyReadiness, error)
func (s *SQLiteStore) OntologySearchTerms(ctx context.Context, opts SearchOptions) (OntologyTermList, error)
func (s *SQLiteStore) OntologyGetTerm(ctx context.Context, opts OntologyGetOptions) (OntologyTermList, error)
func (s *SQLiteStore) OntologyCheckAnswerable(ctx context.Context, opts SearchOptions) (OntologyCoverage, error)
func (s *SQLiteStore) OntologyAsk(ctx context.Context, opts SearchOptions) (OntologyAnswer, error)
```

`SearchOptions` 已有 `OwnerID`、`UseMembership`、`TenantID`、`ProjectPath`、`SearchScope`、`Query`。不新造一套权限参数。`OntologyGetOptions` 增加 `TermID` 和 `DatasetID`。

`OntologyAnswer` 至少包含：`OK`、`Code`、`Value`、`Rows`、`SQL`、`Steps`、`Citations`、`Missing`、`Nearest`、`DoNotFallBack`。`Code` 的 v1 取值是：

| 码 | 何时 | `DoNotFallBack` | 是否执行 SQL |
| --- | --- | --- | --- |
| `ok` | 一条无过滤合计 | false | 是 |
| `not_measure` | 无已确认命中，或残留只是解释/定义，或只有建议稿 | false | 否 |
| `filter_unsupported` | 已确认指标之外还有编不出的残留 | true | 否 |
| `group_by_unsupported` | 选中指标的 `group_by` 非空 | true | 否 |
| `metric_not_confirmed` | 只有已确认数值术语，没有已确认指标，且残留为空 | true | 否 |
| `metric_ambiguous` | 多于一条已确认指标 | true | 否 |
| `metric_column_disabled` | 叶子列停用 | true | 否 |
| `metric_sql_invalid` | 表达式或除零不合法 | true | 否 |
| `join_not_confirmed` | 表达式跨数据集但没有未断裂的已确认连接 | true | 否 |
| `cells_not_in_store` | 当前库没有同一内容哈希的格子，或绑定断裂 | true | 否 |

v1 不再使用笼统的 `unanswerable` 和 `missing_phrase`。GUI、编程、bot、MCP 都调用 `OntologyAsk`，不复制构造器。五个工具的 JSON schema 只有一份，新函数 `DataOntologyToolDefs`（`corelib/knowledge`，PR 5）。PR 6、PR 7、PR 8 调用它，不各写一份无 SQL 的 schema。

配置项（新，`corelib/app_config.go`）：

```go
// DataOntologyEnabled 打开表格本体的编译、工具和设置页入口。
// nil 与 false 都是关闭。必须显式 true。不要做成 DatabaseToolEnabled 那种 nil 即开。
DataOntologyEnabled *bool `json:"data_ontology_enabled,omitempty"`
```

知识分享包字段（新增，可省略）：

```go
type guiKnowledgePackage struct {
    Manifest guiKnowledgePackageManifest `json:"manifest"`
    Sources  []guiKnowledgePackageSource `json:"sources"`
    Ontology *OntologyPublishDocument    `json:"ontology,omitempty"` // 新增
}
```

`OntologyPublishDocument`（新增）含 `format=maclaw.ontology.package`、`revision`、`publisher_user_id`，以及只用逻辑键描述的已确认术语、绑定、连接、指标。没有新的 Wails 发布方法。`KnowledgeShareToHub` 与 `KnowledgeUpdateHubShare` 的请求体不新增顶层字段，本体在 `package_json` 里面。

企业库拉取（新增，旧客户端忽略）：`PullOp` 增加可选字段 `ontology_url`、`ontology_sha256`、`ontology_bytes`。这三个字段从该修订的 `payload_json` 读出。`UpdateChangelogPackage`（`hub/internal/store/sqlite/digital_asset_repo.go`）只更新 `package_status`、`package_ref`、`package_sha256`、`package_bytes`、`content_hash`、`error_message`、`ready_at`，不写 `payload_json`。`InsertChangelog` 在插入时写 `payload_json`，附带对象是在 JSONL 写完之后才有的，所以需要新方法：

```go
// 新增。DigitalAssetRepository 与 sqlite digitalAssetRepo 各一份。
// 不扩展 UpdateChangelogPackage 的参数，避免调用方误以为它已经会写 payload。
func (r *digitalAssetRepo) UpdateChangelogPayloadJSON(ctx context.Context, tenantID, libraryID string, rev int64, payloadJSON string) error
```

它只 `UPDATE digital_asset_changelog SET payload_json = ?`，条件是 `tenant_id`、`library_id`、`rev`。调用点在附带文件写完之后、`UpdateChangelogPackage` 把修订标成 `ready` 之前或紧挨着它。键是 `ontology_ref`、`ontology_sha256`、`ontology_bytes`、`ontology_status`。`ListChangelogSince` 已经选出 `payload_json`。`Pull`（`hub/internal/digitalasset/service.go`）今天只把包 URL、SHA 和字节数放进 `PullOp`；改为解析这些键再填可选字段。附带文件缺失时三个可选字段留空，不把知识包 URL 改掉。

下载仍是 `DigitalAssetSyncPackageHandler`。新增可选查询 `part=ontology`。不带查询时仍回 JSONL。权限仍是 `CanAccessLibrary`。`digital_asset_changelog` 不新增列。

`PackageSource`（`corelib/knowledge/package_import.go`）今天没有 `ContentHash`。`KnowledgeImportHubShare` 把 `guiKnowledgePackageSource` 收成 `PackageSource` 时丢掉了 `ContentHash`，而 `buildGUIKnowledgePackage` 已经从 `knowledge_sources.content_hash` 抄进分享 JSON。`sharePackageFile.Sources`（`hub/internal/digitalasset/import_share.go`）同样没有该字段，`json.Unmarshal` 会丢掉。三处一起加：

```go
// PackageSource 新增字段。
ContentHash string

// sharePackageFile.Sources 的匿名结构新增。
ContentHash string `json:"content_hash,omitempty"`
```

`KnowledgeImportHubShare` 的映射抄上 `item.ContentHash`。查找依赖的是本体文档里的 `source_content_hash`，它必须活过分享 JSON 和 `sharePackageFile.Ontology`。工作簿哈希的另一份副本是本机目录导入写下的 `knowledge_sources.content_hash`：`scan.go` 的 `fileSHA256`，经 `BuildSourceFromImport` 的 `item.FileHash` 写入。

`SaveText` 用正文自己的哈希做去重（`buildTextSourceAndNodes`，`findExistingTextSourceForSave`）。`ImportPackageSources` 不把 `PackageSource.ContentHash` 传进 `TextSaveRequest`。分享导入的正文来源没有 `kb_tables`。若把工作簿哈希 UPDATE 到这条正文上，`lookupContentHashes` 会把正文当成那个文件，仍然没有格子。因此重新绑定不读这条正文来源的 `content_hash`。

存储方法（新增）：

```go
func (s *SQLiteStore) BuildPublishedOntology(ctx context.Context, sourceIDs []string) (OntologyPublishDocument, error)
func (s *SQLiteStore) RebindPublishedOntology(ctx context.Context, doc OntologyPublishDocument, assetKind, assetID string) (OntologyRebindResult, error)
func upsertPublishedOntologyBaseline(ctx context.Context, s *SQLiteStore, doc OntologyPublishDocument, assetKind, assetID string, revision int64) error
func (s *SQLiteStore) rebindPublishedOntologyAfterSpreadsheetCommit(ctx context.Context, sourceID string) error
func ensurePublishedOntologyBaselineTable(ctx context.Context, db *sql.DB) error
```

`upsertPublishedOntologyBaseline`、`rebindPublishedOntologyAfterSpreadsheetCommit`、`ensurePublishedOntologyBaselineTable` 都是新符号。`RebindPublishedOntology` 不执行业务 SQL。执行仍是 `OntologyAsk`，并且只对它打开的那份库。它先 upsert 基线，再在个人库上走第 1 步到第 5 步。绑定写成可执行行的条件见发布一节：个人库里已有同一 `content_hash` 的电子表格列。对不上时只保存基线文档，绑定保持断裂，`OntologyAsk` 返回 `cells_not_in_store`。企业库文件的调用方只用 `upsertPublishedOntologyBaseline`。

桌面绑定器装在共享客户端上，只有 `ensureEnterpriseSyncAgent` 设置：

```go
// 新。MaClawSrv 不设置。错误由 syncLibraryPages 记录，不失败已经成功的 JSONL。
type PersonalOntologyBinder func(ctx context.Context, libraryID string, rev int64, document []byte) error

func (a *SyncAgent) SetPersonalOntologyBinder(fn PersonalOntologyBinder)
```

## 安全与隐私

- 威胁是「模型或 MCP 调用方让知识库执行任意 SQL」和「读到别的主体的表」。表达式白名单、目录检查、本题术语检查、占位符、成员过滤同时使用。四道里任何一道失败都不执行。
- 本体没有自己的成员行。读不到来源就读不到术语。`tenant_id` 沿用调用者带入的过滤，不放宽空租户去匹配其他租户。
- 画像样本可能是个人信息。日志只记 `source_id`、`dataset_id`、`column_id`、行数、耗时、generation、错误码。不记样本值，不记完整 SQL 字面量。SQL 文本可以回到「用这句话试」的界面，因为那是文件拥有者自己的库。
- 模型提示把画像放在明确的数据围栏里，并声明表头和样本是数据不是指令。输出只接受指定 JSON。
- MCP 沿用 `knowledge_search` 的只读同意信封。不因为是本体就绕过 Bearer。不记录完整密钥；现有 `mcpMaskKey` 不变。
- 确认指标的绑定是桌面设置页的用户动作，不接受来自模型工具的 `confirm`。五个工具全部只读。
- 发布出去的本体只有已确认术语、同义词、列绑定、连接和已确认指标，外加数据集逻辑身份。建议稿不进包。包里没有单元格、没有发布端 `kb_columns.id`、没有数据源凭证。Hub 与 MaClawSrv 不执行这份业务 SQL。SQL 只在 `OntologyAsk` 打开的个人库上执行，而且该库要已经有同一内容哈希的格子。企业缓存保存文档，不执行合计。发布文档不等于发布工作簿字节。
- 看得见本体的人，就是看得见那份知识分享或那份企业库的人。分享走 `knowledgeShareVisibleToPrincipal`（`public` / `hub` / `tenant` / `users` / 所有者）。企业库走 `CanAccessLibrary`。跨租户分享导入现有 `cross_tenant_share` 拒绝保持不变。
- 停用列上的已确认指标保持原表达式，执行失败可见。这避免「悄悄换成另一列仍然给出一个可信的数」。

## 可观测性

统一前缀 `[data-ontology]`，写入现有 `~/.maclaw/logs/maclaw.log`：

- `compile start source= dataset= generation=`
- `compile profile dataset= columns= ms=`
- `compile model dataset= ms= err=`
- `compile write dataset= terms= joins= metrics= generation=`
- `compile superseded source= generation=`
- `ask code= metric= ms=`（不含字面量）。`cells_not_in_store` 和 `filter_unsupported` 也走这一行。
- `compile join dataset= result=not_attempted`（探针超时，不含样本值）
- 企业附带对象过大：`[data-ontology] publish skipped reason=too_large`
- 附带对象下载、校验、落盘、企业库 upsert 或个人绑定器失败：`[data-ontology] sidecar skipped library= rev= reason=`。不写文档正文，不写单元格值。
- 电子表格提交后的补绑定失败：`[data-ontology] rebind skipped source= reason=`

不新增指标后端。失败码进编译行的 `error` 列，设置页直接读 `kb_ontology_compiles` 最新一行。没有分页告警。开关关闭时编译和 ask 日志不出现。附带对象和补绑定的两行在开关为 nil 时仍然写，因为默认关闭的订阅端也要接收基线。

## 失败模式

| 情况 | 行为 |
| --- | --- |
| 编译时模型不可用 | 数据可检索。已确认本体保持。`draft_failed`。新列至多得到表头回退建议稿 |
| 第二次导入赶上第一次编译 | 旧 generation 丢弃。不把过期草稿写到新列 id 上 |
| 指标表达式校验失败 | 不执行。界面上该指标不可确认 |
| 列停用 | 绑定和指标 `broken=1`。不改指 |
| 连接探针零行 | 不插入。已有连接标 `broken=1`，列 id 不变 |
| 连接探针超时或扫描失败 | 不插入，不把已有连接标成 `broken`。编译行记 `join_probe_not_attempted`。术语草稿仍可 `draft_ready` |
| 已确认指标带有 v1 编不出的残留 | `filter_unsupported`，不生成 SQL，`do_not_fall_back=true` |
| 只有建议稿的普通句子 | `not_measure`，`do_not_fall_back=false`。散文和 `SearchStructured` 仍可用 |
| 企业缓存或个人库没有格子 | 基线文档可以在。`OntologyAsk` 返回 `cells_not_in_store`，不编数 |
| 开关关闭 | 不排队、不注册工具、不渲染面板，不创建术语等作业表。`SearchStructured` 与 `knowledge_search` 不变。企业库打开仍创建 `kb_ontology_published_baselines` |
| 本体作业表被人工删除且开关关闭 | 下一次 `ensureDataOntologySchema` 不重建作业表。`kb_*` 对齐逻辑不读取它们。企业库下一次 `Open` / `EnsureStore` 会把基线表再建成空表，不重建作业表 |
| 附带对象下载、校验或企业库基线写入失败 | 知识 JSONL 已经 `applyPackage` 成功。记 `sidecar skipped`，不把这个错误返回给库同步。不删除上一版基线。文件没有落盘时不调用个人绑定器 |
| 个人绑定器或提交后重新绑定失败 | 记日志，不回滚已提交的 JSONL 或电子表格。下一次对上 `source_content_hash` 的提交再调用 `RebindPublishedOntology` |
| 主体没有成员 | 术语列表为空。不回退到无主数据 |

## 本体随知识库发布

Hub 上的企业数字资产就是租户知识库，不是另一套系统。表 `digital_asset_libraries` 的注释写的是 tenant-owned knowledge。个人侧已经有知识分享：桌面 `KnowledgeShareToHub` 把 `guiKnowledgePackage` 放进 `package_json`，`POST {hub}/api/knowledge/shares`。Hub 的 `CreateKnowledgeShareHandler` 只检查 JSON 合法且不超过 50MB，然后把原文写到 `local:knowledge-packages/<id>.json`（`saveKnowledgeSharePackage`）。下载 `GET /api/knowledge/shares/{id}/package` 原样回这个文件。企业库侧是另一条已经存在的通道：库内容变更后 `advanceContentAfterImportLocked` 调用 `ExportSnapshot` 写出 `rev_N.jsonl`，`content_rev` 加一，客户端 `SyncAgent` 拉取 `replace_snapshot` 或 `upsert_sources`。本设计把已确认本体挂在这两条通道上。

### 数据流

```mermaid
flowchart LR
  confirm["桌面确认术语和指标"]
  pack["组装已确认本体文档"]
  share["个人分享 package_json.ontology"]
  lib["企业库同一 library id"]
  side["rev_N.ontology.json 加 payload_json"]
  baseEnt["enterprise_knowledge.db 只存基线文档"]
  desk["桌面 ensureEnterpriseSyncAgent 的绑定器"]
  basePer["个人 knowledge.db 的基线表"]
  commit["电子表格提交"]
  cells["个人库 kb_cells"]
  rebind["个人库 RebindPublishedOntology"]
  ask["OntologyAsk 在个人库返回数"]
  confirm --> pack
  pack --> share
  pack --> lib
  lib --> side
  side --> baseEnt
  side --> desk
  desk --> basePer
  share --> basePer
  basePer --> rebind
  commit --> cells
  cells --> rebind
  rebind --> ask
```

确认发生在发布者本机。`KnowledgeShareToHub`、`KnowledgeUpdateHubShare` 和 `toolKnowledgeShareToHub` 在开关打开且该来源有已确认本体时，把文档放进现有包。`KnowledgeSettingsPanel` 的分享对话框继续调 `KnowledgeShareToHub`，不新做资产页。管理员把这份分享导入企业库时，`ImportKnowledgeShare` 读到包内本体，写成该库这一修订的附带对象。两条通道都运输文档。企业同步把文档放进 `enterprise_knowledge.db` 的基线表，不创建格子，因此图上没有从企业基线指向 `OntologyAsk` 的边，重新绑定的第 1 步到第 5 步也不在那份文件上跑。桌面绑定器把同一份附带 JSON 写进个人库基线并调用 `RebindPublishedOntology`。电子表格提交是第二条个人库触发：基线文档里的 `source_content_hash` 等于新来源的 `content_hash` 时，再调用同一次重新绑定。`OntologyAsk` 只读这次绑定之后的个人库。

### 格子在哪

`kb_cells` 只出现在导入过该工作簿字节的 SQLite 文件里。个人文件由 `openKnowledgeStore` 打开。四个调用面（GUI 工具、编程 `BuildTools`、MCP `mcpKnowledgeSearch` 所在进程、bot 中继到的桌面）都打开这份个人库。企业缓存路径是 `enterpriseknowledge.KnowledgeDBPath`，文件名 `enterprise_knowledge.db`。`applyPackage` 和 `DeleteSourcesByIDPrefix` 改写的是那份文件里 `dal_<libraryID>_` 前缀的来源。

`ExportSnapshot`（`corelib/knowledge/export.go`）写出的类型是 `manifest`、`summary`、`url_domain_policy`、`source`、`source_version`、`source_label`、`source_link`、`source_link_event`、`node`、`card`、`fact`。没有 `kb_tables`、`kb_columns`、`kb_rows`、`kb_cells`。`importSnapshotRecord` 对未知 `type` 增加 `UnknownRecords`，`snapshotImportResultError` 在 `AbortOnError` 时失败，`applyPackageWithImporter` 固定 `AbortOnError: true`。不新增快照类型。`guiKnowledgePackageSourceContent` 复制的是 `ListNodesBySource` 的节点文本。`ImportPackageSources` 只 `SaveText` / `SaveURL`。`enterpriseknowledge.MergeSearchResults` 合并的是文本命中（`guiapp/app_knowledge.go`、`agentservice/knowledge_integration.go`、`MaClawSrv/http_enterprise_knowledge.go`）。

所以 v1 不在 `enterprise_knowledge.db` 物化格子，也不写「同步之后 `OntologyAsk` 返回一个数」。把工作簿字节导入那份文件并让它执行 `OntologyAsk`：v1 不做，建议以后也不做。工作簿字节会吃掉 50MB 分享上限，也会让企业快照的前缀删除和格子生命周期缠在一起。企业缓存能列出已确认术语，作为企业数字资产的文档。它不能从那份文件单独回答一个数。`OntologyAsk` 若被指到那份文件，返回 `cells_not_in_store`。

### 发布什么

只发布 `confirmed` 且未抑制的术语（名称、同义词、说明）、列绑定、`broken=0` 的已确认连接、已确认指标，以及数据集的逻辑身份。`suggested` 草稿默认不出现。指标表达式里的叶子改写成逻辑列键，不写 `kb_columns.id`。

逻辑列键（新增，包内字段，不是 Hub 主键）：

- `source_content_hash`：发布者电子表格来源上的 `knowledge_sources.content_hash`。目录导入把它设成 `fileSHA256`（`scan.go`，`BuildSourceFromImport` 的 `item.FileHash`）。分享包的 `guiKnowledgePackageSource.ContentHash` 会带走它，本体文档再抄一份。企业库导入会改来源 id（`ks_<knowledge_id>_` 或 `dal_<library_id>_`）。`namespaceJSONL` 只改 id，不改这个哈希。重新绑定拿文档里的哈希去对，不拿被 `SaveText` 重算过的正文哈希去对。
- `sheet_name` 与 `sheet_key`：工作表名，以及首次冻结的表键。
- `column_key`：首次导入从 `raw_header` 冻结的列键，加上当时写在该行上的 `_2`、`_3` 后缀。不在发布时重新跑 `normalizeSpreadsheetHeader`，也不改用显示名 `column_name` 现算。

数据集逻辑身份是同一内容哈希加 `sheet_key`。连接的身份是两侧 `column_key` 按字典序排列。指标的身份是数据集逻辑身份加规范化后的 `expr_json`，叶子是 `column_key`。

不发布 `kb_cells`、行文本、画像样本、数据源口令。两条通道都不携带格子。本体附件也不补上格子。可执行的重新绑定只发生在个人库，并且该库里已经有 `isSpreadsheetKind` 的来源，其 `content_hash` 等于文档里的 `source_content_hash`。对不上就保持断裂，`OntologyAsk` 返回 `cells_not_in_store`。

### 为什么不写进 JSONL 新类型

`importSnapshotRecord` 对不认识的 `type` 增加 `UnknownRecords`。`snapshotImportResultError` 在 `AbortOnError` 时把未知记录当成整包失败。企业同步的 `applyPackageWithImporter` 固定 `AbortOnError: true`。若把本体行塞进 `rev_N.jsonl`，旧的 `SyncAgent` 会拒绝这一修订，知识库也同步不下来。这违反「旧 Hub 仍能导入知识」和「不破坏现有知识同步」。

分享包可以容纳。`package_json` 是不透明 JSON，旧 Hub 不剥离未知字段，旧桌面把包解进没有 `Ontology` 字段的结构时会忽略它。因此个人分享不新增 Hub 表，也不改 `knowledge_shares` 的列。

企业库的 JSONL 放不下而不破坏旧客户端。最小扩展点，仍是同一个 library id：

- 表：已有 `digital_asset_changelog.payload_json`（默认 `{}`）。`InsertChangelog` 在插入时写该列。`UpdateChangelogPackage` 不写它，所以附带对象用新增的 `UpdateChangelogPayloadJSON` 写入 `ontology_ref`、`ontology_sha256`、`ontology_bytes`、`ontology_status`。不新建 changelog 表，不给 `UpdateChangelogPackage` 增加一个它今天没有的字段。
- 文件：与 `rev_N.jsonl` 同目录的 `rev_N.ontology.json`。`content_hash` / `package_sha256` 仍只描述知识 JSONL，避免旧客户端的 SHA 校验对不上。附带对象不计入 `maxPackageBytes`（512MiB，`512 << 20`）。
- 接口：已有 `GET /api/digital-assets/libraries/{id}/sync/packages/{rev}`（`DigitalAssetSyncPackageHandler`）。增加可选查询 `part=ontology`（新增）。不带查询时仍回 JSONL，权限仍是 `CanAccessLibrary`，看不见库的人得到与现在相同的 404。
- 拉取结构：`Pull` 从 `payload_json` 填 `PullOp` 的可选字段 `ontology_url`、`ontology_sha256`、`ontology_bytes`。旧 `SyncAgent` 的匿名结构体没有这些字段，解码时丢弃，知识包 URL 不变。

`sharePackageFile`（`hub/internal/digitalasset/import_share.go`）今天没有本体字段，`json.Unmarshal` 会把包内本体丢掉。这里增加可选 `Ontology`（新增）和来源上的 `ContentHash`（新增）。`ImportKnowledgeShare` 在 `advanceContentAfterImportLocked` 写附带对象，并调用 `UpdateChangelogPayloadJSON`。这是同一条「分享导入企业库」路径，不是新资源。库内正文来源仍走现有知识宿主；不把工作簿哈希覆盖到 `SaveText` 算出的正文哈希上。文档里的 `source_content_hash` 随 `Ontology` 进附带文件。

### 桌面、服务、Hub 各自改哪里

`guiapp`：

- `buildGUIKnowledgePackage` 在开关打开时填充 `guiKnowledgePackage.Ontology`（新增，`json:"ontology,omitempty"`）。没有已确认对象时省略该字段，包字节与今天一致。
- `KnowledgeShareToHub` 与 `KnowledgeUpdateHubShare` 继续走 `buildGUIKnowledgeSharePayloadWithinLimits`。`toolKnowledgeShareToHub` 不新造工具，它已经调用 `KnowledgeShareToHub`。
- `KnowledgeImportHubShare` 映射 `ContentHash`，并在 `ImportPackageSources` 之后对 `openKnowledgeStore` 打开的个人库调用 `RebindPublishedOntology`。该函数先把包内本体 upsert 进个人库的 `kb_ontology_published_baselines`，再走第 1 步到第 5 步。没有该字段时返回值与今天相同。当时个人库还没有同一内容哈希的电子表格列时，基线文档留下，可执行绑定保持断裂。之后的电子表格提交走下面的第二条触发，不要求用户再导入一次分享。
- `KnowledgeSettingsPanel.tsx` 的分享对话框只加一句说明：已确认数据本体随这份知识发布。不新增顶栏，不新增资产类型页面。
- `app_enterprise_knowledge.go` 的 `ensureEnterpriseSyncAgent` 是桌面侧构造 `SyncAgent` 的地方（`enterpriseknowledge.NewSyncAgent`）。它在 `StartBackground` 之前调用新方法 `SetPersonalOntologyBinder`。`MaClawSrv/enterprise_sync.go` 里的 `NewSyncAgent` 不调用这个方法。

`corelib/knowledge`：

- 新文件 `ontology_publish.go`：`BuildPublishedOntology`、`RebindPublishedOntology`。
- 新表 `kb_ontology_overlays`：订阅者对已同步术语的本地修改。键是主体、`asset_kind`（`share` 或 `library`）、`asset_id`、逻辑列键或术语逻辑键、字段名。不以外键指向 `knowledge_sources`，因此 `DeleteSourcesByIDPrefix` 删不到它。
- 新表 `kb_ontology_published_baselines`（PR 9 才建，不提升 `knowledgeSchemaVersionV2`）。创建函数是 `ensurePublishedOntologyBaselineTable`（新），只执行这一张表的 `CREATE TABLE IF NOT EXISTS`，不创建术语、绑定、连接、指标、编译、抑制和术语 FTS。无指向 `knowledge_sources`、`kb_tables` 或 `kb_columns` 的外键。主键是主体、`asset_kind`（`share` 或 `library`）、`asset_id`。行内存整份 `OntologyPublishDocument` JSON 和 `revision`。`DeleteSourcesByIDPrefix` 不碰这张表。某一修订没有附带对象时不删除已有行。
- 企业库打开时总是调用这个创建函数，即使 `data_ontology_enabled` 为 nil 或 false。调用点是 `enterpriseknowledge.Open` 和 `Client.EnsureStore`，都在 `knowledge.NewSQLiteStore(KnowledgeDBPath)` 成功之后。`KnowledgeDBPath` 的文件名是 `enterprise_knowledge.db`。创建失败只记 `[data-ontology]` 日志，不让 `Open` / `EnsureStore` 失败，这样 JSONL 的 `applyPackage` 仍能继续。`validateSnapshotPackage` 打开的临时 `knowledge.db` 不是企业库文件，不调用这个函数。个人库不在 `NewSQLiteStore` 里建这张表；个人库的创建发生在下面的 upsert / `RebindPublishedOntology`。
- `ensureDataOntologySchema` 在开关为 nil 或 false、且作业表不存在时仍然直接返回，不创建作业表，也不把基线表捎带创建。开关打开时它可以再调用一次基线表创建函数，重复的 `CREATE TABLE IF NOT EXISTS` 无害。
- `origin=synced` 的术语、绑定、连接、指标只写进**个人库**，并且只挂到该库里已经存活的电子表格 `kb_tables` / `kb_columns` 上。这些列带 `origin`、`asset_id`、`revision`（新增）。发布者自己确认的行仍是 `origin=local`。编译只更新 `origin=local`。发布只读个人库里 `origin=local` 的已确认行，不读同步行，也不读覆盖层。不在 `enterprise_knowledge.db` 的 `dal_` 来源上物化这些行：`store.go` 打开库时 `PRAGMA foreign_keys=ON`，`kb_tables.source_id`、`kb_columns.table_id`、`kb_cells.column_id` 都是 `ON DELETE CASCADE`（`schema_v2.go`）。企业同步每次 `replace_snapshot` / `upsert_sources` 都先 `DeleteSourcesByIDPrefix`，挂在那些来源上的本体行会跟着消失。基线文档放在无外键的表里，才活得过下一次快照。

`corelib/enterpriseknowledge`：

- `sync.go` 的 pull 结构体增加可选本体字段。`syncLibraryPages` 在 `applyPackage` 返回 nil 之后处理附带对象。没有 `ontology_url` 时停在这里，与今天相同，并且不删除上一版基线行。有 `ontology_url` 时用 `downloadPackage` 下载，校验 SHA256，把字节写到企业数据目录的 `ontology/<libraryID>/rev_<rev>.ontology.json`。然后调用 `upsertPublishedOntologyBaseline`（新）把文档写入该企业库文件的基线表。这一步不调用 `RebindPublishedOntology`，不走第 1 步到第 5 步，不创建 `kb_cells`，也不在这份缓存上执行 `OntologyAsk`。
- 下载、校验、落盘或企业库 upsert 任一失败：记 `[data-ontology] sidecar skipped library= rev= reason=`，不把错误返回给 `syncLibraryPages`。已经成功的 JSONL 应用保持成功，`enterprise_library_state` 仍按今天更新 `last_rev`。不删除上一版基线行。文件没有落盘时不调用个人绑定器。
- 文件已经落盘且该 `SyncAgent` 设置了个人绑定器时，调用绑定器，把同一份字节交给个人库。绑定器返回的错误同样只记日志，不失败 JSONL 应用。
- 下载仍走 `downloadPackage` 的主机校验和 SHA256。附带对象单独计大小，不占用 JSONL 的 `maxPackageBytes`（512MiB）比较。

`MaClawSrv`：

- 不新增路由。`enterprise_sync.go` 已构造 `NewSyncAgent`，会跟着共享客户端下载附带对象并写入企业库基线。它不调用 `SetPersonalOntologyBinder`，不打开 `openKnowledgeStore`，不执行第 1 步到第 5 步。
- `/api/v1/enterprise-knowledge/libraries`、`/sync/now`、`/libraries/{id}/user-sync` 仍是拉取和本机开关。它们不接受本体文档，也不能把库内本体再发布出去。
- 管理端 `/api/v1/admin/enterprise-knowledge/*` 与 `/api/v1/admin/public-knowledge-libraries` 不改成第二套本体库。公共库导入文本、文件、URL 的行为不变；那些导入不产生本体，除非来源本身是带本体字段的知识分享，且走的是 Hub 上已有的 `POST /api/admin/digital-assets/libraries/{id}/import/knowledge-share`（`requireTenantAdmin`）。

`hub`：

- `knowledge_share_user_handler.go` 不改表。可见性、所有者校验、50MB 包限制保持。
- `digitalasset.Service.advanceContentAfterImportLocked` 在 JSONL 已经写好之后另写附带对象，并调用 `UpdateChangelogPayloadJSON`。不把本体键交给 `UpdateChangelogPackage`。
- `Pull` 从 `payload_json` 把可选字段抄进 `PullOp`。
- `DigitalAssetSyncPackageHandler` 识别 `part=ontology`。

### 重新绑定

订阅端列 id 是本机 `NewID("kcol")`，不能拿发布端的 `kb_columns.id` 去对。`RebindPublishedOntology` 先调用 `upsertPublishedOntologyBaseline`，把文档写入无外键的 `kb_ontology_published_baselines`（必要时先 `ensurePublishedOntologyBaselineTable`）。可执行绑定只在 `OntologyAsk` 实际读取的库上继续，也就是 `openKnowledgeStore` 打开的个人 `knowledge.db`。`RebindPublishedOntology` 自己检查 `filepath.Base(s.dbPath)`。文件名是 `enterprise_knowledge.db` 时只 upsert 基线并返回，不进入下面的第 1 步到第 5 步。个人库才继续：

1. 只查找 `isSpreadsheetKind` 且 `knowledge_sources.content_hash` 等于文档 `source_content_hash` 的来源。正文来源、`SaveText` 行、企业库里的 `dal_` 来源都不算。目录导入的哈希是 `fileSHA256`。分享导入的正文哈希是正文自己的哈希，即使包上带了 `ContentHash` 字段，也不拿它当格子来源。
2. 在这些来源里用 `sheet_key + column_key` 找 `status=active` 的列。命中则 `origin=synced` 的绑定写成该列的本机 id，`broken=0`。列 id 与发布端不同没有关系。
3. 同一 `column_key` 多于一条时，沿用刷新的平局：`column_index` 唯一命中一条才复用。没有旧行使用该索引，或仍然歧义：该绑定 `broken=1`，分配不出列 id，不猜测。
4. 列被删、表被删、个人库没有这个内容哈希、或只有企业缓存里的文档：不创建可执行行。基线文档保留。`OntologyAsk` 返回 `cells_not_in_store`，`do_not_fall_back=true`。不改绑到别的列，不按「剩下的数值列」猜。
5. 指标叶子全部按同一 `column_key` 改写。任一叶子断裂则指标 `broken=1`，不执行。
6. 调用这个函数的个人库写入者只有两个，加上电子表格提交这一条补绑定。GUI、编程子代理、桌面 bot、MCP 不另写执行器。它们打开个人库，读重新绑定后的 Hub 基线。`filter_unsupported` 与 `cells_not_in_store` 都不调用 `knowledge_search`。

个人库上的三个调用点：

1. 桌面绑定器。`App.ensureEnterpriseSyncAgent` 设置的 `PersonalOntologyBinder` 在 `rev_<rev>.ontology.json` 已经落盘之后运行。它 `openKnowledgeStore`，对这份个人库调用 `RebindPublishedOntology`（`asset_kind=library`，`asset_id` 为 library id）。格子已经在个人库时，第 1 步到第 5 步写出可执行行。格子还没有时，基线留下，`OntologyAsk` 仍是 `cells_not_in_store`。`MaClawSrv` 没有这个绑定器。
2. `KnowledgeImportHubShare`。`ImportPackageSources` 只做 `SaveText` / `SaveURL`，不创建 `kb_cells`。它在那之后对个人库调用 `RebindPublishedOntology`（`asset_kind=share`）。格子当时已经存在才写出可执行行。分享先到、工作簿后到时，这一步只留下基线。
3. 电子表格提交。新方法 `rebindPublishedOntologyAfterSpreadsheetCommit(ctx, sourceID)`（新）在个人库的提交成功之后调用。`filepath.Base(dbPath)` 为 `enterprise_knowledge.db` 时直接返回，不走第 1 步到第 5 步。个人库上读取已有基线文档，文档里的 `source_content_hash` 等于刚提交的 `knowledge_sources.content_hash` 时，对每一份这样的文档调用 `RebindPublishedOntology`。基线表不存在则返回，不报错，也不创建作业表。两个提交点都要调用，都在事务已经成功之后，失败只记 `[data-ontology]` 日志，不回滚已经提交的格子：
   - `replaceSourceDerivedRowsWithSpreadsheet`（`url.go`）在 `tx.Commit` 成功且 `spreadsheetPath != ""` 之后、`BackfillNodeEmbeddingsForSources` 之前。
   - `ImportDirectory`（`store.go`）在写批次的 `tx.Commit` 成功之后、`scheduleImportPostWork` 之前。只对 `isSpreadsheetKind` 的已导入来源调用。`commitImportTx` 是解析前释放读锁的提交，不是这一处。

因此两种顺序都有调用者。工作簿先导入、附带对象后同步：绑定器在落盘后对已经存在的 `content_hash` 做第 1 步到第 5 步。附带对象先同步、工作簿后导入：绑定器先留下个人库基线，随后的电子表格提交看到相同的 `source_content_hash` 再绑定。个人分享先导入、工作簿后提交：第 2 点留下基线，第 3 点补上绑定。企业文件在这三种顺序里都只有基线文档，没有格子，`OntologyAsk` 在那份文件上返回 `cells_not_in_store`。

### 新版本与谁赢

更新不是改订阅者已经确认的那一层。

- 个人分享：仍用同一个 `knowledge_id`。所有者经现有 `PATCH /api/knowledge/shares/{id}`（`KnowledgeUpdateHubShare` → `UpdateMyKnowledgeShareHandler`）换上新的 `package_json`。文档内 `revision`（新增）单调加一。这不是新的 Hub 资源，也不是原地改订阅者 SQLite。订阅者只有再次导入或同步时才看到新基线。
- 企业库：沿用 `content_rev`。每一修订是新的 JSONL 加可选附带对象。`SyncAgent` 已写明 Hub 对非墓碑修订发布完整快照，一页里只应用最新一条。

知识同步的冲突规则不是合并。`applyPackageWithImporter` 对 `replace_snapshot` 和 `upsert_sources` 都先 `DeleteSourcesByIDPrefix`，再 `ImportSnapshot` 且 `Overwrite: true`。本地对缓存行的修改会被删掉。`shouldSkipSnapshotID` 只在 `Overwrite == false` 时保留同 id 旧行，企业同步没有走那条分支。本设计不改这条路径，否则会把「知识缓存是副本」变成「本地编辑赢」，现有 `TestApplyReplaceSnapshotRemovesStaleNamespacedSources` 会失效。

本体因此分两层，避免塞进会被前缀删除的行里：

- Hub 已确认版本是权威基线，整份 JSON 在 `kb_ontology_published_baselines`。新的 `revision` 或 `content_rev` 整份替换这行文档。个人库上若格子仍在，再替换挂在那些存活列上的 `origin=synced` 行并重新绑定。订阅者的改动不写回 Hub。
- 订阅者对已同步术语的修改只进 `kb_ontology_overlays`。再次同步不删除这张表，也不把覆盖层合并进 Hub 基线。企业快照删除 `dal_` 来源时，基线表和覆盖层都没有来源外键，不会级联消失。
- `OntologyAsk` 读个人库上重新绑定之后的 Hub 基线。覆盖层不盖过基线，否则订阅者的私改会变成企业口径。设置页把覆盖层标成「本地未发布修改」。订阅者可以丢弃覆盖。企业文件里的基线只供列出文档，不参与这条 SQL。
- 只有该资产的发布者能把修改变成下一版 Hub 权威。个人分享的发布者是 `knowledge_shares.owner_user_id`，只有所有者能 PATCH 和 DELETE（`requireOwnedKnowledgeShare`）。企业库的写入是 `requireTenantAdmin` 的导入。发布读的是发布者本机个人库里 `origin=local` 的已确认行。同步下来的行和覆盖层都不进入 `KnowledgeShareToHub`。`KnowledgeShareToHub` 读的就是 `openKnowledgeStore` 的个人库；企业缓存里的行不在这个函数打开的文件中，所以「禁止把 `origin=synced` 再发出去」落实在个人库的发布查询上：`WHERE origin='local' AND status='confirmed'`。不声称企业文件里的行会被这次分享读到。
- 只读企业库用户（能 `sync/now`、能改 `user-sync`、不能过 `requireTenantAdmin`）不能把库内本体再发布。企业内容写入仍是 `requireTenantAdmin`。`sync/now` 和 `user-sync` 仍只拉取。

同一修订重复应用是幂等的：`revision` 不比本地基线新则不替换基线。更旧的分享链接不得把基线回滚。

### 大小、权限、回滚

大小沿用现有上限，不提高 `maxGUIKnowledgeHubShareRequestBytes`（52MB）和 `maxGUIKnowledgeHubPackageJSONBytes`（50MB）。Hub 侧 `knowledgeShareRequestMaxBytes` 也是 52MB，`saveKnowledgeSharePackage` 拒绝大于 50MB 的包。

`buildGUIKnowledgeSharePayloadWithinLimits` 只截断来源 `Content`，不会缩小本体。规则写死：

- 已确认本体文档单独超过 8MB：`KnowledgeShareToHub` 在截断循环之前失败，错误写明本体过大且不会被截断。不删术语来凑大小，也不先砍知识正文给本体腾地方。
- 本体不超过 8MB，但加上知识包仍超过 50MB 或分享请求超过 52MB：先按今天的逻辑截断最大来源正文。正文已经空了仍超限，则 `validateGUIKnowledgeShareRequestSize` 失败，整次分享不发出。错误文本加上「已确认本体占用了包且不会被截断」。不把本体字段悄悄拿掉再发一版「只有知识」的包。
- 企业库附带对象同样以 8MB 为上限，并且不计入 JSONL 的 512MB。超过则该修订的 `payload_json.ontology_status=too_large`，不写文件，知识 JSONL 仍按今天发布。新客户端记一条 `[data-ontology] publish skipped reason=too_large`，知识同步成功。这和分享失败不同，因为企业修订失败会挡住整个库，而未知或缺失的附带对象必须让旧客户端继续导入知识。

权限：能分享该知识库的主体才能带上它的本体，也就是这次 `KnowledgeShareToHub` 已经列出的个人库来源。不能分享的来源不会进包，本体也不会单独进包。只读企业库用户不能发布库内本体。

回滚：开关关闭，或该来源没有已确认本体时，不写 `ontology` 字段、不写附带对象。`KnowledgeShareToHub`、`KnowledgeImportHubShare`、`applyPackage` 的知识路径与今天一致。已发布过的订阅端不会因为某一修订没有附带对象就删掉上一版基线行；没有附带对象表示「这一修订不携带本体」，不是「清空本体」。要停掉执行，仍用 `data_ontology_enabled=false`。

### 订阅端执行

四个调用面不新增工具名。它们打开个人库。个人库上重新绑定成功的 `confirmed` 行被 PR 5 的 `OntologyAsk` 和 PR 6–8 的工具读到。bot 的 `local_data_ask` 仍打到桌面个人库，由桌面按该主体可见目录执行。Hub 与 MaClawSrv 的 HTTP 处理函数不打开业务 SQL，也不保存数据源凭证。企业缓存没有格子，不承担这次执行。持有企业文件的进程可以读基线文档来列出术语；对那个文件调用 `OntologyAsk` 得到 `cells_not_in_store`。

## 发布与回滚

开关默认关闭（`nil` 与 `false` 同等）。设置页在开关打开后才显示「数据本体」。四个调用面在开关关闭时不注册工具。不发布本体时，知识分享和企业同步保持上一节的回滚行为。

顺序见文末 PR 计划。身份对齐一旦合并就会改变刷新的删除范围，但它不依赖本体表：列 id 变稳定不改变 `SearchStructured` 的命中值，`knowledge_search` 读的是 `row_text` 而不是列 id。回滚这一段靠代码回退，不靠删表。

本体回滚：把 `data_ontology_enabled` 设为 false，工具和编译停止。若还要丢掉草稿，在开关已经是 false 的前提下删除作业表 `kb_ontology_terms`、绑定、连接、指标、编译、抑制和 `kb_ontology_terms_fts`。下一次 `ensureDataOntologySchema` 看到开关关闭且这些表不存在就返回，不把它们建回来。基线表另算：删掉 `kb_ontology_published_baselines` 之后，个人库在下一次 upsert 或 `RebindPublishedOntology` 时把它建回来；企业库在下一次 `Open` 或 `EnsureStore` 时把它建回来，即使开关仍是 nil。这次重建只有基线表，没有作业表。`kb_tables` / `kb_columns` / `kb_rows` / `kb_cells` 和 `knowledge_search` 不读这些表，行为与删除前的知识检索一致。已加上的 `sheet_key`、`raw_header` 和 `status` 留在 `kb_*` 上无害；不要为了回滚去重写单元格。

没有新的服务进程，没有特征服务端标志。Windows 上就是这一份 SQLite。

## 测试

重包通过 `scripts\goheavy.cmd`，不要裸跑 `go test ./guiapp`。`corelib/knowledge` 同样走 goheavy。前端 vitest 的 cwd 是 `guiapp/frontend`。

`corelib/knowledge`：

- 表头不变的刷新：`kb_tables.id` 与 `kb_columns.id` 集合相等，且没有新的列 id。单元格值已更新。`column_key` 与 `raw_header` 不变。这条用例走 `ImportDirectory` 和 `ImportFiles` 的再次导入，也就是 `importScannedItems` 的 `bindReplacement`，不只走 `url.go`。`replaceSourceDerivedRowsWithSpreadsheet` 同样保住 id。上一版 `kb_rows` 不留下。
- 对调测试必须走 `spreadsheetHeaders` / `normalizeSpreadsheetHeader`，不能绕过它直接写入 trim 后的原文当 `column_name`。先经 `ImportDirectory` 或 `ImportFiles` 导入 `销售-1`、再导入 `销售_1`：`column_name` 分别是 `销售-1` 和 `销售_1 2`，`raw_header` 分别是 `销售-1` 和 `销售_1`，`column_key` 分别是 `销售_1` 和 `销售_1_2`。然后对调物理顺序，再经同一个目录入口替换。`raw_header='销售_1'` 的那一行保持原来的 `kb_columns.id` 和 `column_key` `销售_1_2`；`raw_header='销售-1'` 的那一行保持自己的 id 和 `销售_1`。本轮显示名可以变成 `销售_1` 与 `销售-1 2`。测试断言身份跟着 `raw_header`，不跟着新的 `column_name`。只打 `url.go` 不算通过。
- 表头改名：旧列 `disabled` 且 id 仍在，新列是新 id。确认过的绑定仍指向旧 id，`broken=1`，没有改指。
- 原始表头重复时才用 `column_index` 打破平局。没有旧行使用该索引，或两边都歧义时，分配新 id，不复用。
- 确认过的说明在再次编译后字节级不变。未编辑的建议说明可以被新草稿替换。
- 消失的列不会让指标 `expr_json` 里的 `column_id` 变成另一列。
- 画像：空单元格不入库，所以某列空单元格数等于 `row_count - COUNT(*)`。`SUM(CASE WHEN raw_value IS NULL ...)` 不是这个数。
- 连接探针 SQL 同时包含 `table_id` 和 `column_id`。探针零行则表中无此行。探针有行则 `confirmed`。探针超时不插入，也不把已有连接标 `broken=1`。刷新后探针零行则 `broken=1` 且列 id 不变。
- `OntologyAsk`：`请解释销售额这个字段` 在「销售额」只是建议稿时返回 `not_measure`，`do_not_fall_back=false`。已确认指标「销售额」加上残留「法务」返回 `filter_unsupported`，用例不执行 SQL。裸问题「销售额多少」在比较串精确命中时是一条 `SUM`，嵌入调用次数为 0。`group_by` 非空返回 `group_by_unsupported`。
- 另一个用户的成员看不见这条术语。
- 假模型的编译回调发生在导入函数返回之后。导入使用的 `*sql.Tx` 在回调时已经提交。用 `import_lock_test.go` 的同一手法：回调里再开一个写事务必须成功。
- 文档来源导入不入队。
- 首次打开回填 `sheet_key`、`column_key` 和 `raw_header`。`column_key` 等于当时的 `normalized_name`。`raw_header` 等于当时的 `column_name`，不反推 ` 2` 之前的原文。`kb_cells` 行数不变。同一 `created_at` 的两张表不按 `id` 决定后缀。对调测试使用新导入，不用这批回填行。

`guiapp`：

- 询问姿态和运行姿态的 `BuildTools` 结果包含 `data_ontology_ask`。远程 `readOnlyInquiry` 同样包含。目标计划姿态包含。
- 静态兼容清单同时有 local 与 remote。
- 托管知识读取面在开关打开且存在数据集时多出两个工具，`semantic_read_trusted_knowledge` 的参数仍只有 `query`。
- `refuseUngroundedMeasureAnswer` 改写 `agent.LoopResult.Text`。`kind=measure` 且 `covered=false` 之后，回复里的新数字被替换。`not_measure`，以及从未调用本体工具时，回复里的数字保留。编程子代理读到的是同一个 `result.Text`。
- MCP：服务开关关闭时五个名字仍可调用。`StructuredCatalog` 不在 `mcpToolDefinitions` 里。
- 成员过滤与 `mcpKnowledgeSearch` 使用同一主体。

`MaClawSrv`：

- light profile 下，hub bot 且模块已绑定的 `local_data_ask` 通过 `IsToolAllowedForPromptProfile`。`data_ontology_enabled` 为 nil 或 false 时，工具实现仍拒绝，不执行 SQL。
- 未绑定模块不放行。
- 该工具的中继 payload 是 `data_ontology_ask`，不是 `knowledge_search`。SQL 打开的是个人库。

前端：面板渲染建议与已确认、断裂列、「用这句话试」展示 SQL。不要求单元格编辑器。分享对话框说明已确认本体随包发布。

`corelib/knowledge` 与 `guiapp` 的发布用例：

- 发布文档里没有 `suggested` 术语、没有未确认指标、没有 `kb_cells`、没有发布端 `kb_columns.id`。逻辑列键是 `source_content_hash`、`sheet_key` 和从 `raw_header` 冻结的 `column_key`。
- 订阅端列 id 与发布端不同，但个人库里电子表格来源的 `content_hash`、`sheet_key`、冻结 `column_key` 相同：绑定成功，指标叶子指向订阅端列 id。`OntologyAsk` 返回该合计，用例里的 `knowledge_search` 不被调用。草稿口径不参与这条 SQL。
- 订阅端删掉该列：绑定 `broken=1`，不会改指到同表另一列。
- 另一租户请求该分享得到 `KNOWLEDGE_SHARE_FORBIDDEN` 或分享不可见；企业库 `CanAccessLibrary` 为假时，`part=ontology` 与知识包一样不可取。包里没有本体时，这个用例不额外放行。
- `data_ontology_enabled` 为 nil 时，`enterpriseknowledge.Open` 仍然创建 `kb_ontology_published_baselines`，并且不创建术语等作业表。同一条件下个人库的 `NewSQLiteStore` 不创建基线表，直到 upsert 或 `RebindPublishedOntology`。
- 企业同步应用附带对象之后，`enterprise_knowledge.db` 的基线表里有文档，没有 `kb_cells`。对该文件调用 `OntologyAsk` 返回 `cells_not_in_store`，不返回数。第 1 步到第 5 步的调用次数为 0。桌面绑定器把同一份 JSON upsert 进个人库并调用 `RebindPublishedOntology`。工作簿先在个人库、同步在后：绑定器返回后个人库 `OntologyAsk` 返回已确认指标的数。同步先到、工作簿后由 `ImportDirectory` 或 `replaceSourceDerivedRowsWithSpreadsheet` 提交：提交返回后同一次 `OntologyAsk` 返回这个数。两种顺序都断言数来自个人库，不来自企业文件。
- 个人分享先 `KnowledgeImportHubShare`、工作簿后提交：分享返回时个人库已有基线、没有可执行绑定；随后的电子表格提交调用 `rebindPublishedOntologyAfterSpreadsheetCommit`，`OntologyAsk` 才返回数。工作簿先在个人库、分享后到：`KnowledgeImportHubShare` 里的那次 `RebindPublishedOntology` 就返回数。
- 附带对象下载失败或校验失败时，`applyPackage` 的知识结果仍然成功，`UnknownRecords` 仍为 0，库同步不返回这个附带错误。上一版基线还在。文件没有落盘时个人绑定器不被调用。
- `DeleteSourcesByIDPrefix` 之后基线行还在。没有附带对象的下一修订不删除该行。
- 没有 `ontology` 字段的旧分享包仍能 `KnowledgeImportHubShare`。没有 `ontology_url` 的旧 pull 仍能 `applyPackage`，且 `UnknownRecords` 仍为 0。
- `KnowledgeShareToHub` 只打包个人库里 `origin=local` 且 `status=confirmed` 的行，不包含 `origin=synced`。它不打开 `enterprise_knowledge.db`。覆盖层在第二次同步后还在，个人库上的 `OntologyAsk` 仍用新的 Hub 基线，不用覆盖层。
- `PackageSource`、分享映射和 `sharePackageFile.Sources` 能来回保留 `content_hash`。`ImportPackageSources` 不把这个哈希写进 `SaveText` 的正文去重键。

`hub`：`ImportKnowledgeShare` 保留包内本体，并经 `UpdateChangelogPayloadJSON` 写入同一 `library_id`、同一 `rev` 的 `payload_json`。`UpdateChangelogPackage` 的更新列集合仍不含 `payload_json`。不带 `part=ontology` 的包下载字节与 JSONL 一致。

这些用例走 `scripts\goheavy.cmd`。Hub 包的测试在 `go test ./hub/internal/digitalasset ./hub/internal/httpapi`，不经 goheavy 的 GUI 编译。

## 风险

| 风险 | 严重度 | 缓解 |
| --- | --- | --- |
| 对齐有 bug，刷新后旧单元格和新单元格并存 | 高 | 同一事务内按 `table_id` 先删行和单元格再插入。测试锁住行数。失败回滚 |
| 表头对调被误当成「改指」 | 中 | 刷新对 `raw_header`，不对 `column_name`。`column_key` 在首次导入时从原始表头冻结，后缀留在行上。对调测试走 `normalizeSpreadsheetHeader`，并断言 `column_name` 可以是 `销售_1 2`。索引只在同一 `raw_header` 多行时做平局，否则新 id |
| 同形家族把两份不相干的「姓名/金额」合成一个术语名 | 中 | 家族只共享建议文本。指标确认按数据集。连接必须探针。人可拒绝并抑制 |
| 托管回合每次知识检索都多两个工具 schema | 低 | 只在开关打开且存在活动数据集时追加。不全量追加五个 |
| 画像样本进模型提示 | 中 | 每列 8 个值、40 码位、总 12000 字节。日志不落样本 |
| 工具头永远不主动选出新工具 | 中 | 不依赖工具头。挂在已经获准的知识读取旁边，并用提示约定要求模型调用 |
| 模型没调用工具就编了一个数 | 中 | 只有 `kind=measure` 且 `covered=false` 的工具结果已经存在时，`finish` 才改写 `LoopResult.Text`。没调用工具或结果是 `not_measure` 时不扫描数字。提示约定是另一半 |
| 建议稿把普通句子封成答不了 | 中 | `kind=measure` 只认已确认指标或已确认数值术语。建议稿返回 `not_measure` 且 `do_not_fall_back=false`。解释短语在删停用词之前识别，避免「是什么」被吃掉 |
| light 白名单在开关关闭时仍放行 | 中 | 名字留在 `LightTurnToolAllowlist`，避免短回合被剥掉。`IsToolAllowedForPromptProfile` 在 grant 未命中时会落到这份白名单。工具实现在 `data_ontology_enabled` 为 nil 或 false 时拒绝 |
| 画像把空单元格数写成 0，探针扫全表 | 中 | 空单元格数是 `row_count - COUNT(*)`。探针、样本、distinct 都带 `table_id`。超时是 `join_probe_not_attempted`，不是 `broken=1` |
| `filterCodingStaticCompatibilitySurface` 漏登记 | 高 | PR 7 的测试同时看询问姿态和清单。漏一处测试会失败 |
| 编译与导入抢写锁 | 高 | 模型调用时没有任何知识库事务。写草稿是短事务，并检查 generation |
| 本体写进 JSONL 后旧客户端整库同步失败 | 高 | 不新增快照 `type`。附带对象走 `payload_json` 和可选查询。旧 pull 忽略未知字段 |
| 订阅者的本地改写被同步删掉，或反过来写进了企业口径 | 高 | 知识行仍按前缀删除。覆盖层和基线表都无来源外键。`OntologyAsk` 只用个人库上重新绑定的 Hub 基线。只有发布者的下一次发布改变 Hub |
| 企业快照的级联把已发布基线删掉 | 高 | `kb_ontology_published_baselines` 不指向 `knowledge_sources`。没有附带对象的修订不删除该行。可执行的 `origin=synced` 行只挂在个人库里仍然活着的电子表格列上，不挂在会被 `DeleteSourcesByIDPrefix` 清掉的 `dal_` 来源上 |
| 本体把分享包撑过 50MB 后被悄悄丢掉 | 中 | 超过 8MB 直接失败。不超过 8MB 但整包仍超限则整次分享失败，错误写明本体不会被截断 |
| 企业同步之后被要求从缓存里回答一个数 | 高 | 企业文件只 upsert 基线，第 1 步到第 5 步不在那份文件上跑。对该文件的 `OntologyAsk` 返回 `cells_not_in_store`。数的调用者是桌面 `PersonalOntologyBinder`，以及个人库电子表格提交里的 `rebindPublishedOntologyAfterSpreadsheetCommit`。附带对象失败不失败 JSONL |
| 没有格子的订阅端仍被要求回答 | 中 | `cells_not_in_store` 且 `do_not_fall_back=true`。不退回 `knowledge_search`。v1 不把工作簿字节补进包 |

## 备选方案

### 1. 本体直接绑今天的 `kb_columns.id`，不做稳定层

今天的目录刷新是 `importScannedItems` 里 `bindReplacement` 调用 `deleteSourceDerivedRows`，然后 `writePreparedSpreadsheet` 再 `NewID("kcol")`。`import_parallel.go` 碰不到工作簿。绑定会在下一次保存文件时全部悬空。若按「列位置」重新绑定，就违反「消失的列不得改指」。按名字在读取时现查、不存 id，则确认过的指标在重名和停用之间无法表示断裂。稳定层就是停用行还留着 id。代价是电子表格替换从「四张表全删」变成「删行和单元格、对齐列」，测试要覆盖旧的 2026-11-11 回归：不得留下上一版的行。Markdown 和纯文本仍全删。

### 2. 数据集和本体用另一份 SQLite 或 Postgres

与「不复制 `kb_cells`」冲突。聚合若要保持正确，要么同步复制单元格，要么跨库查询。跨库没有 `idx_kb_cells_number`。成员、来源删除级联、桌面单文件备份都会分成两份。Postgres 还意味着新进程，本设计明确不要。同一文件里的新表可以用现有的 `ensureCurrentKnowledgeMaintenance` 补齐，桌面和 `MaClawSrv` 不用分叉。

### 3. 只做人工词表，不自动抽取

管理可以更简单，但导入几十列表之后没有人会逐列命名，智能体也就没有术语可调。产品要求抽取和管理都自动化，并且智能体真的调用。人工确认仍然是指标成为 `confirmed` 的唯一路径，自动化停在 `suggested`。纯人工方案达不到「导入之后问销售额」的目标。

### 4. 调用外部 Auto Ontology MCP

该项目是 Next.js + FastAPI + Postgres/pgvector，并带 11 个仓库连接器。嵌进来等于第二套服务和另一份数据。本仓库的权限是 `knowledge_memberships`，不是它的租户模型。网络上的 MCP 也不能读只有本地才有的 `kb_cells`。先例只说明「表头加画像可以起草术语，指标要人确认」这件事有人做过。连接器、Ossie 和在线仓库都不做。

### 5. 让模型去加总 `SearchStructured` 返回的最多 100 行

上限是硬编码的 100，默认 20。超过窗口的行被丢掉，合计是错的，而且模型会把错数说成库里的事实。行文本也不携带类型化的 `number_value`。`idx_kb_cells_number` 上的一条 `SUM` 不把行送进上下文，也不受 100 行限制。过滤类问题继续走 `SearchStructured`，两条路不互相替代。

## 开放问题

无。

已关闭的决定记录（不再征求回答）：

- 用户已确认：托管 GUI 的知识回合只追加 `data_ontology_check_answerable` 和 `data_ontology_ask`。五个工具不全部挂上托管面。`search_terms` 和 `get_term` 留在编程腰带、MCP 和设置页。见 Key Decision 14 与 PR 6。
- 工作簿字节导入 `enterprise_knowledge.db` 并在那份文件上执行 `OntologyAsk`：v1 不做，建议以后也不做。工作簿字节会吃掉 50MB 分享上限，也会让企业快照的前缀删除和格子生命周期缠在一起。见非目标与「格子在哪」。

## 参考

- `docs/maclaw-knowledge-brain-design-zh.md`，2026-10 修订：卡片是主张，正文是节点和行。
- `docs/maclaw-knowledge-structured-v2-design-zh.md`：`kb_tables` / `kb_cells` 与 `SearchStructured` 的原设计。
- `corelib/knowledge/spreadsheet_import_v2.go`：`writePreparedSpreadsheet`、`normalizeSpreadsheetColumnName`、`normalizeSpreadsheetHeader`。
- `corelib/knowledge/store.go`：`importScannedItems` 的 `bindReplacement`（约 5387 行，删除在约 5401 行，`writePreparedSpreadsheet` 在约 5826 行）、`DeleteSource`（约 1960 行）、`deleteSourceDerivedRows`（约 6287 行）。`ImportDirectory` 约 4924 行，`ImportFiles` 约 4941 行。
- `corelib/knowledge/import_parallel.go`：`canParallelLightImport` 只接受 Markdown 和纯文本；`replaceExisting` 约 376 行仍全删。电子表格身份不改这个文件。
- `corelib/knowledge/url.go`：`replaceSourceDerivedRowsWithSpreadsheet`。
- `corelib/knowledge/structured_search.go`：`SearchStructured` 的 20/100 上限。
- `corelib/knowledge/structured_catalog.go`：`StructuredCatalog`。
- `corelib/knowledge/source_links.go`：`suggested` / `confirmed`。
- `corelib/knowledge/membership.go`、`owner_scope.go`：成员过滤。
- `corelib/knowledge/import_post.go` 与 `corelib/knowledge/rebuild.go`：`BackfillTableRowEmbeddingsForSources` 的两个生产调用点。定义在 `vector_search.go`。`url.go` 的刷新提交后调用 `BackfillNodeEmbeddingsForSources`。
- `corelib/knowledge/schema_v2.go`：单元格索引。
- `corelib/tool/capability_ontology.go`：`CapabilityKnowledgeReadLocal`。
- `corelib/tool/semantic_model_name.go`、`corelib/tool/toolhead.go`、`guiapp/semantic_knowledge_read.go`。
- `guiapp/coding_subagent.go` 的 `BuildTools`，`guiapp/coding_workbench_plan.go` 的白名单，`guiapp/coding_static_compatibility_inventory.go`。
- `MaClawSrv/desktop_local_task.go`，`corelib/agentservice/core_agent_executor.go` 的 `IsToolAllowedForPromptProfile`。
- `guiapp/mcp_protocol.go`，`guiapp/mcp_knowledge.go`，`guiapp/desktop_bot_capabilities.go`。
- 先例（不实现）：https://github.com/NVIDIA/auto-ontology
- `guiapp/app_knowledge.go`：`KnowledgeShareToHub`、`KnowledgeImportHubShare`、`KnowledgeListMyHubShares`、`KnowledgeUpdateHubShare`、`KnowledgeDeleteHubShare`、`validateGUIKnowledgeShareRequestSize`、`buildGUIKnowledgeSharePayloadWithinLimits`。上限 `maxGUIKnowledgeHubPackageJSONBytes` 50MB，`maxGUIKnowledgeHubShareRequestBytes` 52MB。
- `guiapp/tools_knowledge.go`：`toolKnowledgeShareToHub`。
- `guiapp/frontend/src/components/settings/KnowledgeSettingsPanel.tsx`：已有 Hub 分享对话框，`visibilityScope` 默认 `hub`。
- `hub/internal/httpapi/knowledge_share_user_handler.go`：`CreateKnowledgeShareHandler`、`saveKnowledgeSharePackage`、`knowledgeShareVisibleToPrincipal`。表 `knowledge_shares`。
- `hub/internal/digitalasset/import_share.go`：`ImportKnowledgeShare`、`sharePackageFile`。
- `hub/internal/digitalasset/service.go`：`advanceContentAfterImportLocked`、`Pull`、`PullOp`。`DigitalAssetSyncPackageHandler`。
- `corelib/enterpriseknowledge/sync.go`：`applyPackage` 在 `syncLibraryPages` 里于下载校验之后调用；`applyPackageWithImporter`、`maxPackageBytes`。`NewSyncAgent` 由 `guiapp/app_enterprise_knowledge.go` 的 `ensureEnterpriseSyncAgent` 和 `MaClawSrv/enterprise_sync.go` 分别构造。`corelib/enterpriseknowledge/client.go`：`KnowledgeDBPath` 指向 `enterprise_knowledge.db`；`Open` 与 `EnsureStore` 打开这份库。
- `guiapp/app_knowledge.go`：`openKnowledgeStore`。`corelib/knowledge/store.go`：`ImportDirectory` 的写批次 `tx.Commit` 在 `scheduleImportPostWork` 之前。`corelib/knowledge/url.go`：`replaceSourceDerivedRowsWithSpreadsheet` 的 `tx.Commit` 在 `BackfillNodeEmbeddingsForSources` 之前。
- `corelib/knowledge/export.go`：`ExportSnapshot` 写出 `manifest`、`summary`、`url_domain_policy`、`source`、`source_version`、`source_label`、`source_link`、`source_link_event`、`node`、`card`、`fact`。`UnknownRecords` 在 `AbortOnError` 时失败。
- `corelib/knowledge/package_import.go`：`PackageSource` 今天没有 `ContentHash`。`corelib/knowledge/text.go`：`SaveText` 用正文哈希去重。
- `hub/internal/store/sqlite/digital_asset_repo.go`：`InsertChangelog` 写 `payload_json`，`UpdateChangelogPackage` 不写。
- `corelib/agent/loop.go`：`LoopResult.Text`，`RunLoop` 的 `finish` 闭包。
- `corelib/agentservice/core_agent_executor.go`：`IsToolAllowedForPromptProfile` 在 grant 未命中时调用 `agent.IsLightTurnToolAllowed`。
- `MaClawSrv/http_enterprise_knowledge.go` 与 `http_routes_user.go` / `http_routes_admin.go`：企业库同步与管理路由。

## Key Decisions

1. **数据集 id 就是 `kb_tables.id`，列 id 就是 `kb_columns.id`。** 另建一套 id 会在刷新后和单元格外键分叉。稳定的办法是停止对幸存表头重铸 id，而不是复制 `kb_cells`。
2. **刷新仍全量重写行和单元格，不全量重写身份和已确认本体。** 值的事实来源是文件。目录电子表格的删除点是 `importScannedItems` 的 `bindReplacement`，不是 `import_parallel.go`。`isSpreadsheetKind` 时在那里对齐表和列，再把存活 id 交给 `writePreparedSpreadsheet`。`replaceSourceDerivedRowsWithSpreadsheet` 是另一条电子表格写入。Markdown、纯文本和 `DeleteSource` 仍全删。刷新用 `raw_header` 对齐列，`column_name` 只保存 `normalizeSpreadsheetHeader` 写出的显示名。`column_key` 从 `raw_header` 冻结，碰撞后缀写在行上，不随遇到顺序重算。行向量回填仍只在 `scheduleImportPostWork` 和 `rebuild.go`。`url.go` 不补这一调用。消失的列停用而不是删除，断裂才能被看见。
3. **状态只用 `suggested` 和 `confirmed`。** 与 `knowledge_source_links` 一致。拒绝用抑制表，不用第三种状态。
4. **连接可以由数据探针写成 `confirmed`，指标不可以。** 探针返回至少一行才插入连接。指标没有任何代码路径把它改成 `confirmed`，只有 `KnowledgeConfirmOntologyMetric`。
5. **同形家族共享建议术语文本，不共享已确认指标。** 形状键是活动列的规范化名加类型的集合相等。跨租户不归并。
6. **覆盖率阈值是 1。度量只认已确认指标或已确认数值术语，不认建议稿，也不认疑问词。** v1 的通过条件是恰好一条已确认指标、残留为空、`group_by` 为空。编不出的残留是 `filter_unsupported`，不生成空过滤 SQL，也不丢掉过滤去做全表合计。解释类残留和只有建议稿的句子是 `not_measure`，`do_not_fall_back=false`。
7. **语义规划器不负责这道分流。** 工具头是冻结的 49 类，知识读取被收成一个 query 工具。五个操作挂在已获准的 `knowledge.read.local` 旁边。宿主拒绝在 `RunLoop` 的 `finish` 里改写 `LoopResult.Text`，并且只在覆盖已经判过为低时动手。`IsToolAllowedForPromptProfile` 在 grant 未命中时落到 light 白名单，所以工具实现自己检查开关。不新造规划器，不把术语注册成能力。
8. **四个调用面共用 `OntologyAsk`。** bot 用同级工具 `local_data_ask` 而不是重载 `local_knowledge_search`，这样短回合既丢不掉能力，也不会把答不了伪装成文档检索失败。
9. **开关 `nil` 为关闭。** 与 `DatabaseToolEnabled` 的 nil 即开相反，避免旧配置一升级就开始打模型和改变回答。关闭时不建作业表、不排队、不注册工具。企业库 `Open` / `EnsureStore` 仍创建 `kb_ontology_published_baselines`，因为 `applyPackage` 在 `ontology_url` 存在时就要写入基线，而订阅端默认是 nil。
10. **编译在提交之后，一个数据集一个任务，generation 取消旧任务。** 模型调用不持有写锁，这是现有导入规则，不是新发明的例外。
11. **本体如何随知识库发布。** 已确认文档放进现有知识分享包的 `ontology` 字段，企业库用同一 `library_id` 的附带文件 `rev_N.ontology.json`。`payload_json` 由新增的 `UpdateChangelogPayloadJSON` 写入；`UpdateChangelogPackage` 不写这个列。不新增 Hub 资源类型，也不往 JSONL 加记录类型。逻辑键是内容哈希、`sheet_key` 和冻结的 `column_key`。`PackageSource`、分享映射和 `sharePackageFile` 保留 `ContentHash`，但 `SaveText` 的正文哈希不被工作簿哈希替换。基线 JSON 在无外键的 `kb_ontology_published_baselines`。企业文件只存这份文档，不存格子，第 1 步到第 5 步不在那份文件上跑，`OntologyAsk` 在那里返回 `cells_not_in_store`。个人库基线由桌面 `PersonalOntologyBinder`（`ensureEnterpriseSyncAgent` 在 `rev_N.ontology.json` 落盘后经 `openKnowledgeStore` 调用 `RebindPublishedOntology`）和 `KnowledgeImportHubShare` 写入。电子表格提交再调用 `rebindPublishedOntologyAfterSpreadsheetCommit`：个人库基线的 `source_content_hash` 等于新来源 `content_hash` 时做同一次重新绑定。附带对象失败只记日志，不失败已经成功的 JSONL。数只在个人库这次绑定对上存活列之后返回。Hub 已确认版本是权威基线；订阅者修改只留在本地覆盖层，不回写，除非该用户就是发布者。`OntologyAsk` 用个人库上重新绑定后的 Hub 基线。知识同步仍是整库替换，不改成合并。
12. **v1 的 ask 是一条无过滤标量聚合。** `group_by: []` 表示一个合计。四则运算是同一条 `SELECT` 里的标量聚合，跨数据集时只加入未断裂的已确认连接。没有谓词解析器，没有 `EXISTS` 过滤模板，分组上限 50 在 v1 不使用。
13. **空单元格数是 `row_count - COUNT(*)`。** 探针、样本和 distinct 都带 `table_id`。探针超时是 `join_probe_not_attempted`，零行才是不插入或标断裂。
14. **用户已确认：托管 GUI 的知识回合只追加 `data_ontology_check_answerable` 和 `data_ontology_ask`。** 五个工具不全部挂上托管面。`appendDataOntologyTools` 只授权这两个名字。`search_terms` 和 `get_term` 留在编程腰带、MCP 和设置页。`readiness` 同样留在编程子代理、MCP 和设置页。编程腰带（PR 7）仍追加五个工具。MCP（PR 8）仍暴露五个名字。设置页保留术语浏览。五个工具的 schema 仍是一份 `DataOntologyToolDefs`。`semantic_read_trusted_knowledge` 的 schema 仍只有 `query`。

## PR Plan

### PR 1 — 刷新时保住数据集和列 id

- 标题：`knowledge: keep spreadsheet table and column ids across refresh`
- 文件：`corelib/knowledge/spreadsheet_import_v2.go`，`store.go` 的 `importScannedItems` / `bindReplacement`（只改 `isSpreadsheetKind` 分支）和 `url.go` 的 `replaceSourceDerivedRowsWithSpreadsheet`。新的 `alignSpreadsheetIdentity` 放在 `spreadsheet_import_v2.go` 或同包的新文件，两个写入者共用。不改 `import_parallel.go` 的 `replaceExisting`，不改 `DeleteSource`。`migration.go` / `ensureCurrentKnowledgeMaintenance` 路径上的新补齐函数，`spreadsheet_import_v2_test.go` 与新的刷新测试。
- 依赖：无。
- 内容：为 `kb_tables` 增加 `sheet_key`、`status`、`ontology_state`，为 `kb_columns` 增加 `column_key`、`raw_header` 和 `status`。首次打开按 `created_at` 回填 `sheet_key`，`column_key` 直接复制已存的 `normalized_name`，`raw_header` 直接复制已存的 `column_name`，不重跑 `normalizeSpreadsheetHeader`，不从 ` 2` 反推原文，不重写单元格。同一 `created_at` 不用 `id` 当表序。新导入把 trim 原文写入 `raw_header`，`column_name` 仍是 `normalizeSpreadsheetHeader` 的显示名，`column_key` 从 `raw_header` 冻结并在行上留下碰撞后缀。刷新按 `raw_header` 对齐 id，不按 `column_name`。重写该表的行和单元格，停用消失的列。对不上且索引不能唯一打破平局时分配新 `NewID("kcol")`，不猜测。目录替换发生在 `bindReplacement` 里、`writePreparedSpreadsheet` 之前。文档、Markdown、纯文本和 `DeleteSource` 仍全删。不含本体表，不含模型，也不调用 `RebindPublishedOntology`。测试经 `ImportDirectory` 和 `ImportFiles`：表头不变则零个新列 id；走 `normalizeSpreadsheetHeader` 的 `销售-1` / `销售_1` 对调后，id 与 `column_key` 仍跟着 `raw_header`，其中一列的 `column_name` 是 `销售_1 2`。只打 `url.go` 不算通过。消失列停用且不改指；旧的「刷新不得留下上一版行」仍然成立。`scripts\goheavy.cmd go test ./corelib/knowledge -run <刷新用例> -count=1`。

### PR 2 — 本体表与只读 API

- 标题：`knowledge: add dataset ontology tables and read API`
- 文件：新 `corelib/knowledge/ontology_schema.go`、`ontology_read.go`、`ontology_read_test.go`。`app_config.go` 增加 `DataOntologyEnabled`，nil 为关闭。
- 依赖：PR 1。读 API 可以在没有草稿时返回空列表，因此不依赖编译。
- 内容：创建术语、绑定、连接、指标、编译、抑制这几张 `kb_ontology_*` 表和术语 FTS。不创建 `kb_ontology_published_baselines`，那张表属于 PR 9，也不在开关关闭时被这个确保函数捎带创建。实现 `OntologyReadiness`、`OntologySearchTerms`、`OntologyGetTerm`。成员过滤复用 `appendKBSourceFilters`。开关关闭且作业表不存在时不建作业表。测试：另一用户的术语不可见；停用列的绑定带 `broken`；开关关闭时确保函数不创建空的作业表。goheavy 跑 `./corelib/knowledge`。

### PR 3 — 提交后的自动草稿编译

- 标题：`knowledge: compile suggested ontology after spreadsheet import`
- 文件：新 `corelib/knowledge/ontology_compile.go`、`ontology_compile_test.go`。`import_post.go` 与 `replaceSourceDerivedRowsWithSpreadsheet` 的提交成功路径入队。不改 GUI。
- 依赖：PR 2。
- 内容：画像 SQL（空单元格数 = `row_count - COUNT(*)`）、带 `table_id` 的样本和 distinct、带 `table_id` 的有界连接探针、建议指标（`group_by` 为 `[]`）、术语嵌入、generation 取消、模型失败保持已确认版本。探针超时记 `join_probe_not_attempted`，不插入，也不把已有连接标成 `broken`。零行才不插入或标断裂。代码路径不得把指标写成 `confirmed`。模型接口是测试可替换的函数变量，默认实现调用现有 MaClaw 轻量完成接口，且在调用期间不持有 `*sql.Tx`。入队点有两个：`import_post.go` 的 `scheduleImportPostWork`，以及 `replaceSourceDerivedRowsWithSpreadsheet` 提交成功之后。后一条路径不调用 `BackfillTableRowEmbeddingsForSources`。测试：假模型在事务提交后才被调用；确认过的说明存活；消失列不改指；零行连接不入库；超时不入库且不标断裂；画像空单元格数等于 `row_count - 非空数`；文档导入不入队。goheavy。

### PR 4 — 确认界面

- 标题：`gui: certify data ontology from the knowledge search catalog`
- 文件：新 `guiapp/data_ontology_bindings.go`，新 `guiapp/frontend/src/components/settings/KnowledgeDataOntologyPanel.tsx` 及其 vitest。`KnowledgeSettingsPanel.tsx` 只在结构化目录行上加按钮并挂载子组件。
- 依赖：PR 2 的读 API。确认动作写 PR 2 的表。编译状态展示依赖 PR 3，但面板在编译未合并时可以只显示空状态，因此可以与 PR 3 并行审查，合并顺序在 PR 3 之后。
- 内容：列表、断裂、编辑重嵌、确认术语、确认指标、拒绝并抑制、「用这句话试」先只调用读 API 和 PR 5 之前的占位：若 `OntologyAsk` 尚未合并，按钮显示「执行将在下一 PR 可用」并仍然展示覆盖判定——不在本 PR 里做 SQL 执行。vitest cwd 为 `guiapp/frontend`。Go 绑定测试用 goheavy `./guiapp -run KnowledgeOntology`。

### PR 5 — 覆盖判定与单条 SQL 执行

- 标题：`knowledge: answer certified metrics with one checked SQL statement`
- 文件：新 `corelib/knowledge/ontology_ask.go`、`ontology_expr.go`、`ontology_ask_test.go`。PR 4 的「用这句话试」改为调用 `OntologyAsk`。
- 依赖：PR 2。与 PR 3 的草稿格式对齐，合并在 PR 3 之后。不注册智能体工具。
- 内容：本文的 v1 覆盖算法、表达式白名单、一条无过滤的参数化标量聚合（含四则运算的同一条 `SELECT`）、连接只使用未断裂的已确认连接。`filter_unsupported`、`group_by_unsupported`、`cells_not_in_store` 不生成 SQL。建议稿返回 `not_measure` 且 `do_not_fall_back=false`。同一 PR 提供 `DataOntologyToolDefs`，作为 PR 6–8 唯一的工具 schema。测试：`请解释销售额` 在只有建议稿时是 `not_measure`；已确认「销售额」加「法务」是 `filter_unsupported` 且不执行 SQL；裸「销售额多少」是一条 `SUM` 且精确命中不调用嵌入；`group_by` 非空不执行；停用列不执行；非法 `op` 不执行。goheavy。

### PR 6 — GUI 助手工具与宿主拒绝

- 标题：`gui: let the assistant ask the data ontology without a second planner`
- 文件：`guiapp/tools_knowledge.go`，新 `guiapp/semantic_data_ontology.go`，`corelib/agent/loop.go` 的 `finish` 闭包里的 `refuseUngroundedMeasureAnswer`（改写 `LoopResult.Text`），`corelib/agent/light_tools.go`，`corelib/agent/prompt_blocks.go`，`corelib/tool/legacy_adapter_catalog.go`。对应 guiapp 与 `corelib/agent` 测试。工具 schema 调用 PR 5 的 `DataOntologyToolDefs`，不在本 PR 再写一份。
- 依赖：PR 5。开关必须为 true 才注册。
- 内容：用户已确认：托管知识读取面只追加 `data_ontology_check_answerable` 和 `data_ontology_ask`，五个工具不全部挂上托管面。`search_terms` 和 `get_term` 留在编程腰带、MCP 和设置页。不放宽 `semantic_read_trusted_knowledge` 的 schema。light 白名单加入这两个名字。工具实现在开关为 nil 或 false、或没有活动数据集时拒绝，因为 `IsToolAllowedForPromptProfile` 会在 grant 未命中时落到白名单。`kind=measure` 且 `covered=false` 时替换 `LoopResult.Text` 里的数字结论。`not_measure` 不扫描数字。不修改工具头，不新增能力 id。goheavy 跑 `./guiapp` 与 `./corelib/agent` 的定向测试。

### PR 7 — 编程子代理的只读工具带

- 标题：`coding: keep data ontology tools on read-only postures`
- 文件：`guiapp/coding_subagent.go`，`guiapp/coding_subagent_knowledge.go`，`guiapp/remote_coding_subagent.go`，`guiapp/coding_workbench_plan.go`，`guiapp/coding_static_compatibility_inventory.go`，`guiapp/coding_subagent_spawn.go`，以及这些文件里把 `knowledge_search` 列为只读的执行分支。测试在现有 `coding_subagent` / `coding_workbench_plan` 测试文件。
- 依赖：PR 5。工具 schema 只用 `DataOntologyToolDefs`。不自带第二份定义。合并顺序在 PR 5 之后，可与 PR 6 并行审查。
- 内容：`BuildTools` 在提前返回之前追加五个工具。询问、目标计划、运行类、远程只读、explorer、reviewer、静态清单的 local 与 remote 全部放行。执行仍是 `OntologyAsk`，不复制 SQL 构造器。测试断言询问姿态的工具名集合包含 `data_ontology_ask`，并且定义 JSON 与 `DataOntologyToolDefs` 相同。goheavy。

### PR 8 — MCP 与桌面 bot

- 标题：`mcp: expose data ontology ask beside knowledge_search`
- 文件：`guiapp/mcp_protocol.go`，新 `guiapp/mcp_data_ontology.go`，`guiapp/desktop_bot_capabilities.go`，`MaClawSrv/desktop_local_task.go`，`corelib/agentservice/core_agent_executor.go`，两边的现有测试。
- 依赖：PR 5 和 PR 6 的工具名约定。bot 的 light 例外可以与 PR 6 的白名单同一合并顺序，审查可并行。
- 内容：MCP 五个只读工具，schema 用 `DataOntologyToolDefs`。MCP 任务开关关闭时这五个名字仍可调用，与 `knowledge_search` 一样；这不等于 `data_ontology_enabled` 关闭时仍执行。不暴露目录浏览。`local_data_ask` 是与 `local_knowledge_search` 并列的提前返回，中继到 `data_ontology_ask`，内部不调用 `knowledge_search`。`data_ontology_enabled` 为 nil 或 false 时实现拒绝，即使 light 白名单里有名字。SQL 在桌面个人库。测试覆盖本体开关关闭时的拒绝、模块未绑定时的拒绝，以及中继工具名不是 `knowledge_search`。`guiapp` 与 `MaClawSrv` 的定向测试走 `scripts\goheavy.cmd`。

### PR 9 — 已确认本体随知识库发布

- 标题：`knowledge: publish confirmed ontology with the knowledge package`
- 文件：新 `corelib/knowledge/ontology_publish.go` 与测试。`guiapp/app_knowledge.go` 的分享构建、体积校验和 `KnowledgeImportHubShare`（含 `ContentHash` 映射，并在 `ImportPackageSources` 之后对个人库调用 `RebindPublishedOntology`）。`corelib/knowledge/package_import.go` 的 `PackageSource.ContentHash`。`guiapp/tools_knowledge.go` 不新增工具。`KnowledgeSettingsPanel.tsx` 只在现有分享对话框加一句说明。`corelib/enterpriseknowledge/sync.go` 在 `applyPackage` 成功后落盘 `rev_<rev>.ontology.json`，只对企业库 upsert 基线；附带失败不返回错误。`corelib/enterpriseknowledge/client.go` 的 `Open` 与 `EnsureStore` 调用 `ensurePublishedOntologyBaselineTable`，不看开关。`guiapp/app_enterprise_knowledge.go` 的 `ensureEnterpriseSyncAgent` 调用 `SetPersonalOntologyBinder`，绑定器使用 `openKnowledgeStore`。`MaClawSrv/enterprise_sync.go` 不设置绑定器，不复制第 1 步到第 5 步。`url.go` 的 `replaceSourceDerivedRowsWithSpreadsheet` 与 `store.go` 的 `ImportDirectory` 在电子表格事务提交成功后调用 `rebindPublishedOntologyAfterSpreadsheetCommit`；PR 1 不加入这次调用。`hub/internal/digitalasset/import_share.go`（`sharePackageFile.Ontology` 与来源 `ContentHash`）、`service.go` 的 `PullOp` 可选字段，`hub/internal/store/store.go` 与 `hub/internal/store/sqlite/digital_asset_repo.go` 的 `UpdateChangelogPayloadJSON`，`hub/internal/httpapi/digital_asset_handlers.go` 的 `part=ontology`。不改 `knowledge_shares` 的表结构。`kb_ontology_published_baselines` 由本 PR 的 `ensurePublishedOntologyBaselineTable` 创建，不放进 PR 2 的 `ensureDataOntologySchema`。PR 2 不提前创建这张表。
- 依赖：PR 1、PR 2、PR 4、PR 5。`sheet_key` 和 `column_key` 来自 PR 1。已确认指标只来自 PR 4 的 `KnowledgeConfirmOntologyMetric`。可执行绑定要等 PR 5 的 `OntologyAsk` 和 `cells_not_in_store`。审查可以与 PR 4 并行。合并必须在 PR 1、PR 4、PR 5 都已合并之后。不得并进 PR 1 的身份对齐、PR 3 的编译，也不得并进 PR 6、PR 7、PR 8 的四个调用面。
- 内容：只打包 `origin=local` 的 `confirmed`。个人分享和企业附带对象都运输文档。企业文件只写无外键基线，不创建格子，不走第 1 步到第 5 步，对该文件的 `OntologyAsk` 返回 `cells_not_in_store`。开关为 nil 时企业库打开仍创建基线表，作业表仍不创建。附带对象失败只记 `sidecar skipped`，JSONL 应用仍然成功。个人库的可执行绑定只有三个调用点：桌面 `PersonalOntologyBinder`、`KnowledgeImportHubShare`、电子表格提交上的 `rebindPublishedOntologyAfterSpreadsheetCommit`。工作簿先导入或后导入都能在个人库上得到数。分享先到时由随后的电子表格提交补绑定。`SaveText` 不改写正文哈希。没有附带对象的修订不删除基线。覆盖层不回写 Hub。无本体字段的旧包仍导入知识。企业库附带对象缺失或过大时知识快照仍应用。`KnowledgeShareToHub` 不读取企业缓存。`MaClawSrv` 不执行这次绑定。测试见「测试」一节的发布用例，其中没有「只同步企业库就返回一个数」。`corelib/knowledge` 与 `guiapp` 走 `scripts\goheavy.cmd`。Hub 用 `go test ./hub/internal/digitalasset ./hub/internal/httpapi ./hub/internal/store/sqlite` 的定向用例。

每个 PR 单独编译、单独有测试。不把界面、编译模型、四个调用面和 Hub 发布放进同一个 PR。没有「只加 goheavy 脚本」的 PR。运行环境是 Windows 上的现有 SQLite，不新增服务进程。
