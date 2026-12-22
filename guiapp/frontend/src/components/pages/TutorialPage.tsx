import { memo, useCallback, type CSSProperties } from 'react';
import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import { MarkdownLink } from '../common/MarkdownLink';
import { localizeText } from '../../i18n';

const REMARK_PLUGINS = [remarkGfm];
const MARKDOWN_COMPONENTS: any = { a: MarkdownLink };

const SHELL_STYLE: CSSProperties = {
    width: '100%',
    padding: '0 15px',
    boxSizing: 'border-box',
};
const BACK_WRAP_STYLE: CSSProperties = { marginBottom: '8px' };
const BACK_BTN_STYLE: CSSProperties = {
    fontSize: '0.8rem',
    padding: '4px 12px',
    cursor: 'pointer',
    display: 'inline-flex',
    alignItems: 'center',
    gap: '4px',
};
const STATUS_WRAP_STYLE: CSSProperties = { position: 'relative', marginBottom: '5px' };
const CONTENT_STYLE: CSSProperties = {
    backgroundColor: 'var(--theme-surface, #fff)',
    padding: '20px',
    borderRadius: '8px',
    border: '1px solid var(--theme-border)',
    fontFamily: 'inherit',
    fontSize: '0.75rem',
    lineHeight: '1.6',
    color: 'var(--theme-text-primary, #374151)',
    marginBottom: '20px',
    textAlign: 'left',
};

interface TutorialPageProps {
    lang: string;
    refreshStatus: string;
    refreshKey: number;
    tutorialContent: string;
    switchTool: (tool: string) => void;
}

export const TutorialPage = memo(({ lang, refreshStatus, refreshKey, tutorialContent, switchTool }: TutorialPageProps) => {
    const handleBackToAi = useCallback(() => switchTool('ai'), [switchTool]);
    return (
        <div className="secondary-page-shell tutorial-page" style={SHELL_STYLE}>
            <div style={BACK_WRAP_STYLE}>
                <button
                    className="btn-link"
                    onClick={handleBackToAi}
                    style={BACK_BTN_STYLE}
                >
                    ← {localizeText(lang, 'Back to AI Assistant', '返回 AI 助手', '返回 AI 助手')}
                </button>
            </div>
            <div style={STATUS_WRAP_STYLE}>
                {refreshStatus && (
                    <div className="tutorial-refresh-status">
                        {refreshStatus}
                    </div>
                )}
            </div>

            <div className="markdown-content" style={CONTENT_STYLE}>
                <ReactMarkdown
                    key={refreshKey}
                    remarkPlugins={REMARK_PLUGINS}
                    components={MARKDOWN_COMPONENTS}
                >
                    {tutorialContent}
                </ReactMarkdown>
            </div>
        </div>
    );
});
