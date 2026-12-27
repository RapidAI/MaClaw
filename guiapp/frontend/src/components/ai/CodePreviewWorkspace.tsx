import React, { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { DeleteCodingWorkbenchEntry, DownloadCodingWorkbenchEntry, ExportLatexSubmissionZip, GetCodingWorkbenchDirectory, GetCodingWorkbenchEntryProperties, GetCodingWorkbenchFilePreview, IsCodingWorkbenchVSCodeAvailable, OpenCodingWorkbenchFileInVSCode, OpenCodingWorkbenchFileLocally } from "../../../wailsjs/go/main/App";
import { EventsOn } from "../../../wailsjs/runtime";
import { useDialog } from "../CustomDialog";
import { intlLocale, localizeText } from "../../i18n/langSelect";
import type { CodePreviewTheme } from "./FileTabBar";
import type { CodeFile } from "./useCodePreviewState";
import { isDocxFileName } from "./DocxPreviewPanel";
import { isPptxFileName } from "./PptxPreviewPanel";
import { isPdfFileName } from "./taskResultPreview";
import { cloudAgentPreviewOpenGeneration, materializeCloudAgentPreviewFile } from "./cloudAgentVisualPreview";
import { previewAutoOpenRasterImage } from "./previewAutoOpenSetting";
import { scrubCloudWorkspaceError } from "./codingTaskMode";
import { markdownPreviewIsDark } from "./markdownPreviewInk";
import { cloudAgentInstanceIdFromProjectPath, cloudAgentWorkspaceDownloadPending, downloadCloudAgentProjectWorkspace } from "./remoteWorkspaceDownload";

type DirectoryEntry = { name: string; path: string; is_dir: boolean };
type DirectoryResponse = { root?: string; entries?: DirectoryEntry[]; truncated?: boolean };
type FilePreviewResponse = { path?: string; abs_path?: string; content?: string; language?: string; truncated?: boolean };
type EntryProperties = { name?: string; path?: string; abs_path?: string; is_dir?: boolean; size?: number; size_known?: boolean; modified_at?: number; modified_unix_nano?: number; mode?: string; extension?: string };

/** Identity of a cloud-workspace file that stays at one cache path. */
function cloudCachePreviewRevision(props: EntryProperties | null | undefined): string {
    if (!props || props.is_dir) return "";
    const nano = Number(props.modified_unix_nano || 0);
    const modified = Number(props.modified_at || 0);
    const stamp = nano > 0 ? nano : modified;
    // Listing metadata can name a size before the object is on disk.
    // A stamp without a modification time would keep the previous bytes.
    if (!(stamp > 0)) return "";
    const size = props.size_known ? Number(props.size || 0) : -1;
    return `${stamp}:${Number.isFinite(size) ? size : -1}`;
}

/** Download a listed cloud-workspace object, then read its on-disk stamp. */
async function prepareCloudWorkspacePreviewFile(projectPath: string, relativePath: string): Promise<EntryProperties> {
    const app = (window as unknown as {
        go?: { main?: { App?: Record<string, unknown> } };
    }).go?.main?.App;
    const fn = app?.PrepareCloudWorkspacePreviewFile;
    if (typeof fn !== "function") throw new Error("preview is not ready");
    return await (fn as (...args: unknown[]) => Promise<EntryProperties>)(projectPath, relativePath) || {};
}
type ContextMenu = { entry: DirectoryEntry; x: number; y: number };
type Cache = { directories: Map<string, DirectoryResponse>; root: string; refreshedAt: Map<string, number> };

const cache = new Map<string, Cache>();
const cacheTtl = 15_000;
const cacheProjects = 12;
const cacheDirectories = 64;
const noticeAutoDismissMs = 8_000;
const localOpenCoalesceMs = 600;

export function __resetWorkspaceDirectoryCacheForTests() { cache.clear(); }
function dropProjectCache(projectPath?: string) { if (projectPath) cache.delete(projectPath); }

function boundedPages(source: Map<string, DirectoryResponse>) {
    const next = new Map(source);
    while (next.size > cacheDirectories) {
        const first = next.keys().next().value;
        if (first === undefined) break;
        if (first === "") {
            const root = next.get(first);
            next.delete(first);
            if (root) next.set(first, root);
            continue;
        }
        next.delete(first);
    }
    return next;
}

function saveCache(projectPath: string, directories: Map<string, DirectoryResponse>, root: string, refreshedAt: Map<string, number>) {
    const pages = boundedPages(directories);
    const fresh = new Map<string, number>();
    for (const path of pages.keys()) {
        const at = refreshedAt.get(path);
        if (at) fresh.set(path, at);
    }
    cache.delete(projectPath);
    cache.set(projectPath, { directories: pages, root, refreshedAt: fresh });
    while (cache.size > cacheProjects) {
        const oldest = cache.keys().next().value;
        if (oldest === undefined) break;
        cache.delete(oldest);
    }
}

function takeCache(projectPath: string) {
    const found = cache.get(projectPath);
    if (!found) return undefined;
    cache.delete(projectPath);
    cache.set(projectPath, found);
    return found;
}

function dropCollapsedListings(pages: Map<string, DirectoryResponse>, refreshed: Map<string, number>, visible: Set<string>) {
    for (const path of [...pages.keys()]) {
        if (!path || visible.has(path)) continue;
        pages.delete(path);
        refreshed.delete(path);
    }
}

function label(lang: string, en: string, zhHans: string, zhHant?: string) { return localizeText(lang, en, zhHans, zhHant); }

const workbenchNoticeExact: Record<string, [string, string, string]> = {
    "binary files cannot be previewed": ["Binary files cannot be previewed.", "无法预览二进制文件。", "無法預覽二進位檔案。"],
    "path is a directory": ["This path is a folder and cannot be opened as a file.", "该路径是文件夹，无法作为文件预览。", "該路徑是資料夾，無法作為檔案預覽。"],
    "file path is required": ["A file path is required.", "需要文件路径。", "需要檔案路徑。"],
    "project path is required": ["A task path is required.", "需要任务路径。", "需要任務路徑。"],
    "path must be relative to the working directory": ["The path must stay inside the working directory.", "路径必须位于工作目录内。", "路徑必須位於工作目錄內。"],
    "path outside the working directory": ["The path is outside the working directory.", "路径超出工作目录。", "路徑超出工作目錄。"],
    "path resolves outside the working directory": ["The path is outside the working directory.", "路径超出工作目录。", "路徑超出工作目錄。"],
    "working directory is unavailable": ["The working directory is unavailable.", "工作目录不可用。", "工作目錄無法使用。"],
    "the working directory has no files to export": ["The working directory has no files to export.", "工作目录里没有可导出的文件。", "工作目錄裡沒有可匯出的檔案。"],
    "working directory is not a directory": ["The working directory is not a folder.", "工作目录不是文件夹。", "工作目錄不是資料夾。"],
    "path outside remote work_dir": ["The path is outside the remote working directory.", "路径超出远程工作目录。", "路徑超出遠端工作目錄。"],
    "ai assistant not initialized": ["The AI assistant is not initialized.", "AI 助手尚未初始化。", "AI 助手尚未初始化。"],
    "download is not available for remote workspaces": ["Download is not available for remote workspaces.", "远程工作区不支持此下载方式。", "遠端工作區不支援此下載方式。"],
    "open locally is not available for remote workspaces": ["Open locally is not available for remote workspaces.", "远程工作区不支持在本地打开。", "遠端工作區不支援在本機開啟。"],
    "entry cannot be opened locally": ["This item cannot be opened locally.", "无法在本地打开该项。", "無法在本機開啟該項目。"],
    "entry cannot be downloaded": ["This item cannot be downloaded.", "无法下载该项。", "無法下載該項目。"],
    "cannot save the archive inside the folder being downloaded": ["Cannot save the archive inside the folder being downloaded.", "不能将压缩包保存到正在下载的文件夹内。", "不能將壓縮包儲存到正在下載的資料夾內。"],
    "file exceeds download size limit": ["The file exceeds the download size limit.", "文件超过下载大小限制。", "檔案超過下載大小限制。"],
    "archive exceeds file count limit": ["The archive exceeds the file-count limit.", "压缩包内文件数量超过限制。", "壓縮包內檔案數量超過限制。"],
    "archive exceeds download size limit": ["The archive exceeds the download size limit.", "压缩包超过下载大小限制。", "壓縮包超過下載大小限制。"],
    "remote file path is unavailable": ["The remote file path is unavailable.", "远程文件路径不可用。", "遠端檔案路徑無法使用。"],
    "remote file changed while downloading; please try again": ["The remote file changed while downloading. Please try again.", "下载过程中远程文件已变化，请重试。", "下載過程中遠端檔案已變化，請重試。"],
    "local cache path is invalid": ["The local cache path is invalid.", "本地缓存路径无效。", "本機快取路徑無效。"],
    "remote properties response invalid": ["Remote file properties are unavailable.", "无法读取远程文件属性。", "無法讀取遠端檔案屬性。"],
    "remote ssh command failed": ["The remote SSH command failed.", "远程 SSH 命令失败。", "遠端 SSH 命令失敗。"],
    "path is not a directory": ["This path is not a folder.", "该路径不是文件夹。", "該路徑不是資料夾。"],
    "path is not a file": ["This path is not a file.", "该路径不是文件。", "該路徑不是檔案。"],
    "delete is only available for cloud workspaces": ["Delete is only available for cloud workspaces.", "仅云端工作区支持删除文件。", "僅雲端工作區支援刪除檔案。"],
    "cloud workspace is read-only": ["The cloud workspace is read-only.", "云端工作区当前为只读。", "雲端工作區目前為唯讀。"],
    "cloud workspace file is not in the local cache": ["The cloud file is not in the local cache yet.", "云端文件还没有下载到本地，暂时无法预览。", "雲端檔案還沒有下載到本機，暫時無法預覽。"],
    "preview is not ready": ["Preview is not ready. Try again.", "预览还没准备好，请重试。", "預覽尚未準備好，請重試。"],
    "entry cannot be deleted": ["This item cannot be deleted.", "无法删除该项。", "無法刪除該項目。"],
    "delete is not available for remote workspaces": ["Delete is not available for remote workspaces.", "远程工作区不支持删除。", "遠端工作區不支援刪除。"],
    // Cloud-agent browser ops: the srv answers in Chinese; localize the raw
    // strings so an English UI does not leak them.
    "没有找到这个目录": ["The folder was not found.", "没有找到这个文件夹。", "找不到這個資料夾。"],
    "没有找到这个路径": ["The path was not found.", "没有找到这个路径。", "找不到這個路徑。"],
    "这个文件已经不在了": ["The file no longer exists.", "这个文件已经不在了。", "這個檔案已不存在。"],
    "这个文件暂时读取失败": ["The file could not be read right now. Try again.", "这个文件暂时读取失败，请重试。", "這個檔案暫時無法讀取，請重試。"],
    "这是一个目录，不能按文件读取": ["This path is a folder and cannot be read as a file.", "这是一个文件夹，不能按文件读取。", "這是一個資料夾，無法按檔案讀取。"],
    "不能删除整个工作区": ["The whole workspace cannot be deleted.", "不能删除整个工作区。", "不能刪除整個工作區。"],
    "目录太大，暂不支持打包下载": ["The folder is too large to download as an archive.", "文件夹太大，暂不支持打包下载。", "資料夾太大，暫不支援打包下載。"],
    "还没有检出代码库": ["No repository has been checked out yet.", "还没有检出代码库。", "尚未檢出程式碼庫。"],
    "路径超出工作区": ["The path is outside the workspace.", "路径超出工作区。", "路徑超出工作區。"],
    "缺少文件路径": ["A file path is required.", "缺少文件路径。", "缺少檔案路徑。"],
    "该路径不允许删除": ["This item cannot be deleted.", "该路径不允许删除。", "該路徑不允許刪除。"],
    "云端目录结果无法读取": ["The cloud directory response could not be read.", "云端目录结果无法读取。", "雲端目錄結果無法讀取。"],
    "云端文件结果无法读取": ["The cloud file response could not be read.", "云端文件结果无法读取。", "雲端檔案結果無法讀取。"],
    "云端归档结果无法读取": ["The cloud archive could not be read.", "云端归档结果无法读取。", "雲端封存結果無法讀取。"],
    "云端归档分块无法读取": ["The cloud archive chunk could not be read.", "云端归档分块无法读取。", "雲端封存分塊無法讀取。"],
    "云端归档分块不连续": ["The cloud archive chunks are out of order.", "云端归档分块不连续。", "雲端封存分塊不連續。"],
    "云端属性结果无法读取": ["The cloud properties response could not be read.", "云端属性结果无法读取。", "雲端屬性結果無法讀取。"],
    "没有找到这个云端实例": ["The cloud instance was not found.", "没有找到这个云端实例。", "找不到這個雲端實例。"],
    "云端运行时不可用": ["The cloud runtime is unavailable.", "云端运行时不可用。", "雲端執行階段不可用。"],
    "缺少目录路径": ["A folder path is required.", "缺少目录路径。", "缺少目錄路徑。"],
    "写入位置与文件大小不一致，请重新上传": ["The write offset did not match the file size. Please upload again.", "写入位置与文件大小不一致，请重新上传。", "寫入位置與檔案大小不一致，請重新上傳。"],
    "单次写入的数据太大": ["A single write carries too much data.", "单次写入的数据太大。", "單次寫入的資料太大。"],
    "上传数据无法解析": ["The uploaded data could not be parsed.", "上传数据无法解析。", "上傳資料無法解析。"],
    "这是一个目录，不能按文件写入": ["This path is a folder and cannot be written as a file.", "这是一个目录，不能按文件写入。", "這是一個目錄，不能按檔案寫入。"],
    "该路径不能写入": ["This path cannot be written.", "该路径不能写入。", "該路徑不能寫入。"],
    "目录创建失败": ["The folder could not be created.", "目录创建失败。", "目錄建立失敗。"],
    "这个文件暂时写入失败": ["The file could not be written right now. Try again.", "这个文件暂时写入失败，请重试。", "這個檔案暫時無法寫入，請重試。"],
    "同名文件已存在": ["A file with that name already exists.", "同名文件已存在。", "同名檔案已存在。"],
    "缺少云端任务": ["A cloud task is required.", "缺少云端任务。", "缺少雲端任務。"],
    "没有可导出的文件": ["There are no files to download.", "没有可导出的文件。", "沒有可匯出的檔案。"],
    "打包时文件读取或写入失败，请重试": ["A file could not be read while packing the archive. Try again.", "打包时文件读取或写入失败，请重试。", "打包時檔案讀取或寫入失敗，請重試。"],
    "临时归档写入失败": ["Could not write the temporary archive.", "临时归档写入失败。", "臨時封存寫入失敗。"],
    "临时归档目录创建失败": ["Could not create the temporary archive folder.", "临时归档目录创建失败。", "臨時封存目錄建立失敗。"],
    "临时归档创建失败": ["Could not create the temporary archive.", "临时归档创建失败。", "臨時封存建立失敗。"],
    "临时归档目录读取失败": ["Could not read the temporary archive folder.", "临时归档目录读取失败。", "臨時封存目錄讀取失敗。"],
    "临时归档清理失败": ["Could not clean up a temporary archive.", "临时归档清理失败。", "臨時封存清理失敗。"],
    "归档暂时读取失败": ["The archive could not be read right now. Try again.", "归档暂时读取失败，请重试。", "封存暫時無法讀取，請重試。"],
    "归档已过期，请重新打包下载": ["The archive expired. Pack and download it again.", "归档已过期，请重新打包下载。", "封存已過期，請重新打包下載。"],
    "归档读取位置无效": ["The archive could not be read from that position. Pack it again.", "归档读取位置无效，请重新打包下载。", "封存讀取位置無效，請重新打包下載。"],
    "下载任务较多，请稍后重试": ["Too many downloads are in progress. Try again in a moment.", "下载任务较多，请稍后重试。", "下載工作較多，請稍後重試。"],
    "这个目录不能上传": ["This folder cannot be uploaded.", "这个目录不能上传。", "這個目錄不能上傳。"],
    "暂时无法连接云端": ["Could not reach the cloud right now. Try again.", "暂时无法连接云端，请重试。", "暫時無法連接雲端，請重試。"],
    "远控结果太大": ["The remote-control result is too large.", "远控结果太大。", "遠控結果太大。"],
};

const workbenchNoticePrefixes: Array<{ prefix: string; en: string; zhHans: string; zhHant: string }> = [
    { prefix: "ssh exec channel: command timed out", en: "The remote command timed out. Try again.", zhHans: "远程命令超时，请重试。", zhHant: "遠端命令逾時，請重試。" },
    { prefix: "ssh exec channel:", en: "The remote command failed. Try again.", zhHans: "远程命令执行失败，请重试。", zhHant: "遠端命令執行失敗，請重試。" },
    { prefix: "vs code is not available", en: "VS Code is not available.", zhHans: "未安装或无法使用 VS Code。", zhHant: "未安裝或無法使用 VS Code。" },
    { prefix: "create local vs code cache:", en: "Could not create a local VS Code cache.", zhHans: "无法创建本地 VS Code 缓存。", zhHant: "無法建立本機 VS Code 快取。" },
    { prefix: "create local vs code snapshot:", en: "Could not create a local VS Code snapshot.", zhHans: "无法创建本地 VS Code 快照。", zhHant: "無法建立本機 VS Code 快照。" },
    { prefix: "create local vs code download:", en: "Could not prepare a local VS Code download.", zhHans: "无法准备 VS Code 本地下载。", zhHant: "無法準備 VS Code 本機下載。" },
    { prefix: "prepare local vs code download:", en: "Could not prepare a local VS Code download.", zhHans: "无法准备 VS Code 本地下载。", zhHant: "無法準備 VS Code 本機下載。" },
    { prefix: "保存下载文件失败", en: "Could not save the download.", zhHans: "保存下载文件失败。", zhHant: "儲存下載檔案失敗。" },
    { prefix: "download remote file for vs code:", en: "Could not download the remote file for VS Code.", zhHans: "无法为 VS Code 下载远程文件。", zhHant: "無法為 VS Code 下載遠端檔案。" },
    { prefix: "verify local vs code download:", en: "Could not verify the local VS Code download.", zhHans: "无法校验 VS Code 本地下载。", zhHant: "無法校驗 VS Code 本機下載。" },
    { prefix: "finalize local vs code download:", en: "Could not finish the local VS Code download.", zhHans: "无法完成 VS Code 本地下载。", zhHant: "無法完成 VS Code 本機下載。" },
    { prefix: "local file deleted, but remote delete failed:", en: "The local cache copy was deleted, but the remote file could not be removed.", zhHans: "本地缓存已删除，但云端文件删除失败。", zhHant: "本機快取已刪除，但雲端檔案刪除失敗。" },
    { prefix: "remote file deleted, but local cache remove failed:", en: "The remote file was deleted, but the local cache copy could not be removed.", zhHans: "云端文件已删除，但本地缓存未能移除。", zhHant: "雲端檔案已刪除，但本機快取未能移除。" },
];

const workbenchNoticeIncludes: Array<{ needle: string; en: string; zhHans: string; zhHant: string }> = [
    { needle: "no such file or directory", en: "The path does not exist.", zhHans: "路径不存在。", zhHant: "路徑不存在。" },
    { needle: "permission denied", en: "Permission denied for this path.", zhHans: "没有权限读取该路径。", zhHant: "沒有權限讀取該路徑。" },
    { needle: "command not found", en: "A required command is missing.", zhHans: "缺少所需命令。", zhHant: "缺少所需命令。" },
];

function workbenchErrorText(error: unknown): string {
    if (typeof error === "string") return error.trim();
    if (error instanceof Error) return String(error.message || "").trim();
    if (error && typeof error === "object") {
        const rec = error as Record<string, unknown>;
        for (const key of ["message", "Message", "error", "Error"]) {
            if (typeof rec[key] === "string" && rec[key].trim()) return rec[key].trim();
        }
    }
    const text = String(error || "").trim();
    return text === "[object Object]" ? "" : text;
}

function normalizeWorkbenchNoticeKey(raw: string): string {
    return raw.replace(/^Error:\s*/i, "").replace(/[.。!！?？]+$/u, "").trim();
}

function formatExactWorkbenchNotice(key: string, lang: string, cloudMode: boolean): string {
    const parts = workbenchNoticeExact[key];
    if (!parts) return "";
    const text = label(lang, parts[0], parts[1], parts[2]);
    if (!cloudMode || key !== "binary files cannot be previewed") return text;
    return text + label(
        lang,
        " Double-click or use Open locally on the right-click menu.",
        "可双击或右键「在本地打开」。",
        "可按兩下或右鍵「在本機開啟」。",
    );
}

function localizeWorkbenchBrowserNotice(raw: string, lang: string, cloudMode: boolean): string {
    const text = normalizeWorkbenchNoticeKey(raw);
    if (!text) return "";
    const lower = text.toLowerCase();
    if (workbenchNoticeExact[lower]) return formatExactWorkbenchNotice(lower, lang, cloudMode);
    const lastSeg = lower.split(/:\s*/).pop()?.trim() || "";
    if (lastSeg && workbenchNoticeExact[lastSeg]) return formatExactWorkbenchNotice(lastSeg, lang, cloudMode);
    for (const row of workbenchNoticePrefixes) {
        if (lower === row.prefix || lower.startsWith(row.prefix)) return label(lang, row.en, row.zhHans, row.zhHant);
    }
    for (const row of workbenchNoticeIncludes) {
        if (lower.includes(row.needle)) return label(lang, row.en, row.zhHans, row.zhHant);
    }
    // Exec-channel failures name the session id. The interactive reconnect
    // text "SSH session not connected" stays intact so the preview can offer
    // reconnect from that exact phrase.
    if (/^ssh session \S+ (?:not found|has no handle|is closed)$/.test(lower)) {
        return label(lang, "The remote SSH session is disconnected. Reconnect remote coding.", "远程 SSH 会话已断开，请重新连接。", "遠端 SSH 工作階段已中斷，請重新連線。");
    }
    const vsCodeOpenLimit = text.match(/remote file is too large to open locally with VS Code \(limit (\d+) MB\)/i);
    if (vsCodeOpenLimit) {
        const n = vsCodeOpenLimit[1];
        return label(lang, `The remote file is too large to open locally with VS Code (limit ${n} MB).`, `远程文件过大，无法用 VS Code 在本地打开（上限 ${n} MB）。`, `遠端檔案過大，無法用 VS Code 在本機開啟（上限 ${n} MB）。`);
    }
    const vsCodeDownloadLimit = text.match(/remote file exceeds the (\d+) MB VS Code download limit/i);
    if (vsCodeDownloadLimit) {
        const n = vsCodeDownloadLimit[1];
        return label(lang, `The remote file exceeds the ${n} MB VS Code download limit.`, `远程文件超过 ${n} MB 的 VS Code 下载上限。`, `遠端檔案超過 ${n} MB 的 VS Code 下載上限。`);
    }
    const cloudFileLimit = text.match(/文件太大（(\d+) MB 上限）/);
    if (cloudFileLimit) {
        const n = cloudFileLimit[1];
        return label(lang, `The file is too large (limit ${n} MB).`, `文件太大（${n} MB 上限）。`, `檔案太大（${n} MB 上限）。`);
    }
    return text;
}

export function workspaceErrorMessage(error: unknown, cloudMode: boolean, lang: string): string {
    const localized = localizeWorkbenchBrowserNotice(workbenchErrorText(error), lang, cloudMode);
    const fallback = cloudMode
        ? label(lang, "Could not load cloud files.", "无法加载云端文件。", "無法載入雲端檔案。")
        : label(lang, "Could not load files.", "无法加载文件。", "無法載入檔案。");
    if (!localized) return fallback;
    if (!cloudMode) return localized;
    return scrubCloudWorkspaceError(localized, fallback);
}
function basename(value: string) { const clean = value.replace(/[\\/]+$/, ""); return clean.slice(Math.max(clean.lastIndexOf("/"), clean.lastIndexOf("\\")) + 1) || clean; }
function fileSize(bytes: number) { if (!Number.isFinite(bytes) || bytes < 0) return "-"; if (bytes < 1024) return `${bytes} B`; const units = ["KB", "MB", "GB", "TB"]; let value = bytes / 1024; let index = 0; while (value >= 1024 && index < 3) { value /= 1024; index++; } return `${value >= 10 ? value.toFixed(0) : value.toFixed(1)} ${units[index]}`; }
const MODIFIED_AT_FORMATTERS = new Map<string, Intl.DateTimeFormat>();
const CODE_TS_JS_EXTS = new Set(["ts", "tsx", "js", "jsx"]);
const CODE_OTHER_EXTS = new Set(["go", "rs", "py", "java", "kt", "cs", "cpp", "c", "h", "hpp", "swift", "rb", "php"]);
const DATA_EXTS = new Set(["json", "yaml", "yml", "toml", "xml", "ini", "env"]);
const TEXT_EXTS = new Set(["md", "txt", "rst", "log"]);
const MARKUP_EXTS = new Set(["html", "css", "scss", "svg"]);
const IMAGE_EXTS = new Set(["png", "jpg", "jpeg", "gif", "webp", "bmp", "ico", "tif", "tiff", "heic"]);

function modifiedAt(seconds: number, lang: string) {
    if (!Number.isFinite(seconds) || seconds <= 0) return "-";
    const locale = intlLocale(lang);
    let formatter = MODIFIED_AT_FORMATTERS.get(locale);
    if (!formatter) {
        formatter = new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "medium" });
        MODIFIED_AT_FORMATTERS.set(locale, formatter);
    }
    return formatter.format(new Date(seconds * 1000));
}
function clampMenuPosition(x: number, y: number) { return { x: Math.max(8, Math.min(x, window.innerWidth - 204)), y: Math.max(8, Math.min(y, window.innerHeight - 220)) }; }
function parentEntryPath(path: string) { const clean = path.replace(/[\\/]+$/, ""); const index = Math.max(clean.lastIndexOf("/"), clean.lastIndexOf("\\")); return index <= 0 ? "" : clean.slice(0, index); }
function entryPathContainedBy(path: string, ancestor: string) { if (!ancestor) return path === ancestor; return path === ancestor || path.startsWith(`${ancestor}/`) || path.startsWith(`${ancestor}\\`); }

