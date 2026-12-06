import { useEffect, useState } from "react";
import { EVENT_OPEN_BUBAO_WORKBENCH } from "../../constants/events";
import { BubaoWorkbench, type BubaoCatalogTask, type BubaoSavedPet } from "./BubaoWorkbench";
import type { BubaoProfileRef, BubaoProviderRef } from "./bubaoSteward";

interface Props {
    lang?: string;
    underlyingTabId?: string | null;
    tasks?: BubaoCatalogTask[];
    livePaths?: readonly string[];
    savedPet?: BubaoSavedPet;
    profile?: BubaoProfileRef | null;
    providers?: BubaoProviderRef[];
    availability?: string;
    onOpenTask: (projectPath: string) => void;
}

export function BubaoWorkbenchHost({
    lang,
    underlyingTabId,
    tasks,
    livePaths,
    savedPet,
    profile,
    providers,
    availability,
    onOpenTask,
}: Props) {
    const [open, setOpen] = useState(false);
    const [pinnedTab, setPinnedTab] = useState<string | null>(null);

    useEffect(() => {
        const onOpen = () => {
            setPinnedTab(underlyingTabId ?? null);
            setOpen(true);
        };
        window.addEventListener(EVENT_OPEN_BUBAO_WORKBENCH, onOpen);
        return () => window.removeEventListener(EVENT_OPEN_BUBAO_WORKBENCH, onOpen);
    }, [underlyingTabId]);

    if (!open) return null;
    return (
        <BubaoWorkbench
            lang={lang}
            underlyingTabId={pinnedTab}
            tasks={tasks}
            livePaths={livePaths}
            savedPet={savedPet}
            profile={profile}
            providers={providers}
            availability={availability}
            onOpenTask={onOpenTask}
            onClose={() => setOpen(false)}
        />
    );
}
