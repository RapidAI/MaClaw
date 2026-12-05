import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { useModalFocusTrap } from '../../hooks/useModalFocusTrap';

/** Desktop egress modes, as Hub stores them (desktop_proxy_mode). */
export type DesktopProxyModeValue = 'proxy' | 'direct' | 'smart';

export const DESKTOP_PROXY_MODES: DesktopProxyModeValue[] = ['proxy', 'direct', 'smart'];

export type DesktopProxyModeState = {
    mode: string;
    user_mode?: string;
    tenant_default?: string;
    locked: boolean;
    applied?: boolean;
    warning?: string;
    /** True when this desktop is a desktopd the user installed. */
    intranet?: boolean;
};

export function normalizeDesktopProxyMode(raw: string | undefined | null): DesktopProxyModeValue {
    const value = String(raw ?? '').trim().toLowerCase();
    if (value === 'proxy' || value === 'always') return 'proxy';
    if (value === 'direct') return 'direct';
    return 'smart';
}

export type BotSettingsTab = 'model' | 'network' | 'computer' | 'desktop' | 'local' | 'tools' | 'voice' | 'permission' | 'im' | 'search';

export type BotSettingsTabsLabels = { model: string; network: string; computer: string; desktop?: string; local?: string; tools?: string; voice?: string; permission?: string; im?: string; search?: string };

function ModelTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M8 1.8 13.4 4.6v6.8L8 14.2 2.6 11.4V4.6z" />
            <path d="M2.6 4.6 8 7.4l5.4-2.8M8 7.4v6.8" />
        </svg>
    );
}

function NetworkTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M1.8 6.1a9 9 0 0 1 12.4 0" />
            <path d="M4.2 8.7a5.6 5.6 0 0 1 7.6 0" />
            <path d="M6.5 11.3a2.3 2.3 0 0 1 3 0" />
            <circle cx="8" cy="13.6" r="0.7" fill="currentColor" stroke="none" />
        </svg>
    );
}

function ComputerTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <rect x="1.8" y="2.4" width="12.4" height="8.4" rx="1.2" />
            <path d="M5.6 13.6h4.8M8 10.8v2.8" />
        </svg>
    );
}

function DesktopTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <rect x="1.8" y="2.2" width="12.4" height="8.2" rx="1.2" />
            <path d="M5.4 13.6h5.2M8 10.4v3.2" />
            <path d="M5.2 6.4h5.6M8 4.8v3.2" />
        </svg>
    );
}

function LocalTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M2 4.2h4l1.3 1.5H14v6.6a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1z" />
            <path d="M8 7.6v3.6M6.4 9.6 8 11.2l1.6-1.6" />
        </svg>
    );
}

function ToolsTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M6 2.2v2.6M10 2.2v2.6" />
            <rect x="3.2" y="4.6" width="9.6" height="8.6" rx="1.2" />
            <path d="M6.1 8.4h3.8M8 6.6v3.6" />
        </svg>
    );
}

function VoiceTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <rect x="6" y="1.6" width="4" height="7" rx="2" />
            <path d="M3.4 7.6a4.6 4.6 0 0 0 9.2 0" />
            <path d="M8 12.2v2.2" />
        </svg>
    );
}

function PermissionTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M8 1.8 13 3.6v4c0 3.2-2.1 5.3-5 6.6-2.9-1.3-5-3.4-5-6.6v-4z" />
            <path d="M5.8 8l1.5 1.5L10.5 6" />
        </svg>
    );
}

function IMTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <path d="M13.8 7.2c0 3-2.6 5.4-5.8 5.4-.8 0-1.6-.1-2.3-.4L2.2 13.4l1.2-2.7A5.2 5.2 0 0 1 2.2 7.2c0-3 2.6-5.4 5.8-5.4s5.8 2.4 5.8 5.4z" />
            <path d="M5.4 7.2h.1M8 7.2h.1M10.6 7.2h.1" />
        </svg>
    );
}

