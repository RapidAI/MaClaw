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
                <p className="tcp-label">编码轨迹：思考 + 工具逐条列出，汇总行收尾</p>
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
        </div>
    </div>,
)
