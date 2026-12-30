import { useMemo, useState } from 'react';
import { localizeText } from '../../i18n';

export type ExtractedHostOptions = {
    bodyBefore: string;
    question: string;
    options: string[];
    allowMultiple: boolean;
};

const HOST_OPTION_FOOTER_SINGLE = /^(?:请输入[:：]\s*选项字母或内容|請輸入[:：]\s*選項字母或內容|Type the option letter or its text)$/i;
const HOST_OPTION_FOOTER_MULTI = /^(?:可多选[；;].*|可多選[；;].*|Multiple choices allowed.*)$/i;
const HOST_OPTION_LINE = /^\s*([A-Z])[\.、\)]\s+(.+?)\s*$/;
const HOST_REMINDER_OPTIONS_LINE = /^可回复的选项[:：]\s*(.+)$/;

/**
 * Extracts host-formatted A/B option blocks (produced by ask_user or reminder
 * outbox when a message travels as plain text through Hub say/notification
 * channels) so the UI renders interactive option cards instead of raw
 * "请输入：选项字母或内容" terminal prompts.
 */
export function extractHostAskOptions(rawText: string): ExtractedHostOptions | null {
    const text = (rawText || '').trim();
    if (!text) return null;
    const lines = text.split('\n');

    // Pattern 1: Reminder outbox single-line suffix "可回复的选项：A. ... / B. ..."
    const lastNonEmptyIdx = (() => {
        for (let i = lines.length - 1; i >= 0; i--) {
            if (lines[i].trim() !== '') return i;
        }
        return -1;
    })();
    if (lastNonEmptyIdx >= 0) {
        const remMatch = HOST_REMINDER_OPTIONS_LINE.exec(lines[lastNonEmptyIdx].trim());
        if (remMatch) {
            const parts = remMatch[1].split(/\s+\/\s+/).map(s => s.trim()).filter(Boolean);
            const opts: string[] = [];
            for (const part of parts) {
                const m = HOST_OPTION_LINE.exec(part);
                if (m) opts.push(m[2].trim());
            }
            if (opts.length >= 2) {
                const bodyBefore = lines.slice(0, lastNonEmptyIdx).join('\n').trim();
                return { bodyBefore, question: '', options: opts, allowMultiple: false };
            }
        }
    }

    // Pattern 2: Standard host ask_user block ending with fixed host footer
    // ("请输入：选项字母或内容", "Type the option letter or its text", etc.)
    if (lastNonEmptyIdx < 2) return null;
    const footer = lines[lastNonEmptyIdx].trim();
    const isSingleFooter = HOST_OPTION_FOOTER_SINGLE.test(footer);
    const isMultiFooter = HOST_OPTION_FOOTER_MULTI.test(footer);
    if (!isSingleFooter && !isMultiFooter) return null;

    let cursor = lastNonEmptyIdx - 1;
    while (cursor >= 0 && lines[cursor].trim() === '') cursor--;

    const reversedOpts: { letter: string; text: string }[] = [];
    while (cursor >= 0) {
        const m = HOST_OPTION_LINE.exec(lines[cursor]);
        if (!m) break;
        reversedOpts.push({ letter: m[1].toUpperCase(), text: m[2].trim() });
        cursor--;
    }
    if (reversedOpts.length < 2) return null;

    const ordered = reversedOpts.reverse();
    // Require sequential A, B, C... letters so unrelated bulleted lines never match.
    for (let i = 0; i < ordered.length; i++) {
        if (ordered[i].letter !== String.fromCharCode(65 + i)) {
            return null;
        }
    }

    const options = ordered.map(o => o.text);
    const bodyBefore = lines.slice(0, cursor + 1).join('\n').trim();
    return {
        bodyBefore,
        question: '',
        options,
        allowMultiple: isMultiFooter,
    };
}

