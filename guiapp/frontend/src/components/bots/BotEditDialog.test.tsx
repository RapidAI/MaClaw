import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { BotEditDialog } from './BotEditDialog';

const labels = {
    title: '新建 Bot',
    name: '名称',
    description: '描述',
    save: '新建',
    cancel: '取消',
    close: '关闭',
};

describe('create bot computer choice', () => {
    it('sends a computer bot while the switch stays on', () => {
        const onSubmit = vi.fn();
        render(
            <BotEditDialog
                initialTitle="Bot 1"
                initialDescription=""
                labels={labels}
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={onSubmit}
                computer={{ label: '这个 bot 需要电脑', quota: '已用 1 / 3', locked: false }}
            />,
        );
        expect(screen.getByTestId('bot-create-quota').textContent).toBe('已用 1 / 3');
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        expect(onSubmit).toHaveBeenCalledWith('Bot 1', '', expect.objectContaining({ color: expect.any(String) }), true, undefined, undefined, '');
    });

    it('sends no computer when the switch is turned off', () => {
        const onSubmit = vi.fn();
        render(
            <BotEditDialog
                initialTitle="Bot 1"
                initialDescription=""
                labels={labels}
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={onSubmit}
                computer={{ label: '这个 bot 需要电脑', quota: '已用 1 / 3', locked: false }}
            />,
        );
        fireEvent.click(screen.getByTestId('bot-create-needs-computer'));
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        expect(onSubmit).toHaveBeenCalledWith('Bot 1', '', expect.objectContaining({ color: expect.any(String) }), false, undefined, undefined, '');
    });

    it('keeps the switch off when the quota is already used up', () => {
        const onSubmit = vi.fn();
        render(
            <BotEditDialog
                initialTitle="Bot 1"
                initialDescription=""
                labels={labels}
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={onSubmit}
                computer={{ label: '这个 bot 需要电脑', quota: '已用 1 / 1', locked: true }}
            />,
        );
        const box = screen.getByTestId('bot-create-needs-computer') as HTMLInputElement;
        expect(box.checked).toBe(false);
        expect(box.disabled).toBe(true);
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        expect(onSubmit).toHaveBeenCalledWith('Bot 1', '', expect.objectContaining({ color: expect.any(String) }), false, undefined, undefined, '');
    });

    it('lets the new bot pick one of the local servers', () => {
        const onSubmit = vi.fn();
        render(
            <BotEditDialog
                initialTitle="Bot 1"
                initialDescription=""
                labels={labels}
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={onSubmit}
                computer={{
                    label: '这个 bot 需要电脑',
                    quota: '已用 5',
                    locked: false,
                    cloudLabel: '云端电脑',
                    server: 'dn_a',
                    servers: [
                        { id: 'dn_a', label: 'znsoft@192.168.1.49' },
                        { id: 'dn_b', label: 'znsoft@192.168.1.50' },
                    ],
                }}
            />,
        );
        expect((screen.getByTestId('bot-create-server-dn_a') as HTMLInputElement).checked).toBe(true);
        fireEvent.click(screen.getByTestId('bot-create-server-dn_b'));
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        expect(onSubmit).toHaveBeenCalledWith('Bot 1', '', expect.objectContaining({ color: expect.any(String) }), true, 'dn_b', 'linux', '');
        fireEvent.click(screen.getByTestId('bot-create-computer-cloud'));
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        expect(onSubmit).toHaveBeenLastCalledWith('Bot 1', '', expect.objectContaining({ color: expect.any(String) }), true, '', 'linux', '');
        fireEvent.click(screen.getByTestId('bot-create-needs-computer'));
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        expect(onSubmit).toHaveBeenLastCalledWith('Bot 1', '', expect.objectContaining({ color: expect.any(String) }), false, undefined, undefined, '');
    });

    it('shows a private service without a desktop but keeps it unselectable', () => {
        const onSubmit = vi.fn();
        render(
            <BotEditDialog
                initialTitle="Bot 1"
                initialDescription=""
                labels={labels}
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={onSubmit}
                computer={{
                    label: '这个 bot 需要电脑',
                    quota: '',
                    locked: false,
                    cloudLabel: '云端电脑',
                    server: 'dn_srv',
                    servers: [
                        { id: 'dn_a', label: 'znsoft@192.168.1.49' },
                        { id: 'dn_srv', label: 'root@42.192.45.37', noDesktop: true },
                    ],
                    noDesktopTag: '无画面',
                    noDesktopHint: '这台私有服务没有装 desktopd，没有画面。',
                }}
            />,
        );
        // The service is visible: the owner finds their own private service.
        expect(screen.getByTestId('bot-create-server-nodesktop-tag-dn_srv').textContent).toBe('无画面');
        // It cannot be picked: the hub refuses a bot whose computer has no screen.
        const box = screen.getByTestId('bot-create-server-dn_srv') as HTMLInputElement;
        expect(box.disabled).toBe(true);
        expect((screen.getByTestId('bot-create-computer-cloud') as HTMLInputElement).checked).toBe(true);
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        expect(onSubmit).toHaveBeenCalledWith('Bot 1', '', expect.objectContaining({ color: expect.any(String) }), true, '', 'linux', '');
    });

    it('selects the cloud computer when the suggested server is not listed', () => {
        const onSubmit = vi.fn();
        render(
            <BotEditDialog
                initialTitle="Bot 1"
                initialDescription=""
                labels={labels}
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={onSubmit}
                computer={{
                    label: '这个 bot 需要电脑',
                    quota: '',
                    locked: false,
                    cloudLabel: '云端电脑',
                    server: 'dn_missing',
                    servers: [{ id: 'dn_a', label: 'znsoft@192.168.1.49' }],
                }}
            />,
        );
        expect((screen.getByTestId('bot-create-computer-cloud') as HTMLInputElement).checked).toBe(true);
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        expect(onSubmit).toHaveBeenCalledWith('Bot 1', '', expect.objectContaining({ color: expect.any(String) }), true, '', 'linux', '');
        fireEvent.click(screen.getByTestId('bot-create-server-dn_a'));
        expect((screen.getByTestId('bot-create-server-dn_a') as HTMLInputElement).checked).toBe(true);
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        expect(onSubmit).toHaveBeenLastCalledWith('Bot 1', '', expect.objectContaining({ color: expect.any(String) }), true, 'dn_a', 'linux', '');
    });

    it('does not create a cloud bot when the chosen local server disappeared', () => {
        const onSubmit = vi.fn();
        const computer = {
            label: '这个 bot 需要电脑',
            quota: '',
            locked: false,
            cloudLabel: '云端电脑',
            serverMissing: '请选择一台本地电脑',
            server: 'dn_a',
            servers: [
                { id: 'dn_a', label: 'znsoft@192.168.1.49' },
                { id: 'dn_b', label: 'znsoft@192.168.1.50' },
            ],
        };
        const { rerender } = render(
            <BotEditDialog
                initialTitle="Bot 1"
                initialDescription=""
                labels={labels}
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={onSubmit}
                computer={computer}
            />,
        );
        fireEvent.click(screen.getByTestId('bot-create-server-dn_b'));
        rerender(
            <BotEditDialog
                initialTitle="Bot 1"
                initialDescription=""
                labels={labels}
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={onSubmit}
                computer={{
                    ...computer,
                    servers: [
                        { id: 'dn_c', label: 'znsoft@192.168.1.51' },
                        { id: 'dn_d', label: 'znsoft@192.168.1.52' },
                    ],
                }}
            />,
        );
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        expect(onSubmit).not.toHaveBeenCalled();
        expect(screen.getByTestId('bot-create-server-missing').textContent).toBe('请选择一台本地电脑');
        fireEvent.click(screen.getByTestId('bot-create-server-dn_c'));
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        expect(onSubmit).toHaveBeenCalledWith('Bot 1', '', expect.objectContaining({ color: expect.any(String) }), true, 'dn_c', 'linux', '');
    });

    it('shows the unavailable line instead of the switch when no computer is bound', () => {
        const onSubmit = vi.fn();
        render(
            <BotEditDialog
                initialTitle="Bot 1"
                initialDescription=""
                labels={labels}
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={onSubmit}
                computer={{ label: '这个 bot 需要电脑', quota: '已用 0', locked: true, unavailable: true, unavailableText: '无可用电脑' }}
            />,
        );
        expect(screen.getByTestId('bot-create-no-computer').textContent).toBe('无可用电脑');
        expect(screen.queryByTestId('bot-create-needs-computer')).toBeNull();
        expect(screen.queryByTestId('bot-create-quota')).toBeNull();
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        expect(onSubmit).toHaveBeenCalledWith('Bot 1', '', expect.objectContaining({ color: expect.any(String) }), false, undefined, undefined, '');
    });

    it('lets the new bot pick one of the own computers', () => {
        const onSubmit = vi.fn();
        render(
            <BotEditDialog
                initialTitle="Bot 1"
                initialDescription=""
                labels={labels}
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={onSubmit}
                computer={{
                    label: '这个 bot 需要电脑',
                    quota: '',
                    locked: false,
                    computers: [
                        { id: 'node_mac', label: 'MyMac · macOS' },
                        { id: 'node_sim', label: 'MyMac · iOS 模拟器' },
                    ],
                    computerLegend: '画面来自哪台电脑',
                }}
            />,
        );
        expect((screen.getByTestId('bot-create-computer-cloud') as HTMLInputElement).checked).toBe(true);
        fireEvent.click(screen.getByTestId('bot-create-computer-node_sim'));
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        // 设备行的类型固定：Mac/模拟器行随 computer_node_id 发 linux 类型（与
        // 合并前旧流程一致）。
        expect(onSubmit).toHaveBeenCalledWith('Bot 1', '', expect.objectContaining({ color: expect.any(String) }), true, '', 'linux', 'node_sim');
    });

    it('creates an Android container bot straight from its device row', () => {
        const onSubmit = vi.fn();
        render(
            <BotEditDialog
                initialTitle="Bot 1"
                initialDescription=""
                labels={labels}
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={onSubmit}
                computer={{
                    label: '这个 bot 需要电脑',
                    quota: '',
                    locked: false,
                    cloudLabel: '云端电脑',
                    containerTag: '云端容器',
                    containerTypes: [
                        { id: 'android_tablet', label: 'Android 平板' },
                        { id: 'android_phone', label: 'Android 手机' },
                    ],
                }}
            />,
        );
        fireEvent.click(screen.getByTestId('bot-create-desktop-type-android_phone'));
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        // 容器行不带机器：server 与 own computer 都是空，desktop_type 随行。
        expect(onSubmit).toHaveBeenCalledWith('Bot 1', '', expect.objectContaining({ color: expect.any(String) }), true, '', 'android_phone', '');
    });

    it('distinguishes PocketNT Windows container from a physical Windows host', () => {
        const onSubmit = vi.fn();
        render(
            <BotEditDialog
                initialTitle="WinBot"
                initialDescription=""
                labels={labels}
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={onSubmit}
                computer={{
                    label: '这个 bot 需要电脑',
                    quota: '',
                    locked: false,
                    cloudLabel: '云端电脑',
                    containerTag: '云端容器',
                    runCloudTag: '云端运行',
                    runHereTag: '本机运行',
                    servers: [
                        { id: 'srv_win', label: 'Workstation · Windows 物理机', platform: 'windows' },
                    ],
                    computers: [
                        { id: 'node_win_host', label: 'Office-PC · Windows 物理机', platform: 'windows', online: true },
                    ],
                    containerTypes: [
                        { id: 'windows', label: 'Windows (PocketNT)' },
                        { id: 'android_tablet', label: 'Android 平板' },
                        { id: 'android_phone', label: 'Android 手机' },
                    ],
                }}
            />,
        );
        const containerCard = screen.getByTestId('bot-create-desktop-type-windows').closest('label');
        const hostCard = screen.getByTestId('bot-create-computer-node_win_host').closest('label');
        const serverCard = screen.getByTestId('bot-create-server-srv_win').closest('label');
        expect(containerCard?.textContent).toContain('Windows (PocketNT)');
        expect(containerCard?.textContent).toContain('云端容器');
        expect(containerCard?.querySelector('.dt-win-badge')).not.toBeNull();
        expect(hostCard?.textContent).toContain('Windows 物理机');
        expect(hostCard?.textContent).toContain('云端运行');
        expect(hostCard?.querySelector('.dt-win-badge')).toBeNull();
        expect(hostCard?.querySelector('.dt-tux-shape')).toBeNull();
        expect(serverCard?.textContent).toContain('Windows 物理机');
        expect(serverCard?.querySelector('.dt-win-badge')).toBeNull();
        expect(serverCard?.querySelector('.dt-tux-shape')).toBeNull();

        fireEvent.click(screen.getByTestId('bot-create-desktop-type-windows'));
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        expect(onSubmit).toHaveBeenLastCalledWith('WinBot', '', expect.objectContaining({ color: expect.any(String) }), true, '', 'windows', '');

        fireEvent.click(screen.getByTestId('bot-create-computer-node_win_host'));
        fireEvent.click(screen.getByTestId('bot-edit-save'));
        expect(onSubmit).toHaveBeenLastCalledWith('WinBot', '', expect.objectContaining({ color: expect.any(String) }), true, '', 'linux', 'node_win_host');
    });

    it('does not ask about a computer while editing', () => {
        render(
            <BotEditDialog
                initialTitle="Bot 1"
                initialDescription=""
                labels={labels}
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={() => {}}
            />,
        );
        expect(screen.queryByTestId('bot-create-needs-computer')).toBeNull();
    });
});