function SearchTabIcon() {
    return (
        <svg className="bot-settings-tabs__icon" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
            <circle cx="7" cy="7" r="4.6" />
            <path d="M10.4 10.4 14 14" />
        </svg>
    );
}

/** The tab strip shared by the tabs of the Settings dialog. Each tab saves on its own. */
export function BotSettingsTabs({ active, labels, disabled, onSelect }: {
    active: BotSettingsTab;
    labels: BotSettingsTabsLabels;
    disabled?: boolean;
    onSelect: (tab: BotSettingsTab) => void;
}) {
    const tabs: { id: BotSettingsTab; icon: ReactNode }[] = [
        { id: 'model', icon: <ModelTabIcon /> },
        { id: 'network', icon: <NetworkTabIcon /> },
        ...(labels.search ? [{ id: 'search' as BotSettingsTab, icon: <SearchTabIcon /> }] : []),
        { id: 'computer', icon: <ComputerTabIcon /> },
        ...(labels.desktop ? [{ id: 'desktop' as BotSettingsTab, icon: <DesktopTabIcon /> }] : []),
        ...(labels.local ? [{ id: 'local' as BotSettingsTab, icon: <LocalTabIcon /> }] : []),
        ...(labels.tools ? [{ id: 'tools' as BotSettingsTab, icon: <ToolsTabIcon /> }] : []),
        ...(labels.voice ? [{ id: 'voice' as BotSettingsTab, icon: <VoiceTabIcon /> }] : []),
        ...(labels.permission ? [{ id: 'permission' as BotSettingsTab, icon: <PermissionTabIcon /> }] : []),
        ...(labels.im ? [{ id: 'im' as BotSettingsTab, icon: <IMTabIcon /> }] : []),
    ];

    // A tablist is one stop in the tab order; arrow keys move between its tabs.
    // Without this, Tab would stop on both tabs and Left/Right would do nothing,
    // which is what the ARIA tabs pattern promises they won't.
    const move = (from: BotSettingsTab, step: number) => {
        const index = tabs.findIndex(tab => tab.id === from);
        const next = tabs[(index + step + tabs.length) % tabs.length];
        if (next.id !== active) onSelect(next.id);
    };

    // 七个页签在弹窗里放不下时槽会横向滚动；键盘/点击切换后把新选中的
    // 页签滚回可视区。jsdom 没有实现 scrollIntoView，探测存在再调。
    const tabRefs = useRef(new Map<BotSettingsTab, HTMLButtonElement>());
    useEffect(() => {
        const el = tabRefs.current.get(active);
        if (el && typeof el.scrollIntoView === 'function') el.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    }, [active]);

    return (
        <div
            className="bot-settings-tabs"
            role="tablist"
            data-testid="bot-settings-tabs"
            onKeyDown={event => {
                if (disabled) return;
                if (event.key !== 'ArrowRight' && event.key !== 'ArrowLeft') return;
                event.preventDefault();
                event.stopPropagation();
                move(active, event.key === 'ArrowRight' ? 1 : -1);
            }}
        >
            {tabs.map(({ id, icon }) => (
                <button
                    key={id}
                    type="button"
                    role="tab"
                    ref={el => { if (el) tabRefs.current.set(id, el); else tabRefs.current.delete(id); }}
                    aria-selected={active === id}
                    // Only the active tab is tabbable, so the strip is a single stop.
                    tabIndex={active === id ? 0 : -1}
                    className={`bot-settings-tabs__tab${active === id ? ' is-active' : ''}`}
                    data-testid={`bot-settings-tab-${id}`}
                    disabled={disabled}
                    onClick={() => { if (active !== id) onSelect(id); }}
                >
                    {icon}
                    {labels[id]}
                </button>
            ))}
        </div>
    );
}

export type BotNetworkSettingsLabels = {
    heading: string;
    title: string;
    hint: string;
    current: (mode: string) => string;
    modes: Record<DesktopProxyModeValue, { name: string; hint: string }>;
    locked: string;
    save: string;
    cancel: string;
    close: string;
};

