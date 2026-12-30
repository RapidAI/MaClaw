import { memo, useCallback, useEffect, useState, type CSSProperties, type Dispatch, type SetStateAction } from "react";
import { localizeText } from "../../i18n";
import { AIAssistantAttachmentPreviewDataURL } from "../../../wailsjs/go/main/App";
import { AttachmentImageThumbnail } from "./AttachmentImagePreview";
import { useChatMediaMenu } from "./chatMediaMenu";
import type { AttachmentInfo } from "./useBufferQueue";
import { isImageFilePath } from "./useAIAssistant";
import { type Theme } from "./aiAssistantPanelTheme";
import type { AIAssistantMCPResourceRef } from "../remote/MCPManagementTypes";
import { AssistantMCPResourceChips } from "./AssistantMCPResourceChips";
import "./ensureAIAssistantPanelStyles";
import { attachmentFileName, attachmentKindLabel, fileTypeIconCacheKey, loadFileTypeIcon, resolvedFileTypeIcons } from "./attachmentFileTypeIcon";
export { resetAttachmentFileTypeIconCacheForTests } from "./attachmentFileTypeIcon";

interface AssistantAttachmentsStripProps {
    cancelPending: boolean;
    clearSelectedFile?: () => void;
    lang: string;
    onRemoveMCPResource?: (serverId: string, uri: string) => void;
    pendingAttachmentsTestId?: string;
    pendingAttachments: AttachmentInfo[];
    pendingMCPResources?: AIAssistantMCPResourceRef[];
    removeSelectedFile?: (filePath: string) => void;
    selectedFilePaths: string[];
    setPendingAttachments: Dispatch<SetStateAction<AttachmentInfo[]>>;
    theme: Theme;
}


const iconFrameStyle: CSSProperties = {
    width: "32px",
    height: "32px",
    flexShrink: 0,
    objectFit: "contain",
    display: "block",
};

const attachmentThumbFrameStyle: CSSProperties = {
    width: "32px",
    height: "32px",
    borderRadius: "4px",
    flexShrink: 0,
    border: "none",
    background: "transparent",
};

function AttachmentTypeBadge({ label, theme }: { label: string; theme: Theme }) {
    return (
        <span
            aria-hidden="true"
            style={{
                display: "inline-flex",
                alignItems: "center",
                justifyContent: "center",
                width: "32px",
                height: "32px",
                flexShrink: 0,
                borderRadius: "6px",
                background: theme.codeBlockBorder,
                color: theme.pathColor,
                fontSize: label.length > 3 ? "8px" : "10px",
                fontWeight: 800,
                letterSpacing: 0,
                lineHeight: 1,
            }}
        >
            {label}
        </span>
    );
}

const AttachmentImageFallback = memo(function AttachmentImageFallback({ filePath, fileName, lang, theme }: {
    filePath: string;
    fileName: string;
    lang: string;
    theme: Theme;
}) {
    const [preview, setPreview] = useState("");
    const [previewFailed, setPreviewFailed] = useState(false);
    const handleImageError = useCallback(() => {
        setPreview("");
        setPreviewFailed(true);
    }, []);
    useEffect(() => {
        let active = true;
        setPreviewFailed(false);
        void AIAssistantAttachmentPreviewDataURL(filePath)
            .then(dataUrl => {
                if (!active) return;
                const resolved = String(dataUrl || "");
                setPreview(resolved);
                setPreviewFailed(!resolved);
            })
            .catch(() => {
                if (!active) return;
                setPreview("");
                setPreviewFailed(true);
            });
        return () => { active = false; };
    }, [filePath]);

    if (preview) {
        return <AttachmentImageThumbnail src={preview} filePath={filePath} fileName={fileName || "attached image"} lang={lang} theme={theme} title={filePath} frameStyle={attachmentThumbFrameStyle} onImageError={handleImageError} />;
    }
    if (!previewFailed) {
        return <span aria-hidden="true" className="aas-thumb-slot" style={{ width: "32px", height: "32px" }} />;
    }
    return <AttachmentTypeBadge label="IMG" theme={theme} />;
});

function AttachmentChipIcon({ filePath, fileName, isImage, lang, theme }: {
    filePath: string;
    fileName: string;
    isImage: boolean;
    lang: string;
    theme: Theme;
}) {
    const cacheKey = fileTypeIconCacheKey(filePath);
    const [iconURL, setIconURL] = useState<string | null>(() => resolvedFileTypeIcons.get(cacheKey) ?? null);
    useEffect(() => {
        let active = true;
        const known = resolvedFileTypeIcons.get(cacheKey);
        if (known) {
            setIconURL(known);
            return;
        }
        setIconURL(null);
        void loadFileTypeIcon(filePath).then(url => {
            if (active) setIconURL(url);
        });
        return () => { active = false; };
    }, [cacheKey, filePath]);

    if (iconURL) {
        return <img data-testid="attachment-file-type-icon" src={iconURL} alt="" draggable={false} style={iconFrameStyle} />;
    }
    if (iconURL === null) {
        return <span aria-hidden="true" className="aas-thumb-slot" style={{ width: "32px", height: "32px" }} />;
    }
    if (isImage) {
        return <AttachmentImageFallback filePath={filePath} fileName={fileName} lang={lang} theme={theme} />;
    }
    return <AttachmentTypeBadge label={attachmentKindLabel(fileName, "")} theme={theme} />;
}

function attachmentRemoveLabel(lang: string, fileName: string): string {
    return localizeText(lang, "Remove", "移除", "移除") + " " + fileName;
}

