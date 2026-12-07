import { useEffect, useState } from "react";
import { attachmentKindLabel, fileTypeIconCacheKey, loadFileTypeIcon, resolvedFileTypeIcons } from "../ai/attachmentFileTypeIcon";
import type { StewardFile } from "./bubaoSteward";

/** The chip's leading icon: the icon the operating system associates with the
 * attachment's file type, resolved by the shell through the shared attachment
 * cache. Documents answer from the association, an exe or shortcut from its
 * own icon; the lookup never opens the file. While the shell is asked the
 * badge reserves its square, and a type nothing claims (or a host with no
 * icon mechanism) falls back to the extension's letter badge. */
export function BubaoFileIcon({ file }: { file: StewardFile }) {
    const filePath = file.path?.trim() || file.name;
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
