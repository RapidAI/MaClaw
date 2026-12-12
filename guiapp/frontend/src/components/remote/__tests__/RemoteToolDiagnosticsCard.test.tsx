import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { RemoteToolDiagnosticsCard } from '../RemoteToolDiagnosticsCard';

const baseProps = {
    selectedRemoteTool: 'claude' as const,
    selectedRemoteToolCanStart: false,
    selectedRemoteToolUnavailableReason: '外部编程工具已停用，请使用内置 AI 助手。',
    remoteToolReadiness: null,
    remotePTYProbe: null,
    remoteToolLaunchProbe: null,
    remoteSmokeReport: null,
    getSelectedProjectForRemote: () => '/workspace',
    getRemoteToolLabel: (tool: string) => tool,
    getRemoteToolConfigHint: () => '外部编程工具已停用，请使用内置 AI 助手。',
    getRemoteToolSmokeHint: () => '外部编程工具已停用，请使用内置 AI 助手。',
    normalizeIssueItems: (items: unknown) => (Array.isArray(items) ? items.map(String) : []),
    translate: (key: string) => key,
    formatText: (key: string) => key,
};

describe('RemoteToolDiagnosticsCard', () => {
    it('does not present a disabled programming tool as ready to launch', () => {
        render(<RemoteToolDiagnosticsCard {...baseProps} />);

        expect(screen.getAllByText('外部编程工具已停用，请使用内置 AI 助手。').length).toBeGreaterThan(0);
        expect(screen.queryByText('remoteNoReadinessIssues')).toBeNull();
        expect(screen.queryByText('remoteFullSmokeNotRun')).toBeNull();
        expect(screen.queryByText('remoteRunConpty')).toBeNull();
    });

    it('does not call an unchecked browser agent ready', () => {
        render(<RemoteToolDiagnosticsCard {...baseProps} selectedRemoteTool="browser" selectedRemoteToolCanStart selectedRemoteToolUnavailableReason="" />);

        expect(screen.getAllByText('remoteProbeNotRun').length).toBeGreaterThan(0);
        expect(screen.queryByText('remoteNoReadinessIssues')).toBeNull();
    });
});
