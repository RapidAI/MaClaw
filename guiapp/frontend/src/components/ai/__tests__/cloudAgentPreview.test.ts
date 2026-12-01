import { describe, expect, it } from 'vitest';
import {
    cloudAgentPreviewChangesFromParts,
    cloudAgentPreviewChangesFromText,
    cloudAgentPreviewCodeFile,
    cloudAgentPreviewDedupeKey,
    cloudAgentPreviewDroppedPaths,
    cloudAgentPreviewPathKey,
    cloudAgentPreviewPartsFromSession,
    cloudAgentPreviewReadRetries,
    cloudAgentPreviewRetargetShotList,
    cloudAgentPreviewRetargetShotText,
    cloudAgentPreviewRetargetTrailToBook,
    cloudAgentPreviewSnapshot,
    cloudAgentVisualPreviewRetries,
    cloudAgentTurnFileChanges,
    cloudAgentWritesOpenPreview,
} from '../cloudAgentPreview';

function event(body: Record<string, unknown>): string {
    return `Coding Agent Event: ${JSON.stringify({ version: 1, agent: 'coding', phase: 'running', ...body })}`;
}

describe('cloudAgentPreviewPathKey', () => {
    it('normalizes slashes, a leading dot, and a trailing slash', () => {
        expect(cloudAgentPreviewPathKey(' .\\src\\snake.cpp/ ')).toBe('src/snake.cpp');
        expect(cloudAgentPreviewPathKey('./src/main.cpp')).toBe('src/main.cpp');
    });
});

describe('cloudAgentWritesOpenPreview', () => {
    it('opens only for a coding instance', () => {
        expect(cloudAgentWritesOpenPreview('coding')).toBe(true);
        expect(cloudAgentWritesOpenPreview(' session ')).toBe(false);
        expect(cloudAgentWritesOpenPreview(undefined)).toBe(false);
    });
});

describe('cloudAgentPreviewChangesFromText', () => {
    it('reads a successful write_file, including created', () => {
        expect(cloudAgentPreviewChangesFromText(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            created: true,
            added: 12,
            removed: 0,
        }))).toEqual([{ path: 'src/snake.cpp', created: true, added: 12, removed: 0 }]);
    });

    it('skips a failed write, a read, and any other tool', () => {
        expect(cloudAgentPreviewChangesFromText(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'failed',
            files: ['src/snake.cpp'],
        }))).toEqual([]);
        expect(cloudAgentPreviewChangesFromText(event({
            event: 'tool_finished',
            detail: 'read_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
        }))).toEqual([]);
        expect(cloudAgentPreviewChangesFromText(event({
            event: 'tool_finished',
            detail: 'bash',
            outcome: 'success',
        }))).toEqual([]);
        expect(cloudAgentPreviewChangesFromText('plain progress')).toEqual([]);
    });

    it('keeps a deleted diff row so the fold can drop the path', () => {
        expect(cloudAgentPreviewChangesFromText(event({
            event: 'diff_summary',
            phase: 'result',
            files: ['snake.cpp', 'old.cpp'],
            file_changes: [
                { path: 'snake.cpp', added: 12, removed: 0, created: true },
                { path: 'old.cpp', added: 0, removed: 3, deleted: true },
            ],
        }))).toEqual([
            { path: 'snake.cpp', created: true, deleted: false, added: 12, removed: 0 },
            { path: 'old.cpp', created: false, deleted: true, added: 0, removed: 3 },
        ]);
    });
});

describe('cloudAgentPreviewChangesFromParts', () => {
    it('keeps the latest counts, remembers created, and drops a later delete', () => {
        const parts = [
            { kind: 'progress', text: event({ event: 'tool_finished', detail: 'write_file', outcome: 'success', files: ['src/snake.cpp'], created: true, added: 4, removed: 0 }) },
            { kind: 'text', text: 'not a progress line' },
            { kind: 'progress', text: event({ event: 'tool_finished', detail: 'write_file', outcome: 'success', files: ['src/snake.cpp'], added: 9, removed: 1 }) },
            { kind: 'progress', text: event({ event: 'diff_summary', phase: 'result', file_changes: [{ path: 'src/gone.cpp', added: 0, removed: 2, deleted: true }] }) },
            { kind: 'progress', text: event({ event: 'tool_finished', detail: 'write_file', outcome: 'success', files: ['src/keep.h'], added: 2, removed: 0 }) },
            { kind: 'progress', text: event({ event: 'diff_summary', phase: 'result', file_changes: [{ path: 'src/keep.h', added: 0, removed: 2, deleted: true }] }) },
        ];
        expect(cloudAgentPreviewChangesFromParts(parts)).toEqual([
            { path: 'src/snake.cpp', created: true, added: 9, removed: 1 },
        ]);
    });
});

