import { useEffect, useState } from 'react';
import { EventsOn } from '../../../wailsjs/runtime';
import { AnswerLocalACPPermission, GetPendingLocalACPPermissions } from '../../../wailsjs/go/main/App';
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

/**
 * A permission request raised by a local ACP agent (for example Antigravity)
 * during a cloud-bot session. It is answered here, on this computer, and
 * never forwarded to the cloud. No answer before the deadline is refused.
 */
export function LocalACPPermissionPrompt({ lang }: { lang: string }) {
    const [queue, setQueue] = useState<LocalACPPermissionPromptData[]>([]);
    const [now, setNow] = useState(() => Date.now());
    const [seen] = useState(() => new Map<string, number>());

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
    const answer = (optionID: string, cancelled: boolean) => {
        seen.delete(p.id);
        setQueue((q) => q.filter((x) => x.id !== p.id));
        void AnswerLocalACPPermission(p.id, optionID, cancelled).catch(() => {});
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
                </div>
                <div className="modal-footer custom-dialog__footer">
                    <button type="button" className="btn-secondary" data-testid="local-acp-deny" onClick={() => answer('', true)}>
                        {L('Refuse', '拒绝', '拒絕')}
                    </button>
                    {(p.options || []).map((opt) => (
                        <button
                            key={opt.option_id}
                            type="button"
                            className={(opt.kind || '').startsWith('allow') ? 'btn-primary' : 'btn-secondary'}
                            data-testid={'local-acp-option-' + opt.option_id}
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