describe('sectioned card layout', () => {
    it('renders the optional section headers', () => {
        render(
            <BotEditDialog
                initialTitle="Bot 1"
                initialDescription=""
                labels={{ ...labels, look: '外观', computerTitle: '运行电脑' }}
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={() => {}}
                computer={{ label: '这个 bot 需要电脑', quota: '已用 1 / 3', locked: false }}
            />,
        );
        expect(screen.getByText('外观')).toBeTruthy();
        expect(screen.getByText('运行电脑')).toBeTruthy();
    });

    it('moves the live preview to the selected swatch color', () => {
        render(
            <BotEditDialog
                initialTitle="Bot 1"
                initialDescription=""
                labels={labels}
                notice=""
                saving={false}
                onClose={() => {}}
                onSubmit={() => {}}
            />,
        );
        const preview = screen.getByTestId('bot-edit-preview');
        expect((preview as HTMLElement).dataset.color).toBe('#16a34a');
        fireEvent.click(screen.getByTestId('bot-edit-color-2563eb'));
        expect((preview as HTMLElement).dataset.color).toBe('#2563eb');
    });
});

describe('shared iOS switch chrome', () => {
    // 本弹窗是唯一不在 .model-config-panel 作用域内的开关使用方：专属规则若漏
    // appearance:none，原生复选框会透过 36×20 轨道画出来（蓝方块 + 脱落的白滑块，
    // 2026-12-03 新建 Bot 弹窗实况）。面板内的 :where() 兜底不算数，pin 在源头。
    it('paints the pill track itself outside model-config panels', () => {
        const css = readFileSync(join(process.cwd(), 'src/styles/partials/60-hub-updates-models.css'), 'utf8');
        const rule = css.slice(
            css.indexOf("input[type='checkbox'].model-config-switch__input {"),
            css.indexOf("input[type='checkbox'].model-config-switch__input::before"),
        );
        expect(rule).toContain('appearance: none');
        expect(rule).toContain('width: 36px');
        expect(rule).toContain('height: 20px');
        expect(rule).toContain('border-radius: var(--radius-pill)');
        expect(rule).toContain('background: var(--theme-switch-track-off)');
        expect(css).toMatch(
            /input\[type='checkbox'\]\.model-config-switch__input:checked::after\s*\{[^}]*transform:\s*translateX\(16px\)/,
        );
    });
});