describe('cloudAgentPreviewDroppedPaths', () => {
    it('lists a deleted path until a later write puts it back', () => {
        const write = { kind: 'progress', text: event({ event: 'tool_finished', detail: 'write_file', outcome: 'success', files: ['src/snake.cpp'], created: true, added: 4, removed: 0 }) };
        const deleted = { kind: 'progress', text: event({ event: 'diff_summary', phase: 'result', file_changes: [{ path: 'src/snake.cpp', added: 0, removed: 4, deleted: true }] }) };
        const again = { kind: 'progress', text: event({ event: 'tool_finished', detail: 'write_file', outcome: 'success', files: ['src/snake.cpp'], added: 4, removed: 0 }) };
        expect(cloudAgentPreviewDroppedPaths([write])).toEqual([]);
        expect(cloudAgentPreviewDroppedPaths([write, deleted])).toEqual(['src/snake.cpp']);
        expect(cloudAgentPreviewChangesFromParts([write, deleted])).toEqual([]);
        expect(cloudAgentPreviewDroppedPaths([write, deleted, again])).toEqual([]);
        expect(cloudAgentPreviewChangesFromParts([write, deleted, again])).toEqual([
            { path: 'src/snake.cpp', created: false, added: 4, removed: 0 },
        ]);
    });

    it('drops a written path after a later delete and keeps an untouched delete', () => {
        const parts = [
            { kind: 'progress', text: event({ event: 'diff_summary', phase: 'result', file_changes: [{ path: 'src/gone.cpp', added: 0, removed: 2, deleted: true }] }) },
            { kind: 'progress', text: event({ event: 'tool_finished', detail: 'write_file', outcome: 'success', files: ['src/keep.h'], added: 2, removed: 0 }) },
            { kind: 'progress', text: event({ event: 'diff_summary', phase: 'result', file_changes: [{ path: 'src/keep.h', added: 0, removed: 2, deleted: true }] }) },
        ];
        expect(cloudAgentPreviewDroppedPaths(parts)).toEqual(['src/gone.cpp', 'src/keep.h']);
        expect(cloudAgentPreviewChangesFromParts(parts)).toEqual([]);
    });
});

describe('cloudAgentPreviewReadRetries', () => {
    it('retries a transport failure and not a binary, a directory, or a confirmed miss', () => {
        expect(cloudAgentPreviewReadRetries(new Error('这个文件暂时读取失败'))).toBe(true);
        expect(cloudAgentPreviewReadRetries('')).toBe(true);
        expect(cloudAgentPreviewReadRetries(new Error('binary files cannot be previewed'))).toBe(false);
        expect(cloudAgentPreviewReadRetries(new Error('这是一个目录，不能按文件读取'))).toBe(false);
        expect(cloudAgentPreviewReadRetries(new Error('这个文件已经不在了'))).toBe(false);
        expect(cloudAgentPreviewReadRetries(new Error('path must be relative to the working directory'))).toBe(false);
    });
});

describe('cloudAgentPreviewDedupeKey', () => {
    it('changes when the counts change', () => {
        const left = cloudAgentPreviewDedupeKey('cloud-agent:a', { path: 'src/a.cpp', created: true, added: 1, removed: 0 });
        const right = cloudAgentPreviewDedupeKey('cloud-agent:a', { path: 'src/a.cpp', created: true, added: 2, removed: 0 });
        expect(left).not.toBe(right);
    });

    it('changes when a line-less image write gets a new byte stamp', () => {
        const first = cloudAgentPreviewChangesFromText(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['assets/shot.png'],
            created: true,
            revision: '100:6',
        }));
        expect(first).toEqual([{ path: 'assets/shot.png', created: true, revision: '100:6' }]);
        const folded = cloudAgentPreviewSnapshot([
            { kind: 'progress', text: event({
                event: 'tool_finished',
                detail: 'write_file',
                outcome: 'success',
                files: ['assets/shot.png'],
                created: true,
                revision: '100:6',
            }) },
            { kind: 'progress', text: event({
                event: 'tool_finished',
                detail: 'write_file',
                outcome: 'success',
                files: ['assets/shot.png'],
                revision: '200:8',
            }) },
            { kind: 'progress', text: event({
                event: 'diff_summary',
                file_changes: [{ path: 'assets/shot.png', created: true, added: 0, removed: 0 }],
            }) },
        ]);
        expect(folded.changes).toEqual([
            { path: 'assets/shot.png', created: true, added: 0, removed: 0, revision: '200:8' },
        ]);
        const before = cloudAgentPreviewDedupeKey('cloud-agent:a', { path: 'assets/shot.png', created: true, revision: '100:6' });
        const after = cloudAgentPreviewDedupeKey('cloud-agent:a', folded.changes[0]);
        expect(after).not.toBe(before);
        expect(after).toContain('200:8');
    });
});

