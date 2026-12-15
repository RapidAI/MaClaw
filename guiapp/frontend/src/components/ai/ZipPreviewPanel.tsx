import React, { useCallback, useEffect, useRef, useState } from "react";
import type { CodePreviewTheme } from "./FileTabBar";
import { tailText } from "../../i18n/mnTail";
import { getWailsAppModule } from "../../utils/wailsAppModule";

type ZipEntry = { name: string; path: string; is_dir: boolean };
type ZipDirectoryResponse = { root?: string; path?: string; entries?: ZipEntry[]; truncated?: boolean };

function zipErrorText(error: unknown, lang: string): string {
    const raw = (error instanceof Error ? error.message : String(error || "")).replace(/^Error:\s*/i, "").trim();
    const detail = raw.split(/:\s*/).pop()?.trim() || raw;
    if (detail.includes("不是有效的 ZIP 文件")) {
        return tailText(lang, "This is not a valid ZIP file", "不是有效的 ZIP 文件", "不是有效的 ZIP 檔案");
    }
    if (detail.includes("ZIP 目录不存在")) {
        return tailText(lang, "This folder does not exist in the ZIP file", "ZIP 中不存在该目录", "ZIP 中不存在該目錄");
    }
    if (detail.includes("ZIP 内路径无效")) {
        return tailText(lang, "That folder path is not valid", "ZIP 内路径无效", "ZIP 內路徑無效");
    }
    if (detail.includes("文件不存在")) {
        return tailText(lang, "The file does not exist", "文件不存在", "檔案不存在");
    }
    if (detail.includes("文件路径为空") || detail.includes("文件路径无效")) {
        return tailText(lang, "The file path is invalid", "文件路径无效", "檔案路徑無效");
    }
    if (detail.includes("不是文件")) {
        return tailText(lang, "That path is not a file", "不是文件", "不是檔案");
    }
    if (detail.includes("无法打开文件") || detail.includes("无法读取文件")) {
        return tailText(lang, "This file cannot be opened", "无法打开该文件", "無法開啟該檔案");
    }
    return tailText(lang, "Could not read the ZIP file", "无法读取 ZIP 文件", "無法讀取 ZIP 檔案");
}

function FolderGlyph({ color }: { color: string }) {
    return (
        <svg aria-hidden="true" viewBox="0 0 20 20" width="16" height="16" style={{ flexShrink: 0 }}>
            <path
                d="M2.5 5.5c0-1.1.9-2 2-2h3l1.4 1.7h6.6c1.1 0 2 .9 2 2v6.3c0 1.1-.9 2-2 2h-11c-1.1 0-2-.9-2-2V5.5Z"
                fill={color}
                opacity=".22"
                stroke={color}
                strokeWidth="1.2"
            />
        </svg>
    );
}

function FileGlyph({ color }: { color: string }) {
    return (
        <svg aria-hidden="true" viewBox="0 0 20 20" width="16" height="16" style={{ flexShrink: 0 }}>
            <path
                d="M4.25 2.5h7l4.5 4.5v9.25c0 .69-.56 1.25-1.25 1.25H5.5c-.69 0-1.25-.56-1.25-1.25V3.75c0-.69.56-1.25 1.25-1.25Z"
                fill={color}
                opacity=".18"
                stroke={color}
                strokeWidth="1.2"
            />
        </svg>
    );
}

