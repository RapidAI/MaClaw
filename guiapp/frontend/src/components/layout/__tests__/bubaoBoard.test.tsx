// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import {
    bubaoCloudAgentInstanceId,
    bubaoStatusLabel,
    bubaoStatusTone,
    stewardBoardSection,
    stewardBoardTimeLabel,
    stewardFilesForFilter,
    stewardRowIsSettled,
    type BubaoCatalogTask,
} from '../bubaoBoard';
import { BubaoBoardPanel } from '../BubaoBoardPanel';
import { stewardReportBoardStatus, stewardReportTone, type StewardFile, type StewardTask } from '../bubaoSteward';

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;

function row(over: Partial<StewardTask> & { id: string }): StewardTask {
    return {
        name: 'row ' + over.id,
        goal: 'goal ' + over.id,
        status: '进行中',
        recency: Date.now(),
        hostAuthored: false,
        referenceFiles: [],
        projectPath: 'D:/work/tasks/' + over.id,
        ...over,
    };
}

const file = (name: string, kind: StewardFile['kind']): StewardFile => ({ name, kind });

describe('布宝工作台 board', () => {
    it('turns a report into the status of the board row it belongs to', () => {
        expect(stewardReportBoardStatus('completed')).toBe('已完成');
        // 改进之后达标了：这轮的结果就是完成。
        expect(stewardReportBoardStatus('improved')).toBe('已完成');
        expect(stewardReportBoardStatus('failed')).toBe('需要处理');
        expect(stewardReportBoardStatus('stalled')).toBe('需要处理');
        expect(stewardReportBoardStatus('attention')).toBe('需要处理');
        // 试过了还是不行：要人去看。
        expect(stewardReportBoardStatus('unimprovable')).toBe('需要处理');
        expect(stewardReportBoardStatus('cancelled')).toBe('已取消');
        // 还在跑不是结局：板面本来就写着「进行中」。
        expect(stewardReportBoardStatus('running')).toBe('');
        expect(stewardReportTone('improved')).toBe('done');
        expect(stewardReportTone('unimprovable')).toBe('attention');
    });

    it('reads the section off the row status', () => {
        expect(stewardBoardSection('进行中')).toBe('running');
        expect(stewardBoardSection('待处理')).toBe('waiting');
        expect(stewardBoardSection('需要处理')).toBe('waiting');
        expect(stewardBoardSection('已暂停')).toBe('waiting');
        expect(stewardBoardSection('已完成')).toBe('settled');
        expect(stewardBoardSection('已取消')).toBe('settled');
    });

    it('reads the relative time off the row recency', () => {
        // The clock is pinned: "昨天" means the previous **calendar** day, so
        // 26 hours ago reads as "2 天前" once the clock passes midnight. With
        // Date.now() this case only passed during the first 22 hours of the
        // day — it went red every night.
        const now = Date.parse('2026-12-07T12:00:00');
        expect(stewardBoardTimeLabel(now, 'zh', now)).toBe('刚刚');
        expect(stewardBoardTimeLabel(now - 5 * MINUTE, 'zh', now)).toBe('5 分钟前');
        expect(stewardBoardTimeLabel(now - 8 * HOUR, 'zh', now)).toBe('8 小时前');
        expect(stewardBoardTimeLabel(now - 26 * HOUR, 'zh', now)).toBe('昨天');
        expect(stewardBoardTimeLabel(now - 3 * 24 * HOUR, 'zh', now)).toBe('3 天前');
        expect(stewardBoardTimeLabel(0, 'zh', now)).toBe('');
    });

    it('counts days by calendar day, the way the task list counts them', () => {
        // 26 hours ago is the day before yesterday once the clock passes
        // midnight: the board must not say "昨天" where the task list says
        // "2 天前".
        const early = Date.parse('2026-12-07T01:00:00');
        expect(stewardBoardTimeLabel(Date.parse('2026-12-05T23:00:00'), 'zh', early)).toBe('2 天前');
        expect(stewardBoardTimeLabel(Date.parse('2026-12-05T23:00:00'), 'zh-Hant', early)).toBe('2 天前');
        // An hour before yesterday still reads as yesterday.
        const noon = Date.parse('2026-12-07T12:00:00');
        expect(stewardBoardTimeLabel(Date.parse('2026-12-06T11:00:00'), 'zh', noon)).toBe('昨天');
    });

    it('keeps the status vocabulary and its tones', () => {
        expect(bubaoStatusLabel('进行中', 'zh')).toBe('进行中');
        expect(bubaoStatusLabel('已完成', 'zh')).toBe('已完成');
        expect(bubaoStatusLabel('进行中', 'en')).toBe('Running');
        expect(bubaoStatusTone('进行中')).toBe('running');
        expect(bubaoStatusTone('需要处理')).toBe('attention');
        expect(bubaoStatusTone('已完成')).toBe('done');
    });

    it('treats done and cancelled rows as settled', () => {
        expect(stewardRowIsSettled('已完成')).toBe(true);
        expect(stewardRowIsSettled('已取消')).toBe(true);
        expect(stewardRowIsSettled('进行中')).toBe(false);
    });

    it('narrows the 资料 list by file kind', () => {
        const files = [file('a.png', 'image'), file('b.pdf', 'document')];
        expect(stewardFilesForFilter(files, 'all').map((item) => item.name)).toEqual(['a.png', 'b.pdf']);
        expect(stewardFilesForFilter(files, 'image').map((item) => item.name)).toEqual(['a.png']);
        expect(stewardFilesForFilter(files, 'document').map((item) => item.name)).toEqual(['b.pdf']);
    });

    it('groups the rows of one task into a card and shows the sections', () => {
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[
                    row({ id: 'a', name: '知识库同步', projectPath: 'D:/work/tasks/kb', status: '进行中' }),
                    row({ id: 'b', name: '知识库同步', projectPath: 'D:/work/tasks/kb', status: '已完成', recency: Date.now() - HOUR }),
                    row({ id: 'c', name: '周报', projectPath: 'D:/work/tasks/report', status: '待处理' }),
                ]}
                catalog={[{ name: '知识库 macmini 信息', project_path: 'D:/work/tasks/kb' }]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        // One card for the task, one for the waiting row.
        const cards = screen.getAllByTestId('bubao-card');
        expect(cards.length).toBe(2);
        // The card takes the catalog's task name, and counts its rows.
        expect(cards[0].textContent).toContain('知识库 macmini 信息');
        expect(cards[0].textContent).toContain('· 2');
        // 收起的卡片看不到 goal；卡片头的 tooltip 把它补上。
        const headTip = cards[0].querySelector('.bubao-card__head')?.getAttribute('title') || '';
        expect(headTip).toContain('知识库 macmini 信息');
        expect(headTip).toContain('goal a');
        // The running card is open; the settled row waits in its own group.
        expect(cards[0].getAttribute('data-open')).toBe('true');
        const headings = Array.from(document.querySelectorAll('.bubao-board__section-title'))
            .map((node) => node.textContent || '');
        // 板面自己的三段（带张数），加上完整的任务记录段。
        expect(headings).toEqual(['进行中 · 1', '待处理 · 1', '任务记录 · 1']);
        // 任务记录段列的是任务清单里的每一件事。
        const records = screen.getAllByTestId('bubao-record');
        expect(records.length).toBe(1);
        expect(records[0].textContent).toContain('知识库');
    });

    it('shows the authorization tier badge on a task row, and remote tasks say decided remotely', () => {
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[
                    row({ id: 'full', name: '始终授权任务', permission: { mode: 'full', source: 'workbench', enforced: true } }),
                    row({ id: 'remote', name: '远端任务', permission: { source: 'remote', enforced: false } }),
                ]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        const badges = screen.getAllByTestId('bubao-task-permission');
        expect(badges.map((badge) => badge.textContent)).toEqual(['始终授权', '由远端决定']);
        expect(badges[0].getAttribute('data-mode')).toBe('full');
        expect(badges[1].getAttribute('data-mode')).toBe('remote');
    });

    it('opens the task behind a record row', () => {
        const onActivate = vi.fn();
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[]}
                catalog={[{ name: '知识库 macmini 信息', project_path: 'D:/work/tasks/kb' }]}
                onActivate={onActivate}
                onRemove={() => {}}
            />,
        );
        const record = screen.getByTestId('bubao-record');
        expect(record.getAttribute('data-project-path')).toBe('D:/work/tasks/kb');
        fireEvent.click(record);
        expect(onActivate).toHaveBeenCalledTimes(1);
        expect(onActivate.mock.calls[0][0].projectPath).toBe('D:/work/tasks/kb');
    });

    it('opens and folds a card from its head', () => {
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[row({ id: 'a', name: '知识库同步', status: '待处理' })]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        const card = screen.getByTestId('bubao-card');
        expect(card.getAttribute('data-open')).toBe('false');
        fireEvent.click(screen.getByTestId('bubao-card-head'));
        expect(card.getAttribute('data-open')).toBe('true');
        fireEvent.click(screen.getByTestId('bubao-card-head'));
        expect(card.getAttribute('data-open')).toBe('false');
    });

    it('filters the board by the search field', () => {
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[
                    row({ id: 'a', name: '知识库同步' }),
                    row({ id: 'b', name: '周报整理' }),
                ]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        expect(screen.getAllByTestId('bubao-card').length).toBe(2);
        fireEvent.click(screen.getByTestId('bubao-board-search'));
        fireEvent.change(screen.getByTestId('bubao-board-search-input'), { target: { value: '周报' } });
        expect(screen.getAllByTestId('bubao-card').length).toBe(1);
        expect(screen.getByTestId('bubao-card').textContent).toContain('周报整理');
        fireEvent.change(screen.getByTestId('bubao-board-search-input'), { target: { value: '没有这个' } });
        expect(screen.getByTestId('bubao-board-no-match')).toBeTruthy();
    });

    it('drops the filter when the search box closes', () => {
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[
                    row({ id: 'a', name: '知识库同步' }),
                    row({ id: 'b', name: '周报整理' }),
                ]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        fireEvent.click(screen.getByTestId('bubao-board-search'));
        fireEvent.change(screen.getByTestId('bubao-board-search-input'), { target: { value: '周报' } });
        expect(screen.getAllByTestId('bubao-card').length).toBe(1);
        // Closing the search must not leave the board filtered with nothing
        // on screen to clear it.
        fireEvent.click(screen.getByTestId('bubao-board-search'));
        expect(screen.queryByTestId('bubao-board-search-input')).toBeNull();
        expect(screen.getAllByTestId('bubao-card').length).toBe(2);
    });

    it('clears query then closes search on Escape without bubbling', () => {
        const onParentKeyDown = vi.fn();
        render(
            <div onKeyDown={onParentKeyDown}>
                <BubaoBoardPanel
                    lang="zh"
                    rows={[
                        row({ id: 'a', name: '知识库同步' }),
                        row({ id: 'b', name: '周报整理' }),
                    ]}
                    onActivate={() => {}}
                    onRemove={() => {}}
                />
            </div>,
        );
        fireEvent.click(screen.getByTestId('bubao-board-search'));
        const input = screen.getByTestId('bubao-board-search-input') as HTMLInputElement;
        fireEvent.change(input, { target: { value: '周报' } });
        expect(screen.getAllByTestId('bubao-card').length).toBe(1);
        fireEvent.keyDown(input, { key: 'Escape' });
        expect(input.value).toBe('');
        expect(screen.getAllByTestId('bubao-card').length).toBe(2);
        expect(onParentKeyDown).not.toHaveBeenCalled();
        fireEvent.keyDown(input, { key: 'Escape' });
        expect(screen.queryByTestId('bubao-board-search-input')).toBeNull();
        expect(onParentKeyDown).not.toHaveBeenCalled();
    });

    it('shows status filter chips for mixed task records and filters cleanly', () => {
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[]}
                catalog={[
                    { name: '任务A', project_path: 'D:/work/a', status: 'needs_attention' },
                    { name: '任务B', project_path: 'D:/work/b', status: 'completed' },
                    { name: '任务C', project_path: 'D:/work/c', status: 'completed' },
                    { name: '任务D', project_path: 'D:/work/d', status: 'running' },
                ]}
                livePaths={['D:/work/d']}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        expect(screen.getByTestId('bubao-record-filters')).toBeTruthy();
        expect(screen.getAllByTestId('bubao-record')).toHaveLength(4);
        fireEvent.click(screen.getByTestId('bubao-record-filter-running'));
        expect(screen.getAllByTestId('bubao-record')).toHaveLength(1);
        expect(screen.getByTestId('bubao-record').textContent).toContain('任务D');
        fireEvent.click(screen.getByTestId('bubao-record-filter-all'));
        expect(screen.getAllByTestId('bubao-record')).toHaveLength(4);
    });

    it('lists the materials of a card and narrows them by kind', () => {
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[row({ id: 'a', name: '整理材料', status: '进行中', referenceFiles: [file('brief.pdf', 'document'), file('shot.png', 'image')] })]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        expect(screen.getAllByTestId('bubao-card-file').map((node) => node.textContent || '').join('|')).toContain('brief.pdf');
        fireEvent.click(screen.getAllByTestId('bubao-file-filter').find((node) => node.getAttribute('data-kind') === 'image')!);
        const shown = screen.getAllByTestId('bubao-card-file').map((node) => node.textContent || '').join('|');
        expect(shown).toContain('shot.png');
        expect(shown).not.toContain('brief.pdf');
    });

    it('keeps a settled row on the board', () => {
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[row({ id: 'a', name: '跑完的任务', status: '已完成' })]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        expect(screen.getByTestId('bubao-task').getAttribute('data-status')).toBe('已完成');
    });

    it('folds the finished rows of a live card under 已结束', () => {
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[
                    row({ id: 'a', name: '在跑的任务', status: '进行中', projectPath: 'D:/work/tasks/one' }),
                    row({ id: 'b', name: '跑完的任务', status: '已完成', projectPath: 'D:/work/tasks/one' }),
                ]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        const ended = screen.getByTestId('bubao-card-ended');
        expect(ended.textContent).toContain('已结束');
        // The finished row stays reachable inside the folded group.
        const folded = ended.closest('.bubao-card__ended')?.querySelector('[data-testid="bubao-task"]');
        expect(folded?.getAttribute('data-status')).toBe('已完成');
    });

    it('does not repeat 已结束 inside a card that is entirely finished', () => {
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[row({ id: 'a', name: '跑完的任务', status: '已完成' })]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        expect(screen.queryByTestId('bubao-card-ended')).toBeNull();
        expect(screen.getByTestId('bubao-task').getAttribute('data-status')).toBe('已完成');
    });

    it('opens the task behind a row and removes a path-less one', () => {
        const opened: string[] = [];
        const removed: string[] = [];
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[row({ id: 'a', name: '没有落点的安排', projectPath: '' })]}
                onActivate={(task) => opened.push(task.id)}
                onRemove={(task) => removed.push(task.id)}
            />,
        );
        fireEvent.click(screen.getByTestId('bubao-task'));
        expect(opened).toEqual(['a']);
        fireEvent.click(screen.getByTestId('bubao-task-delete'));
        expect(removed).toEqual(['a']);
    });

    it('reads the cloud row like an openable one; only remote/mbot point elsewhere', () => {
        // 云端行点击就开进云端会话，tooltip 不该再说「到别的机器看」。
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[
                    // 板按 recency 倒序排卡：固定住，别让 Date.now() 的毫秒
                    // 翻转决定 tasks[0] 是哪一行（机器一忙就翻，全量跑里挂）。
                    row({ id: 'a', name: '云上整理', place: 'cloud', recency: 2_000 }),
                    row({ id: 'b', name: '远端巡检', place: 'remote', recency: 1_000 }),
                ]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        const tasks = screen.getAllByTestId('bubao-task');
        const cloudTitle = tasks[0].getAttribute('title') || '';
        expect(cloudTitle).toContain('云上整理');
        // tooltip 里带着完整任务信息：名字之外还有 goal。
        expect(cloudTitle).toContain('goal a');
        expect(cloudTitle).not.toContain('别处执行');
        expect(tasks[1].getAttribute('title')).toContain('别处执行');
    });

    it('shows the whole task in the row tooltip: name, goal, files, hint', () => {
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[
                    row({
                        id: 'a',
                        name: '每10分盯一次进度',
                        goal: '查询北京天气并汇报',
                        place: 'local',
                        // 板按 recency 倒序排卡：固定住，别让 Date.now() 的
                        // 毫秒翻转决定 tasks[0] 是哪一行。
                        recency: 2_000,
                        referenceFiles: [file('brief.pdf', 'document'), file('photo.png', 'image')],
                    }),
                    row({ id: 'b', name: '同一句话', goal: '同一句话', place: 'local', recency: 1_000 }),
                ]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        const tasks = screen.getAllByTestId('bubao-task');
        const tip = tasks[0].getAttribute('title') || '';
        expect(tip).toContain('每10分盯一次进度');
        expect(tip).toContain('查询北京天气并汇报');
        expect(tip).toContain('brief.pdf, photo.png');
        // 名字与 goal 相同时不重复说一遍。
        expect(tasks[1].getAttribute('title')).toBe('同一句话');
    });

    it('caps tooltip lines so a path-dump goal stays a tooltip', () => {
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[row({ id: 'c', name: '长目标', goal: 'D:/'.repeat(400), place: 'local' })]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        const tip = screen.getByTestId('bubao-task').getAttribute('title') || '';
        expect(tip).toContain('长目标');
        // 名字之外，goal 那行封在 300 字（299 + 省略号）。
        expect(tip.length).toBeLessThanOrEqual('长目标\n'.length + 300);
        expect(tip.endsWith('…')).toBe(true);
    });

    it('clears the board search query via the inline clear button while keeping search open', () => {
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[row({ id: 'a', name: '甲任务', place: 'local' })]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        fireEvent.click(screen.getByTestId('bubao-board-search'));
        const input = screen.getByTestId('bubao-board-search-input') as HTMLInputElement;
        expect(screen.queryByTestId('bubao-board-search-clear')).toBeNull();
        fireEvent.change(input, { target: { value: '甲' } });
        const clearBtn = screen.getByTestId('bubao-board-search-clear');
        fireEvent.click(clearBtn);
        expect((screen.getByTestId('bubao-board-search-input') as HTMLInputElement).value).toBe('');
        expect(screen.queryByTestId('bubao-board-search-clear')).toBeNull();
    });
});

describe('bubaoCloudAgentInstanceId', () => {
    it('reads the instance out of the host cloud-agent key', () => {
        expect(bubaoCloudAgentInstanceId('cloud-agent/cag_1/task_9')).toBe('cag_1');
        // Windows 落库的是反斜杠（filepath.Join/ Clean），同样要解析得出。
        expect(bubaoCloudAgentInstanceId('cloud-agent\\cag_1\\task_9')).toBe('cag_1');
    });

    it('rejects everything that is not a cloud-agent key', () => {
        expect(bubaoCloudAgentInstanceId('D:/work/tasks/made')).toBe('');
        expect(bubaoCloudAgentInstanceId('cloud-agent/only-instance')).toBe('');
        expect(bubaoCloudAgentInstanceId('cloud-agent/cag_1/task_9/extra')).toBe('');
        expect(bubaoCloudAgentInstanceId('')).toBe('');
    });
});
