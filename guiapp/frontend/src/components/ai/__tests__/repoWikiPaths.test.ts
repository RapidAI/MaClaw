import { describe, expect, it, vi } from 'vitest';
import { elementWithId, repoWikiHeadingAnchor, repoWikiResolveLink, scrollRepoWikiHeading, scrollRepoWikiTarget } from '../repoWikiPaths';

describe('repoWikiPaths', () => {
    it('builds stable Unicode heading anchors', () => {
        expect(repoWikiHeadingAnchor('  API / Routes!  ')).toBe('api-routes');
        expect(repoWikiHeadingAnchor('项目介绍')).toBe('项目介绍');
    });

    it('resolves relative pages and same-page anchors', () => {
        expect(repoWikiResolveLink('.repowiki/index.md', 'modules.md')).toEqual({ path: '.repowiki/modules.md', anchor: '' });
        expect(repoWikiResolveLink('.repowiki/files.md', 'modules.md#核心模块')).toEqual({ path: '.repowiki/modules.md', anchor: '核心模块' });
        expect(repoWikiResolveLink('.repowiki/index.md', '#项目介绍')).toEqual({ path: '.repowiki/index.md', anchor: '项目介绍' });
        expect(repoWikiResolveLink('.repowiki/index.md', './modules.md')).toEqual({ path: '.repowiki/modules.md', anchor: '' });
    });

    it('scrolls a heading inside the preview scroller', () => {
        const scroller = document.createElement('div');
        const heading = document.createElement('div');
        scroller.appendChild(heading);
        heading.getBoundingClientRect = () => ({ top: 640, left: 0, right: 10, bottom: 660, width: 10, height: 20, x: 0, y: 640, toJSON() { return {}; } }) as DOMRect;
        scroller.getBoundingClientRect = () => ({ top: 40, left: 0, right: 10, bottom: 80, width: 10, height: 40, x: 0, y: 40, toJSON() { return {}; } }) as DOMRect;
        const scrolled = vi.fn();
        heading.scrollIntoView = scrolled;
        scrollRepoWikiTarget(scroller, heading);
        expect(scroller.scrollTop).toBe(600);
        expect(scrolled).not.toHaveBeenCalled();
    });

    it('scrolls a unicode heading without CSS.escape', () => {
        const scroller = document.createElement('div');
        const heading = document.createElement('div');
        heading.id = '核心模块';
        scroller.appendChild(heading);
        heading.getBoundingClientRect = () => ({ top: 640, left: 0, right: 10, bottom: 660, width: 10, height: 20, x: 0, y: 640, toJSON() { return {}; } }) as DOMRect;
        scroller.getBoundingClientRect = () => ({ top: 0, left: 0, right: 10, bottom: 40, width: 10, height: 40, x: 0, y: 0, toJSON() { return {}; } }) as DOMRect;
        expect(typeof CSS === 'undefined' || !CSS.escape).toBe(true);
        expect(elementWithId(scroller, '核心模块')).toBe(heading);
        expect(elementWithId(scroller, '')).toBeNull();
        scrollRepoWikiHeading(scroller, '核心模块');
        expect(scroller.scrollTop).toBe(640);
    });

    it('rejects external, traversal, non-markdown, and malformed links', () => {
        for (const href of [
            'https://example.com/wiki.md',
            '//example.com/wiki.md',
            '../secret.md',
            'guide/modules.md',
            '/architecture.md',
            'notes.txt',
            'modules.md#%E0%A4%A',
        ]) {
            expect(repoWikiResolveLink('.repowiki/index.md', href)).toBeNull();
        }
    });
});
