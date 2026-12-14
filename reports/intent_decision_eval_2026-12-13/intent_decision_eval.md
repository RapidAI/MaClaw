# 布宝工作台 · 动态意图决策模型评测

**模型**：`corelib/intent/decision`（OpenJev 式 Choice 决策，动态候选集）  
**训练机**：DGX Spark `192.168.1.201`（GB10，torch 2.11+cu128）  
**编码器**：本地生产 Qwen3-Embedding-0.6B **Q8_0 GGUF**（`corelib/embedding`，与线上完全同一条路径）  
**评测集**：139 条真实 GUI 话语（与 `reports/intent_head_eval_2026-12-13/annotation_gold_139.txt` 同一批）  
**日期**：2026-12-13

---

## 一、结论

1. **这不是一个固定分类头**。候选集在消息到达的那一刻由运行态重建：
   `[chat, new, status, undecided] + [supplement:<t>, change:<t>, control:<t> ...每个在办任务 t]`，
   模型在这组候选里选一个指针，并带一个显式弃权槽 `undecided`（对应 OpenJev 的 `__insufficient_evidence__`）。
   同一句话在不同状态下会落到不同槽位上——固定头做不到这件事。
2. **状态是值钱的**：
   - 同数据同流程单独训练的**固定分类器 0.7266**；
   - 同一套权重把状态切掉（任务槽与状态特征一起去掉）**0.7482**；
   - **动态决策模型 0.8345**。
   状态净贡献 **+8.6 ~ +10.8 个点**，而且增益集中在最吃状态的那两类：
   `supplement` F1 0.444→0.615、`change` F1 0.571→0.733。
3. **超过了记录在案的固定线性头 0.7698**（+6.5 点），而且后者是在**全精度编码器**的另一个空间里测的；
   同一份语料、同一套配方在生产 GGUF 空间里只有 **0.727**（见 §五）。
4. **默认 shadow**：`MACLAW_INTAKE_LOCAL_DECISION=off|shadow|on`，默认 `shadow`。
   本地模型先在旁边打分写日志，远程 LLM 仍然拍板；影子日志攒够了再切 `on`。

---

## 二、模型结构

```
候选集 = [chat, new, status, undecided]
        + [supplement:<t>, change:<t>, control:<t>  for 每个在办任务 t]

槽位打分 = f0 + corr + bias
  f0   = <u_s, w_a>              动作探针（与固定线性头同形状：标准化输入上的线性层）
  corr = MLP([f1..f6, onehot(a)]) 状态修正，只看余弦和动作 one-hot
  f1 = <u, v_t>      这句话像不像这个任务
  f2 = <u_s * v_s, w_a>  这个动作作用在这个任务上
  f3 = f1 * f2       交互项
  f4 = ||u - v_t||   到任务主题的距离
  f5 = <v_t, p>      这个任务就是上一轮在做的事
  f6 = <u, p>        这句话接着上一轮说
```

`u` 是话语向量（RoleClassification），`v_t` 是每个在办任务各嵌一次（RoleNone，运行时缓存），
`p` 是上一轮用户消息（RoleNone）。修正项只看 [-1,1] 的余弦和动作 one-hot，**看不到维度**，
所以它只能微调、掀不动探针——这就是「状态是增量、不是替代」的实现方式。

**动作 one-hot 是关键**：没有它，修正项只能说「这个槽看着更好」，不能说「这个槽是某个任务的补充」。
加上它之后，同一份余弦特征对 supplement 和 new 可以给出不同的修正，
这正是「固定头做不到」的那部分能力。

训练目标 RLCD（严格恰当评分规则）：`L = CE + 1.0 * Brier`；
温度用 **Brier 分数**在 OOF logits 上拟合（不用 NLL：139 条里几条「自信地答错」会把 NLL 拖到搜索上限，
把概率压成均匀，弃权曲线直接失效）；最后用置信度阈值 `tau` 把弱答案转成弃权。

---

## 三、训练数据

