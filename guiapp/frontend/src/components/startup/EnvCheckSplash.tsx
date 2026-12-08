import { useEffect, useId, useLayoutEffect, useRef, useState, type Ref } from 'react';
import introUrl from '../../assets/intro/maclaw-open.mp4';
import { MaClawGuiMark } from './MaClawGuiMark';
import {
    BOOT_INTRO_ELEMENT_ID,
    BOOT_SPLASH_ID,
    loopIntroVideo,
    playIntroVideo,
    rememberedBootIntro,
    stopIntroVideo,
    unmuteIntroVideo,
} from './hideBootSplash';
import {
    ENV_RUNTIME_ORDER,
    EnvRuntimeIcon,
    envRuntimeLabelKeys,
    resolveRuntimeProgress,
} from './EnvCheckIcons';

const RUNTIME_STATE_KEY = {
    done: 'envCheckRuntimeDone',
    active: 'envCheckRuntimeActive',
    pending: 'envCheckRuntimePending',
    skipped: 'envCheckRuntimeSkipped',
} as const;

/**
 * The Go env check reports progress as English log lines, and the raw line
 * stays available in the detail log. The headline status shows the UI
 * language instead. Unknown lines (install errors, unexpected output) pass
 * through untranslated: they are diagnostics, and a wrong translation is
 * worse than the original — those failures open the detail log anyway.
 */
export function localizedEnvStatus(logs: string[], t: (key: string) => string): string {
    const last = logs[logs.length - 1];
    if (!last) return t('envCheckPreparingStatus');
    const line = last.toLowerCase();
    const phase = (re: RegExp, key: string): string | null => (re.test(line) ? t(key) : null);
    return (
        phase(/\[1\/4\] checking visual c\+\+ redistributable/, 'envCheckPhaseVcRedist') ??
        phase(/\[2\/4\] checking node\.js/, 'envCheckPhaseNode') ??
        phase(/\[3\/4\] checking git/, 'envCheckPhaseGit') ??
        phase(/\[4\/4\] checking python/, 'envCheckPhasePython') ??
        phase(/base environment check complete|环境检查完成|環境檢查完成/, 'envCheckPhaseBaseDone') ??
        phase(/background tool check\/update complete/, 'envCheckPhaseToolsDone') ??
        phase(/skipping base environment check/, 'envCheckPhaseVerified') ??
        phase(/\binstalling\b|\bdownloading\b/, 'envCheckPhaseInstalling') ??
        last
    );
}

export type EnvCheckSplashProps = {
    themeMode: string;
    darkSchemeId?: string;
    lightSchemeId?: string;
    nativeRounded: boolean;
    useCSSWindowCorners: boolean;
    isLegacyWindowsFrameless: boolean;
    t: (key: string) => string;
    envLogs: string[];
    showLogs: boolean;
    isManualCheck: boolean;
    logEndRef: Ref<HTMLTextAreaElement>;
    onToggleLogs: () => void;
    onDismiss: () => void;
    onQuit: () => void;
};

