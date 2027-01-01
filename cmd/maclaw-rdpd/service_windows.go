//go:build windows

package main

import (
	"fmt"
	"log"
	"os"
	"syscall"
	"time"

	"github.com/RapidAI/CodeClaw/rdpd"
)

func handlePlatformServiceFlags(svcName, action, workerArgs string, runHTTP func(stop <-chan struct{})) (handled bool, err error) {
	if action == "" {
		return false, nil
	}
	exePath, eErr := os.Executable()
	if eErr != nil {
		return true, fmt.Errorf("resolve executable: %w", eErr)
	}
	switch action {
	case "install":
		return true, rdpd.InstallWindowsService(svcName, "MaClaw Remote Desktop Service (MRDP/2)", exePath, "--service-run --service-name "+svcName+" "+workerArgs)
	case "uninstall":
		return true, rdpd.UninstallWindowsService(svcName)
	case "start":
		return true, rdpd.StartWindowsService(svcName)
	case "stop":
		return true, rdpd.StopWindowsService(svcName)
	case "run":
		// Session 0 NT Service supervisor: spawns and supervises a Session 1+ worker
		// via CreateProcessAsUser so screen capture avoids Session 0 black screens.
		return true, rdpd.RunWindowsService(svcName, func(stop <-chan struct{}) {
			superviseSessionWorker(exePath, workerArgs, stop)
		})
	case "worker":
		stop := make(chan struct{})
		runHTTP(stop)
		return true, nil
	default:
		return true, fmt.Errorf("unknown service action: %s", action)
	}
}

func superviseSessionWorker(exePath, workerArgs string, stop <-chan struct{}) {
	args := "--service-worker"
	if workerArgs != "" {
		args += " " + workerArgs
	}
	for {
		select {
		case <-stop:
			return
		default:
		}
		launchedSess := rdpd.ActiveInteractiveSessionID()
		proc, pid, err := rdpd.LaunchWorkerInActiveSession(exePath, args)
		if err != nil {
			log.Printf("[maclaw-rdpd-svc] launch session worker failed: %v", err)
			select {
			case <-stop:
				return
			case <-time.After(3 * time.Second):
			}
			continue
		}
		log.Printf("[maclaw-rdpd-svc] session worker started pid=%d session=%d", pid, launchedSess)
		// Poll wait so SCM stop terminates the worker promptly, and restart if
		// the active interactive session changes (e.g. RDP connect / user switch).
		ticks := 0
		for {
			select {
			case <-stop:
				_ = syscall.TerminateProcess(proc, 0)
				_ = syscall.CloseHandle(proc)
				return
			default:
			}
			event, _ := syscall.WaitForSingleObject(proc, 500)
			if event == syscall.WAIT_OBJECT_0 {
				_ = syscall.CloseHandle(proc)
				break
			}
			ticks++
			if ticks >= 4 { // check every ~2s
				ticks = 0
				if curr := rdpd.ActiveInteractiveSessionID(); curr != 0xFFFFFFFF && curr != launchedSess {
					log.Printf("[maclaw-rdpd-svc] active session changed %d -> %d; restarting worker", launchedSess, curr)
					_ = syscall.TerminateProcess(proc, 0)
					_ = syscall.CloseHandle(proc)
					break
				}
			}
		}
		select {
		case <-stop:
			return
		case <-time.After(time.Second):
		}
	}
}
