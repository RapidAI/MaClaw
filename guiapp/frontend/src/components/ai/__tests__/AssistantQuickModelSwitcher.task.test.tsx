// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { AssistantQuickModelSwitcher } from '../AssistantQuickModelSwitcher';
import { overlayTheme } from '../aiAssistantPanelTheme';

vi.mock('../../../wailsjs/go/main/App', () => ({}));

describe('open-task model menu', () => {
    afterEach(() => cleanup());

    it('puts Use model assignment first and leaves the global menu unchanged', () => {
        const onFollow = vi.fn();
        render(
            <AssistantQuickModelSwitcher
                lang="zh"
                theme={overlayTheme}
                availableProviders={[
                    { id: 'devin', name: 'Devin', url: '', configured: true, isHubService: true },
                    { id: 'local', name: 'Local', url: '', configured: true, isHubService: false },
                ]}
                currentModel="swe-2-max"
                modelOptions={['swe-2-max']}
                onSwitchProvider={vi.fn()}
                onSwitchModel={vi.fn()}
                onAddCustomModel={vi.fn()}
                onFollowAssignment={onFollow}
                followsAssignment
                labelOverride="本任务 · Devin · swe-2-max"
                chipTestId="composer-model-chip"
            />,
        );
        expect(screen.getByTestId('composer-model-chip').textContent).toContain('本任务');
        fireEvent.click(screen.getByTestId('composer-model-chip'));
        const rows = Array.from(screen.getByTestId('qs-model-menu').querySelectorAll('[role="option"]'));
        expect(rows[0].getAttribute('data-testid')).toBe('qs-model-menu-follow');
        expect(rows[0].textContent).toContain('使用模型分配');
        const add = screen.getByTestId('qs-model-menu-add-custom');
        expect(rows.indexOf(add)).toBe(2);
        fireEvent.click(rows[0]);
        expect(onFollow).toHaveBeenCalledTimes(1);
        cleanup();

        render(
            <AssistantQuickModelSwitcher
                lang="zh"
                theme={overlayTheme}
                availableProviders={[
                    { id: 'devin', name: 'Devin', url: '', configured: true, isHubService: true },
                    { id: 'local', name: 'Local', url: '', configured: true, isHubService: false },
                ]}
                currentModel="swe-2-max"
                modelOptions={['swe-2-max']}
                onSwitchProvider={vi.fn()}
                onSwitchModel={vi.fn()}
                onAddCustomModel={vi.fn()}
            />,
        );
        fireEvent.click(screen.getByTestId('qs-model-chip'));
        expect(screen.queryByTestId('qs-model-menu-follow')).toBeNull();
        const plain = Array.from(screen.getByTestId('qs-model-menu').querySelectorAll('[role="option"]'));
        expect(plain[0].textContent).toContain('Local');
        expect(screen.getByTestId('qs-model-menu-add-custom')).toBe(plain[1]);
        expect(screen.queryByTestId('qs-model-menu-coding-follow')).toBeNull();
    });

    it('adds review and coding inside the same menu without moving the first rows', () => {
        const onFollow = vi.fn();
        const onCodingFollow = vi.fn();
        render(
            <AssistantQuickModelSwitcher
                lang="zh"
                theme={overlayTheme}
                availableProviders={[
                    { id: 'devin', name: 'Devin', url: '', configured: true, isHubService: true },
                    { id: 'local', name: 'Local', url: '', configured: true, isHubService: false },
                ]}
                currentModel="swe-2-max"
                modelOptions={['swe-2-max']}
                onSwitchProvider={vi.fn()}
                onSwitchModel={vi.fn()}
                onAddCustomModel={vi.fn()}
                onFollowAssignment={onFollow}
                followsAssignment
                chipTestId="composer-model-chip"
                codingSection={{
                    follows: true,
                    providerId: 'devin',
                    providerName: 'Devin',
                    model: 'coder-model',
                    modelOptions: ['swe-2-max', 'coder-model'],
                    providers: [
                        { id: 'devin', name: 'Devin', url: '', configured: true, isHubService: true },
                        { id: 'local', name: 'Local', url: '', configured: true, isHubService: false },
                    ],
                    onFollow: onCodingFollow,
                    onSwitchProvider: vi.fn(),
                    onSwitchModel: vi.fn(),
                }}
            />,
        );
        fireEvent.click(screen.getByTestId('composer-model-chip'));
        const menu = screen.getByTestId('qs-model-menu');
        const rows = Array.from(menu.querySelectorAll('[role="option"]'));
        expect(rows[0].getAttribute('data-testid')).toBe('qs-model-menu-follow');
        const add = screen.getByTestId('qs-model-menu-add-custom');
        expect(rows.indexOf(add)).toBe(2);
        const codingFollow = screen.getByTestId('qs-model-menu-coding-follow');
        expect(rows.indexOf(codingFollow)).toBeGreaterThan(2);
        expect(codingFollow.textContent).toContain('与审查相同');
        expect(codingFollow.textContent).toContain('Devin');
        expect(codingFollow.textContent).toContain('swe-2-max');
        expect(codingFollow.textContent).not.toContain('coder-model');
        expect(codingFollow.getAttribute('title')).toContain('Devin · swe-2-max');
        expect(menu.textContent).toContain('审查');
        expect(menu.textContent).toContain('编码');
        expect(menu.querySelectorAll('.mc-composer-model-chip').length).toBe(0);
        fireEvent.click(codingFollow);
        expect(onCodingFollow).toHaveBeenCalledTimes(1);
        expect(onFollow).not.toHaveBeenCalled();
    });

    it('names the review model under 与审查相同 without a fee badge', () => {
        render(
            <AssistantQuickModelSwitcher
                lang="zh"
                theme={overlayTheme}
                availableProviders={[
                    { id: 'devin', name: 'Devin', url: '', configured: true, isHubService: true },
                ]}
                currentModel="official-mid"
                modelOptions={['official-mid']}
                onSwitchProvider={vi.fn()}
                onSwitchModel={vi.fn()}
                onFollowAssignment={vi.fn()}
                followsAssignment
                chipTestId="composer-model-chip"
                codingSection={{
                    follows: false,
                    providerId: 'local',
                    providerName: 'Local',
                    model: 'coder-model',
                    modelOptions: ['coder-model'],
                    providers: [
                        { id: 'local', name: 'Local', url: '', configured: true, isHubService: false },
                        { id: 'devin', name: 'Devin', url: '', configured: true, isHubService: true },
                    ],
                    onFollow: vi.fn(),
                    onSwitchProvider: vi.fn(),
                    onSwitchModel: vi.fn(),
                }}
            />,
        );
        fireEvent.click(screen.getByTestId('composer-model-chip'));
        const codingFollow = screen.getByTestId('qs-model-menu-coding-follow');
        expect(codingFollow.textContent).toContain('与审查相同');
        expect(codingFollow.textContent).toContain('Devin · mid');
        expect(codingFollow.textContent).not.toContain('×');
        expect(codingFollow.textContent).not.toContain('coder-model');
    });

    it('keeps a non-official model id under 与审查相同', () => {
        render(
            <AssistantQuickModelSwitcher
                lang="zh"
                theme={overlayTheme}
                availableProviders={[
                    { id: 'local', name: 'Local', url: '', configured: true, isHubService: false },
                ]}
                currentModel="official-mid"
                modelOptions={['official-mid']}
                onSwitchProvider={vi.fn()}
                onSwitchModel={vi.fn()}
                onFollowAssignment={vi.fn()}
                followsAssignment
                chipTestId="composer-model-chip"
                codingSection={{
                    follows: false,
                    providerId: 'devin',
                    providerName: 'Devin',
                    model: 'coder-model',
                    modelOptions: ['coder-model'],
                    providers: [
                        { id: 'devin', name: 'Devin', url: '', configured: true, isHubService: true },
                    ],
                    onFollow: vi.fn(),
                    onSwitchProvider: vi.fn(),
                    onSwitchModel: vi.fn(),
                }}
            />,
        );
        fireEvent.click(screen.getByTestId('composer-model-chip'));
        const codingFollow = screen.getByTestId('qs-model-menu-coding-follow');
        expect(codingFollow.textContent).toContain('Local · official-mid');
        expect(codingFollow.textContent).not.toContain('×');
        expect(codingFollow.textContent).not.toContain('coder-model');
    });
});
