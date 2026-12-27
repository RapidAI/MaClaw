export function eventsOnMultiple(
    eventName: string,
    callback: (...data: any[]) => void,
    maxCallbacks: number,
): Promise<() => void>;
