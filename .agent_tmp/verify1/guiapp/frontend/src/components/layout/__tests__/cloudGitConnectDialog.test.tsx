// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { CloudGitConnectDialog } from '../CloudGitConnectDialog';
import { OPEN_SETTINGS_EVENT } from '../../../utils/settingsNavigation';

function setBindings(bindings: Record<string, (...args: never[]) => Promise<unknown>>) {
    (window as unknown as { go?: unknown }).go = { main: { App: bindings } };
}

describe('CloudGitConnectDialog', () => {
    afterEach(() => {
        cleanup();
        delete (window as unknown as { go?: unknown }).go;
    });

    it('uses the connected GitHub account automatically and connects the selected repository without a UI token round-trip', async () => {
        const connect = vi.fn(async (_id?: string, _opts?: any) => ({ connected: true, repo: 'acme/app' }));
        const listRepos = vi.fn(async (service?: string) => service === 'github' ? [
            { name: 'acme/app', description: 'Application', private: true, default_branch: 'main', updated_at: new Date(Date.now() - 26 * 3600 * 1000).toISOString() },
            { name: 'octo/lib', description: 'Library', private: false, default_branch: 'main' },
        ] : []);
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({
                connected: true,
                login: 'ada',
                name: 'Ada Lovelace',
                email: '42+ada@users.noreply.github.com',
                repo_scope: true,
            })),
            CloudAgentGitRepositories: listRepos,
            ConnectCloudAgentGit: connect,
        });

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);

        expect(await screen.findByText('@ada')).toBeTruthy();
        expect(screen.queryByText('用 GitHub 账号')).toBeNull();
        const repoRow = await screen.findByText('acme/app');
        expect(screen.getByText('1 天前更新')).toBeTruthy();
        fireEvent.click(repoRow);
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('acme/app');
        fireEvent.click(screen.getByText('连接'));

        await waitFor(() => expect(connect).toHaveBeenCalledTimes(1));
        expect(connect.mock.calls[0][0]).toBe('cag_1');
        expect(connect.mock.calls[0][1]).toMatchObject({
            service: 'github',
            origin: 'https://github.com',
            repo: 'acme/app',
            author_name: 'Ada Lovelace',
            author_email: '42+ada@users.noreply.github.com',
            source: 'account',
        });
        expect(connect.mock.calls[0][1].token).toBe('');
        expect(listRepos).toHaveBeenCalledWith('github');
    });

    it('keeps the dialog open while a bind is in flight', async () => {
        let finishBind!: (value: unknown) => void;
        const connect = vi.fn(() => new Promise((resolve) => { finishBind = resolve; }));
        const onClose = vi.fn();
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({
                connected: true, login: 'ada', name: 'Ada', email: 'ada@example.com', repo_scope: true,
            })),
            CloudAgentGitRepositories: vi.fn(async () => [{ name: 'acme/app' }]),
            ConnectCloudAgentGit: connect,
        });

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={onClose} />);
        fireEvent.click(await screen.findByText('acme/app'));
        fireEvent.click(screen.getByText('连接'));
        await waitFor(() => expect(connect).toHaveBeenCalledTimes(1));

        fireEvent.keyDown(window, { key: 'Escape' });
        fireEvent.click(screen.getByRole('button', { name: '关闭' }));
        expect(onClose).not.toHaveBeenCalled();
        expect(screen.getByRole('dialog')).toBeTruthy();

        await act(async () => { finishBind({ connected: true, repo: 'acme/app' }); });
        await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1));
    });

    it('connects a task through the task-specific bindings without touching cloud state', async () => {
        const getTaskGit = vi.fn(async () => ({ connected: false }));
        const connectTaskGit = vi.fn(async (_path?: string, _opts?: any) => ({
            connected: true,
            service: 'github',
            origin: 'https://github.com',
            repo: 'acme/task-app',
        }));
        const connectCloudGit = vi.fn(async () => ({ connected: true }));
        const onConnected = vi.fn();
        const onClose = vi.fn();
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({
                connected: true,
                login: 'ada',
                name: 'Ada',
                email: 'ada@example.com',
                repo_scope: true,
            })),
            CloudAgentGitRepositories: vi.fn(async () => [{ name: 'acme/task-app', description: 'Task app' }]),
            GetTaskGit: getTaskGit,
            ConnectTaskGit: connectTaskGit,
            ConnectCloudAgentGit: connectCloudGit,
        });

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={onClose} onConnected={onConnected} />);

        const repoRow = await screen.findByText('acme/task-app');
        fireEvent.click(repoRow);
        fireEvent.click(screen.getByText('连接'));

        await waitFor(() => expect(connectTaskGit).toHaveBeenCalledTimes(1));
        expect(getTaskGit).toHaveBeenCalledWith('D:/work/task');
        expect(connectTaskGit.mock.calls[0][0]).toBe('D:/work/task');
        expect(connectTaskGit.mock.calls[0][1]).toMatchObject({ service: 'github', repo: 'acme/task-app', source: 'account' });
        expect(connectCloudGit).not.toHaveBeenCalled();
        expect(onConnected).toHaveBeenCalledWith('acme/task-app', expect.objectContaining({ connected: true, repo: 'acme/task-app' }));
        expect(onClose).toHaveBeenCalledTimes(1);
        expect(screen.getByText(/凭据不会保存到任务元数据中/)).toBeTruthy();
        expect(screen.getByText(/用于读取仓库列表/)).toBeTruthy();
        expect(screen.queryByText(/复用该账号授权/)).toBeNull();
    });

    it('round-trips the branch of an existing task repository binding', async () => {
        const connectTaskGit = vi.fn(async (_path?: string, _opts?: any) => ({
            connected: true, service: 'github', origin: 'https://github.com', repo: 'acme/task-app', ref: 'feature/task-repo',
        }));
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: true, login: 'ada', repo_scope: true })),
            CloudAgentGitRepositories: vi.fn(async () => [{ name: 'acme/task-app' }]),
            GetTaskGit: vi.fn(async () => ({ connected: true, service: 'github', origin: 'https://github.com', repo: 'acme/task-app', ref: 'feature/task-repo' })),
            ConnectTaskGit: connectTaskGit,
        });

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);
        expect((await screen.findByLabelText('仓库') as HTMLInputElement).value).toBe('acme/task-app');
        fireEvent.click(screen.getByText('连接'));
        await waitFor(() => expect(connectTaskGit).toHaveBeenCalledTimes(1));
        expect(connectTaskGit.mock.calls[0][1]).toMatchObject({ repo: 'acme/task-app', ref: 'feature/task-repo' });
    });

    it('prefills an existing GitLab task binding without requiring a connected account', async () => {
        const connectTaskGit = vi.fn(async (_path?: string, _opts?: any) => ({
            connected: true,
            service: 'gitlab',
            origin: 'https://gitlab.example.test',
            repo: 'group/sub/task-app',
            ref: 'feature/task-repo',
        }));
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitLabAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitRepositories: vi.fn(async () => []),
            GetTaskGit: vi.fn(async () => ({
                connected: true,
                service: 'gitlab',
                origin: 'https://gitlab.example.test',
                repo: 'group/sub/task-app',
                ref: 'feature/task-repo',
            })),
            ConnectTaskGit: connectTaskGit,
        });

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);

        await waitFor(() => expect(screen.getByRole('button', { name: 'GitLab' }).getAttribute('aria-pressed')).toBe('true'));
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('group/sub/task-app');
        fireEvent.click(screen.getByText('连接'));
        await waitFor(() => expect(connectTaskGit).toHaveBeenCalledTimes(1));
        expect(connectTaskGit.mock.calls[0][1]).toMatchObject({
            service: 'gitlab',
            origin: 'https://gitlab.example.test',
            repo: 'group/sub/task-app',
            ref: 'feature/task-repo',
        });
    });

    it('saves a repository subdirectory and keeps a self-hosted GitLab origin', async () => {
        const connectTaskGit = vi.fn(async (_path?: string, _opts?: any) => ({
            connected: true,
            service: 'gitlab',
            origin: 'https://git.example.corp',
            repo: 'znsoftm/test',
            dir: 'pkg/bar',
        }));
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: true, login: 'ada', repo_scope: true })),
            CloudAgentGitLabAccount: vi.fn(async () => ({ connected: true, login: 'ada', name: 'Ada', email: 'ada@example.com', repo_scope: true, origin: 'https://gitlab.com' })),
            CloudAgentGitRepositories: vi.fn(async () => [{ name: 'znsoftm/test' }]),
            GetTaskGit: vi.fn(() => new Promise(() => {})),
            ConnectTaskGit: connectTaskGit,
        });

        render(<CloudGitConnectDialog
            lang="zh"
            projectPath="D:/work/task"
            initialView={{ connected: true, service: 'gitlab', origin: 'https://git.example.corp', repo: 'znsoftm/test', dir: 'modules/foo' }}
            onClose={() => {}}
        />);

        expect(screen.getByRole('button', { name: 'GitLab' }).getAttribute('aria-pressed')).toBe('true');
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('znsoftm/test');
        const dir = screen.getByLabelText('子目录') as HTMLInputElement;
        expect(dir.value).toBe('modules/foo');
        fireEvent.click(screen.getByText('服务器设置'));
        await waitFor(() => expect((screen.getByRole('button', { name: '连接' }) as HTMLButtonElement).disabled).toBe(false));
        expect((screen.getByLabelText('服务地址') as HTMLInputElement).value).toBe('https://git.example.corp');
        fireEvent.change(dir, { target: { value: 'pkg/bar' } });
        fireEvent.click(screen.getByRole('button', { name: '连接' }));
        await waitFor(() => expect(connectTaskGit).toHaveBeenCalledTimes(1));
        expect(connectTaskGit.mock.calls[0][1]).toMatchObject({
            service: 'gitlab',
            origin: 'https://git.example.corp',
            repo: 'znsoftm/test',
            dir: 'pkg/bar',
        });
        expect(String(connectTaskGit.mock.calls[0][1].origin)).not.toContain('github.com');
    });

    it('keeps a typed subdirectory when an unbound task opens on GitLab', async () => {
        let resolveTask: (value: Record<string, unknown>) => void = () => undefined;
        const taskPromise = new Promise<Record<string, unknown>>((resolve) => { resolveTask = resolve; });
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitLabAccount: vi.fn(async () => ({ connected: true, login: 'tux', repo_scope: true })),
            CloudAgentGitRepositories: vi.fn(async () => []),
            GetTaskGit: vi.fn(() => taskPromise),
            ConnectTaskGit: vi.fn(async () => ({ connected: true })),
        });

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);
        fireEvent.change(screen.getByLabelText('子目录'), { target: { value: 'modules/foo' } });
        await act(async () => {
            resolveTask({ connected: false });
            await taskPromise;
        });

        await waitFor(() => expect(screen.getByRole('button', { name: 'GitLab' }).getAttribute('aria-pressed')).toBe('true'));
        expect((screen.getByLabelText('子目录') as HTMLInputElement).value).toBe('modules/foo');
    });

    it('keeps a typed subdirectory when the first repository is chosen after opening on GitLab', async () => {
        let resolveTask: (value: Record<string, unknown>) => void = () => undefined;
        const taskPromise = new Promise<Record<string, unknown>>((resolve) => { resolveTask = resolve; });
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitLabAccount: vi.fn(async () => ({
                connected: true, login: 'tux', name: 'Tux', email: 'tux@example.com', repo_scope: true,
            })),
            CloudAgentGitRepositories: vi.fn(async (service?: string) => (service === 'gitlab' ? [{ name: 'group/app' }] : [])),
            GetTaskGit: vi.fn(() => taskPromise),
            ConnectTaskGit: vi.fn(async () => ({ connected: true })),
        });

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);
        fireEvent.change(screen.getByLabelText('子目录'), { target: { value: 'modules/foo' } });
        await act(async () => {
            resolveTask({ connected: false });
            await taskPromise;
        });
        await waitFor(() => expect(screen.getByRole('button', { name: 'GitLab' }).getAttribute('aria-pressed')).toBe('true'));
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('');

        fireEvent.click(await screen.findByRole('option', { name: /group\/app/ }));
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('group/app');
        expect((screen.getByLabelText('子目录') as HTMLInputElement).value).toBe('modules/foo');

        fireEvent.change(screen.getByLabelText('仓库'), { target: { value: 'group/other' } });
        expect((screen.getByLabelText('子目录') as HTMLInputElement).value).toBe('');
    });

    it('keeps a typed subdirectory when the saved repository arrives later', async () => {
        let resolveTask: (value: Record<string, unknown>) => void = () => undefined;
        const taskPromise = new Promise<Record<string, unknown>>((resolve) => { resolveTask = resolve; });
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({
                connected: true, login: 'ada', name: 'Ada', email: 'ada@example.com', repo_scope: true,
            })),
            CloudAgentGitLabAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitRepositories: vi.fn(async () => [{ name: 'group/app' }]),
            GetTaskGit: vi.fn(() => taskPromise),
            ConnectTaskGit: vi.fn(async () => ({ connected: true })),
        });

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);
        const dir = screen.getByLabelText('子目录') as HTMLInputElement;
        fireEvent.change(dir, { target: { value: 'modules/foo' } });
        fireEvent.change(dir, { target: { value: '' } });
        await act(async () => {
            resolveTask({
                connected: true,
                service: 'github',
                origin: 'https://github.com',
                repo: 'group/app',
                ref: 'main',
                dir: 'services/api',
            });
            await taskPromise;
        });

        await waitFor(() => expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('group/app'));
        expect((screen.getByLabelText('子目录') as HTMLInputElement).value).toBe('');
    });

    it('applies the saved repository without replacing a subdirectory typed first', async () => {
        let resolveTask: (value: Record<string, unknown>) => void = () => undefined;
        const taskPromise = new Promise<Record<string, unknown>>((resolve) => { resolveTask = resolve; });
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({
                connected: true, login: 'ada', name: 'Ada', email: 'ada@example.com', repo_scope: true,
            })),
            CloudAgentGitLabAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitRepositories: vi.fn(async () => [{ name: 'group/app' }]),
            GetTaskGit: vi.fn(() => taskPromise),
            ConnectTaskGit: vi.fn(async () => ({ connected: true })),
        });

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);
        fireEvent.change(screen.getByLabelText('子目录'), { target: { value: 'modules/foo' } });
        await act(async () => {
            resolveTask({
                connected: true,
                service: 'github',
                origin: 'https://github.com',
                repo: 'group/app',
                ref: 'main',
                dir: 'services/api',
            });
            await taskPromise;
        });

        await waitFor(() => expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('group/app'));
        expect((screen.getByLabelText('子目录') as HTMLInputElement).value).toBe('modules/foo');
    });

    it('clears the subdirectory only when a different repository is chosen', async () => {
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitLabAccount: vi.fn(async () => ({
                connected: true, login: 'tux', name: 'Tux', email: 'tux@example.com', repo_scope: true, origin: 'https://gitlab.com',
            })),
            CloudAgentGitRepositories: vi.fn(async (service?: string) => (service === 'gitlab' ? [
                { name: 'znsoftm/test' },
                { name: 'other/app' },
            ] : [])),
            GetTaskGit: vi.fn(() => new Promise(() => {})),
            ConnectTaskGit: vi.fn(async () => ({ connected: true })),
        });

        render(<CloudGitConnectDialog
            lang="zh"
            projectPath="D:/work/task"
            initialView={{ connected: true, service: 'gitlab', origin: 'https://gitlab.example.test', repo: 'znsoftm/test', dir: 'modules/foo', ref: 'main' }}
            onClose={() => {}}
        />);

        const dir = () => screen.getByLabelText('子目录') as HTMLInputElement;
        expect(dir().value).toBe('modules/foo');
        expect(dir().className).toBe('cgc-dir-input');
        fireEvent.click(await screen.findByRole('option', { name: /znsoftm\/test/ }));
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('znsoftm/test');
        expect(dir().value).toBe('modules/foo');

        fireEvent.focus(screen.getByLabelText('仓库'));
        fireEvent.click(await screen.findByRole('option', { name: /other\/app/ }));
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('other/app');
        expect(dir().value).toBe('');

        fireEvent.change(screen.getByLabelText('子目录'), { target: { value: 'pkg/bar' } });
        fireEvent.change(screen.getByLabelText('仓库'), { target: { value: 'other/app-renamed' } });
        expect(dir().value).toBe('');
    });

    it('does not let the subdirectory steal focus from the new-repository form', async () => {
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({
                connected: true, login: 'ada', name: 'Ada', email: 'ada@example.com', repo_scope: true,
            })),
            CloudAgentGitRepositories: vi.fn(async () => []),
            GitPlatformCreateCredentials: vi.fn(async () => [
                { id: '', kind: 'account', login: 'ada', name: 'Ada' },
            ]),
            GetTaskGit: vi.fn(async () => ({ connected: false })),
            ConnectTaskGit: vi.fn(async () => ({ connected: true })),
        });

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);
        expect(document.querySelectorAll('.cgc-repo-input')).toHaveLength(1);
        expect((screen.getByTestId('cloud-git-dir') as HTMLInputElement).className).toBe('cgc-dir-input');
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        expect(await screen.findByTestId('cloud-git-create-name')).toBeTruthy();
        expect(document.querySelector('.cgc-repo-input')).toBeNull();
        expect((screen.getByTestId('cloud-git-dir') as HTMLInputElement).className).toBe('cgc-dir-input');
    });

    it('keeps an existing task binding when only another provider account is connected', async () => {
        let resolveTask: (value: Record<string, unknown>) => void = () => undefined;
        const taskPromise = new Promise<Record<string, unknown>>((resolve) => { resolveTask = resolve; });
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitLabAccount: vi.fn(async () => ({ connected: true, login: 'tux', repo_scope: true })),
            CloudAgentGitRepositories: vi.fn(async () => []),
            GetTaskGit: vi.fn(() => taskPromise),
            ConnectTaskGit: vi.fn(async () => ({ connected: true })),
        });

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);
        await new Promise((resolve) => setTimeout(resolve, 20));
        await act(async () => {
            resolveTask({
                connected: true,
                service: 'github',
                origin: 'https://github.com',
                repo: 'acme/task-app',
                ref: 'main',
            });
            await taskPromise;
        });

        await waitFor(() => expect(screen.getByRole('button', { name: 'GitHub' }).getAttribute('aria-pressed')).toBe('true'));
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('acme/task-app');
    });

    it('opens an unbound task on GitLab when only GitLab is connected', async () => {
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitLabAccount: vi.fn(async () => ({ connected: true, login: 'tux', repo_scope: true })),
            CloudAgentGitRepositories: vi.fn(async () => []),
            GetTaskGit: vi.fn(async () => ({ connected: false })),
            ConnectTaskGit: vi.fn(async () => ({ connected: true })),
        });

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);

        await waitFor(() => expect(screen.getByRole('button', { name: 'GitLab' }).getAttribute('aria-pressed')).toBe('true'));
    });

    it('does not let a delayed task prefill undo a manual provider and repository edit', async () => {
        let resolveTask: (value: Record<string, unknown>) => void = () => undefined;
        const taskPromise = new Promise<Record<string, unknown>>((resolve) => { resolveTask = resolve; });
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: true, login: 'ada', repo_scope: true })),
            CloudAgentGitLabAccount: vi.fn(async () => ({ connected: true, login: 'tux', repo_scope: true })),
            CloudAgentGitRepositories: vi.fn(async () => []),
            GetTaskGit: vi.fn(() => taskPromise),
            ConnectTaskGit: vi.fn(async () => ({ connected: true })),
        });

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);
        fireEvent.click(screen.getByText('GitLab'));
        fireEvent.change(screen.getByLabelText('仓库'), { target: { value: 'group/new-app' } });
        await act(async () => {
            resolveTask({ connected: true, service: 'github', origin: 'https://github.com', repo: 'acme/old-app', ref: 'main' });
            await taskPromise;
        });

        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('group/new-app');
        expect(screen.getByRole('button', { name: 'GitLab' }).getAttribute('aria-pressed')).toBe('true');
    });

    it('ignores an in-flight connection after the dialog switches tasks', async () => {
        let resolveConnect: (value: Record<string, unknown>) => void = () => undefined;
        const connectPromise = new Promise<Record<string, unknown>>((resolve) => { resolveConnect = resolve; });
        const connectTaskGit = vi.fn(() => connectPromise);
        const onConnected = vi.fn();
        const onClose = vi.fn();
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: true, login: 'ada', repo_scope: true })),
            CloudAgentGitRepositories: vi.fn(async () => [{ name: 'acme/app' }]),
            GetTaskGit: vi.fn(async () => ({ connected: false })),
            ConnectTaskGit: connectTaskGit,
        });

        const { rerender } = render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task-a" onClose={onClose} onConnected={onConnected} />);
        fireEvent.click(await screen.findByText('acme/app'));
        fireEvent.click(screen.getByText('连接'));
        await waitFor(() => expect(connectTaskGit).toHaveBeenCalledWith('D:/work/task-a', expect.anything()));

        rerender(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task-b" onClose={onClose} onConnected={onConnected} />);
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('');
        await act(async () => {
            resolveConnect({ connected: true, service: 'github', repo: 'acme/app' });
            await connectPromise;
        });

        expect(onConnected).not.toHaveBeenCalled();
        expect(onClose).not.toHaveBeenCalled();
        expect(screen.getByTestId('cloud-git-connect')).toBeTruthy();
    });

    it('associates a task repository manually without asking for Git credentials', async () => {
        const connectTaskGit = vi.fn(async (_path?: string, _opts?: any) => ({
            connected: true,
            service: 'github',
            origin: 'https://github.com',
            repo: 'acme/manual-app',
        }));
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitRepositories: vi.fn(async () => []),
            GetTaskGit: vi.fn(async () => ({ connected: false })),
            ConnectTaskGit: connectTaskGit,
        });

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);
        fireEvent.click(await screen.findByText('服务器设置'));
        fireEvent.change(screen.getByLabelText('仓库'), { target: { value: 'acme/manual-app' } });
        expect(screen.queryByLabelText('访问令牌')).toBeNull();
        expect(screen.queryByLabelText('提交作者')).toBeNull();
        expect(screen.queryByLabelText('提交邮箱')).toBeNull();
        fireEvent.click(screen.getByText('连接'));

        await waitFor(() => expect(connectTaskGit).toHaveBeenCalledTimes(1));
        expect(connectTaskGit.mock.calls[0][1]).toMatchObject({ repo: 'acme/manual-app', token: '' });
    });

    it('filters the repository list as the user types', async () => {
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({
                connected: true,
                login: 'ada',
                name: 'Ada',
                email: 'ada@example.com',
                repo_scope: true,
            })),
            CloudAgentGitRepositories: vi.fn(async () => [
                { name: 'acme/app', description: 'Application' },
                { name: 'octo/lib', description: 'Library' },
            ]),
            ConnectCloudAgentGit: vi.fn(async () => ({ connected: true })),
        });

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        expect(await screen.findByText('acme/app')).toBeTruthy();
        fireEvent.change(screen.getByLabelText('仓库'), { target: { value: 'lib' } });
        await waitFor(() => expect(screen.queryByText('acme/app')).toBeNull());
        expect(screen.getByText('octo/lib')).toBeTruthy();

        fireEvent.click(screen.getByText('octo/lib'));
        fireEvent.click(screen.getByLabelText('仓库'));
        expect(screen.getByText('acme/app')).toBeTruthy();
        expect(screen.getByText('octo/lib')).toBeTruthy();
    });

    it('keeps a usable typed path when repository discovery fails', async () => {
        const connect = vi.fn(async (_id?: string, _opts?: any) => ({ connected: true, repo: 'acme/demo' }));
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({
                connected: true,
                login: 'ada',
                name: 'Ada',
                email: 'ada@example.com',
                repo_scope: true,
            })),
            CloudAgentGitRepositories: vi.fn(async () => {
                throw new Error('GitHub 仓库列表获取失败: HTTP 403: API rate limit exceeded');
            }),
            ConnectCloudAgentGit: connect,
        });

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        expect(await screen.findByText('无法自动读取仓库列表')).toBeTruthy();
        expect(screen.getByText(/API rate limit/)).toBeTruthy();
        fireEvent.change(screen.getByLabelText('仓库'), { target: { value: 'acme/demo' } });
        fireEvent.click(screen.getByText('连接'));
        await waitFor(() => expect(connect).toHaveBeenCalledTimes(1));
        expect(connect.mock.calls[0][1]).toMatchObject({ repo: 'acme/demo', source: 'account' });
    });

    it('falls back to the manual path when no settings account is connected', async () => {
        const connect = vi.fn(async (_id?: string, _opts?: any) => ({ connected: true, repo: 'acme/demo' }));
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitRepositories: vi.fn(async () => []),
            ConnectCloudAgentGit: connect,
        });

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        expect(await screen.findByText('未连接账号')).toBeTruthy();
        fireEvent.click(screen.getByText('手动令牌或服务器设置'));
        fireEvent.change(screen.getByLabelText('仓库'), { target: { value: 'acme/demo' } });
        fireEvent.change(screen.getByLabelText('提交作者'), { target: { value: 'Ada' } });
        fireEvent.change(screen.getByLabelText('提交邮箱'), { target: { value: 'ada@example.com' } });
        fireEvent.change(screen.getByLabelText('访问令牌'), { target: { value: 'manual-token' } });
        fireEvent.click(screen.getByText('连接'));

        await waitFor(() => expect(connect).toHaveBeenCalledTimes(1));
        expect(connect.mock.calls[0][1]).toMatchObject({
            repo: 'acme/demo',
            author_name: 'Ada',
            author_email: 'ada@example.com',
            token: 'manual-token',
        });
        expect(connect.mock.calls[0][1].source).toBeUndefined();
    });

    it('does not submit an incomplete form through the form submit path', async () => {
        const connect = vi.fn(async (_id?: string, _opts?: any) => ({ connected: true }));
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitRepositories: vi.fn(async () => []),
            ConnectCloudAgentGit: connect,
        });

        const { container } = render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        expect(await screen.findByText('未连接账号')).toBeTruthy();
        fireEvent.change(screen.getByLabelText('仓库'), { target: { value: 'acme/demo' } });
        const form = container.querySelector('form');
        expect(form).toBeTruthy();
        fireEvent.submit(form as HTMLFormElement);
        expect(connect).not.toHaveBeenCalled();
    });

    it('preserves a manual token entered while the account lookup is still pending', async () => {
        const connect = vi.fn(async (_id?: string, _opts?: any) => ({ connected: true, repo: 'acme/demo' }));
        let resolveAccount: (value: Record<string, unknown>) => void = () => undefined;
        const accountPromise = new Promise<Record<string, unknown>>((resolve) => {
            resolveAccount = resolve;
        });
        setBindings({
            CloudAgentGitHubAccount: vi.fn(() => accountPromise),
            CloudAgentGitRepositories: vi.fn(async () => []),
            ConnectCloudAgentGit: connect,
        });

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        fireEvent.click(screen.getByText('手动令牌或服务器设置'));
        fireEvent.change(screen.getByLabelText('访问令牌'), { target: { value: 'manual-token' } });
        resolveAccount({
            connected: true,
            login: 'ada',
            name: 'Ada',
            email: 'ada@example.com',
            repo_scope: true,
        });

        expect(await screen.findByText('@ada')).toBeTruthy();
        expect((screen.getByLabelText('访问令牌') as HTMLInputElement).value).toBe('manual-token');
        fireEvent.change(screen.getByLabelText('仓库'), { target: { value: 'acme/demo' } });
        fireEvent.click(screen.getByText('连接'));
        await waitFor(() => expect(connect).toHaveBeenCalledTimes(1));
        expect(connect.mock.calls[0][1]).toMatchObject({
            repo: 'acme/demo',
            author_name: 'Ada',
            author_email: 'ada@example.com',
            token: 'manual-token',
        });
        expect(connect.mock.calls[0][1].source).toBeUndefined();
    });

    it('reuses fetched repositories when switching between connected services', async () => {
        const listRepos = vi.fn(async (service?: string) => service === 'gitlab'
            ? [{ name: 'group/app', description: 'GitLab app' }]
            : [{ name: 'octo/app', description: 'GitHub app' }]);
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({
                connected: true, login: 'ada', name: 'Ada', email: 'ada@example.com', repo_scope: true,
            })),
            CloudAgentGitLabAccount: vi.fn(async () => ({
                connected: true, login: 'tux', name: 'Tux', email: 'tux@example.com', origin: 'https://gitlab.com', repo_scope: true,
            })),
            CloudAgentGitRepositories: listRepos,
            ConnectCloudAgentGit: vi.fn(async () => ({ connected: true })),
        });

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        expect(await screen.findByText('octo/app')).toBeTruthy();
        fireEvent.click(screen.getByText('GitLab'));
        expect(await screen.findByText('group/app')).toBeTruthy();
        fireEvent.click(screen.getByText('GitHub'));
        expect(await screen.findByText('octo/app')).toBeTruthy();
        expect(listRepos).toHaveBeenCalledTimes(2);
    });

    it('explains missing repository permission and still allows an explicit manual token fallback', async () => {
        const connect = vi.fn(async (_id?: string, _opts?: any) => ({ connected: true, repo: 'acme/demo' }));
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({
                connected: true,
                login: 'ada',
                name: 'Ada',
                email: 'ada@example.com',
                repo_scope: false,
                github_app_token: true,
            })),
            CloudAgentGitRepositories: vi.fn(async () => []),
            ConnectCloudAgentGit: connect,
        });

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        expect(await screen.findByText('账号权限不完整')).toBeTruthy();
        expect(screen.getByText(/GitHub App 令牌/)).toBeTruthy();
        fireEvent.change(screen.getByLabelText('仓库'), { target: { value: 'acme/demo' } });
        expect((screen.getByText('连接') as HTMLButtonElement).disabled).toBe(true);

        fireEvent.click(screen.getByText('手动令牌或服务器设置'));
        fireEvent.change(screen.getByLabelText('提交作者'), { target: { value: 'Ada' } });
        fireEvent.change(screen.getByLabelText('提交邮箱'), { target: { value: 'ada@example.com' } });
        fireEvent.change(screen.getByLabelText('访问令牌'), { target: { value: 'manual-token' } });
        fireEvent.click(screen.getByText('连接'));
        await waitFor(() => expect(connect).toHaveBeenCalledTimes(1));
        expect(connect.mock.calls[0][1]).toMatchObject({ repo: 'acme/demo', token: 'manual-token' });
        expect(connect.mock.calls[0][1].source).toBeUndefined();
    });

    it('retries repository discovery after a transient failure', async () => {
        let attempts = 0;
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({
                connected: true, login: 'ada', name: 'Ada', email: 'ada@example.com', repo_scope: true,
            })),
            CloudAgentGitRepositories: vi.fn(async () => {
                attempts += 1;
                if (attempts === 1) throw new Error('temporary network failure');
                return [{ name: 'acme/app', description: 'Application' }];
            }),
            ConnectCloudAgentGit: vi.fn(async () => ({ connected: true })),
        });

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        expect(await screen.findByText('无法自动读取仓库列表')).toBeTruthy();
        fireEvent.click(screen.getByText('重试'));
        expect(await screen.findByText('acme/app')).toBeTruthy();
        expect(attempts).toBe(2);
    });

    it('asks for missing account commit identity instead of submitting an incomplete account connect', async () => {
        const connect = vi.fn(async (_id?: string, _opts?: any) => ({ connected: true, repo: 'acme/demo' }));
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({
                connected: true, login: 'ada', name: 'Ada', email: '', repo_scope: true,
            })),
            CloudAgentGitRepositories: vi.fn(async () => []),
            ConnectCloudAgentGit: connect,
        });

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        expect(await screen.findByText('@ada')).toBeTruthy();
        expect(screen.getByLabelText('提交邮箱')).toBeTruthy();
        fireEvent.change(screen.getByLabelText('仓库'), { target: { value: 'acme/demo' } });
        expect((screen.getByText('连接') as HTMLButtonElement).disabled).toBe(true);
        fireEvent.change(screen.getByLabelText('提交邮箱'), { target: { value: 'ada@example.com' } });
        expect((screen.getByText('连接') as HTMLButtonElement).disabled).toBe(false);
        fireEvent.click(screen.getByText('连接'));
        await waitFor(() => expect(connect).toHaveBeenCalledTimes(1));
        expect(connect.mock.calls[0][1]).toMatchObject({
            repo: 'acme/demo',
            author_name: 'Ada',
            author_email: 'ada@example.com',
            source: 'account',
        });
    });

    it('deep-links to Settings when no account is connected', async () => {
        const onClose = vi.fn();
        const events: Array<{ tab?: string }> = [];
        const handler = (event: Event) => events.push((event as CustomEvent<{ tab?: string }>).detail);
        window.addEventListener(OPEN_SETTINGS_EVENT, handler);
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitRepositories: vi.fn(async () => []),
            ConnectCloudAgentGit: vi.fn(async () => ({ connected: true })),
        });

        try {
            render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={onClose} />);
            expect(await screen.findByText('未连接账号')).toBeTruthy();
            fireEvent.click(screen.getByText('去设置登录'));
            expect(events).toEqual([{ tab: 'github' }]);
            expect(onClose).toHaveBeenCalledTimes(1);
        } finally {
            window.removeEventListener(OPEN_SETTINGS_EVENT, handler);
        }
    });

    it('opens on GitLab when only GitLab is connected', async () => {
        const listRepos = vi.fn(async (service?: string) => service === 'gitlab'
            ? [{ name: 'group/app', description: 'GitLab app' }]
            : []);
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitLabAccount: vi.fn(async () => ({
                connected: true, login: 'tux', name: 'Tux', email: 'tux@example.com', origin: 'https://gitlab.com', repo_scope: true,
            })),
            CloudAgentGitRepositories: listRepos,
            ConnectCloudAgentGit: vi.fn(async () => ({ connected: true })),
        });

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        expect(await screen.findByText('@tux')).toBeTruthy();
        expect(await screen.findByText('group/app')).toBeTruthy();
        expect(listRepos).toHaveBeenCalledWith('gitlab');
    });

    it('clears a stale connect error when the repository input changes', async () => {
        const connect = vi.fn(async (_id?: string, _opts?: any) => { throw new Error('这个实例已经有一个代码库'); });
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({
                connected: true, login: 'ada', name: 'Ada', email: 'ada@example.com', repo_scope: true,
            })),
            CloudAgentGitRepositories: vi.fn(async () => [{ name: 'acme/app' }, { name: 'octo/lib' }]),
            ConnectCloudAgentGit: connect,
        });

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        fireEvent.click(await screen.findByText('acme/app'));
        fireEvent.click(screen.getByText('连接'));
        expect(await screen.findByRole('alert')).toBeTruthy();
        expect(screen.getByText(/这个实例已经有一个代码库/)).toBeTruthy();

        fireEvent.change(screen.getByLabelText('仓库'), { target: { value: 'octo/lib' } });
        expect(screen.queryByRole('alert')).toBeNull();
    });

    it('probe stands down when the user already switched service manually', async () => {
        let resolveGitHub: (value: Record<string, unknown>) => void = () => undefined;
        const githubPromise = new Promise<Record<string, unknown>>((resolve) => {
            resolveGitHub = resolve;
        });
        const listRepos = vi.fn(async (service?: string) => service === 'gitlab' ? [{ name: 'group/app' }] : []);
        setBindings({
            CloudAgentGitHubAccount: vi.fn(() => githubPromise),
            CloudAgentGitLabAccount: vi.fn(async () => ({
                connected: true, login: 'tux', name: 'Tux', email: 'tux@example.com', origin: 'https://gitlab.com', repo_scope: true,
            })),
            CloudAgentGitRepositories: listRepos,
            ConnectCloudAgentGit: vi.fn(async () => ({ connected: true })),
        });

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        // The mount probe is parked on the pending GitHub account read while
        // the user clicks over to GitLab and types a repository path.
        fireEvent.click(screen.getByText('GitLab'));
        expect(await screen.findByText('group/app')).toBeTruthy();
        fireEvent.change(screen.getByLabelText('仓库'), { target: { value: 'group/app' } });

        // Resolving GitHub as unusable NOW satisfies the probe's switch
        // condition; the serviceRef guard must stand down instead of
        // switchService wiping the typed repository path.
        resolveGitHub({ connected: false });
        await waitFor(() => expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('group/app'));
        expect(screen.getByText('@tux')).toBeTruthy();
        expect(listRepos).toHaveBeenCalledTimes(1);
        expect(listRepos).toHaveBeenCalledWith('gitlab');
    });

    it('prefills the instance bound repository and notes the existing binding', async () => {
        const connect = vi.fn(async (_id?: string, _opts?: any) => ({ connected: true, repo: 'acme/existing' }));
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({
                connected: true, login: 'ada', name: 'Ada', email: 'ada@example.com', repo_scope: true,
            })),
            CloudAgentGitRepositories: vi.fn(async () => [{ name: 'acme/existing' }, { name: 'acme/other' }]),
            GetCloudAgentGit: vi.fn(async () => ({ connected: true, service: 'github', repo: 'acme/existing' })),
            ConnectCloudAgentGit: connect,
        });

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        expect(await screen.findByText('@ada')).toBeTruthy();
        expect((await screen.findByTestId('cloud-git-bound-note')).textContent).toContain('该实例已绑定 acme/existing');
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('acme/existing');
        expect((screen.getByText('连接') as HTMLButtonElement).disabled).toBe(false);

        fireEvent.click(screen.getByText('连接'));
        await waitFor(() => expect(connect).toHaveBeenCalledTimes(1));
        expect(connect.mock.calls[0][1]).toMatchObject({ service: 'github', repo: 'acme/existing', source: 'account' });
    });

    it('switches to GitLab and fills the saved repository instead of leaving it on GitHub', async () => {
        const connect = vi.fn(async (_id?: string, _opts?: any) => ({ connected: true, service: 'gitlab', repo: 'group/app', origin: 'https://gitlab.example.com' }));
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({
                connected: true, login: 'ada', name: 'Ada', email: 'ada@example.com', repo_scope: true,
            })),
            CloudAgentGitLabAccount: vi.fn(async () => ({
                connected: true, login: 'tux', name: 'Tux', email: 'tux@example.com', origin: 'https://gitlab.com', repo_scope: true,
            })),
            CloudAgentGitRepositories: vi.fn(async () => [{ name: 'acme/app' }]),
            GetCloudAgentGit: vi.fn(async () => ({
                connected: true, service: 'gitlab', repo: 'group/app', origin: 'https://gitlab.example.com', ref: 'main',
            })),
            ConnectCloudAgentGit: connect,
        });

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        expect(await screen.findByText('@tux')).toBeTruthy();
        expect(screen.getByRole('button', { name: 'GitLab' }).getAttribute('aria-pressed')).toBe('true');
        expect((await screen.findByTestId('cloud-git-bound-note')).textContent).toContain('该实例已绑定 group/app');
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('group/app');

        fireEvent.click(screen.getByText('连接'));
        await waitFor(() => expect(connect).toHaveBeenCalledTimes(1));
        expect(connect.mock.calls[0][1]).toMatchObject({
            service: 'gitlab',
            origin: 'https://gitlab.example.com',
            repo: 'group/app',
            ref: 'main',
            source: 'account',
        });
    });

    it('keeps a saved GitLab repository when the GitLab-only probe runs afterwards', async () => {
        const connect = vi.fn(async (_id?: string, _opts?: any) => ({ connected: true, service: 'gitlab', repo: 'group/app' }));
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitLabAccount: vi.fn(async () => ({
                connected: true, login: 'tux', name: 'Tux', email: 'tux@example.com', origin: 'https://gitlab.com', repo_scope: true,
            })),
            CloudAgentGitRepositories: vi.fn(async () => []),
            GetCloudAgentGit: vi.fn(async () => ({
                connected: true, service: 'gitlab', repo: 'group/app', origin: 'https://gitlab.example.com',
            })),
            ConnectCloudAgentGit: connect,
        });

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        expect(await screen.findByText('@tux')).toBeTruthy();
        expect(screen.getByRole('button', { name: 'GitLab' }).getAttribute('aria-pressed')).toBe('true');
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('group/app');

        fireEvent.click(screen.getByText('连接'));
        await waitFor(() => expect(connect).toHaveBeenCalledTimes(1));
        expect(connect.mock.calls[0][1]).toMatchObject({
            service: 'gitlab',
            origin: 'https://gitlab.example.com',
            repo: 'group/app',
            source: 'account',
        });
    });

});

