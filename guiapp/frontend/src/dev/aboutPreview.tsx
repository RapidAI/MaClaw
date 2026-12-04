// Dev-only preview for the About page (hero version panel, identity card,
// quick-action tiles). Never loaded by the product app or build; open
// `about-preview.html` via vite dev. Same pattern as topHeaderPreview: shim
// the Wails globals so the generated bindings resolve without a live
// backend, and seed the hub APIs with the values the production screenshot
// shows so layout comparisons stay apples-to-apples.
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import { AboutPanel } from '../components/AboutPanel'
import { t as translate } from '../i18n'
import appIcon from '../assets/images/appicon.png'

const wailsResponses: Record<string, unknown> = {
    GetHubUserRanking: { total_tokens: 957684524, duration_seconds: 125400, token_rank: 1, duration_rank: 1, total_users: 20 },
    GetEmbedAccelInfo: { backend: 'amd-npu', npu_present: true, gpu_available: true, device: 'AMD IPU', reason: 'NPU/XDNA present' },
}

const wailsShim: Record<string, (...args: unknown[]) => Promise<unknown>> = new Proxy({}, {
    get: (_target, prop: string) => (..._args: unknown[]) => Promise.resolve(wailsResponses[prop as string]),
})
;(window as unknown as { go: unknown }).go = { main: { App: wailsShim } }

window.addEventListener('error', (ev) => {
    (window as unknown as { __MACLAW_LAST_ERROR?: string }).__MACLAW_LAST_ERROR = String(ev.message)
})

const root = document.getElementById('root')!
root.setAttribute('data-ai-theme', 'light')

createRoot(root).render(
    <AboutPanel
            currentIcon={appIcon}
            brandInfo={{
                id: 'maclaw',
                displayName: 'MaClaw',
                displayNameCN: '码卡龙',
                slogan: 'AI Native 组织操作系统',
                author: 'Dr. Daniel',
                businessContact: '联系信息：微信 znsoft',
                websiteURL: 'https://www.maclaw.top',
                githubURL: 'https://github.com/nicedoc/maclaw',
                iconPath: '',
            }}
            appVersion="8.5.1.12758"
            buildNumber="12758"
            thanksContent=""
            lang="zh-Hans"
            config={{
                remote_tenant_name: 'Default Tenant',
                remote_nickname: 'Alpha',
                remote_hub_url: 'https://hub.mypapers.top',
                remote_hubcenter_url: 'https://hubs.maclaw.top',
                remote_email: 'user@example.com',
                remote_mobile: '15646550398',
                remote_machine_id: 'm_47F5d71d0cb9b98a',
                remote_machine_token: 'token',
            } as never}
            t={(key) => translate(key, 'zh-Hans')}
            onOpenWebsite={() => {}}
            onCheckUpdate={() => {}}
            onOpenProblemReport={() => {}}
            onShowInstallLog={() => {}}
            onOpenBugReport={() => {}}
            onOpenGithub={() => {}}
            onRegister={() => {}}
            onClearRegistration={() => {}}
        />
)
