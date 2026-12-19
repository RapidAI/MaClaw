// Dev-only preview of the first-run onboarding wizard (首次运行设置向导).
// Never loaded by the product app or build; open `onboarding-preview.html`
// via vite dev, `?theme=dark` for the dark scheme. Same shim-and-real-
// components pattern as planConfirmationPreview: stub the Wails globals so
// the generated bindings resolve without a live backend, then render the
// real OnboardingWizard with the real App.css. The canned binding responses
// only feed display data (provider catalog, registration auth); every
// submit path stays a no-op promise, so nothing is saved anywhere.
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import { OnboardingWizard } from '../components/remote/OnboardingWizard'

const canned: Record<string, unknown> = {
    GetMaclawLLMProviders: {
        providers: [
            { name: 'OpenAI', url: 'https://api.openai.com/v1', key: '', model: 'gpt-4o', auth_type: 'api_key' },
            { name: 'Anthropic', url: 'https://api.anthropic.com', key: '', model: 'claude-sonnet-4', auth_type: 'api_key' },
            { name: '智谱编程', url: '', key: '', model: '', auth_type: 'api_key' },
            { name: 'Devin', url: '', key: '', model: '', auth_type: 'oauth' },
            { name: 'OpenAI-Compatible', url: '', key: '', model: '', auth_type: 'api_key', is_custom: true },
        ],
    },
    GetRemoteRegistrationAuth: { method: 'email', email_verification_required: true, code_length: 6 },
    GetHubLLMServiceStatus: undefined,
    // A brand-new identity is the preview's default: the invitation/redeem
    // fields show and the send-time confirmation fires. A bound status would
    // skip the registration form entirely.
    ResolveRemoteRegistrationTarget: { hub_url: 'https://hub.example.com', hub_id: 'hub-preview', method: 'email', code_length: 6 },
    ProbeRemoteHub: { status: 'not_found', invitation_code_required: false },
}

const wailsShim = new Proxy({}, {
    get: (_target, prop: string) => (..._args: unknown[]) => Promise.resolve(canned[prop]),
})
;(window as unknown as { go: unknown }).go = { main: { App: wailsShim } }

window.addEventListener('error', (ev) => {
    (window as unknown as { __MACLAW_LAST_ERROR?: string }).__MACLAW_LAST_ERROR = String(ev.message)
})

const isDark = new URLSearchParams(window.location.search).get('theme') === 'dark'
const rootEl = document.getElementById('root')!

createRoot(rootEl).render(
    // #App 只承载主题属性（令牌重绑）；产品级 #App 布局规则不适用于预览。
    <div id="App" data-ai-theme={isDark ? 'dark' : 'light'}>
        <div className="obp-stage" aria-hidden="true">
            <div style={{
                width: 720, height: 420, borderRadius: 18,
                border: '1px solid var(--theme-border)', background: 'var(--theme-surface)',
                opacity: 0.55,
            }} />
        </div>
        <p className="obp-hint">onboarding-preview — 默认（免费试用）只有账号注册一步；点「离网模式」可查看 mode/LLM 两步流；?theme=dark 为暗色。</p>
        <OnboardingWizard
            lang="zh-Hans"
            hubUrl="https://hub.example.com"
            email=""
            brandId="maclaw"
            brandDisplayName="MaClaw"
            onClose={() => {}}
            onLLMConfigured={() => {}}
            onRegistered={() => {}}
            onSaveField={() => {}}
        />
    </div>,
)