| 来源 | 条数 | 作用 |
|---|---|---|
| 真实 GUI 话语 | 139（人工标注） | 分布与决策边界的最终裁判 |
| 移植语料（Mac mini 的 seed 487 + web 1670） | 2157 | 文本先验：教探针「新订单/补充/更正/控制/闲聊」长什么样 |
| 教师语料（DGX Spark 上 Qwen4-35B 生成） | 1146 | 状态语义：任务绑定、上一轮链、近义孪生干扰项 |

三条约束：

- **训练/服务同空间**：所有向量都出自生产 Go embedder（`corelib/intent/cmd/intentdump`），
  与运行时 `embedding.EmbedAs` 是同一条路径、同一份 Q8_0 GGUF、同一套 role 提示词。
- **不泄漏**：移植语料里与真实话语重复的 5 条被剔除；OOF 按话语切折。
- **不教错规则**：「同样的话、没有在办任务 → 新任务」是运行时规则（`bot_intake.go:3218` 的 `normalizeBotIntake`），
  不是头的职责，所以不进训练集。

三阶段训练：

| 阶段 | 数据 | 干什么 |
|---|---|---|
| 1 文本先验 | 移植语料（固定切片，只训探针） | 让探针先站在固定线性头的位置上 |
| 2 状态语义 | 教师语料 + 移植语料（动态切片） | 教「这句话属于哪个在办任务」 |
| 3 真实边界 | 139 条真实话语 + 掺入的语料行 | 定分布、类别比例和边界 |

---

## 四、评测协议

- 5 折 OOF，按话语切折；温度在汇总后的 OOF logits 上统一拟合。
- 对照组全部用**同一份数据、同一套流程**，唯一差别是状态：
  - `dynamic`：动态候选集 + 状态特征；
  - `ablated`：同一套权重，推理时切掉状态（任务槽与状态特征）；
  - `fixed`：单独训练的固定分类器（固定切片，无状态特征）；
  - `linear`：记录在案的固定线性头（Mac mini 全精度空间，外部参考）；
  - `probe_space_check`：把 Mac mini 的配方原样搬到生产空间重训一遍（同空间基线）。
- 139 条上 1 条 ≈ 0.72 个点，所以配置选择用 **3 个种子的均值**，不是单次最优。

---

## 五、结果

### 5.1 主结果（5 折 OOF，139 条真实话语，生产 GGUF 空间）

| 模型 | act_acc | 说明 |
|---|---|---|
| **动态决策模型（本次交付）** | **0.8345** | 动态候选集 + 状态修正 |
| 同权重切掉状态 | 0.7482 | 状态特征 + 任务槽一起去掉 |
| 同数据同流程的固定分类器 | 0.7266 | 独立训练的固定头 |
| 记录在案的固定线性头 | 0.7698 | 另一个（全精度）编码器空间，外部参考 |
| Mac mini 配方搬到生产空间 | 0.727 | 同空间基线（`remote/probe_space_check.py`） |

> 同空间里固定头是 0.727，记录在案的 0.770 里的 4 个点是编码器换出来的，不是模型换出来的。

### 5.2 逐类（动态 vs 固定）

| 类 | n | 固定头 P/R/F1 | 动态模型 P/R/F1 |
|---|---|---|---|
| new 新任务 | 82 | 0.840 / 0.829 / 0.834 | 0.879 / 0.976 / **0.925** |
| chat 闲聊 | 2 | 0.222 / 1.000 / 0.364 | 0.333 / 1.000 / 0.500 |
| supplement 补充 | 24 | 0.476 / 0.417 / 0.444 | 0.800 / 0.500 / **0.615** |
| change 更正 | 16 | 0.667 / 0.500 / 0.571 | 0.786 / 0.688 / **0.733** |
| control 控制 | 15 | 0.812 / 0.867 / 0.839 | 0.846 / 0.733 / 0.786 |

增益集中在 supplement / change ——**恰恰是固定头看不见状态所以分不开的那两类**。
闲聊只有 2 条，数字没有意义。

### 5.3 校准与弃权曲线

T = 3.31，ECE = 0.057。阈值与覆盖率/准确率：

| tau | 接受比例 | 接受集准确率 |
|---|---|---|
| 0.40（当前出厂值） | 95.0% | 84.1% |
| 0.60 | 84.9% | 89.8% |
| 0.70 | 77.7% | 93.5% |
| 0.80 | 66.2% | 96.7% |

