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
