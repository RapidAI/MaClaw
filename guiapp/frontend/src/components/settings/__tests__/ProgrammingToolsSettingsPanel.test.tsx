// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { corelib } from '../../../../wailsjs/go/models';
import { ProgrammingToolsSettingsPanel } from '../ProgrammingToolsSettingsPanel';

const PatchConfigFieldsMock = vi.fn(async (patch: Record<string, unknown>) => new corelib.AppConfig(patch as never));
const SaveLocalACPTargetsMock = vi.fn(async (targets: any[]) => ({ ok: true, path: 'C:/temp/local_acp_targets.json', targets }));
const DiscoverLocalACPTargetsMock = vi.fn(async () => ({ ok: true, candidates: [] as any[] }));
const ProbeLocalACPTargetMock = vi.fn(async () => ({ ok: true, protocol_version: 1 }));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetACPHostStatus: vi.fn(async () => ({ ready: false })),
    RestartACPHost: vi.fn(async () => ({ ready: true })),
    GetLocalACPTargets: vi.fn(async () => ({
        ok: true,
        path: 'C:/temp/local_acp_targets.json',
        targets: [
            { id: 'maclaw', name: 'MaClaw AI 助手', kind: 'host', builtin: true, enabled: true, allow_cloud_bots: true, auto_approve: false, available: true },
            { id: 'antigravity', name: 'Antigravity', kind: 'stdio', enabled: false, allow_cloud_bots: false, auto_approve: false, command: 'C:/agy/bin/agy.exe', args: ['acp'], available: true },
        ],
    })),
    SaveLocalACPTargets: (targets: any[]) => SaveLocalACPTargetsMock(targets),
    DiscoverLocalACPTargets: () => DiscoverLocalACPTargetsMock(),
    ProbeLocalACPTarget: () => ProbeLocalACPTargetMock(),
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
    it('does not render the removed quality gate toggle under coding settings', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({ coding_quality_gate_enabled: true })}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        expect(screen.queryByLabelText('质量门')).toBeNull();
    });
});

describe('ProgrammingToolsSettingsPanel review-model advisor', () => {
    it('shows the advisor on by default under coding settings', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        const toggle = screen.getByLabelText('审查模型顾问') as HTMLInputElement;
        expect(toggle.checked).toBe(true);
    });

    it('hydrates an explicit operator opt-out', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({ coding_advisor_enabled: false })}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        const toggle = screen.getByLabelText('审查模型顾问') as HTMLInputElement;
        expect(toggle.checked).toBe(false);
    });

    it('persists turning the advisor off', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        fireEvent.click(screen.getByLabelText('审查模型顾问'));

        expect(PatchConfigFieldsMock).toHaveBeenCalledWith({ coding_advisor_enabled: false });
    });

    it('persists turning the advisor back on after an opt-out', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({ coding_advisor_enabled: false })}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        fireEvent.click(screen.getByLabelText('审查模型顾问'));

        expect(PatchConfigFieldsMock).toHaveBeenCalledWith({ coding_advisor_enabled: true });
    });

    it('states that the advisor being on by default does not mean the work was reviewed', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        expect(screen.getByText(/顾问默认开启不等于产出已经过独立复核/)).toBeTruthy();
        expect(screen.getByText(/需求覆盖核对仍默认关闭/)).toBeTruthy();
    });

    it('states the same distinction in the English help text', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="en"
            />,
        );

        expect(screen.getByText(/an advisor that is on by default does not mean the work has been independently reviewed/)).toBeTruthy();
    });
});

