// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { corelib } from '../../../../wailsjs/go/models';
import { BubaoSettingsPanel } from '../BubaoSettingsPanel';

afterEach(() => {
    cleanup();
    vi.clearAllMocks();
});

function renderPanel(configPatch: Record<string, unknown> = {}, lang = 'en') {
    const saveRemoteConfigField = vi.fn();
    render(
        <BubaoSettingsPanel
            config={new corelib.AppConfig(configPatch as any)}
            lang={lang}
            saveRemoteConfigField={saveRemoteConfigField}
        />
    );
    return { saveRemoteConfigField };
}

const limitInput = () => screen.getByTestId('bubao-retry-limit') as HTMLInputElement;
const animatedSwitch = () => screen.getByTestId('bubao-title-pet-animated') as HTMLInputElement;
const patrolEnabled = () => screen.getByTestId('bubao-patrol-enabled') as HTMLInputElement;
const patrolMode = () => screen.getByTestId('bubao-patrol-mode') as HTMLSelectElement;
const patrolCadenceKind = () => screen.getByTestId('bubao-patrol-cadence-kind') as HTMLSelectElement;
const patrolDailyTime = () => screen.getByTestId('bubao-patrol-daily-time') as HTMLInputElement;
const patrolEveryHours = () => screen.getByTestId('bubao-patrol-every-hours') as HTMLInputElement;
const patrolScope = () => screen.getByTestId('bubao-patrol-scope') as HTMLSelectElement;
const patrolCatchUp = () => screen.getByTestId('bubao-patrol-catch-up') as HTMLInputElement;
const concurrentInput = () => screen.getByTestId('bubao-max-concurrent-tasks') as HTMLInputElement;
const queueRestoreSwitch = () => screen.getByTestId('bubao-queue-restore') as HTMLInputElement;

