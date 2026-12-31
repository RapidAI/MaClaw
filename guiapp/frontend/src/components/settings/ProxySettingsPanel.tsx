import { Dispatch, SetStateAction, useEffect, useRef, useState } from 'react';
import { DetectSystemProxy, SaveProxyConfig, TestProxyConfig } from '../../../wailsjs/go/main/App';
import { corelib } from '../../../wailsjs/go/models';
import { localizeText } from '../../i18n';
import { ProxyScopeSettings } from './ProxyScopeSettings';
import { ProxySettingsFields } from './ProxySettingsFields';
import {
    buildConfig,
    countActiveScopes,
    errorText,
    formatProxyAddress,
    isValidProxyPort,
    proxyFormPayload,
} from './proxySettingsHelpers';
import './ProxySettingsPanel.css';

type ProxySettingsPanelProps = {
    config: corelib.AppConfig | null;
    setConfig: Dispatch<SetStateAction<corelib.AppConfig | null>>;
    isWindows: boolean;
    lang: string;
    t: (key: string) => string;
    showToastMessage?: (message: string, duration?: number) => void;
};

type ProbeTargetResult = {
    ok: boolean;
    skipped?: boolean;
    status?: number;
    latency_ms?: number;
    egress_ip?: string;
    endpoint?: string;
    message?: string;
};

type ProxyStatusBanner =
    | {
          kind: 'simple';
          ok: boolean;
          text: string;
      }
    | {
          kind: 'dual';
          ok: boolean;
          partial?: boolean;
          summary: string;
          hubcenter?: ProbeTargetResult;
          internet?: ProbeTargetResult;
      };

const textForLang = localizeText;

const serializeProxyConfig = (cfg: corelib.AppConfig | null): string =>
    cfg ? JSON.stringify(proxyFormPayload(cfg)) : '';

