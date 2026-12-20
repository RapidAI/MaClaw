/**
 * Boot flag for the Skydive work-card window. The Go asset middleware
 * injects the exact assignment `window.__MACLAW_SKYDIVE_WORK__=true` into
 * the shell this window loads; index.html reads the same token to skip the
 * brand clip, and main.tsx reads it to mount the card instead of the
 * workbench.
 */
export function readSkydiveWorkBootFlag(): boolean {
    const flag = (window as unknown as { __MACLAW_SKYDIVE_WORK__?: boolean }).__MACLAW_SKYDIVE_WORK__;
    return flag === true;
}
