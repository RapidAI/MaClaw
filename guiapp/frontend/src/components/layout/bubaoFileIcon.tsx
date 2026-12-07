import { useEffect, useState } from "react";
import { AIAssistantDefaultImageIconDataURL } from "../../../wailsjs/go/main/App";
import { attachmentKindLabel, fileTypeIconCacheKey, loadFileTypeIcon, resolvedFileTypeIcons } from "../ai/attachmentFileTypeIcon";
import type { StewardFile } from "./bubaoSteward";

// The Windows classic image-type icon, resolved once per session. Image
// attachments show this type icon instead of whatever app currently claims
// the extension: an association can register a placeholder-looking glyph (a
// viewer hijacking .gif, for one), and a chip showing that reads as a broken
// image. Documents stay on the real association, where the shell's answer is
// meaningful (PDF reader, editor, ...).
let defaultImageIconURL: string | null = null;
let defaultImageIconFlight: Promise<string> | null = null;

function loadDefaultImageIcon(): Promise<string> {
    if (defaultImageIconURL) return Promise.resolve(defaultImageIconURL);
    if (!defaultImageIconFlight) {
        // The host answers ErrFileTypeIconUnsupported on a platform with no
        // icon mechanism — definitive, cached, and resolved to the letter
        // badge below.
        defaultImageIconFlight = (async () => {
            try {
                return String(await AIAssistantDefaultImageIconDataURL() || "");
            } catch {
                return "";
            }
        })();
        void defaultImageIconFlight.then(url => {
            defaultImageIconURL = url;
        });
    }
    return defaultImageIconFlight;
}

export function resetBubaoDefaultImageIconForTests(): void {
    defaultImageIconURL = null;
    defaultImageIconFlight = null;
}

/** The chip's leading icon: the operating system's answer for the
 * attachment's file type, resolved by the shell through the shared attachment
 * cache. Documents answer from the association, an exe or shortcut from its
 * own icon; the lookup never opens the file. Image files answer with the
 * classic Windows image-type icon. While the shell is asked the badge
 * reserves its square, and a type nothing claims (or a host with no icon
 * mechanism) falls back to the extension's letter badge. */
export function BubaoFileIcon({ file }: { file: StewardFile }) {
    const isImage = file.kind === "image";
    const filePath = file.path?.trim() || file.name;
    const cacheKey = fileTypeIconCacheKey(filePath);
    const [iconURL, setIconURL] = useState<string | null>(() => (
        isImage ? defaultImageIconURL : resolvedFileTypeIcons.get(cacheKey)
    ) ?? null);
    useEffect(() => {
        let active = true;
        if (isImage) {
            if (defaultImageIconURL) {
                setIconURL(defaultImageIconURL);
                return;
            }
            setIconURL(null);
            void loadDefaultImageIcon().then(url => {
                if (active) setIconURL(url);
            });
            return () => { active = false; };
        }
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
    }, [isImage, cacheKey, filePath]);
    if (iconURL) {
        // A data URL the WebView cannot decode must not leave a broken-image
        // glyph in the chip: downgrade to the letter badge. The shared cache
        // still holds the URL, so a remount repeats this same cheap fallback.
        return <img
            className="bubao-file-icon"
            data-testid="bubao-attachment-icon"
            src={iconURL}
            alt=""
            draggable={false}
            onError={() => setIconURL("")}
        />;
    }
    const label = attachmentKindLabel(file.name, "");
    if (iconURL === null) {
        return <span className="bubao-file-badge" aria-hidden="true" />;
    }
    return <span className={`bubao-file-badge${label.length > 3 ? " is-long" : ""}`} data-testid="bubao-attachment-badge" aria-hidden="true">{label}</span>;
}
