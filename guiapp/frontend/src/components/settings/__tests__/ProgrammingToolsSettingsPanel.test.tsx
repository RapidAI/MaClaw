// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { corelib } from '../../../../wailsjs/go/models';
import { ProgrammingToolsSettingsPanel } from '../ProgrammingToolsSettingsPanel';

const PatchConfigFieldsMock = vi.fn(async (patch: Record<string, unknown>) => new corelib.AppConfig(patch as never));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetACPHostStatus: vi.fn(async () => ({ ready: false })),
    RestartACPHost: vi.fn(async () => ({ ready: true })),
    PatchConfigFields: (patch: Record<string, unknown>) => PatchConfigFieldsMock(patch),
    CodingKnowledgeStats: vi.fn(async () => ({})),
    CodingKnowledgeCapacity: vi.fn(async () => ({})),
    CodingKnowledgeList: vi.fn(async () => []),
    CodingKnowledgeSearch: vi.fn(async () => []),
    DigitalAssetListContributableLibraries: vi.fn(async () => []),
    DigitalAssetListMySubmissions: vi.fn(async () => []),
}));

afterEach(() => {
    cleanup();
    vi.clearAllMocks();
});

describe('ProgrammingToolsSettingsPanel quality gate', () => {
    it('shows the quality gate off by default under coding settings', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        const toggle = screen.getByLabelText('质量门') as HTMLInputElement;
        expect(toggle.checked).toBe(false);
        // The help text is matched by its own sentence: the advisor row below
        // also says the feature is off by default.
        expect(screen.getByText(/编程任务结束时会检查探索、验证命令和 git diff/)).toBeTruthy();
    });

    it('persists turning the quality gate on', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        fireEvent.click(screen.getByLabelText('质量门'));

        expect(PatchConfigFieldsMock).toHaveBeenCalledWith({ coding_quality_gate_enabled: true });
    });
});

describe('ProgrammingToolsSettingsPanel review-model advisor', () => {
    it('shows the advisor off by default under coding settings', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        const toggle = screen.getByLabelText('审查模型顾问') as HTMLInputElement;
        expect(toggle.checked).toBe(false);
    });

    it('persists turning the advisor on', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        fireEvent.click(screen.getByLabelText('审查模型顾问'));

        expect(PatchConfigFieldsMock).toHaveBeenCalledWith({ coding_advisor_enabled: true });
    });
});

describe('ProgrammingToolsSettingsPanel external ACP agent', () => {
    it('shows the external ACP agent off by default', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        const toggle = screen.getByLabelText('调用外部 ACP Agent') as HTMLInputElement;
        expect(toggle.checked).toBe(false);
    });

    it('persists turning the external ACP agent on', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        fireEvent.click(screen.getByLabelText('调用外部 ACP Agent'));

        expect(PatchConfigFieldsMock).toHaveBeenCalledWith({ acp_client_enabled: true });
    });

    it('persists the agent command for the stdio transport', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        fireEvent.change(screen.getByLabelText('Agent 命令'), { target: { value: 'gemini --experimental-acp' } });

        expect(PatchConfigFieldsMock).toHaveBeenCalledWith({ acp_agent_command: 'gemini --experimental-acp' });
    });

    it('shows only the local-bridge help for the localrelay transport', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({ acp_agent_transport: 'localrelay' })}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        expect((screen.getByLabelText('连接方式') as HTMLSelectElement).value).toBe('localrelay');
        expect(screen.queryByLabelText('Agent 命令')).toBeNull();
        expect(screen.queryByLabelText('端口')).toBeNull();
        expect(screen.getByText(/云端 bot 也用这个连接方式/)).toBeTruthy();
    });

    it('switches to the TCP endpoint fields for the tcp transport', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({ acp_agent_transport: 'tcp' })}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        expect((screen.getByLabelText('端口') as HTMLInputElement).value).toBe('0');
        expect(screen.queryByLabelText('Agent 命令')).toBeNull();
    });

    it('hydrates the agent environment and authentication fields from config', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({
                    acp_agent_env: 'GEMINI_API_KEY=from-config',
                    acp_agent_auth_method: 'gemini-api-key',
                    acp_agent_auth_token: 'auth-token',
                    acp_agent_auth_params: '{"methodId":"gemini-api-key"}',
                })}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        expect((screen.getByLabelText('Agent 环境变量') as HTMLTextAreaElement).value).toBe('GEMINI_API_KEY=from-config');
        expect((screen.getByLabelText('认证方式') as HTMLInputElement).value).toBe('gemini-api-key');
        expect((screen.getByLabelText('认证凭据') as HTMLInputElement).value).toBe('auth-token');
        expect((screen.getByLabelText('认证参数（JSON）') as HTMLTextAreaElement).value).toBe('{"methodId":"gemini-api-key"}');
    });

    it('persists the authentication params override', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        fireEvent.change(screen.getByLabelText('认证参数（JSON）'), { target: { value: '{"methodId":"gemini-api-key"}' } });

        expect(PatchConfigFieldsMock).toHaveBeenCalledWith({ acp_agent_auth_params: '{"methodId":"gemini-api-key"}' });
    });
});

