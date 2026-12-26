import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { useModalFocusTrap } from '../../hooks/useModalFocusTrap';
import { localizeText } from '../../i18n';
import {
    GetTTSEnabled,
    GetTTSVoiceID,
    LoadConfig,
    PatchConfigFields,
    PreviewBotNotifySound,
    SetTTSEnabled,
    SetTTSVoiceID,
    SynthesizeTTSPreview,
} from '../../../wailsjs/go/main/App';
import { ttsVoiceOptions } from '../../constants/ttsVoices';
import { applyBotBusyMotion } from './botBusyMotion';
import {
    botNotifySoundDescription,
    botNotifySoundLabel,
    botNotifySoundPresetIds,
    normalizeBotNotifySoundPreset,
    type BotNotifySoundPreset,
} from './botNotifySounds';

function words(lang: string) {
    const L = (en: string, zh: string, hant?: string) => localizeText(lang, en, zh, hant);
    return {
        close: L('Close', '关闭', '關閉'),
        loading: L('Loading…', '加载中…', '載入中…'),
        // Voice
        voiceTitle: L('Voice', '语音播报', '語音播報'),
        voiceHint: L(
            'Local Kokoro speech shared with the desktop pet and assistant.',
            '由本地 Kokoro 模型合成，音色与桌宠、助手共用。',
            '由本機 Kokoro 模型合成，音色與桌寵、助手共用。',
        ),
        speak: L('Speak replies aloud', '语音播报总开关', '語音播報總開關'),
        speakHint: L('Master switch for voice playback on this computer.', '这台电脑上所有语音播放的总开关。', '這台電腦上所有語音播放的總開關。'),
        readback: L('Auto-read MBot replies', '自动朗读 MBot 回复', '自動朗讀 MBot 回覆'),
        readbackHint: L('Read new reply text aloud when it lands.', '收到新回复时自动朗读气泡文字。', '收到新回覆時自動朗讀氣泡文字。'),
        voice: L('Voice', '音色', '音色'),
        preview: L('Preview', '试听', '試聽'),
        previewing: L('Generating…', '生成中…', '生成中…'),
        previewLabel: L('Preview text', '试听文本', '試聽文本'),
        previewDefault: L('Hello! Welcome to MaClaw.', '你好，我是 MaClaw。', '你好，我是 MaClaw。'),
        // Notification
        notifyTitle: L('Takeover alert', '接管提醒', '接管提醒'),
        notifyHint: L(
            'Play a sound alongside the tray message when an MBot needs you.',
            'MBot 需要你接管时，除托盘消息外额外播放提醒音。',
            'MBot 需要你接管時，除系統列訊息外額外播放提醒音。',
        ),
        notifyEnabled: L('Alert sound', '提醒音', '提醒音'),
        notifyEnabledHint: L('Off keeps the tray message and drops the sound.', '关掉后保留托盘消息，仅静音。', '關掉後保留系統列訊息，僅靜音。'),
        presetTitle: L('Tone', '提醒音类型', '提醒音類型'),
        // Motion
        motionTitle: L('Motion', '动效', '動效'),
        always: L('Blink while busy', '忙碌时眨眼', '忙碌時眨眼'),
        alwaysHint: L(
            'Keep busy bot eyes blinking even when the system requests reduced motion.',
            '系统开启「减少动画」时，仍保留忙碌 Bot 的眨眼提示。',
            '系統開啟「減少動畫」時，仍保留忙碌 Bot 的眨眼提示。',
        ),
        systemReduced: L('System requests reduced motion — busy bots are still.', '当前系统要求减少动画，忙碌 Bot 保持静止。', '目前系統要求減少動畫，忙碌 Bot 保持靜止。'),
        systemReducedOverridden: L('System requests reduced motion — overridden by this switch.', '系统要求减少动画，已由本开关覆盖保持眨眼。', '系統要求減少動畫，已由本開關覆蓋保持眨眼。'),
        systemNormal: L('System allows normal motion — busy bots blink normally.', '系统未开启减少动画，忙碌 Bot 正常眨眼。', '系統未開啟減少動畫，忙碌 Bot 正常眨眼。'),
    };
}