describe('ProgrammingToolsSettingsPanel gray review gates', () => {
    it('shows final review on by default and coverage check off by default', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        expect((screen.getByLabelText('产出复核') as HTMLInputElement).checked).toBe(true);
        expect((screen.getByLabelText('需求覆盖核对') as HTMLInputElement).checked).toBe(false);
    });

    it('persists turning final review off and back on', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        fireEvent.click(screen.getByLabelText('产出复核'));
        expect(PatchConfigFieldsMock).toHaveBeenCalledWith({ coding_final_review_enabled: false });

        cleanup();
        PatchConfigFieldsMock.mockClear();
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({ coding_final_review_enabled: false })}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );
        const toggle = screen.getByLabelText('产出复核') as HTMLInputElement;
        expect(toggle.checked).toBe(false);
        fireEvent.click(toggle);
        expect(PatchConfigFieldsMock).toHaveBeenCalledWith({ coding_final_review_enabled: true });
    });

    it('persists turning the coverage check on and hydrates an explicit opt-in', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        fireEvent.click(screen.getByLabelText('需求覆盖核对'));
        expect(PatchConfigFieldsMock).toHaveBeenCalledWith({ coding_plan_coverage_check_enabled: true });

        cleanup();
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({ coding_plan_coverage_check_enabled: true })}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );
        expect((screen.getByLabelText('需求覆盖核对') as HTMLInputElement).checked).toBe(true);
        expect(screen.getByText(/coverage_unchecked/)).toBeTruthy();
    });

    it('describes both gray gates in English', () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="en"
            />,
        );

        expect(screen.getByLabelText('Final review')).toBeTruthy();
        expect(screen.getByLabelText('Requirement coverage check')).toBeTruthy();
        expect(screen.getByText(/it never blocks delivery or grants permission/)).toBeTruthy();
        expect(screen.getByText(/recorded as coverage_unchecked and never blocks/)).toBeTruthy();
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

    it('lets the user enable installed Gemini Desktop ACP with one checkbox', async () => {
        DiscoverLocalACPTargetsMock.mockResolvedValueOnce({
            ok: true,
            candidates: [
                {
                    id: 'gemini-desktop',
                    name: 'Gemini 桌面端（任务模式）',
                    kind: 'stdio',
                    command: 'D:\\MaClaw\\gemini-desktop-acp.exe',
                    args: ['-mode', 'task'],
                    exists: true,
                    detail: '复用 Gemini for Windows 已登录账号',
                },
                {
                    id: 'gemini-desktop-chat',
                    name: 'Gemini 桌面端（对话模式）',
                    kind: 'stdio',
                    command: 'D:\\MaClaw\\gemini-desktop-acp.exe',
                    args: ['-mode', 'chat'],
                    exists: true,
                    detail: '复用 Gemini for Windows 已登录账号',
                },
            ],
        });

        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        const toggle = await screen.findByLabelText(/Gemini 桌面端 ACP/) as HTMLInputElement;
        expect(toggle.checked).toBe(false);
        expect(toggle.disabled).toBe(false);

        fireEvent.click(toggle);

        expect(PatchConfigFieldsMock).toHaveBeenCalledWith({
            acp_client_enabled: true,
            acp_agent_transport: 'stdio',
            acp_agent_command: 'D:\\MaClaw\\gemini-desktop-acp.exe',
            acp_agent_args: '-mode task',
            acp_agent_env: '',
            acp_agent_auth_method: '',
            acp_agent_auth_token: '',
            acp_agent_auth_params: '',
        });
    });

    it('collapses manual stdio fields and allows switching task/chat mode when Gemini Desktop ACP is active', async () => {
        DiscoverLocalACPTargetsMock.mockResolvedValueOnce({
            ok: true,
            candidates: [
                {
                    id: 'gemini-desktop',
                    name: 'Gemini 桌面端（任务模式）',
                    kind: 'stdio',
                    command: 'D:\\MaClaw\\gemini-desktop-acp.exe',
                    args: ['-mode', 'task'],
                    exists: true,
                },
                {
                    id: 'gemini-desktop-chat',
                    name: 'Gemini 桌面端（对话模式）',
                    kind: 'stdio',
                    command: 'D:\\MaClaw\\gemini-desktop-acp.exe',
                    args: ['-mode', 'chat'],
                    exists: true,
                },
            ],
        });

        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({
                    acp_client_enabled: true,
                    acp_agent_transport: 'stdio',
                    acp_agent_command: 'D:\\MaClaw\\gemini-desktop-acp.exe',
                    acp_agent_args: '-mode task',
                })}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        const toggle = await screen.findByLabelText(/Gemini 桌面端 ACP/) as HTMLInputElement;
        expect(toggle.checked).toBe(true);
        expect(screen.getByText('手动配置 / 高级选项')).toBeTruthy();

        const chatRadio = screen.getByLabelText(/对话模式/) as HTMLInputElement;
        fireEvent.click(chatRadio);

        expect(PatchConfigFieldsMock).toHaveBeenCalledWith({
            acp_client_enabled: true,
            acp_agent_transport: 'stdio',
            acp_agent_command: 'D:\\MaClaw\\gemini-desktop-acp.exe',
            acp_agent_args: '-mode chat',
            acp_agent_env: '',
            acp_agent_auth_method: '',
            acp_agent_auth_token: '',
            acp_agent_auth_params: '',
        });
    });

    it('disables the Gemini Desktop ACP checkbox when the bridge binary is missing', async () => {
        DiscoverLocalACPTargetsMock.mockResolvedValueOnce({
            ok: true,
            candidates: [
                {
                    id: 'gemini-desktop',
                    name: 'Gemini 桌面端（任务模式）',
                    kind: 'stdio',
                    command: '',
                    args: ['-mode', 'task'],
                    exists: false,
                    detail: '未找到 gemini-desktop-acp.exe',
                },
            ],
        });

        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        const toggle = await screen.findByLabelText(/Gemini 桌面端 ACP/) as HTMLInputElement;
        expect(toggle.disabled).toBe(true);
        expect(screen.getByText('未找到 gemini-desktop-acp.exe')).toBeTruthy();
    });

    it('lets the user enable another installed local ACP bridge in one click', async () => {
        DiscoverLocalACPTargetsMock.mockResolvedValueOnce({
            ok: true,
            candidates: [
                {
                    id: 'antigravity',
                    name: 'Antigravity (agy acp)',
                    kind: 'stdio',
                    command: 'C:\\agy\\agy.exe',
                    args: ['acp'],
                    exists: true,
                },
            ],
        });

        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        const btn = await screen.findByRole('button', { name: 'Antigravity (agy acp)' });
        fireEvent.click(btn);

        expect(PatchConfigFieldsMock).toHaveBeenCalledWith({
            acp_client_enabled: true,
            acp_agent_transport: 'stdio',
            acp_agent_command: 'C:\\agy\\agy.exe',
            acp_agent_args: 'acp',
        });
    });

    it('recognizes quoted Gemini Desktop paths and quoted chat mode arguments', async () => {
        DiscoverLocalACPTargetsMock.mockResolvedValueOnce({
            ok: true,
            candidates: [
                {
                    id: 'gemini-desktop',
                    name: 'Gemini 桌面端（任务模式）',
                    kind: 'stdio',
                    command: 'C:\\Program Files\\MaClaw\\gemini-desktop-acp.exe',
                    args: ['-mode', 'task'],
                    exists: true,
                },
            ],
        });

        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({
                    acp_client_enabled: true,
                    acp_agent_transport: 'stdio',
                    acp_agent_command: '"C:\\Program Files\\MaClaw\\gemini-desktop-acp.exe"',
                    acp_agent_args: '-mode "chat"',
                })}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        const toggle = await screen.findByLabelText(/Gemini 桌面端 ACP/) as HTMLInputElement;
        expect(toggle.checked).toBe(true);
        expect((screen.getByLabelText(/对话模式/) as HTMLInputElement).checked).toBe(true);
        expect(screen.getByText('手动配置 / 高级选项')).toBeTruthy();
    });
});

