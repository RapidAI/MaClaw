import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { BotSearchEngineSettingsDialog } from './BotSearchEngineSettingsDialog';

const { getEngines, setEngines, testEngine } = vi.hoisted(() => ({
    getEngines: vi.fn(),
    setEngines: vi.fn(),
    testEngine: vi.fn(),
}));

vi.mock('../../../wailsjs/go/main/App', () => ({
    GetBotSearchEngines: () => getEngines(),
    SetBotSearchEngines: (request: unknown) => setEngines(request),
    TestBotSearchEngine: (request: unknown) => testEngine(request),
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
    testEngine.mockReset();
    getEngines.mockResolvedValue(savedView);
    setEngines.mockImplementation(async () => savedView);
    testEngine.mockImplementation(async () => ({
        engine_id: 'brave',
        name: 'Brave Search API',
        transport: 'api',
        ok: true,
        duration_ms: 412,
        result_count: 3,
        message: 'Brave Search API test passed with 3 results',
        preview_title: 'Go',
        preview_url: 'https://go.dev/',
    }));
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

    it('probes a paid engine with the key that was typed', async () => {
        render(<BotSearchEngineSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const key = await screen.findByTestId('bot-search-engine-key-brave');
        fireEvent.change(key, { target: { value: 'paid-secret' } });
        fireEvent.click(screen.getByTestId('bot-search-engine-test-brave'));
        await waitFor(() => expect(testEngine).toHaveBeenCalled());
        const request = testEngine.mock.calls[0][0] as { engine_id: string; api_key: string };
        expect(request.engine_id).toBe('brave');
        expect(request.api_key).toBe('paid-secret');
        const result = await screen.findByTestId('bot-search-engine-test-result-brave');
        expect(result.textContent).toContain('可用');
        expect(result.textContent).toContain('3');
        expect(result.textContent).toContain('go.dev');
    });

    it('probes the stored key when no key was typed', async () => {
        getEngines.mockResolvedValue({
            ...savedView,
            engines: savedView.engines.map(engine => engine.id === 'tavily' ? { ...engine, enabled: true, has_api_key: true } : engine),
        });
        render(<BotSearchEngineSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('bot-search-engine-test-tavily'));
        await waitFor(() => expect(testEngine).toHaveBeenCalled());
        const request = testEngine.mock.calls[0][0] as { engine_id: string; api_key: string };
        expect(request.engine_id).toBe('tavily');
        expect(request.api_key).toBe('');
    });

    it('says why a key was rejected', async () => {
        testEngine.mockResolvedValue({
            engine_id: 'brave',
            name: 'Brave Search API',
            transport: 'api',
            ok: false,
            duration_ms: 120,
            result_count: 0,
            error: 'credentials were rejected',
        });
        render(<BotSearchEngineSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('bot-search-engine-test-brave'));
        const result = await screen.findByTestId('bot-search-engine-test-result-brave');
        expect(result.textContent).toContain('测试失败');
        expect(result.textContent).toContain('密钥被拒绝');
    });

    it('says which key was probed', async () => {
        render(<BotSearchEngineSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const key = await screen.findByTestId('bot-search-engine-key-brave');
        fireEvent.change(key, { target: { value: 'paid-secret' } });
        fireEvent.click(screen.getByTestId('bot-search-engine-test-brave'));
        const typed = await screen.findByTestId('bot-search-engine-test-result-brave');
        expect(typed.textContent).toContain('尚未保存');
    });

    it('says the saved key was probed when nothing was typed', async () => {
        render(<BotSearchEngineSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        await screen.findByTestId('bot-search-engine-key-brave');
        fireEvent.click(screen.getByTestId('bot-search-engine-test-brave'));
        const saved = await screen.findByTestId('bot-search-engine-test-result-brave');
        expect(saved.textContent).toContain('已保存的 Key');
    });

    it('drops the previous result when the key changes', async () => {
        render(<BotSearchEngineSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        const key = await screen.findByTestId('bot-search-engine-key-brave');
        fireEvent.change(key, { target: { value: 'paid-secret' } });
        fireEvent.click(screen.getByTestId('bot-search-engine-test-brave'));
        await screen.findByTestId('bot-search-engine-test-result-brave');
        fireEvent.change(key, { target: { value: 'another-secret' } });
        await waitFor(() => expect(screen.queryByTestId('bot-search-engine-test-result-brave')).toBeNull());
    });

    it('drops the previous result when the key is removed', async () => {
        getEngines.mockResolvedValue({
            ...savedView,
            engines: savedView.engines.map(engine => engine.id === 'tavily' ? { ...engine, enabled: true, has_api_key: true } : engine),
        });
        render(<BotSearchEngineSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('bot-search-engine-test-tavily'));
        await screen.findByTestId('bot-search-engine-test-result-tavily');
        fireEvent.click(screen.getByTestId('bot-search-engine-remove-tavily'));
        await waitFor(() => expect(screen.queryByTestId('bot-search-engine-test-result-tavily')).toBeNull());
    });

    it('offers no probe for the free engines', async () => {
        render(<BotSearchEngineSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        await screen.findByTestId('bot-search-engine-toggle-bing_cn');
        expect(screen.queryByTestId('bot-search-engine-test-bing_cn')).toBeNull();
        expect(screen.queryByTestId('bot-search-engine-test-baidu')).toBeNull();
    });

    it('says so when the Hub does not answer', async () => {
        getEngines.mockRejectedValue(new Error('not found'));
        render(<BotSearchEngineSettingsDialog heading="设置" lang="zh" onClose={() => {}} />);
        expect((await screen.findByTestId('bot-search-engine-notice')).textContent).toContain('not found');
    });
});
