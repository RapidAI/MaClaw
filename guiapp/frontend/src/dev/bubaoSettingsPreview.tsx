// Dev-only preview for the 布宝 settings tab (设置 → 系统 → 布宝). Never
// loaded by the product app. Open bubao-settings-preview.html via vite dev.
import { createRoot } from 'react-dom/client'
import '../App.css'
import { BubaoSettingsPanel } from '../components/settings/BubaoSettingsPanel'
import { corelib } from '../../wailsjs/go/models'

// ?lang= overrides the preview's interface language (zh default).
const previewLang = new URLSearchParams(window.location.search).get('lang') || 'zh'
// ?theme=dark 走暗色方案：设置页要能读得清。
const previewTheme = new URLSearchParams(window.location.search).get('theme') === 'dark' ? 'dark' : 'light'

function Preview() {
    return (
        <div id="App" data-ai-theme={previewTheme}>
            <div className="settings-content settings-panel">
                <BubaoSettingsPanel
                    config={new corelib.AppConfig({ bubao_retry_limit: 2 } as any)}
                    lang={previewLang}
                    saveRemoteConfigField={() => {}}
                />
            </div>
        </div>
    )
}

const rootEl = document.getElementById('root')
if (rootEl) createRoot(rootEl).render(<Preview />)
