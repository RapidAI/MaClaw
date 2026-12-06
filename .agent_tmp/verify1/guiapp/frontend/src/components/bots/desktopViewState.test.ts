import { describe, expect, it } from 'vitest';
import { applyWatchResult, desktopDeviceTabOf, disconnectBot, isAndroidDesktopType, isH264Disconnect, pictureFromWatch, showsLiveFrame } from './desktopViewState';

describe('desktop picture state', () => {
    it('uses the typed state and ignores a leftover page', () => {
        expect(pictureFromWatch({ novnc_url: 'http://hub/stale/vnc.html', desktop_state: 'display_stopped' })).toEqual({ state: 'display_stopped', url: '' });
        expect(pictureFromWatch({ novnc_url: 'http://hub/stale/vnc.html', desktop_state: 'asleep' })).toEqual({ state: 'asleep', url: '' });
        expect(pictureFromWatch({ novnc_url: 'http://hub/stale/vnc.html', desktop_state: 'unavailable' })).toEqual({ state: 'unavailable', url: '' });
        expect(pictureFromWatch({ novnc_url: 'http://hub/stale/vnc.html', desktop_state: 'adb_not_ready', desktop_type: 'android_phone' })).toEqual({ state: 'adb_not_ready', url: '' });
        expect(pictureFromWatch({ novnc_url: 'http://hub/stale/vnc.html', desktop_state: '' })).toEqual({ state: '', url: '' });
        expect(showsLiveFrame('display_stopped', 'http://hub/stale/vnc.html')).toBe(false);
        expect(showsLiveFrame('', 'http://hub/stale/vnc.html')).toBe(false);
    });

    it('treats an old Hub watch, which omits desktop_state, as a page', () => {
        const oldPage = { novnc_url: 'http://hub/live/vnc.html' };
        const oldIdle = { novnc_url: '' };
        expect(pictureFromWatch(oldPage)).toEqual({ state: 'running', url: 'http://hub/live/vnc.html' });
        expect(pictureFromWatch(oldIdle)).toEqual({ state: 'asleep', url: '' });
        expect(pictureFromWatch(null)).toEqual({ state: 'asleep', url: '' });
        expect(showsLiveFrame('running', 'http://hub/live/vnc.html')).toBe(true);
    });

    it('shows a frame only for a running state that has a page', () => {
        expect(pictureFromWatch({ novnc_url: 'http://hub/live/vnc.html', desktop_state: 'running' })).toEqual({ state: 'running', url: 'http://hub/live/vnc.html' });
        expect(pictureFromWatch({ novnc_url: '', desktop_state: 'running' })).toEqual({ state: 'running', url: '' });
        expect(showsLiveFrame('running', 'http://hub/live/vnc.html')).toBe(true);
        expect(showsLiveFrame('running', '')).toBe(false);
    });

    it('marks an android watch running with no page, without loosening the linux one', () => {
        expect(pictureFromWatch({ desktop_type: 'android_phone', desktop_state: 'running', novnc_url: '' })).toEqual({ state: 'running', url: '', android: true });
        expect(pictureFromWatch({ desktop_type: 'android_tablet', desktop_state: 'running', novnc_url: '' })).toEqual({ state: 'running', url: '', android: true });
        expect(pictureFromWatch({ desktop_type: 'android_phone', desktop_state: 'asleep' })).toEqual({ state: 'asleep', url: '' });
        // No desktop_type stays the linux picture exactly as before.
        expect(pictureFromWatch({ desktop_state: 'running', novnc_url: '' })).toEqual({ state: 'running', url: '' });
        expect(isAndroidDesktopType('android_phone')).toBe(true);
        expect(isAndroidDesktopType('android_tablet')).toBe(true);
        expect(isAndroidDesktopType('linux')).toBe(false);
        expect(isAndroidDesktopType(undefined)).toBe(false);
        expect(desktopDeviceTabOf('android_phone')).toBe('phone');
        expect(desktopDeviceTabOf('android_tablet')).toBe('tablet');
        expect(desktopDeviceTabOf('')).toBe('computer');
        expect(desktopDeviceTabOf('linux')).toBe('computer');
    });

    it('reads DESKTOP_ASLEEP from the code field', () => {
        expect(pictureFromWatch({ code: 'DESKTOP_ASLEEP', novnc_url: 'http://hub/stale/vnc.html', desktop_state: 'running' })).toEqual({ state: 'asleep', url: '' });
        expect(pictureFromWatch({ code: 'OTHER', novnc_url: 'http://hub/live/vnc.html', desktop_state: 'running' }).state).toBe('running');
    });

    it('drops a poll that started before a wake, and treats display_stopped on that wake as starting', () => {
        expect(applyWatchResult(1, 2, 'display_stopped', 2)).toBe('ignore');
        expect(applyWatchResult(2, 2, 'display_stopped', 2)).toBe('starting');
        expect(applyWatchResult(2, 2, 'asleep', 2)).toBe('apply');
        expect(applyWatchResult(2, 2, 'running', undefined)).toBe('apply');
        expect(applyWatchResult(2, 2, 'adb_not_ready', 2)).toBe('starting');
        expect(applyWatchResult(3, 3, 'adb_not_ready', undefined)).toBe('starting');
    });

    it('accepts a disconnect only from the frame that shows that bot', () => {
        const frame = {} as Window;
        const other = {} as Window;
        const data = { source: 'maclaw-desktop', event: 'disconnect' };
        expect(isH264Disconnect(data)).toBe(true);
        expect(isH264Disconnect({ source: 'maclaw-desktop', event: 'connect' })).toBe(false);
        expect(isH264Disconnect({ type: 'maclaw-desktop-lease' })).toBe(false);
        expect(disconnectBot(frame, frame, data, 'bot_1')).toBe('bot_1');
        expect(disconnectBot(frame, other, data, 'bot_1')).toBe('');
        expect(disconnectBot(frame, frame, data, '')).toBe('');
        expect(disconnectBot(null, frame, data, 'bot_1')).toBe('');
    });
});
