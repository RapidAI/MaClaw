export const SKYDIVE_MIC_OPEN_TIMEOUT_MS = 8000;

export const SKYDIVE_MIC_TIMEOUT_ERROR = '麦克风没有响应，Skydive 已关闭';
export const SKYDIVE_MIC_ENDED_ERROR = '麦克风已断开，Skydive 已关闭';

export interface SkydiveMicrophone {
    stream: MediaStream | null;
    stop(): void;
}

/** Opens the microphone for Skydive with a hard timeout. Environments without
 *  mediaDevices (jsdom, unsupported shells) resolve a noop handle so the rail
 *  keeps its toggle behavior in those hosts. */
export function openSkydiveMicrophone(timeoutMs = SKYDIVE_MIC_OPEN_TIMEOUT_MS): Promise<SkydiveMicrophone> {
    const media = typeof navigator !== 'undefined' ? navigator.mediaDevices : undefined;
    if (!media || typeof media.getUserMedia !== 'function') {
        return Promise.resolve({ stream: null, stop: () => {} });
    }
    return new Promise<SkydiveMicrophone>((resolve, reject) => {
        let settled = false;
        const timer = window.setTimeout(() => {
            if (settled) return;
            settled = true;
            reject(new Error(SKYDIVE_MIC_TIMEOUT_ERROR));
        }, timeoutMs);
        Promise.resolve(media.getUserMedia({ audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: false } }))
            .then((stream) => {
                if (settled) {
                    stream.getTracks().forEach((track) => track.stop());
                    return;
                }
                settled = true;
                window.clearTimeout(timer);
                resolve({
                    stream,
                    stop: () => stream.getTracks().forEach((track) => track.stop()),
                });
            })
            .catch((err) => {
                if (settled) return;
                settled = true;
                window.clearTimeout(timer);
                reject(err instanceof Error ? err : new Error(String(err || '麦克风不可用，Skydive 已关闭')));
            });
    });
}
