import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { BotCapabilitySettingsDialog } from './BotCapabilitySettingsDialog';
import { consumeBotCapabilityReturn } from '../../utils/botCapabilityNavigation';

const { getPage, update, importMCP, installMCP, listLocal, listRemote, hostStatus } = vi.hoisted(() => ({
    getPage: vi.fn(),
    update: vi.fn(),
    importMCP: vi.fn(),
    installMCP: vi.fn(),
    listLocal: vi.fn(),
    listRemote: vi.fn(),
    hostStatus: vi.fn(),
}));

vi.mock('../../../wailsjs/go/main/App', () => ({
    GetDesktopBotCapabilityPage: () => getPage(),
    UpdateDesktopBotCapabilities: (body: unknown) => update(body),
    ImportDesktopBotMCP: (source: string) => importMCP(source),
    InstallDesktopBotMCPServers: (ids: string[]) => installMCP(ids),
    ListLocalMCPServers: () => listLocal(),
    ListMCPServers: () => listRemote(),
    GetMCPHostStatus: () => hostStatus(),
}));

const page = {
    mcp: [
        { id: 'search', name: 'Search', transport: 'http', url: 'https://mcp.example/mcp', secret_set: true },
        // An account row whose id was normalized (raw registry id was invalid):
        // it must match the registry entry below by NAME, not id.
        { id: 'mcp-abcd', name: 'Docs', transport: 'http', url: 'https://acct.example/docs' },
    ],
    skills: [{ name: 'draft', description: 'save a draft', local: true, enabled: false }],
};
const localServers = [{ id: 'echo', name: 'Echo', command: 'node', args: ['echo.js'] }];
const remoteServers = [{ id: 'docs', name: 'Docs', endpoint_url: 'https://docs.example/mcp' }];

beforeEach(() => {
    getPage.mockReset();
    update.mockReset();
    importMCP.mockReset();
    installMCP.mockReset();
    listLocal.mockReset();
    listRemote.mockReset();
    hostStatus.mockReset();
    getPage.mockResolvedValue(page);
    update.mockResolvedValue(page);
    importMCP.mockResolvedValue(page);
    installMCP.mockResolvedValue(page);
    listLocal.mockResolvedValue(localServers);
    listRemote.mockResolvedValue(remoteServers);
    hostStatus.mockResolvedValue({ enabled: true });
    consumeBotCapabilityReturn();
});

