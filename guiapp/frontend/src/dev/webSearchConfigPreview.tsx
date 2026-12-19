// Dev-only preview for the 设置 → 搜索引擎 panel (WebSearchConfigPanel).
// Never loaded by the product app; open `web-search-config-preview.html` via
// vite dev. Same shim pattern as the other previews: fake the Wails binding,
// then render the real component + App.css.
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import { WebSearchConfigPanel } from '../components/remote/WebSearchConfigPanel'

const engine = (id: string, name: string, priority: number, opts: Record<string, unknown> = {}) => ({
    id,
    name,
    enabled: true,
    priority,
    transport: 'http_html',
    needs_api_key: false,
    has_api_key: false,
    api_key: '',
    base_url: '',
    ...opts,
})

const strategy = {
    version: 1,
    preset: 'custom',
    mode: 'priority',
    engines: [
        engine('yuanbao', '元宝搜索', 1, { transport: 'api', needs_api_key: true, has_api_key: true }),
        engine('bing_cn', 'Bing', 2),
        engine('baidu', '百度', 3),
        engine('duckduckgo', 'DuckDuckGo', 4),
        engine('google', 'Google', 5, { transport: 'browser' }),
        engine('brave', 'Brave Search API', 6, { transport: 'api', needs_api_key: true, enabled: false }),
        engine('serper', 'Serper（Google API）', 7, { transport: 'api', needs_api_key: true, enabled: false }),
        engine('tinyfish', 'TinyFish', 8, { transport: 'api', needs_api_key: true, enabled: false }),
        engine('tavily', 'Tavily', 9, { transport: 'api', needs_api_key: true, enabled: false }),
        engine('maclaw_hub', 'RapidSearch (MaClaw Hub)', 10, { transport: 'api', enabled: false }),
    ],
    browser_fallback_enabled: true,
    browser_fallback_engine_id: 'bing_cn',
    browser_human_assist_enabled: false,
    hedging_delay_ms: 500,
    min_results_before_hedge: 3,
}

const wailsShim = new Proxy(
    {
        GetWebSearchStrategy: async () => strategy,
        SaveWebSearchStrategy: async (req: unknown) => req,
        ResetWebSearchStrategy: async (preset: string) => ({ ...strategy, preset }),
        TestWebSearchEngine: async () => ({ result_count: 3, duration_ms: 120, retry_count: 0 }),
        ResolveFrontendConfirm: async () => true,
    },
    { get: (target: Record<string, unknown>, prop: string) => target[prop] ?? (async () => undefined) },
)
;(window as unknown as { go: unknown }).go = { main: { App: wailsShim } }

window.addEventListener('error', (ev) => {
    (window as unknown as { __MACLAW_LAST_ERROR?: string }).__MACLAW_LAST_ERROR = String(ev.message)
})

const isDark = new URLSearchParams(window.location.search).get('theme') === 'dark'

const rootEl = document.getElementById('root')!
rootEl.setAttribute('data-ai-theme', isDark ? 'dark' : 'light')

createRoot(rootEl).render(
    <div id="App" data-ai-theme={isDark ? 'dark' : 'light'} data-nav-tab="settings">
        <div className="wsc-stage">
            <WebSearchConfigPanel lang="zh-Hans" />
        </div>
    </div>,
)
