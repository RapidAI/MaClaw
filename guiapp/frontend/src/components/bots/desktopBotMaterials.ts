import { localizeText } from '../../i18n';

// Material files a person attaches to a desktop bot message. Each file is
// uploaded in chunks to the bot's own folder (~/素材/<bot>/) on its remote
// desktop; the message then carries a [素材] list of those paths so the
// reading and the worker know to use them.

// MATERIAL_MAX_BYTES is the fallback for a Hub that predates the team upload
// limit setting: that Hub refuses anything above 200 MB, so the client must
// not offer more.
export const MATERIAL_MAX_BYTES = 200 * 1024 * 1024;
// The team setting is expressed in MB and bounded on the Hub; these mirror
// desktop.UploadMinMB / desktop.UploadDefaultMB.
export const MATERIAL_MIN_MB = 200;
export const MATERIAL_SETTING_MAX_MB = 1024;
// A person may confirm sending a file above the team setting; the transport
// still refuses anything above this ceiling (desktop.UploadHardMax).
export const MATERIAL_HARD_MAX_MB = 2048;
export const MATERIAL_HARD_MAX_BYTES = MATERIAL_HARD_MAX_MB * 1024 * 1024;
export const MATERIAL_CHUNK_BYTES = 4 * 1024 * 1024;
const BLOCK_HEAD = '[素材]';

// materialLimitBytes turns the Hub's MB value into the byte cap this client
// enforces, clamped to the supported setting range.
export function materialLimitBytes(maxMB: number): number {
    const mb = Math.round(Number(maxMB));
    if (!Number.isFinite(mb) || mb < MATERIAL_MIN_MB) return MATERIAL_MAX_BYTES;
    return Math.min(mb, MATERIAL_SETTING_MAX_MB) * 1024 * 1024;
}

export type MaterialStatus = 'uploading' | 'done' | 'error';

export interface MaterialItem {
    id: string;
    name: string;
    size: number;
    sent: number;
    status: MaterialStatus;
    path?: string;
    error?: string;
    previewUrl?: string;
}

const MATERIAL_IMAGE_EXTENSIONS = new Set([
    '.png', '.jpg', '.jpeg', '.gif', '.webp', '.bmp', '.svg', '.ico', '.avif',
]);

export function isMaterialImage(nameOrPath: string, mime?: string): boolean {
    if (mime && mime.trim().toLowerCase().startsWith('image/')) return true;
    const base = (nameOrPath || '').split(/[\\/]/).pop()?.trim() || '';
    const dot = base.lastIndexOf('.');
    if (dot < 0) return false;
    return MATERIAL_IMAGE_EXTENSIONS.has(base.slice(dot).toLowerCase());
}

export interface MaterialChunkReply {
    received?: number;
    done?: boolean;
    path?: string;
}

export type MaterialChunkUploader = (botId: string, uploadId: string, name: string, offset: number, total: number, dataBase64: string, allowOversize?: boolean) => Promise<MaterialChunkReply | null>;

export function materialUploadId(): string {
    const random = Math.random().toString(36).slice(2, 10);
    return `up-${Date.now().toString(36)}-${random}`;
}

function toBase64(bytes: Uint8Array): string {
    let binary = '';
    const step = 0x8000;
    for (let i = 0; i < bytes.length; i += step) {
        binary += String.fromCharCode(...bytes.subarray(i, i + step));
    }
    return btoa(binary);
}

async function blobBytes(blob: Blob): Promise<Uint8Array> {
    if (typeof blob.arrayBuffer === 'function') return new Uint8Array(await blob.arrayBuffer());
    return new Uint8Array(await new Response(blob).arrayBuffer());
}

export function materialTooLarge(size: number, maxBytes = MATERIAL_MAX_BYTES): boolean {
    return size > maxBytes;
}

// uploadMaterial sends one file chunk by chunk and reports bytes sent after
// each chunk. It resolves to the remote ~/素材/… path. A reply's received
// is the byte the server actually has; a thrown error retries that same
// chunk. alive() false, or a cancelled error, stops without another try.
export async function uploadMaterial(
    file: Blob & { name: string },
    botId: string,
    upload: MaterialChunkUploader,
    onProgress: (sent: number) => void,
    uploadId = materialUploadId(),
    chunkBytes = MATERIAL_CHUNK_BYTES,
    alive?: () => boolean,
    maxBytes = MATERIAL_MAX_BYTES,
    allowOversize = false,
): Promise<string> {
    const total = file.size;
    if (total <= 0) throw new Error('empty');
    if (materialTooLarge(total, maxBytes)) throw new Error('too_large');
    let offset = 0;
    let stalls = 0;
    while (offset < total) {
        if (alive && !alive()) throw new Error('cancelled');
        const end = Math.min(total, offset + chunkBytes);
        const data = toBase64(await blobBytes(file.slice(offset, end)));
        let reply: MaterialChunkReply | null = null;
        let attempt = 0;
        for (;;) {
            if (alive && !alive()) throw new Error('cancelled');
            try {
                reply = await upload(botId, uploadId, file.name, offset, total, data, allowOversize);
                break;
            } catch (error) {
                const message = String((error as Error)?.message || error);
                if (message === 'cancelled' || (alive && !alive())) throw new Error('cancelled');
                attempt += 1;
                if (attempt >= 3) throw error;
            }
        }
        const received = typeof reply?.received === 'number' ? reply.received : end;
        if (reply?.done) {
            const path = String(reply.path || '').trim();
            if (!path) throw new Error('no_path');
            onProgress(Math.min(Math.max(received, 0), total));
            return path;
        }
        if (received < offset || received === offset) {
            stalls += 1;
            if (stalls >= 3) throw new Error('stalled');
        } else {
            stalls = 0;
        }
        offset = received > total ? total : received;
        onProgress(Math.max(offset, 0));
    }
    throw new Error('no_path');
}

