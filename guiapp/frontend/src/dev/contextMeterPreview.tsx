// Dev-only preview for the context-window meter row (上下文 / TPS 读数).
// Never loaded by the product app; open `context-meter-preview.html` via vite
// dev, `?theme=dark` for the dark scheme. Same shim pattern as the other
// previews: render the real component + App.css, no Wails bindings needed
// (the meter is display-only).
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import '../components/ai/ensureAIAssistantPanelStyles'
import { lightTheme } from '../components/ai/aiAssistantPanelTheme'
import { ContextWindowMeter } from '../components/ai/ContextWindowMeter'
import type { ContextWindowBreakdown } from '../components/ai/useContextWindowUsage'

const isDark = new URLSearchParams(window.location.search).get('theme') === 'dark'

const rootEl = document.getElementById('root')!
rootEl.setAttribute('data-ai-theme', isDark ? 'dark' : 'light')

// The meter colors ride --theme-* tokens; the theme object itself only feeds
// the row's muted ink, exactly like the product passes t.promptColor.
const mutedColor = lightTheme.promptColor

const breakdown: ContextWindowBreakdown = {
    systemPrompt: 1200,
    messages: 15800,
    toolsBuiltin: 2400,
    toolsMCP: 900,
    toolsSkill: 400,
}

const root = createRoot(rootEl)
root.render(
    // #App is only the theme-token carrier here; product #App layout rules do
    // not apply to the preview stage.
    <div id="App" data-ai-theme={isDark ? 'dark' : 'light'}>
        <div className="cmp-page">
            <p className="cmp-note">
                上下文容量条 + 实时 TPS 读数的样式预览。悬停最后一行可打开「上下文容量」卡片（含生成速度行）。
                {isDark ? '（暗色主题）' : ''}
            </p>
            <div className="cmp-composer">
                <span className="cmp-label">空闲（无容量卡数据）</span>
                <ContextWindowMeter lang="zh-Hans" usedTokens={27500} maxTokens={320000} mutedColor={mutedColor} />
                <span className="cmp-label">流式生成：TPS 读数 + 脉冲点</span>
                <ContextWindowMeter lang="zh-Hans" usedTokens={27500} maxTokens={320000} mutedColor={mutedColor} tokensPerSecond={42.4} />
                <span className="cmp-label">工具执行中：速度保持但变暗（圆点停跳）</span>
                <ContextWindowMeter lang="zh-Hans" usedTokens={27500} maxTokens={320000} mutedColor={mutedColor} tokensPerSecond={42.4} tpsLive={false} />
                <span className="cmp-label">慢模型：一位小数</span>
                <ContextWindowMeter lang="zh-Hans" usedTokens={27500} maxTokens={320000} mutedColor={mutedColor} tokensPerSecond={3.5} />
                <span className="cmp-label">待发送估算（≈ 标记）</span>
                <ContextWindowMeter lang="zh-Hans" usedTokens={29200} maxTokens={320000} mutedColor={mutedColor} estimated tokensPerSecond={38} />
                <span className="cmp-label">高占用：徽章与进度条转警示色</span>
                <ContextWindowMeter lang="zh-Hans" usedTokens={288000} maxTokens={320000} mutedColor={mutedColor} tokensPerSecond={21} />
                <span className="cmp-label">悬停打开容量卡（含明细与实时速度）</span>
                <ContextWindowMeter
                    lang="zh-Hans"
                    usedTokens={27500}
                    maxTokens={320000}
                    mutedColor={mutedColor}
                    breakdown={breakdown}
                    cacheHitRate={0.934}
                    tokensPerSecond={42.4}
                />
                <span className="cmp-label">刚完成的命令：耗时 + 输入 / 输出 / 总 token（在上下文读数左侧）</span>
                <ContextWindowMeter
                    lang="zh-Hans"
                    usedTokens={33200}
                    maxTokens={102400}
                    mutedColor={mutedColor}
                    breakdown={breakdown}
                    cacheHitRate={0.934}
                    lastTurnUsage={{ durationMs: 12400, inputTokens: 33200, outputTokens: 1800, totalTokens: 35000, completedAt: 0 }}
                />
                <span className="cmp-label">较长的命令耗时（分钟级）与无实时速度</span>
                <ContextWindowMeter
                    lang="zh-Hans"
                    usedTokens={33200}
                    maxTokens={102400}
                    mutedColor={mutedColor}
                    lastTurnUsage={{ durationMs: 83000, inputTokens: 120400, outputTokens: 3500, totalTokens: 123900, completedAt: 0 }}
                />
            </div>
        </div>
    </div>,
)
