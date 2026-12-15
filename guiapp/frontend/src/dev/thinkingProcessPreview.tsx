// Dev-only preview for the thinking process surfaces (思考过程): the
// ordinary-chat reasoning panel and the coding trail with its closing summary
// line. Never loaded by the product app or build; open
// `thinking-process-preview.html` via vite dev, `?theme=dark` for the dark
// scheme. Same pattern as planConfirmationPreview: shim the Wails globals so
// the generated bindings resolve without a live backend, then render the real
// components with the real App.css.
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import { darkTheme, lightTheme, type Theme } from '../components/ai/aiAssistantPanelTheme'
import { CodingAgentProcessTimeline } from '../components/ai/CodingAgentProcessTimeline'
import { codingRoundGoalTexts } from '../components/ai/codingRoundGoal'
import { renderMessage } from '../components/ai/aiAssistantMarkdown'
import type { CodingAgentTimelineItem } from '../components/ai/useAIAssistant'

const wailsShim: Record<string, (...args: unknown[]) => Promise<unknown>> = new Proxy({}, {
    get: (_target, prop: string) => (..._args: unknown[]) => Promise.resolve(undefined),
})
;(window as unknown as { go: unknown }).go = { main: { App: wailsShim } }

window.addEventListener('error', (ev) => {
    (window as unknown as { __MACLAW_LAST_ERROR?: string }).__MACLAW_LAST_ERROR = String(ev.message)
})

const isDark = new URLSearchParams(window.location.search).get('theme') === 'dark'
const theme: Theme = isDark ? darkTheme : lightTheme

const event = (payload: Record<string, unknown>) =>
    `Coding Agent Event: ${JSON.stringify({ agent: 'coding', ...payload })}`

const LONG_THOUGHT_HEAD = '【思考开头】先确认需求：缓存失效要在版本号变化后生效，不能靠挂载时清一次。';
const LONG_THOUGHT_TAIL = '【思考结尾】改完了，版本号比较生效，热更新不会再读到旧数据。';
// Longer than the 16 000-character display cap, so the preview shows what a
// truncated thought keeps: the head (the plan) and the tail (the result).
const longThought = LONG_THOUGHT_HEAD + '中间的过程内容。'.repeat(2_000) + LONG_THOUGHT_TAIL;
// The perf probe. A real transcript carried a 1 041 748-character trail; that
// size is what the display cap has to hold down. `?huge=1` renders it, so
// the DOM node count and the heap can be measured against the capped page.
const HUGE_THOUGHT_CHARS = 1_041_748;
const isHugeProbe = new URLSearchParams(window.location.search).get('huge') === '1';
// Paragraphs, not one long line: a real trail is many thought blocks,
// and the uncapped render would paint one DOM node per paragraph.
const HUGE_BLOCK = '中间的过程内容。'.repeat(25) + '\n\n';
const hugeThought = LONG_THOUGHT_HEAD
    + HUGE_BLOCK.repeat(Math.ceil((HUGE_THOUGHT_CHARS - LONG_THOUGHT_HEAD.length - LONG_THOUGHT_TAIL.length) / HUGE_BLOCK.length))
    + LONG_THOUGHT_TAIL;
