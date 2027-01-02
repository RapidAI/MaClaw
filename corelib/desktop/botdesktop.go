package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

// Per-bot desktops (desktop_mode=isolated).
//
// An isolated bot drives its own X display inside its owner's container. Every
// layer keeps working with one "desktop user" string: for an isolated bot it
// is the owner's user id, BotUserSep, and the bot id. MaClawSrv and Hub key
// their per-desktop state (runs, holds, views, handoffs) by that string, so
// two bots of one person never share a lock or a picture. Hub resolves the
// Docker service from the bot: a cloud bot stays on the cloud computer, a
// local bot stays on that node's computer. desktopd splits the user again:
// the container is the owner's, the display is the bot's.
const BotUserSep = "::desk::"

// BotDesktopModeIsolated is the per-bot setting that gives a bot its own display.
const (
	BotDesktopModeShared   = "shared"
	BotDesktopModeIsolated = "isolated"
	// BotDesktopModeNone is a bot with no cloud desktop. It does not wake a
	// container and is not offered desktop, computer, or browser tools.
	BotDesktopModeNone = "none"
)

// Bot desktop kinds. A bot binds one kind at create time; it cannot change.
//
// The empty kind is the existing Linux remote desktop whose picture the
// shared/isolated mode picks. The Android kinds run a redroid container
// instead: a tablet or a phone. They always count as a desktop bot for the
// grant, and they never share an owner's Linux screen, so their mode is
// isolated.
const (
	// BotDesktopTypeLinux is the existing Linux remote desktop. Stored empty
	// so bots saved before the field existed read as Linux.
	BotDesktopTypeLinux         = ""
	BotDesktopTypeAndroidTablet = "android_tablet"
	BotDesktopTypeAndroidPhone  = "android_phone"
	// BotDesktopTypeWindows is a Windows container desktop. It is not the
	// Linux XFCE image and it is not a redroid device: docker starts it with
	// Windows isolation, not Linux cgroup flags.
	BotDesktopTypeWindows = "windows"
	// BotDesktopTypeMacOS is an iDroid macOS container desktop. It runs only
	// on an ARM64 Linux Docker host and never shares a Linux or Windows screen.
	BotDesktopTypeMacOS = "macos"
)

// GUI device kinds.
//
// A desktop environment registers one node per computer it drives. The kind
// tells the Hub which device that node is, so the owner can tell a Mac from
// an iOS simulator running on the same Mac.
const (
	// BotDeviceKindMacOS is the Mac's own screen.
	BotDeviceKindMacOS = "macos"
	// BotDeviceKindIOSSimulator is an iOS simulator running on that Mac.
	BotDeviceKindIOSSimulator = "ios_simulator"
)

// NormalizeDeviceKind canonicalizes a device kind. An empty kind is a node
// that drives the machine's own screen.
func NormalizeDeviceKind(kind string) string {
	switch strings.TrimSpace(strings.ToLower(kind)) {
	case BotDeviceKindIOSSimulator:
		return BotDeviceKindIOSSimulator
	case BotDeviceKindMacOS:
		return BotDeviceKindMacOS
	default:
		return ""
	}
}

// ValidDeviceKind reports whether kind names a device the Hub knows. The
// empty kind is the machine's own screen: it is a valid device, not an
// unknown one.
func ValidDeviceKind(kind string) bool {
	switch strings.TrimSpace(strings.ToLower(kind)) {
	case "", BotDeviceKindMacOS, BotDeviceKindIOSSimulator:
		return true
	default:
		return false
	}
}

// DeviceKindName is the label a user reads for one device kind.
func DeviceKindName(kind string) string {
	switch NormalizeDeviceKind(kind) {
	case BotDeviceKindIOSSimulator:
		return "iOS 模拟器"
	case BotDeviceKindMacOS:
		return "macOS 电脑"
	default:
		return ""
	}
}

// BotDesktopTypeIsAndroid reports whether kind is one of the redroid kinds.
func BotDesktopTypeIsAndroid(kind string) bool {
	switch strings.TrimSpace(kind) {
	case BotDesktopTypeAndroidTablet, BotDesktopTypeAndroidPhone:
		return true
	}
	return false
}

// BotDesktopTypeIsWindows reports whether kind is the Windows container
// desktop. Linux and the redroid kinds are not.
func BotDesktopTypeIsWindows(kind string) bool {
	return strings.TrimSpace(kind) == BotDesktopTypeWindows
}

// BotDesktopTypeIsMacOS reports whether kind is the iDroid macOS container
// desktop. Linux, Windows, and the redroid kinds are not.
func BotDesktopTypeIsMacOS(kind string) bool {
	return strings.TrimSpace(kind) == BotDesktopTypeMacOS
}

// BotDesktopTypeIsOwnContainer reports a desktop that has its own container
// and must not inherit the owner's Linux browser proxy.
func BotDesktopTypeIsOwnContainer(kind string) bool {
	return BotDesktopTypeIsAndroid(kind) || BotDesktopTypeIsWindows(kind) || BotDesktopTypeIsMacOS(kind)
}