// materialsBlock is the [素材] list appended to the message text.
export function materialsBlock(paths: string[]): string {
    const clean = paths.map(path => path.trim()).filter(Boolean);
    if (clean.length === 0) return '';
    return `${BLOCK_HEAD}\n${clean.map(path => `- ${path}`).join('\n')}`;
}

export function withMaterials(text: string, paths: string[], lang: string): string {
    const block = materialsBlock(paths);
    if (!block) return text.trim();
    const typed = text.trim() || localizeText(lang, 'Here are the materials for you.', '这些是给你的素材。');
    return `${typed}\n\n${block}`;
}

// splitMaterials takes a trailing [素材] list off a message for display.
export function splitMaterials(content: string): { text: string; paths: string[] } {
    const raw = content || '';
    const at = raw.lastIndexOf(`\n${BLOCK_HEAD}\n`);
    const start = at >= 0 ? at + 1 : raw.startsWith(`${BLOCK_HEAD}\n`) ? 0 : -1;
    if (start < 0) return { text: raw, paths: [] };
    const lines = raw.slice(start + BLOCK_HEAD.length + 1).split('\n');
    const paths: string[] = [];
    for (const line of lines) {
        if (!line.trim()) continue;
        if (!line.startsWith('- ')) return { text: raw, paths: [] };
        paths.push(line.slice(2).trim());
    }
    if (paths.length === 0) return { text: raw, paths: [] };
    return { text: raw.slice(0, start).trimEnd(), paths };
}

export function materialFileName(path: string): string {
    const parts = path.split('/');
    return parts[parts.length - 1] || path;
}

export function formatMaterialSize(bytes: number): string {
    const scaled = (value: number, unit: string) => `${Number.isInteger(value) ? value : value.toFixed(1)} ${unit}`;
    if (bytes >= 1024 * 1024 * 1024) return scaled(bytes / (1024 * 1024 * 1024), 'GB');
    if (bytes >= 1024 * 1024) return scaled(bytes / (1024 * 1024), 'MB');
    if (bytes >= 1024) return `${Math.round(bytes / 1024)} KB`;
    return `${bytes} B`;
}

interface TransferFileSource {
    files?: ArrayLike<File> | null;
    items?: ArrayLike<{ kind?: string; getAsFile?: () => File | null }> | null;
}

// filesFromTransfer reads a paste or drop. Items of kind file come first,
// because a Windows screenshot is often absent from the FileList; when items
// already carry files, skip the FileList so synthetic clipboard files (whose
// lastModified differs across items/files) are never added twice.
export function filesFromTransfer(data: TransferFileSource | null | undefined): File[] {
    if (!data) return [];
    const seen = new Set<string>();
    const out: File[] = [];
    const push = (file: File | null | undefined) => {
        if (!file) return;
        const key = `${file.name}\0${file.size}\0${file.type || ''}`;
        if (seen.has(key)) return;
        seen.add(key);
        out.push(file);
    };
    const items = data.items;
    if (items) {
        for (let i = 0; i < items.length; i++) {
            const item = items[i];
            if (item && item.kind === 'file' && item.getAsFile) push(item.getAsFile());
        }
    }
    if (out.length > 0) return out;
    const files = data.files;
    if (files) {
        for (let i = 0; i < files.length; i++) push(files[i]);
    }
    return out;
}

// Files from a paste or drop event; plain text pastes give none.
export function filesFrom(list: FileList | DataTransferItemList | null | undefined): File[] {
    if (!list) return [];
    const out: File[] = [];
    for (let i = 0; i < list.length; i++) {
        const item = (list as ArrayLike<File | DataTransferItem>)[i];
        if (item instanceof File) out.push(item);
        else if (item && (item as DataTransferItem).kind === 'file') {
            const file = (item as DataTransferItem).getAsFile();
            if (file) out.push(file);
        }
    }
    return out;
}
