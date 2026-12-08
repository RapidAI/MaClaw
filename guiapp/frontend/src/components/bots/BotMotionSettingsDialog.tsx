import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { useModalFocusTrap } from '../../hooks/useModalFocusTrap';
import { localizeText } from '../../i18n';
import { LoadConfig, PatchConfigFields } from '../../../wailsjs/go/main/App';
import { applyBotBusyMotion } from './botBusyMotion';

function words(lang: string) {
    const L = (en: string, zh: string, hant?: string) => localizeText(lang, en, zh, hant);
    return {
        title: L('Motion', '动效', '動效'),
        hint: L(
            'A working bot blinks its eyes to say "it is busy". Windows can turn animations off ("reduce motion"), and the blink stops with it.',
            'bot 干活时会眨眼睛，用来表示「它在忙」。Windows 可能把动画关掉（减少动画），眨眼睛也就一起停了。',
            'bot 幹活時會眨眼睛，用來表示「它在忙」。Windows 可能把動畫關掉（減少動畫），眨眼睛也就一起停了。'),
        always: L('Blink while busy', '忙碌时眨眼', '忙碌時眨眼'),
        alwaysHint: L(
            'Off: follow the system — with reduced motion on, a working bot stays still. On: working bots keep blinking even when the system asks for reduced motion. Only the eyes are restored; the body sway still follows the system.',
            '关闭：跟随系统——系统开着「减少动画」时，干活的 bot 是静止的。打开：即使系统要求减动效，干活的 bot 也会一直眨眼。只恢复眼睛，身体那套晃动仍跟随系统。',
            '關閉：跟隨系統——系統開著「減少動畫」時，干活的 bot 是靜止的。打開：即使系統要求減動效，干活的 bot 也會一直眨眼。只恢復眼睛，身體那套晃動仍跟隨系統。'),
        systemReduced: L(
            'Windows is asking for reduced motion right now, so busy bots are still.',
            '当前系统要求减少动画，忙碌的 bot 此刻是静止的。',
            '目前系統要求減少動畫，忙碌的 bot 此刻是靜止的。'),
        systemReducedOverridden: L(
            'Windows is asking for reduced motion, but this switch keeps the busy bots blinking.',
            '系统要求减少动画，但这个开关让忙碌的 bot 仍然眨眼。',
            '系統要求減少動畫，但這個開關讓忙碌的 bot 仍然眨眼。'),
        systemNormal: L(
            'Windows is not asking for reduced motion, so busy bots already blink.',
            '系统没有要求减少动画，忙碌的 bot 本来就在眨眼。',
            '系統沒有要求減少動畫，忙碌的 bot 本來就在眨眼。'),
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
 * The 动效 tab of the MBot管理 Settings dialog. The busy bot animation is a
 * CSS rule that only applies when the system does not ask for reduced motion,
 * so this switch is the way to keep that signal on a machine that turned
 * animations off. Saved as desktop config by the backend.
 */
export function BotMotionSettingsDialog({ heading, tabs, lang, onClose }: Props) {
    const w = words(lang);
    const titleId = useId();
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const [loading, setLoading] = useState(true);
    const [notice, setNotice] = useState('');
    const [always, setAlways] = useState(false);
    const [systemReduced, setSystemReduced] = useState(false);
    const [busy, setBusy] = useState(false);
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose, { enabled: !busy });
    const { onKeyDown } = useModalFocusTrap(dialogRef, { onEscape: () => { if (!busy) onClose(); } });

    useEffect(() => {
        let live = true;
        LoadConfig()
            .then((cfg) => {
                if (!live) return;
                const on = !!cfg?.bot_busy_motion_always;
                setAlways(on);
                // The attribute is what the stylesheet reads, so a window that
                // starts with the switch on must carry it before the first
                // busy row paints.
                applyBotBusyMotion(on);
            })
            .catch((error: unknown) => {
                if (live) setNotice(error instanceof Error ? error.message : String(error));
            })
            .finally(() => { if (live) setLoading(false); });
        return () => { live = false; };
    }, []);

    // Windows can flip the system preference while this dialog is open.
    useEffect(() => {
        if (typeof window.matchMedia !== 'function') return undefined;
        const query = window.matchMedia('(prefers-reduced-motion: reduce)');
        const sync = () => setSystemReduced(query.matches);
        sync();
        query.addEventListener?.('change', sync);
        return () => query.removeEventListener?.('change', sync);
    }, []);

    const fail = (error: unknown) => setNotice(error instanceof Error ? error.message : String(error));

    const toggleAlways = async (next: boolean) => {
        const prev = always;
        setAlways(next);
        setNotice('');
        setBusy(true);
        // Apply first so the busy bots react at once; a failed save puts the
        // attribute back where it was.
        applyBotBusyMotion(next);
        try {
            await PatchConfigFields({ bot_busy_motion_always: next });
        } catch (error) {
            setAlways(prev);
            applyBotBusyMotion(prev);
            fail(error);
        } finally {
            setBusy(false);
        }
    };

    const systemHint = systemReduced
        ? (always ? w.systemReducedOverridden : w.systemReduced)
        : w.systemNormal;

    return (
        <div className="modal-backdrop custom-dialog-backdrop bot-llm-dialog-backdrop" {...backdropProps} onKeyDown={onKeyDown}>
            <div className="modal-content custom-dialog bot-llm-dialog" ref={dialogRef} role="dialog" aria-modal="true" aria-labelledby={titleId} data-testid="bot-motion-dialog" tabIndex={-1} {...dialogProps}>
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
                    {loading ? <p className="bot-llm-dialog__subhint" data-testid="bot-motion-loading">…</p> : (
                        <>
                            <div className="bot-setting-row">
                                <div className="bot-setting-row__text">
                                    <span className="bot-setting-row__title">{w.always}</span>
                                    <p className="bot-setting-row__hint">{w.alwaysHint}</p>
                                </div>
                                <label className="bot-switch">
                                    <input type="checkbox" checked={always} disabled={busy} data-testid="bot-motion-always" onChange={e => { void toggleAlways(e.target.checked); }} />
                                    <span className="bot-switch__track" aria-hidden="true" />
                                </label>
                            </div>
                            <p className="bot-llm-dialog__subhint" data-testid="bot-motion-system-state">{systemHint}</p>
                        </>
                    )}
                    {notice ? <p className="bot-llm-dialog__notice" role="status" data-testid="bot-motion-notice">{notice}</p> : null}
                </div>
                <div className="modal-footer custom-dialog__footer">
                    <button type="button" className="btn-primary" onClick={onClose} disabled={busy}>{w.close}</button>
                </div>
            </div>
        </div>
    );
}
