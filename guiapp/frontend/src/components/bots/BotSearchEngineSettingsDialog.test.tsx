import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { BotSearchEngineSettingsDialog } from './BotSearchEngineSettingsDialog';

const { getEngines, setEngines } = vi.hoisted(() => ({
    getEngines: vi.fn(),
    setEngines: vi.fn(),
}));

vi.mock('../../../wailsjs/go/main/App', () => ({
    GetBotSearchEngines: () => getEngines(),
    SetBotSearchEngines: (request: unknown) => setEngines(request),
}));

vi.mock('../../../wailsjs/runtime', () => ({
    BrowserOpenURL: () => {},
}));

const savedView = {
    preset: 'mainland',
    mode: 'priority',
    default_engine_ids: ['bing_cn', 'baidu'],
    engines: [
        { id: 'bing_cn', name: 'Bing', enabled: true, priority: 1, transport: 'http_html', needs_api_key: false, has_api_key: false },
        { id: 'baidu', name: '百度', enabled: true, priority: 2, transport: 'http_html', needs_api_key: false, has_api_key: false },
        { id: 'duckduckgo', name: 'DuckDuckGo', enabled: false, priority: 3, transport: 'http_html', needs_api_key: false, has_api_key: false },
        { id: 'brave', name: 'Brave Search API', enabled: false, priority: 4, transport: 'api', needs_api_key: true, has_api_key: false },
        { id: 'tavily', name: 'Tavily', enabled: false, priority: 5, transport: 'api', needs_api_key: true, has_api_key: false },
    ],
};

beforeEach(() => {
    getEngines.mockReset();
    setEngines.mockReset();
    getEngines.mockResolvedValue(savedView);
    setEngines.mockImplementation(async () => savedView);
});

describe('BotSearchEngineSettingsDialog', () => {
    it('lists the engines with Bing and 百度 on by default', async () => {
        render(<BotSearchEngineSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const bing = await screen.findByTestId('bot-search-engine-toggle-bing_cn') as HTMLInputElement;
        const baidu = await screen.findByTestId('bot-search-engine-toggle-baidu') as HTMLInputElement;
        const duckduckgo = await screen.findByTestId('bot-search-engine-toggle-duckduckgo') as HTMLInputElement;
        expect(bing.checked).toBe(true);
        expect(baidu.checked).toBe(true);
        expect(duckduckgo.checked).toBe(false);
        expect(await screen.findByTestId('bot-search-engine-key-brave')).toBeTruthy();
    });

    it('saves a paid engine first with its key', async () => {
        render(<BotSearchEngineSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const key = await screen.findByTestId('bot-search-engine-key-brave');
        fireEvent.change(key, { target: { value: 'paid-secret' } });
        fireEvent.click(screen.getByTestId('bot-search-engine-save'));
        await waitFor(() => expect(setEngines).toHaveBeenCalled());
        const request = setEngines.mock.calls[0][0] as { engines: { id: string; enabled: boolean; api_key: string }[] };
        expect(request.engines[0].id).toBe('brave');
        expect(request.engines[0].enabled).toBe(true);
        expect(request.engines[0].api_key).toBe('paid-secret');
    });

    it('refuses to enable a paid engine without a key', async () => {
        render(<BotSearchEngineSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const toggle = await screen.findByTestId('bot-search-engine-toggle-brave');
        fireEvent.click(toggle);
        fireEvent.click(screen.getByTestId('bot-search-engine-save'));
        expect(setEngines).not.toHaveBeenCalled();
        expect((await screen.findByTestId('bot-search-engine-notice')).textContent).toContain('Brave');
    });

    it('removes a saved key on request', async () => {
        getEngines.mockResolvedValue({
            ...savedView,
            engines: savedView.engines.map(engine => engine.id === 'tavily' ? { ...engine, enabled: true, has_api_key: true } : engine),
        });
        render(<BotSearchEngineSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const remove = await screen.findByTestId('bot-search-engine-remove-tavily');
        fireEvent.click(remove);
        fireEvent.click(screen.getByTestId('bot-search-engine-save'));
        await waitFor(() => expect(setEngines).toHaveBeenCalled());
        const request = setEngines.mock.calls[0][0] as { clear_api_key_engine_ids: string[] };
        expect(request.clear_api_key_engine_ids).toContain('tavily');
    });

    it('says so when the Hub does not answer', async () => {
        getEngines.mockRejectedValue(new Error('not found'));
        render(<BotSearchEngineSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        expect((await screen.findByTestId('bot-search-engine-notice')).textContent).toContain('not found');
    });
});