const shownThought = isHugeProbe ? hugeThought : longThought;
const trail: CodingAgentTimelineItem[] = [
    {
        id: 'goal-1',
        sequence: 1,
        kind: 'progress',
        content: event({ event: 'task_status', phase: 'running', task_id: 'T1', title: '修复渲染入口的缓存失效路径', turn_id: 'turn-1' }),
        timestamp: 500,
        startedAt: 500,
    },
    {
        id: 'think-1',
        sequence: 2,
        kind: 'thinking',
        content: '先确认入口文件的位置，再决定改动范围。测试命令也要先跑一遍基线。',
        timestamp: 1_000,
        startedAt: 1_000,
    },
    {
        id: 'think-long',
        sequence: 3,
        kind: 'thinking',
        content: shownThought,
        timestamp: 2_000,
        startedAt: 2_000,
    },
    {
        id: 'run-1',
        sequence: 4,
        kind: 'progress',
        content: event({ event: 'tool_started', phase: 'running', detail: 'bash', command: 'go test ./...' }),
        timestamp: 4_000,
        startedAt: 4_000,
    },
    {
        id: 'run-2',
        sequence: 4,
        kind: 'progress',
        content: event({ event: 'tool_finished', phase: 'running', detail: 'bash', outcome: 'success', command: 'go test ./...' }),
        timestamp: 12_000,
        startedAt: 4_000,
    },
    {
        id: 'think-2',
        sequence: 5,
        kind: 'thinking',
        content: '基线通过了。接着读一下渲染入口，确认缓存失效的路径。',
        timestamp: 13_000,
        startedAt: 13_000,
    },
    {
        id: 'read-1',
        sequence: 6,
        kind: 'progress',
        content: event({ event: 'tool_finished', phase: 'result', detail: 'read_file', outcome: 'success', files: ['src/render/entry.ts'] }),
        timestamp: 15_000,
        startedAt: 14_000,
    },
    {
        id: 'edit-1',
        sequence: 7,
        kind: 'progress',
        content: event({
            event: 'tool_finished',
            phase: 'result',
            detail: 'edit_file',
            outcome: 'success',
            files: ['src/render/entry.ts'],
            file_changes: [{ path: 'src/render/entry.ts', added: 12, removed: 3 }],
        }),
        timestamp: 21_000,
        startedAt: 18_000,
    },
    {
        id: 'session-tool-1',
        sequence: 8,
        kind: 'progress',
        content: '工具 · 执行命令 (bash)\ngo test ./...',
        timestamp: 24_000,
        startedAt: 24_000,
    },
]


