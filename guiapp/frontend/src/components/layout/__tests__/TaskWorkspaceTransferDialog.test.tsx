// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { TaskWorkspaceTransferDialog } from '../TaskWorkspaceTransferDialog';

/**
 * Dialog-internal behaviour. Menu entry, the folder picker, and the copy
 * ordering live in SidebarTaskManagement.test.tsx.
 */

/** Dispatches an Escape keydown flagged as IME composition (keyCode 229). */
const dispatchImeEscape = () => {
    const event = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true });
    Object.defineProperty(event, 'keyCode', { value: 229 });
    act(() => { window.dispatchEvent(event); });
};

const renderDialog = (
    overrides: Partial<React.ComponentProps<typeof TaskWorkspaceTransferDialog>> = {},
) => {
    const props = {
        open: true,
        lang: 'en',
        direction: 'to-cloud' as const,
        taskName: 'Build dashboard',
        busy: false,
        error: '',
        onConfirm: vi.fn(),
        onClose: vi.fn(),
        ...overrides,
    };
    const view = render(<TaskWorkspaceTransferDialog {...props} />);
    return { ...view, props };
};

describe('TaskWorkspaceTransferDialog', () => {
    it('renders nothing while closed', () => {
        renderDialog({ open: false });
        expect(screen.queryByTestId('task-transfer-dialog')).toBeNull();
    });

    it('confirms a cloud Agent copy while the original stays', () => {
        const { props } = renderDialog();
        const dialog = screen.getByTestId('task-transfer-dialog');
        expect(dialog.getAttribute('data-direction')).toBe('to-cloud');
        expect(within(dialog).getByTestId('task-transfer-hint').textContent).toContain('original task stays');
        expect((within(dialog).getByTestId('task-transfer-keep-source') as HTMLInputElement).checked).toBe(true);
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));
        expect(props.onConfirm).toHaveBeenCalledWith({ kind: 'cloud-agent', keepSource: true });
    });

    it('switches the hint and the button when the original will be removed', () => {
        const { props } = renderDialog();
        const dialog = screen.getByTestId('task-transfer-dialog');
        fireEvent.click(within(dialog).getByTestId('task-transfer-keep-source'));
        expect(within(dialog).getByTestId('task-transfer-hint').textContent).toContain('no longer stay on this computer');
        expect(within(dialog).getByTestId('task-transfer-confirm').textContent).toContain('Move and delete the original');
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));
        expect(props.onConfirm).toHaveBeenCalledWith({ kind: 'cloud-agent', keepSource: false });
    });

    it('closes on Escape but not on an IME-composing Escape', () => {
        const onClose = vi.fn();
        renderDialog({ onClose });
        dispatchImeEscape();
        expect(onClose).not.toHaveBeenCalled();
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(onClose).toHaveBeenCalledTimes(1);
    });

    it('ignores Escape and blocks confirm while a move is in flight', () => {
        const onClose = vi.fn();
        const onConfirm = vi.fn();
        renderDialog({ busy: true, onClose, onConfirm });
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(onClose).not.toHaveBeenCalled();
        expect((screen.getByTestId('task-transfer-confirm') as HTMLButtonElement).disabled).toBe(true);
        expect((screen.getByTestId('task-transfer-cancel') as HTMLButtonElement).disabled).toBe(true);
        expect((screen.getByTestId('task-transfer-close') as HTMLButtonElement).disabled).toBe(true);
        expect((screen.getByTestId('task-transfer-keep-source') as HTMLInputElement).disabled).toBe(true);
        expect(screen.getByTestId('task-transfer-confirm').textContent).toContain('Moving');
        fireEvent.click(screen.getByTestId('task-transfer-confirm'));
        expect(onConfirm).not.toHaveBeenCalled();
    });

    it('confirms the picked local folder and stays disabled without one', () => {
        const onConfirm = vi.fn();
        const view = renderDialog({
            direction: 'to-local',
            taskName: 'Cloud research task',
            localDir: '',
            onConfirm,
        });
        expect((screen.getByTestId('task-transfer-confirm') as HTMLButtonElement).disabled).toBe(true);
        expect(screen.getByTestId('task-transfer-local-dir').textContent).toContain('No folder selected');
        expect(screen.getByTestId('task-transfer-hint').textContent).toContain('cloud task stays');
        const pickDir = screen.getByTestId('task-transfer-pick-dir') as HTMLButtonElement;
        expect(pickDir.style.flexShrink).toBe('0');
        expect(pickDir.style.whiteSpace).toBe('nowrap');

        view.rerender(
            <TaskWorkspaceTransferDialog
                open
                lang="en"
                direction="to-local"
                taskName="Cloud research task"
                localDir="D:/work/target"
                busy={false}
                error=""
                onConfirm={onConfirm}
                onClose={vi.fn()}
            />,
        );
        fireEvent.click(screen.getByTestId('task-transfer-keep-source'));
        expect(screen.getByTestId('task-transfer-hint').textContent).toContain('cloud task and its files are deleted');
        fireEvent.click(screen.getByTestId('task-transfer-confirm'));
        expect(onConfirm).toHaveBeenCalledWith({ kind: 'local', dir: 'D:/work/target', keepSource: false });
    });

    it('resets keep-original when the dialog is reopened', () => {
        const onConfirm = vi.fn();
        const view = render(
            <TaskWorkspaceTransferDialog
                open
                lang="en"
                direction="to-cloud"
                taskName="Build dashboard"
                busy={false}
                error=""
                onConfirm={onConfirm}
                onClose={vi.fn()}
            />,
        );
        fireEvent.click(within(screen.getByTestId('task-transfer-dialog')).getByTestId('task-transfer-keep-source'));

        view.rerender(
            <TaskWorkspaceTransferDialog
                open={false}
                lang="en"
                direction="to-cloud"
                taskName="Build dashboard"
                busy={false}
                error=""
                onConfirm={onConfirm}
                onClose={vi.fn()}
            />,
        );
        view.rerender(
            <TaskWorkspaceTransferDialog
                open
                lang="en"
                direction="to-cloud"
                taskName="Build dashboard"
                busy={false}
                error=""
                onConfirm={onConfirm}
                onClose={vi.fn()}
            />,
        );
        fireEvent.click(within(screen.getByTestId('task-transfer-dialog')).getByTestId('task-transfer-confirm'));
        expect(onConfirm).toHaveBeenCalledWith({ kind: 'cloud-agent', keepSource: true });
    });

    it('keeps the move wording when the original can no longer be restored', () => {
        const onConfirm = vi.fn();
        renderDialog({ keepLocked: true, onConfirm });
        const dialog = screen.getByTestId('task-transfer-dialog');
        const keep = within(dialog).getByTestId('task-transfer-keep-source') as HTMLInputElement;
        expect(keep.disabled).toBe(true);
        expect(keep.checked).toBe(false);
        fireEvent.click(keep);
        expect(within(dialog).getByTestId('task-transfer-hint').textContent).toContain('no longer stay on this computer');
        fireEvent.click(within(dialog).getByTestId('task-transfer-confirm'));
        expect(onConfirm).toHaveBeenCalledWith({ kind: 'cloud-agent', keepSource: false });
    });

    it('does not open the folder picker once the destination is sealed', () => {
        const onPickLocalDir = vi.fn();
        renderDialog({
            direction: 'to-local',
            taskName: 'Cloud research task',
            localDir: 'D:/work/target',
            dirLocked: true,
            onPickLocalDir,
        });
        const pick = screen.getByTestId('task-transfer-pick-dir') as HTMLButtonElement;
        expect(pick.disabled).toBe(true);
        fireEvent.click(pick);
        expect(onPickLocalDir).not.toHaveBeenCalled();
        expect(screen.getByTestId('task-transfer-local-dir').textContent).toContain('D:/work/target');
    });

    it('surfaces the caller error through the alert region', () => {
        renderDialog({
            direction: 'to-local',
            taskName: 'Cloud research task',
            localDir: 'D:/work/target',
            error: 'The cloud task was created, but its files were not copied.',
        });
        const alert = screen.getByTestId('task-transfer-error');
        expect(alert.getAttribute('role')).toBe('alert');
        expect(alert.textContent).toContain('were not copied');
    });
});
