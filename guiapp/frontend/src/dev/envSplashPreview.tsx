// Dev-only preview for the startup environment splash (环境准备中 brand
// stage). Open `env-splash-preview.html` via vite dev: `?phase=node|install|
// done` seeds the Go log stream, `?logs=1` opens the detail log view, and
// `?lang=en` switches the copy. Same pattern as desktopEnvPreview: render the
// real component with the real App.css; the splash takes no Wails bindings.
// The stage is theme-independent navy, so the theme param is not needed.
import { useRef, useState } from 'react'
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import { EnvCheckSplash } from '../components/startup/EnvCheckSplash'
import { BootIntroSoundSettingsCard } from '../components/settings/BootIntroSoundSettingsCard'
import { translations } from '../i18n/appTranslations'

const params = new URLSearchParams(window.location.search)
const lang = params.get('lang') === 'en' ? 'en' : 'zh-Hans'
const t = (key: string) => translations[lang][key] ?? translations.en[key] ?? key

const phase = params.get('phase') ?? ''
const phaseLogs: string[] =
    phase === 'node'
        ? ['[1/4] Checking Visual C++ Redistributable...', '[2/4] Checking Node.js...']
        : phase === 'install'
            ? ['[2/4] Checking Node.js...', 'Node.js found: v22.11.0', 'Installing Node.js runtime...']
            : phase === 'done'
                ? ['[4/4] Checking Python environment...', '— Base environment check complete.', 'Background tool check/update complete.']
                : []

function EnvSplashPreview() {
    const [showLogs, setShowLogs] = useState(params.get('logs') === '1')
    const [bootSound, setBootSound] = useState(true)
    const logEndRef = useRef<HTMLTextAreaElement>(null)
    if (params.get('view') === 'card') {
        return (
            <div style={{ boxSizing: 'border-box', padding: 24, background: 'var(--theme-page-bg, #f3f5f8)', minHeight: '100%' }}>
                <div style={{ maxWidth: 560 }}>
                    <BootIntroSoundSettingsCard lang={lang} enabled={bootSound} onChanged={setBootSound} />
                </div>
            </div>
        )
    }
    return (
        <EnvCheckSplash
            themeMode="light"
            nativeRounded={true}
            useCSSWindowCorners={false}
            isLegacyWindowsFrameless={false}
            t={t}
            envLogs={phaseLogs}
            showLogs={showLogs}
            isManualCheck={false}
            logEndRef={logEndRef}
            onToggleLogs={() => setShowLogs((prev) => !prev)}
            onDismiss={() => {}}
            onQuit={() => {}}
        />
    )
}

createRoot(document.getElementById('root')!).render(<EnvSplashPreview />)