export function EnvCheckSplash({
    themeMode,
    darkSchemeId,
    lightSchemeId,
    nativeRounded,
    useCSSWindowCorners,
    isLegacyWindowsFrameless,
    t,
    envLogs,
    showLogs,
    isManualCheck,
    logEndRef,
    onToggleLogs,
    onDismiss,
    onQuit,
}: EnvCheckSplashProps) {
    const [confirmQuit, setConfirmQuit] = useState(false);
    const [introFailed, setIntroFailed] = useState(false);
    const introRef = useRef<HTMLVideoElement>(null);
    const cancelQuitRef = useRef<HTMLButtonElement>(null);
    const quitDialogRef = useRef<HTMLDivElement>(null);
    const contentRef = useRef<HTMLDivElement>(null);
    const titleId = useId();
    const quitTitleId = useId();
    const quitMessageId = useId();
    const status = localizedEnvStatus(envLogs, t);
    const { active: activeRuntime, done: doneRuntimes, skipped: skippedRuntimes, percent } = resolveRuntimeProgress(envLogs);

    useLayoutEffect(() => {
        const video = introRef.current;
        if (!video) return;
        const boot = document.getElementById(BOOT_INTRO_ELEMENT_ID);
        const splash = document.getElementById(BOOT_SPLASH_ID);
        // The static splash owns the picture until it hands the clock over;
        // starting here as well would show the same frame twice.
        if (!(boot instanceof HTMLVideoElement && splash?.contains(boot))) {
            playIntroVideo(video, rememberedBootIntro());
        }
        // The brand video loops until this screen goes away. Leaving the
        // element behind would keep the clip playing behind the workbench.
        return () => stopIntroVideo(video);
    }, []);

    useEffect(() => {
        contentRef.current?.toggleAttribute('inert', confirmQuit);
    }, [confirmQuit]);

    useEffect(() => {
        if (!confirmQuit) return;
        const previous = document.activeElement instanceof HTMLElement ? document.activeElement : null;
        cancelQuitRef.current?.focus();
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key === 'Escape') {
                event.preventDefault();
                setConfirmQuit(false);
                return;
            }
            if (event.key !== 'Tab') return;
            const buttons = quitDialogRef.current?.querySelectorAll('button');
            if (!buttons || buttons.length === 0) return;
            const first = buttons[0];
            const last = buttons[buttons.length - 1];
            if (!(first instanceof HTMLElement) || !(last instanceof HTMLElement)) return;
            if (event.shiftKey && document.activeElement === first) {
                event.preventDefault();
                last.focus();
            } else if (!event.shiftKey && document.activeElement === last) {
                event.preventDefault();
                first.focus();
            }
        };
        window.addEventListener('keydown', onKeyDown, true);
        return () => {
            window.removeEventListener('keydown', onKeyDown, true);
            previous?.focus();
        };
    }, [confirmQuit]);

    const toggleLogs = () => {
        setConfirmQuit(false);
        onToggleLogs();
    };

    return (
        <div
            data-ai-theme={themeMode}
            data-ai-dark-scheme={themeMode === 'dark' ? darkSchemeId : undefined}
            data-ai-light-scheme={themeMode === 'light' ? lightSchemeId : undefined}
            data-native-rounded={nativeRounded ? 'true' : undefined}
            data-css-window-corners={useCSSWindowCorners ? 'true' : 'false'}
            data-windows-legacy-frameless={isLegacyWindowsFrameless ? 'true' : undefined}
            className="app-loading-shell"
            aria-busy="true"
        >
            <div className="app-loading-drag-zone" data-window-drag />
            <div className="app-loading-backdrop" aria-hidden="true" />
            <div className={`app-loading-card${showLogs ? ' app-loading-card--logs' : ''}${confirmQuit ? ' app-loading-card--quit' : ''}`}>
                <div
                    ref={contentRef}
                    className="app-loading-content"
                    aria-hidden={confirmQuit || undefined}
                >
                    <div className="app-loading-hero">
                        <div
                            className="app-loading-mascot"
                            data-intro-failed={introFailed ? 'true' : undefined}
                        >
                            {introFailed ? (
                                // The clip cannot be decoded here: fall back
                                // to the mark so the screen is never empty.
                                <MaClawGuiMark className="app-loading-mascot__mark" title="MaClaw" />
                            ) : (
                                <video
                                    ref={introRef}
                                    className="app-loading-mascot__mark"
                                    src={introUrl}
                                    playsInline
                                    preload="auto"
                                    aria-label="MaClaw"
                                    onError={(event) => {
                                        stopIntroVideo(event.currentTarget);
                                        setIntroFailed(true);
                                    }}
                                    onEnded={(event) => { loopIntroVideo(event.currentTarget); }}
                                    onClick={(event) => { unmuteIntroVideo(event.currentTarget); }}
                                />
                            )}
                        </div>
                    </div>
                    {showLogs ? (
                        <textarea
                            ref={logEndRef}
                            readOnly
                            value={envLogs.join('\n')}
                            className="app-loading-log"
                            aria-label={t('envCheckLogLabel')}
                        />
                    ) : null}
                    <div className="app-loading-copy">
                        <div className="app-loading-heading">
                            <h1 id={titleId} className="app-loading-title">{t('envCheckTitle')}</h1>
                            <span className="app-loading-percent" aria-hidden="true">{percent}%</span>
                        </div>
                        <div className="app-loading-prepare">
                            <div
                                className="app-loading-progress"
                                role="progressbar"
                                aria-valuemin={0}
                                aria-valuemax={100}
                                aria-valuenow={percent}
                                aria-valuetext={status}
                                aria-labelledby={titleId}
                            >
                                <div className="app-loading-progress__bar" style={{ width: `${percent}%` }} />
                            </div>
                            <div className="app-loading-status" role="status" aria-live="polite" title={status}>
                                {status}
                            </div>
                        </div>
                        <ul
                            className="app-loading-runtimes"
                            hidden={showLogs}
                            aria-label={t('envCheckRuntimesLabel')}
                        >
                            {ENV_RUNTIME_ORDER.map((id) => {
                                const labels = envRuntimeLabelKeys(id);
                                const active = activeRuntime === id;
                                const done = doneRuntimes.has(id);
                                const skipped = skippedRuntimes.has(id);
                                const state = done ? 'done' : skipped ? 'skipped' : active ? 'active' : 'pending';
                                return (
                                    <li
                                        key={id}
                                        className={`app-loading-runtime app-loading-runtime--${id}${active ? ' is-active' : ''}${done ? ' is-done' : ''}${skipped ? ' is-skipped' : ''}`}
                                        aria-current={active ? 'step' : undefined}
                                    >
                                        <EnvRuntimeIcon id={id} className="app-loading-runtime__icon" />
                                        <span className="app-loading-runtime__title">{t(labels.title)}</span>
                                        <span className={`app-loading-runtime__state app-loading-runtime__state--${state}`}>
                                            {t(RUNTIME_STATE_KEY[state])}
                                        </span>
                                    </li>
                                );
                            })}
                        </ul>
                        <div className="app-loading-actions">
                            <button type="button" onClick={toggleLogs} className="app-loading-link">
                                {showLogs ? t('envCheckHideDetails') : t('envCheckShowDetails')}
                            </button>
                            {showLogs && (
                                isManualCheck ? (
                                    <button
                                        type="button"
                                        onClick={onDismiss}
                                        className="btn-hide app-loading-action app-loading-action--primary"
                                    >
                                        {t('envCheckDismiss')}
                                    </button>
                                ) : (
                                    <button
                                        type="button"
                                        onClick={() => setConfirmQuit(true)}
                                        className="btn-hide app-loading-action app-loading-action--danger"
                                    >
                                        {t('envCheckQuit')}
                                    </button>
                                )
                            )}
                        </div>
                    </div>
                </div>
                {confirmQuit ? (
                    <div
                        ref={quitDialogRef}
                        className="app-loading-quit"
                        role="alertdialog"
                        aria-modal="true"
                        aria-labelledby={quitTitleId}
                        aria-describedby={quitMessageId}
                    >
                        <p id={quitTitleId} className="app-loading-quit__title">{t('envCheckExitWarningTitle')}</p>
                        <p id={quitMessageId} className="app-loading-quit__message">{t('envCheckExitWarningMessage')}</p>
                        <div className="app-loading-actions">
                            <button
                                ref={cancelQuitRef}
                                type="button"
                                onClick={() => setConfirmQuit(false)}
                                className="btn-hide app-loading-action app-loading-action--primary"
                            >
                                {t('envCheckExitCancel')}
                            </button>
                            <button type="button" onClick={onQuit} className="btn-hide app-loading-action app-loading-action--danger">
                                {t('envCheckExitConfirm')}
                            </button>
                        </div>
                    </div>
                ) : null}
            </div>
        </div>
    );
}
