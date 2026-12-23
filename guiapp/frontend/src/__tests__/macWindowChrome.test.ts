import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, describe, expect, it } from 'vitest';
import { applyHostPlatformAttributes, isMacHost } from '../utils/hostPlatform';

const here = dirname(fileURLToPath(import.meta.url));
const frontendSrc = resolve(here, '..');
const readSource = (relativePath: string) => readFileSync(resolve(frontendSrc, relativePath), 'utf8');

const platformDescriptor = Object.getOwnPropertyDescriptor(navigator, 'platform');

function setPlatform(value: string): void {
    Object.defineProperty(navigator, 'platform', { configurable: true, value });
}

afterEach(() => {
    if (platformDescriptor) Object.defineProperty(navigator, 'platform', platformDescriptor);
    else delete (navigator as unknown as { platform?: string }).platform;
    document.documentElement.removeAttribute('data-host-mac');
});

describe('macOS native window chrome', () => {
    it('stamps data-host-mac only on macOS hosts', () => {
        setPlatform('MacIntel');
        expect(isMacHost()).toBe(true);
        expect(applyHostPlatformAttributes(document.documentElement)).toBe(true);
        expect(document.documentElement.getAttribute('data-host-mac')).toBe('true');

        setPlatform('Win32');
        expect(isMacHost()).toBe(false);
        expect(applyHostPlatformAttributes(document.documentElement)).toBe(false);
        expect(document.documentElement.hasAttribute('data-host-mac')).toBe(false);
    });

    it('hides the Windows caption buttons and reserves the traffic-light gutter on macOS', () => {
        const css = readSource('App.css');
        expect(css).toContain('html[data-host-mac="true"] [data-testid="ai-titlebar-window-group"]');
        expect(css).toContain('html[data-host-mac="true"] .top-header-window-controls > button');
        expect(css).toContain('html[data-host-mac="true"] .mc-task-execution-window-controls');
        expect(css).toContain('html[data-host-mac="true"] .file-companion-titlebar .file-companion-tool--close');
        expect(css).toContain("html[data-host-mac=\"true\"] [data-testid='ai-panel-root'][data-ai-maximized='true'] .bubao-chat__bar");
        expect(css).toContain("#App[data-nav-tab='ai'] > .office-agent-shell[data-nav-rail-collapsed='true'] ~ .main-container .mc-ai-titlebar::before");
        expect(css).toContain("#App[data-nav-tab]:not([data-nav-tab='ai']) > .office-agent-shell[data-nav-rail-collapsed='true'] ~ .main-container .mth-row::before");
        expect(css).not.toContain("html[data-host-mac=\"true\"] #App[data-nav-tab='ai']:has(");
        expect(css).toMatch(/html\[data-host-mac="true"\] \{\s*--mc-mac-ai-titlebar-spacer:\s*calc\(/s);
        expect(css).toMatch(/html\[data-host-mac="true"\] \.file-companion-titlebar::before\s*\{[^}]*flex:\s*0 0 62px;/s);
        expect(css).toMatch(/html\[data-host-mac="true"\] #App > \.office-agent-shell\s*\{[^}]*--mc-sidebar-shell-padding:/s);
    });

    it('wires the host stamp before React mounts and marks maximized AI panels', () => {
        const main = readSource('main.tsx');
        const panel = readSource('components/ai/AIAssistantPanel.tsx');
        expect(main).toContain('applyHostPlatformAttributes()');
        expect(panel).toContain('data-ai-maximized={maximized ? "true" : undefined}');
    });
});
