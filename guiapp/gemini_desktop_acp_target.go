package guiapp

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
)

// The Gemini for Windows desktop ACP bridge (cmd/gemini-desktop-acp) reuses the
// desktop app's signed-in account: it drives the real Gemini window through UI
// Automation and speaks ACP NDJSON on stdio. Discovery only looks for the
// bridge binary; it never starts Gemini or the bridge.
const (
	geminiDesktopACPBridgeBase     = "gemini-desktop-acp"
	geminiDesktopACPProviderID     = "gemini-desktop"
	geminiDesktopACPChatProviderID = "gemini-desktop-chat"
)

func geminiDesktopACPBridgeName() string {
	if runtime.GOOS == "windows" {
		return geminiDesktopACPBridgeBase + ".exe"
	}
	return geminiDesktopACPBridgeBase
}

// resolveGeminiDesktopACPBridge returns the absolute path of the
// gemini-desktop-acp bridge binary, or "" when it is not installed.
func resolveGeminiDesktopACPBridge() string {
	name := geminiDesktopACPBridgeName()
	if override := strings.TrimSpace(os.Getenv("MACLAW_GEMINI_DESKTOP_ACP")); override != "" {
		if st, err := os.Stat(override); err == nil && !st.IsDir() {
			if abs, err := filepath.Abs(override); err == nil {
				return abs
			}
			return override
		}
	}
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), name))
	}
	base := corelib.MaclawBaseDir()
	if base != "" {
		candidates = append(candidates,
			filepath.Join(base, "bin", name),
			filepath.Join(base, name),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(wd, "dist", name),
			filepath.Join(wd, name),
		)
	}
	if p, err := exec.LookPath(geminiDesktopACPBridgeBase); err == nil {
		candidates = append(candidates, p)
	}
	if p, err := exec.LookPath(name); err == nil {
		candidates = append(candidates, p)
	}
	for _, c := range candidates {
		if strings.TrimSpace(c) == "" {
			continue
		}
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			if abs, err := filepath.Abs(c); err == nil {
				return abs
			}
			return c
		}
	}
	return ""
}
