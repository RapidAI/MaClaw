import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { useModalFocusTrap } from '../../hooks/useModalFocusTrap';
import { localizeText } from '../../i18n';
import { LoadConfig, PatchConfigFields, PreviewBotNotifySound } from '../../../wailsjs/go/main/App';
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
        title: L('Notification alert', '通知提醒', '通知提醒'),
        hint: L(
            'When an MBot needs you to take over, it pops a tray message. The alert sound says the same thing out loud, so you hear it from another room.',
            'MBot 需要你接管时，会弹一条托盘消息。提醒音把同一件事响出来，人在另一个房间也能听见。',
            'MBot 需要你接管時，會彈一條托盤訊息。提醒音把同一件事響出來，人在另一個房間也能聽見。',
        ),
        enabled: L('Alert sound', '提醒音', '提醒音'),
        enabledHint: L(
            'Off keeps the tray message and drops the sound.',
            '关掉后照旧弹托盘消息，只是不响。',
            '關掉後照舊彈托盤訊息，只是不響。',
        ),
        presetTitle: L('Sound', '提醒音类型', '提醒音類型'),
        presetHint: L(
            'Click a tone to hear it and save it.',
            '点一下就试听并保存。',
            '點一下就試聽並儲存。',
        ),
        close: L('Close', '关闭', '關閉'),
    };
}

type Props = {
    heading: string;
    tabs?: ReactNode;
    lang: string;
    onClose: () => void;
};

/**
 * The 通知提醒 tab of the MBot管理 Settings dialog.
 *
 * An MBot runs on this computer while the person is somewhere else, so the
 * tray message alone is easy to miss. This tab turns the takeover alert on or
 * off and picks which of the preset tones it uses. The choice is saved on
 * this computer (desktop config), the same place the 动效 tab keeps its
 * switch.
 */
export function BotNotificationSettingsDialog({ heading, tabs, lang, onClose }: Props) {
    const w = words(lang);
    const titleId = useId();
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const [loading, setLoading] = useState(true);
    const [notice, setNotice] = useState('');
    const [busy, setBusy] = useState(false);
    // Absent in the config means on: a user who never opened this tab still
    // hears the alert.
    const [enabled, setEnabled] = useState(true);
    const [preset, setPreset] = useState<BotNotifySoundPreset>('chime');
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose, { enabled: !busy });
    const { onKeyDown } = useModalFocusTrap(dialogRef, { onEscape: () => { if (!busy) onClose(); } });

    useEffect(() => {
        let live = true;
        LoadConfig()
            .then((cfg) => {
                if (!live) return;
                setEnabled(cfg?.bot_notify_sound_enabled !== false);
                setPreset(normalizeBotNotifySoundPreset(cfg?.bot_notify_sound_preset));
            })
            .catch((error: unknown) => {
                if (live) setNotice(error instanceof Error ? error.message : String(error));
            })
            .finally(() => { if (live) setLoading(false); });
        return () => { live = false; };
    }, []);

    const fail = (error: unknown) => setNotice(error instanceof Error ? error.message : String(error));

    const toggleEnabled = async (next: boolean) => {
        const prev = enabled;
        setEnabled(next);
        setNotice('');
        setBusy(true);
        try {
            await PatchConfigFields({ bot_notify_sound_enabled: next });
        } catch (error) {
            setEnabled(prev);
            fail(error);
        } finally {
            setBusy(false);
        }
    };

    // Picking a tone saves it and plays it, so the user hears what they chose
    // without a separate preview button.
    const choosePreset = async (next: BotNotifySoundPreset) => {
        const prev = preset;
        setPreset(next);
        setNotice('');
        setBusy(true);
        try {
            await PatchConfigFields({ bot_notify_sound_preset: next });
            await PreviewBotNotifySound(next);
        } catch (error) {
            setPreset(prev);
            fail(error);
        } finally {
            setBusy(false);
        }
    };

    return (
        <div className="modal-backdrop custom-dialog-backdrop bot-llm-dialog-backdrop" {...backdropProps} onKeyDown={onKeyDown}>
            <div className="modal-content custom-dialog bot-llm-dialog" ref={dialogRef} role="dialog" aria-modal="true" aria-labelledby={titleId} data-testid="bot-notification-dialog" tabIndex={-1} {...dialogProps}>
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
                <div className="modal-body custom-dialog__body">
                    <h4 className="bot-llm-dialog__section">{w.title}</h4>
                    <p className="bot-llm-dialog__hint">{w.hint}</p>
                    {loading ? <p className="bot-llm-dialog__subhint" data-testid="bot-notify-loading">…</p> : (
                        <>
                            <div className="bot-setting-row">
                                <div className="bot-setting-row__text">
                                    <span className="bot-setting-row__title">{w.enabled}</span>
                                    <p className="bot-setting-row__hint">{w.enabledHint}</p>
                                </div>
                                <label className="bot-switch">
                                    <input
                                        type="checkbox"
                                        checked={enabled}
                                        disabled={busy}
                                        data-testid="bot-notify-enabled"
                                        onChange={e => { void toggleEnabled(e.target.checked); }}
                                    />
                                    <span className="bot-switch__track" aria-hidden="true" />
                                </label>
                            </div>
                            <h4 className="bot-llm-dialog__section">{w.presetTitle}</h4>
                            <p className="bot-llm-dialog__hint">{w.presetHint}</p>
                            <div className="bot-notify-sound-grid" role="radiogroup" aria-label={w.presetTitle}>
                                {botNotifySoundPresetIds.map(id => (
                                    <button
                                        key={id}
                                        type="button"
                                        role="radio"
                                        aria-checked={preset === id}
                                        disabled={busy}
                                        className={`bot-notify-sound-option ${preset === id ? 'active' : ''}`}
                                        data-testid={`bot-notify-sound-${id}`}
                                        onClick={() => { void choosePreset(id); }}
                                    >
                                        <strong>{botNotifySoundLabel(lang, id)}</strong>
                                        <span>{botNotifySoundDescription(lang, id)}</span>
                                    </button>
                                ))}
                            </div>
                        </>
                    )}
                    {notice ? <p className="bot-llm-dialog__notice" role="status" data-testid="bot-notify-notice">{notice}</p> : null}
                </div>
                <div className="modal-footer custom-dialog__footer">
                    <button type="button" className="btn-primary" onClick={onClose} disabled={busy}>{w.close}</button>
                </div>
            </div>
        </div>
    );
}
