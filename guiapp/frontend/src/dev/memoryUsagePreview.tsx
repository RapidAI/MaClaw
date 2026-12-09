// Dev-only preview for the composer memory ring (记忆占用) and its composition
// card. Never loaded by the product app; open `memory-usage-preview.html` via
// vite dev, `?theme=dark` for the dark scheme. Same shim pattern as the other
// previews: fake the Wails binding, then render the real component + App.css.
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import { darkTheme, lightTheme, type Theme } from '../components/ai/aiAssistantPanelTheme'
import { MemoryUsageRing } from '../components/ai/MemoryUsageRing'

const statusFixture = {
    total_entries: 232,
    max_capacity: 2000,
    capacity_percent: 11.6,
    recallable_entries: 218,
    dormant_entries: 8,
    superseded_entries: 4,
    invalid_entries: 2,
    archived_entries: 0,
    stale_entries: 12,
    pinned_entries: 3,
    embedder_active: true,
    oldest_entry: '2025-11-02T09:00:00Z',
    newest_entry: '2025-12-09T09:45:00Z',
    categories: [
        { category: 'user_fact', count: 96, percent: 41.4 },
        { category: 'project_knowledge', count: 58, percent: 25.0 },
        { category: 'preference', count: 31, percent: 13.4 },
        { category: 'self_identity', count: 21, percent: 9.1 },
        { category: 'instruction', count: 12, percent: 5.2 },
        { category: 'conversation_summary', count: 8, percent: 3.4 },
        { category: 'task_artifact', count: 4, percent: 1.7 },
        { category: 'session_checkpoint', count: 2, percent: 0.9 },
    ],
}

const wailsShim = new Proxy(
    { GetMemoryStatus: async () => statusFixture },
    { get: (target: Record<string, unknown>, prop: string) => target[prop] ?? (async () => undefined) },
)
;(window as unknown as { go: unknown }).go = { main: { App: wailsShim } }

window.addEventListener('error', (ev) => {
    (window as unknown as { __MACLAW_LAST_ERROR?: string }).__MACLAW_LAST_ERROR = String(ev.message)
})

const isDark = new URLSearchParams(window.location.search).get('theme') === 'dark'
const theme: Theme = isDark ? darkTheme : lightTheme

const rootEl = document.getElementById('root')!
rootEl.setAttribute('data-ai-theme', isDark ? 'dark' : 'light')

createRoot(rootEl).render(
    // #App is only the theme-token carrier here; product #App layout rules do
    // not apply to the preview stage.
    <div id="App" data-ai-theme={isDark ? 'dark' : 'light'}>
        <div className="mup-page">
            <p className="mup-note">
                把鼠标移到右下角的记忆圆环上：应弹出「记忆占用」组成卡片（容量、状态构成、分类构成、最早/最新）。
                卡片经 portal 挂到 body，不会被输入区裁掉。
            </p>
            <div className="mup-composer">
                <div className="mup-toolbar">
                    <span>MaClaw官方 · auto</span>
                    <MemoryUsageRing theme={theme} themeMode={isDark ? 'dark' : 'light'} lang="zh-Hans" size={20} />
                    <span>Enter 发送 · Ctrl/⌘+Enter 换行</span>
                </div>
            </div>
        </div>
    </div>,
)
