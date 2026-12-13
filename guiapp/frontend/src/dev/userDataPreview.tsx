// Dev-only preview for the 设置 → 用户数据 panel (2026-12-13 redesign).
// Never loaded by the product app; open `user-data-preview.html` via vite dev,
// `?theme=dark` for the dark scheme, `?variant=empty` for the fresh-machine
// case. Same shim pattern as the other previews: fake the Wails binding, then
// render the real component + App.css.
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import { corelib } from '../../wailsjs/go/models'
import { UserDataSettingsPanel } from '../components/settings/UserDataSettingsPanel'

const dimension = (
    name: string,
    label: string,
    values: string[],
    confidence: number,
    extra: Record<string, unknown> = {},
) => ({
    name,
    label,
    values,
    confidence,
    has_value: true,
    updated_at: '2026-12-12T09:41:00Z',
    ...extra,
})

const richSnapshot = {
    owner_id: 'desktop-user',
    mode: 'on',
    store_path: 'C:\\Users\\me\\.maclaw\\user_model.db',
    exists: true,
    filled: 7,
    expired: 1,
    dimensions: [
        dimension('preferred_languages', '沟通语言', ['中文、English'], 0.92, { user_confirmed: true }),
        dimension('working_hours', '工作时间', ['9:30–19:00，深夜少打扰'], 0.78),
        dimension('delivery_preferences', '交付偏好', ['先给结论，再附依据；文档用 PDF'], 0.64),
        dimension('expertise', '领域与专长', ['Go 后端、计算机视觉'], 0.55),
        dimension('tools', '工具偏好', ['VS Code、Terminal'], 0.41, { expired: true }),
        dimension('current_goals', '当前主线', ['MaClaw 桌面端体验打磨'], 0.3),
        dimension('taboos', '雷区', ['不要替我决定发送邮件'], 0.22, { user_confirmed: true }),
        {
            name: 'collaboration_rhythm',
            label: '协作节奏',
            value: '',
            values: [],
            confidence: 0,
            has_value: false,
            cleared: false,
        },
    ],
    hub_status: 'synced',
}

const emptySnapshot = {
    owner_id: 'desktop-user',
    mode: 'shadow',
    store_path: '',
    exists: false,
    filled: 0,
    expired: 0,
    dimensions: [],
}

const syncErrorSnapshot = {
    ...richSnapshot,
    hub_status: 'error',
    hub_error: 'hub unreachable (timeout after 10s)',
}

const readErrorSnapshot = {
    ...richSnapshot,
    read_error: 'database is locked',
}

const snapshots: Record<string, unknown> = {
    rich: richSnapshot,
    empty: emptySnapshot,
    syncerror: syncErrorSnapshot,
    readerror: readErrorSnapshot,
}

const variant = new URLSearchParams(window.location.search).get('variant') || 'rich'

const wailsShim = new Proxy(
    {
        UserProfileSnapshot: async () => snapshots[variant] ?? richSnapshot,
        ClearUserProfile: async () => snapshots[variant] ?? richSnapshot,
        SetUserProfileMode: async (mode: string) => ({ ...(snapshots[variant] as Record<string, unknown> ?? richSnapshot), mode }),
        SelectDataDir: async () => '',
        SetDataDir: async () => '',
    },
    { get: (target: Record<string, unknown>, prop: string) => target[prop] ?? (async () => undefined) },
)
;(window as unknown as { go: unknown }).go = { main: { App: wailsShim } }

window.addEventListener('error', (ev) => {
    (window as unknown as { __MACLAW_LAST_ERROR?: string }).__MACLAW_LAST_ERROR = String(ev.message)
})

const isDark = new URLSearchParams(window.location.search).get('theme') === 'dark'

const config = new corelib.AppConfig({ data_dir: 'C:\\Users\\me\\.maclaw' } as any)

const rootEl = document.getElementById('root')!
rootEl.setAttribute('data-ai-theme', isDark ? 'dark' : 'light')

createRoot(rootEl).render(
    // #App carries the theme tokens AND the `data-nav-tab='settings'` marker:
    // the latter turns on the real settings-page forced overrides (page bg,
    // `.settings-panel p` secondary ink, ...) so the preview judges the panel
    // under the same rules the product applies — that layer is where a bare
    // preview hides bugs. Product #App layout rules still do not apply (no
    // settings shell is rendered).
    <div id="App" data-ai-theme={isDark ? 'dark' : 'light'} data-nav-tab="settings">
        <div className="udp-stage">
            <div className="udp-stage-inner">
                <p className="udp-note">
                    设置 → 用户数据 preview · variant={variant} · {isDark ? 'dark' : 'light'}。
                    「相关数据」两行整行可点；「清除画像」是 danger 软色，不再穿主色。
                </p>
                <UserDataSettingsPanel
                    lang="zh-Hans"
                    config={config}
                    setConfig={() => {}}
                    showToastMessage={(message) => { window.alert(message) }}
                />
            </div>
        </div>
    </div>,
)
