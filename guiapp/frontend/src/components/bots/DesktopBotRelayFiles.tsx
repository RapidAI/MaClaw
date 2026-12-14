import { useCallback, useEffect, useRef, useState } from 'react';
import { EventsOn } from '../../../wailsjs/runtime';
import { ListDesktopBotRelayFiles, OpenFileOrShowInFolder, ShowItemInFolder } from '../../../wailsjs/go/main/App';
import { localizeText } from '../../i18n';
import { formatArtifactWhen } from './botFileArtifacts';
import { formatBytes } from './botLocalAccess';

/**
 * One file the local relay moved for a bot: a cloud file that landed on this
 * computer, or a local file the relay sent up. The list comes from the log
 * the app keeps on this computer, so the file is still here after a restart.
 */
export type BotRelayFile = {
    id: string;
    bot_id: string;
    bot_name?: string;
    run_id?: string;
    direction: 'to_local' | 'to_cloud' | string;
    name?: string;
    local_path?: string;
    remote?: string;
    size?: number;
    done?: number;
    state?: string;
    error?: string;
    at?: string;
    missing?: boolean;
};

export type RelayFileLabels = {
    name: string;
    direction: string;
    size: string;
    time: string;
    empty: string;
    hint: string;
    missing: string;
};

/** mergeRelayFile puts the newest report of one transfer first. */
function mergeRelayFile(list: BotRelayFile[], ev: BotRelayFile): BotRelayFile[] {
    const rest = list.filter(item => item.id !== ev.id);
    return [{ ...ev }, ...rest];
}

/**
 * The relay files of one bot, as the detail panel's relay tab.
 *
 * The saved log is the list. A live transfer report is merged in so the
 * bytes moving show up at once, and the log is read again when the transfer
 * ends: only then does the record know the file's path.
 */
export function DesktopBotRelayFiles({ botId, lang, labels }: { botId: string; lang: string; labels: RelayFileLabels }) {
    const [rows, setRows] = useState<BotRelayFile[]>([]);
    const [notice, setNotice] = useState('');
    const reloadTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
    // The bot can change while a read is in flight; the answer for the old
    // bot must not land on the new one.
    const botIdRef = useRef(botId);
    botIdRef.current = botId;

    const load = useCallback(async () => {
        const forBot = botId;
        try {
            const list = await ListDesktopBotRelayFiles(forBot);
            if (botIdRef.current !== forBot) return;
            setRows(Array.isArray(list) ? (list as BotRelayFile[]) : []);
            setNotice('');
        } catch {
            if (botIdRef.current !== forBot) return;
            setNotice(localizeText(lang, 'Could not read the relay log.', '读不到中继记录。', '讀不到中繼記錄。'));
        }
    }, [botId, lang]);

    useEffect(() => {
        void load();
    }, [load]);

    useEffect(() => {
        const off = EventsOn('desktop-bot-local-transfer', (ev: BotRelayFile) => {
            if (!ev || !ev.id || ev.bot_id !== botId) return;
            // Show the transfer while it runs; the log answers with the
            // finished file a moment later.
            setRows(list => mergeRelayFile(list, ev));
            if (ev.state && ev.state !== 'running') {
                if (reloadTimer.current) clearTimeout(reloadTimer.current);
                reloadTimer.current = setTimeout(() => { void load(); }, 250);
            }
        });
        return () => {
            off();
            if (reloadTimer.current) clearTimeout(reloadTimer.current);
        };
    }, [botId, load]);

    const L = (en: string, zh: string, hant?: string) => localizeText(lang, en, zh, hant);
    const open = (path: string) => {
        void OpenFileOrShowInFolder(path).catch(() => ShowItemInFolder(path));
    };
    return (
        <div className="desktop-bot-panel__relay" id="desktop-bot-relay" data-testid="desktop-bot-relay" role="tabpanel" aria-labelledby="desktop-bot-tab-relay">
            <p className="desktop-bot-relay__hint" data-testid="desktop-bot-relay-hint">{labels.hint}</p>
            {notice ? <p className="desktop-bot-panel__empty is-error" role="alert">{notice}</p> : null}
            {rows.length === 0 ? (
                <p className="desktop-bot-panel__empty" data-testid="desktop-bot-relay-empty">{labels.empty}</p>
            ) : (
                <table className="desktop-bot-artifacts desktop-bot-relay" data-testid="desktop-bot-relay-table">
                    <thead>
                        <tr>
                            <th scope="col">{labels.name}</th>
                            <th scope="col">{labels.direction}</th>
                            <th scope="col">{labels.size}</th>
                            <th scope="col">{labels.time}</th>
                        </tr>
                    </thead>
                    <tbody>
                        {rows.map(row => {
                            const name = row.name || relayFileName(row);
                            const direction = row.direction === 'to_cloud' ? L('to cloud', '传到云端', '傳到雲端') : L('to this computer', '存到本机', '存到本機');
                            const size = row.state === 'running' && row.size
                                ? `${Math.min(100, Math.floor((Number(row.done || 0) / row.size) * 100))}%`
                                : formatBytes(row.size || row.done);
                            const when = formatArtifactWhen(Date.parse(String(row.at || '')));
                            const openable = row.direction === 'to_local' && !!row.local_path && !row.missing && row.state !== 'failed';
                            return (
                                <tr key={row.id} className="desktop-bot-artifacts__row" data-testid="desktop-bot-relay-row" aria-label={name}>
                                    <td>
                                        {openable
                                            ? <button type="button" className="btn-link desktop-bot-artifacts__name" title={row.local_path || name} onClick={() => open(row.local_path as string)}>{name}</button>
                                            : <span className="desktop-bot-artifacts__name" title={row.local_path || name}>{name}</span>}
                                        {row.missing ? <span className="desktop-bot-relay__note">{labels.missing}</span> : null}
                                        {row.state === 'failed' && row.error ? <span className="desktop-bot-relay__note">{row.error}</span> : null}
                                    </td>
                                    <td className="desktop-bot-artifacts__meta">{direction}</td>
                                    <td className="desktop-bot-artifacts__meta">{size || '—'}</td>
                                    <td className="desktop-bot-artifacts__meta">{when || '—'}</td>
                                </tr>
                            );
                        })}
                    </tbody>
                </table>
            )}
        </div>
    );
}

// relayFileName is the name of a file the relay did not name: the last part
// of its path on this computer.
function relayFileName(row: BotRelayFile): string {
    const path = String(row.local_path || '').replace(/\\/g, '/');
    const parts = path.split('/').filter(Boolean);
    return parts[parts.length - 1] || path || String(row.remote || '');
}
