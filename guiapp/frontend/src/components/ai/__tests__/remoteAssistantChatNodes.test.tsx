import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { lightTheme } from '../aiAssistantPanelTheme';
import { useRemoteAssistantChatNodes } from '../remoteAssistantChatNodes';
import type { RemoteAssistantSession } from '../../layout/remoteAssistantSession';

function Harness({ session }: { session: RemoteAssistantSession }) {
    const { remoteRenderedMessages } = useRemoteAssistantChatNodes({
        remoteChat: session,
        lang: 'zh-Hans',
        theme: lightTheme,
    });
    return <div>{remoteRenderedMessages}</div>;
}

function session(): RemoteAssistantSession {
    return {
        grantId: 'g1',
        machineName: 'dev',
        projectPath: 'D:/remote',
        taskName: 'remote task',
        canSend: false,
        offline: false,
        error: '',
        messages: [
            { role: 'user', content: '帮我把远端的构建脚本修好' },
            {
                role: 'assistant',
                content: '',
                codingTimeline: [
                    { id: 't1', sequence: 1, kind: 'thinking', content: '先看看仓库。', timestamp: 1 },
                ],
            },
        ],
    } as unknown as RemoteAssistantSession;
}

// The mirrored round names its goal with the request the person typed, the
// same way a local coding turn does.
describe('useRemoteAssistantChatNodes', () => {
    it('names the goal row with the request the person typed', () => {
        render(<Harness session={session()} />);
        const goal = screen.getByTestId('coding-agent-process-goal');
        expect(goal.textContent || '').toContain('帮我把远端的构建脚本修好');
    });

    it('does not let a mirrored host task inherit the request in progress', () => {
        // The controlled machine opened a task of its own (a deploy, an ops
        // run). The round it opens is about something else, so it gets no
        // goal of its own and the earlier request stays with its own round.
        //
        // The mirrored row carries the stored prompt of that task, not a
        // marked display text: the flag is what identifies it.
        const base = session();
        const withHostTask = {
            ...base,
            messages: [
                ...base.messages,
                { role: 'user', content: '在 root@host 上部署 MaClawSrv，按安装文档执行。', hostTask: true },
                {
                    role: 'assistant',
                    content: '',
                    codingTimeline: [
                        { id: 't2', sequence: 1, kind: 'thinking', content: '开始部署。', timestamp: 2 },
                    ],
                },
            ],
        } as unknown as RemoteAssistantSession;
        render(<Harness session={withHostTask} />);
        const goals = screen.getAllByTestId('coding-agent-process-goal');
        expect(goals).toHaveLength(1);
        expect(goals[0].textContent || '').toContain('帮我把远端的构建脚本修好');
    });

    it('does not let a mirrored MCP round inherit the request in progress', () => {
        // The mirror row carries the host mark: the reader did not type it,
        // and the words behind 〔MCP〕 are the host's own task.
        const base = session();
        const withMirror = {
            ...base,
            messages: [
                ...base.messages,
                { role: 'user', content: '〔MCP · base〕帮我查一下设备状态', hostInitiated: true },
                {
                    role: 'assistant',
                    content: '',
                    codingTimeline: [
                        { id: 't3', sequence: 1, kind: 'thinking', content: '查设备。', timestamp: 3 },
                    ],
                },
            ],
        } as unknown as RemoteAssistantSession;
        render(<Harness session={withMirror} />);
        const goals = screen.getAllByTestId('coding-agent-process-goal');
        expect(goals).toHaveLength(1);
        expect(goals[0].textContent || '').toContain('帮我把远端的构建脚本修好');
    });

    it('keeps an editor request from a mirror round as the goal', () => {
        // 〔VS Code / ACP〕 is a person on another surface: the words are
        // theirs, so that round's goal is the request they made.
        const base = session();
        const withMirror = {
            ...base,
            messages: [
                ...base.messages,
                { role: 'user', content: '〔VS Code / ACP〕把测试跑一遍', hostInitiated: true },
                {
                    role: 'assistant',
                    content: '',
                    codingTimeline: [
                        { id: 't4', sequence: 1, kind: 'thinking', content: '跑测试。', timestamp: 4 },
                    ],
                },
            ],
        } as unknown as RemoteAssistantSession;
        render(<Harness session={withMirror} />);
        const goals = screen.getAllByTestId('coding-agent-process-goal');
        expect(goals).toHaveLength(2);
        expect(goals[1].textContent || '').toContain('把测试跑一遍');
    });

    it('does not let a mirrored host row with a kind become the goal', () => {
        // The controlled machine's panel keeps a few host rows when it
        // persists its transcript: a guide injection, a goal checklist, a
        // /btw side query. The kind says the words are the host's — without
        // it such a row reads as a request the person typed and becomes the
        // goal of the round after it.
        const base = session();
        const withKind = {
            ...base,
            messages: [
                ...base.messages,
                { role: 'user', content: '目标清单\n正在继续当前步骤', kind: 'goalChecklist' },
                {
                    role: 'assistant',
                    content: '',
                    codingTimeline: [
                        { id: 't5', sequence: 1, kind: 'thinking', content: '继续。', timestamp: 5 },
                    ],
                },
            ],
        } as unknown as RemoteAssistantSession;
        render(<Harness session={withKind} />);
        const goals = screen.getAllByTestId('coding-agent-process-goal');
        expect(goals).toHaveLength(2);
        expect(goals[1].textContent || '').toContain('帮我把远端的构建脚本修好');
    });

    it('does not let a mirrored host task with a marked display text inherit the request', () => {
        // The same host task as the panel shows it: the host's own words
        // behind its own marker. It opens a task of its own either way.
        const base = session();
        const withHostTask = {
            ...base,
            messages: [
                ...base.messages,
                { role: 'user', content: '〔一键部署〕在 root@host 上部署 MaClawSrv', hostTask: true },
                {
                    role: 'assistant',
                    content: '',
                    codingTimeline: [
                        { id: 't2', sequence: 1, kind: 'thinking', content: '开始部署。', timestamp: 2 },
                    ],
                },
            ],
        } as unknown as RemoteAssistantSession;
        render(<Harness session={withHostTask} />);
        const goals = screen.getAllByTestId('coding-agent-process-goal');
        expect(goals).toHaveLength(1);
        expect(goals[0].textContent || '').toContain('帮我把远端的构建脚本修好');
    });
});