describe('ProgrammingToolsSettingsPanel local ACP targets', () => {
    it('lists the built-in and external targets and saves the cloud-bot toggle', async () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        expect(await screen.findByTestId('local-acp-target-antigravity')).toBeTruthy();
        expect(screen.getByTestId('local-acp-target-maclaw')).toBeTruthy();
        expect(screen.getByText(/云 Bot 只能使用已启用并勾选「允许云 Bot」的目标/)).toBeTruthy();
        expect((screen.getByLabelText(/允许云 Bot/) as HTMLInputElement).checked).toBe(false);

        fireEvent.click(screen.getByLabelText(/允许云 Bot/));
        fireEvent.click(screen.getByRole('button', { name: '保存目标' }));

        await waitFor(() => expect(SaveLocalACPTargetsMock).toHaveBeenCalled());
        const saved = SaveLocalACPTargetsMock.mock.calls[0][0] as any[];
        const ag = saved.find((t) => t.id === 'antigravity');
        expect(ag).toBeTruthy();
        expect(ag.allow_cloud_bots).toBe(true);
        expect(ag.builtin).toBeFalsy();
        const builtin = saved.find((t) => t.id === 'maclaw');
        expect(builtin.builtin).toBe(true);
        expect(builtin.kind).toBe('host');
    });

    it('runs the explicit handshake test only when asked', async () => {
        render(
            <ProgrammingToolsSettingsPanel
                config={new corelib.AppConfig({})}
                setConfig={vi.fn()}
                lang="zh-Hans"
            />,
        );

        await screen.findByTestId('local-acp-target-antigravity');
        expect(ProbeLocalACPTargetMock).not.toHaveBeenCalled();
        fireEvent.click(screen.getByRole('button', { name: '测试握手' }));
        await waitFor(() => expect(ProbeLocalACPTargetMock).toHaveBeenCalled());
        expect(await screen.findByText(/握手成功/)).toBeTruthy();
    });
});

