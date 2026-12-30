import React, { useCallback, useEffect, useRef, useState } from 'react';
import {
    CreateDesktopBotProjectNote,
    DeleteDesktopBotProjectNote,
    ListDesktopBotProjectNotes,
    RestoreDesktopBotProjectNote,
    UpdateDesktopBotProjectNote,
} from '../../../wailsjs/go/main/App';

export type ProjectNoteItem = {
    id: string;
    scope_type: 'project' | 'bot';
    scope_id: string;
    category: 'rule' | 'decision' | 'pitfall' | 'reference';
    title: string;
    summary: string;
    content: string;
    pinned: boolean;
    status: string;
    version: number;
    edited_by: string;
    source_bot_id?: string;
    updated_at: number;
};

export type ProjectItem = {
    id: string;
    display_name: string;
    primary_repo?: string;
    active_notes: number;
};

type Props = {
    botId: string;
    lang: string;
};

function tr(lang: string, en: string, zhHans: string, zhHant: string): string {
    if (lang.startsWith('en')) return en;
    if (lang.includes('Hant') || lang === 'zh-TW' || lang === 'zh-HK') return zhHant;
    return zhHans;
}

export function DesktopBotProjectNotes({ botId, lang }: Props) {
    const [notes, setNotes] = useState<ProjectNoteItem[]>([]);
    const [projects, setProjects] = useState<ProjectItem[]>([]);
    const [selectedProjectId, setSelectedProjectId] = useState<string>('');
    const [query, setQuery] = useState('');
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState('');
    const [lastArchivedId, setLastArchivedId] = useState('');

    // New note form state
    const [adding, setAdding] = useState(false);
    const [newTitle, setNewTitle] = useState('');
    const [newSummary, setNewSummary] = useState('');
    const [newCategory, setNewCategory] = useState<'rule' | 'decision' | 'pitfall' | 'reference'>('rule');
    const [newProjectName, setNewProjectName] = useState('');
    const [newPinned, setNewPinned] = useState(true);

    // Inline edit state
    const [editingId, setEditingId] = useState('');
    const [editTitle, setEditTitle] = useState('');
    const [editSummary, setEditSummary] = useState('');
    const reqSeqRef = useRef(0);

    // Reset transient edit/undo state when switching bots.
    useEffect(() => {
        setEditingId('');
        setLastArchivedId('');
        setAdding(false);
        setError('');
    }, [botId]);

    const load = useCallback(async (pid: string, q: string) => {
        const seq = ++reqSeqRef.current;
        setLoading(true);
        setError('');
        try {
            const snap = await ListDesktopBotProjectNotes(botId, pid, q);
            if (seq !== reqSeqRef.current) return;
            setNotes(Array.isArray(snap?.notes) ? snap.notes : []);
            setProjects(Array.isArray(snap?.projects) ? snap.projects : []);
        } catch (err) {
            if (seq !== reqSeqRef.current) return;
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            if (seq === reqSeqRef.current) {
                setLoading(false);
            }
        }
    }, [botId]);

    useEffect(() => {
        const delay = query.trim() ? 200 : 0;
        const timer = window.setTimeout(() => {
            void load(selectedProjectId, query);
        }, delay);
        return () => window.clearTimeout(timer);
    }, [load, selectedProjectId, query]);

    const handleCreate = async (e: React.FormEvent) => {
        e.preventDefault();
        if (!newTitle.trim()) return;
        setError('');
        try {
            const scopeType = selectedProjectId || newProjectName.trim() ? 'project' : 'bot';
            await CreateDesktopBotProjectNote({
                scope_type: scopeType,
                project_id: selectedProjectId,
                project_name: selectedProjectId ? '' : newProjectName.trim(),
                bot_id: botId,
                category: newCategory,
                title: newTitle.trim(),
                summary: newSummary.trim() || newTitle.trim(),
                content: newSummary.trim() || newTitle.trim(),
                pinned: newPinned,
            });
            setNewTitle('');
            setNewSummary('');
            setNewProjectName('');
            setAdding(false);
            await load(selectedProjectId, query);
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        }
    };

    const handleTogglePin = async (note: ProjectNoteItem) => {
        try {
            await UpdateDesktopBotProjectNote(note.id, {
                bot_id: botId,
                expected_version: note.version,
                pinned: !note.pinned,
            });
            await load(selectedProjectId, query);
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        }
    };

    const handleSaveEdit = async (note: ProjectNoteItem) => {
        if (!editTitle.trim()) return;
        try {
            await UpdateDesktopBotProjectNote(note.id, {
                bot_id: botId,
                expected_version: note.version,
                title: editTitle.trim(),
                summary: editSummary.trim() || editTitle.trim(),
                content: editSummary.trim() || editTitle.trim(),
            });
            setEditingId('');
            await load(selectedProjectId, query);
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        }
    };

    const handleDelete = async (note: ProjectNoteItem) => {
        try {
            await DeleteDesktopBotProjectNote(note.id, botId);
            setLastArchivedId(note.id);
            await load(selectedProjectId, query);
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        }
    };

    const handleRestore = async () => {
        if (!lastArchivedId) return;
        try {
            await RestoreDesktopBotProjectNote(lastArchivedId, botId);
            setLastArchivedId('');
            await load(selectedProjectId, query);
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        }
    };

    return (
        <div
            className="desktop-bot-panel__notes"
            id="desktop-bot-notes"
            data-testid="desktop-bot-notes"
            role="tabpanel"
            aria-labelledby="desktop-bot-tab-notes"
            style={{ display: 'flex', flexDirection: 'column', gap: 10, padding: '8px 2px' }}
        >
            <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', alignItems: 'center' }}>
                <select
                    aria-label={tr(lang, 'Filter project', '筛选项目', '篩選專案')}
                    value={selectedProjectId}
                    onChange={e => setSelectedProjectId(e.target.value)}
                    style={{ flex: '1 1 120px', fontSize: 12, padding: '4px 6px', borderRadius: 6 }}
                >
                    <option value="">{tr(lang, 'This bot notes', '本 Bot 笔记', '本 Bot 筆記')}</option>
                    {projects.map(p => (
                        <option key={p.id} value={p.id}>
                            {p.display_name}{p.primary_repo && p.primary_repo !== p.display_name ? ` (${p.primary_repo})` : ''} ({p.active_notes})
                        </option>
                    ))}
                </select>
                <input
                    type="search"
                    value={query}
                    onChange={e => setQuery(e.target.value)}
                    placeholder={tr(lang, 'Search notes…', '搜索笔记…', '搜尋筆記…')}
                    style={{ flex: '1 1 120px', fontSize: 12, padding: '4px 8px', borderRadius: 6 }}
                />
                <button
                    type="button"
                    data-testid="desktop-bot-notes-add"
                    onClick={() => setAdding(v => !v)}
                    style={{ fontSize: 12, padding: '4px 10px', borderRadius: 6 }}
                >
                    {adding ? tr(lang, 'Cancel', '取消', '取消') : tr(lang, '+ Note', '+ 记一条', '+ 記一條')}
                </button>
            </div>

            {lastArchivedId ? (
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 12, padding: '6px 8px', borderRadius: 6, background: 'rgba(0,0,0,0.05)' }}>
                    <span>{tr(lang, 'Note archived (restorable for 30 days).', '笔记已归档（30 天内可撤销）。', '筆記已封存（30 天內可復原）。')}</span>
                    <button type="button" onClick={() => void handleRestore()} style={{ fontSize: 12 }}>
                        {tr(lang, 'Undo', '撤销', '復原')}
                    </button>
                </div>
            ) : null}

            {error ? (
                <div style={{ fontSize: 12, color: '#b42318' }}>{error}</div>
            ) : null}

            {adding ? (
                <form onSubmit={e => void handleCreate(e)} style={{ display: 'flex', flexDirection: 'column', gap: 6, padding: 8, borderRadius: 8, border: '1px solid rgba(0,0,0,0.12)' }}>
                    {!selectedProjectId ? (
                        <input
                            type="text"
                            value={newProjectName}
                            onChange={e => setNewProjectName(e.target.value)}
                            placeholder={tr(lang, 'Project name or owner/repo (leave blank for bot-only)', '项目名或 owner/repo（留空则仅本 Bot 可见）', '專案名或 owner/repo（留空則僅本 Bot 可見）')}
                            style={{ fontSize: 12, padding: '5px 8px', borderRadius: 6 }}
                        />
                    ) : null}
                    <input
                        type="text"
                        required
                        value={newTitle}
                        onChange={e => setNewTitle(e.target.value)}
                        placeholder={tr(lang, 'Rule or decision title', '规则 / 决策标题', '規則 / 決策標題')}
                        style={{ fontSize: 12, padding: '5px 8px', borderRadius: 6 }}
                    />
                    <textarea
                        rows={2}
                        value={newSummary}
                        onChange={e => setNewSummary(e.target.value)}
                        placeholder={tr(lang, 'Concise rule summary injected into future turns', '简明规则说明（将自动注入后续轮次）', '簡明規則說明（將自動注入後續輪次）')}
                        style={{ fontSize: 12, padding: '5px 8px', borderRadius: 6, resize: 'vertical' }}
                    />
                    <div style={{ display: 'flex', gap: 8, alignItems: 'center', justifyContent: 'space-between' }}>
                        <select value={newCategory} onChange={e => setNewCategory(e.target.value as 'rule' | 'decision' | 'pitfall' | 'reference')} style={{ fontSize: 12, padding: '3px 6px', borderRadius: 6 }}>
                            <option value="rule">{tr(lang, 'Rule', '硬规则', '硬規則')}</option>
                            <option value="decision">{tr(lang, 'Decision', '设计决策', '設計決策')}</option>
                            <option value="pitfall">{tr(lang, 'Pitfall', '踩坑记录', '踩坑記錄')}</option>
                            <option value="reference">{tr(lang, 'Reference', '参考资料', '參考資料')}</option>
                        </select>
                        <label style={{ fontSize: 12, display: 'flex', alignItems: 'center', gap: 4 }}>
                            <input type="checkbox" checked={newPinned} onChange={e => setNewPinned(e.target.checked)} />
                            {tr(lang, 'Pin', '置顶', '置頂')}
                        </label>
                        <button type="submit" style={{ fontSize: 12, padding: '4px 12px', borderRadius: 6 }}>
                            {tr(lang, 'Save', '保存', '儲存')}
                        </button>
                    </div>
                </form>
            ) : null}

            {loading ? (
                <div style={{ fontSize: 12, opacity: 0.7 }}>{tr(lang, 'Loading…', '加载中…', '載入中…')}</div>
            ) : notes.length === 0 ? (
                <div style={{ fontSize: 12, opacity: 0.7, padding: '12px 4px' }}>
                    {tr(
                        lang,
                        'No project notes yet. Rules you agree on in chat are saved here and shared across bots on the same project.',
                        '还没有项目笔记。你在对话中定下的项目规则会自动记在这里，同项目下的所有 MBot 实时共享。',
                        '還沒有專案筆記。你在對話中定下的專案規則會自動記在這裡，同專案下的所有 MBot 即時共享。',
                    )}
                </div>
            ) : (
                <ul style={{ listStyle: 'none', margin: 0, padding: 0, display: 'flex', flexDirection: 'column', gap: 8 }}>
                    {notes.map(note => (
                        <li
                            key={note.id}
                            data-testid={`desktop-bot-note-${note.id}`}
                            style={{ padding: 8, borderRadius: 8, border: '1px solid rgba(0,0,0,0.1)', display: 'flex', flexDirection: 'column', gap: 4 }}
                        >
                            {editingId === note.id ? (
                                <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                                    <input
                                        type="text"
                                        value={editTitle}
                                        onChange={e => setEditTitle(e.target.value)}
                                        style={{ fontSize: 12, padding: '4px 6px', borderRadius: 4 }}
                                    />
                                    <textarea
                                        rows={2}
                                        value={editSummary}
                                        onChange={e => setEditSummary(e.target.value)}
                                        style={{ fontSize: 12, padding: '4px 6px', borderRadius: 4 }}
                                    />
                                    <div style={{ display: 'flex', gap: 6, justifyContent: 'flex-end' }}>
                                        <button type="button" onClick={() => setEditingId('')} style={{ fontSize: 11 }}>{tr(lang, 'Cancel', '取消', '取消')}</button>
                                        <button type="button" onClick={() => void handleSaveEdit(note)} style={{ fontSize: 11 }}>{tr(lang, 'Save', '保存', '儲存')}</button>
                                    </div>
                                </div>
                            ) : (
                                <>
                                    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 6 }}>
                                        <strong style={{ fontSize: 12.5 }}>
                                            {note.pinned ? '📌 ' : ''}{note.title}
                                        </strong>
                                        <span style={{ fontSize: 11, opacity: 0.65 }}>{note.category} · {note.scope_type === 'project' ? tr(lang, 'Shared', '项目共享', '專案共享') : tr(lang, 'Bot', '仅本 Bot', '僅本 Bot')}</span>
                                    </div>
                                    <div style={{ fontSize: 12, opacity: 0.88, whiteSpace: 'pre-wrap' }}>{note.summary}</div>
                                    <div style={{ display: 'flex', gap: 8, justifyContent: 'flex-end', marginTop: 2 }}>
                                        <button type="button" onClick={() => void handleTogglePin(note)} style={{ fontSize: 11 }}>
                                            {note.pinned ? tr(lang, 'Unpin', '取消置顶', '取消置頂') : tr(lang, 'Pin', '置顶', '置頂')}
                                        </button>
                                        <button
                                            type="button"
                                            onClick={() => {
                                                setEditingId(note.id);
                                                setEditTitle(note.title);
                                                setEditSummary(note.summary);
                                            }}
                                            style={{ fontSize: 11 }}
                                        >
                                            {tr(lang, 'Edit', '编辑', '編輯')}
                                        </button>
                                        <button type="button" onClick={() => void handleDelete(note)} style={{ fontSize: 11 }}>
                                            {tr(lang, 'Delete', '删除', '刪除')}
                                        </button>
                                    </div>
                                </>
                            )}
                        </li>
                    ))}
                </ul>
            )}
        </div>
    );
}