describe('CloudGitConnectDialog create-new mode', () => {
    afterEach(() => {
        cleanup();
        delete (window as unknown as { go?: unknown }).go;
    });

    function createBindings(overrides: Record<string, (...args: never[]) => Promise<unknown>> = {}) {
        return {
            CloudAgentGitHubAccount: vi.fn(async () => ({
                connected: true, login: 'ada', name: 'Ada', email: 'ada@example.com', repo_scope: true,
            })),
            CloudAgentGitRepositories: vi.fn(async () => []),
            GitPlatformCreateCredentials: vi.fn(async () => [
                { id: '', kind: 'account', login: 'ada', name: 'Ada' },
                { id: 'vcred_1', kind: 'credential', name: 'GH PAT', login: 'ada' },
            ]),
            GitPlatformNamespaces: vi.fn(async () => ({
                rows: [
                    { key: 'ada', label: 'ada', kind: 'personal' },
                    { key: 'acme', label: 'acme', kind: 'org' },
                ],
            })),
            GitPlatformRepoNameStatus: vi.fn(async (_service?: string, _cred?: string, _owner?: string, name?: string) => (
                name === 'taken' ? { available: false, reason: '该仓库已存在' } : { available: true, reason: '' }
            )),
            GitPlatformCreateRepo: vi.fn(async (_input?: any) => ({
                full_name: 'ada/fresh', clone_url: 'https://github.com/ada/fresh.git', default_branch: 'main', private: true,
            })),
            ConnectCloudAgentGit: vi.fn(async (_id?: string, _opts?: any) => ({ connected: true, repo: 'ada/fresh' })),
            GetCloudAgentGit: vi.fn(async () => ({ connected: false })),
            ...overrides,
        };
    }

    it('creates a repository in the personal namespace and binds it with the settings account', async () => {
        const bindings = createBindings();
        setBindings(bindings);

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        fireEvent.change(await screen.findByTestId('cloud-git-create-name'), { target: { value: 'fresh' } });

        // The availability suggestion names owner/name once the probe returns;
        // wait for the OK verdict specifically (the checking phase renders the
        // same test id).
        await waitFor(() => {
            const status = screen.getByTestId('cloud-git-create-status');
            expect(status.className).toContain('grc-availability--ok');
        }, { timeout: 3000 });
        expect(screen.getByTestId('cloud-git-create-status').textContent).toContain('ada/fresh');
        fireEvent.click(screen.getByTestId('cloud-git-create-submit'));

        await waitFor(() => expect(bindings.GitPlatformCreateRepo).toHaveBeenCalledTimes(1));
        expect(bindings.GitPlatformCreateRepo).toHaveBeenCalledWith(expect.objectContaining({
            service: 'github', credential_id: undefined, owner: 'ada', namespace_kind: 'personal', name: 'fresh', private: true,
        }));
        await waitFor(() => expect(bindings.ConnectCloudAgentGit).toHaveBeenCalledTimes(1));
        expect(bindings.ConnectCloudAgentGit.mock.calls[0][1]).toMatchObject({
            service: 'github', repo: 'ada/fresh', source: 'account', credential_id: undefined,
        });
        expect(screen.queryByLabelText('子目录')).toBeNull();
    });

    it('locks platform and close controls while repository creation is in flight', async () => {
        let finishCreate!: (value: unknown) => void;
        const bindings = createBindings({
            GitPlatformCreateRepo: vi.fn(() => new Promise((resolve) => { finishCreate = resolve; })),
        });
        const onClose = vi.fn();
        setBindings(bindings);

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={onClose} />);
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        fireEvent.change(await screen.findByTestId('cloud-git-create-name'), { target: { value: 'fresh' } });
        await waitFor(() => {
            expect(screen.getByTestId('cloud-git-create-status').className).toContain('grc-availability--ok');
        }, { timeout: 3000 });
        fireEvent.click(screen.getByTestId('cloud-git-create-submit'));
        await waitFor(() => expect(bindings.GitPlatformCreateRepo).toHaveBeenCalledTimes(1));

        for (const button of screen.getAllByRole('button', { name: 'GitLab' })) {
            expect((button as HTMLButtonElement).disabled).toBe(true);
        }
        expect((screen.getByRole('button', { name: '关闭' }) as HTMLButtonElement).disabled).toBe(true);
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(onClose).not.toHaveBeenCalled();

        await act(async () => {
            finishCreate({ full_name: 'ada/fresh', clone_url: 'https://github.com/ada/fresh.git', default_branch: 'main', private: true });
        });
        await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1));
        expect(bindings.ConnectCloudAgentGit).toHaveBeenCalledWith('cag_1', expect.objectContaining({ service: 'github', repo: 'ada/fresh' }));
    });

    it('binds with the picked credential (source=credential) when a stored credential is selected', async () => {
        const bindings = createBindings();
        setBindings(bindings);

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        const credentialSelect = await screen.findByTestId('cloud-git-create-credential') as HTMLSelectElement;
        fireEvent.change(credentialSelect, { target: { value: 'vcred_1' } });
        // A credential switch reloads namespaces before the name can be typed.
        await waitFor(() => expect(bindings.GitPlatformNamespaces).toHaveBeenLastCalledWith('github', 'vcred_1'));
        fireEvent.change(screen.getByTestId('cloud-git-create-name'), { target: { value: 'fresh' } });
        await waitFor(() => {
            const status = screen.getByTestId('cloud-git-create-status');
            expect(status.className).toContain('grc-availability--ok');
        }, { timeout: 3000 });
        fireEvent.click(screen.getByTestId('cloud-git-create-submit'));

        await waitFor(() => expect(bindings.GitPlatformCreateRepo).toHaveBeenCalledTimes(1));
        expect(bindings.GitPlatformCreateRepo).toHaveBeenCalledWith(expect.objectContaining({
            service: 'github', credential_id: 'vcred_1',
        }));
        await waitFor(() => expect(bindings.ConnectCloudAgentGit).toHaveBeenCalledTimes(1));
        expect(bindings.ConnectCloudAgentGit.mock.calls[0][1]).toMatchObject({
            repo: 'ada/fresh', source: 'credential', credential_id: 'vcred_1',
        });
    });

    it('blocks creation while the name is taken and shows the provider reason', async () => {
        const bindings = createBindings();
        setBindings(bindings);

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        fireEvent.change(await screen.findByTestId('cloud-git-create-name'), { target: { value: 'taken' } });

        await waitFor(() => {
            const status = screen.getByTestId('cloud-git-create-status');
            expect(status.className).toContain('grc-availability--bad');
        }, { timeout: 3000 });
        expect(screen.getByTestId('cloud-git-create-status').textContent).toContain('该仓库已存在');
        expect((screen.getByTestId('cloud-git-create-submit') as HTMLButtonElement).disabled).toBe(true);
        expect(bindings.GitPlatformCreateRepo).not.toHaveBeenCalled();
    });

    it('explains a failed permission probe instead of silently hiding creation', async () => {
        setBindings(createBindings({
            GitPlatformCreateCredentials: vi.fn(async () => { throw new Error('credential store unreadable'); }),
        }));

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        expect(await screen.findByTestId('cloud-git-create-error')).toBeTruthy();
        expect(screen.getByTestId('cloud-git-create-error').textContent).toContain('credential store unreadable');
        expect(screen.queryByTestId('cloud-git-create-toggle')).toBeNull();
        // The pick flow keeps working despite the failure.
        expect(await screen.findByText('@ada')).toBeTruthy();
    });

    it('does not switch service when the user already typed a repository path', async () => {
        // Only GitLab usable; the probe would normally switch — but the user
        // typed a path on GitHub within the probe window, and switching would
        // wipe their input.
        setBindings({
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitLabAccount: vi.fn(async () => ({ connected: true, login: 'ada', name: 'Ada', email: 'a@e.com', repo_scope: true })),
            CloudAgentGitRepositories: vi.fn(async (service?: string) => service === 'gitlab' ? [] : []),
            ConnectCloudAgentGit: vi.fn(async () => ({ connected: true })),
        });
        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        const repoInput = screen.getByLabelText('仓库');
        fireEvent.change(repoInput, { target: { value: 'typed/repo' } });
        await new Promise((resolve) => setTimeout(resolve, 30));
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('typed/repo');
    });

    it('keeps the credential reference when a create+bind fails and retries the bind from the pick list', async () => {
        const bindings = createBindings();
        bindings.ConnectCloudAgentGit = vi.fn(async (_id?: string, _opts?: any) => ({ connected: true, repo: 'ada/fresh' }))
            .mockRejectedValueOnce(new Error('hub unreachable'));
        setBindings(bindings);

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        // Create with the STORED credential so the retry must carry its
        // reference (a settings-account retry legitimately falls back to the
        // account source).
        fireEvent.change(await screen.findByTestId('cloud-git-create-credential'), { target: { value: 'vcred_1' } });
        await waitFor(() => expect((screen.getByTestId('cloud-git-create-namespace') as HTMLSelectElement).disabled).toBe(false));
        fireEvent.change(screen.getByTestId('cloud-git-create-name'), { target: { value: 'fresh' } });
        await waitFor(() => {
            const status = screen.getByTestId('cloud-git-create-status');
            expect(status.className).toContain('grc-availability--ok');
        }, { timeout: 3000 });
        fireEvent.click(screen.getByTestId('cloud-git-create-submit'));

        // The bind failure surfaces and the dialog falls back to the pick list
        // with the created repository prefilled.
        await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('hub unreachable'));
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('ada/fresh');
        await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('仓库')));

        // 连接 retries the BIND (not the creation) with the same credential
        // reference; the provider is never asked to create it again.
        expect(bindings.GitPlatformCreateRepo).toHaveBeenCalledTimes(1);
        fireEvent.click(screen.getByText('连接'));
        await waitFor(() => expect(bindings.ConnectCloudAgentGit).toHaveBeenCalledTimes(2));
        expect(bindings.ConnectCloudAgentGit.mock.calls[1][1]).toMatchObject({
            repo: 'ada/fresh', source: 'credential', credential_id: 'vcred_1',
        });
        expect(bindings.GitPlatformCreateRepo).toHaveBeenCalledTimes(1);
    });

    it('keeps the create credential when the same repository row is chosen again', async () => {
        const bindings = createBindings({
            CloudAgentGitRepositories: vi.fn(async () => [{ name: 'ada/fresh', private: true, default_branch: 'main' }]),
        });
        bindings.ConnectCloudAgentGit = vi.fn(async (_id?: string, _opts?: any) => ({ connected: true, repo: 'ada/fresh' }))
            .mockRejectedValueOnce(new Error('hub unreachable'));
        setBindings(bindings);

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        fireEvent.change(await screen.findByTestId('cloud-git-create-credential'), { target: { value: 'vcred_1' } });
        await waitFor(() => expect((screen.getByTestId('cloud-git-create-namespace') as HTMLSelectElement).disabled).toBe(false));
        fireEvent.change(screen.getByTestId('cloud-git-create-name'), { target: { value: 'fresh' } });
        await waitFor(() => {
            expect(screen.getByTestId('cloud-git-create-status').className).toContain('grc-availability--ok');
        }, { timeout: 3000 });
        fireEvent.click(screen.getByTestId('cloud-git-create-submit'));

        await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('hub unreachable'));
        fireEvent.click(await screen.findByRole('option', { name: /ada\/fresh/ }));
        fireEvent.click(screen.getByText('连接'));

        await waitFor(() => expect(bindings.ConnectCloudAgentGit).toHaveBeenCalledTimes(2));
        expect(bindings.ConnectCloudAgentGit.mock.calls[1][1]).toMatchObject({
            repo: 'ada/fresh', source: 'credential', credential_id: 'vcred_1',
        });
        expect(bindings.GitPlatformCreateRepo).toHaveBeenCalledTimes(1);
    });

    it('does not send a previously typed token with the credential that created the repository', async () => {
        const connect = vi.fn(async (_id?: string, _opts?: any) => { throw new Error('hub unreachable'); });
        const bindings = createBindings({ ConnectCloudAgentGit: connect });
        setBindings(bindings);

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        expect(await screen.findByText('@ada')).toBeTruthy();
        fireEvent.click(screen.getByText('手动令牌或服务器设置'));
        fireEvent.change(screen.getByLabelText('访问令牌'), { target: { value: 'stale-token' } });
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        fireEvent.change(await screen.findByTestId('cloud-git-create-credential'), { target: { value: 'vcred_1' } });
        await waitFor(() => expect((screen.getByTestId('cloud-git-create-namespace') as HTMLSelectElement).disabled).toBe(false));
        fireEvent.change(screen.getByTestId('cloud-git-create-name'), { target: { value: 'fresh' } });
        await waitFor(() => {
            expect(screen.getByTestId('cloud-git-create-status').className).toContain('grc-availability--ok');
        }, { timeout: 3000 });
        fireEvent.click(screen.getByTestId('cloud-git-create-submit'));

        await waitFor(() => expect(connect).toHaveBeenCalledTimes(1));
        expect(connect.mock.calls[0][1]).toMatchObject({
            repo: 'ada/fresh', source: 'credential', credential_id: 'vcred_1',
        });
        expect(connect.mock.calls[0][1].token).toBeFalsy();

        await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('hub unreachable'));
        fireEvent.click(screen.getByText('连接'));
        await waitFor(() => expect(connect).toHaveBeenCalledTimes(2));
        expect(connect.mock.calls[1][1]).toMatchObject({
            repo: 'ada/fresh', source: 'credential', credential_id: 'vcred_1',
        });
        expect(connect.mock.calls[1][1].token).toBeFalsy();
        expect(bindings.GitPlatformCreateRepo).toHaveBeenCalledTimes(1);
    });

    it('does not reuse a failed create credential after the token is edited', async () => {
        const bindings = createBindings();
        bindings.ConnectCloudAgentGit = vi.fn(async (_id?: string, _opts?: any) => ({ connected: true, repo: 'ada/fresh' }))
            .mockRejectedValueOnce(new Error('hub unreachable'));
        setBindings(bindings);

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        fireEvent.change(await screen.findByTestId('cloud-git-create-credential'), { target: { value: 'vcred_1' } });
        await waitFor(() => expect((screen.getByTestId('cloud-git-create-namespace') as HTMLSelectElement).disabled).toBe(false));
        fireEvent.change(screen.getByTestId('cloud-git-create-name'), { target: { value: 'fresh' } });
        await waitFor(() => {
            expect(screen.getByTestId('cloud-git-create-status').className).toContain('grc-availability--ok');
        }, { timeout: 3000 });
        fireEvent.click(screen.getByTestId('cloud-git-create-submit'));
        await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('hub unreachable'));

        fireEvent.click(screen.getByText('手动令牌或服务器设置'));
        fireEvent.change(screen.getByLabelText('访问令牌'), { target: { value: 'replacement-token' } });
        fireEvent.click(screen.getByText('连接'));

        await waitFor(() => expect(bindings.ConnectCloudAgentGit).toHaveBeenCalledTimes(2));
        expect(bindings.ConnectCloudAgentGit.mock.calls[1][1]).toMatchObject({
            repo: 'ada/fresh',
            token: 'replacement-token',
            source: undefined,
        });
        expect(bindings.ConnectCloudAgentGit.mock.calls[1][1].credential_id).toBeUndefined();
        expect(bindings.GitPlatformCreateRepo).toHaveBeenCalledTimes(1);
    });

    it('creates and binds a task repository, retrying only the bind after a failure', async () => {
        const connectTaskGit = vi.fn(async (_path?: string, _opts?: any) => ({ connected: true, repo: 'ada/fresh' }))
            .mockRejectedValueOnce(new Error('task store unavailable'));
        const bindings = createBindings({
            GetTaskGit: vi.fn(async () => ({ connected: false })),
            ConnectTaskGit: connectTaskGit,
        });
        setBindings(bindings);

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        fireEvent.change(await screen.findByTestId('cloud-git-create-credential'), { target: { value: 'vcred_1' } });
        await waitFor(() => expect((screen.getByTestId('cloud-git-create-namespace') as HTMLSelectElement).disabled).toBe(false));
        fireEvent.change(screen.getByTestId('cloud-git-create-name'), { target: { value: 'fresh' } });
        await waitFor(() => {
            expect(screen.getByTestId('cloud-git-create-status').className).toContain('grc-availability--ok');
        }, { timeout: 3000 });
        fireEvent.click(screen.getByTestId('cloud-git-create-submit'));

        await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('task store unavailable'));
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('ada/fresh');
        fireEvent.click(screen.getByText('连接'));

        await waitFor(() => expect(connectTaskGit).toHaveBeenCalledTimes(2));
        expect(connectTaskGit.mock.calls[0][0]).toBe('D:/work/task');
        expect(connectTaskGit.mock.calls[1][1]).toMatchObject({
            repo: 'ada/fresh', source: 'credential', credential_id: 'vcred_1',
        });
        expect(bindings.GitPlatformCreateRepo).toHaveBeenCalledTimes(1);
        expect(bindings.ConnectCloudAgentGit).not.toHaveBeenCalled();
    });

    it('does not bind an in-flight creation after switching tasks', async () => {
        let finishCreate!: (value: unknown) => void;
        const connectTaskGit = vi.fn(async (_path?: string, _opts?: any) => ({ connected: true, repo: 'ada/fresh' }));
        const bindings = createBindings({
            GitPlatformCreateRepo: vi.fn(() => new Promise((resolve) => { finishCreate = resolve; })),
            GetTaskGit: vi.fn(async () => ({ connected: false })),
            ConnectTaskGit: connectTaskGit,
        });
        setBindings(bindings);
        const onConnected = vi.fn();
        const onClose = vi.fn();
        const { rerender } = render(
            <CloudGitConnectDialog key="task-a" lang="zh" projectPath="D:/work/task-a" onClose={onClose} onConnected={onConnected} />,
        );
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        fireEvent.change(await screen.findByTestId('cloud-git-create-name'), { target: { value: 'fresh' } });
        await waitFor(() => {
            expect(screen.getByTestId('cloud-git-create-status').className).toContain('grc-availability--ok');
        }, { timeout: 3000 });
        fireEvent.click(screen.getByTestId('cloud-git-create-submit'));
        await waitFor(() => expect(bindings.GitPlatformCreateRepo).toHaveBeenCalledTimes(1));

        rerender(
            <CloudGitConnectDialog key="task-b" lang="zh" projectPath="D:/work/task-b" onClose={onClose} onConnected={onConnected} />,
        );
        await act(async () => {
            finishCreate({ full_name: 'ada/fresh', clone_url: 'https://github.com/ada/fresh.git', default_branch: 'main', private: true });
        });

        expect(connectTaskGit).not.toHaveBeenCalled();
        expect(bindings.ConnectCloudAgentGit).not.toHaveBeenCalled();
        expect(onConnected).not.toHaveBeenCalled();
        expect(onClose).not.toHaveBeenCalled();
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('');
    });

    it('binds a created GitLab repository as GitLab when the create response names that server', async () => {
        const connectTaskGit = vi.fn(async (_path?: string, _opts?: any) => ({ connected: true, service: 'gitlab', origin: 'https://git.example.corp', repo: 'group/fresh' }));
        const bindings = createBindings({
            GitPlatformCreateRepo: vi.fn(async () => ({
                full_name: 'group/fresh',
                clone_url: 'https://git.example.corp/group/fresh.git',
                service: 'gitlab',
                origin: 'https://git.example.corp',
            })),
            GetTaskGit: vi.fn(async () => ({ connected: false })),
            ConnectTaskGit: connectTaskGit,
        });
        setBindings(bindings);

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);
        fireEvent.change(screen.getByLabelText('子目录'), { target: { value: 'modules/foo' } });
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        fireEvent.change(await screen.findByTestId('cloud-git-create-name'), { target: { value: 'fresh' } });
        await waitFor(() => {
            expect(screen.getByTestId('cloud-git-create-status').className).toContain('grc-availability--ok');
        }, { timeout: 3000 });
        fireEvent.click(screen.getByTestId('cloud-git-create-submit'));

        await waitFor(() => expect(connectTaskGit).toHaveBeenCalledTimes(1));
        expect(connectTaskGit.mock.calls[0][1]).toMatchObject({
            service: 'gitlab',
            origin: 'https://git.example.corp',
            repo: 'group/fresh',
            dir: 'modules/foo',
        });
        expect(String(connectTaskGit.mock.calls[0][1].origin)).not.toContain('github.com');
        expect(bindings.ConnectCloudAgentGit).not.toHaveBeenCalled();
    });

    it('does not let a late task binding replace a repository whose bind just failed', async () => {
        let resolveTask: (value: unknown) => void = () => undefined;
        const taskPromise = new Promise((resolve) => { resolveTask = resolve; });
        const connectTaskGit = vi.fn(async (_path?: string, _opts?: any) => { throw new Error('task store unavailable'); });
        const bindings = createBindings({
            GetTaskGit: vi.fn(() => taskPromise),
            ConnectTaskGit: connectTaskGit,
        });
        setBindings(bindings);

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        fireEvent.change(await screen.findByTestId('cloud-git-create-credential'), { target: { value: 'vcred_1' } });
        await waitFor(() => expect((screen.getByTestId('cloud-git-create-namespace') as HTMLSelectElement).disabled).toBe(false));
        fireEvent.change(screen.getByTestId('cloud-git-create-name'), { target: { value: 'fresh' } });
        await waitFor(() => {
            expect(screen.getByTestId('cloud-git-create-status').className).toContain('grc-availability--ok');
        }, { timeout: 3000 });
        fireEvent.click(screen.getByTestId('cloud-git-create-submit'));

        await waitFor(() => expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('ada/fresh'));
        await act(async () => {
            resolveTask({ connected: true, service: 'github', origin: 'https://github.com', repo: 'acme/old', ref: 'main' });
            await taskPromise;
        });
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('ada/fresh');
        expect(screen.queryByText(/acme\/old/)).toBeNull();

        fireEvent.click(screen.getByText('连接'));
        await waitFor(() => expect(connectTaskGit).toHaveBeenCalledTimes(2));
        expect(connectTaskGit.mock.calls[1][1]).toMatchObject({
            repo: 'ada/fresh', source: 'credential', credential_id: 'vcred_1',
        });
    });

    it('keeps an open create form when the saved binding arrives on the other platform', async () => {
        let resolveTask: (value: unknown) => void = () => undefined;
        const taskPromise = new Promise((resolve) => { resolveTask = resolve; });
        setBindings(createBindings({
            GetTaskGit: vi.fn(() => taskPromise),
            CloudAgentGitLabAccount: vi.fn(async () => ({
                connected: true, login: 'ada', name: 'Ada', email: 'ada@example.com', repo_scope: true, origin: 'https://gitlab.com',
            })),
        }));

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        fireEvent.change(await screen.findByTestId('cloud-git-create-name'), { target: { value: 'fresh' } });
        await act(async () => {
            resolveTask({
                connected: true, service: 'gitlab', origin: 'https://gitlab.example.com', repo: 'group/app', ref: 'main',
            });
            await taskPromise;
        });

        expect((await screen.findByTestId('cloud-git-create-name') as HTMLInputElement).value).toBe('fresh');
        expect(screen.getByRole('button', { name: 'GitHub' }).getAttribute('aria-pressed')).toBe('true');
        expect(screen.getByTestId('cloud-git-bound-note').textContent).toContain('group/app');

        fireEvent.click(screen.getByRole('button', { name: '选择仓库' }));
        await waitFor(() => expect(screen.getByRole('button', { name: 'GitLab' }).getAttribute('aria-pressed')).toBe('true'));
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('group/app');
    });

    it('does not retarget an open create form when only GitLab is signed in and a GitLab repository is already saved', async () => {
        let resolveTask: (value: unknown) => void = () => undefined;
        const taskPromise = new Promise((resolve) => { resolveTask = resolve; });
        setBindings(createBindings({
            GetTaskGit: vi.fn(() => taskPromise),
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitLabAccount: vi.fn(async () => ({
                connected: true, login: 'tux', name: 'Tux', email: 'tux@example.com', repo_scope: true, origin: 'https://gitlab.com',
            })),
        }));

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        fireEvent.change(await screen.findByTestId('cloud-git-create-name'), { target: { value: 'fresh' } });
        await act(async () => {
            resolveTask({
                connected: true, service: 'gitlab', origin: 'https://gitlab.example.com', repo: 'group/app',
            });
            await taskPromise;
        });

        expect((await screen.findByTestId('cloud-git-create-name') as HTMLInputElement).value).toBe('fresh');
        await act(async () => { await new Promise((resolve) => setTimeout(resolve, 50)); });
        expect(screen.getByRole('button', { name: 'GitHub' }).getAttribute('aria-pressed')).toBe('true');

        fireEvent.click(screen.getByRole('button', { name: '选择仓库' }));
        await waitFor(() => expect(screen.getByRole('button', { name: 'GitLab' }).getAttribute('aria-pressed')).toBe('true'));
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('group/app');
    });

    it('keeps the create form open when only GitLab is signed in', async () => {
        let resolveTask: (value: unknown) => void = () => undefined;
        const taskPromise = new Promise((resolve) => { resolveTask = resolve; });
        setBindings(createBindings({
            GetTaskGit: vi.fn(() => taskPromise),
            CloudAgentGitHubAccount: vi.fn(async () => ({ connected: false })),
            CloudAgentGitLabAccount: vi.fn(async () => ({
                connected: true, login: 'ada', name: 'Ada', email: 'ada@example.com', repo_scope: true,
            })),
        }));

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        fireEvent.change(await screen.findByTestId('cloud-git-create-name'), { target: { value: 'fresh' } });
        await act(async () => {
            resolveTask({ connected: false });
            await taskPromise;
        });

        await waitFor(() => expect(screen.getByRole('button', { name: 'GitLab' }).getAttribute('aria-pressed')).toBe('true'));
        expect((screen.getByTestId('cloud-git-create-name') as HTMLInputElement).value).toBe('fresh');
    });

    it('retries a GitLab create with its credential after the bind fails on another platform toggle', async () => {
        const connectTaskGit = vi.fn(async (_path?: string, _opts?: any) => { throw new Error('task store unavailable'); });
        const bindings = createBindings({
            GetTaskGit: vi.fn(async () => ({ connected: false })),
            ConnectTaskGit: connectTaskGit,
            GitPlatformCreateRepo: vi.fn(async () => ({
                full_name: 'group/fresh',
                clone_url: 'https://gitlab.example.com/group/fresh.git',
                service: 'gitlab',
                origin: 'https://gitlab.example.com',
            })),
        });
        setBindings(bindings);

        render(<CloudGitConnectDialog lang="zh" projectPath="D:/work/task" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        fireEvent.change(await screen.findByTestId('cloud-git-create-credential'), { target: { value: 'vcred_1' } });
        await waitFor(() => expect((screen.getByTestId('cloud-git-create-namespace') as HTMLSelectElement).disabled).toBe(false));
        fireEvent.change(screen.getByTestId('cloud-git-create-name'), { target: { value: 'fresh' } });
        await waitFor(() => {
            expect(screen.getByTestId('cloud-git-create-status').className).toContain('grc-availability--ok');
        }, { timeout: 3000 });
        fireEvent.click(screen.getByTestId('cloud-git-create-submit'));

        await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('task store unavailable'));
        expect(screen.getByRole('button', { name: 'GitLab' }).getAttribute('aria-pressed')).toBe('true');
        expect((screen.getByLabelText('仓库') as HTMLInputElement).value).toBe('group/fresh');
        await waitFor(() => expect((screen.getByText('连接') as HTMLButtonElement).disabled).toBe(false));
        fireEvent.click(screen.getByText('连接'));

        await waitFor(() => expect(connectTaskGit).toHaveBeenCalledTimes(2));
        expect(connectTaskGit.mock.calls[1][1]).toMatchObject({
            service: 'gitlab',
            origin: 'https://gitlab.example.com',
            repo: 'group/fresh',
            source: 'credential',
            credential_id: 'vcred_1',
        });
        expect(bindings.GitPlatformCreateRepo).toHaveBeenCalledTimes(1);
    });

    it('keeps creation usable and explains a partial list when the org enumeration fails', async () => {
        const bindings = createBindings();
        bindings.GitPlatformNamespaces = vi.fn(async () => ({
            rows: [{ key: 'ada', label: 'ada', kind: 'personal' }],
            org_warning: 'github /user/orgs: quota exhausted',
        }));
        setBindings(bindings);

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        fireEvent.click(await screen.findByTestId('cloud-git-create-toggle'));
        expect(await screen.findByTestId('cloud-git-create-ns-warning')).toBeTruthy();
        expect(screen.getByTestId('cloud-git-create-ns-warning').textContent).toContain('quota exhausted');
        // The personal namespace stays usable despite the failure.
        expect((screen.getByTestId('cloud-git-create-namespace') as HTMLSelectElement).value).toBe('ada');
    });

    it('hides the create toggle when no usable credential exists', async () => {
        setBindings(createBindings({ GitPlatformCreateCredentials: vi.fn(async () => []) }));

        render(<CloudGitConnectDialog lang="zh" instanceId="cag_1" onClose={() => {}} />);
        expect(await screen.findByText('@ada')).toBeTruthy();
        expect(screen.queryByTestId('cloud-git-create-toggle')).toBeNull();
    });
});
