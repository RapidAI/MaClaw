import { useEffect, useRef } from "react";

/**
 * Deep link from the agent model menu and a pinned feature link: auto-open
 * the provider-management dialog once per delivered seq. openDialog snapshots
 * the loaded provider list, so the open waits until the list is ready; a load
 * failure keeps the seq armed.
 *
 * The request seq lives on App so a panel that is not mounted yet still sees
 * it. The "already opened" mark has to live outside the panel: the LLM tab
 * unmounts the panel, and an instance ref would treat the same seq as new on
 * the next visit. StrictMode discards the first setup before timers run, so
 * the mark is written only if that setup is still live.
 */
let openedProviderDialogSeq = 0;

export function resetProviderDialogDeepLinkForTests(): void {
    openedProviderDialogSeq = 0;
}

export function useProviderDialogDeepLink(seq: number, providerListReady: boolean, openDialog: () => void): void {
    const openDialogRef = useRef(openDialog);
    openDialogRef.current = openDialog;
    useEffect(() => {
        if (!seq || !providerListReady || seq === openedProviderDialogSeq) return;
        let live = true;
        const timer = window.setTimeout(() => {
            if (!live || seq === openedProviderDialogSeq) return;
            openedProviderDialogSeq = seq;
            openDialogRef.current();
        }, 0);
        return () => {
            live = false;
            window.clearTimeout(timer);
        };
    }, [seq, providerListReady]);
}
