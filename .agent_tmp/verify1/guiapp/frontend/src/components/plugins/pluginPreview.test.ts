import { describe, expect, it } from 'vitest';
import { pluginPreviewPages, pluginPreviewURL } from './pluginPreview';

describe('pluginPreviewPages', () => {
    it('keeps only a running plugin that declared a UI and a loopback port', () => {
        const pages = pluginPreviewPages([
            { name: 'hello', status: 'running', ui_enabled: true, ui_title: 'Hello', ui_port: 43123, pid: 42 },
            { name: 'plain', status: 'running', ui_enabled: false, ui_port: 43124 },
            { name: 'wait', status: 'untrusted', ui_enabled: true, ui_port: 43125 },
            { name: 'off', status: 'disabled', ui_enabled: true, ui_port: 43126 },
            { name: 'down', status: 'unhealthy', ui_enabled: true, ui_port: 43127 },
            { name: 'bad', status: 'running', ui_enabled: true, ui_port: 0 },
            { name: 'same', status: 'running', ui_enabled: true, ui_port: 43123 },
        ]);
        expect(pages).toEqual([
            { name: 'hello', title: 'Hello', port: 43123, pid: 42 },
            { name: 'same', title: 'same', port: 43123, pid: 0 },
        ]);
        expect(pluginPreviewURL(43123)).toBe('http://127.0.0.1:43123/');
    });

    it('returns nothing when the list is empty', () => {
        expect(pluginPreviewPages([])).toEqual([]);
        expect(pluginPreviewPages(null)).toEqual([]);
    });
});