export function ZipPreviewPanel({
    absPath,
    fileName,
    revision = "",
    theme,
    lang,
}: {
    absPath: string;
    fileName?: string;
    revision?: string;
    theme: CodePreviewTheme;
    lang: string;
}) {
    const [directory, setDirectory] = useState("");
    const [entries, setEntries] = useState<ZipEntry[]>([]);
    const [truncated, setTruncated] = useState(false);
    const [loading, setLoading] = useState(true);
    const [error, setError] = useState("");
    const requestRef = useRef(0);
    const loadingRef = useRef(false);

    const loadDirectory = useCallback(async (target: string) => {
        const request = ++requestRef.current;
        loadingRef.current = true;
        setLoading(true);
        setError("");
        try {
            const mod = await getWailsAppModule();
            const list = mod.GetZipPreviewDirectory;
            if (typeof list !== "function") throw new Error("zip preview is not available");
            const data = await list(absPath, target) as ZipDirectoryResponse;
            if (request !== requestRef.current) return;
            loadingRef.current = false;
            setDirectory(String(data?.path ?? target));
            setEntries(Array.isArray(data?.entries) ? data.entries : []);
            setTruncated(data?.truncated === true);
            setLoading(false);
        } catch (err) {
            if (request !== requestRef.current) return;
            loadingRef.current = false;
            setEntries([]);
            setTruncated(false);
            setError(err instanceof Error ? err.message : String(err || ""));
            setLoading(false);
        }
    }, [absPath]);

    useEffect(() => {
        setDirectory("");
        setEntries([]);
        setTruncated(false);
        setError("");
        void loadDirectory("");
        return () => {
            requestRef.current += 1;
            loadingRef.current = false;
        };
    }, [absPath, revision, loadDirectory]);

    const fallbackName = absPath.split(/[\\/]/).pop() || absPath;
    const providedName = String(fileName || "").trim();
    const rootName = (providedName ? providedName.split(/[\\/]/).pop() || providedName : "") || fallbackName;
    const crumbs = directory.split("/").filter(Boolean);
    const navigateUp = () => {
        if (!directory || loadingRef.current) return;
        const parent = directory.split("/").slice(0, -1).join("/");
        void loadDirectory(parent);
    };
    const openDirectory = (target: string) => {
        if (loadingRef.current) return;
        void loadDirectory(target);
    };
    const crumbButtonStyle: React.CSSProperties = {
        border: 0,
        background: "transparent",
        padding: "2px 4px",
        borderRadius: 4,
        color: theme.text,
        cursor: "pointer",
        font: "inherit",
        fontSize: 12,
        lineHeight: "18px",
        maxWidth: "100%",
        overflow: "hidden",
        textOverflow: "ellipsis",
        whiteSpace: "nowrap",
        flexShrink: 1,
        minWidth: 0,
    };
    return (
        <div
            data-testid="zip-preview-panel"
            style={{
                display: "flex",
                flexDirection: "column",
                height: "100%",
                minHeight: 0,
                background: theme.bg,
                color: theme.text,
                boxSizing: "border-box",
            }}
        >
            <div
                data-testid="zip-preview-breadcrumb"
                style={{
                    display: "flex",
                    alignItems: "center",
                    gap: 2,
                    minHeight: 36,
                    flexShrink: 0,
                    padding: "4px 8px",
                    borderBottom: `1px solid ${theme.border}`,
                    background: theme.tabBg,
                    fontSize: 12,
                    minWidth: 0,
                }}
            >
                {directory ? (
                    <button
                        type="button"
                        data-testid="zip-preview-up"
                        onClick={navigateUp}
                        disabled={loading}
                        title={tailText(lang, "Up one folder", "返回上一级目录", "返回上一層目錄")}
                        aria-label={tailText(lang, "Up one folder", "返回上一级目录", "返回上一層目錄")}
                        style={{
                            border: 0,
                            background: "transparent",
                            color: theme.textMuted,
                            cursor: loading ? "default" : "pointer",
                            borderRadius: 4,
                            padding: "2px 5px",
                            fontSize: 14,
                            lineHeight: "18px",
                            flexShrink: 0,
                        }}
                    >
                        {"\u2191"}
                    </button>
                ) : null}
                <div style={{ display: "flex", alignItems: "center", gap: 1, minWidth: 0, flex: 1, overflow: "hidden" }}>
                    <button
                        type="button"
                        data-testid="zip-preview-root"
                        onClick={() => openDirectory("")}
                        disabled={!directory || loading}
                        title={rootName}
                        style={{
                            ...crumbButtonStyle,
                            color: directory ? theme.tabActiveText : theme.text,
                            cursor: directory && !loading ? "pointer" : "default",
                            fontWeight: directory ? 500 : 600,
                        }}
                    >
                        {rootName}
                    </button>
                    {crumbs.map((part, index) => {
                        const target = crumbs.slice(0, index + 1).join("/");
                        const current = index === crumbs.length - 1;
                        return (
                            <React.Fragment key={target}>
                                <span aria-hidden="true" style={{ color: theme.textMuted, flexShrink: 0 }}>/</span>
                                <button
                                    type="button"
                                    data-testid="zip-preview-crumb"
                                    data-entry-path={target}
                                    onClick={() => { if (!current) openDirectory(target); }}
                                    disabled={current || loading}
                                    title={target}
                                    style={{
                                        ...crumbButtonStyle,
                                        color: current ? theme.text : theme.tabActiveText,
                                        cursor: current || loading ? "default" : "pointer",
                                        fontWeight: current ? 500 : 400,
                                    }}
                                >
                                    {part}
                                </button>
                            </React.Fragment>
                        );
                    })}
                </div>
            </div>
            <div
                className="ai-chat-scrollbar"
                style={{
                    flex: 1,
                    minHeight: 0,
                    overflowY: "auto",
                    padding: "6px 4px",
                }}
            >
                {loading ? (
                    <div
                        data-testid="zip-preview-loading"
                        role="status"
                        style={{ padding: "18px 16px", color: theme.textMuted, fontSize: 13 }}
                    >
                        {tailText(lang, "Reading ZIP folder…", "正在读取 ZIP 目录…", "正在讀取 ZIP 目錄…")}
                    </div>
                ) : error ? (
                    <div
                        data-testid="zip-preview-error"
                        role="status"
                        style={{ padding: "18px 16px", color: theme.diffDeleteText, fontSize: 13, lineHeight: 1.6 }}
                    >
                        {zipErrorText(error, lang)}
                    </div>
                ) : entries.length === 0 ? (
                    <div
                        data-testid="zip-preview-empty"
                        role="status"
                        style={{ padding: "18px 16px", color: theme.textMuted, fontSize: 13 }}
                    >
                        {tailText(lang, "This folder is empty", "此目录为空", "此目錄為空")}
                    </div>
                ) : (
                    entries.map(entry => entry.is_dir ? (
                        <button
                            key={entry.path}
                            type="button"
                            data-testid="zip-preview-directory"
                            data-entry-path={entry.path}
                            onClick={() => openDirectory(entry.path)}
                            title={entry.path}
                            style={{
                                display: "flex",
                                alignItems: "center",
                                gap: 8,
                                width: "100%",
                                boxSizing: "border-box",
                                border: 0,
                                borderRadius: 4,
                                padding: "5px 10px",
                                background: "transparent",
                                color: theme.text,
                                cursor: "pointer",
                                font: "inherit",
                                fontSize: 12,
                                lineHeight: "18px",
                                textAlign: "left",
                            }}
                        >
                            <FolderGlyph color={theme.syntaxKeyword} />
                            <span style={{ flex: 1, minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
                                {entry.name}
                            </span>
                            <span aria-hidden="true" style={{ color: theme.textMuted, flexShrink: 0, fontSize: 14 }}>{"\u203a"}</span>
                        </button>
                    ) : (
                        <div
                            key={entry.path}
                            data-testid="zip-preview-file"
                            data-entry-path={entry.path}
                            title={entry.path}
                            style={{
                                display: "flex",
                                alignItems: "center",
                                gap: 8,
                                padding: "5px 10px",
                                color: theme.text,
                                fontSize: 12,
                                lineHeight: "18px",
                                minWidth: 0,
                            }}
                        >
                            <FileGlyph color={theme.textMuted} />
                            <span style={{ flex: 1, minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
                                {entry.name}
                            </span>
                        </div>
                    ))
                )}
                {!loading && !error && truncated ? (
                    <div
                        data-testid="zip-preview-truncated"
                        role="status"
                        style={{ padding: "8px 12px", color: theme.textMuted, fontSize: 11, lineHeight: 1.4 }}
                    >
                        {tailText(
                            lang,
                            "Some items in this folder are not shown.",
                            "此目录中的部分条目未显示。",
                            "此目錄中的部分條目未顯示。",
                        )}
                    </div>
                ) : null}
            </div>
        </div>
    );
}
