import { useCallback, useEffect, useRef, useState } from 'react';
import { EventsOn } from '../../../wailsjs/runtime';
import { applyRemoteWatchSnapshot, bindRemoteStreamEvents, bindRemoteStreamRecovery, publishRemoteMachineTarget } from './remoteAssistantSession';
import { taskStatusBucketFor, type TaskManagementItem } from './SidebarTaskManagement';

export type RemotePermission = 'view' | 'operate';

export type RemoteControlMachine = {
    id: string;
    name: string;
    online: boolean;
};

export type RemoteControlGrant = {
    id: string;
    machine_id?: string;
    machine_name?: string;
    account?: string;
    permission: RemotePermission | string;
    status: string;
    same_account?: boolean;
    online?: boolean;
    from_machine?: string;
};

export type RemoteControlState = {
    machine_id: string;
    machines: RemoteControlMachine[];
    grants: RemoteControlGrant[];
    pending: RemoteControlGrant[];
    invites: RemoteControlGrant[];
    controlled: RemoteControlGrant[];
};

export type RemoteTaskMessage = {
    role: string;
    content: string;
    reasoning_content?: string;
    /** Files this turn produced on the controlled machine. Fetch bytes via the fetch_file op; they are not local paths. */
    local_file_paths?: string[];
    /**
     * The panel's own row kind on the controlled machine: a guide injection,
     * a goal checklist, a /btw side query, a task card. The words in those
     * rows are the host's, so they are never the goal of the round they
     * land in.
     */
    kind?: string;
    /**
     * The controlled machine opened this turn as a host task of its own (a
     * deploy, an ops run). The row is the host's, not a request the person
     * typed, so the round it opens must not inherit the request in progress.
     */
    host_task?: boolean;
    /**
     * The reader did not type this row in the composer: a remote round, a
     * mirror round (MCP, ACP), a host continuation.
     */
    host_initiated?: boolean;
    /** The words are the host's (a card action label, a machine payload). */
    host_authored?: boolean;
    /** The row opens a task of its own, so the request in progress ends. */
    host_opens_own_task?: boolean;
};

export type RemoteTaskArtifact = {
    title?: string;
    preview?: string;
    source_type?: string;
    updated_at?: string;
};

export type RemoteTaskDetail = {
    task?: TaskManagementItem;
    messages: RemoteTaskMessage[];
    artifacts: RemoteTaskArtifact[];
};

const EMPTY_STATE: RemoteControlState = {
    machine_id: '',
    machines: [],
    grants: [],
    pending: [],
    invites: [],
    controlled: [],
};

function appBinding(name: string): ((...args: unknown[]) => Promise<unknown>) | null {
    const bindings = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
    const fn = bindings?.[name];
    return typeof fn === 'function' ? fn as (...args: unknown[]) => Promise<unknown> : null;
}

async function callBinding<T>(name: string, fallback: T, ...args: unknown[]): Promise<T> {
    const fn = appBinding(name);
    if (!fn) return fallback;
    const value = await fn(...args);
    return (value ?? fallback) as T;
}

function applyWatchReply(grantId: string, projectPath: string, raw: string) {
    let parsed: { live?: unknown; workbench?: unknown; cursor?: number } = {};
    try {
        parsed = JSON.parse(raw || '{}') as { live?: unknown; workbench?: unknown; cursor?: number };
    } catch {
        parsed = {};
    }
    applyRemoteWatchSnapshot(grantId, projectPath, parsed.live, parsed.workbench, parsed.cursor);
}

function errorText(err: unknown, fallback: string) {
    if (err instanceof Error && err.message.trim()) return err.message;
    if (typeof err === 'string' && err.trim()) return err;
    if (err && typeof err === 'object' && 'message' in err) {
        const message = String((err as { message?: unknown }).message || '').trim();
        if (message) return message;
    }
    return fallback;
}

function sameSnapshot(left: unknown, right: unknown) {
    return JSON.stringify(left) === JSON.stringify(right);
}

function asState(value: RemoteControlState | null | undefined): RemoteControlState {
    return {
        machine_id: value?.machine_id || '',
        machines: value?.machines || [],
        grants: value?.grants || [],
        pending: value?.pending || [],
        invites: value?.invites || [],
        controlled: value?.controlled || [],
    };
}

