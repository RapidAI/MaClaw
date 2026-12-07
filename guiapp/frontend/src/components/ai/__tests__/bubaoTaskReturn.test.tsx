import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { AssistantBubaoReturn } from '../AssistantBubaoReturn';
import {
    clearBubaoReturnTask,
    getBubaoReturnTask,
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
