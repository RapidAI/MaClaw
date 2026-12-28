import { localizeText } from '../../i18n';
import type { LLMProvider } from './LLMConfigPanelShared';

export function mergeAgentShareProviders(prev: LLMProvider[], nextProvs: LLMProvider[], dirty: boolean): LLMProvider[] {
    if (!dirty) return nextProvs.map((p) => ({ ...p }));
    const nonShare = prev.filter((p) => !p.is_agent_share);
    const shareOnly = nextProvs.filter((p) => Boolean(p.is_agent_share)).map((p) => ({ ...p }));
    return [...nonShare, ...shareOnly];
}

interface AgentShareRefreshButtonProps {
    lang?: string;
    syncing: boolean;
    onClick: () => void;
}

export function AgentShareRefreshButton({ lang, syncing, onClick }: AgentShareRefreshButtonProps) {
    const t = (en: string, zhHans: string, zhHant: string = zhHans) => localizeText(lang, en, zhHans, zhHant);
    return (
        <button
            type="button"
            className="btn-secondary"
            disabled={syncing}
            onClick={onClick}
            style={{
                minHeight: 24,
                height: 24,
                padding: '0 10px',
                fontSize: '0.7rem',
                lineHeight: 1,
                display: 'inline-flex',
                alignItems: 'center',
                gap: 4,
                whiteSpace: 'nowrap',
            }}
            title={t('Sync latest Agent Share status and models', '同步最新的 Agent Share 状态与模型', '同步最新的 Agent Share 狀態與模型')}
        >
            <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <path d="M21 12a9 9 0 1 1-9-9c2.52 0 4.93 1 6.74 2.74L21 8" />
                <path d="M21 3v5h-5" />
            </svg>
            {syncing ? t('Refreshing...', '刷新中...', '重新整理中...') : t('Refresh', '刷新', '重新整理')}
        </button>
    );
}
