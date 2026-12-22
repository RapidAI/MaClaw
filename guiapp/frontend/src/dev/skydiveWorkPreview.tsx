// Dev-only preview for the Skydive work-card window (boot flag
// __MACLAW_SKYDIVE_WORK__). Never loaded by the product app; open
// `skydive-work-preview.html` via vite dev, `?theme=dark` for the dark
// scheme. Static mirrors of the SkydiveWorkWindow DOM at the REAL window
// rectangle (440x340 DIP, see .skv-win in the html host and
// skydiveWorkCardWidth/Height in guiapp/skydive_work_window.go), because the
// states the microphone path cannot reach in a browser (recognized partial,
// streamed caption) are stand-ins built from the production class names —
// the same pattern as skydiveRailPreview. Each window sits on a plain light
// and dark desk tile so the rim's any-background contract is visible.
import { createRoot } from 'react-dom/client'
import type { ReactNode } from 'react'
import '../style.css'
import '../App.css'
import { SkydiveMark } from '../components/layout/SidebarNavIcons'
import { SkydiveWaveform } from '../components/layout/SkydiveWaveform'

const isDark = new URLSearchParams(window.location.search).get('theme') === 'dark'

const rootEl = document.getElementById('root')!
rootEl.setAttribute('data-ai-theme', isDark ? 'dark' : 'light')

// Plausible speech-level RMS history for the waveform stand-ins.
const speechLevels = [0.02, 0.06, 0.14, 0.22, 0.1, 0.05, 0.03, 0.09, 0.2, 0.28, 0.18, 0.08, 0.04, 0.12, 0.24, 0.16, 0.06, 0.03, 0.01, 0.05, 0.15, 0.26, 0.2, 0.09, 0.04, 0.02, 0.07, 0.18, 0.25, 0.14, 0.06, 0.02]

function workWindow(state: string, chip: string, stage: ReactNode, withHint: boolean) {
    return (
        <div className="skv-win">
            <div className="skydive-work" data-state={state}>
                <div className="skydive-panel skydive-work__card" data-testid="skydive-work-card">
                    <header className="skydive-panel__head">
                        <span className="skydive-panel__mark" aria-hidden="true"><SkydiveMark size={20} /></span>
                        <span className="skydive-panel__name">Skydive</span>
                        <span className="skydive-panel__chip" data-state={state}>{chip}</span>
                    </header>
                    <div className="skydive-panel__stage" data-state={state}>{stage}</div>
                    {withHint && (
                        <p className="skydive-work__hint" data-testid="skydive-work-hint">
                            说「停止」或按 Ctrl+Shift+M 停止
                        </p>
                    )}
                </div>
            </div>
        </div>
    )
}

// Arming: spinner row only, no hint (the hint appears with the live states).
function armingWindow() {
    return workWindow('arming', '开启中…', (
        <div className="skydive-panel__loading">
            <span className="skydive-panel__spinner" aria-hidden="true" />
            正在准备语音识别和窗口观察，马上就好。
        </div>
    ), false)
}

// Listening: the heard sentence is the hero.
function listeningWindow() {
    return workWindow('on', '聆听中', (
        <>
            <SkydiveWaveform levels={speechLevels} />
            <p className="skydive-panel__partial" data-testid="skydive-work-partial" data-state="on">
                <span className="skydive-panel__partial-label">你说的：</span>
                把这份表格另存到桌面
            </p>
        </>
    ), true)
}

// The tallest state: two transcript rows AND a two-line caption strip. The
// window height constant must clear this one.
function listeningWithCaptionWindow() {
    return workWindow('on', '聆听中', (
        <>
            <SkydiveWaveform levels={speechLevels} />
            <p className="skydive-panel__partial" data-state="on">
                <span className="skydive-panel__partial-label">你说的：</span>
                打开文件菜单里的导出选项，选择 PDF 格式，把整份报表连同附表一起保存到桌面
            </p>
            <p className="skydive-panel__caption" data-testid="skydive-work-caption">
                正在点击工具栏的「导出」按钮，接下来在格式列表里选择 PDF，然后确认保存路径
            </p>
        </>
    ), true)
}

