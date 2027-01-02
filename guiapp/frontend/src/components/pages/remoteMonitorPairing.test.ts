import { describe, expect, it } from 'vitest';
import { planMultiScreenFullscreen, type HostScreenRect } from './remoteMonitorPairing';
import type { RemoteMonitorInfo } from '../bots/DesktopBotH264Player';

describe('planMultiScreenFullscreen', () => {
    const remoteLandscape: RemoteMonitorInfo = { id: '0', name: 'D1', x: 0, y: 0, width: 3840, height: 2160, primary: true };
    const remotePortrait: RemoteMonitorInfo = { id: '1', name: 'D2', x: 3840, y: 0, width: 1440, height: 2560, primary: false };

    const hostLandscape: HostScreenRect = { availLeft: 0, availTop: 0, availWidth: 2560, availHeight: 1440, isCurrent: true };
    const hostPortrait: HostScreenRect = { availLeft: 2560, availTop: 0, availWidth: 1080, availHeight: 1920, isCurrent: false };

    it('maps landscape->landscape and portrait->portrait when main window is on landscape host', () => {
        const plan = planMultiScreenFullscreen([remoteLandscape, remotePortrait], [hostLandscape, hostPortrait], '1');
        expect(plan?.mainMonitor.id).toBe('0'); // landscape remote stays on landscape current host
        expect(plan?.popouts).toHaveLength(1);
        expect(plan?.popouts[0].monitor.id).toBe('1'); // portrait remote goes to portrait host
        expect(plan?.popouts[0].hostScreen).toBe(hostPortrait);
    });

    it('maps portrait->portrait on main window when main window is on portrait host', () => {
        const curPortrait: HostScreenRect = { ...hostPortrait, isCurrent: true };
        const otherLandscape: HostScreenRect = { ...hostLandscape, isCurrent: false };
        const plan = planMultiScreenFullscreen([remoteLandscape, remotePortrait], [curPortrait, otherLandscape], '0');
        expect(plan?.mainMonitor.id).toBe('1'); // portrait remote moves to portrait main window
        expect(plan?.popouts[0].monitor.id).toBe('0'); // landscape remote moves to landscape host screen
        expect(plan?.popouts[0].hostScreen).toBe(otherLandscape);
    });

    it('falls back to cross-orientation only when no same-orientation screen exists', () => {
        const hostLandscape2: HostScreenRect = { availLeft: 2560, availTop: 0, availWidth: 1920, availHeight: 1080, isCurrent: false };
        const plan = planMultiScreenFullscreen([remoteLandscape, remotePortrait], [hostLandscape, hostLandscape2]);
        expect(plan?.mainMonitor.id).toBe('0');
        expect(plan?.popouts[0].monitor.id).toBe('1');
        expect(plan?.popouts[0].hostScreen).toBe(hostLandscape2);
    });

    it('always keeps remote primary monitor on host main window even if another same-orientation display was selected', () => {
        const remoteLandscape2: RemoteMonitorInfo = { id: '2', name: 'D3', x: 3840, y: 0, width: 1920, height: 1080, primary: false };
        const hostLandscape2: HostScreenRect = { availLeft: 2560, availTop: 0, availWidth: 1920, availHeight: 1080, isCurrent: false };
        const plan = planMultiScreenFullscreen([remoteLandscape, remoteLandscape2], [hostLandscape, hostLandscape2], '2');
        expect(plan?.mainMonitor.id).toBe('0'); // remote primary stays on host main screen
        expect(plan?.popouts[0].monitor.id).toBe('2');
        expect(plan?.popouts[0].hostScreen).toBe(hostLandscape2);
    });
});