type Props = {
    heading: string;
    tabs?: ReactNode;
    lang: string;
    onClose: () => void;
};

/**
 * Merged local desktop preferences tab (体验与提醒): combines the former
 * sparse Voice (3 controls), Notification (2 controls), and Motion (1 switch)
 * tabs into a single compact, scannable panel backed by desktop config.
 */
export function BotExperienceSettingsDialog({ heading, tabs, lang, onClose }: Props) {
    const w = words(lang);
    const titleId = useId();
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const previewAudioRef = useRef<HTMLAudioElement | null>(null);
    const mountedRef = useRef(true);

    const [loading, setLoading] = useState(true);
    const [notice, setNotice] = useState('');
    const [busy, setBusy] = useState(false);

    // Voice
    const [voiceEnabled, setVoiceEnabled] = useState(false);
    const [readback, setReadback] = useState(false);
    const [voiceID, setVoiceID] = useState('');
    const [previewText, setPreviewText] = useState('');
    const [previewing, setPreviewing] = useState(false);

    // Notification
    const [notifyEnabled, setNotifyEnabled] = useState(true);
    const [preset, setPreset] = useState<BotNotifySoundPreset>('chime');

    // Motion
    const [motionAlways, setMotionAlways] = useState(false);
    const [systemReduced, setSystemReduced] = useState(false);

    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose, { enabled: !busy });
    const { onKeyDown } = useModalFocusTrap(dialogRef, { onEscape: () => { if (!busy) onClose(); } });

    useEffect(() => {
        let live = true;
        mountedRef.current = true;
        setPreviewText(w.previewDefault);
        Promise.all([GetTTSEnabled(), GetTTSVoiceID(), LoadConfig()])
            .then(([ttsOn, id, cfg]) => {
                if (!live) return;
                setVoiceEnabled(!!ttsOn);
                setVoiceID(String(id || ''));
                setReadback(!!cfg?.bot_voice_readback_enabled);
                setNotifyEnabled(cfg?.bot_notify_sound_enabled !== false);
                setPreset(normalizeBotNotifySoundPreset(cfg?.bot_notify_sound_preset));
                const always = !!cfg?.bot_busy_motion_always;
                setMotionAlways(always);
                applyBotBusyMotion(always);
            })
            .catch((error: unknown) => {
                if (live) setNotice(error instanceof Error ? error.message : String(error));
            })
            .finally(() => { if (live) setLoading(false); });
        return () => {
            live = false;
            mountedRef.current = false;
            previewAudioRef.current?.pause();
            previewAudioRef.current = null;
        };
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);

    useEffect(() => {
        if (typeof window.matchMedia !== 'function') return undefined;
        const query = window.matchMedia('(prefers-reduced-motion: reduce)');
        const sync = () => setSystemReduced(query.matches);
        sync();
        query.addEventListener?.('change', sync);
        return () => query.removeEventListener?.('change', sync);
    }, []);

    const fail = (error: unknown) => setNotice(error instanceof Error ? error.message : String(error));

    const runAction = async (work: () => Promise<unknown>, rollback?: () => void) => {
        setNotice('');
        setBusy(true);
        try {
            await work();
        } catch (error) {
            rollback?.();
            fail(error);
        } finally {
            setBusy(false);
        }
    };

    const toggleSpeak = (next: boolean) => {
        const prev = voiceEnabled;
        setVoiceEnabled(next);
        void runAction(() => SetTTSEnabled(next), () => setVoiceEnabled(prev));
    };

    const toggleReadback = (next: boolean) => {
        const prev = readback;
        setReadback(next);
        void runAction(
            () => PatchConfigFields({ bot_voice_readback_enabled: next }),
            () => setReadback(prev),
        );
    };

    const changeVoice = (next: string) => {
        const prev = voiceID;
        setVoiceID(next);
        void runAction(() => SetTTSVoiceID(next), () => setVoiceID(prev));
    };

    const previewVoice = async () => {
        const text = previewText.trim();
        if (!text || previewing) return;
        setPreviewing(true);
        setNotice('');
        try {
            const source = await SynthesizeTTSPreview(text);
            if (!mountedRef.current) return;
            previewAudioRef.current?.pause();
            const audio = new Audio(source);
            previewAudioRef.current = audio;
            await new Promise<void>((resolve) => {
                const finish = () => {
                    audio.onended = null;
                    audio.onerror = null;
                    if (previewAudioRef.current === audio) previewAudioRef.current = null;
                    resolve();
                };
                audio.onended = finish;
                audio.onerror = finish;
                void audio.play().catch(() => finish());
            });
        } catch (error) {
            if (mountedRef.current) fail(error);
        } finally {
            if (mountedRef.current) setPreviewing(false);
        }
    };

    const toggleNotifyEnabled = (next: boolean) => {
        const prev = notifyEnabled;
        setNotifyEnabled(next);
        void runAction(
            () => PatchConfigFields({ bot_notify_sound_enabled: next }),
            () => setNotifyEnabled(prev),
        );
    };

    const choosePreset = (next: BotNotifySoundPreset) => {
        const prev = preset;
        setPreset(next);
        void runAction(
            async () => {
                await PatchConfigFields({ bot_notify_sound_preset: next });
                await PreviewBotNotifySound(next);
            },
            () => setPreset(prev),
        );
    };

    const toggleMotionAlways = (next: boolean) => {
        const prev = motionAlways;
        setMotionAlways(next);
        applyBotBusyMotion(next);
        void runAction(
            () => PatchConfigFields({ bot_busy_motion_always: next }),
            () => {
                setMotionAlways(prev);
                applyBotBusyMotion(prev);
            },
        );
    };

    const systemHint = systemReduced
        ? (motionAlways ? w.systemReducedOverridden : w.systemReduced)
        : w.systemNormal;

    return (
        <div className="modal-backdrop custom-dialog-backdrop bot-llm-dialog-backdrop" {...backdropProps} onKeyDown={onKeyDown}>
            <div className="modal-content custom-dialog bot-llm-dialog" ref={dialogRef} role="dialog" aria-modal="true" aria-labelledby={titleId} data-testid="bot-experience-dialog" tabIndex={-1} {...dialogProps}>
                <div className="bot-llm-dialog__head">
                    <div className="modal-header custom-dialog__header">
                        <div className="custom-dialog__heading">
                            <h3 id={titleId} className="custom-dialog__title">{heading}</h3>
                        </div>
                        <button type="button" className="btn-close custom-dialog__close" aria-label={w.close} disabled={busy} onClick={onClose}>
                            <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true"><path d="M3.2 3.2 10.8 10.8M10.8 3.2 3.2 10.8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" /></svg>
                        </button>
                    </div>
                    {tabs}
                </div>
                <div className="modal-body custom-dialog__body bot-exp-body">
                    {loading ? <p className="bot-llm-dialog__subhint" data-testid="bot-experience-loading">{w.loading}</p> : (
                        <>
                            <section className="bot-exp-section" aria-label={w.voiceTitle}>
                                <div className="bot-exp-section__head">
                                    <h4 className="bot-llm-dialog__section">{w.voiceTitle}</h4>
                                    <p className="bot-exp-section__hint">{w.voiceHint}</p>
                                </div>
                                <div className="bot-exp-grid">
                                    <div className="bot-setting-row">
                                        <div className="bot-setting-row__text">
                                            <span className="bot-setting-row__title">{w.speak}</span>
                                            <p className="bot-setting-row__hint">{w.speakHint}</p>
                                        </div>
                                        <label className="bot-switch">
                                            <input type="checkbox" checked={voiceEnabled} disabled={busy} data-testid="bot-voice-enabled" onChange={e => toggleSpeak(e.target.checked)} />
                                            <span className="bot-switch__track" aria-hidden="true" />
                                        </label>
                                    </div>
                                    <div className="bot-setting-row">
                                        <div className="bot-setting-row__text">
                                            <span className="bot-setting-row__title">{w.readback}</span>
                                            <p className="bot-setting-row__hint">{w.readbackHint}</p>
                                        </div>
                                        <label className="bot-switch">
                                            <input type="checkbox" checked={readback} disabled={busy} data-testid="bot-voice-readback" onChange={e => toggleReadback(e.target.checked)} />
                                            <span className="bot-switch__track" aria-hidden="true" />
                                        </label>
                                    </div>
                                </div>
                                <div className="bot-exp-inline-fields">
                                    <label className="bot-local-dialog__field bot-local-dialog__field--block">
                                        <span>{w.voice}</span>
                                        <select className="form-input" value={voiceID} disabled={busy} data-testid="bot-voice-select" onChange={e => changeVoice(e.target.value)}>
                                            {ttsVoiceOptions.map(option => (
                                                <option key={option.id} value={option.id}>{lang.startsWith('zh') ? `${option.label} - ${option.zh}` : option.label}</option>
                                            ))}
                                        </select>
                                    </label>
                                    <div className="bot-local-dialog__field bot-local-dialog__field--block">
                                        <span>{w.previewLabel}</span>
                                        <div className="bot-voice__preview-row">
                                            <input className="form-input" value={previewText} maxLength={200} disabled={busy} data-testid="bot-voice-preview-text" aria-label={w.previewLabel} onChange={e => setPreviewText(e.target.value)} />
                                            <button type="button" className="btn-secondary" data-testid="bot-voice-preview" disabled={busy || previewing || !previewText.trim()} onClick={() => { void previewVoice(); }}>
                                                {previewing ? w.previewing : w.preview}
                                            </button>
                                        </div>
                                    </div>
                                </div>
                            </section>

                            <section className="bot-exp-section" aria-label={w.notifyTitle}>
                                <div className="bot-exp-section__head">
                                    <h4 className="bot-llm-dialog__section">{w.notifyTitle}</h4>
                                    <p className="bot-exp-section__hint">{w.notifyHint}</p>
                                </div>
                                <div className="bot-setting-row">
                                    <div className="bot-setting-row__text">
                                        <span className="bot-setting-row__title">{w.notifyEnabled}</span>
                                        <p className="bot-setting-row__hint">{w.notifyEnabledHint}</p>
                                    </div>
                                    <label className="bot-switch">
                                        <input type="checkbox" checked={notifyEnabled} disabled={busy} data-testid="bot-notify-enabled" onChange={e => toggleNotifyEnabled(e.target.checked)} />
                                        <span className="bot-switch__track" aria-hidden="true" />
                                    </label>
                                </div>
                                <div className="bot-notify-sound-grid bot-exp-tones" role="radiogroup" aria-label={w.presetTitle}>
                                    {botNotifySoundPresetIds.map(id => (
                                        <button
                                            key={id}
                                            type="button"
                                            role="radio"
                                            aria-checked={preset === id}
                                            disabled={busy}
                                            className={`bot-notify-sound-option ${preset === id ? 'active' : ''}`}
                                            data-testid={`bot-notify-sound-${id}`}
                                            onClick={() => choosePreset(id)}
                                        >
                                            <strong>{botNotifySoundLabel(lang, id)}</strong>
                                            <span>{botNotifySoundDescription(lang, id)}</span>
                                        </button>
                                    ))}
                                </div>
                            </section>

                            <section className="bot-exp-section" aria-label={w.motionTitle}>
                                <div className="bot-exp-section__head">
                                    <h4 className="bot-llm-dialog__section">{w.motionTitle}</h4>
                                    <p className="bot-exp-section__hint" data-testid="bot-motion-system-state">{systemHint}</p>
                                </div>
                                <div className="bot-setting-row">
                                    <div className="bot-setting-row__text">
                                        <span className="bot-setting-row__title">{w.always}</span>
                                        <p className="bot-setting-row__hint">{w.alwaysHint}</p>
                                    </div>
                                    <label className="bot-switch">
                                        <input type="checkbox" checked={motionAlways} disabled={busy} data-testid="bot-motion-always" onChange={e => toggleMotionAlways(e.target.checked)} />
                                        <span className="bot-switch__track" aria-hidden="true" />
                                    </label>
                                </div>
                            </section>
                        </>
                    )}
                    {notice ? <p className="bot-llm-dialog__notice" role="status" data-testid="bot-experience-notice">{notice}</p> : null}
                </div>
                <div className="modal-footer custom-dialog__footer">
                    <button type="button" className="btn-primary" onClick={onClose} disabled={busy}>{w.close}</button>
                </div>
            </div>
        </div>
    );
}