// A coding turn as the backend reports it now: every event carries the
// model round that produced it, a read carries the line window it looked
// at, and the advisor call carries the model it consulted. The rounds are
// what the trail groups by, so one aggregate line names one round's work.
const roundTrail: CodingAgentTimelineItem[] = [
    {
        id: 'rt-1-note',
        sequence: 1,
        kind: 'progress',
        content: event({
            event: 'assistant_note',
            phase: 'running',
            round: 1,
            task_id: 'T1',
            title: '性能优化调查',
            detail: '我先摸清仓库结构和技术栈，再定位性能热点。',
        }),
        timestamp: 500,
        startedAt: 500,
    },
    {
        id: 'rt-1-think',
        sequence: 2,
        kind: 'thinking',
        content: '先确认入口文件的位置，再决定改动范围。测试命令也要先跑一遍基线。',
        timestamp: 1_000,
        startedAt: 1_000,
    },
    {
        id: 'rt-1-read-1',
        sequence: 3,
        kind: 'progress',
        content: event({
            event: 'tool_finished',
            phase: 'running',
            round: 1,
            detail: 'read_file',
            outcome: 'success',
            files: ['guiapp/main_wails3.go'],
        }),
        timestamp: 3_000,
        startedAt: 2_000,
    },
    {
        id: 'rt-1-read-2',
        sequence: 4,
        kind: 'progress',
        content: event({
            event: 'tool_finished',
            phase: 'running',
            round: 1,
            detail: 'read_file',
            outcome: 'success',
            files: ['corelib/agentservice/agent.go'],
        }),
        timestamp: 5_000,
        startedAt: 4_000,
    },
    {
        id: 'rt-1-read-3',
        sequence: 5,
        kind: 'progress',
        content: event({
            event: 'tool_finished',
            phase: 'running',
            round: 1,
            detail: 'read_file',
            outcome: 'success',
            files: ['guiapp/frontend/src/App.tsx'],
        }),
        timestamp: 7_000,
        startedAt: 6_000,
    },
    {
        id: 'rt-1-run-1',
        sequence: 6,
        kind: 'progress',
        content: event({
            event: 'tool_finished',
            phase: 'running',
            round: 1,
            detail: 'bash',
            outcome: 'success',
            command: 'go list ./... | wc -l',
        }),
        timestamp: 9_000,
        startedAt: 8_000,
    },
    {
        id: 'rt-1-run-2',
        sequence: 7,
        kind: 'progress',
        content: event({
            event: 'tool_finished',
            phase: 'running',
            round: 1,
            detail: 'bash',
            outcome: 'success',
            command: 'go build ./guiapp/',
        }),
        timestamp: 12_000,
        startedAt: 10_000,
    },
    {
        id: 'rt-2-note',
        sequence: 8,
        kind: 'progress',
        content: event({
            event: 'assistant_note',
            phase: 'running',
            round: 2,
            task_id: 'T1',
            title: '性能优化调查',
            detail: '仓库规模很大，我先看已有的性能基建和项目约定，避免重复造轮子。',
        }),
        timestamp: 14_000,
        startedAt: 14_000,
    },
    {
        id: 'rt-2-think',
        sequence: 9,
        kind: 'thinking',
        content: '基线通过了。接着读一下渲染入口，确认缓存失效的路径。',
        timestamp: 15_000,
        startedAt: 15_000,
    },
    {
        id: 'rt-2-read-1',
        sequence: 10,
        kind: 'progress',
        content: event({
            event: 'tool_finished',
            phase: 'running',
            round: 2,
            detail: 'read_file',
            outcome: 'success',
            files: ['guiapp/frontend/src/components/ai/perfReporting.ts'],
            start_line: 100,
            end_line: 219,
        }),
        timestamp: 17_000,
        startedAt: 16_000,
    },
    {
        id: 'rt-2-search-1',
        sequence: 11,
        kind: 'progress',
        content: event({
            event: 'tool_finished',
            phase: 'running',
            round: 2,
            detail: 'grep_search',
            outcome: 'success',
            files: ['AGENTS.md'],
            target: '^#+ .*([Pp]erl|性能|启动|startup|内存|memory)',
        }),
        timestamp: 19_000,
        startedAt: 18_000,
    },
    {
        id: 'rt-2-find-1',
        sequence: 12,
        kind: 'progress',
        content: event({
            event: 'tool_finished',
            phase: 'running',
            round: 2,
            detail: 'glob',
            outcome: 'success',
            target: 'guiapp/frontend/src/utils/visibleInterval.ts',
        }),
        timestamp: 21_000,
        startedAt: 20_000,
    },
    {
        id: 'rt-2-run-1',
        sequence: 13,
        kind: 'progress',
        content: event({
            event: 'tool_finished',
            phase: 'running',
            round: 2,
            detail: 'bash',
            outcome: 'success',
            command: 'go test ./guiapp/ -run TestPaintWatch',
        }),
        timestamp: 24_000,
        startedAt: 22_000,
    },
    {
        id: 'rt-3-note',
        sequence: 14,
        kind: 'progress',
        content: event({
            event: 'assistant_note',
            phase: 'running',
            round: 3,
            task_id: 'T1',
            title: '性能优化调查',
            detail: '已有性能采集基建（perfReporting.ts + startup-trace）。我先跟 advisor 对齐调查方法与验收口径。',
        }),
        timestamp: 26_000,
        startedAt: 26_000,
    },
    {
        id: 'rt-3-think',
        sequence: 15,
        kind: 'thinking',
        content: "Good — there's already a perf reporting infrastructure. Let me call the advisor now before doing substantive work, since I have enough orientation.",
        timestamp: 27_000,
        startedAt: 27_000,
    },
    {
        id: 'rt-3-advisor',
        sequence: 16,
        kind: 'progress',
        content: event({
            event: 'tool_finished',
            phase: 'running',
            round: 3,
            detail: 'consult_advisor',
            outcome: 'success',
            model: 'MiniMax-M4',
        }),
        timestamp: 30_000,
        startedAt: 28_000,
    },
    {
        id: 'rt-4-note',
        sequence: 17,
        kind: 'progress',
        content: event({
            event: 'assistant_note',
            phase: 'running',
            round: 4,
            task_id: 'T1',
            title: '性能优化调查',
            detail: 'Advisor 给了关键校准：先划边界、先立基线、别碰用户在改的文件。我按这个顺序推进。',
        }),
        timestamp: 32_000,
        startedAt: 32_000,
    },
    {
        id: 'rt-4-run-1',
        sequence: 18,
        kind: 'progress',
        content: event({
            event: 'tool_finished',
            phase: 'running',
            round: 4,
            detail: 'bash',
            outcome: 'success',
            command: 'go test ./corelib/... ',
        }),
        timestamp: 35_000,
        startedAt: 33_000,
    },
]

