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
        expect(screen.queryByTestId('qs-model-menu-role-review')).toBeNull();
    });

    it('opens a two-level menu on a coding task: roles first, then each role picker', () => {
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
        // First level: ONLY the two role rows, each naming its current pick.
        const rows = Array.from(menu.querySelectorAll('[role="option"]'));
        expect(rows).toHaveLength(2);
        // Coding first: it is the row users configure most.
        expect(rows[0].getAttribute('data-testid')).toBe('qs-model-menu-role-coding');
        expect(rows[1].getAttribute('data-testid')).toBe('qs-model-menu-role-review');
        expect(menu.getAttribute('aria-label')).toContain('编码或审查模型');
        const reviewRole = screen.getByTestId('qs-model-menu-role-review');
        const codingRole = screen.getByTestId('qs-model-menu-role-coding');
        expect(reviewRole.textContent).toContain('审查模型');
        expect(reviewRole.textContent).toContain('Devin · swe-2-max');
        expect(codingRole.textContent).toContain('编码模型');
        // The coding row names the pair the coding slot resolves to — the
        // 模型分配's coding model while it follows, never the review pair.
        // Showing the review pair here made a follow state read as
        // "coding = review" and a normalized pick look like it never landed
        // (2026-12-19 field report).
        expect(codingRole.textContent).not.toContain('与审查相同');
        expect(codingRole.textContent).toContain('Devin · coder-model');
        expect(codingRole.textContent).not.toContain('swe-2-max');
        expect(menu.textContent).toContain('审查模型');
        expect(menu.textContent).toContain('编码模型');
        expect(menu.querySelectorAll('.mc-composer-model-chip').length).toBe(0);
        expect(screen.queryByTestId('qs-model-menu-follow')).toBeNull();
        expect(screen.queryByTestId('qs-model-menu-add-custom')).toBeNull();
        expect(screen.queryByTestId('qs-model-menu-coding-follow')).toBeNull();

        // The coding entry swaps the rows to the coding picker. Its follow
        // row is 使用模型分配 (clear the coding pin) with no detail line.
        fireEvent.click(codingRole);
        const codingFollow = screen.getByTestId('qs-model-menu-coding-follow');
        expect(codingFollow.textContent).toContain('使用模型分配');
        expect(codingFollow.textContent).not.toContain('与审查相同');
        expect(codingFollow.textContent).not.toContain('Devin · swe-2-max');
        expect(screen.getByTestId('qs-model-menu-back').textContent).toContain('编码模型');
        expect(screen.queryByTestId('qs-model-menu-follow')).toBeNull();
        expect(screen.queryByTestId('qs-model-menu-role-coding')).toBeNull();
        fireEvent.click(codingFollow);
        expect(onCodingFollow).toHaveBeenCalledTimes(1);
        expect(onFollow).not.toHaveBeenCalled();

        // Reopening starts at the first level again; the review entry shows the
        // original rows in their original order.
        fireEvent.click(screen.getByTestId('composer-model-chip'));
        fireEvent.click(screen.getByTestId('qs-model-menu-role-review'));
        const reviewRows = Array.from(screen.getByTestId('qs-model-menu').querySelectorAll('[role="option"]'));
        expect(reviewRows[0].getAttribute('data-testid')).toBe('qs-model-menu-follow');
        const add = screen.getByTestId('qs-model-menu-add-custom');
        expect(reviewRows.indexOf(add)).toBe(2);
        expect(screen.getByTestId('qs-model-menu-back').textContent).toContain('审查模型');
        expect(screen.queryByTestId('qs-model-menu-coding-follow')).toBeNull();

        // Back returns to the two role rows without closing the menu.
        fireEvent.click(screen.getByTestId('qs-model-menu-back'));
        expect(screen.getByTestId('qs-model-menu-role-review')).toBeTruthy();
        expect(screen.getByTestId('qs-model-menu-role-coding')).toBeTruthy();
        expect(screen.queryByTestId('qs-model-menu-back')).toBeNull();
    });

    it('keyboard Enter on the highlighted role row drills into that level', () => {
        render(
            <AssistantQuickModelSwitcher
                lang="zh"
                theme={overlayTheme}
                availableProviders={[
                    { id: 'devin', name: 'Devin', url: '', configured: true, isHubService: true },
                ]}
                currentModel="swe-2-max"
                modelOptions={['swe-2-max']}
                onSwitchProvider={vi.fn()}
                onSwitchModel={vi.fn()}
                chipTestId="composer-model-chip"
                codingSection={{
                    follows: true,
                    providerId: 'devin',
                    providerName: 'Devin',
                    model: 'swe-2-max',
                    modelOptions: ['swe-2-max'],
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
        const menu = screen.getByTestId('qs-model-menu');
        // The menu opens with the keyboard cursor on the first row (编码模型,
        // coding first) and the option ids follow the index, so Enter must
        // drill into the coding level — not the review level.
        const activeId = menu.getAttribute('aria-activedescendant');
        expect(document.getElementById(activeId || '')?.getAttribute('data-testid')).toBe('qs-model-menu-role-coding');
        fireEvent.keyDown(menu, { key: 'Enter' });
        expect(screen.getByTestId('qs-model-menu-back').textContent).toContain('编码模型');
        expect(screen.getByTestId('qs-model-menu-coding-follow')).toBeTruthy();
        // ArrowLeft steps back to the two role rows.
        fireEvent.keyDown(screen.getByTestId('qs-model-menu'), { key: 'ArrowLeft' });
        expect(screen.getByTestId('qs-model-menu-role-coding')).toBeTruthy();
        expect(screen.queryByTestId('qs-model-menu-back')).toBeNull();
    });

    it('warns that a coding pair equal to the review pair leaves the advisor no second view', () => {
        const renderMenu = (sameAsReview: boolean) => render(
            <AssistantQuickModelSwitcher
                lang="zh"
                theme={overlayTheme}
                availableProviders={[
                    { id: 'devin', name: 'Devin', url: '', configured: true, isHubService: true },
                ]}
                currentModel="swe-2-max"
                modelOptions={['swe-2-max']}
                onSwitchProvider={vi.fn()}
                onSwitchModel={vi.fn()}
                chipTestId="composer-model-chip"
                codingSection={{
                    follows: true,
                    sameAsReview,
                    providerId: 'devin',
                    providerName: 'Devin',
                    model: 'swe-2-max',
                    modelOptions: ['swe-2-max'],
                    providers: [
                        { id: 'devin', name: 'Devin', url: '', configured: true, isHubService: true },
                    ],
                    onFollow: vi.fn(),
                    onSwitchProvider: vi.fn(),
                    onSwitchModel: vi.fn(),
                }}
            />,
        );
        renderMenu(true);
        fireEvent.click(screen.getByTestId('composer-model-chip'));
        // The advisory lives on the REVIEW row (the advisor runs there), not
        // on the coding row.
        const reviewRole = screen.getByTestId('qs-model-menu-role-review');
        const codingRole = screen.getByTestId('qs-model-menu-role-coding');
        expect(reviewRole.textContent).toContain('审查模型与编码模型相同');
        expect(reviewRole.textContent).toContain('无法提供独立视角');
        expect(codingRole.textContent).not.toContain('无法提供独立视角');
        cleanup();

        // A distinct coding pair keeps the menu free of the advisory.
        renderMenu(false);
        fireEvent.click(screen.getByTestId('composer-model-chip'));
        expect(screen.getByTestId('qs-model-menu-role-review').textContent).not.toContain('无法提供独立视角');
    });

    it('highlights the current model inside the sublevel and keeps focus there', () => {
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
                chipTestId="composer-model-chip"
                codingSection={{
                    follows: false,
                    providerId: 'devin',
                    providerName: 'Devin',
                    model: 'coder-model',
                    modelOptions: ['swe-2-max', 'coder-model'],
                    providers: [
                        { id: 'devin', name: 'Devin', url: '', configured: true, isHubService: true },
                        { id: 'local', name: 'Local', url: '', configured: true, isHubService: false },
                    ],
                    onFollow: vi.fn(),
                    onSwitchProvider: vi.fn(),
                    onSwitchModel: vi.fn(),
                }}
            />,
        );
        fireEvent.click(screen.getByTestId('composer-model-chip'));
        fireEvent.click(screen.getByTestId('qs-model-menu-role-review'));
        const menu = screen.getByTestId('qs-model-menu');
        // No follow row: the current model sits at index 2 (provider, add-custom,
        // model) — past the two root rows, so a stale clamp would land on
        // 添加自定义模型 instead.
        const activeId = menu.getAttribute('aria-activedescendant') || '';
        expect(document.getElementById(activeId)?.textContent).toContain('swe-2-max');
        // The clicked role row unmounts; focus must stay on the listbox so
        // arrow keys keep working after a mouse click.
        expect(menu).toBe(document.activeElement);
    });

    it('steps back a level on Escape/ArrowLeft before closing', () => {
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
        const chip = screen.getByTestId('composer-model-chip');
        fireEvent.click(chip);
        const menu = screen.getByTestId('qs-model-menu');
        fireEvent.click(screen.getByTestId('qs-model-menu-role-coding'));
        fireEvent.keyDown(menu, { key: 'Escape' });
        // Stepped back to the first level, menu still open.
        expect(screen.getByTestId('qs-model-menu-role-review')).toBeTruthy();
        fireEvent.keyDown(menu, { key: 'Escape' });
        // First level: the menu closes.
        expect(screen.queryByTestId('qs-model-menu')).toBeNull();
        fireEvent.click(chip);
        const reopened = screen.getByTestId('qs-model-menu');
        fireEvent.click(screen.getByTestId('qs-model-menu-role-coding'));
        fireEvent.keyDown(reopened, { key: 'ArrowLeft' });
        expect(screen.getByTestId('qs-model-menu-role-review')).toBeTruthy();
    });

    it('names the review model on the review row without a fee badge', () => {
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
        // The review row names the pinned review pair; the band label renders
        // without a × marker and the coding model stays on its own row.
        const reviewRole = screen.getByTestId('qs-model-menu-role-review');
        expect(reviewRole.textContent).toContain('Devin · mid');
        expect(reviewRole.textContent).not.toContain('×');
        expect(reviewRole.textContent).not.toContain('coder-model');
    });

    it('keeps a non-official model id on the review row', () => {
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
        const reviewRole = screen.getByTestId('qs-model-menu-role-review');
        expect(reviewRole.textContent).toContain('Local · official-mid');
        expect(reviewRole.textContent).not.toContain('×');
        expect(reviewRole.textContent).not.toContain('coder-model');
    });
});
