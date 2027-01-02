package desktopd

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// reaper stops desktops idle for longer than maxIdle. It runs on the Docker
// host itself, so it also catches containers Hub can no longer name: a user
// assignment moved to another service, a Hub restart that lost bookkeeping,
// or a MaClawSrv crash before its stop call. The supervisor's stop flushes
// the website login and signals the session inside the container; it does not
// stop the container. After that call the reaper checks the container and,
// when it is still running, falls back to docker stop (the same grace period
// as Service.Stop). A container left up because an isolated bot display is
// busy is not a failure.
type reaper struct {
	interval time.Duration
	maxIdle  time.Duration
	// stage2 flushes and syncs the four volumes before docker stop. A failed
	// sync leaves the container running. Off keeps the historical stop, which
	// does not call the syncer.
	stage2 bool
}

// StartReaper launches the background idle reconciler. Call with maxIdle <= 0
// to keep the previous behaviour of never reaping.
func (s *Service) StartReaper(ctx context.Context, interval, maxIdle time.Duration) {
	if s == nil || maxIdle <= 0 {
		return
	}
	if interval <= 0 {
		interval = 10 * time.Minute
	}
	r := &reaper{interval: interval, maxIdle: maxIdle, stage2: s.Stage2Sleep}
	go r.loop(ctx, s)
}

func (r *reaper) loop(ctx context.Context, s *Service) {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.once(ctx, s)
			// Workspaces keep their own idle budget. Passing the desktop
			// timeout here used to stop a workspace 20m after the last bash
			// call whenever the desktop sleep was shortened.
			s.reapWorkspaces(ctx, s.workspaceIdle())
			// Flush Stage-2 sleeping volumes modified offline via Volume-Direct FS.
			s.syncDirtySleepingVolumes(ctx)
		}
	}
}

type idleStatus struct {
	Running     bool `json:"running"`
	IdleSeconds int  `json:"idle_seconds"`
	Known       bool `json:"known"`
}

// once stops every running desktop whose supervisor reports it idle beyond
// the limit, and checkpoints every bot's open-time usage meter. Unknown or
// unreadable states are left alone.
func (r *reaper) once(ctx context.Context, s *Service) {
	out, err := s.docker(ctx, "ps", "--filter", "label=maclaw.tenant", "--format", "{{.Names}}\\t{{.Label \"maclaw.tenant\"}}\\t{{.Label \"maclaw.user\"}}\\t{{.Label \"maclaw.desktop_kind\"}}")
	if err != nil {
		return
	}
	for _, line := range strings.Split(out, "\n") {
		// Trim only the newline tail: the kind label of a Linux desktop is an
		// empty trailing field, and TrimSpace would swallow its tab and turn
		// four fields into three.
		line = strings.TrimRight(line, "\r")
		fields := strings.Split(line, "\t")
		if len(fields) != 4 {
			continue
		}
		container, tenantID, userID, kind := fields[0], fields[1], fields[2], strings.TrimSpace(fields[3])
		if container == "" || tenantID == "" || userID == "" {
			continue
		}
		// A redroid container is one bot's whole computer and has no Linux
		// supervisor: checkpoint its meter from the container state, and when
		// it has been idle past maxIdle (measured by hostIdle or, after a
		// desktopd restart / for orphaned bots, container StartedAt), stop it
		// so idle Android containers cannot accumulate and exhaust host RAM.
		if kind == "redroid" {
			running, runErr := s.containerRunning(ctx, container)
			if runErr == nil {
				s.noteBotUsageForUser(tenantID, userID, running, nil)
			}
			if running && r.maxIdle > 0 && !s.userBusy(tenantID, userID) {
				if idle, known := s.redroidIdleAge(ctx, container, tenantID, userID); known && idle >= r.maxIdle {
					log.Printf("[desktopd] reaping idle redroid container=%s tenant=%s user=%s idle=%s", container, tenantID, userID, idle.Round(time.Second))
					stopped := false
					if stopErr := s.withUserContext(ctx, tenantID, userID, func() error {
						if s.userBusy(tenantID, userID) {
							return nil
						}
						if age, ok := s.hostIdle(tenantID, userID); ok && age < r.maxIdle {
							return nil
						}
						if err := s.stopContainer(ctx, container); err != nil {
							return err
						}
						stopped = true
						return nil
					}); stopErr != nil {
						log.Printf("[desktopd] reaper redroid stop failed container=%s tenant=%s user=%s: %v", container, tenantID, userID, stopErr)
					} else if stopped {
						s.noteBotUsageForUser(tenantID, userID, false, nil)
					}
				}
			}
			continue
		}
		key, err := desktop.UserKey(tenantID, userID)
		if err != nil {
			continue
		}
		// Checkpoint every open bot interval on this desktop: a read of the
		// bot display settles the meter, so usage advances even when nobody
		// is watching. A failed read closes the interval — the charge may
		// include a short post-stop tail, bounded by this tick.
		if meta, metaErr := s.ReadComputerMeta(tenantID, userID); metaErr == nil {
			for botID, entry := range meta.BotUsage {
				if entry.RunningSince == "" {
					continue
				}
				spec := Spec{TenantID: tenantID, UserID: userID, BotID: botID}
				if _, _, err := s.botDisplay(ctx, spec); err != nil {
					s.noteBotUsage(spec, false, nil)
				}
			}
		}
		statusOut, err := s.docker(ctx, "exec", container, "python3", "/desktop_supervisor.py", "idle", key)
		if err != nil {
			continue
		}
		var status idleStatus
		if line := statusLine(statusOut); line != "" {
			err = json.Unmarshal([]byte(line), &status)
		}
		if err != nil || !status.Known || !status.Running {
			continue
		}
		if time.Duration(status.IdleSeconds)*time.Second < r.maxIdle {
			continue
		}
		// File, bash, and http refresh the host stamp. They do not refresh the
		// supervisor last_used. The same maxIdle applies. A recent stamp leaves
		// the container up. An older stamp does not stretch the limit.
		if age, ok := s.hostIdle(tenantID, userID); ok && age < r.maxIdle {
			continue
		}
		log.Printf("[desktopd] reaping idle desktop container=%s tenant=%s user=%s idle=%ds", container, tenantID, userID, status.IdleSeconds)
		if err := s.withUserContext(ctx, tenantID, userID, func() error {
			return r.stopOne(ctx, s, container, tenantID, userID, key)
		}); err != nil {
			log.Printf("[desktopd] reaper stop failed container=%s tenant=%s user=%s: %v", container, tenantID, userID, err)
		}
	}
}

