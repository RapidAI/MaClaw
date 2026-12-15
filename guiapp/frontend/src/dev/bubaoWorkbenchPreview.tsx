// Dev-only preview for the 布宝 toolbar control and workbench. Never loaded
// by the product app. Open bubao-workbench-preview.html via vite dev.
import { useEffect, useState } from 'react'
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import { DialogProvider } from '../components/CustomDialog'
import { SidebarTaskManagement } from '../components/layout/SidebarTaskManagement'
import { BubaoWorkbenchHost } from '../components/layout/BubaoWorkbenchHost'
import { EVENT_OPEN_BUBAO_WORKBENCH } from '../constants/events'
import { applyStewardReport, applyStewardTaskStatus, attachStewardProjectPath, attachStewardTaskGroup, attachStewardTaskModel, commitStewardPlan, type StewardFile, type StewardPlan } from '../components/layout/bubaoSteward'
import { appendBubaoBriefingMessage, appendBubaoChatMessage } from '../components/layout/bubaoChat'
import { bumpBubaoUnread } from '../components/layout/bubaoUnread'
import { AssistantTitleBar } from '../components/ai/AssistantTitleBar'
import { darkTheme, overlayTheme } from '../components/ai/aiAssistantPanelTheme'

const keptTask = {
    id: 'task-kept',
    name: 'Kept task',
    project_path: 'D:/work/tasks/kept',
    last_activity: '2026-01-02T03:04:05Z',
}

const resumeCatalog = new URLSearchParams(window.location.search).get('resume') === '1'
    ? [
        { name: '知识库找不到', project_path: 'D:/work/tasks/kb', active_workflow: { status: 'running', phase: '需求确认' }, last_activity: '2026-12-06T08:00:00Z' },
        { name: '已经做完', project_path: 'D:/work/tasks/done', active_workflow: { status: 'completed' }, last_activity: '2026-12-07T08:00:00Z' },
        { name: 'GUI 样式', project_path: 'D:/work/tasks/gui', status: '已暂停', last_activity: '2026-12-05T08:00:00Z' },
        { name: '更早的进行中', project_path: 'D:/work/tasks/old', active_workflow: { status: 'running' }, last_activity: '2026-01-01T08:00:00Z' },
        { name: '更老的进行中', project_path: 'D:/work/tasks/older', active_workflow: { status: 'running' }, last_activity: '2025-01-01T08:00:00Z' },
        keptTask,
    ]
    : [keptTask]

// ?lang= overrides the preview's interface language (zh default) so the
// steward replies can be checked in en without the product app.
const previewLang = new URLSearchParams(window.location.search).get('lang') || 'zh'
// ?theme=dark 走暗色方案：汇报卡片与任务标题栏都要在暗色下读得清。
const previewTheme = new URLSearchParams(window.location.search).get('theme') === 'dark' ? 'dark' : 'light'
// ?fontsize= previews the chat-font setting (12–24, the agent transcript's
// slider). The whole workbench scales with it; omit for the 14 default.
const previewFontSize = Number(new URLSearchParams(window.location.search).get('fontsize')) || undefined
// ?maximized=1 previews the □ control's restore state (还原窗口 + pressed)。
// 预览没有真窗口，最大化/隐藏回调只是占位：隐藏弹提示，最大化翻转本地状态。
const previewMaximized = new URLSearchParams(window.location.search).get('maximized') === '1'
// ?mac=1 previews the macOS window chrome on any host: data-host-mac on
// <html> switches on 125-host-macos-chrome.css (caption buttons hidden,
// traffic-light gutters). The product app stamps this attribute in main.tsx
// via hostPlatform.ts; the preview fakes it so the strip can be checked in
// a plain browser.
if (new URLSearchParams(window.location.search).get('mac') === '1') {
    document.documentElement.setAttribute('data-host-mac', 'true')
}
// ?pet=ragdoll shows the baked title reel. The default stays penguin so the
// working-state swap (penguin at rest, ragdoll while a task is pending) is
// still what this page opens on. Motion is forced on: this page exists to
// show the stroll, and the display's reduced-motion flag is not the switch.
const previewPet = new URLSearchParams(window.location.search).get('pet') || 'penguin'


/** Seed a few steward rows so the board renders with real content. The
 * preview only needs the shape, not the backend. */