export function workspaceFileIconKind(name: string): { badge: string; kind: "code" | "data" | "text" | "markup" | "file" } {
    const dot = name.lastIndexOf(".");
    const ext = dot >= 0 ? name.slice(dot + 1).toLowerCase() : name.toLowerCase();
    if (CODE_TS_JS_EXTS.has(ext)) return { badge: ext.startsWith("t") ? "TS" : "JS", kind: "code" };
    if (CODE_OTHER_EXTS.has(ext)) return { badge: ext === "cpp" ? "C+" : ext.slice(0, 2).toUpperCase(), kind: "code" };
    if (DATA_EXTS.has(ext)) return { badge: "{}", kind: "data" };
    if (TEXT_EXTS.has(ext)) return { badge: "TXT", kind: "text" };
    if (MARKUP_EXTS.has(ext)) return { badge: "<>", kind: "markup" };
    if (ext === "pdf") return { badge: "PDF", kind: "file" };
    if (ext === "zip") return { badge: "ZIP", kind: "file" };
    if (IMAGE_EXTS.has(ext)) return { badge: "IMG", kind: "file" };
    return { badge: "FILE", kind: "file" };
}

function isHiddenBrowserName(name?: string) { return Boolean(name?.trim().startsWith(".")); }
function visibleDirectoryResponse(data?: DirectoryResponse | null): DirectoryResponse {
    const entries = (data?.entries || []).filter(entry => !isHiddenBrowserName(entry.name));
    return { ...(data || {}), entries };
}
function visiblePages(source: Map<string, DirectoryResponse>) {
    const next = new Map<string, DirectoryResponse>();
    for (const [key, value] of source) next.set(key, visibleDirectoryResponse(value));
    return next;
}
function sameWorkspaceRoot(left?: string, right?: string) {
    const normalize = (value?: string) => {
        const cleaned = (value || "").trim().replace(/[\\/]+$/, "").replace(/\\/g, "/");
        return /^[a-zA-Z]:/.test(cleaned) ? cleaned.toLowerCase() : cleaned;
    };
    const a = normalize(left);
    return a !== "" && a === normalize(right);
}
function isVSCodeSourceFile(entry: DirectoryEntry) { return !entry.is_dir && ["code", "markup"].includes(workspaceFileIconKind(entry.name).kind); }
const likelyBinaryExt = new Set(["pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "odt", "ods", "odp", "png", "jpg", "jpeg", "gif", "webp", "bmp", "ico", "tif", "tiff", "heic", "zip", "7z", "rar", "tar", "gz", "tgz", "bz2", "mp3", "wav", "mp4", "mov", "avi", "mkv", "webm", "exe", "dll", "so", "dylib", "wasm", "bin", "iso", "dmg", "woff", "woff2", "ttf", "otf", "epub", "apk", "msi"]);
export function isLatexSourceName(name: string) {
    const ext = (name.toLowerCase().split(".").pop() || "");
    return ext === "tex" || ext === "latex" || ext === "ltx";
}
export function isLikelyBinaryName(name: string) {
    const dot = name.lastIndexOf(".");
    if (dot <= 0 || dot === name.length - 1) return false;
    return likelyBinaryExt.has(name.slice(dot + 1).toLowerCase());
}
function visualPreviewLanguage(name: string): "" | "pdf" | "docx" | "pptx" | "image" | "zip" {
    if (isPdfFileName(name)) return "pdf";
    if (isDocxFileName(name)) return "docx";
    if (isPptxFileName(name)) return "pptx";
    if (name.trim().toLowerCase().endsWith(".zip")) return "zip";
    // Raster pictures use the image viewer. SVG stays a text page so the
    // web frame can load it. Other archives stay on the OS path.
    if (previewAutoOpenRasterImage({ fileName: name })) return "image";
    return "";
}
function cloudEntryHint(name: string, manageFiles: boolean, lang: string): string {
    if (!manageFiles && visualPreviewLanguage(name)) {
        return label(lang, "Click to preview. Double-click to open locally", "单击预览，双击在本地打开", "按一下預覽，按兩下在本機開啟");
    }
    if (isLikelyBinaryName(name) && !manageFiles) {
        return label(lang, "Click to open locally", "单击在本地打开", "按一下在本機開啟");
    }
    return label(lang, "Double-click to open locally", "双击在本地打开", "按兩下在本機開啟");
}
/** Windows drive / UNC / POSIX absolute path check for workspace entries. */
function isAbsoluteEntryPath(path: string) {
    return /^([a-zA-Z]:[\\/]|\\\\|\/)/.test(path);
}
/**
 * Absolute path of a file in the directory the explorer actually listed.
 * A coding tab's projectPath is the task identity; the listed root is the
 * desktop or project folder the user is browsing.
 */
export function workspaceVisualAbsPath(projectPath: string, listedRoot: string, entryPath: string): string {
    if (isAbsoluteEntryPath(entryPath)) return entryPath;
    const base = (isAbsoluteEntryPath(listedRoot) ? listedRoot : projectPath).replace(/[\\/]+$/, "");
    return `${base}/${entryPath.replace(/^[\\/]+/, "")}`;
}
/**
 * True when this desktop process can open the path. A remote SSH listing on
 * Windows is a POSIX path; filepath.Abs would pin it to the current drive.
 */
export function isLocalDiskPath(path: string, platform = typeof navigator !== "undefined" ? navigator.platform : ""): boolean {
    if (/^[a-zA-Z]:[\\/]/.test(path) || path.startsWith("\\\\")) return true;
    return path.startsWith("/") && !/win/i.test(platform);
}
function isBinaryPreviewError(error: unknown) {
    const text = normalizeWorkbenchNoticeKey(workbenchErrorText(error)).toLowerCase();
    if (text === "binary files cannot be previewed") return true;
    const lastSeg = text.split(/:\s*/).pop()?.trim() || "";
    return lastSeg === "binary files cannot be previewed";
}

function fileAccentColor(name: string, theme: CodePreviewTheme, isDark: boolean): string {
    const lower = name.toLowerCase();
    const dot = lower.lastIndexOf(".");
    const ext = dot > 0 ? lower.slice(dot + 1) : "";
    if (ext === "rs") return isDark ? "#fbbf24" : "#d97706";
    if (ext === "ts" || ext === "tsx") return isDark ? "#60a5fa" : "#2563eb";
    if (ext === "js" || ext === "jsx" || ext === "mjs" || ext === "cjs") return isDark ? "#facc15" : "#ca8a04";
    if (ext === "go") return isDark ? "#38bdf8" : "#0284c7";
    if (ext === "py") return isDark ? "#2dd4bf" : "#0d9488";
    if (ext === "c" || ext === "cpp" || ext === "cc" || ext === "h" || ext === "hpp") return isDark ? "#818cf8" : "#4f46e5";
    if (ext === "json" || ext === "toml" || ext === "yaml" || ext === "yml") return isDark ? "#c084fc" : "#9333ea";
    if (ext === "md" || ext === "mdx" || ext === "txt") return isDark ? "#5eead4" : "#0f766e";
    if (ext === "html" || ext === "htm" || ext === "css" || ext === "scss" || ext === "svg") return isDark ? "#f472b6" : "#db2777";
    if (ext === "pdf") return isDark ? "#f87171" : "#dc2626";
    if (ext === "zip" || ext === "tar" || ext === "gz" || ext === "tgz" || ext === "7z") return isDark ? "#fb923c" : "#b45309";
    if (ext === "png" || ext === "jpg" || ext === "jpeg" || ext === "gif" || ext === "webp") return isDark ? "#a78bfa" : "#7c3aed";
    if (ext === "sh" || ext === "bash" || ext === "zsh" || ext === "ps1") return isDark ? "#4ade80" : "#15803d";
    if (ext === "lock" || ext === "gguf" || ext === "bin" || ext === "wasm") return theme.textMuted;
    const kind = workspaceFileIconKind(name).kind;
    return kind === "code" ? theme.syntaxKeyword : kind === "text" ? theme.syntaxString : theme.textMuted;
}

const FileIcon = React.memo(function FileIcon({ entry, theme, open }: { entry: DirectoryEntry; theme: CodePreviewTheme; open: boolean }) {
    const isDark = markdownPreviewIsDark(theme.bg);
    if (entry.is_dir) {
        const folderColor = open ? (isDark ? "#60a5fa" : "#3b82f6") : (isDark ? "#94a3b8" : "#64748b");
        return (
            <svg aria-hidden="true" viewBox="0 0 16 16" width="15" height="15" className="cpws-icon">
                {open ? (
                    <path d="M1.75 4.25c0-.69.56-1.25 1.25-1.25h2.7c.35 0 .68.15.92.41l.78.84h4.6c.69 0 1.25.56 1.25 1.25v.75H3.35a1 1 0 0 0-.96.73L1.75 9.4V4.25Zm1.6 3h10.9c.52 0 .9.49.76 1l-1.15 4.1A1.25 1.25 0 0 1 12.66 13H2.9a1.15 1.15 0 0 1-1.11-1.45l1.05-3.8A.75.75 0 0 1 3.35 7.25Z" fill={folderColor} fillOpacity={isDark ? ".24" : ".2"} stroke={folderColor} strokeWidth="1.2" strokeLinejoin="round" />
                ) : (
                    <path d="M2 4.25C2 3.56 2.56 3 3.25 3h2.7c.35 0 .68.15.92.41l.78.84h5.1c.69 0 1.25.56 1.25 1.25v6.25c0 .69-.56 1.25-1.25 1.25h-9.5C2.56 13 2 12.44 2 11.75V4.25Z" fill={folderColor} fillOpacity={isDark ? ".2" : ".16"} stroke={folderColor} strokeWidth="1.2" strokeLinejoin="round" />
                )}
            </svg>
        );
    }
    const color = fileAccentColor(entry.name, theme, isDark);
    return (
        <svg aria-hidden="true" viewBox="0 0 16 16" width="15" height="15" className="cpws-icon">
            <path d="M3.5 2.25c0-.41.34-.75.75-.75h5.2L12.75 4.8v8.95c0 .41-.34.75-.75.75H4.25a.75.75 0 0 1-.75-.75V2.25Z" fill={color} fillOpacity={isDark ? ".15" : ".10"} stroke={color} strokeWidth="1.15" strokeLinejoin="round" />
            <path d="M9.25 1.75V4.5c0 .28.22.5.5.5h2.75M5.75 8.25h4.5M5.75 10.75h3" stroke={color} strokeWidth="1.15" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
    );
});

function ChevronIcon({ expanded }: { expanded: boolean }) {
    return (
        <svg
            aria-hidden="true"
            width="12"
            height="12"
            viewBox="0 0 16 16"
            fill="none"
            className="cpws-chevron"
            data-expanded={expanded ? "true" : "false"}
        >
            <path d="M6 4.25 10 8l-4 3.75" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
    );
}

function RefreshIcon({ spinning }: { spinning: boolean }) {
    return (
        <svg
            aria-hidden="true"
            width="13"
            height="13"
            viewBox="0 0 16 16"
            fill="none"
            className={spinning ? "cpws-spin" : undefined}
        >
            <path d="M13 8a5 5 0 1 1-1.35-3.42M13 2.75v2.5h-2.5" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
    );
}

function CollapseAllIcon() {
    return (
        <svg aria-hidden="true" width="13" height="13" viewBox="0 0 16 16" fill="none">
            <path d="M4 5.5 8 2.5l4 3M4 10.5 8 13.5l4-3M3.5 8h9" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
    );
}

function CopyPathIcon({ copied }: { copied: boolean }) {
    return copied ? (
        <svg aria-hidden="true" width="13" height="13" viewBox="0 0 16 16" fill="none">
            <path d="M3.5 8.5 6.5 11.5 12.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
    ) : (
        <svg aria-hidden="true" width="13" height="13" viewBox="0 0 16 16" fill="none">
            <rect x="5.5" y="5.5" width="7.5" height="8" rx="1.5" stroke="currentColor" strokeWidth="1.3" />
            <path d="M10.5 5.5V4A1.5 1.5 0 0 0 9 2.5H4A1.5 1.5 0 0 0 2.5 4v6A1.5 1.5 0 0 0 4 11.5h1.5" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" />
        </svg>
    );
}

type VisibleRow =
    | { kind: "entry"; key: string; entry: DirectoryEntry; depth: number }
    | { kind: "error"; key: string; path: string; depth: number; message: string }
    | { kind: "loading"; key: string; path: string; depth: number }
    | { kind: "truncated"; key: string; path: string; depth: number };

const workspaceRowHeight = 24;
const workspaceVirtualThreshold = 80;
const workspaceOverscan = 6;

function flattenVisibleRows(directories: Map<string, DirectoryResponse>, expanded: Set<string>, errors: Map<string, string>, loading: Set<string>) {
    const rows: VisibleRow[] = [];
    const visit = (path: string, depth: number, ancestors: Set<string>) => {
        for (const entry of directories.get(path)?.entries || []) {
            rows.push({ kind: "entry", key: `${path}\n${entry.path}`, entry, depth });
            if (!entry.is_dir || ancestors.has(entry.path) || !expanded.has(entry.path)) continue;
            const nextAncestors = new Set(ancestors).add(entry.path);
            const error = errors.get(entry.path);
            if (error) rows.push({ kind: "error", key: `${path}\nerror:${entry.path}`, path: entry.path, depth, message: error });
            if (loading.has(entry.path) && !directories.has(entry.path)) rows.push({ kind: "loading", key: `${path}\nloading:${entry.path}`, path: entry.path, depth });
            else visit(entry.path, depth + 1, nextAncestors);
            if (directories.get(entry.path)?.truncated) rows.push({ kind: "truncated", key: `${path}\ntruncated:${entry.path}`, path: entry.path, depth });
        }
    };
    visit("", 0, new Set([""]));
    return rows;
}

const EntryRow = React.memo(function EntryRow({ entry, depth, expanded, selected, manageFiles, cloudMode, lang, theme, virtualIndex, onActivate, onDoubleClick, onContextMenu, onKeyboardMenu, onTab, onFocus, onBlur }: {
    entry: DirectoryEntry;
    depth: number;
    expanded: boolean;
    selected: boolean;
    manageFiles: boolean;
    cloudMode: boolean;
    lang: string;
    theme: CodePreviewTheme;
    virtualIndex?: number;
    onActivate: (entry: DirectoryEntry, clickCount: number) => void;
    onDoubleClick: (entry: DirectoryEntry) => void;
    onContextMenu: (entry: DirectoryEntry, x: number, y: number, trigger: HTMLButtonElement) => void;
    onKeyboardMenu: (entry: DirectoryEntry, trigger: HTMLButtonElement) => void;
    onTab: (entry: DirectoryEntry, shiftKey: boolean) => boolean;
    onFocus: (path: string) => void;
    onBlur: (path: string) => void;
}) {
    const style: React.CSSProperties = {
        display: "flex", alignItems: "center", width: "calc(100% - 12px)", margin: "0 6px", border: 0, borderRadius: 6, height: workspaceRowHeight, boxSizing: "border-box",
        padding: `0 8px 0 ${8 + depth * 16}px`, gap: 6,
        color: theme.text, textAlign: "left", cursor: "pointer", font: "inherit", fontSize: 12.5,
        ...(virtualIndex === undefined ? {} : { position: "absolute", top: virtualIndex * workspaceRowHeight, left: 0 }),
    };
    return <button type="button" className="cpws-row" data-testid={entry.is_dir ? "code-preview-workspace-directory" : "code-preview-workspace-file"} data-entry-path={entry.path}
        onClick={event => onActivate(entry, event.detail)}
        data-selected={manageFiles && selected ? "true" : undefined}
        onDoubleClick={event => { event.preventDefault(); onDoubleClick(entry); }}
        onContextMenu={event => { event.preventDefault(); onContextMenu(entry, event.clientX, event.clientY, event.currentTarget); }}
        onKeyDown={event => {
            if (event.key === "Tab") { if (onTab(entry, event.shiftKey)) event.preventDefault(); return; }
            if (event.key !== "ContextMenu" && !(event.shiftKey && event.key === "F10")) return;
            event.preventDefault();
            onKeyboardMenu(entry, event.currentTarget);
        }}
        onFocus={() => { if (virtualIndex !== undefined) onFocus(entry.path); }} onBlur={() => { if (virtualIndex !== undefined) onBlur(entry.path); }}
        aria-expanded={entry.is_dir ? expanded : undefined} aria-haspopup="menu"
        title={cloudMode && !entry.is_dir ? `${entry.path}\n${cloudEntryHint(entry.name, manageFiles, lang)}` : entry.path}
        style={style}><span className="cpws-tw" style={{ color: theme.textMuted }}>{entry.is_dir ? <ChevronIcon expanded={expanded} /> : null}</span><FileIcon entry={entry} theme={theme} open={expanded} /><span className="cpws-entry-name">{entry.name}</span></button>;
});

function CodePreviewWorkspaceImpl({ projectPath, refreshToken = 0, resetOnRefresh = false, cloudMode = false, paperWorkspace = false, hideHeader = false, hideTitle = false, manageFiles = false, onRefreshReady, cloudDownloadName = "", onDownloadReady, lang, theme, onOpenFile, onFileDeleted }: { projectPath?: string; refreshToken?: number; resetOnRefresh?: boolean; cloudMode?: boolean; paperWorkspace?: boolean; hideHeader?: boolean; hideTitle?: boolean; manageFiles?: boolean; onRefreshReady?: (refresh: () => void, refreshing: boolean) => void; cloudDownloadName?: string; onDownloadReady?: (download: (() => void) | null, downloading: boolean) => void; lang: string; theme: CodePreviewTheme; onOpenFile: (file: CodeFile) => void; onFileDeleted?: (path: string) => void }) {
    const { showConfirm } = useDialog();
    const [directories, setDirectories] = useState<Map<string, DirectoryResponse>>(new Map());
    const [expanded, setExpanded] = useState<Set<string>>(new Set([""]));
    const expandedRef = useRef(expanded);
    expandedRef.current = expanded;
    const [focusedPath, setFocusedPath] = useState("");
    const [treeMetrics, setTreeMetrics] = useState({ scrollTop: 0, viewportHeight: 480, treeTop: 0 });
    // Last metrics handed to setTreeMetrics. A layout effect below runs after
    // every render and re-measures the tree; comparing here means an unchanged
    // measurement schedules no update at all. Returning the previous state from
    // a functional update is not enough during the commit phase: React still
    // renders again, and that render re-runs the effect into an endless loop.
    const treeMetricsSnapshotRef = useRef(treeMetrics);
    const entriesRef = useRef<HTMLDivElement | null>(null);
    const treeRef = useRef<HTMLDivElement | null>(null);
    const pendingFocusRef = useRef("");
    const [loading, setLoading] = useState<Set<string>>(new Set());
    const [errors, setErrors] = useState<Map<string, string>>(new Map());
    const [root, setRoot] = useState("");
    const [rootResolved, setRootResolved] = useState(false);
    const [notice, setNotice] = useState("");
    const [noticeIsError, setNoticeIsError] = useState(false);
    const [copiedRoot, setCopiedRoot] = useState(false);
    const copyRootTimerRef = useRef<number | null>(null);
    useEffect(() => () => {
        if (copyRootTimerRef.current !== null) {
            window.clearTimeout(copyRootTimerRef.current);
        }
    }, []);
    const [menu, setMenu] = useState<ContextMenu | null>(null);
    const [selectedPath, setSelectedPath] = useState("");
    const [propertiesEntry, setPropertiesEntry] = useState<DirectoryEntry | null>(null);
    const [properties, setProperties] = useState<EntryProperties | null>(null);
    const [propertiesError, setPropertiesError] = useState("");
    const [propertiesLoading, setPropertiesLoading] = useState(false);
    const [vscodeAvailable, setVSCodeAvailable] = useState(false);
    const propertiesEntryRef = useRef(propertiesEntry);
    propertiesEntryRef.current = propertiesEntry;
    const pagesRef = useRef(new Map<string, DirectoryResponse>());
    const refreshedRef = useRef(new Map<string, number>());
    const rootRef = useRef("");
    const menuActionRef = useRef<HTMLButtonElement | null>(null);
    const menuTriggerRef = useRef<HTMLButtonElement | null>(null);
    const lastRefreshTokenRef = useRef(refreshToken);
    const versionRef = useRef(0);
    const previewRef = useRef(0);
    const propertyRef = useRef(0);
    const vscodeOpenRef = useRef(0);
    const vscodeCheckRef = useRef(0);
    const downloadRef = useRef(0);
    const exportRef = useRef(0);
    const archiveDownloadRef = useRef(0);
    const archivePendingAtStart = cloudAgentWorkspaceDownloadPending(projectPath);
    const archiveInFlightRef = useRef(Boolean(archivePendingAtStart));
    const applyArchiveResultRef = useRef<(request: number, pending: Promise<string>) => void>(() => {});
    const [exporting, setExporting] = useState(false);
    const [archiveDownloading, setArchiveDownloading] = useState(Boolean(archivePendingAtStart));
    const cloudAgentInstanceId = cloudMode ? cloudAgentInstanceIdFromProjectPath(projectPath) : "";
    const localOpenRef = useRef(0);
    const lastLocalOpenRef = useRef<{ path: string; at: number; inFlight: boolean } | null>(null);
    const inFlightRef = useRef(new Map<string, number>());

    const load = useCallback(async (path: string, force = false) => {
        if (!projectPath) return;
        const at = refreshedRef.current.get(path) || 0;
        if (!force && pagesRef.current.has(path) && Date.now() - at < cacheTtl) return;
        const version = versionRef.current;
        if (inFlightRef.current.get(path) === version) return;
        inFlightRef.current.set(path, version);
        setLoading(prev => new Set(prev).add(path));
        setErrors(prev => { const next = new Map(prev); next.delete(path); return next; });
        try {
            const data = await GetCodingWorkbenchDirectory(projectPath, path) as DirectoryResponse;
            if (version !== versionRef.current) return;
            const incomingRoot = path ? rootRef.current : String(data?.root || "");
            const rootChanged = !path && Boolean(rootRef.current) && Boolean(incomingRoot) && !sameWorkspaceRoot(rootRef.current, incomingRoot);
            const next = rootChanged ? new Map<string, DirectoryResponse>() : new Map(pagesRef.current);
            next.delete(path);
            next.set(path, visibleDirectoryResponse(data));
            pagesRef.current = boundedPages(next);
            if (rootChanged) {
                refreshedRef.current = new Map([["", Date.now()]]);
                setExpanded(new Set([""]));
                setErrors(new Map());
                setMenu(null);
                setPropertiesEntry(null);
            } else {
                refreshedRef.current.set(path, Date.now());
            }
            setDirectories(pagesRef.current);
            if (!path) {
                rootRef.current = incomingRoot;
                setRoot(incomingRoot);
                setRootResolved(true);
            }
            saveCache(projectPath, pagesRef.current, incomingRoot, refreshedRef.current);
        } catch (error) {
            if (version === versionRef.current) setErrors(prev => new Map(prev).set(path, workspaceErrorMessage(error, cloudMode, lang)));
        } finally {
            if (inFlightRef.current.get(path) === version) inFlightRef.current.delete(path);
            if (version === versionRef.current) setLoading(prev => { const next = new Set(prev); next.delete(path); return next; });
        }
    }, [cloudMode, lang, projectPath]);

    useEffect(() => () => { previewRef.current += 1; }, []);

    useEffect(() => {
        const saved = projectPath ? takeCache(projectPath) : undefined;
        const pages = saved ? boundedPages(visiblePages(saved.directories)) : new Map<string, DirectoryResponse>();
        pagesRef.current = pages;
        refreshedRef.current = saved ? new Map(saved.refreshedAt) : new Map();
        rootRef.current = saved?.root || "";
        lastRefreshTokenRef.current = refreshToken;
        versionRef.current++;
        inFlightRef.current.clear();
        previewRef.current++;
        propertyRef.current++;
        vscodeOpenRef.current++;
        downloadRef.current++;
        exportRef.current++;
        archiveDownloadRef.current++;
        archiveInFlightRef.current = false;
        setExporting(false);
        setArchiveDownloading(false);
        const pendingArchive = cloudAgentWorkspaceDownloadPending(projectPath);
        if (pendingArchive) {
            const request = ++archiveDownloadRef.current;
            archiveInFlightRef.current = true;
            setArchiveDownloading(true);
            applyArchiveResultRef.current(request, pendingArchive);
        }
        localOpenRef.current++;
        lastLocalOpenRef.current = null;
        setDirectories(pages);
        setLoading(new Set());
        setRoot(rootRef.current);
        setRootResolved(Boolean(saved));
        setExpanded(new Set([""]));
        setErrors(new Map());
        setNotice("");
        setNoticeIsError(false);
        setMenu(null);
        setSelectedPath("");
        setPropertiesEntry(null);
        setProperties(null);
        setPropertiesLoading(false);
        if (projectPath) void load("", true);
    }, [projectPath]); // eslint-disable-line react-hooks/exhaustive-deps

    // Root first, then open folders. A newer generation aborts the rest so a
    // second refresh is not stuck behind the previous folder batch.
    const reloadVisibleTree = useCallback((refreshVersion: number, visiblePaths: string[]) => {
        const previousRoot = rootRef.current;
        void (async () => {
            await load("", true);
            if (versionRef.current !== refreshVersion) return;
            // load() already replaced the tree when the live root changed.
            // Do not refresh child paths that belonged to the previous directory.
            if (previousRoot && !sameWorkspaceRoot(previousRoot, rootRef.current)) return;
            const batchSize = 3;
            for (let index = 0; index < visiblePaths.length; index += batchSize) {
                if (versionRef.current !== refreshVersion) return;
                await Promise.all(visiblePaths.slice(index, index + batchSize).map(path => load(path, true)));
            }
        })();
    }, [load]);

    useEffect(() => {
        if (!projectPath || refreshToken === lastRefreshTokenRef.current) return;
        lastRefreshTokenRef.current = refreshToken;
        versionRef.current++;
        inFlightRef.current.clear();
        // Local directory changes must not keep the previous project's files on
        // screen while the new listing is in flight. SSH reconnects keep the
        // cached tree so a dropped session does not flash an empty explorer.
        if (resetOnRefresh) {
            dropProjectCache(projectPath);
            pagesRef.current = new Map();
            refreshedRef.current = new Map();
            rootRef.current = "";
            setDirectories(pagesRef.current);
            setRoot("");
            setRootResolved(false);
            setExpanded(new Set([""]));
            setErrors(new Map());
            setMenu(null);
            setPropertiesEntry(null);
        } else {
            dropCollapsedListings(pagesRef.current, refreshedRef.current, expanded);
        }
        setLoading(new Set());
        const refreshVersion = versionRef.current;
        // The root is the user-visible confirmation of a successful reconnect,
        // so wait for it before issuing any background child refreshes. A fully
        // expanded tree must not compete with the first useful SSH response.
        const visiblePaths = resetOnRefresh ? [] : Array.from(expanded).filter(path => path && pagesRef.current.has(path));
        reloadVisibleTree(refreshVersion, visiblePaths);
    }, [projectPath, refreshToken, resetOnRefresh, load, reloadVisibleTree]); // eslint-disable-line react-hooks/exhaustive-deps

    // A manual refresh is an explicit request for newer data. Give it a new
    // generation so it can supersede a slow or stuck remote directory request
    // instead of being silently ignored by the in-flight de-duplication guard.
    // Collapsed folders are dropped: their 15s cache would hide the pull the
    // user just asked for until they waited out the TTL.
    const refreshRoot = useCallback(() => {
        versionRef.current++;
        inFlightRef.current.clear();
        setLoading(new Set());
        dropCollapsedListings(pagesRef.current, refreshedRef.current, expanded);
        const visiblePaths = Array.from(expanded).filter(path => path && pagesRef.current.has(path));
        reloadVisibleTree(versionRef.current, visiblePaths);
    }, [expanded, reloadVisibleTree]);

    // Compile writes the PDF next to the sources. Reload the listing when that
    // finishes so the new file shows up without a manual refresh.
    useEffect(() => {
        if (!paperWorkspace || !projectPath) return;
        const stop = EventsOn("latex-preview-progress", ((data: { phase?: string }) => {
            const phase = String(data?.phase || "");
            if (phase !== "ready" && phase !== "error") return;
            refreshRoot();
        }) as (...args: unknown[]) => void);
        return typeof stop === "function" ? stop : undefined;
    }, [paperWorkspace, projectPath, refreshRoot]);

    // When the header row is hidden, the host panel hosts the refresh button,
    // so hand it both the refresh callback and the root-loading state (the
    // hidden button used to carry aria-busy for this).
    const rootRefreshing = loading.has("");
    useEffect(() => {
        onRefreshReady?.(refreshRoot, rootRefreshing);
    }, [onRefreshReady, refreshRoot, rootRefreshing]);

    const refreshVSCodeAvailability = useCallback(() => {
        const request = ++vscodeCheckRef.current;
        void Promise.resolve().then(() => IsCodingWorkbenchVSCodeAvailable()).then(value => { if (request === vscodeCheckRef.current) setVSCodeAvailable(value === true); }).catch(() => { if (request === vscodeCheckRef.current) setVSCodeAvailable(false); });
    }, []);
    useEffect(() => {
        if (cloudMode) {
            setVSCodeAvailable(false);
            return;
        }
        refreshVSCodeAvailability();
    }, [cloudMode, refreshVSCodeAvailability]);

    useEffect(() => {
        if (!notice || noticeIsError) return;
        const timer = window.setTimeout(() => setNotice(""), noticeAutoDismissMs);
        return () => window.clearTimeout(timer);
    }, [notice, noticeIsError]);

    const closeMenu = useCallback((restoreFocus = false) => { setMenu(null); if (restoreFocus) window.requestAnimationFrame(() => menuTriggerRef.current?.focus()); }, []);
    const openMenu = useCallback((entry: DirectoryEntry, x: number, y: number, trigger: HTMLButtonElement) => { menuTriggerRef.current = trigger; if (manageFiles) setSelectedPath(entry.path); setMenu({ entry, ...clampMenuPosition(x, y) }); }, [manageFiles]);
    useEffect(() => {
        if (!menu) return;
        const focus = window.setTimeout(() => menuActionRef.current?.focus(), 0);
        const close = (event: MouseEvent) => { if (!(event.target instanceof Element) || !event.target.closest('[data-testid="code-preview-workspace-context-menu"]')) closeMenu(); };
        const onKeyDown = (event: KeyboardEvent) => { if (event.key === "Escape") { event.preventDefault(); closeMenu(true); } };
        // Capture so a dialog that stops bubbling mousedown still dismisses the menu.
        window.addEventListener("mousedown", close, true);
        window.addEventListener("keydown", onKeyDown);
        return () => { window.clearTimeout(focus); window.removeEventListener("mousedown", close, true); window.removeEventListener("keydown", onKeyDown); };
    }, [closeMenu, menu]);
    useEffect(() => {
        if (!manageFiles || !propertiesEntry) return;
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key !== "Escape" || event.isComposing || event.keyCode === 229) return;
            if (document.querySelector(".custom-dialog")) return;
            event.preventDefault();
            propertyRef.current++;
            setPropertiesEntry(null);
            setPropertiesLoading(false);
        };
        window.addEventListener("keydown", onKeyDown);
        return () => window.removeEventListener("keydown", onKeyDown);
    }, [manageFiles, propertiesEntry]);

    const toggle = useCallback((entry: DirectoryEntry) => { const next = new Set(expandedRef.current); const willOpen = !next.has(entry.path); willOpen ? next.add(entry.path) : next.delete(entry.path); expandedRef.current = next; setExpanded(next); if (willOpen) void load(entry.path); }, [load]);
    const openLocally = useCallback(async (entry: DirectoryEntry) => {
        if (!projectPath || !cloudMode || entry.is_dir) return;
        const now = Date.now();
        const recent = lastLocalOpenRef.current;
        if (recent && recent.path === entry.path && (recent.inFlight || now - recent.at < localOpenCoalesceMs)) return;
        lastLocalOpenRef.current = { path: entry.path, at: now, inFlight: true };
        const version = versionRef.current;
        const request = ++localOpenRef.current;
        previewRef.current++;
        setNotice("");
        setNoticeIsError(false);
        try {
            await OpenCodingWorkbenchFileLocally(projectPath, entry.path);
            if (request === localOpenRef.current && lastLocalOpenRef.current?.path === entry.path) {
                lastLocalOpenRef.current = { path: entry.path, at: Date.now(), inFlight: false };
            }
        } catch (error) {
            if (request === localOpenRef.current && lastLocalOpenRef.current?.path === entry.path) lastLocalOpenRef.current = null;
            if (version === versionRef.current && request === localOpenRef.current) {
                setNoticeIsError(true);
                setNotice(workspaceErrorMessage(error, cloudMode, lang));
            }
        }
    }, [cloudMode, lang, projectPath]);
    const openFile = useCallback(async (entry: DirectoryEntry) => {
        if (!projectPath) return;
        const visualLanguage = visualPreviewLanguage(entry.name);
        if (visualLanguage) {
            const listedPath = workspaceVisualAbsPath(projectPath, rootRef.current, entry.path);
            const listedIsLocal = isLocalDiskPath(listedPath);
            // A remote POSIX pdf, picture, or ZIP is not a local file. Cloud
            // pdf/docx/pptx/images/zips and local files open in the viewer. The
            // cloud-agent jail has no disk path, so those bytes are cached first.
            const openHere = cloudMode || (visualLanguage !== "pdf" && visualLanguage !== "image" && visualLanguage !== "zip") || listedIsLocal;
            if (openHere) {
                const request = ++previewRef.current;
                const openGen = cloudMode ? cloudAgentPreviewOpenGeneration(projectPath) : 0;
                setNotice("");
                setNoticeIsError(false);
                let absPath = listedIsLocal
                    ? listedPath
                    : (cloudMode ? "" : workspaceVisualAbsPath(projectPath, "", entry.path));
                if (cloudMode && !listedIsLocal) {
                    try {
                        absPath = await materializeCloudAgentPreviewFile(projectPath, entry.path);
                    } catch {
                        if (request !== previewRef.current || cloudAgentPreviewOpenGeneration(projectPath) !== openGen) return;
                        void openLocally(entry);
                        return;
                    }
                    if (request !== previewRef.current || cloudAgentPreviewOpenGeneration(projectPath) !== openGen) return;
                }
                // A restored read-only cache or a nested folder can resolve to
                // another directory. Open the file the download wrote, then stamp it.
                let previewRevision = "";
                if (cloudMode && listedIsLocal) {
                    try {
                        const props = await prepareCloudWorkspacePreviewFile(projectPath, entry.path);
                        if (request !== previewRef.current || cloudAgentPreviewOpenGeneration(projectPath) !== openGen) return;
                        const preparedPath = String(props?.abs_path || "").trim();
                        previewRevision = cloudCachePreviewRevision(props);
                        if (!previewRevision || !isLocalDiskPath(preparedPath)) {
                            if (visualLanguage === "zip") {
                                void openLocally(entry);
                                return;
                            }
                            setNoticeIsError(true);
                            setNotice(workspaceErrorMessage(new Error("cloud workspace file is not in the local cache"), cloudMode, lang));
                            return;
                        }
                        absPath = preparedPath;
                    } catch (error) {
                        if (request !== previewRef.current || cloudAgentPreviewOpenGeneration(projectPath) !== openGen) return;
                        if (visualLanguage === "zip") {
                            void openLocally(entry);
                            return;
                        }
                        setNoticeIsError(true);
                        setNotice(workspaceErrorMessage(error, cloudMode, lang));
                        return;
                    }
                }
                if (request !== previewRef.current || (cloudMode && cloudAgentPreviewOpenGeneration(projectPath) !== openGen)) return;
                // A local picture or ZIP keeps one path across saves. The viewer
                // reloads only when this stamp changes, so the click has to
                // read the file it is about to open.
                if ((visualLanguage === "image" || visualLanguage === "zip") && !cloudMode && listedIsLocal) {
                    try {
                        const props = await GetCodingWorkbenchEntryProperties(projectPath, entry.path) as EntryProperties;
                        if (request !== previewRef.current) return;
                        const stamped = cloudCachePreviewRevision(props);
                        if (stamped) previewRevision = stamped;
                    } catch {
                        if (request !== previewRef.current) return;
                    }
                }
                if (absPath) {
                    onOpenFile({
                        filePath: entry.path,
                        fileName: entry.name,
                        absPath,
                        content: "",
                        language: visualLanguage,
                        opType: "read",
                        updatedAt: Date.now(),
                        ...(previewRevision ? { previewRevision } : {}),
                    });
                    return;
                }
            }
        }
        if (cloudMode && isLikelyBinaryName(entry.name)) {
            void openLocally(entry);
            return;
        }
        const version = versionRef.current;
        const request = ++previewRef.current;
        setNotice("");
        setNoticeIsError(false);
        try {
            const data = await GetCodingWorkbenchFilePreview(projectPath, entry.path) as FilePreviewResponse;
            if (version !== versionRef.current || request !== previewRef.current) return;
            const openedPath = String(data?.path || entry.path);
            const latexEdit = (cloudMode || paperWorkspace) && isLatexSourceName(entry.name);
            onOpenFile({ filePath: openedPath, fileName: basename(openedPath), absPath: latexEdit || cloudMode ? undefined : (data?.abs_path || undefined), content: String(data?.content || ""), language: latexEdit ? "latex" : String(data?.language || "plaintext"), opType: "read", updatedAt: Date.now(), previewTruncated: data?.truncated === true, latexWorkbench: latexEdit || undefined, projectPath: latexEdit ? projectPath : undefined });
        } catch (error) {
            if (version !== versionRef.current || request !== previewRef.current) return;
            if (cloudMode && isBinaryPreviewError(error)) {
                void openLocally(entry);
                return;
            }
            setNoticeIsError(true);
            setNotice(workspaceErrorMessage(error, cloudMode, lang));
        }
    }, [cloudMode, lang, onOpenFile, openLocally, paperWorkspace, projectPath]);
    const openProperties = useCallback(async (entry: DirectoryEntry) => { if (!projectPath) return; const version = versionRef.current; const request = ++propertyRef.current; setPropertiesEntry(entry); setProperties(null); setPropertiesError(""); setPropertiesLoading(true); try { const data = await GetCodingWorkbenchEntryProperties(projectPath, entry.path) as EntryProperties; if (version === versionRef.current && request === propertyRef.current) setProperties(data || {}); } catch (error) { if (version === versionRef.current && request === propertyRef.current) setPropertiesError(workspaceErrorMessage(error, cloudMode, lang)); } finally { if (version === versionRef.current && request === propertyRef.current) setPropertiesLoading(false); } }, [cloudMode, lang, projectPath]);
    const openVSCode = useCallback(async (entry: DirectoryEntry) => { if (!projectPath) return; const version = versionRef.current; const request = ++vscodeOpenRef.current; setNotice(""); setNoticeIsError(false); try { const localRemoteCopy = await OpenCodingWorkbenchFileInVSCode(projectPath, entry.path); if (version === versionRef.current && request === vscodeOpenRef.current && localRemoteCopy) setNotice(label(lang, "Remote file downloaded to a local temporary copy and opened in VS Code. Changes there do not sync back automatically.", "远程文件已下载到本地临时副本，并在 VS Code 中打开；其中的修改不会自动同步回远程。", "遠端檔案已下載至本機暫存副本，並在 VS Code 中開啟；其中的修改不會自動同步回遠端。")); } catch (error) { if (version === versionRef.current && request === vscodeOpenRef.current) { setNoticeIsError(true); setNotice(workspaceErrorMessage(error, cloudMode, lang)); } } }, [cloudMode, lang, projectPath]);
    const downloadEntry = useCallback(async (entry: DirectoryEntry) => {
        if (!projectPath || !cloudMode) return;
        const request = ++downloadRef.current;
        setNotice("");
        setNoticeIsError(false);
        try {
            const dest = String(await DownloadCodingWorkbenchEntry(projectPath, entry.path) || "").trim();
            if (request !== downloadRef.current) return;
            if (!dest) return;
            setNotice(label(lang, `Saved to ${dest}`, `已保存到 ${dest}`, `已儲存到 ${dest}`));
        } catch (error) {
            if (request === downloadRef.current) {
                setNoticeIsError(true);
                setNotice(workspaceErrorMessage(error, cloudMode, lang));
            }
        }
    }, [cloudMode, lang, projectPath]);
    const forgetDeletedEntry = useCallback((entry: DirectoryEntry, taskPath: string) => {
        const parent = parentEntryPath(entry.path);
        const next = new Map(pagesRef.current);
        const page = next.get(parent);
        if (page?.entries) next.set(parent, { ...page, entries: page.entries.filter(item => item.path !== entry.path && !entryPathContainedBy(item.path, entry.path)) });
        if (entry.is_dir) {
            for (const key of [...next.keys()]) {
                if (entryPathContainedBy(key, entry.path)) next.delete(key);
            }
        }
        pagesRef.current = next;
        setDirectories(next);
        setErrors(prev => {
            let changed = false;
            const errorsNext = new Map(prev);
            for (const key of errorsNext.keys()) {
                if (entryPathContainedBy(key, entry.path)) {
                    errorsNext.delete(key);
                    changed = true;
                }
            }
            return changed ? errorsNext : prev;
        });
        setLoading(prev => {
            let changed = false;
            const loadingNext = new Set(prev);
            for (const key of loadingNext) {
                if (entryPathContainedBy(key, entry.path)) {
                    loadingNext.delete(key);
                    changed = true;
                }
            }
            return changed ? loadingNext : prev;
        });
        if (entry.is_dir) {
            setExpanded(prev => {
                const expandedNext = new Set(prev);
                for (const key of expandedNext) {
                    if (entryPathContainedBy(key, entry.path)) expandedNext.delete(key);
                }
                return expandedNext;
            });
        }
        if (taskPath) saveCache(taskPath, next, rootRef.current, refreshedRef.current);
        const currentProperties = propertiesEntryRef.current;
        if (currentProperties && entryPathContainedBy(currentProperties.path, entry.path)) {
            propertyRef.current++;
            setPropertiesEntry(null);
            setProperties(null);
            setPropertiesLoading(false);
            setPropertiesError("");
        }
    }, []);
    const deleteEntry = useCallback(async (entry: DirectoryEntry) => {
        if (!projectPath || !cloudMode) return;
        const taskPath = projectPath;
        const version = versionRef.current;
        const confirmed = await showConfirm(
            entry.is_dir
                ? label(lang, `Delete folder “${entry.name}” and all of its contents? This removes the local cache and the remote cloud files. This cannot be undone.`, `删除文件夹「${entry.name}」及其全部内容？将同时删除本地缓存和云端文件，此操作不可撤销。`, `刪除資料夾「${entry.name}」及其全部內容？將同時刪除本機快取和雲端檔案，此操作不可復原。`)
                : label(lang, `Delete “${entry.name}”? This removes the local cache copy and the remote cloud file. This cannot be undone.`, `删除「${entry.name}」？将同时删除本地缓存和云端文件，此操作不可撤销。`, `刪除「${entry.name}」？將同時刪除本機快取和雲端檔案，此操作不可復原。`),
            entry.is_dir ? label(lang, "Delete folder", "删除文件夹", "刪除資料夾") : label(lang, "Delete file", "删除文件", "刪除檔案"),
            { confirmText: label(lang, "Delete", "删除", "刪除"), cancelText: label(lang, "Cancel", "取消", "取消"), confirmVariant: "danger" },
        );
        if (!confirmed) return;
        if (version === versionRef.current) {
            setNotice("");
            setNoticeIsError(false);
        }
        try {
            await DeleteCodingWorkbenchEntry(taskPath, entry.path);
            if (version !== versionRef.current) return;
            forgetDeletedEntry(entry, taskPath);
            setSelectedPath(prev => (prev && entryPathContainedBy(prev, entry.path) ? "" : prev));
            onFileDeleted?.(entry.path);
        } catch (error) {
            if (version !== versionRef.current) return;
            setNoticeIsError(true);
            setNotice(workspaceErrorMessage(error, cloudMode, lang));
            void load(parentEntryPath(entry.path), true);
        }
    }, [cloudMode, forgetDeletedEntry, lang, load, onFileDeleted, projectPath, showConfirm]);

    const exportSubmission = useCallback(async () => {
        if (!projectPath || exporting) return;
        const request = ++exportRef.current;
        setExporting(true);
        setNotice("");
        setNoticeIsError(false);
        try {
            const dest = String(await ExportLatexSubmissionZip(projectPath) || "").trim();
            if (request !== exportRef.current) return;
            if (!dest) return;
            setNotice(label(lang, `Submission package saved to ${dest}`, `投稿包已保存到 ${dest}`, `投稿包已儲存到 ${dest}`));
        } catch (error) {
            if (request === exportRef.current) {
                setNoticeIsError(true);
                setNotice(workspaceErrorMessage(error, cloudMode, lang));
            }
        } finally {
            if (request === exportRef.current) setExporting(false);
        }
    }, [cloudMode, exporting, lang, projectPath]);
    // The files dialog hides this tree's header and paints the pack result on
    // its own bar. Repeating it here stacks a second "Saved to" line.
    const archiveNoticeInTree = !(manageFiles && hideHeader);
    const applyArchiveResult = useCallback((request: number, pending: Promise<string>) => {
        void pending.then(
            (dest) => {
                if (request !== archiveDownloadRef.current) return;
                if (!dest || !archiveNoticeInTree) return;
                setNoticeIsError(false);
                setNotice(label(lang, `Saved to ${dest}`, `已保存到 ${dest}`, `已儲存到 ${dest}`));
            },
            (error: unknown) => {
                if (request !== archiveDownloadRef.current) return;
                if (!archiveNoticeInTree) return;
                setNoticeIsError(true);
                setNotice(workspaceErrorMessage(error, true, lang));
            },
        ).finally(() => {
            if (request !== archiveDownloadRef.current) return;
            archiveInFlightRef.current = false;
            setArchiveDownloading(false);
        });
    }, [archiveNoticeInTree, lang]);
    applyArchiveResultRef.current = applyArchiveResult;
    const downloadWorkspaceArchive = useCallback(() => {
        if (!projectPath || !cloudAgentInstanceId || archiveInFlightRef.current) return;
        archiveInFlightRef.current = true;
        const request = ++archiveDownloadRef.current;
        setArchiveDownloading(true);
        setNotice("");
        setNoticeIsError(false);
        applyArchiveResult(request, downloadCloudAgentProjectWorkspace(projectPath, cloudDownloadName));
    }, [applyArchiveResult, cloudAgentInstanceId, cloudDownloadName, projectPath]);
    useLayoutEffect(() => {
        onDownloadReady?.(cloudAgentInstanceId ? downloadWorkspaceArchive : null, archiveDownloading);
    }, [archiveDownloading, cloudAgentInstanceId, downloadWorkspaceArchive, onDownloadReady]);
    const cloudDownloadButton = cloudAgentInstanceId ? (
        <button type="button" data-testid="code-preview-workspace-download-all" onDoubleClick={(event) => event.stopPropagation()} aria-label={label(lang, "Download all cloud files (.tar.gz)", "下载全部云端文件（.tar.gz）", "下載全部雲端檔案（.tar.gz）")} title={label(lang, "Pack the whole cloud directory as .tar.gz and download it", "将整个云端目录打包为 .tar.gz 下载", "將整個雲端目錄打包為 .tar.gz 下載")} aria-busy={archiveDownloading} disabled={!projectPath || archiveDownloading} onClick={() => void downloadWorkspaceArchive()} style={{ marginLeft: paperWorkspace ? 0 : "auto", border: 0, borderRadius: 4, padding: "2px 5px", background: "transparent", color: theme.tabActiveText, cursor: projectPath && !archiveDownloading ? "pointer" : "default", font: "inherit", lineHeight: 1.2, flexShrink: 0, opacity: archiveDownloading ? 0.55 : 1 }}>{archiveDownloading ? label(lang, "Downloading…", "下载中…", "下載中…") : label(lang, "Download", "下载", "下載")}</button>
    ) : null;
    const exportButton = paperWorkspace ? (
        <button type="button" data-testid="code-preview-workspace-export-zip" disabled={!projectPath || exporting} aria-busy={exporting} title={label(lang, "Zip sources, figures, bibliography and PDF for submission", "打包源文件、图片、参考文献和 PDF，用于投稿", "打包原始檔、圖片、參考文獻和 PDF，用於投稿")} onClick={() => void exportSubmission()} style={{ marginLeft: "auto", border: `1px solid ${theme.border}`, borderRadius: 4, padding: "2px 8px", background: theme.tabBg, color: theme.tabActiveText, cursor: projectPath && !exporting ? "pointer" : "default", font: "inherit", fontSize: 12, lineHeight: 1.2, flexShrink: 0 }}>{exporting ? label(lang, "Exporting...", "导出中...", "匯出中...") : label(lang, "Export submission zip", "导出投稿包", "匯出投稿包")}</button>
    ) : null;

    const handleEntryDoubleClick = useCallback((entry: DirectoryEntry) => {
        if (entry.is_dir || !cloudMode) return;
        void openLocally(entry);
    }, [cloudMode, openLocally]);

    const handleEntryActivate = useCallback((entry: DirectoryEntry, clickCount: number) => {
        if (manageFiles && entry.is_dir && clickCount > 1) return;
        if (manageFiles) setSelectedPath(entry.path);
        if (entry.is_dir) { toggle(entry); return; }
        if (manageFiles) return;
        void openFile(entry);
    }, [manageFiles, openFile, toggle]);
    const handleEntryContextMenu = useCallback((entry: DirectoryEntry, x: number, y: number, trigger: HTMLButtonElement) => {
        if (isVSCodeSourceFile(entry)) refreshVSCodeAvailability();
        openMenu(entry, x, y, trigger);
    }, [openMenu, refreshVSCodeAvailability]);
    const handleEntryKeyboardMenu = useCallback((entry: DirectoryEntry, trigger: HTMLButtonElement) => {
        if (isVSCodeSourceFile(entry)) refreshVSCodeAvailability();
        const bounds = trigger.getBoundingClientRect();
        openMenu(entry, bounds.left + Math.min(bounds.width / 2, 40), bounds.top + Math.min(bounds.height, 36), trigger);
    }, [openMenu, refreshVSCodeAvailability]);
    const handleEntryFocus = useCallback((path: string) => setFocusedPath(path), []);
    const handleEntryBlur = useCallback((path: string) => setFocusedPath(current => current === path ? "" : current), []);
    const retryDirectory = useCallback((path: string) => { void load(path, true); }, [load]);
    const visibleRows = useMemo(() => flattenVisibleRows(directories, expanded, errors, loading), [directories, errors, expanded, loading]);
    const virtualized = visibleRows.length > workspaceVirtualThreshold && !visibleRows.some(row => row.kind === "error");
    const virtualizedRef = useRef(virtualized);
    virtualizedRef.current = virtualized;
    const updateTreeMetrics = useCallback(() => {
        const scroller = entriesRef.current;
        if (!scroller) return;
        const next = { scrollTop: scroller.scrollTop, viewportHeight: scroller.clientHeight || 480, treeTop: treeRef.current?.offsetTop || 0 };
        const current = treeMetricsSnapshotRef.current;
        if (current.scrollTop === next.scrollTop && current.viewportHeight === next.viewportHeight && current.treeTop === next.treeTop) return;
        // Skip React re-renders while scrolling within the exact same virtualized
        // row window (same viewport/treeTop and same [windowStart, windowEnd]).
        const prevStart = Math.max(0, Math.floor((current.scrollTop - current.treeTop) / workspaceRowHeight) - workspaceOverscan);
        const nextStart = Math.max(0, Math.floor((next.scrollTop - next.treeTop) / workspaceRowHeight) - workspaceOverscan);
        const prevSpan = Math.ceil(current.viewportHeight / workspaceRowHeight) + workspaceOverscan * 2;
        const nextSpan = Math.ceil(next.viewportHeight / workspaceRowHeight) + workspaceOverscan * 2;
        treeMetricsSnapshotRef.current = next;
        if (current.viewportHeight === next.viewportHeight && current.treeTop === next.treeTop && prevStart === nextStart && prevSpan === nextSpan) {
            return;
        }
        setTreeMetrics(next);
    }, []);
    const handleEntriesScroll = useCallback(() => {
        if (!virtualizedRef.current) return;
        updateTreeMetrics();
    }, [updateTreeMetrics]);
    useLayoutEffect(() => {
        if (!virtualized) return undefined;
        updateTreeMetrics();
        const scroller = entriesRef.current;
        if (!scroller) return undefined;
        const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(updateTreeMetrics);
        observer?.observe(scroller);
        window.addEventListener("resize", updateTreeMetrics);
        return () => {
            observer?.disconnect();
            window.removeEventListener("resize", updateTreeMetrics);
        };
    }, [updateTreeMetrics, virtualized]);
    const windowStart = virtualized ? Math.max(0, Math.floor((treeMetrics.scrollTop - treeMetrics.treeTop) / workspaceRowHeight) - workspaceOverscan) : 0;
    const windowEnd = virtualized ? Math.min(visibleRows.length, windowStart + Math.ceil(treeMetrics.viewportHeight / workspaceRowHeight) + workspaceOverscan * 2) : visibleRows.length;
    const visibleRowsRef = useRef(visibleRows);
    visibleRowsRef.current = visibleRows;
    const renderedRangeRef = useRef({ start: windowStart, end: windowEnd, virtualized });
    renderedRangeRef.current = { start: windowStart, end: windowEnd, virtualized };
    const treeMetricsRef = useRef(treeMetrics);
    treeMetricsRef.current = treeMetrics;
    const handleEntryTab = useCallback((entry: DirectoryEntry, shiftKey: boolean) => {
        const range = renderedRangeRef.current;
        if (!range.virtualized) return false;
        const rows = visibleRowsRef.current;
        const current = rows.findIndex(row => row.kind === "entry" && row.entry.path === entry.path);
        if (current < 0) return false;
        let target = current + (shiftKey ? -1 : 1);
        while (rows[target] && rows[target].kind !== "entry") target += shiftKey ? -1 : 1;
        const targetRow = rows[target];
        if (!targetRow || targetRow.kind !== "entry" || (target >= range.start && target < range.end)) return false;
        pendingFocusRef.current = targetRow.entry.path;
        const metrics = treeMetricsRef.current;
        const scroller = entriesRef.current;
        if (!scroller) return false;
        scroller.scrollTop = Math.max(0, metrics.treeTop + target * workspaceRowHeight - (shiftKey ? 0 : metrics.viewportHeight - workspaceRowHeight));
        updateTreeMetrics();
        return true;
    }, [updateTreeMetrics]);
    useLayoutEffect(() => {
        if (virtualized) updateTreeMetrics();
        const pending = pendingFocusRef.current;
        if (!pending || !treeRef.current) return;
        const target = Array.from(treeRef.current.querySelectorAll<HTMLButtonElement>("[data-entry-path]")).find(button => button.dataset.entryPath === pending);
        if (!target) return;
        pendingFocusRef.current = "";
        target.focus();
    }, [updateTreeMetrics, virtualized, visibleRows.length, windowStart, windowEnd]);
    const renderedIndexes = useMemo(() => {
        if (!virtualized) return visibleRows.map((_, index) => index);
        const indexes = new Set<number>();
        for (let index = windowStart; index < windowEnd; index++) indexes.add(index);
        for (const path of [focusedPath, menu?.entry.path]) {
            if (!path) continue;
            const index = visibleRows.findIndex(row => row.kind === "entry" && row.entry.path === path);
            if (index >= 0) indexes.add(index);
        }
        return Array.from(indexes).sort((a, b) => a - b);
    }, [focusedPath, menu?.entry.path, virtualized, visibleRows, windowEnd, windowStart]);
    const renderedEntries = renderedIndexes.map(index => {
        const row = visibleRows[index];
        const position = virtualized ? { position: "absolute" as const, top: index * workspaceRowHeight, left: 0, width: "100%", height: workspaceRowHeight, boxSizing: "border-box" as const } : undefined;
        if (row.kind === "entry") return <EntryRow key={row.key} entry={row.entry} depth={row.depth} expanded={expanded.has(row.entry.path)} selected={selectedPath === row.entry.path} manageFiles={manageFiles} cloudMode={cloudMode} lang={lang} theme={theme} virtualIndex={virtualized ? index : undefined} onActivate={handleEntryActivate} onDoubleClick={handleEntryDoubleClick} onContextMenu={handleEntryContextMenu} onKeyboardMenu={handleEntryKeyboardMenu} onTab={handleEntryTab} onFocus={handleEntryFocus} onBlur={handleEntryBlur} />;
        if (row.kind === "error") return <DirectoryLoadError key={row.key} message={row.message} depth={row.depth} lang={lang} theme={theme} onRetry={() => retryDirectory(row.path)} />;
        if (row.kind === "loading") return <div key={row.key} style={position}><DirectoryLoading depth={row.depth} lang={lang} theme={theme} /></div>;
        return <div key={row.key} style={{ paddingLeft: 32 + row.depth * 16, color: theme.textMuted, fontSize: 11, ...position }}>{label(lang, "Showing the first 500 items.", "仅显示前 500 个项目。", "僅顯示前 500 個項目。")}</div>;
    });

    if (!projectPath) return <div data-testid="code-preview-workspace-status">{cloudMode ? label(lang, "Cloud workspace unavailable", "云端工作区不可用", "雲端工作區無法使用") : label(lang, "Working directory unavailable", "工作目录不可用", "工作目錄無法使用")}</div>;
    const rootError = errors.get("");
    const rootLabel = cloudMode
        ? (rootResolved ? label(lang, "Cloud files", "云端文件", "雲端檔案") : label(lang, "Loading cloud files...", "正在加载云端文件...", "正在載入雲端檔案..."))
        : (root || (rootResolved ? label(lang, "Working directory", "工作目录", "工作目錄") : label(lang, "Resolving directory...", "正在定位目录...", "正在定位目錄...")));
    const propertiesPanel = propertiesEntry ? <Properties entry={propertiesEntry} properties={properties} loading={propertiesLoading} error={propertiesError} lang={lang} theme={theme} hideAbsPath={cloudMode} onClose={() => { propertyRef.current++; setPropertiesEntry(null); setPropertiesLoading(false); }} /> : null;
    const canCopyRoot = !cloudMode && Boolean(root);
    const canCollapseAll = expanded.size > 1;
    const handleCopyRoot = () => {
        if (!root) return;
        try {
            void navigator.clipboard?.writeText(root);
            setCopiedRoot(true);
            if (copyRootTimerRef.current !== null) {
                window.clearTimeout(copyRootTimerRef.current);
            }
            copyRootTimerRef.current = window.setTimeout(() => {
                copyRootTimerRef.current = null;
                setCopiedRoot(false);
            }, 1500);
        } catch {
            // Clipboard unavailable in restricted environment
        }
    };
    return <div data-testid="code-preview-workspace" data-cloud-mode={cloudMode ? "true" : undefined} data-manage-files={manageFiles ? "true" : undefined} style={{ display: "flex", flexDirection: "column", height: "100%", background: theme.bg, ["--cpws-row-hover" as string]: theme.tabHoverBg, ["--cpws-row-accent" as string]: theme.syntaxKeyword, ["--cpp-hover-bg" as string]: theme.tabHoverBg }}>{!hideHeader ? <div data-testid="code-preview-workspace-header" style={{ display: "flex", alignItems: "center", gap: 6, boxSizing: "border-box", height: 42, minWidth: 0, flexShrink: 0, overflow: "hidden", padding: "0 12px", borderBottom: `1px solid ${theme.border}`, background: theme.bg, color: theme.textMuted, fontSize: 12, ["--wails-draggable" as string]: "no-drag" }}>{hideTitle ? null : <strong style={{ color: theme.tabActiveText, fontWeight: 600, flexShrink: 0, lineHeight: 1.2 }}>{cloudMode ? label(lang, "Cloud workspace", "云端工作区", "雲端工作區") : label(lang, "WORKING DIRECTORY", "工作目录", "工作目錄")}</strong>}<span data-testid="code-preview-workspace-root-label" title={rootLabel} style={{ overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap", minWidth: 0, flex: "1 1 auto", color: rootResolved ? theme.textMuted : theme.lineNumText, fontSize: rootResolved ? 11.5 : 10.5, fontFamily: !cloudMode && rootResolved ? "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace" : "inherit", fontWeight: 400, lineHeight: 1.3 }}>{rootLabel}</span>{canCopyRoot ? <button type="button" className="cpp-icon-btn" aria-label={label(lang, "Copy path", "复制路径", "複製路徑")} title={copiedRoot ? label(lang, "Copied", "已复制", "已複製") : label(lang, "Copy path", "复制路径", "複製路徑")} onClick={handleCopyRoot} style={{ display: "inline-flex", alignItems: "center", justifyContent: "center", width: 24, height: 24, border: 0, borderRadius: 6, padding: 0, color: copiedRoot ? theme.diffAddText : theme.textMuted, cursor: "pointer", flexShrink: 0, transition: "background 120ms ease, color 120ms ease" }}><CopyPathIcon copied={copiedRoot} /></button> : null}{canCollapseAll ? <button type="button" className="cpp-icon-btn" aria-label={label(lang, "Collapse all folders", "折叠全部文件夹", "折疊全部資料夾")} title={label(lang, "Collapse all folders", "折叠全部文件夹", "折疊全部資料夾")} onClick={() => setExpanded(new Set([""]))} style={{ display: "inline-flex", alignItems: "center", justifyContent: "center", width: 24, height: 24, border: 0, borderRadius: 6, padding: 0, color: theme.textMuted, cursor: "pointer", flexShrink: 0, transition: "background 120ms ease, color 120ms ease" }}><CollapseAllIcon /></button> : null}{exportButton}{cloudDownloadButton}<button type="button" className="cpp-icon-btn" aria-label={cloudMode ? label(lang, "Refresh cloud files", "刷新云端文件", "重新整理雲端檔案") : label(lang, "Refresh working directory", "刷新工作目录", "重新整理工作目錄")} title={label(lang, "Refresh", "刷新", "重新整理")} aria-busy={loading.has("")} onClick={refreshRoot} style={{ marginLeft: paperWorkspace || cloudAgentInstanceId ? 0 : "auto", display: "inline-flex", alignItems: "center", gap: 4, border: 0, borderRadius: 6, padding: "4px 7px", color: theme.textMuted, cursor: "pointer", font: "inherit", fontSize: 11.5, fontWeight: 500, lineHeight: 1, flexShrink: 0, transition: "background 120ms ease, color 120ms ease" }}><RefreshIcon spinning={loading.has("")} /><span>{label(lang, "Refresh", "刷新", "重新整理")}</span></button></div> : null}{hideHeader && exportButton ? <div style={{ display: "flex", alignItems: "center", padding: "8px 14px", borderBottom: `1px solid ${theme.border}` }}>{exportButton}</div> : null}{manageFiles && propertiesPanel ? <div className="cpws-properties">{propertiesPanel}</div> : null}<div ref={entriesRef} className="cpws-entries" onScroll={handleEntriesScroll} style={{ position: "relative" }}>{rootError ? <WorkspaceNotice message={rootError} isError lang={lang} theme={theme} onClose={() => setErrors(prev => { const next = new Map(prev); next.delete(""); return next; })} /> : null}{notice ? <WorkspaceNotice message={notice} isError={noticeIsError} lang={lang} theme={theme} onClose={() => { setNotice(""); setNoticeIsError(false); }} /> : null}{manageFiles ? null : propertiesPanel}{loading.has("") && !pagesRef.current.has("") ? <DirectoryLoading root lang={lang} theme={theme} cloudMode={cloudMode} /> : null}{rootResolved && !rootError && pagesRef.current.has("") && !pagesRef.current.get("")?.entries?.length ? <EmptyDirectory lang={lang} theme={theme} cloudMode={cloudMode} /> : null}<div ref={treeRef} data-testid="code-preview-workspace-tree" style={virtualized ? { position: "relative", height: visibleRows.length * workspaceRowHeight } : undefined}>{renderedEntries}</div></div>{menu ? <Menu menu={menu} theme={theme} lang={lang} showPreview={!manageFiles && (menu.entry.is_dir || !cloudMode || !isLikelyBinaryName(menu.entry.name) || !!visualPreviewLanguage(menu.entry.name))} showDownload={cloudMode} showOpenLocal={cloudMode && !menu.entry.is_dir} showVSCode={!cloudMode && vscodeAvailable && isVSCodeSourceFile(menu.entry)} actionRef={menuActionRef} onPreview={() => { closeMenu(); menu.entry.is_dir ? void load(menu.entry.path, true) : void openFile(menu.entry); }} onOpenLocal={() => { closeMenu(); void openLocally(menu.entry); }} onDownload={() => { closeMenu(); void downloadEntry(menu.entry); }} onVSCode={() => { closeMenu(); void openVSCode(menu.entry); }} onProperties={() => { closeMenu(); void openProperties(menu.entry); }} latexEdit={(cloudMode || paperWorkspace) && !menu.entry.is_dir && isLatexSourceName(menu.entry.name)} showDelete={cloudMode} menuZIndex={manageFiles ? 110000 : 20} onDelete={() => { closeMenu(); void deleteEntry(menu.entry); }} /> : null}</div>;
}

function Menu({ menu, theme, lang, showPreview = true, showDownload = false, showOpenLocal = false, showVSCode, showDelete = false, latexEdit = false, menuZIndex = 20, actionRef, onPreview, onOpenLocal, onDownload, onVSCode, onProperties, onDelete }: { menu: ContextMenu; theme: CodePreviewTheme; lang: string; showPreview?: boolean; showDownload?: boolean; showOpenLocal?: boolean; showVSCode: boolean; showDelete?: boolean; latexEdit?: boolean; menuZIndex?: number; actionRef: React.RefObject<HTMLButtonElement>; onPreview: () => void; onOpenLocal: () => void; onDownload: () => void; onVSCode: () => void; onProperties: () => void; onDelete: () => void }) { const style: React.CSSProperties = { display: "block", width: "100%", border: 0, borderRadius: 6, color: theme.text, padding: "6px 10px", fontSize: 12.5, textAlign: "left", cursor: "pointer", transition: "background 120ms ease" }; const openLocalRef = !showPreview && showOpenLocal ? actionRef : undefined; const downloadRef = !showPreview && !showOpenLocal && showDownload ? actionRef : undefined; const propertiesRef = !showPreview && !showOpenLocal && !showDownload ? actionRef : undefined; return <div role="menu" aria-label={menu.entry.name} data-testid="code-preview-workspace-context-menu" style={{ position: "fixed", zIndex: menuZIndex, left: menu.x, top: menu.y, width: "min(200px, calc(100vw - 16px))", padding: 4, border: `1px solid ${theme.border}`, borderRadius: 9, background: theme.bg, boxShadow: "0 10px 28px -6px rgba(15, 23, 42, 0.18), 0 2px 6px rgba(15, 23, 42, 0.06)", ["--cpws-row-hover" as string]: theme.tabHoverBg }}>{showPreview ? <button ref={actionRef} type="button" role="menuitem" className="cpws-menu-item" data-testid="code-preview-workspace-context-preview" style={style} onClick={onPreview}>{menu.entry.is_dir ? label(lang, "Preview folder", "预览文件夹", "預覽資料夾") : latexEdit ? label(lang, "Edit LaTeX", "编辑 LaTeX", "編輯 LaTeX") : label(lang, "Preview", "预览", "預覽")}</button> : null}{showOpenLocal ? <button ref={openLocalRef} type="button" role="menuitem" className="cpws-menu-item" data-testid="code-preview-workspace-context-open-local" style={style} onClick={onOpenLocal}>{label(lang, "Open locally", "在本地打开", "在本機開啟")}</button> : null}{showDownload ? <button type="button" role="menuitem" className="cpws-menu-item" data-testid="code-preview-workspace-context-download" ref={downloadRef} style={style} onClick={onDownload}>{label(lang, "Download", "下载", "下載")}</button> : null}{showVSCode ? <button type="button" role="menuitem" className="cpws-menu-item" data-testid="code-preview-workspace-context-open-vscode" style={style} onClick={onVSCode}>{label(lang, "Open with VS Code", "使用 VS Code 打开", "使用 VS Code 開啟")}</button> : null}<button type="button" role="menuitem" className="cpws-menu-item" data-testid="code-preview-workspace-context-properties" ref={propertiesRef} style={style} onClick={onProperties}>{label(lang, "Properties", "属性", "屬性")}</button>{showDelete ? <button type="button" role="menuitem" className="cpws-menu-item" data-testid="code-preview-workspace-context-delete" style={{ ...style, color: theme.diffDeleteText, borderTop: `1px solid ${theme.border}`, borderTopLeftRadius: 0, borderTopRightRadius: 0, marginTop: 3, paddingTop: 7 }} onClick={onDelete}>{menu.entry.is_dir ? label(lang, "Delete folder", "删除文件夹", "刪除資料夾") : label(lang, "Delete", "删除", "刪除")}</button> : null}</div>; }

function WorkspaceNotice({ message, isError, lang, theme, onClose }: { message: string; isError: boolean; lang: string; theme: CodePreviewTheme; onClose: () => void }) {
    const foreground = isError ? theme.diffDeleteText : theme.tabActiveText;
    return <div data-testid="code-preview-workspace-notice" role={isError ? "alert" : "status"} style={{ display: "flex", alignItems: "flex-start", gap: 7, margin: "2px 10px 7px", padding: "6px 7px 6px 9px", border: `1px solid ${theme.border}`, borderRadius: 6, background: isError ? theme.diffDeleteBg : theme.tabBg, color: foreground, fontSize: isError ? 12 : 11, lineHeight: 1.4, fontWeight: 400 }}><span aria-hidden="true" style={{ display: "inline-flex", alignItems: "center", justifyContent: "center", flex: "0 0 auto", width: 14, height: 14, marginTop: 1, border: `1px solid ${foreground}`, borderRadius: "50%", fontSize: 9, fontWeight: 700, lineHeight: 1 }}>{isError ? "!" : "i"}</span><span className="cpws-msg-text" style={{ minWidth: 0, whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>{message}</span><button type="button" aria-label={label(lang, "Dismiss message", "关闭提示", "關閉提示")} title={label(lang, "Close", "关闭", "關閉")} onClick={onClose} style={{ flex: "0 0 auto", width: 20, height: 20, marginTop: -3, border: 0, borderRadius: 4, padding: 0, background: "transparent", color: foreground, cursor: "pointer", font: "inherit", fontSize: 16, lineHeight: "20px" }}>×</button></div>;
}

function DirectoryLoadError({ message, depth, lang, theme, onRetry }: { message: string; depth: number; lang: string; theme: CodePreviewTheme; onRetry: () => void }) {
    return <div data-testid="code-preview-workspace-directory-error" role="alert" style={{ display: "flex", alignItems: "center", gap: 6, padding: `3px 10px 4px ${32 + depth * 16}px`, color: theme.diffDeleteText, background: theme.diffDeleteBg, fontSize: 11, lineHeight: 1.4 }}><span className="cpws-msg-text" style={{ minWidth: 0, whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>{message}</span><button type="button" onClick={onRetry} style={{ flex: "0 0 auto", border: `1px solid ${theme.border}`, borderRadius: 4, padding: "2px 6px", background: theme.tabBg, color: theme.tabActiveText, cursor: "pointer", font: "inherit" }}>{label(lang, "Retry", "重试", "重試")}</button></div>;
}

function DirectoryLoading({ root = false, depth = 0, lang, theme, cloudMode = false }: { root?: boolean; depth?: number; lang: string; theme: CodePreviewTheme; cloudMode?: boolean }) {
    return <div data-testid={root ? "code-preview-workspace-root-loading" : "code-preview-workspace-directory-loading"} role="status" style={{ display: "flex", alignItems: "center", gap: 6, padding: root ? "5px 12px 7px" : `3px 10px 4px ${32 + depth * 16}px`, color: theme.textMuted, fontSize: 10.5, lineHeight: 1.35, fontWeight: 400 }}><span aria-hidden="true" style={{ width: 4, height: 4, flex: "0 0 auto", borderRadius: "50%", background: theme.textMuted, opacity: 0.65 }} /><span>{root ? (cloudMode ? label(lang, "Loading cloud files...", "正在加载云端文件...", "正在載入雲端檔案...") : label(lang, "Loading working directory...", "正在加载工作目录...", "正在載入工作目錄...")) : label(lang, "Loading...", "正在加载...", "正在載入...")}</span></div>;
}

function EmptyDirectory({ lang, theme, cloudMode = false }: { lang: string; theme: CodePreviewTheme; cloudMode?: boolean }) {
    return <div data-testid="code-preview-workspace-empty" role="status" style={{ display: "flex", alignItems: "center", gap: 6, padding: "6px 12px 8px", color: theme.textMuted, fontSize: 10.5, lineHeight: 1.4, fontWeight: 400 }}><span aria-hidden="true" style={{ width: 4, height: 4, flex: "0 0 auto", borderRadius: "50%", background: theme.textMuted, opacity: 0.5 }} /><span>{cloudMode ? label(lang, "This cloud workspace is empty.", "此云端工作区为空。", "此雲端工作區是空的。") : label(lang, "This working directory is empty.", "此工作目录为空。", "此工作目錄是空的。")}</span></div>;
}

function Properties({ entry, properties, loading, error, lang, theme, hideAbsPath = false, onClose }: { entry: DirectoryEntry; properties: EntryProperties | null; loading: boolean; error: string; lang: string; theme: CodePreviewTheme; hideAbsPath?: boolean; onClose: () => void }) {
    const data = properties || {};
    const folder = data.is_dir ?? entry.is_dir;
    const rows = [[label(lang, "Name", "名称", "名稱"), data.name || entry.name], [label(lang, "Type", "类型", "類型"), `${folder ? label(lang, "Folder", "文件夹", "資料夾") : label(lang, "File", "文件", "檔案")}${data.extension ? ` (.${data.extension})` : ""}`], [label(lang, "Path", "路径", "路徑"), data.path || entry.path || "."], ...(hideAbsPath ? [] : [[label(lang, "Full path", "完整路径", "完整路徑"), data.abs_path || "-"]]), [label(lang, "Size", "大小", "大小"), data.size_known ? fileSize(Number(data.size || 0)) : folder ? label(lang, "Not calculated", "未计算", "未計算") : "-"], [label(lang, "Modified", "修改时间", "修改時間"), modifiedAt(Number(data.modified_at || 0), lang)], [label(lang, "Permissions", "权限", "權限"), data.mode || "-"]];
    return <section data-testid="code-preview-workspace-properties" role="region" aria-label={label(lang, "Properties", "属性", "屬性")} style={{ margin: "8px 10px 12px", border: `1px solid ${theme.border}`, borderRadius: 8, background: theme.tabBg, overflow: "hidden" }}><header style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8, padding: "8px 10px", borderBottom: `1px solid ${theme.border}`, color: theme.tabActiveText }}><strong className="cpws-props-title">{label(lang, "Properties", "属性", "屬性")}</strong><button type="button" aria-label={label(lang, "Close properties", "关闭属性", "關閉屬性")} title={label(lang, "Close", "关闭", "關閉")} onClick={onClose} style={{ width: 28, height: 28, border: 0, borderRadius: 4, background: "transparent", color: theme.textMuted, cursor: "pointer", fontSize: 20, lineHeight: 1 }}>×</button></header><div className="cpws-props-grid">{rows.map(([name, value]) => <React.Fragment key={name}><span style={{ color: theme.textMuted }}>{`${name}: `}</span><span style={{ minWidth: 0, color: theme.text, overflowWrap: "anywhere" }}>{value}</span></React.Fragment>)}</div>{loading ? <div role="status" style={{ padding: "0 10px 10px", color: theme.textMuted, fontSize: 12 }}>{label(lang, "Loading properties...", "正在加载属性...", "正在載入屬性...")}</div> : null}{error ? <div role="status" style={{ padding: "0 10px 10px", color: theme.diffDeleteText, fontSize: 12, overflowWrap: "anywhere" }}>{error}</div> : null}</section>;
}

export const CodePreviewWorkspace = memo(CodePreviewWorkspaceImpl);
