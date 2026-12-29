import { useCallback, useEffect, useRef, useState } from "react";
import { GetAgentVoiceReadback, GetTTSEnabled, SetAgentVoiceReadback, SetTTSEnabled, SpeakAgentOutputSummary } from "../../../wailsjs/go/main/App";
import { EventsOff, EventsOn } from "../../../wailsjs/runtime";
import { agentVoiceSummary } from "./agentVoiceSummary";
import { createLevelMeterRefs, startLevelMeter, stopLevelMeter, destroyLevelMeter } from "./ttsLevelMeter";

/**
 * Dispatch audio level as a DOM CustomEvent instead of React state.
 * TTSLevelBars listens to this event and updates bar heights via direct DOM
 * manipulation — zero React re-renders during playback.
 */
function emitTTSLevel(level: number): void {
    window.dispatchEvent(new CustomEvent("tts-level", { detail: level }));
}

/**
 * TTS readback hook with real-time audio level metering.
 *
 * Audio level updates bypass React state entirely — they are dispatched as
 * CustomEvents on `window` and consumed by TTSLevelBars via direct DOM ops.
 * Only `ttsEnabled` and `ttsPlaying` are React state (low-frequency toggles).
 */
export function useTTSReadback(audioOutputDeviceId?: string, lang?: string | null) {
    const [ttsEnabled, setTtsEnabledState] = useState(false);
    const [agentVoiceReadback, setAgentVoiceState] = useState(false);
    const [ttsPlaying, setTtsPlaying] = useState(false);
    const ttsEnabledRef = useRef(false);
    const agentVoiceRef = useRef(false);
    const ttsAudioQueueRef = useRef<string[]>([]);
    const ttsAudioPlayingRef = useRef(false);
    const ttsEnabledRecheckRef = useRef(false);
    const spokenSummaryRef = useRef("");
    const agentVoiceReadyRef = useRef(false);
    const agentVoiceLoadRef = useRef<Promise<boolean> | null>(null);
    const agentVoiceTouchedRef = useRef(false);
    const agentVoiceGenRef = useRef(0);
    const agentVoiceSaveRef = useRef<Promise<unknown>>(Promise.resolve());
    const agentVoiceFailureRetriedRef = useRef("");
    const langRef = useRef(lang);
    langRef.current = lang;
    const meterRefs = useRef(createLevelMeterRefs());

    // The master switch still copies state into its ref. The agent switch
    // writes its ref at every call site; a state effect would put the previous
    // render back for one frame and speak a reply the user just turned off.
    useEffect(() => { ttsEnabledRef.current = ttsEnabled; }, [ttsEnabled]);
    useEffect(() => {
        if (typeof GetTTSEnabled === "function") {
            void GetTTSEnabled().then(v => setTtsEnabledState(!!v)).catch(() => {});
        }
        const loadGen = agentVoiceGenRef.current;
        const loadAgent = typeof GetAgentVoiceReadback === "function"
            ? GetAgentVoiceReadback().then(v => !!v).catch(() => false)
            : Promise.resolve(false);
        agentVoiceLoadRef.current = loadAgent;
        void loadAgent.then(on => {
            if (loadGen !== agentVoiceGenRef.current) return;
            agentVoiceRef.current = on;
            setAgentVoiceState(on);
        }).finally(() => { agentVoiceReadyRef.current = true; });
    }, []);

    // PatchConfigFields emits config-changed/config-updated for every save, so
    // TTS toggles from other surfaces (bot voice tab, remote settings, tray)
    // refresh this flag without a remount — the panel stays mounted for the
    // app's lifetime, and a stale flag would drop or wrongly play audio.
    useEffect(() => {
        const reload = () => {
            if (typeof GetTTSEnabled === "function") {
                void GetTTSEnabled().then(v => setTtsEnabledState(!!v)).catch(() => {});
            }
            if (typeof GetAgentVoiceReadback === "function") {
                // The read has to follow the user's write. A config event that
                // arrives while Set is still in flight observes the previous
                // value and would put the switch back.
                const gen = agentVoiceGenRef.current;
                void agentVoiceSaveRef.current.then(() => {
                    if (gen !== agentVoiceGenRef.current) return;
                    void GetAgentVoiceReadback().then(v => {
                        if (gen !== agentVoiceGenRef.current) return;
                        agentVoiceRef.current = !!v;
                        setAgentVoiceState(!!v);
                    }).catch(() => {});
                });
            }
        };
        const offChanged = EventsOn('config-changed', reload);
        const offUpdated = EventsOn('config-updated', reload);
        return () => {
            if (typeof offChanged === 'function') offChanged();
            if (typeof offUpdated === 'function') offUpdated();
        };
    }, []);

    const setTtsEnabled = useCallback((next: boolean) => {
        setTtsEnabledState(next);
        if (typeof SetTTSEnabled === "function") void SetTTSEnabled(next).catch(() => {});
    }, []);

    const setAgentVoiceReadback = useCallback((next: boolean) => {
        agentVoiceGenRef.current += 1;
        agentVoiceTouchedRef.current = true;
        agentVoiceReadyRef.current = true;
        agentVoiceRef.current = next;
        setAgentVoiceState(next);
        if (!next) {
            spokenSummaryRef.current = "";
            agentVoiceFailureRetriedRef.current = "";
        }
        const gen = agentVoiceGenRef.current;
        const write = typeof SetAgentVoiceReadback === "function"
            ? SetAgentVoiceReadback(next).then(() => true).catch(() => false)
            : Promise.resolve(false);
        agentVoiceSaveRef.current = write.then((saved) => {
            if (agentVoiceGenRef.current !== gen) return;
            if (saved) return;
            agentVoiceRef.current = !next;
            setAgentVoiceState(!next);
        });
    }, []);

    const stopMetering = useCallback(() => {
        stopLevelMeter(meterRefs.current);
        emitTTSLevel(0);
    }, []);

    const playNextTTSAudio = useCallback(() => {
        if (ttsAudioPlayingRef.current) return;
        if (!ttsEnabledRef.current && !agentVoiceRef.current) {
            ttsAudioQueueRef.current = [];
            return;
        }
        const b64wav = ttsAudioQueueRef.current.shift();
        if (!b64wav) {
            setTtsPlaying(false);
            return;
        }
        ttsAudioPlayingRef.current = true;
        setTtsPlaying(true);

        const onEnded = () => {
            ttsAudioPlayingRef.current = false;
            playNextTTSAudio();
        };

        startLevelMeter(
            meterRefs.current,
            b64wav,
            audioOutputDeviceId,
            emitTTSLevel,
            onEnded,
        );
    }, [audioOutputDeviceId]);

    useEffect(() => {
        if (ttsEnabled || agentVoiceReadback) return;
        ttsAudioQueueRef.current = [];
        ttsAudioPlayingRef.current = false;
        setTtsPlaying(false);
        stopMetering();
    }, [ttsEnabled, agentVoiceReadback, stopMetering]);

    useEffect(() => {
        const handler = (b64wav: string) => {
            if (ttsEnabledRef.current || agentVoiceRef.current) {
                ttsAudioQueueRef.current.push(b64wav);
                playNextTTSAudio();
                return;
            }
            // Either switch can be turned on by another surface after this
            // hook mounted. The assistant panel stays mounted for the app's
            // lifetime, so a once-loaded flag would drop every event.
            if (ttsEnabledRecheckRef.current) return;
            ttsEnabledRecheckRef.current = true;
            const agentGen = agentVoiceGenRef.current;
            const ttsProbe = typeof GetTTSEnabled === "function" ? GetTTSEnabled() : Promise.resolve(false);
            const agentProbe = agentVoiceSaveRef.current.then(() => {
                if (agentGen !== agentVoiceGenRef.current) return false;
                return typeof GetAgentVoiceReadback === "function" ? GetAgentVoiceReadback() : false;
            });
            void Promise.all([ttsProbe, agentProbe]).then(([ttsOn, agentOn]) => {
                // A toggle while this probe was in flight owns the agent flag.
                const agentLive = !!agentOn && agentGen === agentVoiceGenRef.current;
                if (!ttsOn && !agentLive) return;
                if (ttsOn) {
                    ttsEnabledRef.current = true;
                    setTtsEnabledState(true);
                }
                if (agentLive) {
                    agentVoiceRef.current = true;
                    setAgentVoiceState(true);
                }
                ttsAudioQueueRef.current.push(b64wav);
                playNextTTSAudio();
            }).catch(() => {}).finally(() => { ttsEnabledRecheckRef.current = false; });
        };
        const off = EventsOn("tts:audio", handler);
        return () => { if (typeof off === "function") off(); else EventsOff("tts:audio"); };
    }, [playNextTTSAudio]);

    useEffect(() => {
        const deliver = (payload: unknown) => {
            const spoken = agentVoiceSummary(payload, true, langRef.current);
            if (!spoken.text) return;
            const key = `${spoken.requestID}\n${spoken.text}`;
            if (spokenSummaryRef.current === key) return;
            // Recorded before the call so a second copy of this reply does not
            // start another synthesis. A rejection means the switch was not
            // saved yet; clear the key and try once more after that write.
            agentVoiceFailureRetriedRef.current = "";
            spokenSummaryRef.current = key;
            const speak = () => SpeakAgentOutputSummary(spoken.text);
            const release = () => {
                if (spokenSummaryRef.current === key) spokenSummaryRef.current = "";
            };
            const retry = () => {
                release();
                if (!agentVoiceRef.current) return;
                void agentVoiceSaveRef.current.then(() => {
                    if (!agentVoiceRef.current || spokenSummaryRef.current === key) return;
                    spokenSummaryRef.current = key;
                    void speak().catch(() => { release(); });
                });
            };
            if (typeof SpeakAgentOutputSummary !== "function") {
                release();
                return;
            }
            void speak().catch(() => { retry(); });
        };
        const handler = (payload: unknown) => {
            // Known off: do not parse the reply. The event fires for every
            // settled turn, including ones this switch must ignore.
            if (agentVoiceReadyRef.current && !agentVoiceRef.current) return;
            if (agentVoiceRef.current) {
                deliver(payload);
                return;
            }
            const pending = agentVoiceLoadRef.current;
            if (!pending) return;
            void pending.then(on => {
                if (agentVoiceTouchedRef.current) {
                    if (agentVoiceRef.current) deliver(payload);
                    return;
                }
                if (on) deliver(payload);
            });
        };
        const spokenBody = (key: string) => {
            const split = key.indexOf("\n");
            return split < 0 ? "" : key.slice(split + 1);
        };
        const onFailed = (failed: unknown) => {
            const text = typeof failed === "string" ? failed : "";
            if (!text || !agentVoiceRef.current) return;
            if (agentVoiceFailureRetriedRef.current === text) return;
            const key = spokenSummaryRef.current;
            if (spokenBody(key) !== text) return;
            agentVoiceFailureRetriedRef.current = text;
            if (typeof SpeakAgentOutputSummary !== "function") return;
            void SpeakAgentOutputSummary(text).catch(() => {
                if (spokenSummaryRef.current === key) spokenSummaryRef.current = "";
            });
        };
        const off = EventsOn("ai-assistant-response", handler);
        const offFailed = EventsOn("agent-voice-summary-failed", onFailed);
        return () => {
            if (typeof off === "function") off();
            if (typeof offFailed === "function") offFailed();
        };
    }, []);

    // Cleanup AudioContext on unmount
    useEffect(() => {
        return () => { destroyLevelMeter(meterRefs.current); };
    }, []);

    return { ttsEnabled, setTtsEnabled, agentVoiceReadback, setAgentVoiceReadback, ttsPlaying };
}
