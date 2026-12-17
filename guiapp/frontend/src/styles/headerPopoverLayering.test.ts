import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { Z } from '../components/ui/zIndex';

// The task-header dropdowns (… more menu, tab switcher) drop into the same
// top-right corner as the floating GoalChecklistOverlay, whose root carries
// an inline zIndex. The popovers used to sit at z-index 20 and the goal card
// (30) covered the open menu (2026-12-18) — this pins the layering so a
// future value change cannot quietly reintroduce it.
const srcRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const shellCss = readFileSync(resolve(srcRoot, 'styles/partials/110-mc-app-shell.css'), 'utf8');
const tokensCss = readFileSync(resolve(srcRoot, 'styles/partials/00-tokens.css'), 'utf8');
const goalOverlay = readFileSync(resolve(srcRoot, 'components/ai/GoalChecklistOverlay.tsx'), 'utf8');

function ruleBody(source: string, selector: string): string {
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    const match = source.match(new RegExp(escaped + '\\s*\\{([^}]*)\\}'));
    expect(match, selector).toBeTruthy();
    return match![1];
}

/** Rules identified by their FULL selector (dark-theme blocks later in the file). */
function darkRuleBody(fullSelector: string): string {
    return ruleBody(shellCss, fullSelector);
}

function surfacePopoverTokenValue(): number {
    const raw = tokensCss.match(/--z-surface-popover:\s*(\d+)/)?.[1];
    expect(Number.isFinite(Number(raw)), '--z-surface-popover token').toBe(true);
    return Number(raw);
}

function popoverZIndex(selector: string): number {
    const body = ruleBody(shellCss, selector);
    const raw = body.match(/z-index:\s*(var\(--z-surface-popover(?:,\s*\d+)?\)|\d+)/)?.[1];
    expect(raw, `${selector} z-index`).toBeTruthy();
    if (raw!.startsWith('var(')) return surfacePopoverTokenValue();
    return Number(raw);
}

function goalOverlayZIndex(): number {
    const rootStyle = goalOverlay.slice(goalOverlay.indexOf('const rootStyle'), goalOverlay.indexOf('const barStyle'));
    return Number(rootStyle.match(/zIndex:\s*(\d+)/)?.[1]);
}

describe('task header popover layering', () => {
    it('resolves both header popovers to the surface-popover rung', () => {
        expect(popoverZIndex('.mc-task-more-menu__popover')).toBe(Z.surfacePopover);
        expect(popoverZIndex('.mc-task-tab-switcher__popover')).toBe(Z.surfacePopover);
    });

    it('keeps the header popovers above the floating goal checklist card', () => {
        const goalZ = goalOverlayZIndex();
        expect(Number.isFinite(goalZ)).toBe(true);
        expect(popoverZIndex('.mc-task-more-menu__popover')).toBeGreaterThan(goalZ);
        expect(popoverZIndex('.mc-task-tab-switcher__popover')).toBeGreaterThan(goalZ);
    });

    it('keeps the header popovers below the overlay/scrim rungs', () => {
        expect(popoverZIndex('.mc-task-more-menu__popover')).toBeLessThan(Z.overlay);
        expect(popoverZIndex('.mc-task-tab-switcher__popover')).toBeLessThan(Z.overlay);
    });

    // The dark-theme skins re-style both popovers with higher specificity
    // later in the same file; if one of them ever grew a z-index it would
    // re-layer dark mode only, where the first-match read above cannot see it.
    it('does not let the dark-theme skins re-layer the popovers', () => {
        expect(darkRuleBody("#App[data-ai-theme='dark'] .mc-task-more-menu__popover")).not.toMatch(/z-index/);
        expect(darkRuleBody("#App[data-ai-theme='dark'] .mc-task-tab-switcher__popover")).not.toMatch(/z-index/);
    });
});