// A session round reports its tools as styled rows ("工具 · action (name)")
// instead of coding events. The newest row is the call that runs now, so it
// carries the running mark while the round is in flight.
const sessionTrail: CodingAgentTimelineItem[] = [
    {
        id: 's-read',
        sequence: 1,
        kind: 'progress',
        content: '工具 · 读取文件 (read_file)\nsrc/render/entry.ts',
        timestamp: 1_000,
        startedAt: 1_000,
    },
    {
        id: 's-run',
        sequence: 2,
        kind: 'progress',
        content: '工具 · 执行命令 (bash)\ngo build ./...',
        timestamp: 2_000,
        startedAt: 2_000,
    },
    {
        id: 's-run2',
        sequence: 3,
        kind: 'progress',
        content: '工具 · 执行命令 (bash)\ngo test ./...',
        timestamp: 3_000,
        startedAt: 3_000,
    },
]

// The goal row's attribution: which user row becomes the round's goal.
// The preview runs the real `codingRoundGoalTexts`, so the rules are
// visible here and not only in the unit tests.
const goalTranscript = [
    { id: 'u-typed', role: 'user', content: '帮我把渲染入口的缓存失效路径改成按版本号比较' },
    { id: 'a-typed', role: 'assistant', content: '', codingTimeline: trail },
    { id: 'u-card', role: 'user', hostAuthored: true, content: '确认并开始' },
    { id: 'a-card', role: 'assistant', content: '', codingTimeline: trail },
    { id: 'u-remote', role: 'user', hostInitiated: true, content: '〔远控〕再把日志也打开' },
    { id: 'a-remote', role: 'assistant', content: '', codingTimeline: trail },
    { id: 'u-btw', role: 'user', kind: 'btwQuery', content: '/btw 北京天气' },
    { id: 'a-btw', role: 'assistant', content: '', codingTimeline: trail },
    // A host task (a deploy, an ops run) is a task of its own: it does not
    // inherit the request that was in progress.
    { id: 'u-deploy', role: 'user', hostInitiated: true, content: '〔一键部署〕在 root@host 上部署 MaClawSrv' },
    { id: 'a-deploy', role: 'assistant', content: '', codingTimeline: trail },
    // A send that carried files and no words ends the request in progress.
    { id: 'u-files', role: 'user', content: '', attachments: [{ filePath: 'D:\\work\\shot.png', fileName: 'shot.png', isImage: true }] },
    { id: 'a-files', role: 'assistant', content: '', codingTimeline: trail },
    // "Start a new task" fences the old task: the round it opens is about
    // something else and must not inherit the request in progress.
    { id: 'u-newtask', role: 'user', hostAuthored: true, hostOpensOwnTask: true, content: '开始一个新任务' },
    { id: 'a-newtask', role: 'assistant', content: '', codingTimeline: trail },
    // A remote turn that listed files and said nothing else ends the request
    // in progress too.
    { id: 'u-remote-files', role: 'user', hostInitiated: true, content: '〔远控〕附件（2 个）：\n- D:\\task\\a.txt\n- D:\\task\\b.txt' },
    { id: 'a-remote-files', role: 'assistant', content: '', codingTimeline: trail },
]
const goalTexts = codingRoundGoalTexts(goalTranscript)
// A round with no request of its own has no task title either, so no goal
// row is drawn: an empty goal would be a wrong goal.
const goalTrailNoTitle: CodingAgentTimelineItem[] = [
    {
        id: 'tool-only',
        sequence: 1,
        kind: 'progress',
        content: '工具 · 执行命令 (bash)\nuptime -p',
        timestamp: 500,
        startedAt: 500,
    },
]
// One goal row per shape, each on its own compact trail.
const goalTrail: CodingAgentTimelineItem[] = [
    {
        id: 'goal-status',
        sequence: 1,
        kind: 'progress',
        content: event({ event: 'task_status', phase: 'running', task_id: 'T1', title: '修复渲染入口的缓存失效路径', turn_id: 'turn-1' }),
        timestamp: 500,
        startedAt: 500,
    },
]

