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

const trail: CodingAgentTimelineItem[] = [
    {
        id: 'think-1',
        sequence: 1,
        kind: 'thinking',
        content: '先确认入口文件的位置，再决定改动范围。测试命令也要先跑一遍基线。',
        timestamp: 1_000,
        startedAt: 1_000,
    },
    {
        id: 'run-1',
        sequence: 2,
        kind: 'progress',
        content: event({ event: 'tool_started', phase: 'running', detail: 'bash', command: 'go test ./...' }),
        timestamp: 4_000,
        startedAt: 4_000,
    },
    {
        id: 'run-2',
        sequence: 3,
        kind: 'progress',
        content: event({ event: 'tool_finished', phase: 'running', detail: 'bash', outcome: 'success', command: 'go test ./...' }),
        timestamp: 12_000,
        startedAt: 4_000,
    },
    {
        id: 'think-2',
        sequence: 4,
        kind: 'thinking',
        content: '基线通过了。接着读一下渲染入口，确认缓存失效的路径。',
        timestamp: 13_000,
        startedAt: 13_000,
    },
    {
        id: 'read-1',
        sequence: 5,
        kind: 'progress',
        content: event({ event: 'tool_finished', phase: 'result', detail: 'read_file', outcome: 'success', files: ['src/render/entry.ts'] }),
        timestamp: 15_000,
        startedAt: 14_000,
    },
    {
        id: 'edit-1',
        sequence: 6,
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
                <p className="tcp-label">编码轨迹：思考 + 工具逐条列出，汇总行收尾</p>
                <div className="tcp-trail">
                    <CodingAgentProcessTimeline
                        items={trail}
                        theme={theme}
                        lang="zh-Hans"
                        lastThinkingIndex={-1}
                    />
                </div>
            </div>
        </div>
    </div>,
)