// NormalizeDesktopType canonicalizes a stored or requested desktop kind.
// Empty and "linux" both read as the Linux kind (empty). Anything else must
// be a known Android kind.
func NormalizeDesktopType(kind string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "", "linux":
		return "", nil
	case BotDesktopTypeAndroidTablet:
		return BotDesktopTypeAndroidTablet, nil
	case BotDesktopTypeAndroidPhone:
		return BotDesktopTypeAndroidPhone, nil
	case BotDesktopTypeWindows:
		return BotDesktopTypeWindows, nil
	case BotDesktopTypeMacOS:
		return BotDesktopTypeMacOS, nil
	}
	return "", fmt.Errorf("%w: desktop_type must be linux, android_tablet, android_phone, windows, or macos", ErrInvalid)
}

// BotDesktopTypeMetadataKey is the instance metadata Hub writes so MaClawSrv
// and desktopd can tell an Android container bot from a Linux desktop bot.
const BotDesktopTypeMetadataKey = "hub_desktop_type"

// BotDesktopOrientationMetadataKey is the instance metadata Hub writes after
// a rotation so the next screen read sees the new orientation without asking
// the container again. Empty means the device's natural orientation.
const BotDesktopOrientationMetadataKey = "hub_desktop_orientation"

// BotDesktopTypeLabel is the device class a bot can read: linux, tablet, or
// phone. The stored desktop type stays empty for Linux; this label does not.
func BotDesktopTypeLabel(kind string) string {
	switch strings.TrimSpace(kind) {
	case BotDesktopTypeAndroidTablet:
		return "tablet"
	case BotDesktopTypeAndroidPhone:
		return "phone"
	case BotDesktopTypeWindows:
		return "windows"
	case BotDesktopTypeMacOS:
		return "macos"
	default:
		return "linux"
	}
}

// BotDesktopTypeName is the human name of a device class, in the language the
// bot's screen answer uses: Linux 电脑桌面, Android 平板, or 手机.
func BotDesktopTypeName(kind string) string {
	switch strings.TrimSpace(kind) {
	case BotDesktopTypeAndroidTablet:
		return "Android 平板"
	case BotDesktopTypeAndroidPhone:
		return "手机"
	case BotDesktopTypeWindows:
		return "Windows 电脑桌面"
	case BotDesktopTypeMacOS:
		return "macOS 电脑桌面"
	default:
		return "Linux 电脑桌面"
	}
}

// BotDesktopOrientationName is 横屏 or 竖屏. An empty orientation is the
// device's natural one: a tablet is wide, a phone and a Linux desktop are tall.
func BotDesktopOrientationName(kind, orientation string) string {
	switch strings.ToLower(strings.TrimSpace(orientation)) {
	case "landscape":
		return "横屏"
	case "portrait":
		return "竖屏"
	}
	if strings.TrimSpace(kind) == BotDesktopTypeAndroidTablet {
		return "横屏"
	}
	return "竖屏"
}

var botIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,80}$`)

// ValidBotID reports whether a bot id can be part of a desktop user.
func ValidBotID(botID string) bool {
	return botIDPattern.MatchString(strings.TrimSpace(botID))
}

// BotDesktopUser is the desktop user of one isolated bot. An empty bot id is
// the owner's own (shared) desktop.
func BotDesktopUser(userID, botID string) string {
	userID = strings.TrimSpace(userID)
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return userID
	}
	if owner, _ := SplitDesktopUser(userID); owner != userID {
		userID = owner
	}
	return userID + BotUserSep + botID
}

// SplitDesktopUser returns the owner user id and the bot id ("" for the
// owner's own desktop). A malformed bot part is kept in the user id, which
// then fails ValidUserID-based checks downstream instead of silently
// opening the owner's desktop.
func SplitDesktopUser(desktopUser string) (string, string) {
	desktopUser = strings.TrimSpace(desktopUser)
	i := strings.Index(desktopUser, BotUserSep)
	if i < 0 {
		return desktopUser, ""
	}
	owner, bot := desktopUser[:i], desktopUser[i+len(BotUserSep):]
	if owner == "" || !ValidBotID(bot) || strings.Contains(bot, "..") || strings.Contains(bot, BotUserSep) {
		return desktopUser, ""
	}
	return owner, bot
}

// BotKey is the supervisor key of one bot display: the owner's UserKey
// followed by 16 hex digits of the bot id. The supervisor accepts it only in
// that owner's container.
func BotKey(tenantID, userID, botID string) (string, error) {
	owner, err := UserKey(tenantID, userID)
	if err != nil {
		return "", err
	}
	botID = strings.TrimSpace(botID)
	if !ValidBotID(botID) || strings.Contains(botID, "..") {
		return "", fmt.Errorf("%w: bot is invalid", ErrInvalid)
	}
	sum := sha256.Sum256([]byte(botID))
	return owner + hex.EncodeToString(sum[:8]), nil
}

// DesktopKey is the supervisor key for a desktop user: the bot key for an
// isolated bot, otherwise the owner's UserKey.
func DesktopKey(tenantID, desktopUser string) (string, error) {
	owner, bot := SplitDesktopUser(desktopUser)
	if bot == "" {
		return UserKey(tenantID, owner)
	}
	return BotKey(tenantID, owner, bot)
}

var desktopKeyPattern = regexp.MustCompile(`^[0-9a-f]{16}([0-9a-f]{16})?$`)

// ValidDesktopKey accepts a user key or a bot key.
func ValidDesktopKey(key string) bool {
	return desktopKeyPattern.MatchString(key)
}