describe('cloud page shots', () => {
    it('keeps the latest page shot when a later diff has none', () => {
        const folded = cloudAgentPreviewSnapshot([
            { kind: 'progress', text: event({
                event: 'tool_finished',
                detail: 'write_file',
                outcome: 'success',
                files: ['web/index.html'],
                created: true,
                added: 1,
                removed: 0,
                visual_preview: { id: '0123456789abcdef', page: 'web/index.html' },
            }) },
            { kind: 'progress', text: event({
                event: 'tool_finished',
                detail: 'write_file',
                outcome: 'success',
                files: ['web/app.css'],
                added: 1,
                removed: 0,
                visual_preview: { id: 'fedcba9876543210', page: 'web/index.html' },
            }) },
            { kind: 'progress', text: event({
                event: 'diff_summary',
                file_changes: [
                    { path: 'web/index.html', created: true, added: 1, removed: 0 },
                    { path: 'web/app.css', added: 1, removed: 0 },
                ],
            }) },
        ]);
        expect(folded.shots).toEqual([{ id: 'fedcba9876543210', page: 'web/index.html' }]);
        expect(folded.changes.map((change) => change.path)).toEqual(['web/index.html', 'web/app.css']);
    });

    it('drops a page shot whose id or page is not a viewport picture', () => {
        const folded = cloudAgentPreviewSnapshot([
            { kind: 'progress', text: event({
                event: 'tool_finished',
                detail: 'write_file',
                outcome: 'success',
                files: ['web/index.html'],
                visual_preview: { id: 'NOT-HEX', page: 'web/index.html' },
            }) },
            { kind: 'progress', text: event({
                event: 'tool_finished',
                detail: 'write_file',
                outcome: 'failed',
                files: ['web/index.html'],
                visual_preview: { id: '0123456789abcdef', page: 'web/index.html' },
            }) },
            { kind: 'progress', text: event({
                event: 'tool_finished',
                detail: 'write_file',
                outcome: 'success',
                files: ['web/index.html'],
                visual_preview: { id: '0123456789abcdef', page: 'web/index.html.preview.png' },
            }) },
        ]);
        expect(folded.shots).toEqual([]);
    });

    it('keeps a page shot that aged out of the progress tail and lets a later row replace it', () => {
        const aged = cloudAgentPreviewSnapshot(cloudAgentPreviewPartsFromSession({
            messages: [{
                visualPreviews: [{ id: '0123456789abcdef', page: 'web/index.html' }],
                codingTimeline: [{ kind: 'progress', content: event({
                    event: 'tool_finished',
                    detail: 'write_file',
                    outcome: 'success',
                    files: ['src/snake.cpp'],
                    added: 4,
                    removed: 0,
                }) }],
            }],
        }));
        expect(aged.shots).toEqual([{ id: '0123456789abcdef', page: 'web/index.html' }]);
        expect(aged.changes.map((change) => change.path)).toEqual(['src/snake.cpp']);

        const replaced = cloudAgentPreviewSnapshot(cloudAgentPreviewPartsFromSession({
            messages: [{
                visualPreviews: [{ id: '0123456789abcdef', page: 'web/index.html' }],
                codingTimeline: [{ kind: 'progress', content: event({
                    event: 'tool_finished',
                    detail: 'write_file',
                    outcome: 'success',
                    files: ['web/index.html'],
                    visual_preview: { id: 'fedcba9876543210', page: 'web/index.html' },
                }) }],
            }],
            live: {
                visualPreviews: [{ id: 'aaaaaaaaaaaaaaaa', page: 'web/about.html' }],
            },
        }));
        expect(replaced.shots).toEqual([
            { id: 'fedcba9876543210', page: 'web/index.html' },
            { id: 'aaaaaaaaaaaaaaaa', page: 'web/about.html' },
        ]);
    });

    it('retargets the named page and keeps the write on that row', () => {
        const text = event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['web/index.html'],
            added: 2,
            removed: 1,
            visual_preview: { id: '0123456789abcdef', page: 'web/index.html' },
        });
        const next = cloudAgentPreviewRetargetShotText(text, 'web/index.html', 'fedcba9876543210');
        expect(next).toContain('fedcba9876543210');
        expect(next).not.toContain('0123456789abcdef');
        expect(cloudAgentPreviewChangesFromText(next || '')).toEqual([
            expect.objectContaining({ path: 'web/index.html', added: 2, removed: 1 }),
        ]);
        expect(cloudAgentPreviewRetargetShotText(text, 'web/about.html', 'fedcba9876543210')).toBeNull();
        expect(cloudAgentPreviewRetargetShotText(text, 'web/index.html', '0123456789abcdef')).toBe(text);
    });

    it('rewrites a history-known picture to the booked id and keeps the write', () => {
        const index = event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['web/index.html'],
            added: 2,
            removed: 1,
            visual_preview: { id: '0123456789abcdef', page: 'web/index.html' },
        });
        const about = event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['web/about.html'],
            visual_preview: { id: 'aaaaaaaaaaaaaaaa', page: 'web/about.html' },
        });
        const trail = [
            { kind: 'progress' as const, content: index },
            { kind: 'progress' as const, content: about },
        ];
        const next = cloudAgentPreviewRetargetTrailToBook(
            trail,
            [{ text: index }, { text: about }],
            [{ id: 'fedcba9876543210', page: 'web/index.html' }],
        );
        expect(next).not.toBe(trail);
        expect(next[0].content).toContain('fedcba9876543210');
        expect(next[0].content).not.toContain('0123456789abcdef');
        expect(cloudAgentPreviewChangesFromText(next[0].content || '')).toEqual([
            expect.objectContaining({ path: 'web/index.html', added: 2, removed: 1 }),
        ]);
        expect(next[1]).toBe(trail[1]);
        expect(cloudAgentPreviewRetargetShotList(
            [{ id: '0123456789abcdef', page: 'web/index.html' }],
            [{ text: index }],
            [{ id: 'fedcba9876543210', page: 'web/index.html' }],
        )).toEqual([{ id: 'fedcba9876543210', page: 'web/index.html' }]);
    });

    it('keeps a newer picture this history does not contain', () => {
        const newer = event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['web/index.html'],
            visual_preview: { id: 'fedcba9876543210', page: 'web/index.html' },
        });
        const older = event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['web/index.html'],
            visual_preview: { id: '0123456789abcdef', page: 'web/index.html' },
        });
        const trail = [{ kind: 'progress' as const, content: newer }];
        const shots = [{ id: 'fedcba9876543210', page: 'web/index.html' }];
        expect(cloudAgentPreviewRetargetTrailToBook(trail, [{ text: older }], [
            { id: '0123456789abcdef', page: 'web/index.html' },
        ])).toBe(trail);
        expect(cloudAgentPreviewRetargetShotList(shots, [{ text: older }], [
            { id: '0123456789abcdef', page: 'web/index.html' },
        ])).toBe(shots);
    });

    it('keeps a picture that has already aged out of the history tail', () => {
        const aged = event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['web/index.html'],
            visual_preview: { id: '0123456789abcdef', page: 'web/index.html' },
        });
        const trail = [{ kind: 'progress' as const, content: aged }];
        const history = [{ text: event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
        }) }];
        expect(cloudAgentPreviewRetargetTrailToBook(trail, history, [
            { id: 'fedcba9876543210', page: 'web/index.html' },
        ])).toBe(trail);
    });

    it('lets the live shot list replace an older picture still in the progress parts', () => {
        const folded = cloudAgentPreviewSnapshot(cloudAgentPreviewPartsFromSession({
            live: {
                parts: [{ kind: 'progress', text: event({
                    event: 'tool_finished',
                    detail: 'write_file',
                    outcome: 'success',
                    files: ['web/index.html'],
                    visual_preview: { id: '0123456789abcdef', page: 'web/index.html' },
                }) }],
                visualPreviews: [{ id: 'fedcba9876543210', page: 'web/index.html' }],
            },
        }));
        expect(folded.shots).toEqual([{ id: 'fedcba9876543210', page: 'web/index.html' }]);
    });

    it('keeps the booked picture when the next round still carries the old line', () => {
        const folded = cloudAgentPreviewSnapshot(cloudAgentPreviewPartsFromSession({
            messages: [{
                codingTimeline: [{ kind: 'progress', content: event({
                    event: 'tool_finished',
                    detail: 'write_file',
                    outcome: 'success',
                    files: ['web/index.html'],
                    added: 2,
                    removed: 0,
                    visual_preview: { id: 'fedcba9876543210', page: 'web/index.html' },
                }) }],
            }],
            live: {
                parts: [{ kind: 'progress', text: event({
                    event: 'tool_finished',
                    detail: 'write_file',
                    outcome: 'success',
                    files: ['web/app.css'],
                    added: 4,
                    removed: 1,
                    visual_preview: { id: '0123456789abcdef', page: 'web/index.html' },
                }) }],
            },
        }));
        expect(folded.shots).toEqual([{ id: 'fedcba9876543210', page: 'web/index.html' }]);
        expect(folded.changes).toEqual([
            expect.objectContaining({ path: 'web/index.html', added: 2, removed: 0 }),
            expect.objectContaining({ path: 'web/app.css', added: 4, removed: 1 }),
        ]);
    });

    it('keeps a live part picture when nothing else names that page', () => {
        const folded = cloudAgentPreviewSnapshot(cloudAgentPreviewPartsFromSession({
            live: {
                parts: [{ kind: 'progress', text: event({
                    event: 'tool_finished',
                    detail: 'write_file',
                    outcome: 'success',
                    files: ['web/app.css'],
                    added: 4,
                    removed: 1,
                    visual_preview: { id: '0123456789abcdef', page: 'web/index.html' },
                }) }],
            },
        }));
        expect(folded.shots).toEqual([{ id: '0123456789abcdef', page: 'web/index.html' }]);
        expect(folded.changes).toEqual([
            expect.objectContaining({ path: 'web/app.css', added: 4, removed: 1 }),
        ]);
    });
});

