package guiapp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
)

const (
	desktopLaunchMain          = "main"
	desktopLaunchFileCompanion = "file-companion"
	fileCompanionOpenArg       = "open-file"
	// companionPaperOpenArg opens the downloaded PDF and asks which 文档管理
	// folder it belongs in. open-file does not ask.
	companionPaperOpenArg = "companion-paper-open"
	// fileCompanionQuitArg asks the unified process to quit through the main
	// single-instance channel (`MaClaw open-file --quit`). It is dashed so
	// an "Open with" document — always an absolute path — can never be
	// mistaken for the relay token.
	fileCompanionQuitArg = "--quit"
	// fileCompanionLibraryArg asks the companion to show its 文档管理 view
	// instead of opening a document (`MaClaw open-file --library`). A group
	// join digest's 确认 button launches this so the member lands on the
	// shared-document list.
	fileCompanionLibraryArg = "--library"
)

// desktopLaunch classifies one process argv. Mode is "main" or "file-companion".
// StartHidden is the Darwin document latch: true only when the filtered user
// args are empty on darwin, so applicationWillFinishLaunching does not order
// the main window front before the launch-file batch hook runs.
type desktopLaunch struct {
	Mode        string
	LockID      string
	StartHidden bool
	Paths       []string
	Explicit    bool
	// Notice is a companion-paper failure code. Paths stays empty.
	Notice string
	// Place is set only for a browser add. The companion asks for a folder.
	Place bool
	// Quit is the open-file --quit request: a companion launch whose only
	// arguments are quit tokens. Paths stays empty; the unified app quits
	// instead of opening a document.
	Quit bool
	// Library is the open-file --library request: a companion launch whose
	// only arguments are library tokens. Paths stays empty; the window
	// reveals its 文档管理 view instead of a document.
	Library bool
}

// fileCompanionLockID is the retired companion lock, retained only so stale
// locks from the former process can be cleaned up during upgrades.
func fileCompanionLockID() string {
	return singleInstanceUniqueID() + "-file-companion"
}

func classifyDesktopLaunch(args []string) desktopLaunch {
	return classifyDesktopLaunchForOS(args, goruntime.GOOS)
}

// classifyDesktopLaunchForOS is the shipped argv classifier. goos selects the
// Darwin latch only; file existence checks use the host filesystem so a
// Windows test can still assert StartHidden for darwin.
func classifyDesktopLaunchForOS(args []string, goos string) desktopLaunch {
	return classifyDesktopLaunchForOSInDir(args, goos, "")
}

func classifyDesktopLaunchForOSInDir(args []string, goos, workingDir string) desktopLaunch {
	user := desktopUserArgs(args)
	filtered := filterDesktopLaunchNoise(user)
	main := desktopLaunch{Mode: desktopLaunchMain, LockID: singleInstanceUniqueID()}
	if len(filtered) == 0 {
		// Finder, Dock, and cold Open With arrive with an empty tail or only
		// a legacy -psn_* serial. They stay on the main lock. The latch hides
		// that process until the post-launch batch hook; it is not used for
		// open-file, autostart, or any non-darwin launch.
		main.StartHidden = goos == "darwin"
		return main
	}
	// The mode slot is the exact token the installer writes. It selects the
	// companion launch intent. It is not a path, and it is not resolved against
	// the working directory. CommandLineToArgvW has already removed quotes, so
	// a relative path is a document, not another way to spell the mode.
	if filtered[0] == fileCompanionOpenArg || filtered[0] == companionPaperOpenArg {
		paths := pathsAfterLaunchMode(user, filtered[0])
		if companionPathsRequestQuit(paths) {
			return desktopLaunch{
				Mode:     desktopLaunchFileCompanion,
				LockID:   fileCompanionLockID(),
				Explicit: true,
				Quit:     true,
			}
		}
		if filtered[0] == fileCompanionOpenArg && companionPathsRequestLibrary(paths) {
			return desktopLaunch{
				Mode:     desktopLaunchFileCompanion,
				LockID:   fileCompanionLockID(),
				Explicit: true,
				Library:  true,
			}
		}
		return desktopLaunch{
			Mode:     desktopLaunchFileCompanion,
			LockID:   fileCompanionLockID(),
			Paths:    paths,
			Explicit: true,
			Place:    filtered[0] == companionPaperOpenArg,
		}
	}
	if filtered[0] == companionPaperNoticeArg {
		code := ""
		if len(filtered) >= 2 {
			code = filtered[1]
		}
		// A free-text reason is not a notice. It stays on the main lock.
		if !companionPaperNoticeCode(code) {
			return main
		}
		return desktopLaunch{
			Mode:     desktopLaunchFileCompanion,
			LockID:   fileCompanionLockID(),
			Notice:   code,
			Explicit: true,
		}
	}
	if desktopArgsAreKnownSubcommand(filtered) {
		return main
	}
	if paths, ok := existingNonDirectoryFilesInDir(filtered, workingDir); ok {
		return desktopLaunch{
			Mode:   desktopLaunchFileCompanion,
			LockID: fileCompanionLockID(),
			Paths:  paths,
		}
	}
	return main
}

