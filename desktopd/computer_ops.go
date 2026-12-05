package desktopd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// ErrNoDesktop is a restart or reset for a user who has no container yet.
var ErrNoDesktop = errors.New("desktop does not exist")

// ErrDesktopBusy is a restart or reset while a bot of this user is working
// on (or a person has taken over) a screen. Force overrides it.
var ErrDesktopBusy = errors.New("desktop is busy")

// ComputerResult is what Restart and Reset report back to Hub.
type ComputerResult struct {
	Desktop
	Action string `json:"action"`
	// Backup is the image the old container layer was committed to by a
	// reset (operator recovery only). Empty for restart.
	Backup string `json:"backup,omitempty"`
	// Kind is the reset kind that actually ran (software, system or
	// factory). Empty for restart and from desktopd builds before kinds
	// existed, which is how Hub notices it was not honored.
	Kind string `json:"kind,omitempty"`
}

// Restart is "docker restart" for the user's whole computer: every screen's
// browser writes its website login back through the supervisor's own flush
// path, the container stops gracefully (pid 1 flushes the owner again),
// starts, and the supervisor and owner browser are brought back. Volumes and
// the container layer are untouched.
func (s *Service) Restart(ctx context.Context, spec Spec, force bool) (ComputerResult, error) {
	return s.computerOp(ctx, spec, force, "restart")
}

// Reset is the default computer reset: software reset. Callers that only
// send force keep today's behavior.
func (s *Service) Reset(ctx context.Context, spec Spec, force bool) (ComputerResult, error) {
	return s.ResetMode(ctx, spec, force, ResetSoftware)
}

// ResetMode runs one named reset. Software drops the writable layer and
// rebuilds /opt and /usr/local. System does that and also restores
// PackageMounts from the current desktop image. Factory does that and also
// removes /desktops and /home/desktop, so no old login or home file returns.
// Every removed volume keeps one "-prev" backup for an operator.
func (s *Service) ResetMode(ctx context.Context, spec Spec, force bool, mode string) (ComputerResult, error) {
	switch resetMode(mode) {
	case ResetSoftware, ResetSystem, ResetFactory:
		return s.computerReset(ctx, spec, force, resetMode(mode))
	default:
		return ComputerResult{}, fmt.Errorf("%w: reset mode %q", ErrInvalid, strings.TrimSpace(mode))
	}
}

func (s *Service) computerReset(ctx context.Context, spec Spec, force bool, mode string) (ComputerResult, error) {
	return s.computerAct(ctx, spec, force, "reset", mode)
}

func (s *Service) computerOp(ctx context.Context, spec Spec, force bool, action string) (ComputerResult, error) {
	return s.computerAct(ctx, spec, force, action, ResetSoftware)
}

func (s *Service) computerAct(ctx context.Context, spec Spec, force bool, action, mode string) (ComputerResult, error) {
	spec, err := normalize(spec)
	if err != nil {
		return ComputerResult{}, err
	}
	if spec.BotID != "" {
		return ComputerResult{}, fmt.Errorf("%w: %s applies to the owner's computer, not a bot screen", ErrInvalid, action)
	}
	if s.Machines != nil {
		return ComputerResult{}, fmt.Errorf("%w: %s is only supported on the docker runtime", ErrInvalid, action)
	}
	var out ComputerResult
	err = s.withUserContext(ctx, spec.TenantID, spec.UserID, func() error {
		var opErr error
		if action == "reset" {
			out, opErr = s.resetUnlocked(ctx, spec, force, mode)
		} else {
			out, opErr = s.restartUnlocked(ctx, spec, force)
		}
		return opErr
	})
	if err == nil {
		log.Printf("desktopd: %s %s done (force=%v)", action, out.Container, force)
	}
	return out, err
}

// busyBots asks the supervisor which bot screens are working or taken over.
func (s *Service) busyBots(ctx context.Context, name string) ([]string, error) {
	out, err := s.docker(ctx, "exec", name, "python3", "/desktop_supervisor.py", "bots-busy")
	if err != nil {
		if botsBusyUnsupported(err.Error() + out) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: bot busy status: %v", ErrDocker, err)
	}
	var status struct {
		Busy []string `json:"busy"`
	}
	line := statusLine(out)
	if line == "" || json.Unmarshal([]byte(line), &status) != nil {
		return nil, fmt.Errorf("%w: bot busy status is unreadable", ErrDocker)
	}
	return status.Busy, nil
}

func botsBusyUnsupported(text string) bool {
	text = strings.ToLower(text)
	return strings.Contains(text, "usage: desktop_supervisor.py ensure") || strings.Contains(text, "unrecognized arguments") || strings.Contains(text, "invalid choice")
}

