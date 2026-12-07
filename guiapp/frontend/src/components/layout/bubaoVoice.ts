import { SpeakBubaoMessage } from "../../../wailsjs/go/main/App";
import {
    createLevelMeterRefs,
    startLevelMeter,
    stopLevelMeter,
    destroyLevelMeter,
} from "../ai/ttsLevelMeter";

/**
 * Bubao workbench voice readback: persistence for the workbench's own toggle
 * (default on) and playback for the backend's bubao:tts:audio event.
 *
 * Deliberately NOT the assistant panel's tts:audio queue — that one is gated
 * by the master TTS / agent switches and would drop a default-on announcement
 * or double-play it. The workbench cover is a singleton, so module state is
 * the same shape as the steward store.
 */

const STORAGE_KEY = "maclaw:bubao-voice-readback.v1";

export const BUBAO_VOICE_STORAGE_KEY = STORAGE_KEY;

/** Absent (or anything but "off") reads as the default: on. */
export function loadBubaoVoiceReadback(): boolean {
    try {
        return window.localStorage.getItem(STORAGE_KEY) !== "off";
    } catch {
        return true;
    }
}

/** On removes the key so a future default change still applies; off writes. */
export function saveBubaoVoiceReadback(on: boolean): void {
    try {
        if (on) window.localStorage.removeItem(STORAGE_KEY);
        else window.localStorage.setItem(STORAGE_KEY, "off");
    } catch {
        // Preference survives only within the session.
    }
}

const meterRefs = createLevelMeterRefs();
const queue: string[] = [];
let playing = false;

function playNext() {
    if (playing) return;
    const b64wav = queue.shift();
    if (!b64wav) return;
    playing = true;
    // Default output device; the workbench carries no device picker. The
    // level callback is intentionally private — dispatching the shared
    // "tts-level" event would move the assistant panel's bars.
    startLevelMeter(meterRefs, b64wav, undefined, () => {}, () => {
        playing = false;
        playNext();
    });
}

export function playBubaoAnnouncement(b64wav: string): void {
    if (!b64wav) return;
    queue.push(b64wav);
    playNext();
}

/** The cover closed: drop pending audio and the current playback with it. */
export function stopBubaoAnnouncements(): void {
    queue.length = 0;
    stopLevelMeter(meterRefs);
}

/** Speak one assistant bubble through the shared Kokoro voice. */
export function speakBubaoMessage(text: string): void {
    const trimmed = text.trim();
    if (!trimmed) return;
    if (typeof SpeakBubaoMessage !== "function") return;
    try {
        void SpeakBubaoMessage(trimmed).catch(() => {});
    } catch {
        // Outside the wails runtime (dev preview) the call throws before it
        // becomes a promise; the toggle stays UI-only there.
    }
}

export function resetBubaoVoiceForTests(): void {
    queue.length = 0;
    stopLevelMeter(meterRefs);
    destroyLevelMeter(meterRefs);
}
