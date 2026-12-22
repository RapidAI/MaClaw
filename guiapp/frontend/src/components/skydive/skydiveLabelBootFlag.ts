/**
 * Boot flag for the Skydive pointer-label window. The Go asset
 * middleware injects window.__MACLAW_SKYDIVE_LABEL__=true into the
 * shell this window loads; main.tsx reads it to mount the label
 * instead of the workbench.
 */
export function readSkydiveLabelBootFlag(): boolean {
    const flag = (window as unknown as { __MACLAW_SKYDIVE_LABEL__?: boolean }).__MACLAW_SKYDIVE_LABEL__;
    return flag === true;
}
