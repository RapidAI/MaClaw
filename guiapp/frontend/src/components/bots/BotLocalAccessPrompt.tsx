import { useEffect, useState } from 'react';
import { EventsOn } from '../../../wailsjs/runtime';
import { AnswerBotLocalAccessPrompt, GetBotLocalAccess, GetPendingBotLocalAccessPrompts, SaveBotLocalAccess } from '../../../wailsjs/go/main/App';
import { localizeText } from '../../i18n';
import { startVisibleInterval } from '../../utils/visibleInterval';
import { formatBytes, promptCallerName, type BotLocalAccessPrompt as Prompt, type BotLocalAccessState } from './botLocalAccess';

/**
 * The question a cloud bot raises before it touches something new on this
 * computer. Mounted once at the app root so it shows on any page. No answer
 * before the deadline counts as no.
 */
export function BotLocalAccessPrompt({ lang }: { lang: string }) {
    const [queue, setQueue] = useState<Prompt[]>([]);
    const [now, setNow] = useState(() => Date.now());
    const [seen] = useState(() => new Map<string, number>());
    const [fullBusy, setFullBusy] = useState(false);
    const [fullError, setFullError] = useState('');

    useEffect(() => {
        const add = (p: Prompt) => {
            if (!p?.id) return;
            if (!seen.has(p.id)) seen.set(p.id, Date.now());
            // The countdown reads `now`, and this component stays mounted at
            // the app root, so `now` can be hours old by the time a prompt
            // arrives. Refresh it with the prompt so the first render of the
            // new prompt already shows the right remaining time.
            setNow(Date.now());
            setQueue(q => (q.some(x => x.id === p.id) ? q : [...q, p]));
        };
        GetPendingBotLocalAccessPrompts().then((list: Prompt[]) => (list || []).forEach(add)).catch(() => {});
        const offAsk = EventsOn('bot-local-access-prompt', add);
        const offDone = EventsOn('bot-local-access-prompt-done', (id: string) => {
            seen.delete(id);
            setQueue(q => q.filter(x => x.id !== id));
        });
        return () => { offAsk(); offDone(); };
    }, [seen]);

    // The countdown only needs a tick while a prompt is on screen. The timer
    // used to run for the whole mount even with an empty queue, so it
    // re-rendered this component once a second for nothing.
    const hasPending = queue.length > 0;
    useEffect(() => {
        if (!hasPending) return;
        return startVisibleInterval(() => setNow(Date.now()), 1000);
    }, [hasPending]);

    const currentID = queue[0]?.id;
    useEffect(() => { setFullError(''); }, [currentID]);

    const p = queue[0];
    if (!p) return null;
    const L = (en: string, zh: string, hant?: string) => localizeText(lang, en, zh, hant);
    // The question has to say who is asking: the cloud agent is a
    // different party from the MBot, and the person decides for both.
    const who = promptCallerName(p, lang);
    const action = p.kind === 'network'
        ? L(`${who} wants to connect to ${p.target} through this computer`, `${who} 想经由这台电脑连接 ${p.target}`, `${who} 想經由這台電腦連線 ${p.target}`)
        : p.kind === 'acp'
            ? (p.acp_target && p.acp_target !== 'maclaw' && p.target
                ? L(`${who} wants to use ${p.target} on this computer`, `${who} 想使用这台电脑上的${p.target}`, `${who} 想使用這台電腦上的${p.target}`)
                : L(`${who} wants to use the local ACP agent (programming tool) on this computer`, `${who} 想使用这台电脑上的本地 ACP（编程工具）`, `${who} 想使用這台電腦上的本機 ACP（程式設計工具）`))
            : p.kind === 'write'
            ? L(`${who} wants to save a file here: ${p.target}`, `${who} 想把文件保存到：${p.target}`, `${who} 想把檔案儲存到：${p.target}`)
            : p.kind === 'list'
                ? L(`${who} wants to see the folder ${p.target}`, `${who} 想查看文件夹 ${p.target}`, `${who} 想查看資料夾 ${p.target}`)
                : p.kind === 'mcp'
                    ? L(`${who} wants to use the local MCP server ${p.target}`, `${who} 想使用这台电脑上的本地 MCP 服务 ${p.target}`, `${who} 想使用這台電腦上的本機 MCP 服務 ${p.target}`)
                    : L(`${who} wants to copy ${p.target} to its cloud desktop`, `${who} 想把 ${p.target} 复制到云端电脑`, `${who} 想把 ${p.target} 複製到雲端電腦`);
    const notes: string[] = [];
    if (p.outside) notes.push(L('This is outside the folders you allowed.', '这个位置不在你允许的文件夹里。', '這個位置不在你允許的資料夾裡。'));
    if (p.local) notes.push(L('This is a service on this computer itself.', '这是本机自身的服务。', '這是本機自身的服務。'));
    else if (p.kind === 'network' && !p.private) notes.push(L('This is a public internet address.', '这是公网地址。', '這是公網位址。'));
    if (p.size) notes.push(formatBytes(p.size));
    const left = Math.max(0, Math.ceil(((seen.get(p.id) || now) + (p.seconds || 120) * 1000 - now) / 1000));
    const answer = (a: 'deny' | 'once' | 'always') => {
        if (fullBusy) return;
        setQueue(q => q.filter(x => x.id !== p.id));
        void AnswerBotLocalAccessPrompt(p.id, a).catch(() => {});
    };
    const allowFull = async () => {
        if (fullBusy) return;
        setFullBusy(true);
        setFullError('');
        try {
            const state: BotLocalAccessState = await GetBotLocalAccess();
            if (!state?.settings) throw new Error(L('Could not read the current permission.', '读不到当前权限。', '讀不到目前權限。'));
            await SaveBotLocalAccess({
                ...state.settings,
                permission: 'full',
                callers: {
                    ...(state.settings.callers || {}),
                    mbot: { files: 'full', network: 'full' },
                },
            });
            setQueue(q => q.filter(x => x.id !== p.id));
        } catch (error) {
            setFullError(error instanceof Error ? error.message : String(error));
        } finally {
            setFullBusy(false);
        }
    };
    return (
        <div className="modal-backdrop custom-dialog-backdrop bot-local-prompt-backdrop" data-testid="bot-local-prompt">
            <div className="modal-content custom-dialog bot-local-prompt" role="alertdialog" aria-modal="true" aria-label={action}>
                <div className="modal-header custom-dialog__header">
                    <h3 className="custom-dialog__title">{L('Allow access to this computer?', '允许访问这台电脑吗？', '允許存取這台電腦嗎？')}</h3>
                </div>
                <div className="modal-body custom-dialog__body">
                    <p className="bot-local-prompt__action">{action}</p>
                    {p.remote ? <p className="bot-llm-dialog__subhint">{L('Cloud side:', '云端位置：', '雲端位置：')} {p.remote}</p> : null}
                    {notes.length ? <p className="bot-llm-dialog__subhint">{notes.join(' · ')}</p> : null}
                    <p className="bot-llm-dialog__subhint">{L(`No answer in ${left}s counts as no.`, `${left} 秒内不回答视为拒绝。`, `${left} 秒內不回答視為拒絕。`)}{queue.length > 1 ? ` (+${queue.length - 1})` : ''}</p>
                    {p.caller !== 'cloud-agent' ? (
                        <p className="bot-llm-dialog__subhint">
                            <button type="button" className="btn-link" data-testid="bot-local-full" disabled={fullBusy} onClick={() => { void allowFull(); }}>{L('Switch to full control', '改为完全控制', '改為完全控制')}</button>
                            {L(' Later writes and local access will not ask.', ' 之后写入和访问本地资源都不再询问。', ' 之後寫入和存取本機資源都不再詢問。')}
                        </p>
                    ) : null}
                    {fullError ? <p className="bot-llm-dialog__notice" role="status">{fullError}</p> : null}
                </div>
                <div className="modal-footer custom-dialog__footer">
                    <button type="button" className="btn-secondary" data-testid="bot-local-deny" disabled={fullBusy} onClick={() => answer('deny')}>{L('Deny', '拒绝', '拒絕')}</button>
                    <button type="button" className="btn-secondary" data-testid="bot-local-once" disabled={fullBusy} onClick={() => answer('once')}>{L('Allow once', '允许本次', '允許本次')}</button>
                    <button type="button" className="btn-primary" data-testid="bot-local-always" disabled={fullBusy} onClick={() => answer('always')}>{L('Always allow', '始终允许', '始終允許')}</button>
                </div>
            </div>
        </div>
    );
}