describe('BubaoSettingsPanel', () => {
    it('falls back to two retries when the limit was never set', () => {
        renderPanel();
        expect(limitInput().value).toBe('2');
    });

    it('keeps an explicit zero: zero means "do not retry for me"', () => {
        renderPanel({ bubao_retry_limit: 0 });
        expect(limitInput().value).toBe('0');
    });

    it('saves the edited retry limit', () => {
        const { saveRemoteConfigField } = renderPanel({ bubao_retry_limit: 2 });
        const input = limitInput();
        fireEvent.change(input, { target: { value: '5' } });
        fireEvent.blur(input, { target: { value: '5' } });
        expect(saveRemoteConfigField).toHaveBeenCalledWith({ bubao_retry_limit: 5 });
    });

    it('clamps the retry limit to 0-10', () => {
        const { saveRemoteConfigField } = renderPanel();
        const input = limitInput();
        fireEvent.change(input, { target: { value: '99' } });
        fireEvent.blur(input, { target: { value: '99' } });
        expect(saveRemoteConfigField).toHaveBeenCalledWith({ bubao_retry_limit: 10 });
    });

    it('shows the title pet animated when the key was never set', () => {
        renderPanel();
        expect(animatedSwitch().checked).toBe(true);
    });

    it('keeps the pet animated for null and true, still for an explicit false', () => {
        renderPanel({ bubao_title_pet_animated: null });
        expect(animatedSwitch().checked).toBe(true);
        cleanup();
        renderPanel({ bubao_title_pet_animated: true });
        expect(animatedSwitch().checked).toBe(true);
        cleanup();
        renderPanel({ bubao_title_pet_animated: false });
        expect(animatedSwitch().checked).toBe(false);
    });

    it('turns the title pet still and saves the explicit off', () => {
        const { saveRemoteConfigField } = renderPanel();
        fireEvent.click(animatedSwitch());
        expect(saveRemoteConfigField).toHaveBeenCalledWith({ bubao_title_pet_animated: false });
    });

    it('saves the explicit on when the pet was parked still', () => {
        const { saveRemoteConfigField } = renderPanel({ bubao_title_pet_animated: false });
        fireEvent.click(animatedSwitch());
        expect(saveRemoteConfigField).toHaveBeenCalledWith({ bubao_title_pet_animated: true });
    });

    it('renders the patrol card off by default with daily 09:00 and all scope', () => {
        renderPanel();
        expect(patrolEnabled().checked).toBe(false);
        expect(patrolMode().value).toBe('suggest');
        expect(patrolCadenceKind().value).toBe('daily');
        expect(patrolDailyTime().value).toBe('09:00');
        expect(patrolScope().value).toBe('all');
        expect(patrolCatchUp().checked).toBe(false);
        expect(screen.queryByTestId('bubao-patrol-projects')).toBeNull();
    });

    it('saves the whole patrol object when patrol is enabled', () => {
        const { saveRemoteConfigField } = renderPanel();
        fireEvent.click(patrolEnabled());
        expect(saveRemoteConfigField).toHaveBeenCalledWith({
            bubao_patrol_config: {
                enabled: true,
                mode: 'suggest',
                cadence: 'daily@09:00',
                scope: 'all',
                projects: [],
                lines: [],
                catch_up_on_startup: false,
            },
        });
    });

    it('saves mode and daily time edits into the structured patrol config', () => {
        const { saveRemoteConfigField } = renderPanel({ bubao_patrol_config: { enabled: true } });
        fireEvent.change(patrolMode(), { target: { value: 'confirm_dispatch' } });
        expect(saveRemoteConfigField).toHaveBeenLastCalledWith({
            bubao_patrol_config: expect.objectContaining({ enabled: true, mode: 'confirm_dispatch', cadence: 'daily@09:00' }),
        });
        fireEvent.change(patrolDailyTime(), { target: { value: '10:30' } });
        expect(saveRemoteConfigField).toHaveBeenLastCalledWith({
            bubao_patrol_config: expect.objectContaining({ mode: 'confirm_dispatch', cadence: 'daily@10:30' }),
        });
    });

    it('switches patrol cadence to every N hours and saves the interval', () => {
        const { saveRemoteConfigField } = renderPanel({ bubao_patrol_config: { enabled: true } });
        fireEvent.change(patrolCadenceKind(), { target: { value: 'every' } });
        expect(saveRemoteConfigField).toHaveBeenLastCalledWith({
            bubao_patrol_config: expect.objectContaining({ cadence: 'every 3 h' }),
        });
        fireEvent.change(patrolEveryHours(), { target: { value: '6' } });
        expect(saveRemoteConfigField).toHaveBeenLastCalledWith({
            bubao_patrol_config: expect.objectContaining({ cadence: 'every 6 h' }),
        });
        expect(saveRemoteConfigField).toHaveBeenCalledTimes(2);
    });

    it('does not save scope=projects until a project is given', () => {
        const { saveRemoteConfigField } = renderPanel({ bubao_patrol_config: { enabled: true } });
        fireEvent.change(patrolScope(), { target: { value: 'projects' } });
        expect(saveRemoteConfigField).not.toHaveBeenCalled();
        const projects = screen.getByTestId('bubao-patrol-projects') as HTMLInputElement;
        fireEvent.change(projects, { target: { value: '甲项目, D:/t/alpha' } });
        expect(saveRemoteConfigField).toHaveBeenCalledWith({
            bubao_patrol_config: expect.objectContaining({
                scope: 'projects',
                projects: ['甲项目', 'D:/t/alpha'],
            }),
        });
        // 切到工作线同样要等清单填好才保存。
        saveRemoteConfigField.mockClear();
        fireEvent.change(patrolScope(), { target: { value: 'lines' } });
        expect(saveRemoteConfigField).not.toHaveBeenCalled();
        const lines = screen.getByTestId('bubao-patrol-lines') as HTMLInputElement;
        fireEvent.change(lines, { target: { value: 'line-1，line-2' } });
        expect(saveRemoteConfigField).toHaveBeenCalledWith({
            bubao_patrol_config: expect.objectContaining({
                scope: 'lines',
                lines: ['line-1', 'line-2'],
            }),
        });
    });

    it('loads a stored patrol config and saves the catch-up switch', () => {
        const { saveRemoteConfigField } = renderPanel({
            bubao_patrol_config: {
                enabled: true,
                mode: 'confirm_dispatch',
                cadence: 'every 6 h',
                scope: 'lines',
                lines: ['line-1'],
                catch_up_on_startup: true,
            },
        });
        expect(patrolEnabled().checked).toBe(true);
        expect(patrolMode().value).toBe('confirm_dispatch');
        expect(patrolCadenceKind().value).toBe('every');
        expect(patrolEveryHours().value).toBe('6');
        expect(patrolScope().value).toBe('lines');
        expect((screen.getByTestId('bubao-patrol-lines') as HTMLInputElement).value).toBe('line-1');
        expect(patrolCatchUp().checked).toBe(true);
        fireEvent.click(patrolCatchUp());
        expect(saveRemoteConfigField).toHaveBeenCalledWith({
            bubao_patrol_config: expect.objectContaining({
                enabled: true,
                cadence: 'every 6 h',
                scope: 'lines',
                lines: ['line-1'],
                catch_up_on_startup: false,
            }),
        });
    });

    it('falls back to four concurrent tasks when the cap was never set', () => {
        renderPanel();
        expect(concurrentInput().value).toBe('4');
    });

    it('saves an edited concurrency cap and clamps it to 1-16', () => {
        const { saveRemoteConfigField } = renderPanel();
        fireEvent.change(concurrentInput(), { target: { value: '6' } });
        fireEvent.blur(concurrentInput(), { target: { value: '6' } });
        expect(saveRemoteConfigField).toHaveBeenLastCalledWith({ bubao_max_concurrent_tasks: 6 });
        fireEvent.change(concurrentInput(), { target: { value: '99' } });
        fireEvent.blur(concurrentInput(), { target: { value: '99' } });
        expect(saveRemoteConfigField).toHaveBeenLastCalledWith({ bubao_max_concurrent_tasks: 16 });
        fireEvent.change(concurrentInput(), { target: { value: '0' } });
        fireEvent.blur(concurrentInput(), { target: { value: '0' } });
        expect(saveRemoteConfigField).toHaveBeenLastCalledWith({ bubao_max_concurrent_tasks: 1 });
    });

    it('labels the cadence inputs and spans long list fields across the row', () => {
        renderPanel({ bubao_patrol_config: { enabled: true } });
        expect(patrolDailyTime().getAttribute('aria-label')).toBe('Daily patrol time');
        fireEvent.change(patrolCadenceKind(), { target: { value: 'every' } });
        expect(patrolEveryHours().getAttribute('aria-label')).toBe('Patrol interval in hours (1-24)');
        fireEvent.change(patrolScope(), { target: { value: 'projects' } });
        expect(screen.getByTestId('bubao-patrol-projects').closest('.bubao-setting-row--wide')).not.toBeNull();
        fireEvent.change(patrolScope(), { target: { value: 'lines' } });
        expect(screen.getByTestId('bubao-patrol-lines').closest('.bubao-setting-row--wide')).not.toBeNull();
    });

    it('keeps queued tasks only when the restore switch is on, and says so', () => {
        const { saveRemoteConfigField } = renderPanel({}, 'zh');
        expect(queueRestoreSwitch().checked).toBe(false);
        expect(screen.getByTestId('bubao-max-concurrent-tasks').closest('.bubao-settings-card')?.textContent)
            .toContain('重启后未开始的排队任务不保留');
        fireEvent.click(queueRestoreSwitch());
        expect(saveRemoteConfigField).toHaveBeenCalledWith({ bubao_queue_restore_on_restart: true });
        cleanup();
        renderPanel({ bubao_queue_restore_on_restart: true });
        expect(queueRestoreSwitch().checked).toBe(true);
    });
});
