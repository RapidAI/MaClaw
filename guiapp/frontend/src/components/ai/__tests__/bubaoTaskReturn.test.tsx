import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { AssistantBubaoReturn } from '../AssistantBubaoReturn';
import {
    clearBubaoReturnTask,
    getBubaoReturnCloudTask,
    getBubaoReturnTask,
    noteBubaoReturnCloudTask,
    noteBubaoReturnTask,
    resetBubaoReturnTaskForTests,
} from '../../layout/bubaoReturn';
import { EVENT_OPEN_BUBAO_WORKBENCH } from '../../../constants/events';

describe('布宝归家', () => {
    beforeEach(() => resetBubaoReturnTaskForTests());
    // RTL 的自动卸载挂在本文件的 afterEach 之后才跑，模块级 store 的复位
    // 会先通知到还挂着的组件 —— 包一层 act，警告不出现，断言也不受影响。
    afterEach(() => { act(() => { resetBubaoReturnTaskForTests(); }); });

    it('stays hidden until a task comes from the workbench', () => {
        render(<AssistantBubaoReturn lang="zh-Hans" activeProjectPath="D:/work/tasks/a" />);
        expect(screen.queryByTestId('bubao-return-btn')).toBeNull();
    });

    it('shows only on the task the workbench opened', () => {
        noteBubaoReturnTask('D:/work/tasks/a');
        const { rerender } = render(<AssistantBubaoReturn lang="zh-Hans" activeProjectPath="D:/work/tasks/a" />);
        expect(screen.getByTestId('bubao-return-btn')).toBeTruthy();
        rerender(<AssistantBubaoReturn lang="zh-Hans" activeProjectPath="D:/work/tasks/b" />);
        expect(screen.queryByTestId('bubao-return-btn')).toBeNull();
        rerender(<AssistantBubaoReturn lang="zh-Hans" activeProjectPath="" />);
        expect(screen.queryByTestId('bubao-return-btn')).toBeNull();
    });

    it('matches the same task across separators, case and a trailing slash', () => {
        noteBubaoReturnTask('D:\\Work\\Tasks\\A\\');
        expect(getBubaoReturnTask()).toBe('d:/work/tasks/a');
        render(<AssistantBubaoReturn lang="zh-Hans" activeProjectPath="d:/work/tasks/a" />);
        expect(screen.getByTestId('bubao-return-btn')).toBeTruthy();
    });

    it('cleans dotted and doubled separators the way project tabs do', () => {
        noteBubaoReturnTask('D:\\work\\.\\tasks//A\\..\\A\\');
        expect(getBubaoReturnTask()).toBe('d:/work/tasks/a');
        render(<AssistantBubaoReturn lang="zh-Hans" activeProjectPath="D:/work/tasks/A" />);
        expect(screen.getByTestId('bubao-return-btn')).toBeTruthy();
    });

    it('ignores an empty path instead of dropping the trail', () => {
        noteBubaoReturnTask('D:/work/tasks/a');
        noteBubaoReturnTask('');
        expect(getBubaoReturnTask()).toBe('d:/work/tasks/a');
    });

    it('is the Bubao pet plus a house, labelled as going home', () => {
        noteBubaoReturnTask('D:/work/tasks/a');
        render(<AssistantBubaoReturn lang="zh-Hans" activeProjectPath="D:/work/tasks/a" />);
        const btn = screen.getByTestId('bubao-return-btn');
        expect(btn.getAttribute('aria-label')).toBe('布宝归家 · 返回布宝工作台');
        expect(btn.querySelector('img')).toBeTruthy();
        expect(btn.querySelector('svg[data-icon="home"]')).toBeTruthy();
    });

    it('goes home: clears the trail and opens the workbench', () => {
        const opened: Event[] = [];
        const listener = (event: Event) => opened.push(event);
        window.addEventListener(EVENT_OPEN_BUBAO_WORKBENCH, listener);
        noteBubaoReturnTask('D:/work/tasks/a');
        render(<AssistantBubaoReturn lang="zh-Hans" activeProjectPath="D:/work/tasks/a" />);
        fireEvent.click(screen.getByTestId('bubao-return-btn'));
        expect(opened).toHaveLength(1);
        expect(getBubaoReturnTask()).toBe('');
        expect(screen.queryByTestId('bubao-return-btn')).toBeNull();
        window.removeEventListener(EVENT_OPEN_BUBAO_WORKBENCH, listener);
    });

    it('hides when the workbench comes back through another route', () => {
        noteBubaoReturnTask('D:/work/tasks/a');
        render(<AssistantBubaoReturn lang="zh-Hans" activeProjectPath="D:/work/tasks/a" />);
        expect(screen.getByTestId('bubao-return-btn')).toBeTruthy();
        act(() => { clearBubaoReturnTask(); });
        expect(screen.queryByTestId('bubao-return-btn')).toBeNull();
    });

    it('speaks English on an English UI', () => {
        noteBubaoReturnTask('D:/work/tasks/a');
        render(<AssistantBubaoReturn lang="en-US" activeProjectPath="D:/work/tasks/a" />);
        expect(screen.getByTestId('bubao-return-btn').getAttribute('aria-label'))
            .toBe('Bubao goes home · Back to the Bubao workbench');
    });
});

