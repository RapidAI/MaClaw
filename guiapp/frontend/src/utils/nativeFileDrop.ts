import { useEffect, useRef, type RefObject } from "react";
import { EventsOn } from "../../wailsjs/runtime";

export const NATIVE_FILE_DROP_EVENT = "maclaw:window-files-dropped";

export interface NativeFileDropPayload {
    files?: unknown[];
    x?: number;
    y?: number;
    target?: string;
    id?: string;
    classes?: string[];
    attrs?: Record<string, string>;
}

interface DropTargetRegistration {
    ref: RefObject<HTMLElement | null>;
    onDropPaths: (paths: string[]) => void;
    enabled: boolean;
    targetId?: string;
}

const registrations = new Set<DropTargetRegistration>();
let subscribed = false;
let unsubscribeNativeDrop: (() => void) | null = null;

function ensureSubscribed() {
    if (subscribed || registrations.size === 0) return;
    if (typeof window === "undefined") return;
    subscribed = true;
    try {
        const off = EventsOn(NATIVE_FILE_DROP_EVENT, (payload: unknown) => {
            dispatchNativeFileDropPayload(payload);
        });
        unsubscribeNativeDrop = typeof off === "function" ? off : null;
    } catch {
        subscribed = false;
        unsubscribeNativeDrop = null;
    }
}

function maybeUnsubscribe() {
    if (registrations.size > 0 || !subscribed) return;
    subscribed = false;
    const off = unsubscribeNativeDrop;
    unsubscribeNativeDrop = null;
    if (!off) return;
    try {
        off();
    } catch {
        // runtime already torn down
    }
}

function normalizeDroppedPaths(raw: unknown): string[] {
    if (!Array.isArray(raw)) return [];
    const seen = new Set<string>();
    const out: string[] = [];
    for (const item of raw) {
        const path = String(item ?? "").trim();
        if (!path || seen.has(path)) continue;
        seen.add(path);
        out.push(path);
    }
    return out;
}

function isElementVisible(el: HTMLElement): boolean {
    if (!el.isConnected) return false;
    let cur: HTMLElement | null = el;
    while (cur) {
        if (cur.hidden) return false;
        if (cur.style.display === "none" || cur.style.visibility === "hidden") return false;
        if (typeof window !== "undefined" && typeof window.getComputedStyle === "function") {
            const style = window.getComputedStyle(cur);
            if (style.display === "none" || style.visibility === "hidden") return false;
        }
        cur = cur.parentElement;
    }
    return true;
}

function elementDepth(el: HTMLElement): number {
    let depth = 0;
    let cur: HTMLElement | null = el;
    while (cur) {
        depth += 1;
        cur = cur.parentElement;
    }
    return depth;
}

function resolveTargetForElement(hit: Element | null, active: DropTargetRegistration[]): DropTargetRegistration | null {
    if (!hit) return null;
    let best: DropTargetRegistration | null = null;
    let bestDepth = -1;
    for (const reg of active) {
        const el = reg.ref.current;
        if (!el || !el.contains(hit)) continue;
        const depth = elementDepth(el);
        if (depth > bestDepth) {
            best = reg;
            bestDepth = depth;
        }
    }
    return best;
}

/**
 * True when Windows WebView2 native path resolution is active for Wails3:
 * HTML5 drop events will also trigger postMessageWithAdditionalObjects and
 * emit NATIVE_FILE_DROP_EVENT with real local file paths.
 */
export function canWailsResolveNativeFileDrop(): boolean {
    if (typeof window === "undefined") return false;
    const w = window as unknown as {
        chrome?: { webview?: { postMessageWithAdditionalObjects?: unknown } };
        _wails?: { flags?: { enableFileDrop?: boolean } };
    };
    return w.chrome?.webview?.postMessageWithAdditionalObjects != null
        && w._wails?.flags?.enableFileDrop === true;
}

export function isInsideNativeFileDropTarget(node: EventTarget | null): boolean {
    if (!node || typeof Element === "undefined") return false;
    const el = node instanceof Element
        ? node
        : (typeof Node !== "undefined" && node instanceof Node ? node.parentElement : null);
    return !!el?.closest("[data-file-drop-target]");
}

export function dispatchNativeFileDropPayload(raw: unknown): boolean {
    if (!raw || typeof raw !== "object") return false;
    const payload = raw as NativeFileDropPayload;
    const files = normalizeDroppedPaths(payload.files);
    if (files.length === 0) return false;

    const active: DropTargetRegistration[] = [];
    for (const reg of registrations) {
        if (!reg.enabled || !reg.ref.current) continue;
        if (!isElementVisible(reg.ref.current)) continue;
        active.push(reg);
    }
    if (active.length === 0) return false;

    let matched: DropTargetRegistration | null = null;
    if (
        typeof document !== "undefined"
        && typeof document.elementFromPoint === "function"
        && typeof payload.x === "number"
        && typeof payload.y === "number"
        && payload.x >= 0
        && payload.y >= 0
    ) {
        const hit = document.elementFromPoint(payload.x, payload.y);
        matched = resolveTargetForElement(hit, active);
    }

    if (!matched && typeof document !== "undefined") {
        const target = String(payload.target || payload.attrs?.["data-file-drop-target"] || "").trim();
        if (target) {
            matched = active.find((reg) => {
                const el = reg.ref.current;
                return reg.targetId === target || el?.getAttribute("data-file-drop-target") === target;
            }) || null;
            if (!matched) {
                const candidates = document.querySelectorAll("[data-file-drop-target]");
                for (const candidate of Array.from(candidates)) {
                    if (candidate.getAttribute("data-file-drop-target") !== target) continue;
                    const resolved = resolveTargetForElement(candidate, active);
                    if (resolved) {
                        matched = resolved;
                        break;
                    }
                }
            }
        }
        if (!matched && payload.id) {
            const byId = document.getElementById(payload.id);
            matched = resolveTargetForElement(byId, active);
        }
    }

    if (!matched) return false;
    matched.onDropPaths(files);
    return true;
}

export function useNativeFileDropTarget(
    ref: RefObject<HTMLElement | null>,
    onDropPaths: (paths: string[]) => void,
    options?: { enabled?: boolean; targetId?: string },
) {
    const enabled = options?.enabled !== false;
    const targetId = options?.targetId;
    const regRef = useRef<DropTargetRegistration | null>(null);
    if (!regRef.current) {
        regRef.current = { ref, onDropPaths, enabled, targetId };
    } else {
        regRef.current.ref = ref;
        regRef.current.onDropPaths = onDropPaths;
        regRef.current.enabled = enabled;
        regRef.current.targetId = targetId;
    }

    useEffect(() => {
        const reg = regRef.current!;
        registrations.add(reg);
        ensureSubscribed();
        return () => {
            registrations.delete(reg);
            maybeUnsubscribe();
        };
    }, []);
}
