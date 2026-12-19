// Dev-only preview for the Skydive rail entry and its control panel.
// Never loaded by the product app; open `skydive-rail-preview.html` via vite
// dev, `?theme=dark` for the dark scheme. Same shim pattern as the other
// previews: render the real component + App.css, and the html host provides
// stand-in window.go / window.runtime bindings so arming and stopping run
// for real against preview promises. States the microphone path cannot reach
// in a browser (live waveform data, recognized partial) are shown as static
// stand-ins built from the production class names.
import { createRoot } from 'react-dom/client'
import type { ReactNode } from 'react'
import '../style.css'
import '../App.css'
import { SkydiveRailButton } from '../components/layout/SkydiveRailButton'
import { SkydiveMark } from '../components/layout/SidebarNavIcons'
import { SkydiveWaveform } from '../components/layout/SkydiveWaveform'

const isDark = new URLSearchParams(window.location.search).get('theme') === 'dark'

const rootEl = document.getElementById('root')!
rootEl.setAttribute('data-ai-theme', isDark ? 'dark' : 'light')

// Plausible speech-level RMS history for the static waveform stand-ins.
const speechLevels = [0.02, 0.06, 0.14, 0.22, 0.1, 0.05, 0.03, 0.09, 0.2, 0.28, 0.18, 0.08, 0.04, 0.12, 0.24, 0.16, 0.06, 0.03, 0.01, 0.05, 0.15, 0.26, 0.2, 0.09, 0.04, 0.02, 0.07, 0.18, 0.25, 0.14, 0.06, 0.02]

function panelShell(state: string, chip: string, children: ReactNode) {
    return (
        <div className="skydive-panel" data-state={state} style={{ position: 'static', width: 316, transform: 'none' }}>
            <header className="skydive-panel__head">
                <span className="skydive-panel__mark" aria-hidden="true"><SkydiveMark size={20} /></span>
                <span className="skydive-panel__name">Skydive</span>
                <span className="skydive-panel__chip" data-state={state}>{chip}</span>
            </header>
            {children}
        </div>
    )
}

// Static stand-in for the listening panel: live waveform + recognized
// partial + in-panel error strip.
function staticListeningPanel() {
    return panelShell('on', '聆听中', (
        <>
            <div className="skydive-panel__stage" data-state="on">
                <SkydiveWaveform levels={speechLevels} />
                <p className="skydive-panel__partial" data-testid="skydive-panel-partial" data-state="on">
                    <span className="skydive-panel__partial-label">你说的：</span>
                    打开天气，看看北京今天多少度
                </p>
            </div>
            <div className="skydive-panel__actions">
                <button type="button" className="skydive-panel__btn skydive-panel__btn--stop skydive-panel__btn--block">停止 Skydive</button>
            </div>
            <div role="alert" className="skydive-panel__error">Skydive 没能识别这句话</div>
        </>
    ))
}

function staticActingPanel() {
    return panelShell('acting', '执行中', (
        <>
            <div className="skydive-panel__stage" data-state="acting">
                <SkydiveWaveform levels={speechLevels.slice(6)} />
                <p className="skydive-panel__partial" data-state="acting">正在按你刚才说的指令操作前台窗口，完成后自动回到聆听。</p>
            </div>
            <div className="skydive-panel__actions">
                <button type="button" className="skydive-panel__btn skydive-panel__btn--stop skydive-panel__btn--block">停止 Skydive</button>
            </div>
        </>
    ))
}

// Static idle card: hero mark + feature rows, mirroring the consented off state.
function staticIdlePanel() {
    return panelShell('off', '未开启', (
        <>
            <div className="skydive-panel__stage" data-state="off">
                <div className="skydive-panel__hero">
                    <span className="skydive-panel__hero-mark" aria-hidden="true"><SkydiveMark size={34} /></span>
                    <p className="skydive-panel__hero-tagline">说出指令，Skydive 替你操作当前窗口</p>
                </div>
            </div>
            <ul className="skydive-panel__features">
                <li>说出指令即可，不用打字</li>
                <li>读取前台画面与窗口文本，交给你的模型服务</li>
                <li>密码和付款不会代填</li>
            </ul>
            <div className="skydive-panel__actions">
                <button type="button" className="skydive-panel__btn skydive-panel__btn--primary skydive-panel__btn--block">开启 Skydive</button>
            </div>
            <p className="skydive-panel__foot">画面与窗口文本只发给你配置的模型服务</p>
        </>
    ))
}

// Static armed rail buttons: the dot follows data-state on the button.
function staticRailButton(state: string, active: boolean) {
    return (
        <button
            type="button"
            className={'sidebar-item left-nav-item left-nav-item--skydive' + (active ? ' active' : '')}
            data-state={state}
            style={{ position: 'static' }}
        >
            <span className="sidebar-icon"><span className="bot-nav-icon-badge"><SkydiveMark /></span></span>
            <span className="bot-nav-label">Skydive</span>
        </button>
    )
}

const root = createRoot(rootEl)
root.render(
    // #App is only the theme-token carrier here; product #App layout rules do
    // not apply to the preview stage.
    <div id="App" data-ai-theme={isDark ? 'dark' : 'light'}>
        <div className="skv-stage">
            <aside className="sidebar skv-sidebar">
                <div className="mc-nav-rail" style={{ height: '100%', display: 'flex', flexDirection: 'column', padding: '12px 0' }}>
                    <span className="skv-note" style={{ padding: '0 14px 10px' }}>真实组件：点 Skydive 开面板 → 开启 → 聆听中 → 停止</span>
                    <div style={{ margin: 'auto 0', display: 'flex', flexDirection: 'column', alignItems: 'center', width: '100%' }}>
                        <SkydiveRailButton />
                    </div>
                    <div className="skv-row" style={{ flexDirection: 'column', gap: 4, alignItems: 'center', paddingBottom: 10 }}>
                        {staticRailButton('on', false)}
                        {staticRailButton('acting', true)}
                    </div>
                </div>
            </aside>
            <main className="skv-main">
                <p className="skv-note">
                    Skydive 侧栏入口 + 控制面板样式预览{isDark ? '（暗色主题）' : ''}。
                    左侧是真实组件（绑定为预览桩，可完整走一遍 开启/停止）；右侧是麦克风路径在浏览器里
                    到不了的静态状态：聆听中（波形 + 识别文本 + 面板内错误条）、执行中、未开启卡片。
                </p>
                <div className="skv-row">
                    <section>
                        <h3>聆听中（静态：波形 + 识别文本 + 错误条）</h3>
                        {staticListeningPanel()}
                    </section>
                    <section>
                        <h3>执行中（静态）</h3>
                        {staticActingPanel()}
                    </section>
                    <section>
                        <h3>未开启（静态）</h3>
                        {staticIdlePanel()}
                    </section>
                </div>
            </main>
        </div>
    </div>,
)
