/**
 * 桌面类型图标（新建 MBot 的桌面类型单选用）：设备外框 + 框内系统吉祥物。
 * 显示器里是 Tux 企鹅（Linux 远程桌面），平板/手机框里是安卓机器人。
 * 设备轮廓用 currentColor（随卡片文字色/主题翻转），吉祥物用固定系统色；
 * 企鹅深色身体在深色主题下由 CSS 给 .dt-tux-shape 补一圈浅描边。
 */

const FRAME = { fill: 'none', stroke: 'currentColor', strokeWidth: 2.6, strokeLinecap: 'round' as const };

function Tux() {
    return (
        <svg x="12.5" y="9.8" width="23" height="23" viewBox="0 0 48 48" aria-hidden="true">
            {/* 企鹅（48 格简化剪影：黑身白肚 + 橙喙橙脚） */}
            <ellipse cx="17.8" cy="44.4" rx="4.7" ry="2.1" fill="var(--dt-tux-orange, #f59e0b)" transform="rotate(-9 17.8 44.4)" />
            <ellipse cx="30.2" cy="44.4" rx="4.7" ry="2.1" fill="var(--dt-tux-orange, #f59e0b)" transform="rotate(9 30.2 44.4)" />
            <ellipse className="dt-tux-shape" cx="24" cy="29.5" rx="11.4" ry="15.2" fill="var(--dt-tux-body, #212a35)" />
            <circle className="dt-tux-shape" cx="24" cy="11.6" r="8" fill="var(--dt-tux-body, #212a35)" />
            <rect className="dt-tux-shape" x="17.6" y="10" width="12.8" height="10" fill="var(--dt-tux-body, #212a35)" />
            <ellipse cx="24" cy="33" rx="6.9" ry="10.3" fill="#fff" />
            <circle cx="21" cy="10.2" r="2.5" fill="#fff" />
            <circle cx="27" cy="10.2" r="2.5" fill="#fff" />
            <circle cx="21.5" cy="10.7" r="1.1" fill="var(--dt-tux-body, #212a35)" />
            <circle cx="26.5" cy="10.7" r="1.1" fill="var(--dt-tux-body, #212a35)" />
            <path d="M20.5 14.6c0-1.5 1.6-2.7 3.5-2.7s3.5 1.2 3.5 2.7-1.6 2.8-3.5 2.8-3.5-1.3-3.5-2.8z" fill="var(--dt-tux-orange, #f59e0b)" />
        </svg>
    );
}

function AndroidRobot({ x, y, size }: { x: number; y: number; size: number }) {
    return (
        <svg x={x} y={y} width={size} height={size} viewBox="0 0 24 24" aria-hidden="true">
            {/* 安卓机器人（天线 + 头盔 + 圆柱身 + 双臂） */}
            <g fill="var(--dt-android, #3ddc84)">
                <path d="M8.8 4.7 7.1 2.3" stroke="var(--dt-android, #3ddc84)" strokeWidth="1.6" strokeLinecap="round" fill="none" />
                <path d="M15.2 4.7l1.7-2.4" stroke="var(--dt-android, #3ddc84)" strokeWidth="1.6" strokeLinecap="round" fill="none" />
                <path d="M4.9 10.6a7.1 7.1 0 0 1 14.2 0z" />
                <path d="M7.4 12.2h9.2v5.5a3.8 3.8 0 0 1-3.8 3.8h-1.6a3.8 3.8 0 0 1-3.8-3.8z" />
                <path d="M4.8 12.9a1.5 1.5 0 0 1 3 0v3.5a1.5 1.5 0 1 1-3 0z" />
                <path d="M16.2 12.9a1.5 1.5 0 0 1 3 0v3.5a1.5 1.5 0 1 1-3 0z" />
            </g>
            <circle cx="9.5" cy="7.9" r="1.05" fill="#fff" />
            <circle cx="14.5" cy="7.9" r="1.05" fill="#fff" />
        </svg>
    );
}

