/**
 * Boot flag for the Skydive typed-command input window. The Go asset
 * middleware injects the exact assignment
 * window.__MACLAW_SKYDIVE_TEXT_INPUT__=true into the shell this
 * window loads; main.tsx reads it to mount the input instead of the
 * workbench.
 */
export function readSkydiveTextInputBootFlag(): boolean {
    const flag = (window as unknown as { __MACLAW_SKYDIVE_TEXT_INPUT__?: boolean }).__MACLAW_SKYDIVE_TEXT_INPUT__;
    return flag === true;
}
