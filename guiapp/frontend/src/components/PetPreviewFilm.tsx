import { useEffect, useRef } from 'react';

/**
 * Plays a pack's own rendered performance. The clock writes the image
 * directly so the settings panel does not re-render on every frame.
 * `play` is the app motion switch. A still film stays on the first frame
 * and does not fall back to scaling the picture.
 */
export function PetPreviewFilm({
    frames,
    frameMS,
    play,
    alt,
}: {
    frames: readonly string[];
    frameMS: number;
    play: boolean;
    alt: string;
}) {
    const imgRef = useRef<HTMLImageElement>(null);

    useEffect(() => {
        const img = imgRef.current;
        if (!img || frames.length === 0) return undefined;
        const decoded = frames.map((src) => {
            const image = new Image();
            image.src = src;
            return image;
        });
        let index = 0;
        img.src = frames[0];
        if (!play || frames.length < 2) return undefined;
        const step = frameMS > 0 ? frameMS : 50;
        let last = performance.now();
        let acc = 0;
        let raf = 0;
        const tick = (now: number) => {
            acc += now - last;
            last = now;
            if (acc >= step) {
                const hops = Math.floor(acc / step);
                acc -= hops * step;
                index = (index + hops) % frames.length;
                const next = decoded[index];
                if (next.complete && next.naturalWidth > 0) img.src = next.src;
                else img.src = frames[index];
            }
            raf = window.requestAnimationFrame(tick);
        };
        raf = window.requestAnimationFrame(tick);
        return () => window.cancelAnimationFrame(raf);
    }, [frames, frameMS, play]);

    return (
        <img
            ref={imgRef}
            src={frames[0] || ''}
            alt={alt}
            className="pet-preview-image"
            draggable={false}
        />
    );
}