func desktopUserArgs(args []string) []string {
	if len(args) <= 1 {
		return nil
	}
	return args[1:]
}

// filterDesktopLaunchNoise drops empty strings and legacy Launch Services
// -psn* serials. argv[0] is never included.
func filterDesktopLaunchNoise(user []string) []string {
	if len(user) == 0 {
		return nil
	}
	out := make([]string, 0, len(user))
	for _, arg := range user {
		if arg == "" || strings.HasPrefix(arg, "-psn") {
			continue
		}
		out = append(out, arg)
	}
	return out
}

// pathsAfterOpenFile keeps the document arguments after the mode token.
// Only that slot is the mode. Later arguments are documents, including a
// file whose name is open-file. A missing or directory path stays in the
// list so the companion can show an error tab instead of dropping the batch.
// -psn noise before the token is ignored; arguments after the token are
// paths, not launch serials.
func pathsAfterOpenFile(user []string) []string {
	return pathsAfterLaunchMode(user, fileCompanionOpenArg)
}

// companionPathsRequestQuit reports that the companion launch is only a quit
// relay: at least one argument after the mode token and every one of them is
// a dashed quit token. A bare "quit" stays a relative document name; a token
// mixed with real paths is treated as a (missing) document, not a quit.
func companionPathsRequestQuit(paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	for _, path := range paths {
		if path != "--quit" && path != "-quit" {
			return false
		}
	}
	return true
}

// companionPathsRequestLibrary reports that the companion launch is only a
// 文档管理 request: at least one argument after the mode token and every one
// of them is a dashed library token. A token mixed with real paths is treated
// as a (missing) document, the same compromise the quit relay makes.
func companionPathsRequestLibrary(paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	for _, path := range paths {
		if path != "--library" && path != "-library" {
			return false
		}
	}
	return true
}

func pathsAfterLaunchMode(user []string, mode string) []string {
	seen := false
	var paths []string
	for _, arg := range user {
		if !seen {
			if arg == "" || strings.HasPrefix(arg, "-psn") {
				continue
			}
			if arg == mode {
				seen = true
			}
			continue
		}
		if arg == "" {
			continue
		}
		paths = append(paths, arg)
	}
	if paths == nil {
		return []string{}
	}
	return paths
}

func desktopArgsAreKnownSubcommand(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "init", "autostart", "remote-smoke", "generate-mobile-pwa-shell", "generate-android-pwa-shell", "mcp":
			return true
		}
		lower := strings.ToLower(arg)
		if lower == "tui" || lower == "ui" {
			return true
		}
		if strings.HasPrefix(lower, "maclaw://") {
			return true
		}
	}
	return false
}

func existingNonDirectoryFilesInDir(paths []string, workingDir string) ([]string, bool) {
	if len(paths) == 0 {
		return nil, false
	}
	resolved := make([]string, 0, len(paths))
	for _, path := range paths {
		if strings.ContainsRune(path, 0) {
			return nil, false
		}
		candidate := path
		if workingDir != "" && !filepath.IsAbs(candidate) {
			candidate = filepath.Join(workingDir, candidate)
		}
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			return nil, false
		}
		resolved = append(resolved, candidate)
	}
	return resolved, true
}

var errFileCompanionNULPath = errors.New("file companion path contains NUL")

// fileCompanionCanonicalPath is the identity used for grants, dedupe, and the
// session id. Abs, then EvalSymlinks; a missing target keeps the absolute
// path. Windows folds the entire path with strings.ToLower, not only the drive.
func fileCompanionCanonicalPath(path string) (string, error) {
	return fileCompanionCanonicalPathForOS(path, goruntime.GOOS)
}

func fileCompanionCanonicalPathForOS(path, goos string) (string, error) {
	identity, _, err := fileCompanionPathIdentityForOS(path, goos)
	return identity, err
}

// fileCompanionPathIdentity is the canonical path plus the path with the
// casing stored on disk. Windows lowercases the identity so two spellings
// share one tab; the display path keeps the name the user sees.
func fileCompanionPathIdentity(path string) (identity, display string, err error) {
	return fileCompanionPathIdentityForOS(path, goruntime.GOOS)
}

func fileCompanionPathIdentityForOS(path, goos string) (identity, display string, err error) {
	if strings.ContainsRune(path, 0) {
		return "", "", errFileCompanionNULPath
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	display = abs
	if resolved, rerr := filepath.EvalSymlinks(abs); rerr == nil && resolved != "" {
		display = resolved
	}
	identity = display
	if goos == "windows" {
		identity = strings.ToLower(identity)
	}
	return identity, display, nil
}

// fileCompanionSessionID is fc_ plus the first 16 bytes of SHA-256(canonical),
// hex-encoded (32 characters).
func fileCompanionSessionID(canonical string) string {
	sum := sha256.Sum256([]byte(canonical))
	return "fc_" + hex.EncodeToString(sum[:16])
}