export function useTaskRemoteControl() {
    const [state, setState] = useState<RemoteControlState>(EMPTY_STATE);
    const [selectedId, setSelectedId] = useState('');
    const [tasks, setTasks] = useState<TaskManagementItem[]>([]);
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState('');
    const [errorKind, setErrorKind] = useState<'' | 'state' | 'tasks' | 'action' | 'conversation'>('');
    const [detail, setDetail] = useState<RemoteTaskDetail | null>(null);
    const [detailPath, setDetailPath] = useState('');
    const [detailLoading, setDetailLoading] = useState(false);
    const [awaitingReply, setAwaitingReply] = useState(false);
    const [awaitingStop, setAwaitingStop] = useState(false);
    const taskGen = useRef(0);
    const detailGen = useRef(0);
    const refreshFlight = useRef<Promise<void> | null>(null);
    const taskFlights = useRef(new Map<string, Promise<void>>());
    const detailFlights = useRef(new Map<string, Promise<void>>());
    const tasksForGrant = useRef('');
    const tasksRaw = useRef('');
    const tasksRef = useRef(tasks);
    const selectedIdRef = useRef(selectedId);
    const detailPathRef = useRef(detailPath);
    const detailStamp = useRef('');
    const detailRaw = useRef('');
    const detailFetchedAt = useRef(0);
    const detailFollowRef = useRef(0);
    const opRefreshGen = useRef(0);
    // The live mirror subscription of the open task: "grantId|projectPath".
    // A watch the Hub or the peer cannot serve fails silently — the transcript
    // poll stays the fallback and nothing regresses.
    const watchKey = useRef('');
    const detailRef = useRef<RemoteTaskDetail | null>(null);
    // After a send/stop the next reply can take a while through the Hub. Poll
    // the conversation fast inside this window so the chat shows progress
    // instead of waiting for the 15s idle poll.
    const fastFollowUntil = useRef(0);
    // Transcript length when the send left. A longer transcript with a
    // non-user tail means the other computer answered; until then the chat
    // keeps an explicit "working" indicator.
    const awaitBaseline = useRef(-1);
    // Which op armed the reply wait. A stop clears as soon as the list says
    // idle — a stopped task may never append another transcript row.
    const awaitOp = useRef('');
    detailRef.current = detail;
    // A later poll must not wipe an error the user just caused, and a state
    // poll must not clear an error that belongs to the task list.
    const errorOwner = useRef<'' | 'state' | 'tasks' | 'action' | 'conversation'>('');
    const ownError = (kind: '' | 'state' | 'tasks' | 'action' | 'conversation', message: string) => {
        errorOwner.current = kind;
        setErrorKind(kind);
        setError(message);
    };
    const chatErrorHeld = () => errorOwner.current === 'action' || errorOwner.current === 'conversation';
    tasksRef.current = tasks;
    selectedIdRef.current = selectedId;
    detailPathRef.current = detailPath;

    const refreshRequest = useCallback(async () => {
        try {
            const next = asState(await callBinding<RemoteControlState>('ListRemoteControlState', EMPTY_STATE));
            setState(prev => (sameSnapshot(prev, next) ? prev : next));
            setSelectedId(current => {
                if (current && next.grants.some(grant => grant.id === current)) return current;
                if (current) detailGen.current += 1;
                return '';
            });
            if (errorOwner.current === 'state') ownError('', '');
        } catch (err) {
            if (chatErrorHeld() || errorOwner.current === 'tasks') return;
            ownError('state', errorText(err, '远控状态暂时无法读取'));
        }
    }, []);

    const loadTasksRequest = useCallback(async (grantId: string) => {
        if (!grantId) {
            setTasks([]);
            tasksForGrant.current = '';
            return;
        }
        const gen = ++taskGen.current;
        if (!appBinding('RemoteControlOp')) {
            setTasks([]);
            tasksForGrant.current = '';
            setLoading(false);
            if (!chatErrorHeld()) ownError('tasks', '远控尚未就绪');
            return;
        }
        if (tasksForGrant.current !== grantId) setLoading(true);
        try {
            const raw = await callBinding<string>('RemoteControlOp', '{}', grantId, 'list_tasks', '');
            if (gen !== taskGen.current || selectedIdRef.current !== grantId) return;
            if (tasksForGrant.current === grantId && raw === tasksRaw.current) {
                if (errorOwner.current === 'tasks' || errorOwner.current === 'state') ownError('', '');
                return;
            }
            const parsed = JSON.parse(raw || '{}') as { tasks?: TaskManagementItem[]; error?: string };
            if (parsed.error) throw new Error(parsed.error);
            if (!Array.isArray(parsed.tasks)) throw new Error('对方任务暂时无法读取');
            setTasks(prev => (sameSnapshot(prev, parsed.tasks) ? prev : parsed.tasks || []));
            tasksRaw.current = raw;
            tasksForGrant.current = grantId;
            if (errorOwner.current === 'tasks' || errorOwner.current === 'state') ownError('', '');
        } catch (err) {
            if (gen !== taskGen.current || selectedIdRef.current !== grantId) return;
            // A failed refresh keeps the list already on screen. Only the first
            // load, which never landed, clears it.
            if (tasksForGrant.current !== grantId) {
                setTasks([]);
                tasksForGrant.current = '';
            }
            if (chatErrorHeld()) return;
            ownError('tasks', err instanceof SyntaxError ? '对方任务暂时无法读取' : errorText(err, '对方任务暂时无法读取'));
        } finally {
            // A list the person already left must not clear the spinner for
            // the machine they are looking at now.
            if (gen === taskGen.current && selectedIdRef.current === grantId) setLoading(false);
        }
    }, []);

    const loadTasks = useCallback((grantId: string) => {
        const existing = taskFlights.current.get(grantId);
        if (existing) return existing;
        const flight = loadTasksRequest(grantId);
        taskFlights.current.set(grantId, flight);
        return flight.finally(() => {
            if (taskFlights.current.get(grantId) === flight) taskFlights.current.delete(grantId);
        });
    }, [loadTasksRequest]);

    const openTaskRequest = useCallback(async (grantId: string, projectPath: string) => {
        // A poll for the previous machine can start after the person has
        // already returned to this computer. Leave the current tab alone.
        if (selectedIdRef.current !== grantId) return;
        const refreshing = detailPathRef.current === projectPath;
        const gen = ++detailGen.current;
        setDetailPath(projectPath);
        if (!refreshing) {
            // A different task's transcript must not render under the new
            // path while its own is still on the way.
            detailRaw.current = '';
            setDetail(null);
            setDetailLoading(true);
            // A send waiting for a reply belongs to the previous task.
            awaitBaseline.current = -1; awaitOp.current = ''; setAwaitingStop(false);
            setAwaitingReply(false);
        }
        if (!appBinding('RemoteControlOp')) {
            if (!refreshing) setDetail({ messages: [], artifacts: [] });
            setDetailLoading(false);
            ownError('conversation', '远控尚未就绪');
            return;
        }
        try {
            const raw = await callBinding<string>('RemoteControlOp', '{}', grantId, 'get_task', JSON.stringify({ project_path: projectPath }));
            if (gen !== detailGen.current || selectedIdRef.current !== grantId) return;
            if (detailRef.current !== null && detailPathRef.current === projectPath && raw === detailRaw.current) {
                setDetailLoading(false);
                detailStamp.current = `${projectPath}:${detailRef.current.task?.last_activity || ''}`;
                detailFetchedAt.current = Date.now();
                if (errorOwner.current === 'conversation') ownError('', '');
                return;
            }
            const parsed = JSON.parse(raw || '{}') as RemoteTaskDetail & { error?: string };
            if (parsed.error) throw new Error(parsed.error);
            if (!Array.isArray(parsed.messages)) throw new Error('会话暂时无法读取');
            const next = {
                task: parsed.task,
                messages: parsed.messages || [],
                artifacts: parsed.artifacts || [],
            };
            detailRaw.current = raw;
            // The raw-equality guard above already returned for an unchanged
            // snapshot; a changed raw means new transcript content. Avoid the
            // double JSON.stringify of both full transcripts on every poll.
            setDetail(next);
            setDetailLoading(false);
            detailStamp.current = `${projectPath}:${parsed.task?.last_activity || ''}`;
            detailFetchedAt.current = Date.now();
            // The sent line may land first and the reply later. Only a newer
            // tail that is not the person's own row counts as an answer.
            if (awaitBaseline.current >= 0 && parsed.messages.length > awaitBaseline.current) {
                const last = parsed.messages[parsed.messages.length - 1];
                if (last && last.role !== 'user') {
                    awaitBaseline.current = -1; awaitOp.current = ''; setAwaitingStop(false);
                    setAwaitingReply(false);
                }
            }
            if (errorOwner.current === 'conversation') ownError('', '');
        } catch (err) {
            if (gen !== detailGen.current || selectedIdRef.current !== grantId) return;
            detailRaw.current = '';
            if (!refreshing) setDetail({ messages: [], artifacts: [] });
            setDetailLoading(false);
            ownError('conversation', err instanceof SyntaxError ? '会话暂时无法读取' : errorText(err, '会话暂时无法读取'));
        }
    }, []);

    const openTask = useCallback((grantId: string, projectPath: string) => {
        const key = `${grantId}\u0000${projectPath}`;
        const existing = detailFlights.current.get(key);
        if (existing) return existing;
        const flight = openTaskRequest(grantId, projectPath);
        detailFlights.current.set(key, flight);
        return flight.finally(() => {
            if (detailFlights.current.get(key) === flight) detailFlights.current.delete(key);
        });
    }, [openTaskRequest]);

    const refresh = useCallback(() => {
        if (refreshFlight.current) return refreshFlight.current;
        const flight = refreshRequest();
        refreshFlight.current = flight;
        return flight.finally(() => {
            if (refreshFlight.current === flight) refreshFlight.current = null;
        });
    }, [refreshRequest]);

    useEffect(() => {
        let generation = 0;
        bindRemoteStreamRecovery((grantId, projectPath) => {
            if (selectedIdRef.current !== grantId || detailPathRef.current !== projectPath) return;
            const watch = watchKey.current;
            const gen = ++generation;
            void callBinding<string>('RemoteControlOp', '', grantId, 'watch_task', JSON.stringify({ project_path: projectPath, stream_proto: 2 }))
                .then(raw => {
                    if (gen !== generation || watchKey.current !== watch) return;
                    applyWatchReply(grantId, projectPath, raw);
                })
                .catch(() => undefined);
        });
        return () => {
            generation += 1;
            bindRemoteStreamRecovery(null);
        };
    }, []);

    useEffect(() => {
        bindRemoteStreamEvents();
        void refresh();
        const timer = window.setInterval(() => {
            if (document.hidden) return;
            void refresh();
        }, 20000);
        const onVisible = () => {
            if (document.hidden) return;
            void refresh();
        };
        document.addEventListener('visibilitychange', onVisible);
        let offNew = () => {};
        let offRevoke = () => {};
        try {
            offNew = EventsOn('notification:new', (payload: unknown) => {
                const record = payload && typeof payload === 'object' ? payload as { source?: string; Source?: string } : {};
                const source = record.source || record.Source || '';
                if (source.startsWith('remote_control')) void refresh();
            });
            offRevoke = EventsOn('notification:revoke', () => { void refresh(); });
        } catch {
            offNew = () => {};
            offRevoke = () => {};
        }
        return () => {
            window.clearInterval(timer);
            document.removeEventListener('visibilitychange', onVisible);
            offNew();
            offRevoke();
        };
    }, [refresh]);

    const selected = state.grants.find(grant => grant.id === selectedId) || null;
    const online = !!selected && selected.online !== false;
    const operate = selected?.permission === 'operate' && online;

    // Live mirror: watch the open task so the other computer's stream events
    // reach this panel; unwatch when the conversation or machine changes. A
    // failed watch quietly falls back to the get_task poll.
    useEffect(() => {
        const next = selectedId && detailPath && online ? `${selectedId}|${detailPath}` : '';
        if (watchKey.current === next) return;
        const prev = watchKey.current;
        watchKey.current = next;
        if (prev) {
            const splitAt = prev.indexOf('|');
            const prevGrant = prev.slice(0, splitAt);
            const prevPath = prev.slice(splitAt + 1);
            void callBinding<string>('RemoteControlOp', '', prevGrant, 'unwatch_task', JSON.stringify({ project_path: prevPath })).catch(() => undefined);
        }
        if (next && selectedId && detailPath) {
            const grantId = selectedId;
            const path = detailPath;
            void callBinding<string>('RemoteControlOp', '', grantId, 'watch_task', JSON.stringify({ project_path: path, stream_proto: 2 }))
                .then(raw => {
                    if (watchKey.current !== next) return;
                    applyWatchReply(grantId, path, raw);
                })
                .catch(() => undefined);
        }
    }, [detailPath, online, selectedId]);

    // Publish controlled machines as new-task destinations for the wizard.
    useEffect(() => {
        publishRemoteMachineTarget({
            machines: state.grants.map(grant => ({
                grantId: grant.id,
                machineName: (grant.machine_name || '').trim() || grant.machine_id || grant.id,
                online: grant.online !== false,
                operate: grant.permission === 'operate',
            })),
            selectedGrantId: selectedId,
        });
    }, [selectedId, state.grants]);

    // The remote-control host (sidebar) going away means no destinations.
    useEffect(() => () => {
        publishRemoteMachineTarget({ machines: [], selectedGrantId: '' });
    }, []);

    useEffect(() => {
        if (!selectedId) {
            taskGen.current += 1;
            detailGen.current += 1;
            setTasks([]);
            tasksForGrant.current = '';
            setLoading(false);
            setDetail(null);
            setDetailPath('');
            setDetailLoading(false);
            setAwaitingReply(false);
            awaitBaseline.current = -1; awaitOp.current = ''; setAwaitingStop(false);
            return;
        }
        if (!online) {
            setLoading(false);
            setDetailLoading(false);
            setAwaitingReply(false);
            awaitBaseline.current = -1; awaitOp.current = ''; setAwaitingStop(false);
            return;
        }
        if (tasksForGrant.current !== selectedId) {
            setTasks([]);
            tasksForGrant.current = '';
            setLoading(true);
        }
        const tick = () => {
            if (document.hidden) return;
            void loadTasks(selectedId);
        };
        tick();
        const timer = window.setInterval(tick, 12000);
        const onVisible = () => { tick(); };
        document.addEventListener('visibilitychange', onVisible);
        return () => {
            window.clearInterval(timer);
            document.removeEventListener('visibilitychange', onVisible);
        };
    }, [loadTasks, online, selectedId]);

    // The open task reports a run through the same active_workflow snapshot
    // the sidebar row uses, whether this grant can operate or only view.
    const openTaskRunningNow = useCallback(() => {
        const path = detailPathRef.current;
        if (!path) return false;
        const item = tasksRef.current.find(task => task.project_path === path) || detailRef.current?.task;
        return !!item && taskStatusBucketFor(item) === 'running';
    }, []);

    // Poll an open conversation fast while the other computer keeps running:
    // right after a send, and for the whole run in both view and operate
    // modes, so continued output reaches the controller without a manual
    // refresh. Idle tasks fall back to the 15s stamp poll below.
    useEffect(() => {
        if (!selectedId || !detailPath || !online) return;
        const timer = window.setInterval(() => {
            if (document.hidden) return;
            const running = openTaskRunningNow();
            if (awaitBaseline.current >= 0 && !running && (awaitOp.current === 'stop_task' || Date.now() > fastFollowUntil.current)) {
                awaitBaseline.current = -1; awaitOp.current = ''; setAwaitingStop(false);
                setAwaitingReply(false);
            }
            if (Date.now() < fastFollowUntil.current || awaitBaseline.current >= 0 || running) {
                void openTask(selectedId, detailPath);
            }
        }, 3000);
        return () => window.clearInterval(timer);
    }, [detailPath, online, openTask, openTaskRunningNow, selectedId]);

    useEffect(() => {
        if (!selectedId || !detailPath || !online) return;
        const timer = window.setInterval(() => {
            if (document.hidden) return;
            const task = tasksRef.current.find(item => item.project_path === detailPath);
            const stamp = `${detailPath}:${task?.last_activity || ''}`;
            // Idle conversations stay put. A running task bumps last activity
            // on the list poll, and a quiet minute still refreshes once.
            if (stamp === detailStamp.current && Date.now() - detailFetchedAt.current < 60000) return;
            void openTask(selectedId, detailPath);
        }, 15000);
        const onVisible = () => {
            if (document.hidden) return;
            void openTask(selectedId, detailPath);
        };
        document.addEventListener('visibilitychange', onVisible);
        return () => {
            window.clearInterval(timer);
            document.removeEventListener('visibilitychange', onVisible);
        };
    }, [detailPath, online, openTask, selectedId]);

    const openActivity = selected && detailPath
        ? tasks.find(item => item.project_path === detailPath)?.last_activity || ''
        : '';
    useEffect(() => {
        if (!selectedId || !detailPath || !online || !detailStamp.current) return;
        const stamp = `${detailPath}:${openActivity}`;
        if (stamp === detailStamp.current) return;
        if (Date.now() - detailFetchedAt.current < 800) return;
        void openTask(selectedId, detailPath);
    }, [detailPath, online, openActivity, openTask, selectedId]);

    useEffect(() => () => window.clearTimeout(detailFollowRef.current), []);

    // The open conversation is "busy" while a send waits for its first reply
    // or the task row still reports a run. The list bucket is the durable
    // signal; awaitingReply covers the gap before the list poll catches up.
    const openTaskItem = detailPath
        ? tasks.find(item => item.project_path === detailPath) || detail?.task
        : undefined;
    const detailBusy = awaitingReply || (!!openTaskItem && taskStatusBucketFor(openTaskItem) === 'running');

    const refreshAfterRemoteOp = useCallback(async (grantId: string, openPath: string, op: string) => {
        // A newer send or stop can start while this refresh is still reading.
        // The older one must not clear the stamp or replace the follow-up.
        const gen = ++opRefreshGen.current;
        await loadTasks(grantId);
        if (gen !== opRefreshGen.current) return;
        if (selectedIdRef.current === grantId && detailPathRef.current === openPath && openPath) {
            await openTask(grantId, openPath);
        }
        if (gen !== opRefreshGen.current) return;
        if ((op === 'send_message' || op === 'stop_task') && selectedIdRef.current === grantId && detailPathRef.current === openPath) {
            detailStamp.current = '';
            detailFetchedAt.current = 0;
            // The other computer stores the turn after the send returns.
            // One more read picks it up without waiting for the 15s poll.
            window.clearTimeout(detailFollowRef.current);
            detailFollowRef.current = window.setTimeout(() => {
                if (gen !== opRefreshGen.current) return;
                if (selectedIdRef.current === grantId && detailPathRef.current === openPath) {
                    void openTask(grantId, openPath);
                }
            }, 1000);
        }
    }, [loadTasks, openTask]);

    const run = useCallback(async (op: string, body: Record<string, unknown>): Promise<string | null> => {
        if (!selected) return null;
        const grantId = selected.id;
        const openPath = detailPath;
        if (selected.permission !== 'operate' && op !== 'list_tasks' && op !== 'get_task') {
            ownError('action', '当前权限只能查看');
            return null;
        }
        if (selected.online === false) {
            ownError('action', '对方离线');
            return null;
        }
        const fn = appBinding('RemoteControlOp');
        if (!fn) {
            ownError('action', '远控尚未就绪');
            return null;
        }
        // Arm the working indicator before the call itself: the Hub round
        // trip already takes a moment, and the baseline must be read before
        // any in-flight poll can grow the transcript.
        const expectsReply = op === 'send_message' || op === 'stop_task';
        if (expectsReply) {
            awaitBaseline.current = detailRef.current?.messages.length ?? 0;
            awaitOp.current = op === 'stop_task' ? 'stop_task' : 'send_message';
            setAwaitingStop(op === 'stop_task');
            setAwaitingReply(true);
            fastFollowUntil.current = Date.now() + 120000;
        }
        try {
            const raw = await fn(grantId, op, JSON.stringify(body));
            const text = typeof raw === 'string' ? raw : '{}';
            // The person may have closed the conversation or changed machines
            // while this call was in flight. Do not paint that result back.
            if (selectedIdRef.current !== grantId) return text;
            ownError('', '');
            // The list and conversation refresh after the other computer
            // accepts the operation. Stop waits on this promise, so it must
            // not also wait for those reads.
            void refreshAfterRemoteOp(grantId, openPath, op);
            return text;
        } catch (err) {
            if (selectedIdRef.current !== grantId) return null;
            if (expectsReply) {
                awaitBaseline.current = -1; awaitOp.current = ''; setAwaitingStop(false);
                setAwaitingReply(false);
                fastFollowUntil.current = 0;
            }
            ownError('action', errorText(err, '远控操作失败'));
            return null;
        }
    }, [detailPath, refreshAfterRemoteOp, selected]);

    const mutate = useCallback(async (name: string, args: unknown[]) => {
        const fn = appBinding(name);
        if (!fn) {
            ownError('action', '远控尚未就绪');
            return null;
        }
        try {
            const value = await fn(...args);
            ownError('', '');
            await refresh();
            return value;
        } catch (err) {
            ownError('action', errorText(err, '远控请求失败'));
            return null;
        }
    }, [refresh]);

    return {
        state,
        selected,
        tasks,
        loading,
        error,
        errorKind,
        detail,
        detailPath,
        detailLoading,
        detailBusy,
        // A send was accepted but the remote transcript has not answered yet,
        // so the panel can tell "waiting to start" apart from "running".
        awaitingReply,
        awaitingStop,
        refresh,
        selectLocal: () => {
            detailGen.current += 1;
            taskGen.current += 1;
            tasksForGrant.current = '';
            ownError('', '');
            setSelectedId('');
            setTasks([]);
            setLoading(false);
            setDetail(null);
            setDetailPath('');
            setDetailLoading(false);
            setAwaitingReply(false);
            awaitBaseline.current = -1; awaitOp.current = ''; setAwaitingStop(false);
        },
        selectGrant: (id: string) => {
            if (selectedIdRef.current === id) return;
            detailGen.current += 1;
            taskGen.current += 1;
            tasksForGrant.current = '';
            ownError('', '');
            setSelectedId(id);
            setTasks([]);
            setLoading(true);
            setDetail(null);
            setDetailPath('');
            setDetailLoading(false);
            setAwaitingReply(false);
            awaitBaseline.current = -1; awaitOp.current = ''; setAwaitingStop(false);
        },
        grantSameAccount: async (machineID: string, permission: RemotePermission) => {
            const value = await mutate('GrantRemoteControlSameAccount', [machineID, permission]);
            const record = value && typeof value === 'object' ? value as { id?: string; ID?: string } : null;
            const id = record?.id || record?.ID || '';
            if (id) setSelectedId(id);
            return value !== null;
        },
        invite: async (account: string, permission: RemotePermission) => {
            const value = await mutate('InviteRemoteControl', [account, permission]);
            return value !== null;
        },
        accept: async (grantID: string) => {
            const value = await mutate('AcceptRemoteControlInvite', [grantID]);
            return value !== null;
        },
        reject: async (grantID: string) => {
            const value = await mutate('RejectRemoteControlInvite', [grantID]);
            return value !== null;
        },
        ignore: async (grantID: string) => {
            const value = await mutate('IgnoreRemoteControlInvite', [grantID]);
            return value !== null;
        },
        revoke: async (grantID: string) => {
            const value = await mutate('RevokeRemoteControl', [grantID]);
            if (value !== null && selectedIdRef.current === grantID) {
                detailGen.current += 1;
                setSelectedId('');
                setDetail(null);
                setDetailPath('');
                setDetailLoading(false);
                setAwaitingReply(false);
                awaitBaseline.current = -1; awaitOp.current = ''; setAwaitingStop(false);
            }
            return value !== null;
        },
        openTask: (projectPath: string) => {
            // Return the dedupe flight so concurrent callers can await the
            // same open; UI callers ignore it.
            if (selected && selected.online !== false) return openTask(selected.id, projectPath);
            return Promise.resolve();
        },
        closeDetail: () => {
            detailGen.current += 1;
            setDetail(null);
            setDetailPath('');
            setDetailLoading(false);
            setAwaitingReply(false);
            awaitBaseline.current = -1; awaitOp.current = ''; setAwaitingStop(false);
        },
        // Open a task on any controlled machine (used by the new-task wizard
        // after a remote create): switches machine tab when needed, then opens.
        openTaskForGrant: (grantId: string, projectPath: string) => {
            const grant = state.grants.find(g => g.id === grantId);
            if (grant == null || grant.online === false) return;
            if (selectedIdRef.current !== grantId) {
                detailGen.current += 1;
                taskGen.current += 1;
                tasksForGrant.current = '';
                ownError('', '');
                setSelectedId(grantId);
                setTasks([]);
                setLoading(true);
                setDetail(null);
                setDetailPath('');
                setDetailLoading(false);
                setAwaitingReply(false);
                awaitBaseline.current = -1; awaitOp.current = ''; setAwaitingStop(false);
                selectedIdRef.current = grantId;
            }
            void openTask(grantId, projectPath);
            // Pull the task list too: a task created seconds ago only
            // reaches the row snapshot through this read, not the 12s poll.
            void loadTasks(grantId);
        },
        sendMessage: async (projectPath: string, text: string) => (await run('send_message', { project_path: projectPath, text })) !== null,
        stopTask: async (projectPath: string) => (await run('stop_task', { project_path: projectPath })) !== null,
        renameTask: async (projectPath: string, name: string) => (await run('rename_task', { project_path: projectPath, name })) !== null,
        pinTask: async (projectPath: string, pinned: boolean) => (await run('pin_task', { project_path: projectPath, pinned })) !== null,
        operate,
    };
}
