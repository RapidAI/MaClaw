/**
 * Boot flag for the Skydive painting canvas. The Go asset middleware
 * injects window.__MACLAW_SKYDIVE_PAINT__=true into the shell this
 * window loads; main.tsx reads it to mount the canvas instead of the
 * workbench.
 */
export function readSkydivePaintBootFlag(): boolean {
    const flag = (window as unknown as { __MACLAW_SKYDIVE_PAINT__?: boolean }).__MACLAW_SKYDIVE_PAINT__;
    return flag === true;
}
