import type React from "react";
import { AttachmentImageThumbnail } from "./AttachmentImagePreview";
import type { Theme } from "./aiAssistantPanelTheme";
import { cloudSafePathLabel } from "./codingTaskMode";
import { tailText } from "../../i18n/mnTail"

/** Last path segment of a Windows or POSIX path. */
function baseName(filePath: string): string {
    const parts = filePath.split(/[\\/]/).filter(Boolean);
    return parts[parts.length - 1] || filePath;
}

export function renderScreenshotPreview(
    screenshotBase64: string,
    localFilePath: string | undefined,
    t: Theme,
    lang: string,
): React.ReactNode {
    const isZh = lang.startsWith("zh");
    const fileName = localFilePath ? baseName(localFilePath) : (tailText(lang, "screenshot", "截图"));
    const imgSrc = screenshotBase64.startsWith("data:image/")
        ? screenshotBase64
        : `data:image/png;base64,${screenshotBase64}`;
    return (
        <div data-testid="screenshot-preview-block" className="aamm-shot-wrap">
            {/* The tool reports a downscaled screenshot; the overlay re-reads the
                saved file so the full-resolution capture is what gets zoomed. */}
            <AttachmentImageThumbnail
                src={imgSrc}
                filePath={localFilePath || ""}
                fileName={fileName}
                lang={lang}
                theme={t}
                title={localFilePath ? cloudSafePathLabel(localFilePath, tailText(lang, "Cloud file", "云端文件")) : undefined}
                frameStyle={{
                    width: "180px",
                    maxWidth: "100%",
                    borderRadius: "4px",
                    border: `1px solid ${t.borderLeft}`,
                    boxSizing: "border-box",
                    background: "transparent",
                }}
                imageStyle={{ height: "auto", maxHeight: "120px", objectFit: "contain" }}
            />
        </div>
    );
}