function attachmentRowStyle(theme: Theme): CSSProperties {
    return {
        display: "flex",
        flexDirection: "row",
        alignItems: "center",
        gap: "8px",
        minWidth: 0,
        maxWidth: "100%",
        padding: "4px 4px 4px 6px",
        borderRadius: "8px",
        background: theme.codeBlockBg,
        border: `1px solid ${theme.codeBlockBorder}`,
        color: theme.text,
        fontSize: "13px",
        lineHeight: 1.3,
    };
}

function removeButtonStyle(theme: Theme, disabled = false): CSSProperties {
    return {
        display: "inline-flex",
        alignItems: "center",
        justifyContent: "center",
        width: "22px",
        height: "22px",
        flexShrink: 0,
        padding: 0,
        border: "none",
        borderRadius: "4px",
        background: "transparent",
        color: theme.actionBtnColor,
        cursor: disabled ? "not-allowed" : "pointer",
        fontSize: "17px",
        fontWeight: 400,
        lineHeight: 1,
        opacity: disabled ? 0.5 : 1,
    };
}

const AttachmentChip = memo(function AttachmentChip({ filePath, fileName, isImage, lang, theme, disabled, pendingAttachment, onRemovePending, onRemovePath }: {
    filePath: string;
    fileName: string;
    isImage: boolean;
    lang: string;
    theme: Theme;
    disabled: boolean;
    pendingAttachment?: AttachmentInfo;
    onRemovePending?: (att: AttachmentInfo) => void;
    onRemovePath?: (filePath: string) => void;
}) {
    const { onContextMenu, menu } = useChatMediaMenu(lang);
    const handleRemove = useCallback(() => {
        if (pendingAttachment && onRemovePending) {
            onRemovePending(pendingAttachment);
            return;
        }
        onRemovePath?.(filePath);
    }, [pendingAttachment, onRemovePending, onRemovePath, filePath]);
    const removeLabel = attachmentRemoveLabel(lang, fileName);
    return (
        <div className="ai-attachment-row" role="listitem" title={filePath} style={attachmentRowStyle(theme)}>
            <span
                data-testid="attachment-chip-icon"
                onContextMenu={(event) => onContextMenu(event, {
                    kind: isImage ? "image" : "file",
                    source: filePath,
                    fileName,
                })}
                style={{ display: "inline-flex", flexShrink: 0 }}
            >
                <AttachmentChipIcon filePath={filePath} fileName={fileName} isImage={isImage} lang={lang} theme={theme} />
            </span>
            <span className="ai-attachment-name" title={fileName} aria-label={fileName}>{fileName}</span>
            <button
                type="button"
                className="ai-attachment-remove"
                onClick={handleRemove}
                disabled={disabled}
                style={removeButtonStyle(theme, disabled)}
                title={removeLabel}
                aria-label={removeLabel}
            >
                {"×"}
            </button>
            {menu}
        </div>
    );
});

export const AssistantAttachmentsStrip = memo(function AssistantAttachmentsStrip({
    cancelPending,
    clearSelectedFile,
    lang,
    onRemoveMCPResource,
    pendingAttachmentsTestId = "ai-pending-attachments",
    pendingAttachments,
    pendingMCPResources,
    removeSelectedFile,
    selectedFilePaths,
    setPendingAttachments,
    theme: t,
}: AssistantAttachmentsStripProps) {
    const handleRemovePending = useCallback((target: AttachmentInfo) => {
        setPendingAttachments(prev => prev.filter(candidate => candidate !== target));
    }, [setPendingAttachments]);
    const handleRemoveSelected = useCallback((filePath: string) => {
        if (removeSelectedFile) removeSelectedFile(filePath);
        else clearSelectedFile?.();
    }, [removeSelectedFile, clearSelectedFile]);
    const mcpResources = pendingMCPResources || [];
    const hasAttachments = pendingAttachments.length > 0 || selectedFilePaths.length > 0 || mcpResources.length > 0;

    if (!hasAttachments) return null;

    return (
        <div
            className="ai-attachment-strip"
            data-testid={pendingAttachmentsTestId}
            role="list"
            aria-label={localizeText(lang, "Attached files", "已附加文件", "已附加文件")}
            style={{
                gap: "6px",
                alignSelf: "flex-start",
                flexShrink: 0,
                minWidth: 0,
                maxHeight: "120px",
                overflowY: "auto",
                overscrollBehavior: "contain",
                paddingRight: "4px",
                scrollbarGutter: "stable",
                ["--ai-attachment-remove-hover-bg" as string]: t.errorBg,
                ["--ai-attachment-remove-hover-color" as string]: t.errorText,
                ["--ai-attachment-focus-color" as string]: t.btnColor,
            }}
        >
            {pendingAttachments.map((att, index) => {
                const fileName = att.fileName || attachmentFileName(att.filePath);
                return (
                    <AttachmentChip
                        key={att.filePath + "-" + index}
                        filePath={att.filePath}
                        fileName={fileName}
                        isImage={att.isImage}
                        lang={lang}
                        theme={t}
                        disabled={cancelPending}
                        pendingAttachment={att}
                        onRemovePending={handleRemovePending}
                    />
                );
            })}
            {selectedFilePaths.map((filePath: string, index: number) => {
                const fileName = attachmentFileName(filePath);
                return (
                    <AttachmentChip
                        key={filePath + index}
                        filePath={filePath}
                        fileName={fileName}
                        isImage={isImageFilePath(filePath)}
                        lang={lang}
                        theme={t}
                        disabled={cancelPending}
                        onRemovePath={handleRemoveSelected}
                    />
                );
            })}
            <AssistantMCPResourceChips resources={mcpResources} lang={lang} theme={t} disabled={cancelPending} onRemove={onRemoveMCPResource} rowStyle={attachmentRowStyle(t)} removeBtnStyle={removeButtonStyle(t, cancelPending)} />
        </div>
    );
});
