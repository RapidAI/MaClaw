import { useEffect, useState } from 'react';
import { BotCollabChatDialog } from './BotCollabChatDialog';
import { BOT_COLLAB_CHAT_OPEN_EVENT, type BotCollabChatOpenDetail } from './botCollabChat';

/** Global host: any page or notification detail can ask for the collaboration
 * chat dialog through openBotCollabChat(); the host lives at the app root so
 * the bots tab does not have to be mounted. */
export function BotCollabChatHost({ lang = 'zh-Hans' }: { lang?: string }) {
    const [request, setRequest] = useState<{ target: BotCollabChatOpenDetail; seq: number } | null>(null);
    useEffect(() => {
        const onOpen = (event: Event) => {
            const detail = (event as CustomEvent<BotCollabChatOpenDetail | undefined>).detail;
            const target = detail && typeof detail === 'object' ? detail : {};
            setRequest((prev) => ({ target, seq: (prev?.seq || 0) + 1 }));
        };
        window.addEventListener(BOT_COLLAB_CHAT_OPEN_EVENT, onOpen);
        return () => window.removeEventListener(BOT_COLLAB_CHAT_OPEN_EVENT, onOpen);
    }, []);
    if (!request) return null;
    return (
        <BotCollabChatDialog
            key={request.seq}
            initialTarget={request.target}
            lang={lang}
            onClose={() => setRequest(null)}
        />
    );
}
