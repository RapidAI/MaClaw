import { Dispatch, SetStateAction, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { DetectSystemProxy, SaveProxyConfig, TestProxyConfig } from '../../../wailsjs/go/main/App';
import { corelib } from '../../../wailsjs/go/models';
import { ProxyScopeSettings } from './ProxyScopeSettings';
import { ProxySettingsFields } from './ProxySettingsFields';
import {
    PROXY_FIELD_KEYS,
    PROXY_FIELD_KEY_SET,
    ProxyDraft,
    ProxyFieldKey,
    buildConfig,
    countActiveScopes,
    errorText,
    extractProxyDraft,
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

const AUTO_SAVE_DEBOUNCE_MS = 400;

const proxyTestSignature = (cfg: corelib.AppConfig | null): string => {
    if (!cfg) return '';
    return [
        (cfg.default_proxy_protocol || 'http').trim().toLowerCase(),
        (cfg.default_proxy_host || '').trim(),
        (cfg.default_proxy_port || '').trim(),
        (cfg.default_proxy_username || '').trim(),
        cfg.default_proxy_password || '',
    ].join('|');
};

export const ProxySettingsPanel = ({
    config,
    setConfig,
    t,
    showToastMessage,
}: ProxySettingsPanelProps) => {
    const [saving, setSaving] = useState(false);
    const [testing, setTesting] = useState(false);
    const [detecting, setDetecting] = useState(false);
    const [banner, setBanner] = useState<ProxyStatusBanner | null>(null);
    const [draft, setDraft] = useState<ProxyDraft>(() => extractProxyDraft(config));
    const draftRef = useRef<ProxyDraft>(draft);
    const dirtyKeysRef = useRef<Set<ProxyFieldKey>>(new Set());
    const configRef = useRef<corelib.AppConfig | null>(config);
    const saveTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const pendingDebounceConfigRef = useRef<corelib.AppConfig | null>(null);
    const saveChainRef = useRef<Promise<unknown>>(Promise.resolve());
    const activeSavesRef = useRef(0);
    const testOrDetectInflightRef = useRef(false);
    const testRequestIdRef = useRef(0);
    const lastTestedSignatureRef = useRef<string | null>(null);
    const mountedRef = useRef(true);

    useEffect(() => {
        configRef.current = config;
        const incoming = extractProxyDraft(config);
        let changed = false;
        const next: ProxyDraft = { ...draftRef.current };
        for (const key of PROXY_FIELD_KEYS) {
            if (dirtyKeysRef.current.has(key)) continue;
            if (next[key] !== incoming[key]) {
                (next as Record<string, any>)[key] = incoming[key];
                changed = true;
            }
        }
        if (changed) {
            draftRef.current = next;
            setDraft(next);
        }
    }, [config]);

    const applyDraftPatch = useCallback(
        (patch: Record<string, any>): corelib.AppConfig => {
            const nextDraft: ProxyDraft = { ...draftRef.current, ...patch };
            for (const key of Object.keys(patch)) {
                if (PROXY_FIELD_KEY_SET.has(key)) {
                    dirtyKeysRef.current.add(key as ProxyFieldKey);
                }
            }
            draftRef.current = nextDraft;
            setDraft(nextDraft);
            return buildConfig(configRef.current, nextDraft);
        },
        [],
    );

    const persistConfig = useCallback(
        (target: corelib.AppConfig, notifyMode: 'banner' | 'toast' | 'silent' = 'silent'): Promise<boolean> => {
            const savedSnapshot = extractProxyDraft(target);
            const runSave = async (): Promise<boolean> => {
                activeSavesRef.current += 1;
                if (mountedRef.current) setSaving(true);
                let ok = false;
                try {
                    await SaveProxyConfig(proxyFormPayload(target));
                    ok = true;
                    for (const key of PROXY_FIELD_KEYS) {
                        if (draftRef.current[key] === savedSnapshot[key]) {
                            dirtyKeysRef.current.delete(key);
                        }
                    }
                    setConfig((prev) => buildConfig(prev, savedSnapshot));
                    if (mountedRef.current) {
                        if (notifyMode === 'banner') {
                            setBanner({ kind: 'simple', ok: true, text: t('saved') });
                            showToastMessage?.(t('saved'));
                        } else if (notifyMode === 'toast') {
                            showToastMessage?.(t('saved'));
                        }
                    }
                } catch (err) {
                    const message = errorText(err) || t('proxySaveFailed');
                    const text = `${t('proxySaveFailed')}: ${message}`;
                    if (mountedRef.current) {
                        setBanner({ kind: 'simple', ok: false, text });
                    }
                    showToastMessage?.(text, 5000);
                } finally {
                    activeSavesRef.current = Math.max(0, activeSavesRef.current - 1);
                    if (mountedRef.current && activeSavesRef.current === 0) {
                        setSaving(false);
                    }
                }
                return ok;
            };
            const chained = saveChainRef.current.then(runSave, runSave);
            saveChainRef.current = chained;
            return chained;
        },
        [setConfig, showToastMessage, t],
    );

    const persistConfigRef = useRef(persistConfig);
    persistConfigRef.current = persistConfig;
    const setConfigRef = useRef(setConfig);
    setConfigRef.current = setConfig;

    useEffect(() => {
        mountedRef.current = true;
        return () => {
            mountedRef.current = false;
            if (saveTimerRef.current) {
                clearTimeout(saveTimerRef.current);
                saveTimerRef.current = null;
                const pending = pendingDebounceConfigRef.current;
                pendingDebounceConfigRef.current = null;
                if (pending) {
                    void persistConfigRef.current(pending, 'silent');
                }
            }
            if (dirtyKeysRef.current.size > 0) {
                const latestDraft = draftRef.current;
                setConfigRef.current((prev) => buildConfig(prev, latestDraft));
            }
        };
    }, []);

    const scheduleAutoSave = useCallback(
        (nextConfig: corelib.AppConfig) => {
            if (saveTimerRef.current) {
                clearTimeout(saveTimerRef.current);
                saveTimerRef.current = null;
                pendingDebounceConfigRef.current = null;
            }
            const hasValidServer = Boolean(
                nextConfig.default_proxy_host?.trim() && isValidProxyPort(nextConfig.default_proxy_port),
            );
            if (!nextConfig.default_proxy_enabled || !hasValidServer) {
                return;
            }
            pendingDebounceConfigRef.current = nextConfig;
            saveTimerRef.current = setTimeout(() => {
                saveTimerRef.current = null;
                pendingDebounceConfigRef.current = null;
                void persistConfig(nextConfig, 'silent');
            }, AUTO_SAVE_DEBOUNCE_MS);
        },
        [persistConfig],
    );

    const updateConfig = (patch: Record<string, any>) => {
        const affectsConnection = Object.keys(patch).some((key) =>
            key === 'default_proxy_protocol' ||
            key === 'default_proxy_host' ||
            key === 'default_proxy_port' ||
            key === 'default_proxy_username' ||
            key === 'default_proxy_password',
        );
        if (affectsConnection) {
            testRequestIdRef.current += 1;
            setBanner(null);
            lastTestedSignatureRef.current = null;
        }
        const next = applyDraftPatch(patch);
        scheduleAutoSave(next);
    };

    const effectiveConfig = useMemo(() => buildConfig(config, draft), [config, draft]);

    const enabled = Boolean(effectiveConfig.default_proxy_enabled);
    const activeScopes = countActiveScopes(effectiveConfig);
    const rawHost = effectiveConfig.default_proxy_host || '';
    const rawPort = effectiveConfig.default_proxy_port || '';
    const hasValidServer = Boolean(rawHost.trim() && isValidProxyPort(rawPort));
    const canTest = hasValidServer;

    const hostDisplay = formatProxyAddress(
        effectiveConfig.default_proxy_protocol,
        effectiveConfig.default_proxy_host,
        effectiveConfig.default_proxy_port,
    );

    const heroSummary = enabled
        ? [
              hostDisplay || t('proxyHeroNotConfigured'),
              `${activeScopes}/3 ${t('proxyHeroScopesUnit')}`,
          ].join(' · ')
        : t('proxyHeroDisabledDesc');

    const handleToggleEnabled = (nextEnabled: boolean) => {
        if (saveTimerRef.current) {
            clearTimeout(saveTimerRef.current);
            saveTimerRef.current = null;
            pendingDebounceConfigRef.current = null;
        }
        const current = buildConfig(configRef.current ?? config, draftRef.current);
        if (nextEnabled) {
            const hostFilled = Boolean(current.default_proxy_host?.trim());
            const portValid = isValidProxyPort(current.default_proxy_port);
            if (!hostFilled || !portValid) {
                setBanner({ kind: 'simple', ok: false, text: t('proxyEnableNeedConfig') });
                showToastMessage?.(t('proxyEnableNeedConfig'), 4000);
                const focusTargetId = !hostFilled ? 'proxy-host-input' : 'proxy-port-input';
                document.getElementById(focusTargetId)?.focus();
                return;
            }
        }
        const patch: Record<string, any> = { default_proxy_enabled: nextEnabled };
        if (nextEnabled && countActiveScopes(current) === 0) {
            patch.default_proxy_scope_maclaw = true;
            patch.default_proxy_scope_agent = true;
            patch.default_proxy_scope_server = true;
        }
        const nextConfig = applyDraftPatch(patch);
        const alreadyTested =
            nextEnabled && lastTestedSignatureRef.current === proxyTestSignature(nextConfig);
        const shouldAutoTest = nextEnabled && !alreadyTested;
        if (!nextEnabled) {
            testRequestIdRef.current += 1;
        }
        if (!alreadyTested) {
            setBanner(null);
        }
        const notifyMode = shouldAutoTest ? 'silent' : alreadyTested ? 'toast' : 'banner';
        void persistConfig(nextConfig, notifyMode).then((savedOK) => {
            if (savedOK && shouldAutoTest && mountedRef.current && draftRef.current.default_proxy_enabled) {
                void testProxy(nextConfig);
            }
        });
    };

    const handleDetectSystemProxy = async () => {
        if (testOrDetectInflightRef.current) return;
        testOrDetectInflightRef.current = true;
        testRequestIdRef.current += 1;
        lastTestedSignatureRef.current = null;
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
                if (saveTimerRef.current) {
                    clearTimeout(saveTimerRef.current);
                    saveTimerRef.current = null;
                    pendingDebounceConfigRef.current = null;
                }
                const current = buildConfig(configRef.current ?? config, draftRef.current);
                if (!current.default_proxy_enabled) {
                    patch.default_proxy_enabled = true;
                    if (countActiveScopes(current) === 0) {
                        patch.default_proxy_scope_maclaw = true;
                        patch.default_proxy_scope_agent = true;
                        patch.default_proxy_scope_server = true;
                    }
                }
                const nextConfig = applyDraftPatch(patch);
                const detectedAddress = formatProxyAddress(
                    patch.default_proxy_protocol,
                    patch.default_proxy_host,
                    patch.default_proxy_port,
                );
                const savedOK = await persistConfig(nextConfig, 'silent');
                if (savedOK && mountedRef.current) {
                    setBanner({
                        kind: 'simple',
                        ok: true,
                        text: `${t('proxyDetectFound')}: ${detectedAddress}`,
                    });
                }
            } else if (mountedRef.current) {
                setBanner({
                    kind: 'simple',
                    ok: false,
                    text: t('proxyDetectNotFound'),
                });
            }
        } catch (err) {
            const message = errorText(err) || t('proxyDetectNotFound');
            if (mountedRef.current) {
                setBanner({ kind: 'simple', ok: false, text: message });
            }
        } finally {
            testOrDetectInflightRef.current = false;
            if (mountedRef.current) setDetecting(false);
        }
    };

    const testProxy = async (targetConfig?: corelib.AppConfig | null) => {
        const current = targetConfig ?? buildConfig(configRef.current ?? config, draftRef.current);
        if (!current || testOrDetectInflightRef.current) return;
        if (!current.default_proxy_host?.trim() || !isValidProxyPort(current.default_proxy_port)) {
            setBanner({ kind: 'simple', ok: false, text: t('proxyTestNeedConfig') });
            return;
        }
        testOrDetectInflightRef.current = true;
        const reqId = ++testRequestIdRef.current;
        const testedSig = proxyTestSignature(current);
        setTesting(true);
        setBanner(null);
        try {
            const result = await TestProxyConfig({ ...proxyFormPayload(current), enabled: true });
            const hubcenter =
                result && typeof result.hubcenter === 'object' && result.hubcenter
                    ? (result.hubcenter as ProbeTargetResult)
                    : undefined;
            const internet =
                result && typeof result.internet === 'object' && result.internet
                    ? (result.internet as ProbeTargetResult)
                    : undefined;

            if (!mountedRef.current || reqId !== testRequestIdRef.current) return;
            lastTestedSignatureRef.current = testedSig;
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
            if (mountedRef.current && reqId === testRequestIdRef.current) {
                setBanner({ kind: 'simple', ok: false, text: `${t('proxyTestFailed')}: ${message}` });
            }
        } finally {
            testOrDetectInflightRef.current = false;
            if (mountedRef.current) setTesting(false);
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
                <label htmlFor="proxy-enabled-toggle" className="proxy-hero-card__info">
                    <div className="proxy-hero-card__title-row">
                        <span
                            className="proxy-status-dot"
                            data-active={enabled ? 'true' : 'false'}
                            aria-hidden="true"
                        />
                        <span className="proxy-hero-card__title">{t('proxyEnabled')}</span>
                    </div>
                    <div className="proxy-hero-card__subtitle">{heroSummary}</div>
                </label>
                <label className="proxy-settings-switch">
                    <input
                        id="proxy-enabled-toggle"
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
                    config={effectiveConfig}
                    detecting={detecting}
                    onDetectSystemProxy={handleDetectSystemProxy}
                    t={t}
                    updateConfig={updateConfig}
                />
                <ProxyScopeSettings
                    config={effectiveConfig}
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
                    <span className="proxy-settings-hint">
                        {saving ? t('saving') : t('proxyTestHint')}
                    </span>
                </div>
                <div className="proxy-settings-actions">
                    <button
                        type="button"
                        className="btn-primary"
                        disabled={testing || detecting || !canTest}
                        aria-busy={testing}
                        onClick={() => {
                            void testProxy();
                        }}
                    >
                        {testing ? t('proxyTesting') : t('proxyTest')}
                    </button>
                </div>
            </div>
        </div>
    );
};
