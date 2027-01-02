package desktopd

import (
	"context"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// The tool workspace is a headless sibling of the desktop container. bash
// and file calls run in it while the desktop is asleep, so a task that only
// writes files or runs commands never boots Xvfb or Chromium.
//
// It runs the same image as the user's desktop (the private state image
// when there is one), mounts the same private and package volumes, and runs
// as the same unprivileged container: no published ports, no extra
// capabilities, the same memory and cpu limits. ~/, /opt, /usr/local,
// /desktops, and the apt/dpkg roots (/usr, /etc, /var/lib/dpkg, /var/lib/apt)
// are therefore the same files the desktop sees.
// While the desktop is running, bash and file calls go to the desktop
// itself, as before, so a GUI program and a shell see one process space.
//
// Its labels are maclaw.work.*, not maclaw.tenant/maclaw.user: the desktop
// reaper, the admin list and the sleep path never mistake it for a desktop.
const (
	workspacePrefix    = "maclaw-work-"
	workspaceTenantLbl = "maclaw.work.tenant"
	workspaceUserLbl   = "maclaw.work.user"
	workspaceImageLbl  = "maclaw.work.image"
	workspaceHold      = `trap 'exit 0' TERM INT; sleep infinity & wait`
	workspaceStopGrace = "5"
)

// workspaceShmChanged reports whether the running workspace's shared
// memory differs from the size it should have. docker's own value is the
// truth: a label can promise a size the container never got. A value that
// cannot be read is not a reason to recreate — only a known difference is,
// so an old container is left alone instead of being rebuilt on every call.
func workspaceShmChanged(actual, want string) bool {
	have, err := strconv.ParseInt(strings.TrimSpace(actual), 10, 64)
	if err != nil || have <= 0 {
		return false
	}
	size, err := desktop.ShmBytes(want)
	if err != nil {
		return false
	}
	return have != size
}

func workspaceName(tenantID, userID string) string {
	key, err := desktop.UserKey(tenantID, userID)
	if err != nil {
		return ""
	}
	return workspacePrefix + key
}

// toolContainer is the container one bash or file call runs in: the
// desktop while it is running, otherwise the user's workspace, started (or
// created) here. The desktop is never started by this. Call it under the
// user lock (read or write); it takes no lock itself.
func (s *Service) toolContainer(ctx context.Context, spec Spec) (string, bool, error) {
	desktopName := containerName(spec.TenantID, spec.UserID)
	if s == nil || !s.ToolWorkspace || s.Machines != nil {
		// A machine runtime has no Docker sibling; it keeps its own wake.
		return desktopName, true, nil
	}
	running, err := s.containerRunning(ctx, desktopName)
	if err != nil {
		return "", false, err
	}
	if running {
		return desktopName, true, nil
	}
	name, err := s.ensureWorkspace(ctx, spec)
	return name, false, err
}

// workspaceImage is the image the desktop container runs, by id (its state
// image when it has one), so packages the desktop installed are there too
// and a re-committed state tag is noticed. derived reports a state image,
// whose supervisor is refreshed from the base like the desktop's.
func (s *Service) workspaceImage(ctx context.Context, spec Spec) (image string, derived bool, err error) {
	if out, inspectErr := s.docker(ctx, "inspect", "--format", "{{.Image}}|{{.Config.Image}}", containerName(spec.TenantID, spec.UserID)); inspectErr == nil {
		parts := strings.SplitN(strings.TrimSpace(out), "|", 2)
		if len(parts) == 2 && parts[0] != "" {
			return parts[0], parts[1] != spec.Image, nil
		}
	}
	image, err = s.resolveImage(ctx, spec)
	return image, image != spec.Image, err
}

func (s *Service) ensureWorkspace(ctx context.Context, spec Spec) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	gate, _ := s.workspaceGates.LoadOrStore(spec.TenantID+"\x00"+spec.UserID, &sync.Mutex{})
	mutex := gate.(*sync.Mutex)
	if err := lockMutexContext(ctx, mutex); err != nil {
		return "", err
	}
	defer mutex.Unlock()
	return s.ensureWorkspaceLocked(ctx, spec)
}