// flushAllScreens writes every screen's website login back using the
// supervisor's own flush (which also does the screen -> master write-back).
// These are the bot screens; quiesce flushes the owner after them.
func (s *Service) flushAllScreens(ctx context.Context, name string, spec Spec) {
	if meta, err := s.ReadComputerMeta(spec.TenantID, spec.UserID); err == nil {
		for _, row := range meta.Screens {
			if row.Agent == "" || !desktop.ValidBotID(row.Agent) {
				continue
			}
			key, err := desktop.BotKey(spec.TenantID, spec.UserID, row.Agent)
			if err != nil {
				continue
			}
			// Each screen gets its own write budget, so many bot screens
			// cannot eat the owner's.
			botCtx, cancel := loginWriteContext(ctx)
			_, _ = s.docker(botCtx, "exec", name, "python3", "/desktop_supervisor.py", "flush", key)
			cancel()
		}
	}
}

// quiesce checks busy bots, writes logins back and stops the container.
func (s *Service) quiesce(ctx context.Context, name string, spec Spec, current containerState, force bool) error {
	if !current.Running {
		return nil
	}
	if !force {
		busy, err := s.busyBots(ctx, name)
		if err != nil {
			return err
		}
		if len(busy) > 0 {
			return fmt.Errorf("%w: %d bot screen(s) are working", ErrDesktopBusy, len(busy))
		}
	}
	desktopGates.forget(spec.TenantID, spec.UserID)
	s.flushAllScreens(ctx, name, spec)
	// The owner last, so the master profile ends with the owner's write;
	// then docker stop (pid 1 flushes the owner once more).
	writeCtx, cancel := loginWriteContext(ctx)
	defer cancel()
	s.flushBrowser(writeCtx, name, spec.TenantID, spec.UserID)
	return s.stopContainer(writeCtx, name)
}

func (s *Service) restartUnlocked(ctx context.Context, spec Spec, force bool) (ComputerResult, error) {
	name := containerName(spec.TenantID, spec.UserID)
	current, err := s.inspect(ctx, name)
	if err != nil {
		return ComputerResult{}, err
	}
	if !current.Exists {
		return ComputerResult{}, ErrNoDesktop
	}
	if err := s.quiesce(ctx, name, spec, current, force); err != nil {
		return ComputerResult{}, err
	}
	if key, err := desktop.UserKey(spec.TenantID, spec.UserID); err == nil {
		s.forgetPublished(key)
	}
	if _, err := s.docker(ctx, "start", name); err != nil {
		return ComputerResult{}, err
	}
	// Restore reuses the container (or recreates it for the usual reasons)
	// and starts the supervisor and the owner's browser again.
	if _, err := s.runtime().Restore(ctx, spec); err != nil {
		return ComputerResult{}, err
	}
	running := spec
	running.Image = containerImage(current)
	return ComputerResult{Desktop: desktopOf(running, name, "running"), Action: "restart"}, nil
}

func (s *Service) resetUnlocked(ctx context.Context, spec Spec, force bool, mode string) (ComputerResult, error) {
	mode = resetMode(mode)
	name := containerName(spec.TenantID, spec.UserID)
	current, err := s.inspect(ctx, name)
	if err != nil {
		return ComputerResult{}, err
	}
	// The image must exist before anything is torn down.
	if err := s.installImage(ctx, spec.Image); err != nil {
		return ComputerResult{}, err
	}
	state, err := desktop.StateImage(spec.TenantID, spec.UserID)
	if err != nil {
		return ComputerResult{}, err
	}
	prev := strings.TrimSuffix(state, ":state") + ":prev"
	backup := ""
	// A removed desktop or workspace frees a bridge address the proxy
	// already maps. stopContainer reloads as soon as the desktop stops,
	// because that address is back in IPAM before these deletes. The
	// volume copy below can run longer than the lookup gap, so the map
	// is reloaded once more after both deletes and before that copy. A
	// docker rm error leaves that container's address mapped. A cancelled
	// delete reloads before returning. Neither container present is not
	// a release.
	removed := false
	defer func() {
		if removed {
			s.refreshIsolationProxyModes(ctx)
		}
	}()
	if current.Exists {
		if err := s.quiesce(ctx, name, spec, current, force); err != nil {
			return ComputerResult{}, err
		}
		// Keep the old layer as a one-generation backup an operator can
		// recover packages from. It is never run automatically.
		if _, err := s.docker(ctx, "commit", "--change", "LABEL "+desktop.ImageLabel+"="+strconv.Quote(containerImage(current)), name, prev); err != nil {
			return ComputerResult{}, err
		}
		backup = prev
		// Factory reset removes /desktops and /home/desktop next, so the
		// live files must not be copied into the volumes first.
		if mode != ResetFactory && !privateMountsReady(current.Mounts, spec) {
			if err := s.migrateLiveFiles(ctx, name, spec); err != nil {
				return ComputerResult{}, err
			}
		}
		if err := s.removeRuntimeContainer(ctx, name); err != nil {
			return ComputerResult{}, err
		}
		removed = true
	}
	// The headless workspace mounts the same volumes; a container (even a
	// stopped one) keeps them in use, so it goes before any volume does.
	if work := workspaceName(spec.TenantID, spec.UserID); work != "" {
		if err := s.removeRuntimeContainer(ctx, work); err != nil && !missingObject(err) {
			return ComputerResult{}, err
		} else if err == nil {
			removed = true
		}
	}
	if removed {
		s.refreshIsolationProxyModes(ctx)
		removed = false
	}
	// The mode picks which volumes go back to the current image; each old
	// one is copied to a one-generation "-prev" backup and removed, so
	// docker (and seedPackageVolumes) fill the new empty ones from the image.
	if err := s.resetModeVolumes(ctx, spec, mode); err != nil {
		return ComputerResult{}, err
	}
	// Without :state the new container starts from the clean requested image.
	if _, err := s.docker(ctx, "rmi", state); err != nil && !missingObject(err) {
		log.Printf("desktopd: reset: untag %s: %v", state, err)
	}
	if key, err := desktop.UserKey(spec.TenantID, spec.UserID); err == nil {
		s.forgetPublished(key)
	}
	if _, err := s.runtime().Restore(ctx, spec); err != nil {
		return ComputerResult{}, err
	}
	return ComputerResult{Desktop: desktopOf(spec, name, "running"), Action: "reset", Backup: backup, Kind: mode}, nil
}

