import { memo } from 'react';
import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import { MarkdownLink } from '../common/MarkdownLink';

const REMARK_PLUGINS = [remarkGfm];
const MARKDOWN_COMPONENTS: any = { a: MarkdownLink };

type ThanksModalProps = {
    content: string;
    t: (key: string) => string;
    onClose: () => void;
};

export const ThanksModal = memo(({ content, t, onClose }: ThanksModalProps) => (
    <div className="modal-overlay">
        <div className="modal-content elegant-scrollbar thanks-modal">
            <h3>{t("thanks")}</h3>
            <div className="markdown-content thanks-modal__content">
                <ReactMarkdown
                    remarkPlugins={REMARK_PLUGINS}
                    components={MARKDOWN_COMPONENTS}
                >
                    {content}
                </ReactMarkdown>
            </div>
            <button onClick={onClose} className="btn-secondary thanks-modal__close">
                {t("close")}
            </button>
        </div>
    </div>
));
