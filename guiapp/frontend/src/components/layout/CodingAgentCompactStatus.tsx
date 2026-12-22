import { memo, type CSSProperties } from 'react';
import {
    codingAgentBrandLabel,
    codingAgentStatusClassName,
    codingAgentStatusDataAttrs,
    codingAgentFilePreviewText,
    codingAgentProgressStatusText,
    codingAgentProgressMetaText,
    codingAgentUiIsDark,
    codingAgentVariantDisplayText,
    resolveCodingAgentStatusTone,
    normalizeCodingAgentProgress,
    type CodingAgentProgress,
    type CodingAgentStatusVariant,
} from '../ai/CodingAgentProgressStatus';
import { tailText } from '../../i18n/mnTail'

type CodingAgentCompactStatusVariant = Extract<CodingAgentStatusVariant, 'sidebar' | 'status-bar'>;

type CodingAgentCompactStatusProps = {
    progress: CodingAgentProgress;
    lang: string;
    testId: string;
    variant: CodingAgentCompactStatusVariant;
    /** When omitted, reads `#App[data-ai-theme]` so dark chrome stays legible. */
    isDark?: boolean;
};

const MONO_FONT = 'ui-monospace, SFMono-Regular, Menlo, Consolas, "Cascadia Mono", monospace';

const SIDEBAR_TASK_ID_STYLE: CSSProperties = { color: 'var(--theme-text-muted)', flexShrink: 0, opacity: 0.92 };
const SIDEBAR_META_STYLE: CSSProperties = {
    color: 'var(--theme-text-muted)',
    flexShrink: 0,
    maxWidth: '100px',
    overflow: 'hidden',
    textOverflow: 'ellipsis',
    whiteSpace: 'nowrap',
    opacity: 0.9,
};
const TITLE_SIDEBAR_STYLE: CSSProperties = {
    minWidth: 0,
    overflow: 'hidden',
    textOverflow: 'ellipsis',
    whiteSpace: 'nowrap',
    fontWeight: 500,
};
const TITLE_BAR_STYLE: CSSProperties = {
    ...TITLE_SIDEBAR_STYLE,
    color: 'var(--theme-text)',
};

/**
 * Compact coding-agent status chip for sidebar / status bar.
 * One dense professional line — short brand, phase, task, optional meta/title.
 */
export const CodingAgentCompactStatus = memo(({ progress, lang, testId, variant, isDark }: CodingAgentCompactStatusProps) => {
    const normalized = normalizeCodingAgentProgress(progress);
    const tone = resolveCodingAgentStatusTone(normalized, codingAgentUiIsDark(isDark));
    const agentLabel = codingAgentBrandLabel(lang);
    const statusLabel = codingAgentProgressStatusText(normalized, lang);
    const isSidebar = variant === 'sidebar';
    const displayText = codingAgentVariantDisplayText(normalized, lang, variant);
    const metaText = codingAgentProgressMetaText(normalized, lang);
    // File preview only on sidebar when no turn-snapshot card will show it below.
    // (Sidebar card body owns files when a snapshot is present.)
    const filePreview = isSidebar ? codingAgentFilePreviewText(normalized, lang) : undefined;
    const filesLabel = tailText(lang, 'Files', '\u6587\u4ef6');

    return (
        <span
            className={codingAgentStatusClassName(normalized, variant)}
            data-testid={testId}
            data-tone-accent={tone.accent}
            {...codingAgentStatusDataAttrs(normalized, variant)}
            role="status"
            aria-live="polite"
            aria-label={displayText}
            title={displayText}
            style={{
                maxWidth: isSidebar ? undefined : '320px',
                minWidth: 0,
                display: isSidebar ? 'grid' : 'flex',
                gridTemplateColumns: isSidebar ? 'auto minmax(0, 1fr)' : undefined,
                alignItems: 'center',
                gap: isSidebar ? '2px 6px' : '5px',
                padding: isSidebar ? '5px 7px' : '1px 7px',
                borderRadius: '6px',
                border: `1px solid ${tone.border}`,
                background: tone.bg,
                color: isSidebar ? 'var(--theme-text)' : tone.accent,
                fontSize: isSidebar ? '0.7rem' : '0.68rem',
                fontWeight: isSidebar ? undefined : 600,
                lineHeight: isSidebar ? 1.3 : 1.25,
                whiteSpace: isSidebar ? undefined : 'nowrap',
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                fontFamily: MONO_FONT,
            }}
        >
            <span
                style={{
                    color: tone.accent,
                    fontWeight: 700,
                    whiteSpace: 'nowrap',
                    flexShrink: 0,
                    letterSpacing: '0.02em',
                    textTransform: lang.startsWith('zh') ? undefined : 'uppercase',
                    fontSize: isSidebar ? '0.62rem' : '0.64rem',
                }}
            >
                {agentLabel}
            </span>
            <span className="cacs-main-row">
                <span style={{ color: tone.accent, fontWeight: 600, flexShrink: 0 }}>{statusLabel}</span>
                {normalized.taskID && (
                    <span style={isSidebar ? SIDEBAR_TASK_ID_STYLE : { color: tone.accent, flexShrink: 0, opacity: 0.92 }}>
                        {normalized.taskID}
                    </span>
                )}
                {metaText && (
                    <span
                        style={isSidebar ? SIDEBAR_META_STYLE : {
                            color: tone.accent,
                            flexShrink: 0,
                            maxWidth: '120px',
                            overflow: 'hidden',
                            textOverflow: 'ellipsis',
                            whiteSpace: 'nowrap',
                            opacity: 0.9,
                        }}
                    >
                        {metaText}
                    </span>
                )}
                {normalized.title && (
                    <span style={isSidebar ? TITLE_SIDEBAR_STYLE : TITLE_BAR_STYLE}>
                        {normalized.title}
                    </span>
                )}
            </span>
            {filePreview && (
                <span className="cacs-files-row">
                    <span className="cacs-shrink">{filesLabel}</span>
                    <span className="cacs-ellipsis-text">{filePreview}</span>
                </span>
            )}
        </span>
    );
});
