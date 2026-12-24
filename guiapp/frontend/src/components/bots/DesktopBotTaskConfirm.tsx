import { useEffect, useRef, type ReactNode } from 'react';
import { localizeText } from '../../i18n';

export type DesktopBotTaskPendingAsk = {
    question?: string;
    input_type?: string;
    options?: string[];
    handoff_answers?: boolean;
    requirement?: string;
    default_answer?: string;
    asked_at?: string;
    default_apply_at?: string;
};

const OPTION_PREFIX_RE = /^([A-Za-z]|[0-9]{1,2})\s*[.:：、)\]]\s*/;

export function taskAskFingerprint(commitmentId: string, question?: string, options?: string[]): string {
    const q = String(question || '').trim().replace(/\s+/g, ' ');
    const opts = (options || []).map(item => String(item || '').trim()).filter(Boolean).join('\x1f');
    return `${commitmentId}\x1e${q}\x1e${opts}`;
}

export function isSecretTaskAsk(inputType?: string): boolean {
    const normalized = String(inputType || '').trim().toLowerCase();
    return normalized === 'secret' || normalized === 'secret_fill';
}

function optionHasExplicitPrefix(option: string): boolean {
    return OPTION_PREFIX_RE.test(option.trim());
}

export function DesktopBotTaskConfirm({
    commitmentId,
    question,
    pendingAsk,
    lang,
    busy,
    draft,
    freeOpen,
    multiPicks,
    defaultAnswer,
    defaultBadgeLabel,
    defaultNote,
    onDraftChange,
    onToggleFree,
    onToggleMulti,
    onSubmit,
    onConfirmComplete,
    onFocusChat,
}: {
    commitmentId: string;
    question: string;
    pendingAsk?: DesktopBotTaskPendingAsk;
    lang: string;
    busy: boolean;
    draft: string;
    freeOpen: boolean;
    multiPicks: string[];
    defaultAnswer?: string;
    defaultBadgeLabel?: string;
    defaultNote?: ReactNode;
    onDraftChange: (value: string) => void;
    onToggleFree: (open: boolean) => void;
    onToggleMulti: (option: string) => void;
    onSubmit: (answer: string) => void;
    onConfirmComplete?: () => void;
    onFocusChat?: () => void;
}) {
    const inputRef = useRef<HTMLTextAreaElement | null>(null);
    const options = (pendingAsk?.options || []).map(option => String(option || '').trim()).filter(Boolean);
    const inputType = String(pendingAsk?.input_type || '').trim().toLowerCase();
    const multiAsk = inputType === 'multi_choice';
    const secretAsk = isSecretTaskAsk(inputType);
    const hasOptions = options.length > 0;
    const validMultiPicks = multiAsk ? multiPicks.filter(pick => options.includes(pick)) : [];
    const showInlineComposer = !secretAsk && ((!hasOptions && !onConfirmComplete) || freeOpen);
    const displayQuestion = String(question || pendingAsk?.question || '').trim();

    useEffect(() => {
        if (freeOpen && inputRef.current) {
            inputRef.current.focus();
        }
    }, [freeOpen]);

    const submitDraft = () => {
        const trimmed = draft.trim();
        if (!trimmed || busy) {
            inputRef.current?.focus();
            return;
        }
        onSubmit(trimmed);
    };

    const labels = {
        confirmTitle: localizeText(lang, 'Choices for this task', '任务待确认选项', '任務待確認選項'),
        send: localizeText(lang, 'Send', '发送回复', '發送回覆'),
        sending: localizeText(lang, 'Sending…', '发送中…', '發送中…'),
        sendingHint: localizeText(lang, 'Sending reply…', '正在发送回复…', '正在發送回覆…'),
        confirm: localizeText(lang, 'Confirm', '确认', '確認'),
        confirmComplete: localizeText(lang, 'Mark as done', '确认已完成', '確認已完成'),
        continueReply: localizeText(lang, 'Reply to bot', '继续回复', '繼續回覆'),
        otherAnswer: localizeText(lang, 'Other reply', '其他回复', '其他回覆'),
        cancel: localizeText(lang, 'Cancel', '收起', '收起'),
        placeholder: localizeText(lang, 'Type your reply… (Enter to send, Shift+Enter for newline)', '输入回复内容…（Enter 发送，Shift+Enter 换行）', '輸入回覆內容…（Enter 發送，Shift+Enter 換行）'),
        multiHint: localizeText(lang, 'Select one or more options, then confirm.', '可多选，勾选后点确认发送。', '可多選，勾選後點確認發送。'),
        handoffHint: localizeText(lang, 'After finishing on the desktop, choose below to let the MBot continue.', '在桌面完成操作后，点击下方按钮让 MBot 接着做。', '在桌面完成操作後，點擊下方按鈕讓 MBot 接著做。'),
        secretHint: localizeText(lang, 'This step requires a sensitive credential. Please enter it in the secure card in the chat panel instead of plain text here.', '这一步涉及敏感凭据，请在对话区的安全卡片中填写，不在任务列表明文提交。', '這一步涉及敏感憑據，請在對話區的安全卡片中填寫，不在任務列表明文提交。'),
        goChat: localizeText(lang, 'Reply in chat', '去对话区填写', '去對話區填寫'),
    };

    return (
        <div className="desktop-bot-task__confirm" data-testid={`desktop-bot-task-confirm-${commitmentId}`}>
            {displayQuestion ? (
                <p className="desktop-bot-task__confirm-question" data-testid="desktop-bot-task-question">
                    {displayQuestion}
                </p>
            ) : null}
            {defaultNote}
            {secretAsk ? (
                <div className="desktop-bot-task__confirm-secret" data-testid={`desktop-bot-task-secret-${commitmentId}`}>
                    <p className="desktop-bot-task__confirm-hint">{labels.secretHint}</p>
                    {onFocusChat ? (
                        <button
                            type="button"
                            className="desktop-bot-task__confirm-option desktop-bot-task__confirm-option--other"
                            onClick={onFocusChat}
                        >
                            <span>{labels.goChat}</span>
                        </button>
                    ) : null}
                </div>
            ) : (
                <>
                    {pendingAsk?.handoff_answers && hasOptions ? (
                        <p className="desktop-bot-task__confirm-hint">{labels.handoffHint}</p>
                    ) : multiAsk && hasOptions ? (
                        <p className="desktop-bot-task__confirm-hint">{labels.multiHint}</p>
                    ) : null}
                    {hasOptions || onConfirmComplete ? (
                        <div className="desktop-bot-task__confirm-options" role="group" aria-label={labels.confirmTitle}>
                            {onConfirmComplete ? (
                                <button
                                    type="button"
                                    className="desktop-bot-task__confirm-option desktop-bot-task__confirm-option--send"
                                    data-testid={`desktop-bot-task-complete-${commitmentId}`}
                                    disabled={busy}
                                    onClick={onConfirmComplete}
                                >
                                    <span>{labels.confirmComplete}</span>
                                </button>
                            ) : null}
                            {options.map((option, index) => {
                                const selected = validMultiPicks.includes(option);
                                const showKeyBadge = multiAsk || !optionHasExplicitPrefix(option);
                                return (
                                    <button
                                        key={`${option}:${index}`}
                                        type="button"
                                        className={'desktop-bot-task__confirm-option' + (selected ? ' is-selected' : '') + (option === defaultAnswer ? ' is-default' : '')}
                                        data-testid={`desktop-bot-task-option-${commitmentId}-${index}`}
                                        aria-pressed={multiAsk ? selected : undefined}
                                        disabled={busy}
                                        onClick={() => {
                                            if (!multiAsk) {
                                                onSubmit(option);
                                                return;
                                            }
                                            onToggleMulti(option);
                                        }}
                                    >
                                        {showKeyBadge ? (
                                            <span className="desktop-bot-task__confirm-key" aria-hidden="true">
                                                {multiAsk ? (selected ? '☑' : '☐') : String.fromCharCode(65 + (index % 26))}
                                            </span>
                                        ) : null}
                                        <span>{option}</span>
                                        {option === defaultAnswer ? (
                                            <span className="desktop-bot-task__confirm-default" data-testid={`desktop-bot-task-default-badge-${commitmentId}-${index}`}>{defaultBadgeLabel || localizeText(lang, 'Default', '默认', '預設')}</span>
                                        ) : null}
                                    </button>
                                );
                            })}
                            {multiAsk ? (
                                <button
                                    type="button"
                                    className="desktop-bot-task__confirm-option desktop-bot-task__confirm-option--send"
                                    data-testid={`desktop-bot-task-send-${commitmentId}`}
                                    disabled={busy || validMultiPicks.length === 0}
                                    onClick={() => {
                                        if (validMultiPicks.length > 0) onSubmit(validMultiPicks.join('；'));
                                    }}
                                >
                                    <span>
                                        {busy ? labels.sending : (validMultiPicks.length > 0 ? `${labels.confirm} (${validMultiPicks.length})` : labels.confirm)}
                                    </span>
                                </button>
                            ) : null}
                            {!freeOpen ? (
                                <button
                                    type="button"
                                    className="desktop-bot-task__confirm-option desktop-bot-task__confirm-option--other"
                                    data-testid={`desktop-bot-task-other-${commitmentId}`}
                                    disabled={busy}
                                    onClick={() => onToggleFree(true)}
                                >
                                    <span>{hasOptions ? labels.otherAnswer : labels.continueReply}</span>
                                </button>
                            ) : null}
                        </div>
                    ) : null}
                    {showInlineComposer ? (
                        <div className="desktop-bot-task__reply-box" data-testid={`desktop-bot-task-reply-box-${commitmentId}`}>
                            <textarea
                                ref={inputRef}
                                className="desktop-bot-task__reply-input"
                                data-testid={`desktop-bot-task-input-${commitmentId}`}
                                rows={2}
                                value={draft}
                                disabled={busy}
                                placeholder={labels.placeholder}
                                onChange={event => onDraftChange(event.target.value)}
                                onKeyDown={event => {
                                    if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing && event.keyCode !== 229) {
                                        event.preventDefault();
                                        submitDraft();
                                    } else if (event.key === 'Escape' && (hasOptions || onConfirmComplete)) {
                                        event.preventDefault();
                                        onToggleFree(false);
                                    }
                                }}
                            />
                            <div className="desktop-bot-task__reply-actions">
                                {hasOptions || onConfirmComplete ? (
                                    <button
                                        type="button"
                                        className="desktop-bot-task__reply-cancel"
                                        disabled={busy}
                                        onClick={() => onToggleFree(false)}
                                    >
                                        {labels.cancel}
                                    </button>
                                ) : null}
                                <button
                                    type="button"
                                    className="desktop-bot-task__reply-submit"
                                    data-testid={!hasOptions && !onConfirmComplete ? `desktop-bot-task-other-${commitmentId}` : `desktop-bot-task-submit-${commitmentId}`}
                                    disabled={busy || !draft.trim()}
                                    onClick={submitDraft}
                                >
                                    <span>{busy ? labels.sending : labels.send}</span>
                                </button>
                            </div>
                        </div>
                    ) : null}
                    {busy ? (
                        <p className="desktop-bot-task__confirm-hint" role="status" data-testid={`desktop-bot-task-sending-${commitmentId}`}>
                            {labels.sendingHint}
                        </p>
                    ) : null}
                </>
            )}
        </div>
    );
}
