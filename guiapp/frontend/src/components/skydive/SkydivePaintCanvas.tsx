import { useEffect, useRef } from 'react';
import { SkydiveExitPaintingMode } from '../../../wailsjs/go/main/App';

/**
 * G6 painting annotation canvas: a full-screen transparent surface
 * that takes the pointer while painting mode is on. Strokes are
 * drawn locally and discarded on exit; Esc exits painting and
 * resumes dispatch. The window itself is hidden by the Go side.
 */
export default function SkydivePaintCanvas() {
    const canvasRef = useRef<HTMLCanvasElement | null>(null);
    const drawingRef = useRef(false);

    useEffect(() => {
        const canvas = canvasRef.current;
        if (!canvas) return;
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key === 'Escape') {
                if (typeof SkydiveExitPaintingMode === 'function') {
                    try { void Promise.resolve(SkydiveExitPaintingMode()).catch(() => {}); } catch { /* older binding */ }
                }
            }
        };
        window.addEventListener('keydown', onKeyDown);
        const ctx = canvas.getContext('2d');
        if (!ctx) {
            return () => { window.removeEventListener('keydown', onKeyDown); };
        }
        const resize = () => {
            canvas.width = window.innerWidth;
            canvas.height = window.innerHeight;
            ctx.lineWidth = 3;
            ctx.strokeStyle = '#e5484d';
            ctx.lineCap = 'round';
            ctx.lineJoin = 'round';
        };
        resize();
        window.addEventListener('resize', resize);
        const onPointerDown = (event: PointerEvent) => {
            drawingRef.current = true;
            ctx.beginPath();
            ctx.moveTo(event.clientX, event.clientY);
        };
        const onPointerMove = (event: PointerEvent) => {
            if (!drawingRef.current) return;
            ctx.lineTo(event.clientX, event.clientY);
            ctx.stroke();
        };
        const stopDrawing = () => { drawingRef.current = false; };
        canvas.addEventListener('pointerdown', onPointerDown);
        window.addEventListener('pointermove', onPointerMove);
        window.addEventListener('pointerup', stopDrawing);
        window.addEventListener('pointercancel', stopDrawing);
        window.addEventListener('keydown', onKeyDown);
        return () => {
            window.removeEventListener('resize', resize);
            canvas.removeEventListener('pointerdown', onPointerDown);
            window.removeEventListener('pointermove', onPointerMove);
            window.removeEventListener('pointerup', stopDrawing);
            window.removeEventListener('pointercancel', stopDrawing);
            window.removeEventListener('keydown', onKeyDown);
        };
    }, []);

    return (
        <canvas ref={canvasRef} className="skydive-paint-canvas" data-testid="skydive-paint-canvas" />
    );
}
