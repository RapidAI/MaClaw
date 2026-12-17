// Dev-only preview for the coding model menu (审查模型 / 编码模型 rows) and
// the same-model advisor advisory. Never loaded by the product app or build;
// open `coding-model-menu-preview.html` via vite dev, `?theme=dark` for the
// dark scheme. Same pattern as planConfirmationPreview: shim the Wails globals
// so the generated bindings resolve without a live backend, then render the
// real components with the real App.css.
import { createRoot } from 'react-dom/client'
import { useEffect } from 'react'
import '../style.css'
import '../App.css'
import { darkTheme, lightTheme } from '../components/ai/aiAssistantPanelTheme'
import { AssistantQuickModelSwitcher } from '../components/ai/AssistantQuickModelSwitcher'

const wailsShim: Record<string, (...args: unknown[]) => Promise<unknown>> = new Proxy({}, {
    get: (_target, prop: string) => (..._args: unknown[]) => Promise.resolve(undefined),
})
;(window as unknown as { go: unknown }).go = { main: { App: wailsShim } }

window.addEventListener('error', (ev) => {
    (window as unknown as { __MACLAW_LAST_ERROR?: string }).__MACLAW_LAST_ERROR = String(ev.message)
})

const isDark = new URLSearchParams(window.location.search).get('theme') === 'dark'
const theme = isDark ? darkTheme : lightTheme

const providers = [
    { id: 'hub', name: 'Hub', url: '', configured: true, isHubService: true },
    { id: 'local', name: 'Local', url: '', configured: true, isHubService: false },
]

function CodingMenu({ sameAsReview }: { sameAsReview: boolean }) {
    useEffect(() => {
        // Open the menu on mount: the advisory lives inside it.
        const chips = document.querySelectorAll('[data-testid="composer-model-chip"]')
        chips.forEach((chip) => (chip as HTMLElement).click())
    }, [])
    return (
        <AssistantQuickModelSwitcher
            lang="zh"
            theme={theme}
            availableProviders={providers}
            currentModel="swe-2-max"
            modelOptions={['swe-2-max']}
            onSwitchProvider={() => undefined}
            onSwitchModel={() => undefined}
            onFollowAssignment={() => undefined}
            followsAssignment={false}
            labelOverride="本任务 · Hub · swe-2-max"
            chipTestId="composer-model-chip"
            codingSection={{
                // follows=true = coding pin empty (使用模型分配 checked).
                follows: !sameAsReview,
                sameAsReview,
                providerId: 'hub',
                providerName: 'Hub',
                model: 'swe-2-max',
                modelOptions: ['swe-2-max', 'coder-model'],
                providers,
                onFollow: () => undefined,
                onSwitchProvider: () => undefined,
                onSwitchModel: () => undefined,
            }}
        />
    )
}

const rootEl = document.getElementById('root')!
rootEl.setAttribute('data-ai-theme', isDark ? 'dark' : 'light')

createRoot(rootEl).render(
    <div className="cmmp-page">
        <div>
            <p className="cmmp-label">编码模型 = 审查模型（顾问没有独立视角）</p>
            <CodingMenu sameAsReview />
        </div>
        <div>
            <p className="cmmp-label">编码模型 ≠ 审查模型（顾问是独立视角）</p>
            <CodingMenu sameAsReview={false} />
        </div>
    </div>,
)