describe('cloudAgentVisualPreviewRetries', () => {
    it('retries a transport failure once and not a rejected picture', () => {
        expect(cloudAgentVisualPreviewRetries(new Error('down'))).toBe(true);
        expect(cloudAgentVisualPreviewRetries('')).toBe(true);
        expect(cloudAgentVisualPreviewRetries(new Error('没有找到这张预览图'))).toBe(false);
        expect(cloudAgentVisualPreviewRetries(new Error('预览图无效'))).toBe(false);
    });
});

describe('cloudAgentPreviewCodeFile', () => {
    const base = {
        projectPath: 'cloud-agent:inst-1',
        path: 'src/snake.cpp',
        content: 'int main(){}\n',
        language: 'cpp',
        updatedAt: 10,
    };

    it('treats a created flag as a new file and does not attach a baseline', () => {
        const file = cloudAgentPreviewCodeFile({ ...base, created: true, original: 'old', added: 12, removed: 0 });
        expect(file.opType).toBe('create');
        expect(file.original).toBeUndefined();
        expect(file.forceOpen).toBe(true);
        expect(file.projectPath).toBe('cloud-agent:inst-1');
        expect(file.fileName).toBe('snake.cpp');
    });

    it('diffs a modify against the returned baseline', () => {
        const file = cloudAgentPreviewCodeFile({ ...base, created: false, original: 'before\n', added: 3, removed: 1 });
        expect(file.opType).toBe('modify');
        expect(file.original).toBe('before\n');
    });

    it('treats a pure insertion with no baseline as a create', () => {
        const file = cloudAgentPreviewCodeFile({ ...base, created: false, added: 4, removed: 0 });
        expect(file.opType).toBe('create');
        expect(file.original).toBeUndefined();
    });

    it('shows a removal with no baseline as a modify and does not invent a diff', () => {
        const file = cloudAgentPreviewCodeFile({ ...base, created: false, added: 1, removed: 2 });
        expect(file.opType).toBe('modify');
        expect(file.original).toBeUndefined();
    });
});

describe('cloudAgentTurnFileChanges', () => {
    const write = (path: string, added: number, removed: number) => event({
        event: 'tool_finished',
        detail: 'write_file',
        outcome: 'success',
        files: [path],
        added,
        removed,
        file_changes: [{ path, added, removed }],
    });

    it('uses the transcript timeline and does not add the same live write again', () => {
        const snake = write('src/snake.cpp', 3, 1);
        const files = cloudAgentTurnFileChanges({
            messages: [{ codingTimeline: [{ kind: 'progress', content: snake }] }],
            live: { parts: [{ kind: 'progress', text: snake }, { kind: 'progress', text: write('src/board.cpp', 4, 0) }] },
        });
        expect(files).toEqual([expect.objectContaining({ path: 'src/snake.cpp', added: 3, removed: 1 })]);
    });

    it('uses the live round when the transcript has no timeline yet', () => {
        const files = cloudAgentTurnFileChanges({
            messages: [{ content: '写好了' }],
            live: { parts: [{ kind: 'progress', text: write('src/snake.cpp', 3, 1) }] },
        });
        expect(files.map(file => file.path)).toEqual(['src/snake.cpp']);
    });
});
