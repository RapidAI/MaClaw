package guiapp

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
)

// The hub asks every computer whether its desktop is up before it opens a
// session. A registered computer is its own desktop, so the answer is the
// machine itself; the simulator is up only while its runtime is.
func TestDesktopEnvEnsureAnswersTheHubWake(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	host := desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{})
	if err := svc.listenDevice(host); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(host) })

	out := postDesktopJSON(t, host.addr(), "/v1/desktops/ensure", map[string]string{"user_id": "alice"})
	if out["status"] != "running" {
		t.Fatalf("the computer did not answer that it is up: %+v", out)
	}
	if out["desktop_type"] != desktopEnvTargetHost {
		t.Fatalf("ensure device kind = %v", out["desktop_type"])
	}

	svc.mu.Lock()
	svc.simGOOS = "darwin"
	svc.simRun = func(context.Context, string, ...string) ([]byte, error) { return []byte(`{"devices":{}}`), nil }
	svc.mu.Unlock()
	sim := desktopEnvTestDevice(t, svc, iosSimTargetKind, "desk-token", edgelink.Credentials{})
	if err := svc.listenDevice(sim); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(sim) })

	simOut := postDesktopJSON(t, sim.addr(), "/v1/desktops/ensure", map[string]string{"user_id": "alice"})
	if simOut["status"] != "asleep" {
		t.Fatalf("the simulator claimed to be up without a runtime: %+v", simOut)
	}
	if simOut["desktop_type"] != iosSimTargetKind {
		t.Fatalf("ensure device kind = %v", simOut["desktop_type"])
	}
}
