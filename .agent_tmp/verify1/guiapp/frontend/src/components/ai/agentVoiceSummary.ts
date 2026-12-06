import { describeAIAssistantError, localizeAIAssistantError } from "./aiAssistantI18n";
import { normalizeLang } from "../../i18n";
import { isTeammateWakeRequestID } from "../bots/teammateWakeInbox";

/** Text of a settled Agent reply that the header switch should speak.
 * Empty means "do not speak". The Wails event is the JSON string emitted by
 * emitAIAssistantResponse; an object is accepted for tests and callers that
 * already parsed it. Desktop-bot replies carry send_to_user and keep their
 * own readback. */

const quietContinuationText = new Set(["接着做。", "Continuing."]);

export function agentVoiceSummaryText(payload: unknown, enabled: boolean, lang?: string | null): string {
    return agentVoiceSummary(payload, enabled, lang).text;
}

export function agentVoiceSummary(payload: unknown, enabled: boolean, lang?: string | null): { text: string; requestID: string } {
    if (!enabled) return { text: "", requestID: "" };
    const row = agentVoicePayload(payload);
    if (!row) return { text: "", requestID: "" };
    const requestID = String(row.request_id ?? row.RequestID ?? "");
    const silent = { text: "", requestID };
    // The main bot's reply to a teammate belongs in the bot chat, not the
    // assistant readback. The local response event still has to fire so that
    // chat can store the text.
    if (isTeammateWakeRequestID(requestID)) return silent;
    if (row.deferred === true || row.Deferred === true) return silent;
    const session = String(row.session_key ?? row.SessionKey ?? "").trim();
    if (session.startsWith("file-companion:")) return silent;
    if (session !== "" && session !== "desktop-user" && !session.startsWith("desktop-user:")) return silent;
    const send = row.send_to_user ?? row.SendToUser;
    if (typeof send === "string" && send.trim()) return silent;
    let text = String(row.text ?? row.Text ?? "").trim();
    // U+0001 is the reasoning lane. That text stays in 思考过程.
    // U+0002 marks a rejected draft; the body after it is the reply.
    if (text.charCodeAt(0) === 1) text = "";
    else if (text.charCodeAt(0) === 2) text = text.slice(1).trim();
    if (quietContinuationText.has(text)) text = "";
    const failure = agentVoiceErrorSentence(row);
    // resolveSendResult keeps the body for a class code, a host reject, an
    // attached file, and a timeout that already painted the answer. Any other
    // sentence replaces that body. The error bubble then localizes and splits
    // that sentence, so the spoken line is the same title, detail, and hint.
    if (failure && agentVoiceErrorReplacesBody(row, text, failure)) text = agentVoiceBubbleError(failure, lang);
    else if (!text && failure) text = agentVoiceBubbleError(failure, lang);
    if (!text) return silent;
    return { text, requestID };
}

function agentVoiceBubbleError(raw: string, lang?: string | null): string {
    const described = describeAIAssistantError(localizeAIAssistantError(raw, lang), lang);
    return joinSpokenError([described.title, described.detail ?? "", described.hint ?? ""], lang);
}

function joinSpokenError(parts: string[], lang?: string | null): string {
    const mark = normalizeLang(lang) === "zh-Hans" || normalizeLang(lang) === "zh-Hant" ? "。" : ".";
    let out = "";
    for (const part of parts) {
        const piece = part.trim();
        if (!piece) continue;
        if (!out) {
            out = piece;
            continue;
        }
        if (!/[。.!？?]$/.test(out)) out += mark;
        if (/[.!?]$/.test(out)) out += " ";
        out += piece;
    }
    return out;
}

// A terminal class code names the turn. A sentence in error is what the
// panel can put in the bubble.
function agentVoiceErrorSentence(row: Record<string, unknown>): string {
    const err = String(row.error ?? row.Error ?? "").trim();
    if (!err || /^[a-z][a-z0-9_]*$/.test(err)) return "";
    return err;
}

function agentVoiceErrorReplacesBody(row: Record<string, unknown>, text: string, failure: string): boolean {
    if (!text || agentVoiceHasArtifact(row)) return false;
    const source = String(row.response_source ?? row.ResponseSource ?? "").trim().toLowerCase();
    if (source === "semantic_host_reject") return false;
    return !agentVoiceTimeoutError(failure);
}

function agentVoiceHasArtifact(row: Record<string, unknown>): boolean {
    const paths = row.local_file_paths ?? row.LocalFilePaths;
    if (Array.isArray(paths) && paths.some(item => typeof item === "string" && item.trim())) return true;
    for (const key of ["local_file_path", "LocalFilePath", "thumbnail_base64", "ThumbnailBase64", "image_key", "ImageKey"]) {
        const value = row[key];
        if (typeof value === "string" && value.trim()) return true;
    }
    return false;
}

// Same words as isTimeoutErrorText. A timeout keeps the streamed answer and
// adds the failure beside it, so the spoken line stays that answer.
function agentVoiceTimeoutError(error: string): boolean {
    const normalized = error.toLowerCase();
    return normalized.includes("timeout")
        || normalized.includes("timed out")
        || normalized.includes("time out")
        || normalized.includes("deadline exceeded")
        || normalized.includes("请求超时")
        || normalized.includes("超时");
}

function agentVoicePayload(payload: unknown): Record<string, unknown> | null {
    let value = payload;
    if (typeof value === "string") {
        const raw = value.trim();
        if (!raw.startsWith("{")) return null;
        try {
            value = JSON.parse(raw) as unknown;
        } catch {
            return null;
        }
    }
    if (value == null || typeof value !== "object" || Array.isArray(value)) return null;
    return value as Record<string, unknown>;
}