func (s *Service) ensureWorkspaceLocked(ctx context.Context, spec Spec) (string, error) {
	name := workspaceName(spec.TenantID, spec.UserID)
	if name == "" {
		return "", ErrInvalid
	}
	// Set only after the old container is removed. A first create and a
	// start of an already-correct workspace do not refresh.
	moved := false
	defer func() {
		if moved {
			s.refreshIsolationProxyModes(ctx)
		}
	}()
	image, derived, err := s.workspaceImage(ctx, spec)
	if err != nil {
		return "", err
	}
	// The format still contains maclaw.work.image. Proxy, shared memory and
	// network names are extra fields; a three-field fake keeps the old image
	// and mount checks. The shared memory is docker's own HostConfig value,
	// not a label: an older desktopd wrote maclaw.shm without ever passing
	// --shm-size, so the label can promise a size the container never got.
	format := `{{.State.Running}}|{{index .Config.Labels "` + workspaceImageLbl + `"}}|{{range .Mounts}}{{.Name}}={{.Destination}} {{end}}|{{index .Config.Labels "` + desktopProxyLabel + `"}}|{{.HostConfig.ShmSize}}|{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}`
	out, inspectErr := s.docker(ctx, "inspect", "--format", format, name)
	exists := inspectErr == nil
	if inspectErr != nil && !missingObject(inspectErr) {
		return "", inspectErr
	}
	var containerNets []string
	if exists {
		parts := strings.SplitN(strings.TrimSpace(out), "|", 6)
		needRecreate := false
		reason := ""
		if len(parts) >= 2 && parts[1] != image {
			needRecreate, reason = true, "image "+image
		} else if len(parts) < 3 || !packageMountsReady(parts[2], spec) {
			needRecreate, reason = true, "package volumes"
		} else if len(parts) > 4 && workspaceShmChanged(parts[4], spec.ShmSize) {
			needRecreate, reason = true, "shm size changed"
		}
		if !needRecreate {
			proxy := ""
			var networks []string
			if len(parts) > 3 {
				proxy = labelValue(parts[3])
			}
			if len(parts) > 5 {
				networks = splitNetworkNames(parts[5])
				containerNets = networks
			}
			// Flag off: an empty proxy label is not stale, and "bridge"
			// alone is not a reason. Flag on: empty label and any other
			// network are. Rollback: still being on maclaw-desktops is.
			if netReason := IsolationNetworkReason(s.userIsolation(), networks); netReason != "" {
				needRecreate, reason = true, netReason
			} else if s.userIsolation() && proxy != s.desktopProxy() {
				needRecreate, reason = true, "desktop proxy changed from "+proxy+" to "+s.desktopProxy()
			}
		}
		if needRecreate {
			log.Printf("desktopd: recreating workspace %s (%s)", name, reason)
			if err := s.removeRuntimeContainer(ctx, name); err != nil {
				return "", err
			}
			exists = false
			moved = true
			// Package seeding below can outlast the lookup gap. Drop the freed
			// address now. The deferred reload records the replacement.
			s.refreshIsolationProxyModes(ctx)
		} else if parts[0] == "true" {
			s.noteWorkspaceUse(name)
			if s.userIsolation() && s.isolationContains(name) {
				s.ensureLinuxIsolationLocked(ctx, name, containerNets, "desktopd: workspace")
			}
			return name, nil
		}
	}
	if exists {
		if _, err := s.docker(ctx, "start", name); err != nil {
			return "", err
		}
		if s.userIsolation() {
			s.ensureLinuxIsolationLocked(ctx, name, containerNets, "desktopd: workspace")
		}
		s.noteWorkspaceUse(name)
		return name, nil
	}
	mounts, err := desktop.UserMounts(spec.TenantID, spec.UserID)
	if err != nil {
		return "", err
	}
	if err := s.seedPackageVolumes(ctx, spec, image); err != nil {
		return "", err
	}
	args := []string{
		"run", "-d",
		"--name", name,
		"--entrypoint", "sh",
		"--restart", "no",
		"--memory", spec.Memory,
		"--cpus", spec.CPUs,
	}
	// The workspace is the desktop's sibling, so it gets the desktop's shm
	// size too. docker run without --shm-size hands the container the 64 MiB
	// default, and a build that fills /dev/shm then dies in the workspace
	// while the desktop has room (the desktop container already passes
	// --shm-size, see service.go). An empty size is skipped: docker rejects
	// an empty --shm-size.
	if spec.ShmSize != "" {
		args = append(args, "--shm-size", spec.ShmSize)
	}
	args = append(args,
		"--label", workspaceTenantLbl+"="+spec.TenantID,
		"--label", workspaceUserLbl+"="+spec.UserID,
		"--label", workspaceImageLbl+"="+image,
		"--env", "HOME=/home/desktop",
		"--env", "HTTP_PROXY="+s.desktopProxy(),
		"--env", "HTTPS_PROXY="+s.desktopProxy(),
		"--env", "http_proxy="+s.desktopProxy(),
		"--env", "https_proxy="+s.desktopProxy(),
		"--env", "NO_PROXY="+desktopProxyNoProxy,
		"--env", "no_proxy="+desktopProxyNoProxy,
	)
	// maclaw.tenant stays off this container: the reaper filters that label.
	// The proxy label is written only while isolation is on.
	if s.userIsolation() {
		args = append(args, "--label", desktopProxyLabel+"="+s.desktopProxy())
		args = append(args, LinuxIsolationRunArgs(true)...)
	}
	args = appendUserMountArgs(args, mounts)
	args = append(args, image, "-c", workspaceHold)
	if _, err := s.docker(ctx, args...); err != nil {
		// Two calls raced to create it; the other one won.
		if running, runErr := s.containerRunning(ctx, name); runErr == nil && running {
			s.noteWorkspaceUse(name)
			return name, nil
		}
		return "", err
	}
	if s.userIsolation() {
		if lockErr := s.lockBridgeVethSource(ctx, name, IsolationBridgeDesktops, IsolationDevDesktops); lockErr != nil {
			log.Printf("desktopd: workspace source lock %s: %v", name, lockErr)
			s.noteIsolationPendingReason(name, true, "veth lock failed")
		} else {
			s.noteIsolationPending(name, false)
		}
	}
	if derived {
		s.refreshSupervisor(ctx, name, spec.Image)
	}
	log.Printf("desktopd: started workspace %s (image %s)", name, image)
	s.noteWorkspaceUse(name)
	return name, nil
}

