// Dev-only preview for the 设置 → IM panel (2026-12-16 redesign).
// Never loaded by the product app; open `im-settings-preview.html` via vite
// dev, `?theme=dark` for the dark scheme, `?tab=thirdparty|qq|telegram|…`
// for a channel. Same shim pattern as the other previews: fake the Wails
// bindings, then render the real component + App.css.
import { useState } from 'react'
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import { corelib } from '../../wailsjs/go/models'
import { IMSettingsPanel } from '../components/settings/IMSettingsPanel'
import type { IMSubTab } from '../components/settings/IMSubTabs'

const wailsShim = new Proxy(
    {
        LoadConfigForUI: async () => defaultConfig,
        RestartThirdPartyGateway: async () => 'connected',
        StopThirdPartyGateway: async () => undefined,
        SetThirdPartyGatewayLocalMode: async () => undefined,
    },
    { get: (target: Record<string, unknown>, prop: string) => target[prop] ?? (async () => undefined) },
)
;(window as unknown as { go: unknown }).go = { main: { App: wailsShim } }

window.addEventListener('error', (ev) => {
    (window as unknown as { __MACLAW_LAST_ERROR?: string }).__MACLAW_LAST_ERROR = String(ev.message)
})

const params = new URLSearchParams(window.location.search)
const isDark = params.get('theme') === 'dark'
const initialTab = (params.get('tab') || 'thirdparty') as IMSubTab

const config = new corelib.AppConfig({
    data_dir: 'C:\\Users\\me\\.maclaw',
    im_progress_nudge_enabled: true,
    thirdparty_gateway_enabled: true,
    thirdparty_gateway_host: '127.0.0.1',
    thirdparty_gateway_port: 18777,
    thirdparty_gateway_token: 'b7b0c4d8e2f14a6c9d3e5f708192a4b6c8d0e2f4a6b8c0d2e4f6a8b0c2d4e6f8',
    thirdparty_gateway_local_mode: false,
} as any)

const rootEl = document.getElementById('root')!
rootEl.setAttribute('data-ai-theme', isDark ? 'dark' : 'light')

const defaultConfig = { ...config } as corelib.AppConfig

const Preview = () => {
    const [configState, setConfigState] = useState<corelib.AppConfig | null>(config)
    const [imSubTab, setImSubTab] = useState<IMSubTab>(initialTab)
    return (
        // #App carries the theme tokens AND the `data-nav-tab='settings'`
        // marker: the latter turns on the real settings-page forced overrides
        // (page bg, `.settings-panel p` secondary ink, ...) so the preview
        // judges the panel under the same rules the product applies.
        <div id="App" data-ai-theme={isDark ? 'dark' : 'light'} data-nav-tab="settings">
            <div className="imp-stage">
                <div className="imp-stage-inner">
                    <p className="imp-note">
                        设置 → IM preview · tab={imSubTab} · {isDark ? 'dark' : 'light'}。
                    </p>
                    <IMSettingsPanel
                        config={configState}
                        setConfig={setConfigState}
                        lang="zh-Hans"
                        imSubTab={imSubTab}
                        setImSubTab={setImSubTab}
                        imAuditPlatform={null}
                        setIMAuditPlatform={() => {}}
                        saveRemoteConfigField={(patch) => {
                            setConfigState((current) => current ? { ...current, ...patch } as corelib.AppConfig : current)
                            return Promise.resolve()
                        }}
                        showToastMessage={(message) => { window.alert(message) }}
                        qqBotStatus="disconnected"
                        setQQBotStatus={() => {}}
                        qqBotLocalMode={true}
                        setQQBotLocalModeState={() => {}}
                        telegramStatus="connected"
                        setTelegramStatus={() => {}}
                        telegramLocalMode={false}
                        setTelegramLocalModeState={() => {}}
                        weixinStatus="connecting"
                        setWeixinStatus={() => {}}
                        weixinLocalMode={true}
                        setWeixinLocalModeState={() => {}}
                        thirdPartyGatewayStatus="disconnected"
                        setThirdPartyGatewayStatus={() => {}}
                        thirdPartyGatewayLocalMode={false}
                        setThirdPartyGatewayLocalModeState={() => {}}
                        showLansenger={true}
                        lansengerStatus="disconnected"
                        setLansengerStatus={() => {}}
                        lansengerLocalMode={true}
                        setLansengerLocalModeState={() => {}}
                        weixinQRCode=""
                        setWeixinQRCode={() => {}}
                        weixinQRLoading={false}
                        setWeixinQRLoading={() => {}}
                        weixinQRWaiting={false}
                        setWeixinQRWaiting={() => {}}
                        weixinQRError=""
                        setWeixinQRError={() => {}}
                        qqBotQRCode=""
                        setQQBotQRCode={() => {}}
                        qqBotQRLoading={false}
                        setQQBotQRLoading={() => {}}
                        qqBotQRWaiting={false}
                        setQQBotQRWaiting={() => {}}
                        qqBotQRError=""
                        setQQBotQRError={() => {}}
                    />
                </div>
            </div>
        </div>
    )
}

createRoot(rootEl).render(<Preview />)