describe('BotCapabilitySettingsDialog', () => {
    it('picks MCP from this computer: checking installs, unchecking removes', async () => {
        render(<BotCapabilitySettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const row = await screen.findByTestId('bot-capability-mcp-search');
        expect(row.textContent).toContain('https://mcp.example/mcp');
        expect(row.getAttribute('data-installed')).toBe('1');
        expect(row.textContent).toContain('已给 MBot 安装');

        // A local-only server appears unchecked and shows its command line;
        // checking installs it for bots.
        const echo = screen.getByTestId('bot-capability-mcp-echo');
        expect(echo.getAttribute('data-installed')).toBeNull();
        expect(echo.textContent).toContain('node echo.js');
        fireEvent.click(screen.getByTestId('bot-capability-mcp-toggle-echo'));
        await waitFor(() => expect(installMCP).toHaveBeenLastCalledWith(['echo']));

        // The registry's own "docs" entry matches the installed account row by
        // name (its raw id was normalized), so it must not duplicate the list.
        expect(screen.queryByTestId('bot-capability-mcp-docs')).toBeNull();
        expect(screen.getByTestId('bot-capability-mcp-mcp-abcd')).toBeTruthy();

        // Unchecking an installed row turns it off. The row stays, and the
        // saved configuration stays until Delete.
        fireEvent.click(screen.getByTestId('bot-capability-mcp-toggle-search'));
        await waitFor(() => expect(update).toHaveBeenLastCalledWith({ set_disabled: { search: true } }));
        fireEvent.click(screen.getByTestId('bot-capability-mcp-delete-search'));
        await waitFor(() => expect(update).toHaveBeenLastCalledWith({ remove_mcp: ['search'] }));
    });

    it('shows the built-in MaClaw host, lets it be turned off, and has no delete button', async () => {
        render(<BotCapabilitySettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const row = await screen.findByTestId('bot-capability-mcp-maclaw');
        expect(row.getAttribute('data-builtin')).toBe('1');
        expect(row.getAttribute('data-installed')).toBe('1');
        expect(row.textContent).toContain('内置');
        expect(row.textContent).toContain('不能删除');
        expect(screen.getByTestId('bot-capability-panel-mcp').textContent).toContain('删除才会清除配置');
        const toggle = screen.getByTestId('bot-capability-mcp-toggle-maclaw') as HTMLInputElement;
        expect(toggle.checked).toBe(true);
        expect(toggle.disabled).toBe(false);
        expect(screen.queryByTestId('bot-capability-mcp-delete-maclaw')).toBeNull();
        fireEvent.click(toggle);
        await waitFor(() => expect(update).toHaveBeenLastCalledWith({ set_disabled: { maclaw: true } }));
        expect(installMCP).not.toHaveBeenCalled();
    });

    it('says the MCP service is off when that is why the list is empty', async () => {
        hostStatus.mockResolvedValue({ enabled: false });
        getPage.mockResolvedValue({ mcp: [], skills: [] });
        listLocal.mockResolvedValue([]);
        listRemote.mockResolvedValue([]);
        render(<BotCapabilitySettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const empty = await screen.findByTestId('bot-capability-empty-mcp');
        expect(empty.textContent).toContain('工具页');
        expect(empty.textContent).not.toContain('还没有已安装');
        expect(screen.queryByTestId('bot-capability-mcp-maclaw')).toBeNull();
        expect(screen.queryByTestId('bot-capability-mcp-delete-maclaw')).toBeNull();
    });

    it('hides the built-in host when the MCP service is off', async () => {
        hostStatus.mockResolvedValue({ enabled: false });
        render(<BotCapabilitySettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        await screen.findByTestId('bot-capability-mcp-search');
        await waitFor(() => expect(screen.queryByTestId('bot-capability-mcp-maclaw')).toBeNull());
        expect(screen.getByTestId('bot-capability-tab-mcp').textContent).toContain('3');
        expect(screen.queryByTestId('bot-capability-mcp-delete-maclaw')).toBeNull();
    });

    it('keeps a turned-off built-in host visible and unchecked', async () => {
        getPage.mockResolvedValue({
            ...page,
            mcp: [...page.mcp, { id: 'maclaw', name: 'MaClaw', transport: 'builtin', builtin: true, disabled: true }],
        });
        render(<BotCapabilitySettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const row = await screen.findByTestId('bot-capability-mcp-maclaw');
        const toggle = screen.getByTestId('bot-capability-mcp-toggle-maclaw') as HTMLInputElement;
        expect(toggle.checked).toBe(false);
        expect(row.textContent).toContain('已停用');
        expect(screen.queryByTestId('bot-capability-mcp-delete-maclaw')).toBeNull();
        fireEvent.click(toggle);
        await waitFor(() => expect(update).toHaveBeenLastCalledWith({ set_disabled: { maclaw: false } }));
    });

    it('keeps the enable toggle for installed rows and enables a local skill', async () => {
        render(<BotCapabilitySettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        await screen.findByTestId('bot-capability-mcp-search');
        fireEvent.click(screen.getByTestId('bot-capability-mcp-disable-search'));
        await waitFor(() => expect(update).toHaveBeenLastCalledWith({ set_disabled: { search: true } }));

        // A checkbox toggle must not wipe an open form the operator typed in.
        fireEvent.click(screen.getByTestId('bot-capability-add-json'));
        fireEvent.change(screen.getByTestId('bot-capability-json'), { target: { value: '{"x":1}' } });
        fireEvent.click(screen.getByTestId('bot-capability-skill-toggle-draft'));
        await waitFor(() => expect(update).toHaveBeenLastCalledWith({ enable_skills: ['draft'] }));
        expect((screen.getByTestId('bot-capability-json') as HTMLTextAreaElement).value).toBe('{"x":1}');
    });

    it('switches the rail between MCP and skills, keeping mounted forms alive', async () => {
        render(<BotCapabilitySettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        await screen.findByTestId('bot-capability-panel-mcp');
        expect(screen.getByTestId('bot-capability-tab-mcp').textContent).toContain('4');
        expect(screen.getByTestId('bot-capability-tab-skills').textContent).toContain('1');
        expect(screen.getByTestId('bot-capability-panel-mcp').hidden).toBe(false);
        expect(screen.getByTestId('bot-capability-panel-skills').hidden).toBe(true);

        // A form opened on the MCP side survives a round trip to the skills
        // tab: both panels stay mounted, the inactive one is only hidden.
        fireEvent.click(screen.getByTestId('bot-capability-add-json'));
        fireEvent.change(screen.getByTestId('bot-capability-json'), { target: { value: '{"x":1}' } });
        fireEvent.click(screen.getByTestId('bot-capability-tab-skills'));
        expect(screen.getByTestId('bot-capability-panel-mcp').hidden).toBe(true);
        expect(screen.getByTestId('bot-capability-panel-skills').hidden).toBe(false);
        fireEvent.click(screen.getByTestId('bot-capability-tab-mcp'));
        expect(screen.getByTestId('bot-capability-panel-mcp').hidden).toBe(false);
        expect((screen.getByTestId('bot-capability-json') as HTMLTextAreaElement).value).toBe('{"x":1}');
    });

    it('limits a server to this bot and saves a safe read tool', async () => {
        render(<BotCapabilitySettingsDialog heading="设置" lang="zh" botId="bot_a" instanceId="inst_a" onClose={() => {}} />);
        await screen.findByTestId('bot-capability-mcp-search');
        expect(screen.getByTestId('bot-capability-mcp-search').textContent).not.toContain('secret-token');
        fireEvent.click(screen.getByTestId('bot-capability-mcp-only-search'));
        await waitFor(() => expect(update).toHaveBeenCalledWith({
            upsert_mcp: [{
                id: 'search', name: 'Search', transport: 'http', url: 'https://mcp.example/mcp',
                command: '', args: [], disabled: false, bots: ['bot_a', 'inst_a'], read_tools: [],
            }],
        }));
        fireEvent.change(screen.getByTestId('bot-capability-mcp-reads-search'), { target: { value: 'lookup, send_note' } });
        fireEvent.click(screen.getByTestId('bot-capability-mcp-reads-save-search'));
        await waitFor(() => expect(update).toHaveBeenCalledWith({
            upsert_mcp: [{
                id: 'search', name: 'Search', transport: 'http', url: 'https://mcp.example/mcp',
                command: '', args: [], disabled: false, bots: [], read_tools: ['lookup', 'send_note'],
            }],
        }));
    });

    it('installs a new skill from text', async () => {
        render(<BotCapabilitySettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        await screen.findByTestId('bot-capability-mcp-search');
        fireEvent.click(screen.getByTestId('bot-capability-new-skill'));
        fireEvent.change(screen.getByTestId('bot-capability-skill-name'), { target: { value: 'notes' } });
        fireEvent.change(screen.getByTestId('bot-capability-skill-body'), { target: { value: 'Keep a note.' } });
        fireEvent.click(screen.getByTestId('bot-capability-skill-save'));
        await waitFor(() => expect(update).toHaveBeenLastCalledWith({
            add_skills: [{ name: 'notes', description: '', body: 'Keep a note.' }],
        }));
    });

    it('安装 buttons leave for the management pages and mark the return', async () => {
        const close = vi.fn();
        const navEvents: Array<string | undefined> = [];
        const onNav = (event: Event) => navEvents.push((event as CustomEvent<{ id?: string }>).detail?.id);
        window.addEventListener('maclaw:open-gui-nav', onNav);
        render(<BotCapabilitySettingsDialog heading="设置" lang="zh" onClose={close} />);
        await screen.findByTestId('bot-capability-mcp-search');

        fireEvent.click(screen.getByTestId('bot-capability-install-mcp'));
        expect(close).toHaveBeenCalled();
        expect(navEvents).toEqual(['mcp']);
        expect(consumeBotCapabilityReturn()).toBe(true);
        expect(consumeBotCapabilityReturn()).toBe(false);

        navEvents.length = 0;
        fireEvent.click(screen.getByTestId('bot-capability-install-skill'));
        expect(close).toHaveBeenCalledTimes(2);
        expect(navEvents).toEqual(['skills']);
        expect(consumeBotCapabilityReturn()).toBe(true);

        window.removeEventListener('maclaw:open-gui-nav', onNav);
    });
});
