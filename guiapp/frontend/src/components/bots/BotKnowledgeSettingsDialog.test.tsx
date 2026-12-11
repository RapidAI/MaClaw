import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { BotKnowledgeSettingsDialog } from './BotKnowledgeSettingsDialog';
import { BotSettingsTabs } from './BotNetworkSettingsDialog';

const list = vi.fn();
const importDirectory = vi.fn();
const importDocuments = vi.fn();
const importText = vi.fn();
const pickFolder = vi.fn();
const pickFiles = vi.fn();
const pickImages = vi.fn();
const remove = vi.fn();

vi.mock('../../../wailsjs/go/main/App', () => ({
    ListMBotKnowledge: () => list(),
    ImportMBotKnowledgeDirectory: (dir: string) => importDirectory(dir),
    ImportMBotKnowledgeDocuments: (paths: string[]) => importDocuments(paths),
    ImportMBotKnowledgeText: (title: string, text: string, images: string[]) => importText(title, text, images),
    SelectKnowledgeDirectory: () => pickFolder(),
    SelectKnowledgeFiles: () => pickFiles(),
    SelectMBotKnowledgeImages: () => pickImages(),
    DeleteMBotKnowledgeSource: (id: string) => remove(id),
}));

const labels = {
    model: '模型', network: '网络', computer: '电脑', search: '搜索', knowledge: '知识库',
};

describe('MBot knowledge settings', () => {
    it('lists the shared library and offers folder, document, and text import', async () => {
        list.mockResolvedValue({
            sources: [{ id: 'src_1', title: '北京天气', kind: 'text', status: 'ready', updated_at: '2026-12-11T00:00:00Z' }],
            truncated: false,
            total: 1,
        });
        render(
            <BotKnowledgeSettingsDialog
                heading="设置"
                lang="zh-CN"
                tabs={<BotSettingsTabs active="knowledge" labels={labels} onSelect={() => {}} />}
                onClose={() => {}}
            />,
        );
        expect(screen.getByTestId('bot-settings-tab-knowledge').getAttribute('aria-selected')).toBe('true');
        expect(await screen.findByText('北京天气')).toBeTruthy();
        expect(screen.getByTestId('bot-knowledge-mode-directory')).toBeTruthy();
        expect(screen.getByTestId('bot-knowledge-mode-document')).toBeTruthy();
        expect(screen.getByTestId('bot-knowledge-mode-text')).toBeTruthy();
        expect(screen.getByText(/每个 MBot 都能检索/)).toBeTruthy();
    });

    it('imports a whole folder from this computer', async () => {
        list.mockResolvedValue({ sources: [], truncated: false, total: 0 });
        pickFolder.mockResolvedValue('D:\\notes');
        importDirectory.mockResolvedValue({ imported: 2, skipped: 1, failed: 0, notes: ['empty.txt 是空文件，已跳过'] });
        render(<BotKnowledgeSettingsDialog heading="设置" lang="zh-CN" onClose={() => {}} />);
        fireEvent.click(screen.getByTestId('bot-knowledge-pick-folder'));
        await waitFor(() => expect(screen.getByText('D:\\notes')).toBeTruthy());
        fireEvent.click(screen.getByTestId('bot-knowledge-import'));
        await waitFor(() => expect(importDirectory).toHaveBeenCalledWith('D:\\notes'));
        expect((await screen.findByTestId('bot-knowledge-notice')).textContent).toContain('导入 2');
    });

    it('imports text together with pictures', async () => {
        list.mockResolvedValue({ sources: [], truncated: false, total: 0 });
        pickImages.mockResolvedValue(['D:\\shot.png']);
        importText.mockResolvedValue({ imported: 2, skipped: 0, failed: 0, notes: [] });
        render(<BotKnowledgeSettingsDialog heading="设置" lang="zh-CN" onClose={() => {}} />);
        fireEvent.click(screen.getByTestId('bot-knowledge-mode-text'));
        fireEvent.change(screen.getByTestId('bot-knowledge-text'), { target: { value: '今晚的会议纪要' } });
        fireEvent.click(screen.getByTestId('bot-knowledge-pick-images'));
        expect(await screen.findByText('shot.png')).toBeTruthy();
        fireEvent.click(screen.getByTestId('bot-knowledge-import'));
        await waitFor(() => expect(importText).toHaveBeenCalledWith('', '今晚的会议纪要', ['D:\\shot.png']));
    });

    it('asks once more before removing a source', async () => {
        list.mockResolvedValue({
            sources: [{ id: 'src_9', title: '周报', kind: 'file', status: 'ready', updated_at: '' }],
            truncated: false,
            total: 1,
        });
        remove.mockResolvedValue(undefined);
        render(<BotKnowledgeSettingsDialog heading="设置" lang="zh-CN" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('bot-knowledge-delete-src_9'));
        expect(remove).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId('bot-knowledge-confirm-src_9'));
        await waitFor(() => expect(remove).toHaveBeenCalledWith('src_9'));
    });
});
