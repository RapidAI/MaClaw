/**
 * The app's own pet motion switches (设置 → 宠物).
 *
 * The browser's `prefers-reduced-motion` media query is not a usable signal
 * for this app: the WebView2 reports it from the *display's* animation
 * capability (Windows exposes SPI_GETCLIENTAREAANIMATION per monitor), so the
 * mascot froze whenever the window landed on the other monitor — with nothing
 * on screen to explain it. The desktop pet already follows the app's own
 * switches (isPetMotionEnabled in Go), and every surface that shows the pet
 * now follows the same rule.
 */
export function petMotionAllowed(config: {
    pet_motion_enabled?: boolean;
    pet_reduced_motion?: boolean;
} | null | undefined): boolean {
    if (!config) return true;
    if (config.pet_motion_enabled === false) return false;
    if (config.pet_reduced_motion === true) return false;
    return true;
}