const rootEl = document.getElementById('root')!
rootEl.setAttribute('data-ai-theme', isDark ? 'dark' : 'light')

createRoot(rootEl).render(
    <div id="App" data-ai-theme={isDark ? 'dark' : 'light'}>
        <div className="tcp-page">
            <div className="tcp-section">
                <p className="tcp-label">普通聊天：思考过程（静态标题 + 正文内联展开）</p>
                <div className="tcp-bubble">
                    {renderMessage({
                        id: 'preview-reasoning',
                        role: 'assistant',
                        content: '已经改好了，入口的缓存失效路径现在会带上版本号。',
                        reasoning: '先确认需求：缓存失效要在版本号变化后生效。\n\n看了一下渲染入口，发现它只在挂载时清了一次缓存。改成按版本号比较之后，热更新就不会读到旧数据了。',
                        timestamp: Date.now(),
                    }, () => {}, theme, true, '', 'zh', false)}
                </div>
            </div>

            <div className="tcp-section">
                <p className="tcp-label">会话 agent：目标 → 思考（合并为一块）→ 工具调用 → 汇总（做了啥），与编程轨迹同形；落定后过程块整个收走，只留答案</p>
                <div className="tcp-bubble">
                    {renderMessage({
                        id: 'preview-session',
                        role: 'assistant',
                        content: '<!--maclaw-tool:bash-1-->\n\n先在本机做一次连通性和 DNS 实测，再解释原因；同时说明 192.168.1.1 的 root 密码我这边没有存档。',
                        reasoning: 'DNS 可能是元凶：系统解析和路由器的解析差在哪。\n\n先看两边的差异，再实测 TLS。\n\n如果两边一致，就去查上游的劫持。',
                        toolCalls: [{ id: 'bash-1', name: 'bash', action: '执行命令', detail: 'netns dns show encryption' }],
                        timestamp: Date.now(),
                    }, () => {}, theme, true, '', 'zh', false, undefined, undefined, false, undefined, undefined, undefined, true)}
                </div>
                {/* The real shape of a session turn: it opens with a tool
                    call, so it carries no words at all and the model's own
                    sentence lives in its thinking. The goal comes from
                    there — without it the block would lead with nothing. */}
                <div className="tcp-bubble">
                    {renderMessage({
                        id: 'preview-session-no-words',
                        role: 'assistant',
                        content: '<!--maclaw-tool:bash-1-->',
                        reasoning: '让我先查实际状态，别猜。\n\n再看两边的解析差在哪。',
                        toolCalls: [{ id: 'bash-1', name: 'bash', action: '执行命令', detail: 'netns dns show encryption' }],
                        timestamp: Date.now(),
                    }, () => {}, theme, true, '', 'zh', false, undefined, undefined, false, undefined, undefined, undefined, true)}
                </div>
                <div className="tcp-bubble">
                    {renderMessage({
                        id: 'preview-session-split',
                        role: 'assistant',
                        content: '先做一次连通性和 DNS 实测，再解释原因。\n\n<!--maclaw-tool:bash-1-->\n\n实测结果指向 DNS 污染，接下来读解析代码。\n\n<!--maclaw-tool:read-1-->\n\n```bash\nnetns dns show encryption\n```',
                        reasoning: 'DNS 可能是元凶：先看两边的差异，再实测 TLS。\n\n两边的解析结果不一致，差异指向路由器。',
                        toolCalls: [
                            { id: 'bash-1', name: 'bash', action: '执行命令', detail: 'netns dns show encryption' },
                            { id: 'read-1', name: 'read_file', action: '读取文件', detail: 'src/net/resolver.ts' },
                        ],
                        timestamp: Date.now(),
                    }, () => {}, theme, true, '', 'zh', false, undefined, undefined, false, undefined, undefined, undefined, true)}
                </div>
                {/* The streamed phases: the thinking items carry the call
                    boundaries, so only the paragraphs with no call between
                    them share a block — the phase a call starts paints on its
                    own, and the last one stays open while the turn works. */}
                <div className="tcp-bubble">
                    {renderMessage({
                        id: 'preview-session-phases',
                        role: 'assistant',
                        content: '先做一次连通性和 DNS 实测，再解释原因。\n\n<!--maclaw-tool:bash-1-->\n\n<!--maclaw-tool:read-1-->',
                        reasoning: 'DNS 可能是元凶：先看两边的差异，再实测 TLS。\n\n两边的解析结果不一致，差异指向路由器。',
                        pendingCodingThoughts: [
                            { id: 'phase-1', sequence: 1, kind: 'thinking', content: 'DNS 可能是元凶：先看两边的差异，再实测 TLS。', timestamp: 1, startedAt: 1 },
                            { id: 'phase-2', sequence: 3, kind: 'thinking', content: '两边的解析结果不一致，差异指向路由器。', timestamp: 3, startedAt: 3 },
                        ],
                        toolCalls: [
                            { id: 'bash-1', name: 'bash', action: '执行命令', detail: 'netns dns show encryption' },
                            { id: 'read-1', name: 'read_file', action: '读取文件', detail: 'src/net/resolver.ts' },
                        ],
                        timestamp: Date.now(),
                    }, () => {}, theme, true, '', 'zh', false, undefined, undefined, false, undefined, undefined, undefined, true)}
                </div>
                <div className="tcp-bubble">
                    {renderMessage({
                        id: 'preview-session-settled',
                        role: 'assistant',
                        content: '排查完成：路由器 DNS 污染了 chatgpt.com，改用公共 DNS 后恢复。',
                        reasoning: 'DNS 可能是元凶：系统解析和路由器的解析差在哪。',
                        toolCalls: [
                            { id: 'bash-1', name: 'bash', action: '执行命令', detail: 'netns dns show encryption' },
                            { id: 'read-1', name: 'read_file', action: '读取文件', detail: 'src/net/resolver.ts' },
                        ],
                        resultText: '排查完成：路由器 DNS 污染了 chatgpt.com，改用公共 DNS 后恢复。',
                        timestamp: Date.now(),
                    }, () => {}, theme, true, '', 'zh', false, undefined, undefined, false, undefined, undefined, undefined, false)}
                </div>
                {/* A settled turn that ended on a call has no answer of its
                    own, so the process block is gone and the bubble keeps
                    nothing but the task status. */}
                <div className="tcp-bubble">
                    {renderMessage({
                        id: 'preview-session-settled-ended-on-call',
                        role: 'assistant',
                        content: '先在本机做一次连通性和 DNS 实测。\n\n<!--maclaw-tool:bash-1-->',
                        reasoning: 'DNS 可能是元凶：系统解析和路由器的解析差在哪。',
                        toolCalls: [
                            { id: 'bash-1', name: 'bash', action: '执行命令', detail: 'netns dns show encryption' },
                            { id: 'read-1', name: 'read_file', action: '读取文件', detail: 'src/net/resolver.ts' },
                        ],
                        timestamp: Date.now(),
                    }, () => {}, theme, true, '', 'zh', false, undefined, undefined, false, undefined, undefined, undefined, false)}
                </div>
                {/* The goal row is prose: a heading marker is dropped, and a
                    code block is not a goal at all — it stays in the body. */}
                <div className="tcp-bubble">
                    {renderMessage({
                        id: 'preview-session-heading-goal',
                        role: 'assistant',
                        content: '<!--maclaw-tool:bash-1-->\n\n## 检查 DNS 解析\n\n先在本机做一次连通性和 DNS 实测，再解释原因。',
                        reasoning: 'DNS 可能是元凶：系统解析和路由器的解析差在哪。',
                        toolCalls: [{ id: 'bash-1', name: 'bash', action: '执行命令', detail: 'netns dns show encryption' }],
                        timestamp: Date.now(),
                    }, () => {}, theme, true, '', 'zh', false, undefined, undefined, false, undefined, undefined, undefined, true)}
                </div>
                <div className="tcp-bubble">
                    {renderMessage({
                        id: 'preview-session-code-goal',
                        role: 'assistant',
                        content: '<!--maclaw-tool:bash-1-->\n\n```bash\nnetns dns show encryption\n```\n\n实测结果指向 DNS 污染。',
                        reasoning: 'DNS 可能是元凶：系统解析和路由器的解析差在哪。',
                        toolCalls: [{ id: 'bash-1', name: 'bash', action: '执行命令', detail: 'netns dns show encryption' }],
                        timestamp: Date.now(),
                    }, () => {}, theme, true, '', 'zh', false, undefined, undefined, false, undefined, undefined, undefined, true)}
                </div>
                {/* The goal row is prose: it takes the sentence in front of
                    the first fence, so the block reads forward even when the
                    first thought carries code (a fence that skipped the whole
                    thought made the goal fall to a LATER one — the title then
                    sat above older rows). No raw fence ever reaches the goal
                    row; the fence stays on the thinking row, and a thought
                    that reads as nothing but a marker stays a row as well. */}
                <div className="tcp-bubble">
                    {renderMessage({
                        id: 'preview-session-code-thought',
                        role: 'assistant',
                        content: '<!--maclaw-tool:bash-1-->',
                        reasoning: '让我先查实际状态，别猜。\n```bash\nnetns dns show encryption\n```\n\n1.\n\n再看解析代码。',
                        toolCalls: [{ id: 'bash-1', name: 'bash', action: '执行命令', detail: 'netns dns show encryption' }],
                        timestamp: Date.now(),
                    }, () => {}, theme, true, '', 'zh', false, undefined, undefined, false, undefined, undefined, undefined, true)}
                </div>
            </div>

            <div className="tcp-section">
                <p className="tcp-label">超长思考：头尾都留，中间省略（超过 16000 字显示上限）</p>
                <div className="tcp-bubble tcp-long">
                    {renderMessage({
                        id: 'preview-reasoning-long',
                        role: 'assistant',
                        content: '这一轮的思考超过了显示上限，展开后应看到开头、结尾和中间的省略标记。',
                        reasoning: shownThought,
                        timestamp: Date.now(),
                    }, () => {}, theme, true, '', 'zh', false)}
                </div>
            </div>

            <div className="tcp-section">
                <p className="tcp-label">镜像会话轮次（session 轮）：工具行逐条列出，最新一行带运行标记</p>
                <div className="tcp-trail">
                    <CodingAgentProcessTimeline
                        items={sessionTrail}
                        theme={theme}
                        lang="zh-Hans"
                        lastThinkingIndex={-1}
                        live={true}
                        goalText="帮我看看为什么构建一直失败"
                    />
                </div>
            </div>

            <div className="tcp-section">
                <p className="tcp-label">目标行归因：本地请求 / 卡片动作 / 远控请求 / /btw 旁问 / 宿主任务 / 只带附件的发送 / 开始新任务 / 远控只带附件</p>
                <div className="tcp-trail">
                    <CodingAgentProcessTimeline
                        items={goalTrail}
                        theme={theme}
                        lang="zh-Hans"
                        lastThinkingIndex={-1}
                        goalText={goalTexts.get('a-typed')}
                    />
                    <CodingAgentProcessTimeline
                        items={goalTrail}
                        theme={theme}
                        lang="zh-Hans"
                        lastThinkingIndex={-1}
                        goalText={goalTexts.get('a-card')}
                    />
                    <CodingAgentProcessTimeline
                        items={goalTrail}
                        theme={theme}
                        lang="zh-Hans"
                        lastThinkingIndex={-1}
                        goalText={goalTexts.get('a-remote')}
                    />
                    <CodingAgentProcessTimeline
                        items={goalTrail}
                        theme={theme}
                        lang="zh-Hans"
                        lastThinkingIndex={-1}
                        goalText={goalTexts.get('a-btw')}
                    />
                    <CodingAgentProcessTimeline
                        items={goalTrailNoTitle}
                        theme={theme}
                        lang="zh-Hans"
                        lastThinkingIndex={-1}
                        goalText={goalTexts.get('a-deploy')}
                    />
                    <CodingAgentProcessTimeline
                        items={goalTrailNoTitle}
                        theme={theme}
                        lang="zh-Hans"
                        lastThinkingIndex={-1}
                        goalText={goalTexts.get('a-files')}
                    />
                    <CodingAgentProcessTimeline
                        items={goalTrailNoTitle}
                        theme={theme}
                        lang="zh-Hans"
                        lastThinkingIndex={-1}
                        goalText={goalTexts.get('a-newtask')}
                    />
                    <CodingAgentProcessTimeline
                        items={goalTrailNoTitle}
                        theme={theme}
                        lang="zh-Hans"
                        lastThinkingIndex={-1}
                        goalText={goalTexts.get('a-remote-files')}
                    />
                </div>
            </div>

            <div className="tcp-section">
                <p className="tcp-label">编码轨迹：连续思考合并为一块，工具逐条列出，汇总行收尾</p>
                <div className="tcp-trail">
                    <CodingAgentProcessTimeline
                        items={trail}
                        theme={theme}
                        lang="zh-Hans"
                        lastThinkingIndex={-1}
                        goalText="帮我把渲染入口的缓存失效路径改成按版本号比较后生效"
                    />
                </div>
            </div>

            <div className="tcp-section">
                <p className="tcp-label">编码轨迹（按轮分组，已落定）：白色目的 → 聚合行 → 展开明细 → 顾问标识 → 思考过程</p>
                <div className="tcp-trail">
                    <CodingAgentProcessTimeline
                        items={roundTrail}
                        theme={theme}
                        lang="zh-Hans"
                        lastThinkingIndex={-1}
                        goalText="对 MaClaw GUI 做全面性能优化调查"
                    />
                </div>
            </div>

            <div className="tcp-section">
                <p className="tcp-label">编码轨迹（进行中）：当前轮自动展开，文件标记与行范围可见</p>
                <div className="tcp-trail">
                    <CodingAgentProcessTimeline
                        items={roundTrail}
                        theme={theme}
                        lang="zh-Hans"
                        lastThinkingIndex={-1}
                        live={true}
                        goalText="对 MaClaw GUI 做全面性能优化调查"
                    />
                </div>
            </div>
        </div>
    </div>,
)
