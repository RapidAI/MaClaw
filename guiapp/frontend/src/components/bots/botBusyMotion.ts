/**
 * The busy bot avatars only blink when the OS does not ask for reduced
 * motion: the busy rule lives inside
 * `@media (prefers-reduced-motion: no-preference)`, so a machine (or an RDP
 * session) that turned animations off leaves every busy bot frozen.
 *
 * This switch is the escape hatch. The root element carries
 * `data-bot-busy-motion="always"` and the stylesheet restores the eye
 * animation for busy rows. The attribute sits on <html> so it reaches every
 * surface of this window: the list row, the chat header avatar and the right
 * panel avatar all live under the same document.
 */
export const BOT_BUSY_MOTION_ATTRIBUTE = 'data-bot-busy-motion';

/** Apply (or clear) the "always play the busy bot animation" override. */
export function applyBotBusyMotion(always: boolean): void {
    if (typeof document === 'undefined') return;
    const root = document.documentElement;
    if (!root) return;
    if (always) root.setAttribute(BOT_BUSY_MOTION_ATTRIBUTE, 'always');
    else root.removeAttribute(BOT_BUSY_MOTION_ATTRIBUTE);
}
