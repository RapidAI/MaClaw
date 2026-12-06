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
});
