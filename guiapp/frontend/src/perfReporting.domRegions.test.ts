import { describe, expect, it } from 'vitest';
import { domRegionBreakdown } from './perfReporting';

function buildDom(): void {
    document.body.innerHTML = '';
    const root = document.createElement('div');
    root.id = 'root';
    const shell = document.createElement('div');
    shell.className = 'app-scale-layer';
    const heavy = document.createElement('div');
    heavy.className = 'workbench';
    for (let i = 0; i < 50; i += 1) heavy.appendChild(document.createElement('span'));
    const light = document.createElement('div');
    light.className = 'sidebar';
    light.appendChild(document.createElement('button'));
    shell.appendChild(heavy);
    shell.appendChild(light);
    root.appendChild(shell);
    document.body.appendChild(root);
}

describe('domRegionBreakdown', () => {
    it('reports the heaviest region first, drilling down the heavy path', () => {
        buildDom();
        const report = domRegionBreakdown();
        expect(report.startsWith('div#root=54')).toBe(true);
        expect(report).toContain('div.workbench=50');
        expect(report).toContain('div.sidebar=1');
        expect(report.indexOf('div#root')).toBeLessThan(report.indexOf('div.workbench'));
    });

    it('returns empty for an empty body', () => {
        document.body.innerHTML = '';
        expect(domRegionBreakdown()).toBe('');
    });

    it('carries no page text', () => {
        buildDom();
        document.querySelector('div.workbench')!.textContent = 'secret user content';
        const report = domRegionBreakdown();
        expect(report).not.toContain('secret');
    });
});
