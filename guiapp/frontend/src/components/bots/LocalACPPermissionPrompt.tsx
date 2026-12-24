import { useEffect, useState } from 'react';
import { EventsOn } from '../../../wailsjs/runtime';
import { AllowLocalACPSessionFullControl, AnswerLocalACPPermission, GetPendingLocalACPPermissions } from '../../../wailsjs/go/main/App';
import { localizeText } from '../../i18n';
import { startVisibleInterval } from '../../utils/visibleInterval';

export type LocalACPPermissionOption = {
    option_id: string;
    name?: string;
    kind?: string;
};

export type LocalACPPermissionPromptData = {
    id: string;
    target_id: string;
    target_name: string;
    tool_name?: string;
    session_id?: string;
    tool_call_id?: string;
    summary?: string;
    options: LocalACPPermissionOption[];
    bot_id?: string;
    bot_name?: string;
    run_id?: string;
    seconds: number;
    created_at?: string;
};

function isAllowOption(opt: LocalACPPermissionOption): boolean {
    return (opt.kind || '').trim().toLowerCase().startsWith('allow');
}

function isRejectOption(opt: LocalACPPermissionOption): boolean {
    return (opt.kind || '').trim().toLowerCase().startsWith('reject');
}

/**
 * A permission request raised by a local ACP agent (for example Antigravity)
 * during a cloud-bot session. It is answered here, on this computer, and
 * never forwarded to the cloud. No answer before the deadline is refused.
 */
