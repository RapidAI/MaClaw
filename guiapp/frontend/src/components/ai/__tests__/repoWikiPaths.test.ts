import { describe, expect, it } from 'vitest';
import { repoWikiHeadingAnchor, repoWikiResolveLink } from '../repoWikiPaths';

describe('repoWikiPaths', () => {
    it('builds stable Unicode heading anchors', () => {
        expect(repoWikiHeadingAnchor('  API / Routes!  ')).toBe('api-routes');
        expect(repoWikiHeadingAnchor('项目介绍')).toBe('项目介绍');
    });

    it('resolves relative pages and same-page anchors', () => {
        expect(repoWikiResolveLink('.repowiki/index.md', 'modules.md')).toEqual({ path: '.repowiki/modules.md', anchor: '' });
        expect(repoWikiResolveLink('.repowiki/files.md', 'modules.md#核心模块')).toEqual({ path: '.repowiki/modules.md', anchor: '核心模块' });
        expect(repoWikiResolveLink('.repowiki/index.md', '#项目介绍')).toEqual({ path: '.repowiki/index.md', anchor: '项目介绍' });
    });

    it('rejects external, traversal, non-markdown, and malformed links', () => {
        for (const href of [
            'https://example.com/wiki.md',
            '//example.com/wiki.md',
            '../secret.md',
            '/architecture.md',
            'notes.txt',
            'modules.md#%E0%A4%A',
        ]) {
            expect(repoWikiResolveLink('.repowiki/index.md', href)).toBeNull();
        }
    });
});
