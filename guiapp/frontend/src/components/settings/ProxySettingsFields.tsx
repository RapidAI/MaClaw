import { ClipboardEvent, useEffect, useRef, useState } from 'react';
import { corelib } from '../../../wailsjs/go/models';
import {
    DEFAULT_BYPASS_PRESET,
    LOCAL_PROXY_PRESETS,
    isValidProxyPort,
    parseProxyURLInput,
} from './proxySettingsHelpers';

type ProxySettingsFieldsProps = {
    config: corelib.AppConfig | null;
    detecting?: boolean;
    onDetectSystemProxy?: () => void;
    t: (key: string) => string;
    updateConfig: (patch: Record<string, any>) => void;
};

const PROTOCOLS = [
    { value: 'http', label: 'HTTP' },
    { value: 'https', label: 'HTTPS' },
    { value: 'socks5', label: 'SOCKS5' },
] as const;

export const ProxySettingsFields = ({
    config,
    detecting = false,
    onDetectSystemProxy,
    t,
    updateConfig,
}: ProxySettingsFieldsProps) => {
    const hasAuth = Boolean(config?.default_proxy_username?.trim() || config?.default_proxy_password);
    const hasBypass = Boolean(config?.default_proxy_bypass?.trim());
    const [advancedOpen, setAdvancedOpen] = useState(() => hasAuth || hasBypass);
    const [showPassword, setShowPassword] = useState(false);
    const prevHasAuthRef = useRef(hasAuth);

    useEffect(() => {
        if (!prevHasAuthRef.current && hasAuth) {
            setAdvancedOpen(true);
        }
        prevHasAuthRef.current = hasAuth;
    }, [hasAuth]);

    const activeProtocol = (config?.default_proxy_protocol || 'http').toLowerCase();
    const rawPort = config?.default_proxy_port || '';
    const portInvalid = rawPort.trim().length > 0 && !isValidProxyPort(rawPort);

    const handleHostPaste = (e: ClipboardEvent<HTMLInputElement>) => {
        const pasted = e.clipboardData?.getData('text') || '';
        const patch = parseProxyURLInput(pasted);
        if (patch) {
            e.preventDefault();
            updateConfig(patch);
            if (patch.default_proxy_username || patch.default_proxy_password) {
                setAdvancedOpen(true);
            }
        }
    };

    const handleHostChange = (val: string) => {
        if (val.includes('://')) {
            const patch = parseProxyURLInput(val);
            if (patch) {
                updateConfig(patch);
                if (patch.default_proxy_username || patch.default_proxy_password) {
                    setAdvancedOpen(true);
                }
                return;
            }
        }
        updateConfig({ default_proxy_host: val });
    };

    const advancedSummaryCount = (hasAuth ? 1 : 0) + (hasBypass ? 1 : 0);

    return (
        <>
            <section className="proxy-card">
                <div className="proxy-card__header">
                    <div className="proxy-card__title">{t('proxyServerSection')}</div>
                    <div className="proxy-card__quick-bar">
                        {onDetectSystemProxy && (
                            <button
                                type="button"
                                className="proxy-chip-btn proxy-chip-btn--accent"
                                disabled={detecting}
                                onClick={onDetectSystemProxy}
                            >
                                {detecting ? t('proxyDetectingSystem') : t('proxyDetectSystem')}
                            </button>
                        )}
                        {LOCAL_PROXY_PRESETS.map((preset) => {
                            const presetActive =
                                activeProtocol === preset.protocol &&
                                (config?.default_proxy_host || '').trim() === preset.host &&
                                rawPort.trim() === preset.port;
                            return (
                                <button
                                    key={preset.id}
                                    type="button"
                                    className="proxy-chip-btn"
                                    data-active={presetActive ? 'true' : 'false'}
                                    aria-pressed={presetActive}
                                    onClick={() =>
                                        updateConfig({
                                            default_proxy_protocol: preset.protocol,
                                            default_proxy_host: preset.host,
                                            default_proxy_port: preset.port,
                                        })
                                    }
                                >
                                    {preset.label}
                                </button>
                            );
                        })}
                    </div>
                </div>

                <div className="proxy-server-layout">
                    <div className="proxy-input-group">
                        <span className="proxy-input-label">{t('proxyProtocol')}</span>
                        <div className="proxy-segmented" role="radiogroup" aria-label={t('proxyProtocol')}>
                            {PROTOCOLS.map((proto) => {
                                const selected = activeProtocol === proto.value;
                                return (
                                    <button
                                        key={proto.value}
                                        type="button"
                                        role="radio"
                                        aria-checked={selected}
                                        className="proxy-segmented__btn"
                                        data-active={selected ? 'true' : 'false'}
                                        onClick={() => updateConfig({ default_proxy_protocol: proto.value })}
                                    >
                                        {proto.label}
                                    </button>
                                );
                            })}
                        </div>
                    </div>

                    <div className="proxy-server-row">
                        <div className="proxy-input-group proxy-input-group--host">
                            <label className="proxy-input-label" htmlFor="proxy-host-input">
                                {t('proxyHost')}
                            </label>
                            <input
                                id="proxy-host-input"
                                type="text"
                                className="form-input"
                                spellCheck={false}
                                placeholder={t('proxyHostPlaceholder')}
                                value={config?.default_proxy_host || ''}
                                onPaste={handleHostPaste}
                                onChange={(e) => handleHostChange(e.target.value)}
                            />
                        </div>
                        <div className="proxy-input-group proxy-input-group--port">
                            <label className="proxy-input-label" htmlFor="proxy-port-input">
                                {t('proxyPort')}
                            </label>
                            <input
                                id="proxy-port-input"
                                type="text"
                                inputMode="numeric"
                                className="form-input"
                                data-invalid={portInvalid ? 'true' : 'false'}
                                aria-invalid={portInvalid || undefined}
                                spellCheck={false}
                                placeholder={t('proxyPortPlaceholder')}
                                value={rawPort}
                                onChange={(e) => updateConfig({ default_proxy_port: e.target.value })}
                            />
                        </div>
                    </div>

                    {portInvalid ? (
                        <div className="proxy-field-error">{t('proxyPortInvalid')}</div>
                    ) : (
                        <div className="proxy-settings-hint">{t('proxySmartPasteHint')}</div>
                    )}
                </div>
            </section>

            <section className="proxy-card proxy-card--collapsible">
                <button
                    type="button"
                    className="proxy-collapse-trigger"
                    aria-expanded={advancedOpen}
                    onClick={() => setAdvancedOpen((prev) => !prev)}
                >
                    <span className="proxy-collapse-trigger__left">
                        <span className="proxy-card__title">{t('proxyAdvancedSection')}</span>
                        {advancedSummaryCount > 0 && (
                            <span className="proxy-badge-pill">{t('proxyAdvancedConfigured')}</span>
                        )}
                    </span>
                    <span className="proxy-collapse-chevron" data-open={advancedOpen ? 'true' : 'false'} aria-hidden="true">
                        ▾
                    </span>
                </button>

                {advancedOpen && (
                    <div className="proxy-collapse-body">
                        <div className="proxy-auth-row">
                            <div className="proxy-input-group">
                                <label className="proxy-input-label" htmlFor="proxy-username-input">
                                    {t('proxyUsername')}
                                </label>
                                <input
                                    id="proxy-username-input"
                                    type="text"
                                    className="form-input"
                                    spellCheck={false}
                                    autoComplete="off"
                                    placeholder={t('proxyOptionalPlaceholder')}
                                    value={config?.default_proxy_username || ''}
                                    onChange={(e) => updateConfig({ default_proxy_username: e.target.value })}
                                />
                            </div>
                            <div className="proxy-input-group">
                                <label className="proxy-input-label" htmlFor="proxy-password-input">
                                    {t('proxyPassword')}
                                </label>
                                <div className="proxy-password-wrap">
                                    <input
                                        id="proxy-password-input"
                                        type={showPassword ? 'text' : 'password'}
                                        className="form-input"
                                        autoComplete="new-password"
                                        placeholder={t('proxyOptionalPlaceholder')}
                                        value={config?.default_proxy_password || ''}
                                        onChange={(e) => updateConfig({ default_proxy_password: e.target.value })}
                                    />
                                    <button
                                        type="button"
                                        className="proxy-password-toggle"
                                        aria-label={showPassword ? t('proxyHidePassword') : t('proxyShowPassword')}
                                        onClick={() => setShowPassword((prev) => !prev)}
                                    >
                                        {showPassword ? t('proxyHidePassword') : t('proxyShowPassword')}
                                    </button>
                                </div>
                            </div>
                        </div>

                        <div className="proxy-input-group">
                            <div className="proxy-bypass-header">
                                <label className="proxy-input-label" htmlFor="proxy-bypass-input">
                                    {t('proxyBypass')}
                                </label>
                                <button
                                    type="button"
                                    className="proxy-link-btn"
                                    onClick={() => updateConfig({ default_proxy_bypass: DEFAULT_BYPASS_PRESET })}
                                >
                                    {t('proxyBypassPresetFill')}
                                </button>
                            </div>
                            <textarea
                                id="proxy-bypass-input"
                                className="form-input proxy-bypass-textarea"
                                rows={2}
                                spellCheck={false}
                                placeholder={t('proxyBypassPlaceholder')}
                                value={config?.default_proxy_bypass || ''}
                                onChange={(e) => updateConfig({ default_proxy_bypass: e.target.value })}
                            />
                            <div className="proxy-settings-hint">{t('proxyBypassHint')}</div>
                        </div>
                    </div>
                )}
            </section>
        </>
    );
};