// Acting: the static guidance steps down, the streamed caption is the hero.
function actingWindow() {
    return workWindow('acting', '执行中', (
        <>
            <SkydiveWaveform levels={speechLevels.slice(6)} />
            <p className="skydive-panel__partial" data-state="acting">
                正在按你刚才说的指令操作前台窗口，完成后自动回到聆听。
            </p>
            <p className="skydive-panel__caption" data-testid="skydive-work-caption">
                正在点击工具栏的「另存为」按钮，等待保存对话框弹出
            </p>
        </>
    ), true)
}

// G5 mini-bar mirrors (380x64, .skv-win--mini): the compact fold keeps ONE
// live line under the status rail. Static DOM mirrors of the SkydiveWorkWindow
// compact branch — same production class names.
function miniWindow(state: string, chip: string, opts: { text: string; tone?: 'confirm' | 'painting'; hint?: string; confirm?: boolean }) {
    return (
        <div className="skv-win skv-win--mini">
            <div className="skydive-work skydive-work--compact" data-state={state}>
                <div className="skydive-panel skydive-work__card skydive-work__card--compact" data-testid="skydive-work-card-compact">
                    <div className="skydive-work__mini-wave" aria-hidden="true">
                        <SkydiveWaveform levels={speechLevels} bars={16} />
                    </div>
                    <div className="skydive-work__mini-body">
                        <div className="skydive-work__mini-rail">
                            <span className="skydive-panel__chip" data-state={state} data-confirm={opts.confirm ? 'true' : undefined}>{chip}</span>
                            <span className="skydive-work__compact-hint">{opts.hint ?? '说「停止」 · Ctrl+Shift+M'}</span>
                        </div>
                        <p className="skydive-work__mini-text" data-tone={opts.tone ?? 'normal'}>{opts.text}</p>
                    </div>
                </div>
            </div>
        </div>
    )
}

const miniListening = () => miniWindow('on', '聆听中', {
    text: '把这份表格另存到桌面，然后告诉我保存到了哪里',
})
const miniActing = () => miniWindow('acting', '执行中', {
    text: '正在点击工具栏的「另存为」按钮，等待保存对话框弹出',
})
const miniConfirm = () => miniWindow('on', '待确认 7s', {
    text: '按 enter 键 · 说「确认」或「算了」取消',
    tone: 'confirm',
    confirm: true,
})

const root = createRoot(rootEl)
root.render(
    // #App is only the theme-token carrier here; product #App layout rules do
    // not apply to the preview stage.
    <div id="App" data-ai-theme={isDark ? 'dark' : 'light'}>
        <div className="skv-stage">
            <p className="skv-note">
                Skydive 工作卡窗口预览{isDark ? '（暗色主题）' : ''}。每格都是真实窗口矩形
                （完整卡 440×340，迷你条 380×64，均见 skydive_work_window.go 的常量），
                上面垫了亮、暗两种桌面，用来验证边框在任意背景上都读得出来。
                最高的状态是「聆听中 + 双行识别 + 双行动作条」，窗口高度必须容得下它。
            </p>
            <div className="skv-row">
                <div className="skv-desk skv-desk--sheet">
                    <div className="skv-row">
                        {listeningWindow()}
                        {listeningWithCaptionWindow()}
                    </div>
                    <div className="skv-row">
                        {actingWindow()}
                        {armingWindow()}
                    </div>
                </div>
            </div>
            <div className="skv-row">
                <div className="skv-desk skv-desk--terminal">
                    <div className="skv-row">
                        {listeningWithCaptionWindow()}
                        {actingWindow()}
                    </div>
                </div>
            </div>
            <div className="skv-row">
                <div className="skv-desk skv-desk--sheet">
                    <div className="skv-row">
                        {miniListening()}
                        {miniActing()}
                        {miniConfirm()}
                    </div>
                </div>
            </div>
            <div className="skv-row">
                <div className="skv-desk skv-desk--terminal">
                    <div className="skv-row">
                        {miniListening()}
                        {miniConfirm()}
                    </div>
                </div>
            </div>
            <p className="skv-caption">静态镜像仅复用生产类名；交互态请看 skydive-rail-preview.html。</p>
        </div>
    </div>,
)