function seedPreviewBoard() {
    const now = Date.now();
    // The model / grouping fields are optional: a seed without them is a
    // plain whole assignment, a seed with a group is one piece of a bigger
    // assignment (the board folds the pieces into one card).
    const seeds: Array<{
        plan: StewardPlan;
        path?: string;
        status?: string;
        ago: number;
        files?: StewardFile[];
        model?: { provider: string; model: string; providerRequested?: string; modelRequested?: string; fellBack?: boolean; reason?: string };
        group?: { name: string; deliverable?: string };
    }> = [
        {
            plan: {
                kind: 'create_task', needsConfirm: false, goal: '把知识库同步脚本跑一遍，确认新增的验证用例都通过',
                hostAuthored: false, reply: '', mode: 'coding_dev', location: '', place: 'local', name: '知识库同步脚本',
            },
            path: 'D:/work/tasks/kb', status: '进行中', ago: 8 * 60 * 60 * 1000,
            files: [
                { name: '同步脚本说明.pdf', kind: 'document' },
                { name: '流程图.png', kind: 'image' },
            ],
        },
        {
            plan: {
                kind: 'create_task', needsConfirm: false, goal: '补一条校验用例，覆盖重复导入的场景',
                hostAuthored: false, reply: '', mode: 'coding_dev', location: '', place: 'local', name: '补充校验用例',
            },
            path: 'D:/work/tasks/kb', status: '待处理', ago: 25 * 60 * 1000,
        },
        {
            plan: {
                kind: 'create_task', needsConfirm: false, goal: '把上一次的同步步骤跑完',
                hostAuthored: false, reply: '', mode: 'coding_dev', location: '', place: 'local', name: '同步步骤收尾',
            },
            path: 'D:/work/tasks/kb', status: '已完成', ago: 2 * 24 * 60 * 60 * 1000,
        },
        {
            plan: {
                kind: 'create_task', needsConfirm: false, goal: '排查 bot 7 的网络连接问题',
                hostAuthored: false, reply: '', mode: 'coding_dev', location: '', place: 'local', name: 'bot 7 网络排查',
            },
            path: 'D:/work/tasks/bot7', status: '进行中', ago: 3 * 60 * 60 * 1000,
        },
        {
            plan: {
                kind: 'schedule', needsConfirm: false, goal: '每天整理周报', hostAuthored: false,
                reply: '', mode: 'chat', location: '', place: 'local', name: '每天整理周报', hour: 8, minute: 30,
            },
            status: '待处理', ago: 60 * 60 * 1000,
        },
        {
            plan: {
                kind: 'create_task', needsConfirm: false, goal: '把 GUI 样式整理一遍，收敛重复的规则',
                hostAuthored: false, reply: '', mode: 'coding_dev', location: '', place: 'local', name: 'GUI 样式整理',
            },
            path: 'D:/work/tasks/gui', status: '已完成', ago: 26 * 60 * 60 * 1000,
        },
        {
            // 一件交待拆出来的两件：板面归到同一张卡，每件一行，各带产出物。
            plan: {
                kind: 'create_task', needsConfirm: false, goal: '把发布会内容整理成 12 页 PPT',
                hostAuthored: false, reply: '', mode: 'coding_dev', location: '', place: 'local', name: '发布会 PPT',
            },
            path: 'D:/work/tasks/launch', status: '进行中', ago: 30 * 60 * 1000,
            group: { name: '发布会物料', deliverable: 'PPT' },
            model: { provider: '本地 Ollama', model: 'qwen3-coder' },
        },
        {
            plan: {
                kind: 'create_task', needsConfirm: false, goal: '做一张发布会主视觉海报',
                hostAuthored: false, reply: '', mode: 'coding_dev', location: '', place: 'local', name: '发布会海报',
            },
            path: 'D:/work/tasks/launch', status: '待处理', ago: 40 * 60 * 1000,
            group: { name: '发布会物料', deliverable: '海报' },
        },
        {
            // 一个模型名很长的行：模型名要能省略，行不能被撑开。
            plan: {
                kind: 'create_task', needsConfirm: false, goal: '把上个月的代码变更逐条说出来',
                hostAuthored: false, reply: '', mode: 'coding_dev', location: '', place: 'local', name: '代码变更复盘',
            },
            path: 'D:/work/tasks/review', status: '进行中', ago: 50 * 60 * 1000,
            model: { provider: '本地 Ollama', model: 'deepseek-r1-distill-qwen-32b' },
        },
        {
            // 挑的模型当时不可用：板面要说出它实际跑在哪儿、回落了。
            plan: {
                kind: 'create_task', needsConfirm: false, goal: '把上周的工时汇总成周报',
                hostAuthored: false, reply: '', mode: 'coding_dev', location: '', place: 'local', name: '周报汇总',
            },
            path: 'D:/work/tasks/report', status: '进行中', ago: 15 * 60 * 1000,
            model: {
                provider: '官方服务', model: 'auto', providerRequested: '本地 Ollama', modelRequested: 'deepseek-r1',
                fellBack: true, reason: '没有找到可用的服务商',
            },
        },
    ];
    for (const seed of seeds) {
        const result = commitStewardPlan(seed.plan, { confirmed: true, files: seed.files ?? [] });
        const task = result.task;
        if (!task) continue;
        // The row was arranged when the plan was committed; the preview pushes
        // the timestamps back so the board shows real relative times. This has
        // to happen before the path/status helpers run: those replace the row
        // with a copy, so a later write would land on a stale object.
        task.recency = now - seed.ago;
        if (seed.path) attachStewardProjectPath(task.id, seed.path);
        if (seed.status) applyStewardTaskStatus(task.id, seed.status);
        // The model / group helpers rewrite the row by id, so they run
        // after the path/status helpers (those replace the row too).
        if (seed.model) {
            attachStewardTaskModel(
                task.id,
                seed.model.provider,
                seed.model.model,
                seed.model.providerRequested,
                seed.model.modelRequested,
                seed.model.fellBack,
                seed.model.reason,
            );
        }
        if (seed.group) attachStewardTaskGroup(task.id, seed.group.name, seed.group.deliverable);
    }
}