function WindowsPane({ x, y, size }: { x: number; y: number; size: number }) {
    return (
        <svg x={x} y={y} width={size} height={size} viewBox="0 0 24 24" aria-hidden="true">
            <g fill="var(--dt-windows, #0078d4)">
                <rect x="2.5" y="2.5" width="8.6" height="8.6" rx="1.2" />
                <rect x="12.9" y="2.5" width="8.6" height="8.6" rx="1.2" />
                <rect x="2.5" y="12.9" width="8.6" height="8.6" rx="1.2" />
                <rect x="12.9" y="12.9" width="8.6" height="8.6" rx="1.2" />
            </g>
        </svg>
    );
}

/** 按 desktop_type / device_kind 给图标；未知 id 退化为空显示器轮廓。
 * linux=显示器+企鹅，windows=PocketNT 容器显示器+Windows 标志+容器角标，
 * windows_host=物理机显示器+Windows 标志，macos=显示器，ios_simulator=手机轮廓，
 * android_* = 平板/手机轮廓 + 安卓机器人。 */
export function DesktopTypeIcon({ id }: { id: string }) {
    if (id === 'linux') {
        return (
            <svg viewBox="0 0 48 48" aria-hidden="true">
                <rect {...FRAME} x="5" y="7" width="38" height="26.5" rx="3.5" />
                <path {...FRAME} d="M24 33.8v5.2" />
                <path {...FRAME} d="M15.5 43h17" />
                <Tux />
            </svg>
        );
    }
    if (id === 'windows') {
        return (
            <svg viewBox="0 0 48 48" aria-hidden="true">
                <rect {...FRAME} x="5" y="7" width="38" height="26.5" rx="3.5" />
                <path {...FRAME} d="M24 33.8v5.2" />
                <path {...FRAME} d="M15.5 43h17" />
                <WindowsPane x={15.5} y={11.8} size={17} />
                {/* 右下角容器立方体角标：区分 Docker/PocketNT Windows 与物理机 Windows */}
                <polygon className="dt-win-badge" points="39,28 45.5,31.5 45.5,38.5 39,42 32.5,38.5 32.5,31.5" stroke="currentColor" strokeWidth="2.1" strokeLinejoin="round" />
                <path d="M32.5 31.5 39 35l6.5-3.5M39 35v7" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" />
            </svg>
        );
    }
    if (id === 'windows_host') {
        return (
            <svg viewBox="0 0 48 48" aria-hidden="true">
                <rect {...FRAME} x="5" y="7" width="38" height="26.5" rx="3.5" />
                <path {...FRAME} d="M24 33.8v5.2" />
                <path {...FRAME} d="M15.5 43h17" />
                <WindowsPane x={15.5} y={11.8} size={17} />
            </svg>
        );
    }
    if (id === 'android_tablet') {
        return (
            <svg viewBox="0 0 48 48" aria-hidden="true">
                <rect {...FRAME} x="12" y="5.5" width="24" height="37" rx="4" />
                <circle cx="24" cy="9.2" r="1.05" fill="currentColor" />
                <AndroidRobot x={17} y={17.6} size={14} />
            </svg>
        );
    }
    if (id === 'android_phone') {
        return (
            <svg viewBox="0 0 48 48" aria-hidden="true">
                <rect {...FRAME} x="16.5" y="4.5" width="15" height="39" rx="4" />
                <circle cx="24" cy="8.3" r="1" fill="currentColor" />
                <AndroidRobot x={18.6} y={17.9} size={10.8} />
            </svg>
        );
    }
    if (id === 'ios_simulator') {
        // iOS 模拟器：裸手机轮廓（带机器人的手机是 Android）。
        return (
            <svg viewBox="0 0 48 48" aria-hidden="true">
                <rect {...FRAME} x="16.5" y="4.5" width="15" height="39" rx="4" />
                <circle cx="24" cy="8.3" r="1" fill="currentColor" />
            </svg>
        );
    }
    // macos 与未知 id：裸显示器轮廓（有企鹅的显示器是 Linux）。
    return (
        <svg viewBox="0 0 48 48" aria-hidden="true">
            <rect {...FRAME} x="5" y="7" width="38" height="26.5" rx="3.5" />
            <path {...FRAME} d="M24 33.8v5.2" />
            <path {...FRAME} d="M15.5 43h17" />
        </svg>
    );
}
