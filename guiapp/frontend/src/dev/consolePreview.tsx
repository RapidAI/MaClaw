// Dev-only preview of the remote-session console. Never loaded by the product
// build; open `console-preview.html` via vite dev. Mirrors email-preview's
// ?theme=dark|light switch — the theme attribute goes on the document element
// (companion-window convention) since there is no #App shell here.

import { createRoot } from 'react-dom/client';
import '../App.css';
import { RemoteSessionConsole } from '../components/remote/RemoteSessionConsole';

const themeParam = new URLSearchParams(window.location.search).get('theme') === 'dark' ? 'dark' : 'light';
const interactive = new URLSearchParams(window.location.search).get('interactive') === '1';
document.documentElement.setAttribute('data-ai-theme', themeParam);
// The dark scheme variables bind on [data-ai-theme='dark'] roots — the
// document element is one of the theme roots the :is() block covers.

// Minimal Wails shims so preview clicks (fullscreen toggle, sends, Esc/Ctrl+C)
// resolve instead of throwing on the missing window.go global (appPreview
// precedent; the console only needs name-shaped promise results).
const noopProxy = new Proxy({}, {
    get: () => (..._args: unknown[]) => Promise.resolve(undefined),
});
const globalWindow = window as unknown as Record<string, unknown>;
globalWindow['go'] = { main: { App: noopProxy } };
globalWindow['runtime'] = new Proxy({}, {
    get: (_t, prop: string) => {
        if (prop === 'EventsOn' || prop === 'EventsOnMultiple') {
            return (_name: string, _cb: (data: unknown) => void) => () => {};
        }
        return () => undefined;
    },
});

const SESSION_LINES = [
    "Use 'blkid' to print the universally unique identifier for a",
    'device; this may be used with UUID= as a more robust way to name devices',
    'that works even if disks are added and removed. See fstab(5).',
    '#',
    '<file system> <mount point> <type> <options> <dump> <pass>',
    '',
    '/ was on /dev/ubuntu-vg/ubuntu-lv during curtin installation',
    '/dev/disk/by-id/dm-uuid-LVM-cwF4K3jBg6n5xaKHBiY1f2pSFsT6NORpyd2YNDTzTi1E0MZyp4k5MaqYouxQ2UMP / ext4 defaults 0 1',
    '/boot was on /dev/sda2 during curtin installation',
    '/dev/disk/by-uuid/99a49568-07e2-4bb3-9055-b6237790f8d7 /boot ext4 defaults 0 1',
    '',
    '=== mount (sda-related) ===',
    '/dev/sda2 on /boot type ext4 (rw,relatime)',
    '=== df -h ===',
    'Filesystem      Size  Used Avail Use% Mounted on',
    'tmpfs           1.6G  2.1M  1.6G   1% /run',
    '/dev/sda2       3.8G  2.9G  712M  81% /boot',
    '',
    'znssoft@desktopd:~$ echo done',
];

const session = {
    id: 'sess-preview',
    tool: 'ssh',
    title: 'ssh inventory probe',
    project_path: '',
    status: 'running',
    execution_mode: 'pty',
    preview: { preview_lines: SESSION_LINES },
    raw_output_lines: SESSION_LINES,
    events: [],
    output_images: [],
} as unknown as Parameters<typeof RemoteSessionConsole>[0]['session'];

function ConsolePreview() {
    return (
        <RemoteSessionConsole
            session={session}
            remoteInputDrafts={{}}
            setRemoteInputDrafts={() => {}}
            killRemoteSession={async () => {}}
            refreshSessionsOnly={async () => {}}
            onClose={() => {}}
            readOnly={!interactive}
        />
    );
}

createRoot(document.getElementById('root')!).render(<ConsolePreview />);