function Preview() {
    const [previewMaximizedState, setPreviewMaximizedState] = useState(previewMaximized)
    useEffect(() => {
        const timer = window.setTimeout(() => {
            // ?board=empty：不种任务，板面走空态（idle 宠物 + 新建任务居中），
            // 供顶部条重排后核对任务段头部与空态内容各归其位。
            if (new URLSearchParams(window.location.search).get('board') !== 'empty') {
                seedPreviewBoard()
            }
            // ?chat=1：给聊天区放一点消息和归档，视觉验证清屏按钮与
            // 「查看历史消息」横条/对话框。填充消息先发：超过活窗口的部分
            // 进归档，最后这两条留在活窗口里，顺带验证气泡的 Markdown 渲染。
            if (new URLSearchParams(window.location.search).get('chat') === '1') {
                for (let i = 0; i < 45; i++) appendBubaoChatMessage('assistant', `更早的填充消息 ${i}`)
                appendBubaoChatMessage('user', '帮我把昨天的实验数据整理成周报')
                appendBubaoChatMessage('assistant', '好，我先看一下数据目录的结构，再整理成周报。\n\n**要点**：\n- 先核对文件\n- 再汇总成表格')
            }
            // ?report=1：放一条任务完成汇报，视觉验证汇报卡片（状态、结论、
            // 完整回答、产出物、亲自操作任务）。它必须在打开事件之前种下：
            // 布宝一开口就会把攒着的汇报说成气泡。
            if (new URLSearchParams(window.location.search).get('report') === '1') {
                applyStewardReport({
                    projectPath: 'D:/work/tasks/kb',
                    name: '知识库同步脚本',
                    reason: 'completed',
                    mcpStatus: 'completed',
                    text: '同步脚本跑完了，新增的验证用例都通过。',
                    runId: 'run-preview-1',
                    // 结论与正文都带 Markdown：视觉验证标题、列表、表格、行内代码
                    // 在卡片里按结构渲染（任务自己的回答就是模型写的正文）。
                    conclusion: '同步脚本跑完了：**新增的 12 条验证用例全部通过**，用时 3 分 40 秒。报告和用例清单都在产出物里。',
                    body: '## 同步结果\n\n我在 `D:\\work\\output` 跑了一遍同步脚本：\n\n- **验证用例**：12 / 12 通过\n- **耗时**：3 分 40 秒\n- 失败用例：0\n\n| 项目 | 结果 |\n| --- | --- |\n| 新增用例 | 12 |\n| 失败 | 0 |\n\n同步结果与用例清单已经整理成文件，你直接拿去用就行。',
                    attachments: [
                        { name: '同步报告.md', path: 'D:/work/output/同步报告.md' },
                        { name: '验证结果.csv', path: 'D:/work/output/验证结果.csv' },
                        { name: '流程图.png', path: 'D:/work/output/流程图.png' },
                    ],
                    // 文件太多没列全的样子：卡片上要说清楚还剩几个。
                    attachmentsTotal: 9,
                    attachmentsTruncated: true,
                    at: Date.now(),
                    key: '',
                })
            }
            // ?takeover=1：放一条重试用完的接管汇报，视觉验证接管卡片（提示条、
            // 语气、以及那扇「亲自操作任务」的门）。
            if (new URLSearchParams(window.location.search).get('takeover') === '1') {
                applyStewardReport({
                    projectPath: 'D:/work/tasks/kb',
                    name: '知识库同步脚本',
                    reason: 'takeover',
                    mcpStatus: 'failed',
                    text: '编译失败：sync.go:118 undefined: buildTarget',
                    runId: 'run-preview-3',
                    attempts: 3,
                    conclusion: '我重试了 3 次，仍然卡在同一个编译错误上：sync.go:118 找不到 buildTarget。自动重试已经用完，这一步得你来看一眼。',
                    body: '## 最后一次失败\n\n同步脚本第三次跑完，还是停在同一处：\n\n- **位置**：sync.go:118\n- **错误**：undefined: buildTarget\n- **已试**：3 次自动重试\n\n三次都落在同一个错误上，继续自动跑只会重复它：这个得你来定。',
                    history: ['第 1 次：先照原样再跑一遍', '第 2 次：补上缺失的构建步骤', '第 3 次：改走旧版接口'],
                    at: Date.now(),
                    key: '',
                })
            }
            // ?improving=1：放一条「这一版没达标、布宝在让它重跑」的汇报，视觉
            // 验证改进中的卡片：过程语气、差在哪、要改什么，以及这一版的结果。
            if (new URLSearchParams(window.location.search).get('improving') === '1') {
                applyStewardReport({
                    projectPath: 'D:/work/tasks/kb',
                    name: '知识库同步脚本',
                    reason: 'improving',
                    mcpStatus: 'completed',
                    text: '同步脚本跑完了，但生成的报告只有 8 条用例，缺的 4 条没有补上。',
                    runId: 'run-preview-2',
                    attempts: 1,
                    gap: '12 条用例只落了 8 条，剩下 4 条没写进报告',
                    nextStep: '把漏掉的 4 条用例补上再跑一遍',
                    conclusion: '这一版的结果差在用例不全：12 条里只落了 8 条。我已经把生成报告的那一步改成按用例逐条写，补完那 4 条就重跑。',
                    body: '## 这一版的结果\n\n同步脚本跑完了，报告也生成了，但**用例清单不完整**：\n\n- **应有**：12 条\n- **实落**：8 条\n- **缺**：4 条（sync_test_09 ~ sync_test_12）\n\n我改了写报告的那一步：按用例逐条写，不再依赖一次性的追加。',
                    history: ['我把漏掉的 4 条用例补上再跑一遍'],
                    at: Date.now(),
                    key: '',
                })
            }
            // ?profile=1：放一张开机画像卡，视觉验证卡片的形态 —— 画像摘要、
            // 工作习惯、办事倾向、编号建议（每条带「依据」），以及自己写一句
            // 与跳过。种子是后端那张卡的样子，不是另编的一套话。
            if (new URLSearchParams(window.location.search).get('profile') === '1') {
                appendBubaoBriefingMessage({
                    key: 'profile-2026-12-10-9f2c1ab',
                    greeting: '这台机器上有 3 个项目，最近在动「天气看板」。我从里面挑了几件能接着做的事。',
                    source: 'model',
                    generated_at: '2026-12-10T08:12:00Z',
                    profile: {
                        project_count: 3,
                        focus: 'coding_dev',
                        threads: ['go', '报表'],
                        stalled: ['旧站点'],
                        habits: [
                            '你反复在做同一类活：go（2 个项目都有）',
                            '这几个项目里只有 2 个做出了东西（开了 3 个）',
                            '「旧站点」冷了很久，一直没人接着管',
                        ],
                        tendency: '你做的是同一类活的反复（go、报表），重复的那部分本来就不用你天天做 —— 眼下适合把它交给定时任务，而不是再手动做一遍。',
                        projects: [
                            { name: '天气看板', path: 'D:/work/weather', kind: 'coding_dev', tags: ['go', '报表'], artifacts: ['weather.pdf'], entry_count: 42, has_output: true },
                            { name: '报表工具', path: 'D:/work/report', kind: 'coding_dev', tags: ['go'], entry_count: 7 },
                            { name: '旧站点', path: 'D:/work/legacy', kind: 'coding_dev', artifacts: ['index.html'], stale: true, has_output: true },
                        ],
                    },
                    suggestions: [
                        {
                            title: '把「天气看板」这类重复的活排成定时任务',
                            why: '好几个项目里都在做go —— 「天气看板」就是其中一件，重复的那部分不用你天天做',
                            prompt: '在「天气看板」这个项目里，整理手头的材料，补上缺的说明。每天早上 8:30，把我交待过的活汇总一次。',
                            project_path: 'D:/work/weather',
                            project_name: '天气看板',
                            mode: 'coding_dev',
                            class: 'schedule',
                        },
                        {
                            title: '把「报表工具」的 README 补齐',
                            why: '它有产出但没有说明，回头自己都要翻半天',
                            prompt: '在「报表工具」这个项目里，按现在的产出整理一份 README。',
                            project_path: 'D:/work/report',
                            project_name: '报表工具',
                            mode: 'coding_dev',
                            class: 'finish',
                        },
                        {
                            title: '收掉冷了很久的「旧站点」',
                            why: '它 20 天没动过了，一直没人接着管',
                            prompt: '把「旧站点」里没做完的事列出来，能收尾的直接收尾。',
                            project_path: 'D:/work/legacy',
                            project_name: '旧站点',
                            mode: 'coding_dev',
                            class: 'closeout',
                        },
                    ],
                })
            }
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_BUBAO_WORKBENCH))
            // ?unread=N：给侧边栏布宝按钮放一个未读角标，视觉验证角标的
            // 位置、配色和 9+ 封顶。种子要放在打开事件之后 —— 打开工作台
            // 会把未读归零。
            const unread = Number(new URLSearchParams(window.location.search).get('unread')) || 0
            for (let i = 0; i < unread; i += 1) bumpBubaoUnread()
        }, 50)
        return () => window.clearTimeout(timer)
    }, [])
    return (
        <div id="App" data-ai-theme={previewTheme} data-nav-tab="ai">
            <div className="bwp-page">
                {/* 任务界面顶上那一排：右侧的「找布宝」按钮就在这里。 */}
                <div className="bwp-titlebar">
                    <AssistantTitleBar
                        active
                        clearHistory={() => {}}
                        inline
                        lang={previewLang}
                        maximized={false}
                        onClose={() => {}}
                        refreshNews={() => {}}
                        showMaximizeToggle={false}
                        theme={previewTheme === 'dark' ? darkTheme : overlayTheme}
                        themeMode={previewTheme}
                        title="知识库同步脚本"
                        trialReflectEnabled={false}
                    />
                </div>
                <div className="bwp-stage">
                    <div className="bwp-side">
                        <SidebarTaskManagement
                            lang={previewLang}
                            tasks={[keptTask]}
                            renamingTaskPath={null}
                            setRenamingTaskPath={() => {}}
                            renameValue=""
                            setRenameValue={() => {}}
                            resumeTask={() => true}
                            createTask={() => {}}
                            refreshTasks={() => {}}
                            taskContextMenu={null}
                            setTaskContextMenu={() => {}}
                            renameTask={async () => undefined}
                            pinTask={async () => undefined}
                            hideTask={async () => undefined}
                            showCloudWorkspaceManagement
                        />
                    </div>
                    <div className="bwp-main">
                        <BubaoWorkbenchHost
                            lang={previewLang}
                            underlyingTabId={keptTask.project_path}
                            tasks={resumeCatalog}
                            savedPet={{ skin: previewPet, enabled: false, motionEnabled: true }}
                            chatFontSize={previewFontSize}
                            theme={previewTheme === 'dark' ? darkTheme : overlayTheme}
                            onHideWindow={() => { window.alert('preview: WindowHide()') }}
                            onToggleMaximize={() => { setPreviewMaximizedState((value) => !value) }}
                            maximized={previewMaximizedState}
                            onOpenTask={() => {}}
                        />
                    </div>
                </div>
            </div>
        </div>
    )
}

const rootEl = document.getElementById('root')
if (rootEl) createRoot(rootEl).render(
    <DialogProvider>
        <Preview />
    </DialogProvider>,
)