describe('布宝归家 · 云端 Agent', () => {
    beforeEach(() => resetBubaoReturnTaskForTests());
    // 与本地段同一套收法：模块级 store 复位先于 RTL 卸载跑，包 act 消警告。
    afterEach(() => { act(() => { resetBubaoReturnTaskForTests(); }); });

    it('shows on the cloud session the workbench opened, by instance id', () => {
        noteBubaoReturnCloudTask('cag_1');
        const { rerender } = render(
            <AssistantBubaoReturn lang="zh-Hans" activeCloudInstancePath="cloud-agent:cag_1" />,
        );
        expect(screen.getByTestId('bubao-return-btn')).toBeTruthy();
        // 别的实例不是这一条来路。
        rerender(<AssistantBubaoReturn lang="zh-Hans" activeCloudInstancePath="cloud-agent:cag_2" />);
        expect(screen.queryByTestId('bubao-return-btn')).toBeNull();
        // 非云端的 remote 会话（真路径）也不认。
        rerender(<AssistantBubaoReturn lang="zh-Hans" activeCloudInstancePath="D:/work/tasks/a" />);
        expect(screen.queryByTestId('bubao-return-btn')).toBeNull();
    });

    it('folds case on the instance id, both sides', () => {
        noteBubaoReturnCloudTask('CAG_1');
        expect(getBubaoReturnCloudTask()).toBe('cag_1');
        render(<AssistantBubaoReturn lang="zh-Hans" activeCloudInstancePath="cloud-agent:cAg_1" />);
        expect(screen.getByTestId('bubao-return-btn')).toBeTruthy();
    });

    it('keeps one trail: a cloud jump replaces the local one and back', () => {
        noteBubaoReturnTask('D:/work/tasks/a');
        expect(getBubaoReturnTask()).toBe('d:/work/tasks/a');
        noteBubaoReturnCloudTask('cag_1');
        expect(getBubaoReturnCloudTask()).toBe('cag_1');
        expect(getBubaoReturnTask()).toBe('');
        noteBubaoReturnTask('D:/work/tasks/b');
        expect(getBubaoReturnTask()).toBe('d:/work/tasks/b');
        expect(getBubaoReturnCloudTask()).toBe('');
    });

    it('ignores an empty instance id instead of dropping the trail', () => {
        noteBubaoReturnCloudTask('cag_1');
        noteBubaoReturnCloudTask('');
        expect(getBubaoReturnCloudTask()).toBe('cag_1');
    });

    it('goes home from the cloud view too: clears both trails, opens the workbench', () => {
        const opened: Event[] = [];
        const listener = (event: Event) => opened.push(event);
        window.addEventListener(EVENT_OPEN_BUBAO_WORKBENCH, listener);
        noteBubaoReturnTask('D:/work/tasks/a');
        noteBubaoReturnCloudTask('cag_1');
        render(<AssistantBubaoReturn lang="zh-Hans" activeCloudInstancePath="cloud-agent:cag_1" />);
        fireEvent.click(screen.getByTestId('bubao-return-btn'));
        expect(opened).toHaveLength(1);
        expect(getBubaoReturnTask()).toBe('');
        expect(getBubaoReturnCloudTask()).toBe('');
        expect(screen.queryByTestId('bubao-return-btn')).toBeNull();
        window.removeEventListener(EVENT_OPEN_BUBAO_WORKBENCH, listener);
    });

    it('is dropped when the workbench comes back through another route', () => {
        noteBubaoReturnCloudTask('cag_1');
        render(<AssistantBubaoReturn lang="zh-Hans" activeCloudInstancePath="cloud-agent:cag_1" />);
        expect(screen.getByTestId('bubao-return-btn')).toBeTruthy();
        act(() => { clearBubaoReturnTask(); });
        expect(screen.queryByTestId('bubao-return-btn')).toBeNull();
        expect(getBubaoReturnCloudTask()).toBe('');
    });
});
