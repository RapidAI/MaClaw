package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	_ "modernc.org/sqlite"

	"github.com/RapidAI/CodeClaw/hub/internal/device"
	"github.com/RapidAI/CodeClaw/hub/internal/remotecontrol"
	"github.com/RapidAI/CodeClaw/hub/internal/ws"
)

type federationTestSender struct {
	messages chan map[string]any
}

func (s federationTestSender) Send(_ string, msg any) error {
	item, _ := msg.(map[string]any)
	s.messages <- item
	return nil
}

func newRemoteControlFederationHandler(t *testing.T, userID, machineID, machineName string) (remoteControlHandler, federationTestSender) {
	t.Helper()
	runtime := device.NewRuntime()
	devices := device.NewService(nil, runtime)
	conn := &ws.ConnContext{UserID: userID, Conn: &websocket.Conn{}}
	devices.BindDesktop(machineID, conn)
	if err := devices.MarkOnline(context.Background(), machineID, ws.MachineHelloPayload{Name: machineName, Nickname: machineName}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	adapter := remoteControlMachines{devices: devices}
	sender := federationTestSender{messages: make(chan map[string]any, 4)}
	svc := remotecontrol.New(db, nil, adapter, sender, nil)
	return remoteControlHandler{svc: svc, devices: devices}, sender
}

func remoteControlFederationServer(t *testing.T, h remoteControlHandler) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/remote-control/federation/grants/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case len(r.URL.Path) >= 3 && r.URL.Path[len(r.URL.Path)-3:] == "/op":
			h.federationOp(w, r)
		case len(r.URL.Path) >= 7 && r.URL.Path[len(r.URL.Path)-7:] == "/status":
			h.federationStatus(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	return httptest.NewServer(mux)
}

func TestRemoteControlFederationOperateAndStatus(t *testing.T) {
	oldTrust := companionOriginTrusted
	companionOriginTrusted = func(context.Context, string) bool { return true }
	t.Cleanup(func() { companionOriginTrusted = oldTrust })
	controller, _ := newRemoteControlFederationHandler(t, "user-a", "mac-a", "OFFICE-A")
	target, targetSender := newRemoteControlFederationHandler(t, "user-b", "mac-c", "HOME-C")
	controllerServer := remoteControlFederationServer(t, controller)
	defer controllerServer.Close()
	targetServer := remoteControlFederationServer(t, target)
	defer targetServer.Close()
	ctx := context.Background()
	secret := "cd_0123456789abcdef0123456789abcdef"
	grant, err := controller.svc.InviteFederated(ctx, "tenant-a", "user-a", "mac-a", "bob@example.com", remotecontrol.PermOperate, controllerServer.URL, targetServer.URL, secret)
	if err != nil {
		t.Fatal(err)
	}
	grant.TargetUserID = "user-b"
	if err := target.svc.ImportFederatedInvite(ctx, grant); err != nil {
		t.Fatal(err)
	}
	accepted, err := target.svc.Accept(ctx, "tenant-b", "user-b", "mac-c", grant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := controller.svc.AcceptFederated(ctx, accepted.ID, secret, accepted.TargetMachineID, accepted.TargetMachineName, accepted.Permission); err != nil {
		t.Fatal(err)
	}
	state, err := controller.svc.Snapshot(ctx, "tenant-a", "user-a", "mac-a")
	if err != nil {
		t.Fatal(err)
	}
	controller.refreshFederatedGrants(ctx, "tenant-a", "user-a", "mac-a", &state)
	if len(state.Grants) != 1 || !state.Grants[0].Online || state.Grants[0].MachineName != "HOME-C" {
		t.Fatalf("federated tabs = %+v", state.Grants)
	}
	grant, err = controller.svc.ControllerGrant(ctx, "tenant-a", "user-a", "mac-a", grant.ID)
	if err != nil {
		t.Fatal(err)
	}
	resultCh := make(chan json.RawMessage, 1)
	errCh := make(chan error, 1)
	go func() {
		result, err := controller.execAcrossHub(ctx, grant, remotecontrol.OpListTasks, nil)
		if err != nil {
			errCh <- err
			return
		}
		resultCh <- result
	}()
	select {
	case msg := <-targetSender.messages:
		requestID, _ := msg["request_id"].(string)
		target.svc.Complete("mac-c", requestID, json.RawMessage(`{"body":{"tasks":[]}}`))
	case <-time.After(3 * time.Second):
		t.Fatal("federated operation did not reach the target")
	}
	select {
	case result := <-resultCh:
		if string(result) != `{"tasks":[]}` {
			t.Fatalf("result = %s", result)
		}
	case err := <-errCh:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("federated operation did not return")
	}
}

func TestRemoteControlStaleFederatedGrantHealsOnNotFound(t *testing.T) {
	oldTrust := companionOriginTrusted
	companionOriginTrusted = func(context.Context, string) bool { return true }
	t.Cleanup(func() { companionOriginTrusted = oldTrust })
	controller, _ := newRemoteControlFederationHandler(t, "user-a", "mac-a", "OFFICE-A")
	target, _ := newRemoteControlFederationHandler(t, "user-b", "mac-c", "HOME-C")
	controllerServer := remoteControlFederationServer(t, controller)
	defer controllerServer.Close()
	targetServer := remoteControlFederationServer(t, target)
	defer targetServer.Close()
	ctx := context.Background()
	secret := "cd_0123456789abcdef0123456789abcdef"
	grant, err := controller.svc.InviteFederated(ctx, "tenant-a", "user-a", "mac-a", "bob@example.com", remotecontrol.PermOperate, controllerServer.URL, targetServer.URL, secret)
	if err != nil {
		t.Fatal(err)
	}
	grant.TargetUserID = "user-b"
	if err := target.svc.ImportFederatedInvite(ctx, grant); err != nil {
		t.Fatal(err)
	}
	accepted, err := target.svc.Accept(ctx, "tenant-b", "user-b", "mac-c", grant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := controller.svc.AcceptFederated(ctx, accepted.ID, secret, accepted.TargetMachineID, accepted.TargetMachineName, accepted.Permission); err != nil {
		t.Fatal(err)
	}
	// The target ends the grant without telling the controller's Hub — the
	// state a lost displacement or revoke relay leaves behind.
	if err := target.svc.Revoke(ctx, "tenant-b", "user-b", "mac-c", grant.ID); err != nil {
		t.Fatal(err)
	}
	stored, err := controller.svc.ControllerGrant(ctx, "tenant-a", "user-a", "mac-a", grant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := controller.execAcrossHub(ctx, stored, remotecontrol.OpListTasks, nil); err == nil {
		t.Fatal("op on a stale grant must fail")
	}
	state, err := controller.svc.Snapshot(ctx, "tenant-a", "user-a", "mac-a")
	if err != nil || len(state.Grants) != 0 {
		t.Fatalf("stale grant still listed: %+v err=%v", state.Grants, err)
	}
}
