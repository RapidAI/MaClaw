import { filePreviewKindFromName, type FilePreviewKind } from "../preview/filePreviewKind";

// These previews read the file from disk. Text and markdown render the
// document body the open call already returned, so a new mtime must not
// remount them.
const DISK_PREVIEW: ReadonlySet<FilePreviewKind> = new Set([
    "pdf",
    "docx",
    "pptx",
    "xlsx",
    "image",
    "video",
    "audio",
    "latex",
]);

export function companionPreviewReadsDisk(name: string): boolean {
    return DISK_PREVIEW.has(filePreviewKindFromName(name));
}

// Size and mtime are the identity the open call reports. The preview token
// for a path stays the same, so this stamp has to change before the viewer
// fetches the new bytes.
export function companionDiskPreviewRevision(name: string, size: number, modified: number): string {
    if (!companionPreviewReadsDisk(name)) return "";
    if (!Number.isFinite(size) || !Number.isFinite(modified)) return "";
    if (size === 0 && modified === 0) return "";
    return `${size}:${modified}`;
}

export function companionPreviewEpochOnReopen(
    previous: { name: string; size: number; modified: number; previewEpoch: number },
    next: { name: string; size: number; modified: number },
): number {
    const epoch = previous.previewEpoch || 0;
    if (!companionPreviewReadsDisk(next.name || previous.name)) return epoch;
    if (previous.size !== next.size || previous.modified !== next.modified) return epoch + 1;
    return epoch;
}