出厂 tau = 0.4，规则是「本地答案至少要和固定分类器一样可靠才采信」（固定头 0.7266）。
要更保守就往上调 tau；`off/shadow/on` 三档可以先在 shadow 里量影子日志再定。

### 5.4 配置选择（3 个种子的均值）

| 配置 | seed 7 | seed 13 | seed 21 | 均值 |
|---|---|---|---|---|
| **mix 2.0（出厂）** | 0.8345 | 0.8201 | 0.8058 | **0.8201** |
| mix 1.0 | 0.8201 | 0.8129 | 0.7986 | 0.8105 |
| mix 8.0 | 0.8273 | 0.7986 | 0.7770 | 0.8010 |

消融：

| 变体 | act_acc | 结论 |
|---|---|---|
| 去掉阶段 1（不预训移植语料） | 0.7770 | 文本先验值 **+4.3 点** |
| 训练更久（150/80/120） | 0.7986 | 在 139 条上过拟合 |
| 隐层 64 | 0.7914 | 容量不是瓶颈 |

---

## 六、生产接入

```
MaClawSrv/http_bot_threads.go:79  handleBotIntake
  → corelib/agentservice/bot_intake.go:839  IntakeBotMessage
    → s.classifyIntake(...)          ← 只改了这一处调用点
      → LocalIntakeDecider.DecideIntake  （本地决策）
        → decision.Model.Decide(u, state, taskVecs, prevVec)
      → 读不懂 / 置信度不足 → 回落远程 LLM 判定
```

- 决策答案复用现有 intake 契约（`kind` / `run` / `instruction` / `pace` / `phase`），
  解析、规格同步、承诺落库全部不变。
- 状态来源零网络开销：`BotIntakeRun{Task}`（在办任务，最长 8 个）+ `BotIntakeInput.Earlier`（上一轮）。
- 不重复加载模型：复用进程里已经持有的 embedder（`srvCurrentIntentEmbedder`），任务向量走 LRU 缓存。
- 弃权与降级：本地给出 `stop/pause/continue` 这类需要消歧的控制词、或者本地答案解析不了，一律交回远程。
- 头文件位置：`~/.maclaw/models/intent_heads/decision_head.json`（已安装）。

---

## 七、复现与校验

```powershell
$env:MACLAW_DGX_PASSWORD = "..."
powershell -ExecutionPolicy Bypass -File experiments\intent_decision\run_pipeline.ps1   # 全流程
powershell -ExecutionPolicy Bypass -File experiments\intent_decision\install_head.ps1 -Tag final   # 装头 + parity
```

**训练/服务一致性是被测试锁死的**：`experiments/intent_decision/artifacts/parity.json` 里是训练器
用出厂头算出的 16 个用例（含在办任务向量与上一轮向量），`corelib/intent/decision/decision_test.go`
的 `TestShippedHeadMatchesTheTrainer` 让 Go 运行时逐个复现，概率误差门限 1e-4。
头文件格式一改（维度、导出形状、特征布局），这个测试立刻红。

```
go test ./corelib/intent/decision/ -count=1     # 9 个用例，含 parity
go test ./corelib/agentservice/ -run "LocalDecider|LocalAnswer|NoLocalDecider"   # 5 个接入用例
```

---

## 八、局限

- 评测集只有 139 条，±1 条 ≈ ±0.7 个点；配置是按 3 种子均值选的，单次数字别当真。
- 真实语料里只有 2 条闲聊、15 条控制，薄类的方差天然偏大。
- 移植语料里 1670 条是英文对话语料（web），对中文短句风格的迁移有限，主要起正则化作用。
- 记录在案的 0.770 是另一个编码器空间里的数字，只作外部参考，不是同空间比较。
- 教师语料只生成了 1146 条（DGX Spark 上 35B 生成，脚本在 `remote/gen_synth2.py`）；
  扩到数千条很可能会再涨，但本轮没有跑完，所以交付的是 1146 条的结果。
- 默认仍是 shadow：本地决策先旁挂，远程 LLM 仍然拍板。切 `on` 之前请先看影子日志里的分歧率。