// stopOne stops one idle desktop and checks that it actually went down.
// The supervisor stop error is logged here and does not by itself abort the
// docker stop fallback: a failed exec used to be discarded, and the container
// stayed up with only the "reaping" line in the log.
func (r *reaper) stopOne(ctx context.Context, s *Service, container, tenantID, userID, key string) error {
	stopCtx := context.WithoutCancel(ctx)
	if s.userBusy(tenantID, userID) {
		log.Printf("[desktopd] idle desktop container=%s tenant=%s user=%s left running because apt or bash is in progress", container, tenantID, userID)
		return nil
	}
	if r.stage2 {
		// A busy bot display, a failed flush, or a failed sync does not reach
		// docker stop. Sleep does not commit an image or delete a volume.
		busy, busyErr := s.containerHasBusyBot(stopCtx, container)
		if busyErr != nil {
			log.Printf("[desktopd] idle desktop container=%s tenant=%s user=%s left running because bot state is unknown: %v", container, tenantID, userID, busyErr)
			return nil
		}
		if busy {
			log.Printf("[desktopd] idle desktop container=%s tenant=%s user=%s left running because a bot display is busy", container, tenantID, userID)
			return nil
		}
		if err := s.runtime().Snapshot(stopCtx, Spec{TenantID: tenantID, UserID: userID}); err != nil {
			log.Printf("[desktopd] stage2 sleep left container running container=%s tenant=%s user=%s: %v", container, tenantID, userID, err)
			return nil
		}
		if s.wakeWanted(tenantID, userID) {
			log.Printf("[desktopd] stage2 sleep abandoned container=%s tenant=%s user=%s: ensure arrived after flush", container, tenantID, userID)
			s.markComputerRunning(Spec{TenantID: tenantID, UserID: userID})
			return nil
		}
	}
	_, stopErr := s.docker(stopCtx, "exec", container, "python3", "/desktop_supervisor.py", "stop", key)
	if stopErr != nil {
		log.Printf("[desktopd] reaper supervisor stop failed container=%s tenant=%s user=%s: %v", container, tenantID, userID, stopErr)
	}
	running, err := s.containerRunning(stopCtx, container)
	if err != nil {
		log.Printf("[desktopd] reaper could not verify container=%s tenant=%s user=%s: %v", container, tenantID, userID, err)
		running = true
	}
	if !running {
		log.Printf("[desktopd] reaped idle desktop container=%s tenant=%s user=%s via=container-already-stopped", container, tenantID, userID)
		// The container is already down, so this path never reaches
		// stopContainer. dockerd released the bridge address on the exit
		// this process did not perform. Forget it before the reload; a
		// failed listing would otherwise keep the previous owner's mode.
		s.forgetProxyHolder(container)
		s.refreshIsolationProxyModes(stopCtx)
		return nil
	}
	busy, busyErr := s.containerHasBusyBot(stopCtx, container)
	if busyErr != nil {
		return fmt.Errorf("bot display state is unknown: %w", busyErr)
	}
	if busy {
		sessionUp, sessionErr := s.desktopSessionRunning(stopCtx, container, key)
		if sessionErr != nil {
			return fmt.Errorf("bot display is busy and desktop state is unknown: %w", sessionErr)
		}
		if sessionUp {
			return fmt.Errorf("desktop still running after supervisor stop; container left up because a bot display is busy")
		}
		log.Printf("[desktopd] idle desktop container=%s tenant=%s user=%s session stopped; container left running because a bot display is busy", container, tenantID, userID)
		return nil
	}
	if r.stage2 && s.wakeWanted(tenantID, userID) {
		log.Printf("[desktopd] stage2 sleep abandoned container=%s tenant=%s user=%s: ensure arrived after flush", container, tenantID, userID)
		s.markComputerRunning(Spec{TenantID: tenantID, UserID: userID})
		return nil
	}
	log.Printf("[desktopd] reaper desktop still up after supervisor stop container=%s tenant=%s user=%s; docker stop", container, tenantID, userID)
	if err := s.stopContainer(stopCtx, container); err != nil {
		return fmt.Errorf("docker stop: %w", err)
	}
	running, err = s.containerRunning(stopCtx, container)
	if err != nil {
		return fmt.Errorf("verify after docker stop: %w", err)
	}
	if running {
		return fmt.Errorf("container %s still running after docker stop", container)
	}
	log.Printf("[desktopd] reaped idle desktop container=%s tenant=%s user=%s via=docker-stop", container, tenantID, userID)
	return nil
}