func (s *Service) noteWorkspaceUse(name string) {
	if s != nil && name != "" {
		s.workspaceUse.Store(name, s.now())
	}
}

// noteToolUse refreshes the stamp of whichever container ran the call: the
// desktop's host stamp when it ran on the desktop, the workspace stamp
// otherwise (so a workspace call never keeps a desktop awake).
func (s *Service) noteToolUse(spec Spec, container string, onDesktop bool) {
	if onDesktop {
		s.noteComputerActivity(spec.TenantID, spec.UserID)
		return
	}
	s.noteWorkspaceUse(container)
}

func (s *Service) workspaceIdle() time.Duration {
	if s != nil && s.WorkspaceMaxIdle > 0 {
		return s.WorkspaceMaxIdle
	}
	return WorkspaceIdleDefault
}

// reapWorkspaces stops workspaces with no bash or file call for maxIdle. A
// workspace this process has not seen yet (desktopd restarted) gets a fresh
// stamp, so it lives one more idle period. Callers that pass <=0 get
// workspaceIdle() (WorkspaceMaxIdle or WorkspaceIdleDefault), not the
// historical 10m fallback that used to couple to a short desktop sleep.
func (s *Service) reapWorkspaces(ctx context.Context, maxIdle time.Duration) {
	if maxIdle <= 0 {
		maxIdle = s.workspaceIdle()
	}
	out, err := s.docker(ctx, "ps", "--filter", "label="+workspaceUserLbl, "--format", "{{.Names}}\\t{{.Label \""+workspaceTenantLbl+"\"}}\\t{{.Label \""+workspaceUserLbl+"\"}}")
	if err != nil {
		return
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(strings.TrimSpace(line), "\t")
		if len(fields) != 3 || !strings.HasPrefix(fields[0], workspacePrefix) {
			continue
		}
		name, tenantID, userID := fields[0], fields[1], fields[2]
		v, ok := s.workspaceUse.Load(name)
		if !ok {
			s.noteWorkspaceUse(name)
			continue
		}
		at, _ := v.(time.Time)
		if s.now().Sub(at) < maxIdle || s.userBusy(tenantID, userID) {
			log.Printf("[desktopd] workspace-reap container=%s action=skipped_busy", name)
			continue
		}
		if active, nProcs, topErr := s.workspaceHasActiveProcs(ctx, name); topErr != nil || active {
			if topErr != nil {
				log.Printf("[desktopd] workspace-reap container=%s action=skipped_active_procs reason=top_error err=%v", name, topErr)
			} else {
				log.Printf("[desktopd] workspace-reap container=%s action=skipped_active_procs procs=%d", name, nProcs)
			}
			s.noteWorkspaceUse(name)
			continue
		}
		err := s.withUserContext(ctx, tenantID, userID, func() error {
			if s.userBusy(tenantID, userID) {
				return nil
			}
			// The workspace shares its owner's proxy mode. Stopping it
			// frees the bridge address, so this uses the same reload as
			// every other observed stop.
			return s.stopContainerGrace(context.WithoutCancel(ctx), name, workspaceStopGrace)
		})
		if err != nil {
			log.Printf("[desktopd] workspace stop failed container=%s: %v", name, err)
			continue
		}
		s.workspaceUse.Delete(name)
		log.Printf("[desktopd] workspace-reap container=%s action=stopped procs=0", name)
	}
}

// workspaceHasActiveProcs reports whether a headless workspace container has
// any live process beyond its idle hold shell and sleep infinity. Callers
// treat a non-nil error as fail-safe (do not reap).
func (s *Service) workspaceHasActiveProcs(ctx context.Context, name string) (bool, int, error) {
	out, err := s.docker(ctx, "top", name, "-eo", "pid,comm,args")
	if err != nil {
		return false, 0, err
	}
	lines := strings.Split(out, "\n")
	extra := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "PID") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			continue
		}
		pid := fields[0]
		comm := fields[1]
		args := strings.Join(fields[2:], " ")
		if pid == "1" && comm == "sh" && strings.Contains(args, workspaceHold) {
			continue
		}
		if comm == "sleep" && strings.TrimSpace(args) == "sleep infinity" {
			continue
		}
		extra++
	}
	return extra > 0, extra, nil
}

// EnsureTools is what the bash, file and upload routes call before the op.
// With Docker it starts nothing: the op itself picks the running desktop or
// the workspace. A machine runtime keeps the desktop wake it always had.
func (s *Service) EnsureTools(ctx context.Context, spec Spec) error {
	if s == nil || !s.ToolWorkspace || s.Machines != nil {
		return s.Ensure(ctx, spec)
	}
	_, err := normalize(spec)
	return err
}
