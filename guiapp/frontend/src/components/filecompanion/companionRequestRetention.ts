// A companion window can stay open across hundreds of turns. Request ids
// are only needed while a turn is in flight and for its late events, so keep
// the newest entries and drop the oldest instead of growing with every turn.
export const COMPANION_REQUEST_RETENTION_LIMIT = 512;

export function rememberCompanionRequestId(
    ids: Set<string>,
    requestID: string,
    limit = COMPANION_REQUEST_RETENTION_LIMIT,
): void {
    if (!requestID) return;
    ids.delete(requestID);
    ids.add(requestID);
    while (ids.size > limit) {
        const oldest = ids.values().next().value;
        if (oldest === undefined) break;
        ids.delete(oldest);
    }
}

export function rememberCompanionRequestEpoch(
    epochs: Map<string, number>,
    requestID: string,
    epoch: number,
    limit = COMPANION_REQUEST_RETENTION_LIMIT,
): void {
    if (!requestID) return;
    epochs.delete(requestID);
    epochs.set(requestID, epoch);
    while (epochs.size > limit) {
        const oldest = epochs.keys().next().value;
        if (oldest === undefined) break;
        epochs.delete(oldest);
    }
}