/** Polished interactive option-inquiry card under an assistant message. */
export function DesktopBotInquiryCard({
    question,
    options,
    allowMultiple,
    lang,
    onSubmit,
}: {
    question?: string;
    options: string[];
    allowMultiple?: boolean;
    lang: string;
    onSubmit: (reply: string) => void;
}) {
    const [picked, setPicked] = useState<number[]>([]);
    const [submittedReply, setSubmittedReply] = useState('');
    const labels = useMemo(
        () => options.map((opt, i) => ({ opt, key: String.fromCharCode(65 + (i % 26)), index: i })),
        [options],
    );

    const joinReply = (indexes: number[]) =>
        indexes
            .slice()
            .sort((a, b) => a - b)
            .map(i => options[i]?.trim() || '')
            .filter(Boolean)
            .join('；');

    const toggle = (index: number) => {
        if (submittedReply) return;
        if (!allowMultiple) {
            const reply = options[index] || '';
            setSubmittedReply(reply);
            onSubmit(reply);
            return;
        }
        setPicked(prev => (prev.includes(index) ? prev.filter(i => i !== index) : [...prev, index]));
    };

    const submitMulti = () => {
        if (submittedReply) return;
        const reply = joinReply(picked);
        if (!reply) return;
        setSubmittedReply(reply);
        onSubmit(reply);
    };

    if (submittedReply) {
        return (
            <div className="desktop-bot-chat__inquiry is-submitted" data-testid="desktop-bot-inquiry-submitted">
                <span className="desktop-bot-chat__inquiry-done-dot" aria-hidden="true" />
                <span>{localizeText(lang, 'Selected: ', '已选择：')}{submittedReply}</span>
            </div>
        );
    }

    const headerLabel = allowMultiple
        ? localizeText(lang, 'Select one or more', '可多选')
        : localizeText(lang, 'Choose an option', '请选择');

    return (
        <div className="desktop-bot-chat__inquiry" data-testid="desktop-bot-inquiry">
            <div className="desktop-bot-chat__inquiry-head">
                <span className="desktop-bot-chat__inquiry-dot" aria-hidden="true" />
                <span className="desktop-bot-chat__inquiry-eyebrow">{headerLabel}</span>
            </div>
            {question?.trim() ? (
                <div className="desktop-bot-chat__inquiry-prompt" data-testid="desktop-bot-inquiry-prompt">
                    {question.trim()}
                </div>
            ) : null}
            <div className="desktop-bot-chat__inquiry-options" role="group" aria-label={headerLabel}>
                {labels.map(({ opt, key, index }) => {
                    const selected = picked.includes(index);
                    return (
                        <button
                            type="button"
                            key={`${index}:${key}`}
                            className={`desktop-bot-chat__inquiry-option${selected ? ' is-selected' : ''}`}
                            data-testid="desktop-bot-inquiry-option"
                            aria-pressed={allowMultiple ? selected : undefined}
                            onClick={() => toggle(index)}
                        >
                            <span className="desktop-bot-chat__choice-key" aria-hidden="true">{key}</span>
                            <span className="desktop-bot-chat__inquiry-label">{opt}</span>
                            {allowMultiple ? (
                                <span className={`desktop-bot-chat__inquiry-check${selected ? ' is-checked' : ''}`} aria-hidden="true">
                                    {selected ? (
                                        <svg width="11" height="11" viewBox="0 0 12 12" fill="none">
                                            <path d="M2.5 6.2L5 8.7L9.5 3.5" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" />
                                        </svg>
                                    ) : null}
                                </span>
                            ) : (
                                <span className="desktop-bot-chat__choice-mark" aria-hidden="true">
                                    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
                                        <path d="M6 3.5L10.5 8L6 12.5" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
                                    </svg>
                                </span>
                            )}
                        </button>
                    );
                })}
            </div>
            {allowMultiple ? (
                <div className="desktop-bot-chat__inquiry-actions">
                    <button
                        type="button"
                        className="desktop-bot-chat__inquiry-submit"
                        data-testid="desktop-bot-inquiry-submit"
                        disabled={picked.length === 0}
                        onClick={submitMulti}
                    >
                        {localizeText(lang, 'Confirm', '确认')}
                    </button>
                </div>
            ) : null}
        </div>
    );
}

export function askUserAllowsMultiple(inputType?: string): boolean {
    return String(inputType || '').trim().toLowerCase() === 'multi_choice';
}