// Reset modes. Empty means software, which is today's Reset.
const (
	ResetSoftware = "software"
	ResetSystem   = "system"
	ResetFactory  = "factory"
)

func resetMode(mode string) string {
	switch strings.TrimSpace(mode) {
	case "", ResetSoftware:
		return ResetSoftware
	default:
		return strings.TrimSpace(mode)
	}
}

// softwareResetTargets are the private volumes software reset rebuilds from
// the current desktop image. /desktops (owner and every bot's browser
// profiles and website logins) and /home/desktop are kept, and so are
// PackageMounts.
var softwareResetTargets = map[string]bool{"/opt": true, "/usr/local": true}

// factoryResetTargets are the private volumes only factory reset removes:
// website logins and the home directory.
var factoryResetTargets = map[string]bool{"/desktops": true, "/home/desktop": true}

// ResetBackupSuffix names the one-generation backup of a reset volume.
const ResetBackupSuffix = "-prev"

// resetVolumes lists the volumes one reset mode backs up and removes.
//   - software: /opt and /usr/local.
//   - system: software, plus PackageMounts (/usr, /etc, dpkg, apt).
//   - factory: system, plus /desktops and /home/desktop (every login and file).
func resetVolumes(spec Spec, mode string) ([]desktop.Mount, error) {
	private, err := desktop.PrivateMounts(spec.TenantID, spec.UserID)
	if err != nil {
		return nil, err
	}
	var out []desktop.Mount
	for _, mount := range private {
		if softwareResetTargets[mount.Target] || (mode == ResetFactory && factoryResetTargets[mount.Target]) {
			out = append(out, mount)
		}
	}
	if mode == ResetSystem || mode == ResetFactory {
		pkgs, err := desktop.PackageMounts(spec.TenantID, spec.UserID)
		if err != nil {
			return nil, err
		}
		out = append(out, pkgs...)
	}
	return out, nil
}

// resetModeVolumes backs up and removes the volumes of one reset mode. The
// backup copy runs in a throwaway container of the requested image (it has
// sh and cp); cp -a keeps owners and modes. A missing volume is skipped.
// Each backup keeps one generation for an operator; it is never mounted back.
func (s *Service) resetModeVolumes(ctx context.Context, spec Spec, mode string) error {
	mounts, err := resetVolumes(spec, mode)
	if err != nil {
		return err
	}
	for _, mount := range mounts {
		if _, err := s.docker(ctx, "volume", "inspect", mount.Volume); err != nil {
			if missingObject(err) {
				continue
			}
			return err
		}
		backup := mount.Volume + ResetBackupSuffix
		if _, err := s.docker(ctx, "volume", "rm", "-f", backup); err != nil && !missingObject(err) {
			return err
		}
		if _, err := s.docker(ctx, "volume", "create", backup); err != nil {
			return err
		}
		if _, err := s.docker(ctx, "run", "--rm", "--network", "none", "--entrypoint", "sh",
			"--volume", mount.Volume+":/from:ro", "--volume", backup+":/to",
			spec.Image, "-c", "cp -a /from/. /to/"); err != nil {
			return fmt.Errorf("%w: back up %s: %v", ErrDocker, mount.Volume, err)
		}
		if _, err := s.docker(ctx, "volume", "rm", mount.Volume); err != nil {
			return err
		}
		log.Printf("desktopd: reset(%s): %s backed up to %s and removed", mode, mount.Volume, backup)
	}
	return nil
}
