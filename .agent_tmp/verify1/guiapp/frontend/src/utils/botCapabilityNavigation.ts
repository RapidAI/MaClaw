import { openGuiNav } from './guiNavLink';

/** Management pages the desktop-bot capability dialog can leave for. */
export type BotCapabilityManagerTarget = 'skills' | 'mcp';

/**
 * Return marker for the desktop-bot capability dialog: the 安装 buttons leave
 * for the skills / MCP management pages, and the next Bot-tab mount reopens
 * the dialog instead of dropping the operator on a bare bot list. Module
 * state on purpose — navigating away unmounts the workspace, so component
 * state would die before the return.
 */
let pendingReturn = false;

/** Close the capability dialog and open the matching management page. */
export function openBotCapabilityManager(target: BotCapabilityManagerTarget): void {
    pendingReturn = true;
    openGuiNav(target);
}

/** One-shot: did the operator leave via an 安装 button and is now back? */
export function consumeBotCapabilityReturn(): boolean {
    if (!pendingReturn) return false;
    pendingReturn = false;
    return true;
}