// containerRunning reports whether the named container is running. A missing
// container counts as down.
func (s *Service) containerRunning(ctx context.Context, name string) (bool, error) {
	out, err := s.docker(ctx, "inspect", "--format", "{{.State.Running}}", name)
	if err != nil {
		if missingObject(err) {
			return false, nil
		}
		return false, err
	}
	switch strings.TrimSpace(out) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("unexpected docker state %q", strings.TrimSpace(out))
	}
}

// containerHasBusyBot reports whether an isolated bot display in this
// container is in use. docker stop would end that bot's task, so the reaper
// leaves the container up when bots are busy or their state cannot be read.
func (s *Service) containerHasBusyBot(ctx context.Context, name string) (bool, error) {
	busy, err := s.busyBots(ctx, name)
	return len(busy) > 0, err
}

// desktopSessionRunning re-reads the supervisor idle status. An unreadable
// answer is reported as an error so the caller does not treat silence as down.
func (s *Service) desktopSessionRunning(ctx context.Context, container, key string) (bool, error) {
	out, err := s.docker(ctx, "exec", container, "python3", "/desktop_supervisor.py", "idle", key)
	if err != nil {
		return true, err
	}
	line := statusLine(out)
	if line == "" {
		return true, fmt.Errorf("idle status unreadable")
	}
	var status idleStatus
	if err := json.Unmarshal([]byte(line), &status); err != nil {
		return true, err
	}
	return status.Running, nil
}

// statusLine picks the JSON line out of combined docker exec output.
func statusLine(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "{") {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

// redroidIdleAge returns how long a redroid container has been idle. It uses
// the host's last-touch timestamp when available, and falls back to the
// container's StartedAt timestamp (covering desktopd restarts and orphaned
// containers from deleted bots that never receive another API call).
func (s *Service) redroidIdleAge(ctx context.Context, container, tenantID, userID string) (time.Duration, bool) {
	if age, ok := s.hostIdle(tenantID, userID); ok {
		return age, true
	}
	out, err := s.docker(ctx, "inspect", "--format", "{{.State.StartedAt}}", container)
	if err != nil {
		return 0, false
	}
	started, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(out))
	if err != nil || started.IsZero() {
		return 0, false
	}
	age := s.now().Sub(started)
	if age < 0 {
		age = 0
	}
	return age, true
}
