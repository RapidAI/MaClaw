import { beforeEach, describe, expect, it, vi } from 'vitest';
import { readFileSync, readdirSync } from 'node:fs';
import { join } from 'node:path';
import { act, renderHook, waitFor } from '@testing-library/react';
import { corelib, main } from '../../../../wailsjs/go/models';

const runtimeHandlers = new Map<string, (payload?: unknown) => void>();
const startRemoteSessionMock = vi.fn();
const startRemoteHandoffSessionMock = vi.fn();
const listValidProvidersMock = vi.fn();
const loadConfigMock = vi.fn();
const listRemoteToolMetadataMock = vi.fn();
const listRemoteSessionsMock = vi.fn();
const getRemoteActivationStatusMock = vi.fn();
const getRemoteConnectionStatusMock = vi.fn();
const getLastRemoteSmokeReportMock = vi.fn();
const getRemoteToolReadinessMock = vi.fn();
const getRemoteToolLaunchProbeMock = vi.fn();
const getRemotePTYProbeMock = vi.fn();
const runRemoteToolSmokeMock = vi.fn();
const startBrowserSessionMock = vi.fn();
const activateRemoteMock = vi.fn();
const probeRemoteHubMock = vi.fn();
const verifyRemoteActivationMock = vi.fn();
const reconnectRemoteHubMock = vi.fn();
const clearRemoteActivationMock = vi.fn();
const patchConfigFieldsMock = vi.fn();
const saveConfigMock = vi.fn();
const checkToolsStatusMock = vi.fn();
const installToolOnDemandMock = vi.fn();
const sendRemoteSessionInputMock = vi.fn();
const interruptRemoteSessionMock = vi.fn();
const killRemoteSessionMock = vi.fn();

vi.mock('../../../../wailsjs/go/main/App', () => ({
    ActivateRemote: (...args: unknown[]) => activateRemoteMock(...args),
    CheckToolsStatus: (...args: unknown[]) => checkToolsStatusMock(...args),
    ClearRemoteActivation: (...args: unknown[]) => clearRemoteActivationMock(...args),
    GetLastRemoteSmokeReport: (...args: unknown[]) => getLastRemoteSmokeReportMock(...args),
    GetRemoteActivationStatus: (...args: unknown[]) => getRemoteActivationStatusMock(...args),
    GetRemoteConnectionStatus: (...args: unknown[]) => getRemoteConnectionStatusMock(...args),
    GetRemotePTYProbe: (...args: unknown[]) => getRemotePTYProbeMock(...args),
    GetRemoteToolLaunchProbe: (...args: unknown[]) => getRemoteToolLaunchProbeMock(...args),
    GetRemoteToolReadiness: (...args: unknown[]) => getRemoteToolReadinessMock(...args),
    InstallToolOnDemand: (...args: unknown[]) => installToolOnDemandMock(...args),
    LoadConfig: (...args: unknown[]) => loadConfigMock(...args),
    LoadConfigForUI: (...args: unknown[]) => loadConfigMock(...args),
    ListRemoteSessionSummaries: (...args: unknown[]) => listRemoteSessionsMock(...args),
    ListRemoteToolMetadata: (...args: unknown[]) => listRemoteToolMetadataMock(...args),
    ListValidProviders: (...args: unknown[]) => listValidProvidersMock(...args),
    ProbeRemoteHub: (...args: unknown[]) => probeRemoteHubMock(...args),
    PatchConfigFields: (...args: unknown[]) => patchConfigFieldsMock(...args),
    ReconnectRemoteHub: (...args: unknown[]) => reconnectRemoteHubMock(...args),
    RunRemoteToolSmoke: (...args: unknown[]) => runRemoteToolSmokeMock(...args),
    StartBrowserSession: (...args: unknown[]) => startBrowserSessionMock(...args),
    SaveConfig: (...args: unknown[]) => saveConfigMock(...args),
    SendRemoteSessionInput: (...args: unknown[]) => sendRemoteSessionInputMock(...args),
    InterruptRemoteSession: (...args: unknown[]) => interruptRemoteSessionMock(...args),
    KillRemoteSession: (...args: unknown[]) => killRemoteSessionMock(...args),
    StartRemoteHandoffSession: (...args: unknown[]) => startRemoteHandoffSessionMock(...args),
    StartRemoteSession: (...args: unknown[]) => startRemoteSessionMock(...args),
    VerifyRemoteActivation: (...args: unknown[]) => verifyRemoteActivationMock(...args),
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: vi.fn((event: string, handler: (payload?: unknown) => void) => {
        runtimeHandlers.set(event, handler);
        return () => runtimeHandlers.delete(event);
    }),
    EventsOff: vi.fn((event: string) => {
        runtimeHandlers.delete(event);
    }),
}));

