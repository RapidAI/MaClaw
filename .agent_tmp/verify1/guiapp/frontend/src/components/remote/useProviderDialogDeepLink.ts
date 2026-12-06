import { useEffect, useRef } from "react";

/**
 * Deep link from a pinned feature link or an in-app menu: auto-open one dialog
 * once per delivered seq. The open waits until ready is true; a load failure
 * keeps the seq armed.
 *
 * The request seq lives on App so a panel that is not mounted yet still sees
 * it. The "already opened" mark has to live outside the panel: leaving the
 * tab unmounts it, and an instance ref would treat the same seq as new on the
 * next visit. StrictMode discards the first setup before timers run, so the
 * mark is written only if that setup is still live. scope keeps independent
 * dialogs from consuming each other's seq.
 */
const openedDialogSeq = new Map<string, number>();

export function resetProviderDialogDeepLinkForTests(): void {
    openedDialogSeq.clear();
}

export function useProviderDialogDeepLink(seq: number, ready: boolean, openDialog: () => void, scope = "providers"): void {
    const openDialogRef = useRef(openDialog);
    openDialogRef.current = openDialog;
    useEffect(() => {
        if (!seq || !ready || seq === openedDialogSeq.get(scope)) return;
        let live = true;
        const timer = window.setTimeout(() => {
            if (!live || seq === openedDialogSeq.get(scope)) return;
            openedDialogSeq.set(scope, seq);
            openDialogRef.current();
        }, 0);
        return () => {
            live = false;
            window.clearTimeout(timer);
        };
    }, [seq, ready, scope]);
}
