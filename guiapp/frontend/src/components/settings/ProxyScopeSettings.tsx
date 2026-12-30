import { corelib } from '../../../wailsjs/go/models';
import { countActiveScopes } from './proxySettingsHelpers';

type ProxyScopeSettingsProps = {
    config: corelib.AppConfig | null;
    t: (key: string) => string;
    updateConfig: (patch: Record<string, any>) => void;
};

type ScopeItem = {
    field:
        | 'default_proxy_scope_maclaw'
        | 'default_proxy_scope_agent'
        | 'default_proxy_scope_server';
    labelKey: string;
    descKey: string;
};

const SCOPE_ITEMS: ScopeItem[] = [
    {
        field: 'default_proxy_scope_maclaw',
        labelKey: 'proxyScopeMaclaw',
        descKey: 'proxyScopeMaclawDesc',
    },
    {
        field: 'default_proxy_scope_agent',
        labelKey: 'proxyScopeAgent',
        descKey: 'proxyScopeAgentDesc',
    },
    {
        field: 'default_proxy_scope_server',
        labelKey: 'proxyScopeServer',
        descKey: 'proxyScopeServerDesc',
    },
];

export const ProxyScopeSettings = ({ config, t, updateConfig }: ProxyScopeSettingsProps) => {
    const activeCount = countActiveScopes(config);
    const enabled = Boolean(config?.default_proxy_enabled);

    const setAllScopes = (checked: boolean) => {
        updateConfig({
            default_proxy_scope_maclaw: checked,
            default_proxy_scope_agent: checked,
            default_proxy_scope_server: checked,
        });
    };

    return (
        <section className="proxy-card">
            <div className="proxy-card__header">
                <div className="proxy-scope-heading">
                    <span className="proxy-card__title">{t('proxyScopeTitle')}</span>
                    <span className="proxy-badge-pill">{activeCount}/3</span>
                </div>
                <div className="proxy-scope-quick">
                    <button
                        type="button"
                        className="proxy-link-btn"
                        disabled={activeCount === 3}
                        onClick={() => setAllScopes(true)}
                    >
                        {t('proxyScopeSelectAll')}
                    </button>
                    <span className="proxy-scope-sep" aria-hidden="true">·</span>
                    <button
                        type="button"
                        className="proxy-link-btn"
                        disabled={activeCount === 0}
                        onClick={() => setAllScopes(false)}
                    >
                        {t('proxyScopeClearAll')}
                    </button>
                </div>
            </div>

            <div className="proxy-scope-grid">
                {SCOPE_ITEMS.map((item) => {
                    const checked = Boolean(config?.[item.field]);
                    return (
                        <label
                            key={item.field}
                            className="proxy-scope-tile"
                            data-checked={checked ? 'true' : 'false'}
                        >
                            <input
                                type="checkbox"
                                className="proxy-scope-tile__checkbox"
                                aria-label={t(item.labelKey)}
                                checked={checked}
                                onChange={(e) => updateConfig({ [item.field]: e.target.checked })}
                            />
                            <span className="proxy-scope-tile__body">
                                <span className="proxy-scope-tile__title">{t(item.labelKey)}</span>
                                <span className="proxy-scope-tile__desc">{t(item.descKey)}</span>
                            </span>
                        </label>
                    );
                })}
            </div>

            {enabled && activeCount === 0 && (
                <div className="proxy-scope-warning" role="alert">
                    {t('proxyScopeEmptyWarning')}
                </div>
            )}
        </section>
    );
};