type Props = {
    labels: BotNetworkSettingsLabels;
    state: DesktopProxyModeState;
    notice: string;
    saving: boolean;
    tabs?: ReactNode;
    onClose: () => void;
    onSubmit: (mode: DesktopProxyModeValue) => void;
};

/**
 * Network tab: how this user's cloud desktop reaches the internet. The switch
 * applies to the running desktop (no restart). A tenant lock shows the forced
 * mode with the reason and disables the choice.
 */
export function BotNetworkSettingsDialog({ labels, state, notice, saving, tabs, onClose, onSubmit }: Props) {
    const titleId = useId();
    const current = normalizeDesktopProxyMode(state.mode);
    const [mode, setMode] = useState<DesktopProxyModeValue>(current);
    const intranet = !!state.intranet;
    const locked = !!state.locked || intranet;
    const canSave = !saving && !locked && mode !== current;
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose, { enabled: !saving });
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const { onKeyDown } = useModalFocusTrap(dialogRef, { onEscape: () => { if (!saving) onClose(); } });

    return (
        <div className="modal-backdrop custom-dialog-backdrop bot-llm-dialog-backdrop" {...backdropProps} onKeyDown={onKeyDown}>
            <div
                className="modal-content custom-dialog bot-llm-dialog"
                ref={dialogRef}
                role="dialog"
                aria-modal="true"
                aria-labelledby={titleId}
                data-testid="bot-network-dialog"
                tabIndex={-1}
                {...dialogProps}
            >
                <div className="bot-llm-dialog__head">
                    <div className="modal-header custom-dialog__header">
                        <div className="custom-dialog__heading">
                            <h3 id={titleId} className="custom-dialog__title">{labels.heading}</h3>
                        </div>
                        <button type="button" className="btn-close custom-dialog__close" aria-label={labels.close} disabled={saving} onClick={onClose}>
                            <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true">
                                <path d="M3.2 3.2 10.8 10.8M10.8 3.2 3.2 10.8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
                            </svg>
                        </button>
                    </div>
                    {tabs}
                </div>
                <div className="modal-body custom-dialog__body">
                    <h4 className="bot-llm-dialog__section">{labels.title}</h4>
                    <p className="bot-llm-dialog__hint">{labels.hint}</p>
                    <p className="bot-llm-dialog__status" data-testid="bot-network-current">{labels.current(labels.modes[current].name)}</p>
                    {intranet ? null : DESKTOP_PROXY_MODES.map(value => (
                        <div
                            className={`bot-llm-dialog__option${mode === value ? ' is-selected' : ''}${locked ? ' is-disabled' : ''}`}
                            key={value}
                            onClick={() => { if (!saving && !locked) setMode(value); }}
                        >
                            <label className="bot-llm-dialog__radio">
                                <input
                                    type="radio"
                                    name="bot-network-mode"
                                    value={value}
                                    checked={mode === value}
                                    disabled={saving || locked}
                                    onChange={() => setMode(value)}
                                    data-testid={`bot-network-mode-${value}`}
                                />
                                <span>{labels.modes[value].name}</span>
                            </label>
                            <p className="bot-llm-dialog__subhint">{labels.modes[value].hint}</p>
                        </div>
                    ))}
                    {locked ? <p className="bot-llm-dialog__note" role="status" data-testid="bot-network-locked">{labels.locked}</p> : null}
                    {notice ? <p className="bot-llm-dialog__notice" role="status">{notice}</p> : null}
                </div>
                <div className="modal-footer custom-dialog__footer">
                    <button type="button" className="btn-secondary" onClick={onClose} disabled={saving}>{labels.cancel}</button>
                    <button type="button" className="btn-primary" data-testid="bot-network-save" onClick={() => { if (canSave) onSubmit(mode); }} disabled={!canSave}>{labels.save}</button>
                </div>
            </div>
        </div>
    );
}