export function LocalACPPermissionPrompt({ lang }: { lang: string }) {
    const [queue, setQueue] = useState<LocalACPPermissionPromptData[]>([]);
    const [now, setNow] = useState(() => Date.now());
    const [seen] = useState(() => new Map<string, number>());
    const [sessionFullBusy, setSessionFullBusy] = useState(false);
    const [sessionFullError, setSessionFullError] = useState('');

    useEffect(() => {
        const add = (p: LocalACPPermissionPromptData) => {
            if (!p || !p.id) return;
            if (!seen.has(p.id)) seen.set(p.id, Date.now());
            setNow(Date.now());
            setQueue((q) => (q.some((x) => x.id === p.id) ? q : [...q, p]));
        };
        GetPendingLocalACPPermissions().then((list: any) => (list || []).forEach(add)).catch(() => {});
        const offAsk = EventsOn('local-acp-permission-prompt', add);
        const offDone = EventsOn('local-acp-permission-prompt-done', (id: string) => {
            seen.delete(id);
            setQueue((q) => q.filter((x) => x.id !== id));
        });
        return () => { offAsk(); offDone(); };
    }, [seen]);

    const hasPending = queue.length > 0;
    useEffect(() => {
        if (!hasPending) return;
        return startVisibleInterval(() => setNow(Date.now()), 1000);
    }, [hasPending]);

    const currentID = queue[0]?.id;
    useEffect(() => { setSessionFullError(''); }, [currentID]);

    const p = queue[0];
    if (!p) return null;
    const L = (en: string, zh: string, hant?: string) => localizeText(lang, en, zh, hant ?? zh);
    const target = (p.target_name || p.target_id || 'ACP').trim();
    const who = (p.bot_name || '').trim() || 'MBot';
    const tool = (p.tool_name || '').trim();
    const seconds = p.seconds || 120;
    const createdMs = p.created_at ? Date.parse(p.created_at) : NaN;
    const deadline = (Number.isFinite(createdMs) ? createdMs : (seen.get(p.id) || now)) + seconds * 1000;
    const left = Math.max(0, Math.ceil((deadline - now) / 1000));
    const options = p.options || [];
    const hasRejectOption = options.some(isRejectOption);
    const hasAllowOption = options.some(isAllowOption);
    // Keep reject/secondary buttons on the left and allow/primary buttons on the right.
    const orderedOptions = [
        ...options.filter((opt) => !isAllowOption(opt)),
        ...options.filter(isAllowOption),
    ];
    const answer = (optionID: string, cancelled: boolean) => {
        if (sessionFullBusy) return;
        seen.delete(p.id);
        setQueue((q) => q.filter((x) => x.id !== p.id));
        void AnswerLocalACPPermission(p.id, optionID, cancelled).catch(() => {});
    };
    const allowSessionFullControl = async () => {
        if (sessionFullBusy) return;
        setSessionFullBusy(true);
        setSessionFullError('');
        try {
            await AllowLocalACPSessionFullControl(p.id);
            seen.delete(p.id);
            setQueue((q) => q.filter((x) => x.id !== p.id));
        } catch (error) {
            setSessionFullError(error instanceof Error ? error.message : String(error));
        } finally {
            setSessionFullBusy(false);
        }
    };
    const title = L(
        'Allow "' + target + '" to run this action on this computer?',
        '允许「' + target + '」在这台电脑上执行此操作吗？',
        '允許「' + target + '」在這台電腦上執行此操作嗎？',
    );
    return (
        <div className="modal-backdrop custom-dialog-backdrop bot-local-prompt-backdrop" data-testid="local-acp-permission">
            <div className="modal-content custom-dialog bot-local-prompt" role="alertdialog" aria-modal="true" aria-label={title}>
                <div className="modal-header custom-dialog__header">
                    <h3 className="custom-dialog__title">{title}</h3>
                </div>
                <div className="modal-body custom-dialog__body">
                    <p className="bot-local-prompt__action">
                        {L(
                            who + ' asks through the local ACP target "' + target + '".',
                            who + ' 通过本机 ACP 目标「' + target + '」请求：',
                            who + ' 透過本機 ACP 目標「' + target + '」請求：',
                        )}{tool ? ' ' + tool : ''}
                    </p>
                    {p.summary ? <pre className="settings-help-text" style={{ whiteSpace: 'pre-wrap' }}>{p.summary}</pre> : null}
                    <p className="bot-llm-dialog__subhint">
                        {L('No answer in ' + left + 's counts as refused.', left + ' 秒内不回答视为拒绝。', left + ' 秒內不回答視為拒絕。')}
                        {queue.length > 1 ? ' (+' + (queue.length - 1) + ')' : ''}
                    </p>
                    {hasAllowOption ? (
                        <p className="bot-llm-dialog__subhint">
                            <button
                                type="button"
                                className="btn-link"
                                data-testid="local-acp-session-full"
                                disabled={sessionFullBusy}
                                onClick={() => { void allowSessionFullControl(); }}
                            >
                                {L('Switch this session to full control', '当前会话改为完全控制', '目前工作階段改為完全控制')}
                            </button>
                            {L(' Allow this and later actions in the current session without asking.', ' 本次会话后续操作不再询问，仅对当前会话生效。', ' 本次工作階段後續操作不再詢問，僅對目前工作階段生效。')}
                        </p>
                    ) : null}
                    {sessionFullError ? <p className="bot-llm-dialog__notice" role="status">{sessionFullError}</p> : null}
                </div>
                <div className="modal-footer custom-dialog__footer">
                    {!hasRejectOption ? (
                        <button type="button" className="btn-secondary" data-testid="local-acp-deny" disabled={sessionFullBusy} onClick={() => answer('', true)}>
                            {L('Refuse', '拒绝', '拒絕')}
                        </button>
                    ) : null}
                    {orderedOptions.map((opt) => (
                        <button
                            key={opt.option_id}
                            type="button"
                            className={isAllowOption(opt) ? 'btn-primary' : 'btn-secondary'}
                            data-testid={'local-acp-option-' + opt.option_id}
                            disabled={sessionFullBusy}
                            onClick={() => answer(opt.option_id, false)}
                        >
                            {opt.name || opt.option_id}
                        </button>
                    ))}
                </div>
            </div>
        </div>
    );
}