export const ProxySettingsPanel = ({
    config,
    setConfig,
    lang,
    t,
    showToastMessage,
}: ProxySettingsPanelProps) => {
    const [saving, setSaving] = useState(false);
    const [testing, setTesting] = useState(false);
    const [detecting, setDetecting] = useState(false);
    const [banner, setBanner] = useState<ProxyStatusBanner | null>(null);
    const [savedSnapshot, setSavedSnapshot] = useState<string>(() => serializeProxyConfig(config));
    const inflight = useRef(false);

    useEffect(() => {
        if (!savedSnapshot && config) {
            setSavedSnapshot(serializeProxyConfig(config));
        }
    }, [config, savedSnapshot]);

    const updateConfig = (patch: Record<string, any>) => {
        setBanner(null);
        setConfig(buildConfig(config, patch));
    };

    const busy = saving || testing || detecting;
    const enabled = Boolean(config?.default_proxy_enabled);
    const activeScopes = countActiveScopes(config);
    const rawPort = config?.default_proxy_port || '';
    const portInvalid = rawPort.trim().length > 0 && !isValidProxyPort(rawPort);
    const canTest = Boolean(
        enabled &&
            config?.default_proxy_host?.trim() &&
            isValidProxyPort(rawPort),
    );
    const isDirty = Boolean(config && savedSnapshot && serializeProxyConfig(config) !== savedSnapshot);

    const hostDisplay = formatProxyAddress(
        config?.default_proxy_protocol,
        config?.default_proxy_host,
        config?.default_proxy_port,
    );

    const heroSummary = enabled
        ? [
              hostDisplay || t('proxyHeroNotConfigured'),
              `${activeScopes}/3 ${t('proxyHeroScopesUnit')}`,
          ].join(' · ')
        : t('proxyHeroDisabledDesc');

    const handleToggleEnabled = (nextEnabled: boolean) => {
        const patch: Record<string, any> = { default_proxy_enabled: nextEnabled };
        if (nextEnabled && countActiveScopes(config) === 0) {
            patch.default_proxy_scope_maclaw = true;
            patch.default_proxy_scope_agent = true;
            patch.default_proxy_scope_server = true;
        }
        updateConfig(patch);
    };

    const handleDetectSystemProxy = async () => {
        if (inflight.current) return;
        inflight.current = true;
        setDetecting(true);
        setBanner(null);
        try {
            const res = await DetectSystemProxy();
            if (res?.found && res?.host && res?.port) {
                const patch: Record<string, any> = {
                    default_proxy_protocol: String(res.protocol || 'http').toLowerCase(),
                    default_proxy_host: String(res.host),
                    default_proxy_port: String(res.port),
                };
                if (typeof res.username === 'string' && res.username.trim()) {
                    patch.default_proxy_username = res.username.trim();
                }
                if (typeof res.password === 'string' && res.password) {
                    patch.default_proxy_password = res.password;
                }
                if (typeof res.bypass === 'string' && res.bypass.trim()) {
                    patch.default_proxy_bypass = res.bypass.trim();
                }
                if (!enabled) {
                    patch.default_proxy_enabled = true;
                    if (countActiveScopes(config) === 0) {
                        patch.default_proxy_scope_maclaw = true;
                        patch.default_proxy_scope_agent = true;
                        patch.default_proxy_scope_server = true;
                    }
                }
                updateConfig(patch);
                setBanner({
                    kind: 'simple',
                    ok: true,
                    text: `${t('proxyDetectFound')}: ${formatProxyAddress(
                        patch.default_proxy_protocol,
                        patch.default_proxy_host,
                        patch.default_proxy_port,
                    )}`,
                });
            } else {
                setBanner({
                    kind: 'simple',
                    ok: false,
                    text: t('proxyDetectNotFound'),
                });
            }
        } catch (err) {
            const message = errorText(err) || t('proxyDetectNotFound');
            setBanner({ kind: 'simple', ok: false, text: message });
        } finally {
            inflight.current = false;
            setDetecting(false);
        }
    };

    const saveProxy = async () => {
        if (!config || inflight.current) return;
        inflight.current = true;
        setSaving(true);
        try {
            await SaveProxyConfig(proxyFormPayload(config));
            setSavedSnapshot(serializeProxyConfig(config));
            setBanner({ kind: 'simple', ok: true, text: t('saved') });
            showToastMessage?.(t('saved'));
        } catch (err) {
            const message = errorText(err) || t('proxySaveFailed');
            const text = `${t('proxySaveFailed')}: ${message}`;
            setBanner({ kind: 'simple', ok: false, text });
            showToastMessage?.(text, 5000);
        } finally {
            inflight.current = false;
            setSaving(false);
        }
    };

    const testProxy = async () => {
        if (!config || inflight.current) return;
        if (!canTest) {
            setBanner({ kind: 'simple', ok: false, text: t('proxyTestNeedConfig') });
            return;
        }
        inflight.current = true;
        setTesting(true);
        setBanner(null);
        try {
            const result = await TestProxyConfig(proxyFormPayload(config));
            const hubcenter =
                result && typeof result.hubcenter === 'object' && result.hubcenter
                    ? (result.hubcenter as ProbeTargetResult)
                    : undefined;
            const internet =
                result && typeof result.internet === 'object' && result.internet
                    ? (result.internet as ProbeTargetResult)
                    : undefined;

            if (hubcenter || internet) {
                const overallOK = Boolean(result?.ok);
                const isPartial = Boolean(
                    result?.partial ||
                        (hubcenter &&
                            !hubcenter.skipped &&
                            internet &&
                            Boolean(hubcenter.ok) !== Boolean(internet.ok)),
                );
                setBanner({
                    kind: 'dual',
                    ok: overallOK,
                    partial: isPartial,
                    summary: isPartial
                        ? t('proxyTestPartial')
                        : overallOK
                          ? t('proxyTestOK')
                          : t('proxyTestFailed'),
                    hubcenter,
                    internet,
                });
            } else {
                const latency = Number(result?.latency_ms || 0);
                const ip = typeof result?.egress_ip === 'string' ? result.egress_ip : '';
                if (result?.ok) {
                    const text = [
                        t('proxyTestOK'),
                        result.status ? `HTTP ${result.status}` : '',
                        latency > 0 ? `${latency}ms` : '',
                        ip ? `IP ${ip}` : '',
                    ]
                        .filter(Boolean)
                        .join(' · ');
                    setBanner({ kind: 'simple', ok: true, text });
                } else {
                    const detail =
                        typeof result?.message === 'string' && result.message
                            ? result.message
                            : t('proxyTestFailed');
                    setBanner({ kind: 'simple', ok: false, text: `${t('proxyTestFailed')}: ${detail}` });
                }
            }
        } catch (err) {
            const message = errorText(err) || t('proxyTestFailed');
            setBanner({ kind: 'simple', ok: false, text: `${t('proxyTestFailed')}: ${message}` });
        } finally {
            inflight.current = false;
            setTesting(false);
        }
    };

    const formatProbeMeta = (probe?: ProbeTargetResult): string => {
        if (!probe) return '';
        if (probe.skipped) return probe.message || t('proxyTestSkipped');
        if (probe.ok) {
            return [
                probe.status ? `HTTP ${probe.status}` : '',
                probe.latency_ms && probe.latency_ms > 0 ? `${probe.latency_ms}ms` : '',
                probe.egress_ip ? `IP ${probe.egress_ip}` : '',
            ]
                .filter(Boolean)
                .join(' · ');
        }
        return probe.message || t('proxyTestFailed');
    };

    return (
        <div className="settings-panel proxy-settings-panel">
            <div className="proxy-hero-card" data-enabled={enabled ? 'true' : 'false'}>
                <div className="proxy-hero-card__info">
                    <div className="proxy-hero-card__title-row">
                        <span
                            className="proxy-status-dot"
                            data-active={enabled ? 'true' : 'false'}
                            aria-hidden="true"
                        />
                        <span className="proxy-hero-card__title">{t('proxyEnabled')}</span>
                    </div>
                    <div className="proxy-hero-card__subtitle">{heroSummary}</div>
                </div>
                <label className="proxy-settings-switch">
                    <input
                        type="checkbox"
                        aria-label={t('proxyEnabled')}
                        checked={enabled}
                        onChange={(e) => handleToggleEnabled(e.target.checked)}
                    />
                    <span aria-hidden="true" />
                </label>
            </div>

            <div className="proxy-panel-sections" data-dimmed={!enabled ? 'true' : 'false'}>
                <ProxySettingsFields
                    config={config}
                    detecting={detecting}
                    onDetectSystemProxy={handleDetectSystemProxy}
                    t={t}
                    updateConfig={updateConfig}
                />
                <ProxyScopeSettings
                    config={config}
                    t={t}
                    updateConfig={updateConfig}
                />
            </div>

            {banner && banner.kind === 'simple' && (
                <div className="proxy-result-card" data-ok={banner.ok ? 'true' : 'false'} role="status">
                    <span className="proxy-result-card__text">{banner.text}</span>
                </div>
            )}

            {banner && banner.kind === 'dual' && (
                <div
                    className="proxy-result-card proxy-result-card--dual"
                    data-ok={banner.ok ? 'true' : 'false'}
                    data-partial={banner.partial ? 'true' : 'false'}
                    role="status"
                >
                    <div className="proxy-result-card__header">{banner.summary}</div>
                    <div className="proxy-result-targets">
                        {banner.hubcenter && (
                            <div
                                className="proxy-result-target"
                                data-state={
                                    banner.hubcenter.skipped
                                        ? 'skipped'
                                        : banner.hubcenter.ok
                                          ? 'ok'
                                          : 'fail'
                                }
                            >
                                <span className="proxy-result-target__label">{t('proxyTestHubCenter')}</span>
                                <span className="proxy-result-target__badge">
                                    {banner.hubcenter.skipped
                                        ? t('proxyTestSkipped')
                                        : banner.hubcenter.ok
                                          ? t('proxyTestReachable')
                                          : t('proxyTestUnreachable')}
                                </span>
                                <span className="proxy-result-target__meta">
                                    {formatProbeMeta(banner.hubcenter)}
                                </span>
                            </div>
                        )}
                        {banner.internet && (
                            <div
                                className="proxy-result-target"
                                data-state={banner.internet.ok ? 'ok' : 'fail'}
                            >
                                <span className="proxy-result-target__label">{t('proxyTestInternet')}</span>
                                <span className="proxy-result-target__badge">
                                    {banner.internet.ok
                                        ? t('proxyTestReachable')
                                        : t('proxyTestUnreachable')}
                                </span>
                                <span className="proxy-result-target__meta">
                                    {formatProbeMeta(banner.internet)}
                                </span>
                            </div>
                        )}
                    </div>
                </div>
            )}

            <div className="proxy-action-bar">
                <div className="proxy-action-bar__status">
                    {isDirty ? (
                        <span className="proxy-dirty-indicator">{t('proxyUnsavedChanges')}</span>
                    ) : (
                        <span className="proxy-settings-hint">{t('proxyTestHint')}</span>
                    )}
                </div>
                <div className="proxy-settings-actions">
                    <button
                        type="button"
                        className="btn-secondary"
                        disabled={busy || !canTest}
                        aria-busy={testing}
                        onClick={() => {
                            void testProxy();
                        }}
                    >
                        {testing ? t('proxyTesting') : t('proxyTest')}
                    </button>
                    <button
                        type="button"
                        className="btn-primary"
                        disabled={busy || !config || portInvalid}
                        aria-busy={saving}
                        onClick={() => {
                            void saveProxy();
                        }}
                    >
                        {saving ? t('saving') : textForLang(lang, 'Save', '\u4fdd\u5b58', '\u4fdd\u5b58')}
                    </button>
                </div>
            </div>
        </div>
    );
};