import { useRemotePanel } from '../useRemotePanel';

function buildConfig(overrides: Record<string, unknown> = {}) {
    return new corelib.AppConfig({
        active_tool: 'claude',
        remote_enabled: true,
        remote_hub_url: 'https://hub.example.com',
        remote_email: 'user@example.com',
        projects: [{ id: 'p1', path: '/workspace', use_proxy: false }],
        claude: {
            current_model: '王',
            models: [
                { model_name: 'Original', api_key: '', model_id: '' },
                { model_name: '王', api_key: 'secret', model_id: 'model-wang' },
            ],
        },
        codex: {
            current_model: 'DeepSeek',
            models: [
                { model_name: 'Original', api_key: '', model_id: '' },
                { model_name: 'DeepSeek', api_key: 'codex-key', model_id: 'deepseek-chat' },
            ],
        },
        ...overrides,
    });
}

describe('useRemotePanel provider sync', () => {
    beforeEach(() => {
        runtimeHandlers.clear();
        vi.clearAllMocks();
        startRemoteSessionMock.mockResolvedValue(undefined);
        startRemoteHandoffSessionMock.mockResolvedValue(undefined);
        loadConfigMock.mockResolvedValue(buildConfig());
        listValidProvidersMock.mockResolvedValue([
            { name: 'Original', model_id: '', is_default: false },
            { name: '王', model_id: 'model-wang', is_default: true },
        ]);
        listRemoteToolMetadataMock.mockResolvedValue([{ name: 'claude', display_name: 'Claude Code' }, { name: 'codex', display_name: 'Codex' }]);
        listRemoteSessionsMock.mockResolvedValue([]);
        getRemoteActivationStatusMock.mockResolvedValue({ activated: true });
        getRemoteConnectionStatusMock.mockResolvedValue({ connected: true });
        getLastRemoteSmokeReportMock.mockResolvedValue({ exists: false, report: null });
        getRemoteToolReadinessMock.mockResolvedValue({});
        getRemoteToolLaunchProbeMock.mockResolvedValue({});
        getRemotePTYProbeMock.mockResolvedValue({});
        runRemoteToolSmokeMock.mockResolvedValue({});
        startBrowserSessionMock.mockResolvedValue({ id: 'browser-1', tool: 'browser' });
        activateRemoteMock.mockResolvedValue(undefined);
        probeRemoteHubMock.mockResolvedValue({ invitation_code_required: false });
        verifyRemoteActivationMock.mockResolvedValue(true);
        reconnectRemoteHubMock.mockResolvedValue(undefined);
        clearRemoteActivationMock.mockResolvedValue(undefined);
        patchConfigFieldsMock.mockImplementation(async (patch: Record<string, unknown>) => buildConfig(patch));
        saveConfigMock.mockResolvedValue(undefined);
        checkToolsStatusMock.mockResolvedValue([]);
        installToolOnDemandMock.mockResolvedValue(undefined);
        sendRemoteSessionInputMock.mockResolvedValue(undefined);
        interruptRemoteSessionMock.mockResolvedValue(undefined);
        killRemoteSessionMock.mockResolvedValue(undefined);
    });

    it('does not launch an external programming tool from quick start', async () => {
        const showToastMessage = vi.fn();
        const { result } = renderHook(() => useRemotePanel({
            config: buildConfig(),
            setConfig: vi.fn(),
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (en: string) => en,
            showToastMessage,
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        await waitFor(() => {
            expect(result.current.selectedProvider).toBe('王');
            expect(result.current.remoteActivationStatus?.activated).toBe(true);
        });

        await act(async () => {
            await result.current.quickStartRemoteSession('claude');
        });

        expect(startRemoteSessionMock).not.toHaveBeenCalled();
        expect(showToastMessage).toHaveBeenCalledWith(
            'External programming tools are disabled. Use the built-in AI assistant.',
            4000,
        );
        expect(startBrowserSessionMock).not.toHaveBeenCalled();
    });

    it('starts the built-in browser agent instead of an external programming tool', async () => {
        const showToastMessage = vi.fn();
        listRemoteToolMetadataMock.mockResolvedValue([
            { name: 'browser', display_name: 'Browser Agent', visible: true, installed: true, can_start: true },
            { name: 'claude', display_name: 'Claude Code', visible: true, can_start: false },
        ]);
        const { result } = renderHook(() => useRemotePanel({
            config: buildConfig({ active_tool: 'browser' }),
            setConfig: vi.fn(),
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (en: string) => en,
            showToastMessage,
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        await waitFor(() => {
            expect(result.current.selectedRemoteTool).toBe('browser');
            expect(result.current.selectedRemoteToolCanStart).toBe(true);
        });

        await act(async () => {
            await result.current.startRemoteSession();
        });

        expect(startBrowserSessionMock).toHaveBeenCalledWith({ reuse_existing: true });
        expect(startRemoteSessionMock).not.toHaveBeenCalled();
        expect(showToastMessage).toHaveBeenCalledWith("remoteStartBrowser", 3000);
        expect(showToastMessage).not.toHaveBeenCalledWith(
            'External programming tools are disabled. Use the built-in AI assistant.',
            4000,
        );
    });

    it('does not run a smoke launch for a tool that cannot start', async () => {
        const showToastMessage = vi.fn();
        listRemoteToolMetadataMock.mockResolvedValue([
            { name: 'claude', display_name: 'Claude Code', visible: true, can_start: false },
        ]);
        const { result } = renderHook(() => useRemotePanel({
            config: buildConfig(),
            setConfig: vi.fn(),
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (en: string) => en,
            showToastMessage,
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        await waitFor(() => {
            expect(result.current.selectedRemoteToolCanStart).toBe(false);
        });

        await act(async () => {
            await result.current.runRemoteSmoke();
        });

        expect(runRemoteToolSmokeMock).not.toHaveBeenCalled();
        expect(showToastMessage).toHaveBeenCalledWith(
            'External programming tools are disabled. Use the built-in AI assistant.',
            4000,
        );
    });

    it('shows the disabled reason in the interface language', async () => {
        const reason = 'external programming tools are disabled; use the built-in AI assistant';
        listRemoteToolMetadataMock.mockResolvedValue([
            { name: 'claude', display_name: 'Claude', visible: true, can_start: false, unavailable_reason: reason, readiness_hint: reason },
        ]);
        const { result } = renderHook(() => useRemotePanel({
            config: buildConfig(),
            setConfig: vi.fn(),
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (_en: string, zhHans: string) => zhHans,
            showToastMessage: vi.fn(),
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        await waitFor(() => {
            expect(result.current.selectedRemoteToolCanStart).toBe(false);
            expect(result.current.selectedRemoteToolUnavailableReason).toBe('外部编程工具已停用，请使用内置 AI 助手。');
            expect(result.current.getRemoteToolConfigHint('claude')).toBe('外部编程工具已停用，请使用内置 AI 助手。');
        });
    });

    it('syncs remote selected provider back to shared tool current_model', async () => {
        const setConfig = vi.fn();
        const config = buildConfig({ active_tool: 'codex' });
        listValidProvidersMock.mockResolvedValue([
            { name: 'Original', model_id: '', is_default: false },
            { name: 'DeepSeek', model_id: 'deepseek-chat', is_default: true },
        ]);

        const { result } = renderHook(() => useRemotePanel({
            config,
            setConfig,
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (en: string) => en,
            showToastMessage: vi.fn(),
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        await waitFor(() => {
            expect(result.current.selectedRemoteTool).toBe('codex');
            expect(result.current.selectedProvider).toBe('DeepSeek');
        });

        act(() => {
            result.current.setSelectedProvider('Original');
        });

        await waitFor(() => {
            expect(patchConfigFieldsMock).toHaveBeenCalledWith({ tool_current_model: { tool: 'codex', model: 'Original' } });
            expect(setConfig).toHaveBeenCalled();
        });
    });

    it('normalizes removed active tools before selecting remote tool', async () => {
        const { result } = renderHook(() => useRemotePanel({
            config: buildConfig({ active_tool: 'cursor' }),
            setConfig: vi.fn(),
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (en: string) => en,
            showToastMessage: vi.fn(),
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        await waitFor(() => {
            expect(result.current.selectedRemoteTool).toBe('claude');
        });
    });

    it('filters removed tools from remote metadata before rendering tool choices', async () => {
        listRemoteToolMetadataMock.mockResolvedValue([
            { name: 'cursor', display_name: 'Removed Tool', visible: true },
            { name: 'codebuddy', display_name: 'CodeBuddy', visible: true },
            { name: 'custom-oem', display_name: 'Custom OEM', visible: true },
            { name: 'Claude', display_name: 'Claude Code', visible: true },
        ]);

        const { result } = renderHook(() => useRemotePanel({
            config: buildConfig(),
            setConfig: vi.fn(),
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (en: string) => en,
            showToastMessage: vi.fn(),
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        await waitFor(() => {
            expect(result.current.visibleRemoteTools.map((tool) => tool.name)).toEqual(['codebuddy', 'custom-oem', 'claude']);
        });
    });

    it('does not offer auto-install for custom remote tools that cannot start', async () => {
        listRemoteToolMetadataMock.mockResolvedValue([
            { name: 'custom-oem', display_name: 'Custom OEM', visible: true, installed: false, can_start: false, unavailable_reason: 'tool is not installed' },
        ]);

        const { result } = renderHook(() => useRemotePanel({
            config: buildConfig({ active_tool: 'custom-oem' }),
            setConfig: vi.fn(),
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (en: string) => en,
            showToastMessage: vi.fn(),
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        await waitFor(() => {
            expect(result.current.selectedRemoteTool).toBe('custom-oem');
            expect(result.current.selectedRemoteToolCanStart).toBe(false);
            expect(result.current.remoteSuggestedAction).toBeNull();
        });
    });

    it('preserves pending default launch mode when saving selected provider', async () => {
        const config = buildConfig({
            active_tool: 'codex',
            default_launch_mode: 'local',
            remote_enabled: false,
        });
        listValidProvidersMock.mockResolvedValue([
            { name: 'Original', model_id: '', is_default: false },
            { name: 'DeepSeek', model_id: 'deepseek-chat', is_default: true },
        ]);

        const { result } = renderHook(() => useRemotePanel({
            config,
            setConfig: vi.fn(),
            getPendingDefaultLaunchMode: () => 'remote',
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (en: string) => en,
            showToastMessage: vi.fn(),
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        await waitFor(() => {
            expect(result.current.selectedProvider).toBe('DeepSeek');
        });

        act(() => {
            result.current.setSelectedProvider('Original');
        });

        await waitFor(() => {
            expect(patchConfigFieldsMock).toHaveBeenCalledWith({
                tool_current_model: { tool: 'codex', model: 'Original' },
                default_launch_mode: 'remote',
            });
        });
    });

    it('preserves pending default launch mode when saving another remote field', async () => {
        const setConfig = vi.fn();
        loadConfigMock.mockResolvedValue(buildConfig({
            default_launch_mode: 'local',
            remote_enabled: false,
            remote_email: 'old@example.com',
        }));

        const { result } = renderHook(() => useRemotePanel({
            config: buildConfig({
                default_launch_mode: 'local',
                remote_enabled: false,
                remote_email: 'old@example.com',
            }),
            setConfig,
            getPendingDefaultLaunchMode: () => 'remote',
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (en: string) => en,
            showToastMessage: vi.fn(),
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        await act(async () => {
            await result.current.saveRemoteConfigField({ remote_email: 'new@example.com' });
        });

        expect(patchConfigFieldsMock).toHaveBeenCalledWith({ remote_email: 'new@example.com', default_launch_mode: 'remote' });
        expect(saveConfigMock).not.toHaveBeenCalled();
    });

    it('patches system scalar fields without saving stale full config', async () => {
        const setConfig = vi.fn();
        const config = buildConfig({ screen_dim_timeout_min: 3 });

        const { result } = renderHook(() => useRemotePanel({
            config,
            setConfig,
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (en: string) => en,
            showToastMessage: vi.fn(),
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        await act(async () => {
            await result.current.saveRemoteConfigField({ screen_dim_timeout_min: 7 } as any);
        });

        expect(patchConfigFieldsMock).toHaveBeenCalledWith({ screen_dim_timeout_min: 7 });
        expect(saveConfigMock).not.toHaveBeenCalledWith(expect.objectContaining({ screen_dim_timeout_min: 7 }));
        expect(setConfig).toHaveBeenCalledWith(expect.objectContaining({ screen_dim_timeout_min: 7 }));
    });

    it('patches onboarding completion through the atomic endpoint', async () => {
        const setConfig = vi.fn();
        const config = buildConfig({ onboarding_done: false });

        const { result } = renderHook(() => useRemotePanel({
            config,
            setConfig,
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (en: string) => en,
            showToastMessage: vi.fn(),
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        await act(async () => {
            await result.current.saveRemoteConfigField({ onboarding_done: true } as any);
        });

        expect(patchConfigFieldsMock).toHaveBeenCalledWith({ onboarding_done: true });
        expect(saveConfigMock).not.toHaveBeenCalled();
        expect(setConfig).toHaveBeenCalledWith(expect.objectContaining({ onboarding_done: true }));
    });

    it('patches IM settings through the atomic endpoint', async () => {
        const setConfig = vi.fn();
        const config = buildConfig({
            im_progress_nudge_enabled: true,
            qqbot_enabled: false,
            thirdparty_gateway_port: 18777,
        });

        const { result } = renderHook(() => useRemotePanel({
            config,
            setConfig,
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (en: string) => en,
            showToastMessage: vi.fn(),
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        const patch = {
            im_progress_nudge_enabled: false,
            qqbot_enabled: true,
            qqbot_app_id: 'qq-app',
            qqbot_app_secret: 'qq-secret',
            telegram_bot_enabled: true,
            telegram_bot_token: 'tg-token',
            lansenger_enabled: true,
            lansenger_app_id: 'lx-app',
            lansenger_app_secret: 'lx-secret',
            lansenger_gateway_url: 'https://apigw.example.com',
            lansenger_wss_url: 'wss://ws.example.com',
            thirdparty_gateway_enabled: true,
            thirdparty_gateway_token: 'gateway-token',
            thirdparty_gateway_host: '127.0.0.1',
            thirdparty_gateway_port: 18888,
        };

        await act(async () => {
            await result.current.saveRemoteConfigField(patch as any);
        });

        expect(patchConfigFieldsMock).toHaveBeenCalledWith(patch);
        expect(saveConfigMock).not.toHaveBeenCalled();
        expect(setConfig).toHaveBeenCalledWith(expect.objectContaining(patch));
    });

    it('leaves default launch mode untouched when no pending mode exists', async () => {
        loadConfigMock.mockResolvedValue(buildConfig({
            default_launch_mode: 'local',
            remote_enabled: false,
            remote_email: 'old@example.com',
        }));

        const { result } = renderHook(() => useRemotePanel({
            config: buildConfig({
                default_launch_mode: 'local',
                remote_enabled: false,
                remote_email: 'old@example.com',
            }),
            setConfig: vi.fn(),
            getPendingDefaultLaunchMode: () => null,
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (en: string) => en,
            showToastMessage: vi.fn(),
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        await act(async () => {
            await result.current.saveRemoteConfigField({ remote_email: 'new@example.com' });
        });

        expect(patchConfigFieldsMock).toHaveBeenCalledWith({ remote_email: 'new@example.com' });
        expect(saveConfigMock).not.toHaveBeenCalled();
    });

    it('does not change default_launch_mode when saving remote_enabled directly', async () => {
        loadConfigMock.mockResolvedValue(buildConfig({
            default_launch_mode: 'local',
            remote_enabled: false,
        }));

        const { result } = renderHook(() => useRemotePanel({
            config: buildConfig({
                default_launch_mode: 'local',
                remote_enabled: false,
            }),
            setConfig: vi.fn(),
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (en: string) => en,
            showToastMessage: vi.fn(),
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        await act(async () => {
            await result.current.saveRemoteConfigField({ remote_enabled: true });
        });

        expect(patchConfigFieldsMock).toHaveBeenCalledWith({ remote_enabled: true });
        expect(saveConfigMock).not.toHaveBeenCalled();
    });

    it('preserves explicitly supplied launch mode and remote enabled independently', async () => {
        loadConfigMock.mockResolvedValue(buildConfig({
            default_launch_mode: 'remote',
            remote_enabled: true,
        }));

        const { result } = renderHook(() => useRemotePanel({
            config: buildConfig({
                default_launch_mode: 'remote',
                remote_enabled: true,
            }),
            setConfig: vi.fn(),
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (en: string) => en,
            showToastMessage: vi.fn(),
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        await act(async () => {
            await result.current.saveRemoteConfigField({ default_launch_mode: 'local', remote_enabled: true });
        });

        expect(patchConfigFieldsMock).toHaveBeenCalledWith({ default_launch_mode: 'local', remote_enabled: true });
        expect(saveConfigMock).not.toHaveBeenCalled();
    });

    it('persists and confirms the Welcome audio switch', async () => {
        const confirmed = buildConfig({ hardware_welcome_enabled: true } as any);
        patchConfigFieldsMock.mockResolvedValue(confirmed);
        const setConfig = vi.fn();
        const { result } = renderHook(() => useRemotePanel({
            config: buildConfig({ hardware_welcome_enabled: false } as any),
            setConfig,
            setToolStatuses: vi.fn(),
            getSelectedProjectForRemote: () => '/workspace',
            selectedProjectForLaunch: 'p1',
            navTab: 'settings',
            translate: (key: string) => key,
            formatText: (key: string, values?: Record<string, string>) => values ? `${key}:${JSON.stringify(values)}` : key,
            localizeText: (en: string) => en,
            showToastMessage: vi.fn(),
            onDemandInstallingTool: '',
            setOnDemandInstallingTool: vi.fn(),
        }));

        await act(async () => {
            await result.current.saveRemoteConfigField({ hardware_welcome_enabled: true } as any);
        });

        expect(patchConfigFieldsMock).toHaveBeenCalledWith({ hardware_welcome_enabled: true });
        expect(setConfig).toHaveBeenLastCalledWith(expect.objectContaining({ hardware_welcome_enabled: true }));
    });

    it('keeps saveRemoteConfigField callers covered by the atomic whitelist', () => {
        const srcDir = join(process.cwd(), 'src');
        const useRemotePanelSource = readFileSync(join(srcDir, 'components/remote/useRemotePanel.ts'), 'utf8');
        const whitelistStart = useRemotePanelSource.indexOf('const atomicPatchFields');
        const whitelistSource = useRemotePanelSource.slice(
            whitelistStart,
            whitelistStart + useRemotePanelSource.slice(whitelistStart).indexOf(']);'),
        );
        const whitelist = new Set([...whitelistSource.matchAll(/'([a-z0-9_]+)'/g)].map((match) => match[1]));
        const files: string[] = [];
        const walk = (dir: string) => {
            for (const entry of readdirSync(dir, { withFileTypes: true })) {
                const fullPath = join(dir, entry.name);
                if (entry.isDirectory()) walk(fullPath);
                else if (/\.(ts|tsx)$/.test(entry.name)) files.push(fullPath);
            }
        };
        walk(srcDir);
        const keys = new Set<string>();
        for (const file of files) {
            const source = readFileSync(file, 'utf8');
            for (const match of source.matchAll(/saveRemoteConfigField\(\{\s*([a-zA-Z0-9_]+)/g)) {
                keys.add(match[1]);
            }
            if (source.includes('saveRemoteConfigField(patch)')) {
                keys.add('thirdparty_gateway_enabled');
                keys.add('thirdparty_gateway_token');
            }
        }
        const missing = [...keys].filter((key) => !whitelist.has(key)).sort();
        expect(missing).toEqual([]);
    }, 30000);
});
