package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestDesktopNodeSyncDeleteDropsAFailedRowWithoutHub(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, _ any, _ time.Duration, _ map[string]string) (int, error) {
		t.Errorf("hub was called: %s %s", method, path)
		return 500, fmt.Errorf("hub should not be called")
	})
	rec := insertDesktopNodeSync(t, a, DesktopNodeRecord{
		ID: "dn_fail", Mode: "ssh", Host: "192.168.1.49", User: "znsoft", Status: desktopNodeStatusFailed,
	})
	if err := a.DeleteDesktopNode(rec.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.findDesktopNode(rec.ID); err == nil {
		t.Fatal("failed row stayed")
	}
}

func TestDesktopNodeSyncDeleteUnregistersAListedNode(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	var calls []string
	restoreDesktopNodeHub(t, desktopNodeHubScript(t, &calls, hubSelfDesktopView{
		Enabled: true,
		Nodes:   []hubSelfDesktopNode{{ServerID: "srv_1", NodeID: "node_1", Online: true}},
	}, nil))
	rec := insertDesktopNodeSync(t, a, DesktopNodeRecord{
		ID: "dn_ok", Mode: "ssh", Host: "192.168.1.49", User: "znsoft", NodeID: "node_1", Status: desktopNodeStatusReady,
	})
	if err := a.DeleteDesktopNode(rec.ID); err != nil {
		t.Fatal(err)
	}
	if !hasDesktopNodeCall(calls, http.MethodDelete, "/api/v1/self-desktop-nodes/srv_1") {
		t.Fatalf("calls = %v", calls)
	}
	if _, err := a.findDesktopNode(rec.ID); err == nil {
		t.Fatal("registered row stayed")
	}
}

func TestDesktopNodeSyncDeleteClearsWhenHubSaysGone(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true, Nodes: []hubSelfDesktopNode{{ServerID: "srv_1", NodeID: "node_1"}}})
			return http.StatusOK, nil
		}
		if method == http.MethodDelete {
			return http.StatusNotFound, &desktopCodedError{Status: http.StatusNotFound, Code: "DOCKER_SERVICE_NOT_FOUND", Message: "gone"}
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	rec := insertDesktopNodeSync(t, a, DesktopNodeRecord{
		ID: "dn_gone", NodeID: "node_1", Status: desktopNodeStatusReady, Host: "10.0.0.8", User: "root",
	})
	if err := a.DeleteDesktopNode(rec.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.findDesktopNode(rec.ID); err == nil {
		t.Fatal("a missing registration stayed locally")
	}
}

func TestDesktopNodeSyncDeleteKeepsTheRowWhenHubFails(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true, Nodes: []hubSelfDesktopNode{{ServerID: "srv_1", NodeID: "node_1"}}})
			return http.StatusOK, nil
		}
		return http.StatusInternalServerError, fmt.Errorf("hub down")
	})
	rec := insertDesktopNodeSync(t, a, DesktopNodeRecord{
		ID: "dn_keep", NodeID: "node_1", Status: desktopNodeStatusReady, Host: "10.0.0.8", User: "root",
	})
	if err := a.DeleteDesktopNode(rec.ID); err == nil {
		t.Fatal("a hub failure removed the row")
	}
	if _, err := a.findDesktopNode(rec.ID); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopNodeSyncDeleteClearsWhenHubDoesNotListIt(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	var calls []string
	restoreDesktopNodeHub(t, desktopNodeHubScript(t, &calls, hubSelfDesktopView{Enabled: true}, nil))
	rec := insertDesktopNodeSync(t, a, DesktopNodeRecord{
		ID: "dn_old", NodeID: "node_missing", Status: desktopNodeStatusReady, Host: "10.0.0.8", User: "root",
	})
	if err := a.DeleteDesktopNode(rec.ID); err != nil {
		t.Fatal(err)
	}
	for _, call := range calls {
		if strings.HasPrefix(call, http.MethodDelete) {
			t.Fatalf("delete was sent: %v", calls)
		}
	}
	if _, err := a.findDesktopNode(rec.ID); err == nil {
		t.Fatal("unlisted row stayed")
	}
}

func TestDesktopNodeSyncDeleteKeepsAFailedRowWhenHubIsDown(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, _ any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodDelete {
			t.Fatalf("delete was sent while hub was down: %s", path)
		}
		return 0, fmt.Errorf("hub down")
	})
	rec := insertDesktopNodeSync(t, a, DesktopNodeRecord{
		ID: "dn_fail", NodeID: "node_1", Status: desktopNodeStatusFailed, Host: "10.0.0.8", User: "root",
	})
	if err := a.DeleteDesktopNode(rec.ID); err == nil {
		t.Fatal("a failed row with a node id was dropped while hub was down")
	}
	if _, err := a.findDesktopNode(rec.ID); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopNodeSyncDeleteKeepsAReadyRowWhenHubIsDown(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	restoreDesktopNodeHub(t, func(context.Context, string, string, any, any, time.Duration, map[string]string) (int, error) {
		return 0, fmt.Errorf("hub down")
	})
	rec := insertDesktopNodeSync(t, a, DesktopNodeRecord{
		ID: "dn_ready", NodeID: "node_1", Status: desktopNodeStatusReady, Host: "10.0.0.8", User: "root",
	})
	if err := a.DeleteDesktopNode(rec.ID); err == nil {
		t.Fatal("a ready row was dropped while hub was down")
	}
	if _, err := a.findDesktopNode(rec.ID); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopNodeSyncDeleteUnregistersAHubOnlyRow(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	var calls []string
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, _ any, _ time.Duration, _ map[string]string) (int, error) {
		calls = append(calls, method+" "+path)
		if method == http.MethodDelete {
			return http.StatusOK, nil
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	if err := a.DeleteDesktopNode("hub:srv_9"); err != nil {
		t.Fatal(err)
	}
	if !hasDesktopNodeCall(calls, http.MethodDelete, "/api/v1/self-desktop-nodes/srv_9") {
		t.Fatalf("calls = %v", calls)
	}
}

func TestDesktopNodeSyncDeleteRefusesWhileAJobRuns(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, _ any, _ time.Duration, _ map[string]string) (int, error) {
		t.Errorf("hub was called: %s %s", method, path)
		return 500, fmt.Errorf("hub should not be called")
	})
	rec := insertDesktopNodeSync(t, a, DesktopNodeRecord{
		ID: "dn_live", Mode: "ssh", Host: "10.0.0.8", User: "root", Status: desktopNodeStatusReady,
	})
	if !claimDesktopNodeJob(rec.ID) {
		t.Fatal("claim")
	}
	t.Cleanup(func() { releaseDesktopNodeJob(rec.ID) })
	if err := a.DeleteDesktopNode(rec.ID); err == nil || !strings.Contains(err.Error(), "完成后再删除") {
		t.Fatalf("err = %v", err)
	}
	if _, err := a.findDesktopNode(rec.ID); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopNodeSyncReachBodyOmitsTheToken(t *testing.T) {
	body := desktopNodeReachBody(DesktopNodeRecord{
		Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft",
		Token: "secret-token", NodeID: "node_1",
	})
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret-token") || strings.Contains(string(raw), "password") {
		t.Fatalf("body = %s", raw)
	}
	if body["host"] != "192.168.1.49" || body["mode"] != "ssh" {
		t.Fatalf("body = %+v", body)
	}
	entry := DesktopNodeEntry{}
	applyHubDesktopReach(&entry, hubSelfDesktopNode{ReachMode: "ssh", ReachHost: "10.0.0.8", ReachPort: 22, ReachUser: "root"})
	if entry.Host != "10.0.0.8" || entry.User != "root" || entry.Port != 22 {
		t.Fatalf("filled = %+v", entry)
	}
	entry.Host = "kept"
	applyHubDesktopReach(&entry, hubSelfDesktopNode{ReachHost: "other"})
	if entry.Host != "kept" {
		t.Fatalf("local host was replaced: %s", entry.Host)
	}
}

func TestDesktopNodeSyncPublishPutsTheHost(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	var got map[string]any
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, body any, _ any, _ time.Duration, _ map[string]string) (int, error) {
		if method != http.MethodPut || path != "/api/v1/bots/desktop-node/srv_1/reach" {
			return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
		}
		got = body.(map[string]any)
		return http.StatusOK, nil
	})
	err := a.publishDesktopNodeReach(DesktopNodeRecord{
		NodeID: "node_1", ServerID: "srv_1", Mode: "ssh", Host: "192.168.1.49",
		Port: 22, User: "znsoft", Token: "secret-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(got)
	if got["host"] != "192.168.1.49" || strings.Contains(string(raw), "secret-token") {
		t.Fatalf("body = %s", raw)
	}
}

func TestDesktopNodeSyncListPublishesMissingReach(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	var puts []map[string]any
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, body any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true, Nodes: []hubSelfDesktopNode{{
				ServerID: "srv_1", NodeID: "node_1", Online: true,
			}}})
			return http.StatusOK, nil
		}
		if method == http.MethodPut && strings.HasSuffix(path, "/reach") {
			puts = append(puts, body.(map[string]any))
			return http.StatusOK, nil
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	if _, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_1", Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft",
		NodeID: "node_1", Status: desktopNodeStatusFailed, Token: "secret-token",
	}); err != nil {
		t.Fatal(err)
	}
	view, err := a.ListDesktopNodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Nodes) != 1 || !view.Nodes[0].Registered || !view.Nodes[0].Online || view.Nodes[0].Status != desktopNodeStatusFailed {
		t.Fatalf("view = %+v", view.Nodes)
	}
	if len(puts) != 1 || puts[0]["host"] != "192.168.1.49" {
		t.Fatalf("puts = %+v", puts)
	}
	raw, _ := json.Marshal(puts[0])
	if strings.Contains(string(raw), "secret-token") {
		t.Fatalf("reach included the token: %s", raw)
	}
}

func TestDesktopNodeSyncListAdoptsHubReach(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	puts := 0
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true, Nodes: []hubSelfDesktopNode{{
				ServerID: "srv_9", NodeID: "node_9", Name: "lab", Online: true,
				ReachMode: "ssh", ReachHost: "192.168.1.49", ReachPort: 22, ReachUser: "znsoft",
				ReachHostKey: "ssh-ed25519 AAAA", DeployDir: "/opt/desktopd", DesktopdAddr: ":18081", DesktopdPort: 18081,
			}}})
			return http.StatusOK, nil
		}
		if method == http.MethodPut && strings.HasSuffix(path, "/reach") {
			puts++
			return http.StatusOK, nil
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	view, err := a.ListDesktopNodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Nodes) != 1 || strings.HasPrefix(view.Nodes[0].ID, "hub:") || view.Nodes[0].Host != "192.168.1.49" || !view.Nodes[0].Registered || !view.Nodes[0].Online {
		t.Fatalf("view = %+v", view.Nodes)
	}
	if puts != 0 {
		t.Fatalf("hub already had the reach, puts = %d", puts)
	}
	stored, err := a.findDesktopNode(view.Nodes[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Host != "192.168.1.49" || stored.User != "znsoft" || stored.Port != 22 || stored.HostKey != "ssh-ed25519 AAAA" || stored.Mode != "ssh" {
		t.Fatalf("stored = %+v", stored)
	}
	again, err := a.ListDesktopNodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Nodes) != 1 || again.Nodes[0].ID != view.Nodes[0].ID {
		t.Fatalf("second list = %+v", again.Nodes)
	}
}

func TestDesktopNodeSyncListTakesTheServerHostAndKeepsALocalHostKey(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	var puts []map[string]any
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, body any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true, Nodes: []hubSelfDesktopNode{{
				ServerID: "srv_1", NodeID: "node_1", Name: "lab", Online: true, AccessToken: "hub-token",
				ReachMode: "ssh", ReachHost: "192.168.1.49", ReachPort: 22, ReachUser: "znsoft",
			}}})
			return http.StatusOK, nil
		}
		if method == http.MethodPut && strings.HasSuffix(path, "/reach") {
			puts = append(puts, body.(map[string]any))
			return http.StatusOK, nil
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	if _, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_1", Name: "lab", Mode: "ssh", Host: "10.0.0.1", Port: 22, User: "znsoft",
		HostKey: "ssh-ed25519 AAAA", NodeID: "node_1", Token: "old-token", Status: desktopNodeStatusFailed,
	}); err != nil {
		t.Fatal(err)
	}
	view, err := a.ListDesktopNodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Nodes) != 1 || view.Nodes[0].Host != "192.168.1.49" || view.Nodes[0].Status != desktopNodeStatusFailed {
		t.Fatalf("view = %+v", view.Nodes)
	}
	stored, err := a.findDesktopNode("dn_1")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Host != "192.168.1.49" || stored.HostKey != "ssh-ed25519 AAAA" || stored.Token != "hub-token" {
		t.Fatalf("stored = %+v", stored)
	}
	if len(puts) != 1 || puts[0]["host"] != "192.168.1.49" || puts[0]["host_key"] != "ssh-ed25519 AAAA" {
		t.Fatalf("puts = %+v", puts)
	}
	raw, _ := json.Marshal(puts[0])
	if strings.Contains(string(raw), "hub-token") || strings.Contains(string(raw), "old-token") {
		t.Fatalf("reach included a token: %s", raw)
	}
}

func TestDesktopNodeSyncListLeavesAnUpgradingRowAlone(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	puts := 0
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true, Nodes: []hubSelfDesktopNode{{
				ServerID: "srv_1", NodeID: "node_1", Online: true,
				ReachMode: "ssh", ReachHost: "192.168.1.49", ReachPort: 22, ReachUser: "root",
			}}})
			return http.StatusOK, nil
		}
		if method == http.MethodPut && strings.HasSuffix(path, "/reach") {
			puts++
			return http.StatusOK, nil
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	rec := insertDesktopNodeSync(t, a, DesktopNodeRecord{
		ID: "dn_busy", Mode: "ssh", Host: "10.9.9.9", Port: 22, User: "root",
		HostKey: "ssh-ed25519 AAAA", NodeID: "node_1", Status: desktopNodeStatusUpgrading,
	})
	if !claimDesktopNodeJob(rec.ID) {
		t.Fatal("claim")
	}
	t.Cleanup(func() { releaseDesktopNodeJob(rec.ID) })
	view, err := a.ListDesktopNodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Nodes) != 1 || view.Nodes[0].ID != rec.ID || view.Nodes[0].Host != "10.9.9.9" || view.Nodes[0].Status != desktopNodeStatusUpgrading {
		t.Fatalf("view = %+v", view.Nodes)
	}
	stored, err := a.findDesktopNode(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Host != "10.9.9.9" || stored.HostKey != "ssh-ed25519 AAAA" {
		t.Fatalf("stored = %+v", stored)
	}
	if puts != 0 {
		t.Fatalf("an upgrading row published reach, puts = %d", puts)
	}
}

func TestDesktopNodeSyncListMergesAFailedRowWithTheSameSSHTarget(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	puts := 0
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true, Nodes: []hubSelfDesktopNode{{
				ServerID: "srv_9", NodeID: "node_9", Name: "lab", Online: true,
				ReachMode: "ssh", ReachHost: "192.168.1.49", ReachPort: 22, ReachUser: "znsoft",
				ReachHostKey: "ssh-ed25519 AAAA",
			}}})
			return http.StatusOK, nil
		}
		if method == http.MethodPut && strings.HasSuffix(path, "/reach") {
			puts++
			return http.StatusOK, nil
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	if _, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_local", Name: "old", Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft",
		Status: desktopNodeStatusFailed,
	}); err != nil {
		t.Fatal(err)
	}
	view, err := a.ListDesktopNodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Nodes) != 1 || view.Nodes[0].ID != "dn_local" || !view.Nodes[0].Registered || view.Nodes[0].NodeID != "node_9" {
		t.Fatalf("view = %+v", view.Nodes)
	}
	stored, err := a.findDesktopNode("dn_local")
	if err != nil {
		t.Fatal(err)
	}
	if stored.NodeID != "node_9" || stored.ServerID != "srv_9" || stored.HostKey != "ssh-ed25519 AAAA" || stored.Status != desktopNodeStatusFailed {
		t.Fatalf("stored = %+v", stored)
	}
	again, err := a.ListDesktopNodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Nodes) != 1 || again.Nodes[0].ID != "dn_local" {
		t.Fatalf("second list = %+v", again.Nodes)
	}
	if puts != 0 {
		t.Fatalf("hub already had the reach, puts = %d", puts)
	}
}

func TestDesktopNodeSyncListKeepsASecondRegistrationOnTheSameHost(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet {
			node := func(serverID, nodeID string) hubSelfDesktopNode {
				return hubSelfDesktopNode{
					ServerID: serverID, NodeID: nodeID, Name: nodeID, Online: true,
					ReachMode: "ssh", ReachHost: "192.168.1.49", ReachPort: 22, ReachUser: "znsoft",
					ReachHostKey: "ssh-ed25519 AAAA",
				}
			}
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true, Nodes: []hubSelfDesktopNode{
				node("srv_a", "node_a"), node("srv_b", "node_b"),
			}})
			return http.StatusOK, nil
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	if _, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_a", Name: "node_a", Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft",
		HostKey: "ssh-ed25519 AAAA", NodeID: "node_a", ServerID: "srv_a", Status: desktopNodeStatusReady,
	}); err != nil {
		t.Fatal(err)
	}
	view, err := a.ListDesktopNodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Nodes) != 2 {
		t.Fatalf("view = %+v", view.Nodes)
	}
	got := map[string]string{}
	for _, node := range view.Nodes {
		if strings.HasPrefix(node.ID, "hub:") {
			t.Fatalf("server row was not saved locally: %+v", node)
		}
		got[node.NodeID] = node.ID
	}
	if got["node_a"] != "dn_a" || got["node_b"] == "" {
		t.Fatalf("ids = %+v", got)
	}
	stored, err := a.findDesktopNode("dn_a")
	if err != nil {
		t.Fatal(err)
	}
	if stored.NodeID != "node_a" || stored.ServerID != "srv_a" {
		t.Fatalf("first registration was replaced: %+v", stored)
	}
}

func TestDesktopNodeDialAddrStripsIPv6Brackets(t *testing.T) {
	if got := desktopNodeDialAddr("[2001:db8::10]", 22); got != "[2001:db8::10]:22" {
		t.Fatalf("bracketed = %s", got)
	}
	if got := desktopNodeDialAddr("2001:db8::10", 0); got != "[2001:db8::10]:22" {
		t.Fatalf("bare = %s", got)
	}
	if got := desktopNodeDialAddr("192.168.1.49", 2222); got != "192.168.1.49:2222" {
		t.Fatalf("v4 = %s", got)
	}
	const expanded = "2001:0db8:0000:0000:0000:0000:0000:0001"
	if got := desktopNodeDialAddr(expanded, 22); got != "[2001:db8::1]:22" {
		t.Fatalf("expanded = %s", got)
	}
	if got := desktopNodeDialAddr("[2001:db8::1]", 0); got != "[2001:db8::1]:22" {
		t.Fatalf("compressed = %s", got)
	}
	bracketed := DesktopNodeRecord{Mode: "ssh", Host: "[2001:db8::1]", Port: 0, User: "root"}
	full := DesktopNodeRecord{Mode: "ssh", Host: expanded, Port: 22, User: "root"}
	if !sameDesktopReachTarget(bracketed, full) || !sameDesktopNode(bracketed, full) {
		t.Fatal("expanded and bracketed IPv6 were different targets")
	}
	if desktopNodeHost("Hub-Qianxin.MyPapers.Top") != "Hub-Qianxin.MyPapers.Top" {
		t.Fatal("a hostname was rewritten")
	}
	named := DesktopNodeRecord{Mode: "ssh", Host: "Hub-Qianxin.MyPapers.Top", Port: 22, User: "root"}
	lower := named
	lower.Host = "hub-qianxin.mypapers.top"
	if sameDesktopReachTarget(named, lower) || sameDesktopNode(named, lower) {
		t.Fatal("hostname letters were folded")
	}
	otherUser := full
	otherUser.User = "Root"
	if sameDesktopNode(bracketed, otherUser) {
		t.Fatal("the login name was folded")
	}
}

func TestDesktopNodeSyncDeleteKeepsTheRowWhenRegistrationIsOff(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodDelete {
			t.Fatalf("delete was sent while registration is off: %s", path)
		}
		if method == http.MethodGet {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{})
			return http.StatusOK, nil
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	byNode := insertDesktopNodeSync(t, a, DesktopNodeRecord{
		ID: "dn_node", NodeID: "node_1", Status: desktopNodeStatusFailed, Host: "192.168.1.49", User: "znsoft",
	})
	byServer := insertDesktopNodeSync(t, a, DesktopNodeRecord{
		ID: "dn_server", ServerID: "srv_only", Status: desktopNodeStatusFailed, Host: "10.0.0.8", User: "root",
	})
	for _, id := range []string{byNode.ID, byServer.ID} {
		err := a.DeleteDesktopNode(id)
		if err == nil || !strings.Contains(err.Error(), "没有打开") {
			t.Fatalf("%s err = %v", id, err)
		}
		if _, findErr := a.findDesktopNode(id); findErr != nil {
			t.Fatal(findErr)
		}
	}
}

func TestDesktopNodeSyncListSaysRegistrationIsOff(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method != http.MethodGet {
			t.Errorf("hub was called: %s %s", method, path)
			return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
		}
		writeDesktopNodeHub(t, dest, hubSelfDesktopView{})
		return http.StatusOK, nil
	})
	rec := insertDesktopNodeSync(t, a, DesktopNodeRecord{
		ID: "dn_off", NodeID: "node_1", Status: desktopNodeStatusFailed, Host: "192.168.1.49", User: "znsoft",
	})
	view, err := a.ListDesktopNodes()
	if err != nil {
		t.Fatal(err)
	}
	if view.Enabled || view.HubError != desktopNodeFeatureOffMessage {
		t.Fatalf("view enabled=%v hub_error=%q", view.Enabled, view.HubError)
	}
	if len(view.Nodes) != 1 || view.Nodes[0].ID != rec.ID || view.Nodes[0].Registered {
		t.Fatalf("view = %+v", view.Nodes)
	}
	if _, err := a.findDesktopNode(rec.ID); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopNodeSyncListClearsWithSrvWhenTheServerSaysNo(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	no := false
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true, Nodes: []hubSelfDesktopNode{{
				ServerID: "srv_1", NodeID: "node_1", Online: true, WithSrv: &no,
				ReachMode: "ssh", ReachHost: "192.168.1.49", ReachPort: 22, ReachUser: "znsoft",
			}}})
			return http.StatusOK, nil
		}
		t.Errorf("hub was called: %s %s", method, path)
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	rec := insertDesktopNodeSync(t, a, DesktopNodeRecord{
		ID: "dn_srv", Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft",
		NodeID: "node_1", ServerID: "srv_1", WithSrv: true, Status: desktopNodeStatusReady,
	})
	view, err := a.ListDesktopNodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Nodes) != 1 || view.Nodes[0].WithSrv {
		t.Fatalf("view = %+v", view.Nodes)
	}
	stored, err := a.findDesktopNode(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.WithSrv {
		t.Fatal("a server false left the local MaClawSrv flag set")
	}
}

func TestDesktopNodeSyncListKeepsWithSrvWhileUpgrading(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	no := false
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true, Nodes: []hubSelfDesktopNode{{
				ServerID: "srv_1", NodeID: "node_1", Online: true, WithSrv: &no,
				ReachMode: "ssh", ReachHost: "10.9.9.9", ReachPort: 22, ReachUser: "root",
			}}})
			return http.StatusOK, nil
		}
		if method == http.MethodPut {
			t.Errorf("an upgrading row published reach: %s", path)
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	rec := insertDesktopNodeSync(t, a, DesktopNodeRecord{
		ID: "dn_busy", Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft",
		NodeID: "node_1", ServerID: "srv_1", WithSrv: true, Status: desktopNodeStatusUpgrading,
	})
	if !claimDesktopNodeJob(rec.ID) {
		t.Fatal("claim")
	}
	t.Cleanup(func() { releaseDesktopNodeJob(rec.ID) })
	view, err := a.ListDesktopNodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Nodes) != 1 || !view.Nodes[0].WithSrv || view.Nodes[0].Status != desktopNodeStatusUpgrading {
		t.Fatalf("view = %+v", view.Nodes)
	}
	stored, err := a.findDesktopNode(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !stored.WithSrv || stored.Host != "192.168.1.49" {
		t.Fatalf("stored = %+v", stored)
	}
}

func TestDesktopNodeSyncListKeepsWithSrvWhenTheServerOmitsIt(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true, Nodes: []hubSelfDesktopNode{{
				ServerID: "srv_1", NodeID: "node_1", Online: true,
				ReachMode: "ssh", ReachHost: "192.168.1.49", ReachPort: 22, ReachUser: "znsoft",
			}}})
			return http.StatusOK, nil
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	rec := insertDesktopNodeSync(t, a, DesktopNodeRecord{
		ID: "dn_oldhub", Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft",
		NodeID: "node_1", ServerID: "srv_1", WithSrv: true, Status: desktopNodeStatusReady,
	})
	if _, err := a.ListDesktopNodes(); err != nil {
		t.Fatal(err)
	}
	stored, err := a.findDesktopNode(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !stored.WithSrv {
		t.Fatal("a missing with_srv cleared the local flag")
	}
}

func TestDesktopNodeSyncDeleteKeepsTheRowWhenUnregisterIsDisabled(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true, Nodes: []hubSelfDesktopNode{{
				ServerID: "srv_1", NodeID: "node_1",
			}}})
			return http.StatusOK, nil
		}
		if method == http.MethodDelete {
			return http.StatusNotFound, &desktopCodedError{Status: http.StatusNotFound, Code: "EDGE_DISABLED", Message: "desktop registration is disabled on this hub"}
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	rec := insertDesktopNodeSync(t, a, DesktopNodeRecord{
		ID: "dn_off", NodeID: "node_1", ServerID: "srv_1", Status: desktopNodeStatusReady, Host: "192.168.1.49", User: "znsoft",
	})
	if err := a.DeleteDesktopNode(rec.ID); err == nil || !strings.Contains(err.Error(), "没有打开") {
		t.Fatalf("err = %v", err)
	}
	if _, err := a.findDesktopNode(rec.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteDesktopNode("hub:srv_9"); err == nil || !strings.Contains(err.Error(), "没有打开") {
		t.Fatalf("hub row err = %v", err)
	}
}

func TestDesktopNodeSyncListMergesABracketedIPv6Host(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true, Nodes: []hubSelfDesktopNode{{
				ServerID: "srv_6", NodeID: "node_6", Online: true,
				ReachMode: "ssh", ReachHost: "2001:db8::10", ReachPort: 22, ReachUser: "root",
			}}})
			return http.StatusOK, nil
		}
		t.Errorf("hub was called: %s %s", method, path)
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	if _, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_v6", Mode: "ssh", Host: "[2001:db8::10]", Port: 22, User: "root", Status: desktopNodeStatusFailed,
	}); err != nil {
		t.Fatal(err)
	}
	view, err := a.ListDesktopNodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Nodes) != 1 || view.Nodes[0].ID != "dn_v6" || view.Nodes[0].NodeID != "node_6" {
		t.Fatalf("view = %+v", view.Nodes)
	}
	stored, err := a.findDesktopNode("dn_v6")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Host != "2001:db8::10" || stored.NodeID != "node_6" {
		t.Fatalf("stored = %+v", stored)
	}
}

func TestDesktopNodeSyncReachRouteStaysQuietAfterOneMiss(t *testing.T) {
	desktopNodeReachRouteQuietMu.Lock()
	desktopNodeReachRouteQuietUntil = time.Time{}
	desktopNodeReachRouteQuietMu.Unlock()
	t.Cleanup(func() {
		desktopNodeReachRouteQuietMu.Lock()
		desktopNodeReachRouteQuietUntil = time.Time{}
		desktopNodeReachRouteQuietMu.Unlock()
	})
	a := &App{testHomeDir: t.TempDir()}
	puts := 0
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, _ any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodPut && strings.HasSuffix(path, "/reach") {
			puts++
			return http.StatusNotFound, desktopHubMissingRouteError{}
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	rec := DesktopNodeRecord{NodeID: "node_1", ServerID: "srv_1", Mode: "ssh", Host: "192.168.1.49", User: "znsoft"}
	if err := a.publishDesktopNodeReach(rec); err == nil {
		t.Fatal("missing route was ignored")
	}
	if err := a.publishDesktopNodeReach(rec); err != nil {
		t.Fatal(err)
	}
	if puts != 1 {
		t.Fatalf("puts = %d", puts)
	}
}

func TestFoldIdleUnregisteredDesktopNodesKeepsTheNewerAttempt(t *testing.T) {
	const expanded = "2001:0db8:0000:0000:0000:0000:0000:0001"
	in := []DesktopNodeRecord{
		{ID: "dn_old", Mode: "ssh", Host: "[2001:db8::1]", User: "root", Status: desktopNodeStatusFailed, UpdatedAt: "2026-11-01T00:00:00Z", LastResult: "first"},
		{ID: "dn_new", Mode: "ssh", Host: expanded, Port: 22, User: "root", Status: desktopNodeStatusFailed, UpdatedAt: "2026-11-02T00:00:00Z"},
		{ID: "dn_other", Mode: "ssh", Host: "10.0.0.8", Port: 22, User: "root", Status: desktopNodeStatusFailed, UpdatedAt: "2026-11-02T00:00:00Z"},
		{ID: "dn_a", Mode: "ssh", Host: "192.168.1.49", User: "znsoft", NodeID: "node_a", Status: desktopNodeStatusReady},
		{ID: "dn_b", Mode: "ssh", Host: "192.168.1.49", User: "znsoft", NodeID: "node_b", Status: desktopNodeStatusReady},
		{ID: "dn_busy", Mode: "ssh", Host: expanded, User: "root", Status: desktopNodeStatusDeploying, UpdatedAt: "2026-11-03T00:00:00Z"},
	}
	out, changed := foldIdleUnregisteredDesktopNodes(in)
	if !changed {
		t.Fatal("duplicates were left untouched")
	}
	got := map[string]DesktopNodeRecord{}
	for _, rec := range out {
		got[rec.ID] = rec
	}
	if _, ok := got["dn_old"]; ok {
		t.Fatal("the older unregistered row was kept")
	}
	kept, ok := got["dn_new"]
	if !ok || kept.Host != "2001:db8::1" || kept.LastResult != "first" {
		t.Fatalf("keeper = %+v", kept)
	}
	for _, id := range []string{"dn_other", "dn_a", "dn_b", "dn_busy"} {
		if _, ok := got[id]; !ok {
			t.Fatalf("missing %s in %+v", id, got)
		}
	}
	if len(out) != 5 {
		t.Fatalf("len = %d %+v", len(out), got)
	}
	if !sameDesktopURL("http://[2001:0db8:0000:0000:0000:0000:0000:0001]:18081/", "http://[2001:db8::1]:18081") {
		t.Fatal("desktopd urls did not match")
	}
}

func TestDesktopNodeListDropsAnIdleDuplicate(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true, Nodes: []hubSelfDesktopNode{}})
			return http.StatusOK, nil
		}
		t.Errorf("hub was called: %s %s", method, path)
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	for _, rec := range []DesktopNodeRecord{
		{ID: "dn_old", Mode: "ssh", Host: "hub-qianxin.mypapers.top", Port: 22, User: "root", Status: desktopNodeStatusFailed},
		{ID: "dn_new", Mode: "ssh", Host: "hub-qianxin.mypapers.top", Port: 22, User: "root", Status: desktopNodeStatusFailed},
		{ID: "dn_reg", Mode: "ssh", Host: "hub-qianxin.mypapers.top", Port: 22, User: "root", NodeID: "node_keep", Status: desktopNodeStatusReady},
	} {
		if _, err := a.insertDesktopNode(rec); err != nil {
			t.Fatal(err)
		}
	}
	view, err := a.ListDesktopNodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Nodes) != 2 {
		t.Fatalf("view = %+v", view.Nodes)
	}
	ids := map[string]bool{}
	for _, node := range view.Nodes {
		ids[node.ID] = true
	}
	if !ids["dn_reg"] || ids["dn_old"] && ids["dn_new"] || !ids["dn_old"] && !ids["dn_new"] {
		t.Fatalf("ids = %+v", ids)
	}
}

func TestDesktopNodeDeployReusesAnIdleUnregisteredRow(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	for _, rec := range []DesktopNodeRecord{
		{ID: "dn_old", Mode: "ssh", Host: "[2001:db8::1]", User: "root", Status: desktopNodeStatusFailed, LastResult: "first"},
		{ID: "dn_dup", Mode: "ssh", Host: "2001:0db8:0000:0000:0000:0000:0000:0001", Port: 22, User: "root", Status: desktopNodeStatusFailed},
		{ID: "dn_reg", Mode: "ssh", Host: "2001:db8::1", Port: 22, User: "root", NodeID: "node_keep", Status: desktopNodeStatusReady},
	} {
		if _, err := a.insertDesktopNode(rec); err != nil {
			t.Fatal(err)
		}
	}
	rec, err := a.beginDesktopNodeDeploy(DesktopNodeRecord{
		Name: "root@2001:db8::1", Mode: "ssh", Host: "2001:db8::1", Port: 22, User: "root",
		HostKey: "ssh-ed25519 AAAA", WithSrv: true, Status: desktopNodeStatusDeploying, Message: "deploying",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { releaseDesktopNodeJob(rec.ID) })
	if rec.ID == "dn_reg" || rec.Status != desktopNodeStatusDeploying || rec.Host != "2001:db8::1" || !rec.WithSrv || rec.HostKey == "" {
		t.Fatalf("reused = %+v", rec)
	}
	if _, err := a.beginDesktopNodeDeploy(DesktopNodeRecord{
		Mode: "ssh", Host: "2001:db8::1", Port: 22, User: "root", Status: desktopNodeStatusDeploying,
	}); err == nil || !strings.Contains(err.Error(), "正在部署") {
		t.Fatalf("second deploy = %v", err)
	}
	desktopNodesMu.Lock()
	records, err := a.loadDesktopNodeRecords()
	desktopNodesMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("records = %+v", records)
	}
	seen := map[string]bool{}
	for _, item := range records {
		seen[item.ID] = true
	}
	if !seen["dn_reg"] || !seen[rec.ID] {
		t.Fatalf("ids = %+v", seen)
	}
}

func TestDesktopNodeIdentityKeepsTwoRegistrations(t *testing.T) {
	regA := DesktopNodeRecord{Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft", NodeID: "node_a"}
	regB := regA
	regB.NodeID = "node_b"
	if sameDesktopNode(regA, regB) {
		t.Fatal("two registrations of one login were one row")
	}
	attempt := regA
	attempt.NodeID = ""
	if sameDesktopNode(regA, attempt) {
		t.Fatal("an unregistered backup replaced a registration")
	}
	if !sameDesktopNode(attempt, regA) {
		t.Fatal("a registration backup did not join its unregistered attempt")
	}
	directA := DesktopNodeRecord{Mode: "direct", DesktopdURL: "http://10.0.0.8:18081", NodeID: "node_a"}
	bareDirect := directA
	bareDirect.NodeID = ""
	if sameDesktopNode(directA, bareDirect) {
		t.Fatal("an unregistered direct backup replaced a registration")
	}
	if !sameDesktopNode(bareDirect, directA) {
		t.Fatal("a direct registration backup did not join its unregistered attempt")
	}
	directB := directA
	directB.NodeID = "node_b"
	directB.DesktopdURL = "http://10.0.0.8:18081/"
	if sameDesktopNode(directA, directB) {
		t.Fatal("two direct registrations of one desktopd were one row")
	}
	directB.NodeID = "node_a"
	directB.DesktopdURL = "http://10.0.0.9:18081"
	if !sameDesktopNode(directA, directB) {
		t.Fatal("one node id was split by its url")
	}
}

func TestDesktopNodeImportKeepsTwoRegistrationsOfOneLogin(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	if _, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_try", Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft",
		Status: desktopNodeStatusFailed, LastResult: "first",
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(desktopNodesBackup{
		Kind: "maclaw-desktop-nodes", Version: 1,
		Nodes: []DesktopNodeRecord{
			{ID: "dn_a", Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft", NodeID: "node_a", Name: "a"},
			{ID: "dn_b", Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft", NodeID: "node_b", Name: "b"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	n, err := a.importDesktopNodes(raw)
	if err != nil || n != 2 {
		t.Fatalf("import = %d %v", n, err)
	}
	desktopNodesMu.Lock()
	records, err := a.loadDesktopNodeRecords()
	desktopNodesMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]DesktopNodeRecord{}
	for _, rec := range records {
		got[rec.NodeID] = rec
	}
	if len(records) != 2 || got["node_a"].ID != "dn_try" || got["node_b"].ID != "dn_b" {
		t.Fatalf("records = %+v", records)
	}
}

func TestDesktopNodeDeploySettlesABusyStatusWithNoJob(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	if _, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_stale", Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft",
		Status: desktopNodeStatusDeploying, Message: "部署中",
	}); err != nil {
		t.Fatal(err)
	}
	rec, err := a.beginDesktopNodeDeploy(DesktopNodeRecord{
		Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft",
		Status: desktopNodeStatusDeploying, Message: "重新开始",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { releaseDesktopNodeJob(rec.ID) })
	if rec.ID != "dn_stale" || rec.Status != desktopNodeStatusDeploying || rec.Message != "重新开始" {
		t.Fatalf("reused = %+v", rec)
	}
	if !desktopNodeJobLive("dn_stale") {
		t.Fatal("the new deploy was not claimed")
	}
	if !claimDesktopNodeJob("dn_live") {
		t.Fatal("could not claim the live install")
	}
	t.Cleanup(func() { releaseDesktopNodeJob("dn_live") })
	if _, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_live", Mode: "ssh", Host: "10.0.0.8", Port: 22, User: "root",
		Status: desktopNodeStatusUpgrading,
	}); err != nil {
		t.Fatal(err)
	}
	_, err = a.beginDesktopNodeDeploy(DesktopNodeRecord{
		Mode: "ssh", Host: "10.0.0.8", Port: 22, User: "root", Status: desktopNodeStatusDeploying,
	})
	if err == nil || !strings.Contains(err.Error(), "正在部署") {
		t.Fatalf("live deploy = %v", err)
	}
	live, err := a.findDesktopNode("dn_live")
	if err != nil {
		t.Fatal(err)
	}
	if live.Status != desktopNodeStatusUpgrading {
		t.Fatalf("live job was settled: %+v", live)
	}
	_, err = a.RedeployDesktopNode("dn_stale", "", false)
	if err == nil || !strings.Contains(err.Error(), "正在部署") {
		t.Fatalf("redeploy of the claimed row = %v", err)
	}
	_, err = a.UpgradeDesktopNode("dn_live", "")
	if err == nil || !strings.Contains(err.Error(), "正在部署") {
		t.Fatalf("upgrade of the live row = %v", err)
	}
}

func TestDesktopNodeRedeploySettlesABusyStatusWithNoJob(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	if _, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_stale", Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft",
		Status: desktopNodeStatusDeploying, Message: "部署中",
	}); err != nil {
		t.Fatal(err)
	}
	_, err := a.RedeployDesktopNode("dn_stale", "", false)
	if err == nil || !strings.Contains(err.Error(), "请输入") {
		t.Fatalf("redeploy = %v", err)
	}
	got, err := a.findDesktopNode("dn_stale")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != desktopNodeStatusFailed || !strings.Contains(got.Message, "已中断") {
		t.Fatalf("settled = %+v", got)
	}
	if _, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_up", Mode: "ssh", Host: "10.0.0.8", Port: 22, User: "root", NodeID: "node_up",
		Status: desktopNodeStatusUpgrading, Message: "更新中",
	}); err != nil {
		t.Fatal(err)
	}
	_, err = a.UpgradeDesktopNode("dn_up", "")
	if err == nil || !strings.Contains(err.Error(), "请输入") {
		t.Fatalf("upgrade = %v", err)
	}
	up, err := a.findDesktopNode("dn_up")
	if err != nil {
		t.Fatal(err)
	}
	if up.Status != desktopNodeStatusFailed || !strings.Contains(up.Message, "已中断") {
		t.Fatalf("upgrade settled = %+v", up)
	}
}

func TestDesktopNodeFoldSameNodeIDKeepsTheLiveRow(t *testing.T) {
	idle := []DesktopNodeRecord{
		{ID: "dn_old", NodeID: "node_1", ServerID: "srv_1", Status: desktopNodeStatusReady, UpdatedAt: "2026-11-02T00:00:00Z", LastResult: "kept", HostKey: "ssh-ed25519 AAAA"},
		{ID: "dn_new", NodeID: "node_1", Status: desktopNodeStatusDeploying, UpdatedAt: "2026-11-01T00:00:00Z"},
		{ID: "dn_b", NodeID: "node_b", Mode: "ssh", Host: "10.0.0.8", User: "root", Status: desktopNodeStatusReady},
	}
	out, changed := foldSameDesktopNodeIDs(idle)
	if !changed || len(out) != 2 {
		t.Fatalf("idle fold = %d %+v", len(out), out)
	}
	got := map[string]DesktopNodeRecord{}
	for _, rec := range out {
		got[rec.ID] = rec
	}
	if _, ok := got["dn_new"]; ok || got["dn_old"].ServerID != "srv_1" || got["dn_b"].NodeID != "node_b" {
		t.Fatalf("idle keeper = %+v", got)
	}
	live := []DesktopNodeRecord{
		{ID: "dn_old", NodeID: "node_1", ServerID: "srv_1", Status: desktopNodeStatusReady, UpdatedAt: "2026-11-02T00:00:00Z", LastResult: "kept", HostKey: "ssh-ed25519 AAAA"},
		{ID: "dn_new", NodeID: "node_1", Status: desktopNodeStatusDeploying, UpdatedAt: "2026-11-01T00:00:00Z"},
		{ID: "dn_b", NodeID: "node_b", Mode: "ssh", Host: "10.0.0.8", User: "root", Status: desktopNodeStatusReady},
	}
	if !claimDesktopNodeJob("dn_new") {
		t.Fatal("could not claim the live install")
	}
	t.Cleanup(func() { releaseDesktopNodeJob("dn_new") })
	out, changed = foldSameDesktopNodeIDs(live)
	if !changed || len(out) != 2 {
		t.Fatalf("live fold = %d %+v", len(out), out)
	}
	got = map[string]DesktopNodeRecord{}
	for _, rec := range out {
		got[rec.ID] = rec
	}
	kept, ok := got["dn_new"]
	_, extra := got["dn_old"]
	if !ok || extra || kept.Status != desktopNodeStatusDeploying || kept.ServerID != "srv_1" || kept.LastResult != "kept" || kept.HostKey == "" || got["dn_b"].NodeID != "node_b" {
		t.Fatalf("live keeper = %+v", got)
	}
}

func TestDesktopNodeListShowsOneCardPerNodeID(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	restoreDesktopNodeHub(t, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true, Nodes: []hubSelfDesktopNode{{
				ServerID: "srv_1", NodeID: "node_1", Online: true,
			}}})
			return http.StatusOK, nil
		}
		t.Errorf("hub was called: %s %s", method, path)
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	for _, rec := range []DesktopNodeRecord{
		{ID: "dn_old", NodeID: "node_1", ServerID: "srv_old", Status: desktopNodeStatusReady, LastResult: "kept"},
		{ID: "dn_new", NodeID: "node_1", Status: desktopNodeStatusReady},
	} {
		if _, err := a.insertDesktopNode(rec); err != nil {
			t.Fatal(err)
		}
	}
	view, err := a.ListDesktopNodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Nodes) != 1 || view.Nodes[0].NodeID != "node_1" || !view.Nodes[0].Registered || view.Nodes[0].ServerID == "" {
		t.Fatalf("view = %+v", view.Nodes)
	}
	desktopNodesMu.Lock()
	records, err := a.loadDesktopNodeRecords()
	desktopNodesMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].NodeID != "node_1" || records[0].LastResult != "kept" {
		t.Fatalf("records = %+v", records)
	}
}

func TestDesktopNodeUpdateDropsAnIdleDuplicateOfTheSameNode(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	if _, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_old", Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft",
		NodeID: "node_1", ServerID: "srv_1", Status: desktopNodeStatusReady, LastResult: "kept",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_new", Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft",
		Status: desktopNodeStatusDeploying,
	}); err != nil {
		t.Fatal(err)
	}
	if !claimDesktopNodeJob("dn_new") {
		t.Fatal("could not claim the live install")
	}
	t.Cleanup(func() { releaseDesktopNodeJob("dn_new") })
	got, err := a.updateDesktopNode("dn_new", func(r *DesktopNodeRecord) {
		r.NodeID = "node_1"
		r.Status = desktopNodeStatusRegistering
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "dn_new" || got.NodeID != "node_1" || got.ServerID != "srv_1" || got.LastResult != "kept" || got.Status != desktopNodeStatusRegistering {
		t.Fatalf("updated = %+v", got)
	}
	if _, err := a.findDesktopNode("dn_old"); err == nil {
		t.Fatal("the older registration row was kept")
	}
}

func TestDesktopNodeImportLeavesARegistrationBesideAnAttempt(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	if _, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_reg", Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft",
		NodeID: "node_a", Status: desktopNodeStatusReady,
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(desktopNodesBackup{
		Kind: "maclaw-desktop-nodes", Version: 1,
		Nodes: []DesktopNodeRecord{
			{ID: "dn_try", Mode: "ssh", Host: "192.168.1.49", Port: 22, User: "znsoft", Status: desktopNodeStatusFailed, LastResult: "old"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	n, err := a.importDesktopNodes(raw)
	if err != nil || n != 1 {
		t.Fatalf("import = %d %v", n, err)
	}
	desktopNodesMu.Lock()
	records, err := a.loadDesktopNodeRecords()
	desktopNodesMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]DesktopNodeRecord{}
	for _, rec := range records {
		got[rec.ID] = rec
	}
	if len(records) != 2 || got["dn_reg"].NodeID != "node_a" || got["dn_try"].NodeID != "" {
		t.Fatalf("records = %+v", records)
	}
}

func TestDesktopNodeImportAssignsAFreshIDWhenTheBackupIDIsTaken(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	if _, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_keep", Mode: "ssh", Host: "10.0.0.1", Port: 22, User: "root",
		NodeID: "node_a", Status: desktopNodeStatusReady,
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(desktopNodesBackup{
		Kind: "maclaw-desktop-nodes", Version: 1,
		Nodes: []DesktopNodeRecord{
			{ID: "dn_keep", Mode: "ssh", Host: "10.0.0.2", Port: 22, User: "root", NodeID: "node_b", Name: "other"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	n, err := a.importDesktopNodes(raw)
	if err != nil || n != 1 {
		t.Fatalf("import = %d %v", n, err)
	}
	desktopNodesMu.Lock()
	records, err := a.loadDesktopNodeRecords()
	desktopNodesMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("records = %+v", records)
	}
	seen := map[string]int{}
	var kept, added DesktopNodeRecord
	for _, rec := range records {
		seen[rec.ID]++
		switch rec.NodeID {
		case "node_a":
			kept = rec
		case "node_b":
			added = rec
		}
	}
	for id, count := range seen {
		if count != 1 {
			t.Fatalf("id %s repeated in %+v", id, records)
		}
	}
	if kept.ID != "dn_keep" || added.ID == "" || added.ID == "dn_keep" {
		t.Fatalf("kept=%+v added=%+v", kept, added)
	}
}

func TestDesktopNodeFoldSameServerIDKeepsOneRegistration(t *testing.T) {
	in := []DesktopNodeRecord{
		{ID: "dn_old", ServerID: "srv_1", Status: desktopNodeStatusReady, UpdatedAt: "2026-11-01T00:00:00Z", LastResult: "kept"},
		{ID: "dn_new", ServerID: "srv_1", NodeID: "node_1", Status: desktopNodeStatusReady, UpdatedAt: "2026-11-02T00:00:00Z"},
		{ID: "dn_a", ServerID: "srv_x", NodeID: "node_a", Status: desktopNodeStatusReady},
		{ID: "dn_b", ServerID: "srv_x", NodeID: "node_b", Status: desktopNodeStatusReady},
	}
	out, changed := foldSameDesktopServerIDs(in)
	if !changed {
		t.Fatal("the server id was left on two rows")
	}
	got := map[string]DesktopNodeRecord{}
	for _, rec := range out {
		got[rec.ID] = rec
	}
	if _, ok := got["dn_old"]; ok || got["dn_new"].NodeID != "node_1" || got["dn_new"].LastResult != "kept" {
		t.Fatalf("keeper = %+v", got)
	}
	if got["dn_a"].NodeID != "node_a" || got["dn_b"].NodeID != "node_b" || len(out) != 3 {
		t.Fatalf("distinct node ids = %+v", got)
	}
}

func TestDesktopNodeEnrollKeepsALinkTheHubStillLists(t *testing.T) {
	a, desktopd, calls := desktopNodeEnrollRig(t, func(r *http.Request) (int, any) {
		if r.Method != http.MethodGet {
			t.Errorf("desktopd %s", r.Method)
		}
		return http.StatusOK, map[string]any{"enrolled": true, "node_id": "node_1", "online": true}
	}, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet && path == "/api/v1/bots/desktop-node" {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{
				Enabled: true,
				Nodes:   []hubSelfDesktopNode{{ServerID: "srv_1", NodeID: "node_1", Online: true}},
			})
			return http.StatusOK, nil
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	got, err := a.enrollDesktopd(context.Background(), desktopd.Client(), desktopd.URL, "http://10.0.0.5:18081", "tok", DesktopNodeRecord{ID: "dn_1", NodeID: "node_1", Host: "10.0.0.5"}, "")
	if err != nil || got != "node_1" {
		t.Fatalf("enroll = %q %v", got, err)
	}
	if methods := calls(); len(methods) != 1 || methods[0] != http.MethodGet {
		t.Fatalf("desktopd calls = %v", methods)
	}
}

func TestDesktopNodeEnrollReplacesALinkTheHubNoLongerLists(t *testing.T) {
	var mu sync.Mutex
	var seq []string
	note := func(step string) {
		mu.Lock()
		seq = append(seq, step)
		mu.Unlock()
	}
	a, desktopd, _ := desktopNodeEnrollRig(t, func(r *http.Request) (int, any) {
		note("desktopd " + r.Method)
		switch r.Method {
		case http.MethodGet:
			return http.StatusOK, map[string]any{"enrolled": true, "node_id": "node_gone", "online": true}
		case http.MethodDelete:
			return http.StatusOK, map[string]any{}
		case http.MethodPost:
			raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err != nil {
				t.Errorf("read body: %v", err)
			}
			var body map[string]any
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("body: %v", err)
			}
			if body["code"] != "code_1" || body["srv_admin_secret"] != nil {
				t.Errorf("link body = %#v", body)
			}
			return http.StatusOK, map[string]any{"enrolled": true, "node_id": "node_new", "online": true}
		default:
			return http.StatusMethodNotAllowed, map[string]any{"message": r.Method}
		}
	}, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		note("hub " + method + " " + path)
		if method == http.MethodGet && path == "/api/v1/bots/desktop-node" {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true})
			return http.StatusOK, nil
		}
		if method == http.MethodPost && path == "/api/v1/bots/desktop-node/code" {
			writeJSONDest(t, dest, map[string]string{"code": "code_1", "node_id": "node_issued"})
			return http.StatusOK, nil
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	got, err := a.enrollDesktopd(context.Background(), desktopd.Client(), desktopd.URL, "http://10.0.0.5:18081", "tok", DesktopNodeRecord{ID: "dn_1", Name: "lab", NodeID: "node_gone", Host: "10.0.0.5"}, "")
	if err != nil || got != "node_new" {
		t.Fatalf("enroll = %q %v", got, err)
	}
	mu.Lock()
	gotSeq := append([]string(nil), seq...)
	mu.Unlock()
	want := []string{
		"desktopd GET",
		"hub GET /api/v1/bots/desktop-node",
		"desktopd DELETE",
		"hub POST /api/v1/bots/desktop-node/code",
		"desktopd POST",
		"hub GET /api/v1/bots/desktop-node",
	}
	if strings.Join(gotSeq, "\n") != strings.Join(want, "\n") {
		t.Fatalf("order =\n%s", strings.Join(gotSeq, "\n"))
	}
}

func TestDesktopNodeEnrollKeepsALinkWhenTheHubListFails(t *testing.T) {
	a, desktopd, calls := desktopNodeEnrollRig(t, func(r *http.Request) (int, any) {
		return http.StatusOK, map[string]any{"enrolled": true, "node_id": "node_1", "online": true}
	}, func(_ context.Context, method, path string, _ any, _ any, _ time.Duration, _ map[string]string) (int, error) {
		return http.StatusBadGateway, fmt.Errorf("hub down")
	})
	got, err := a.enrollDesktopd(context.Background(), desktopd.Client(), desktopd.URL, "http://10.0.0.5:18081", "tok", DesktopNodeRecord{ID: "dn_1", NodeID: "node_1"}, "")
	if err != nil || got != "node_1" {
		t.Fatalf("enroll = %q %v", got, err)
	}
	if methods := calls(); len(methods) != 1 || methods[0] != http.MethodGet {
		t.Fatalf("desktopd calls = %v", methods)
	}
}

func TestDesktopNodeEnrollKeepsALinkWhenRegistrationIsOff(t *testing.T) {
	a, desktopd, calls := desktopNodeEnrollRig(t, func(r *http.Request) (int, any) {
		return http.StatusOK, map[string]any{"enrolled": true, "node_id": "node_1", "online": true}
	}, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet && path == "/api/v1/bots/desktop-node" {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: false})
			return http.StatusOK, nil
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	got, err := a.enrollDesktopd(context.Background(), desktopd.Client(), desktopd.URL, "http://10.0.0.5:18081", "tok", DesktopNodeRecord{ID: "dn_1", NodeID: "node_1"}, "")
	if err != nil || got != "node_1" {
		t.Fatalf("enroll = %q %v", got, err)
	}
	if methods := calls(); len(methods) != 1 || methods[0] != http.MethodGet {
		t.Fatalf("desktopd calls = %v", methods)
	}
}

func TestDesktopNodeEnrollKeepsTheOldNodeWhenUnlinkFails(t *testing.T) {
	a, desktopd, calls := desktopNodeEnrollRig(t, func(r *http.Request) (int, any) {
		if r.Method == http.MethodDelete {
			return http.StatusConflict, map[string]any{"message": "link busy"}
		}
		return http.StatusOK, map[string]any{"enrolled": true, "node_id": "node_gone", "online": true}
	}, func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet && path == "/api/v1/bots/desktop-node" {
			writeDesktopNodeHub(t, dest, hubSelfDesktopView{Enabled: true})
			return http.StatusOK, nil
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	})
	got, err := a.enrollDesktopd(context.Background(), desktopd.Client(), desktopd.URL, "http://10.0.0.5:18081", "tok", DesktopNodeRecord{ID: "dn_1", NodeID: "node_gone"}, "")
	if err == nil || !strings.Contains(err.Error(), "link busy") || got != "node_gone" {
		t.Fatalf("enroll = %q %v", got, err)
	}
	if methods := calls(); len(methods) != 2 || methods[0] != http.MethodGet || methods[1] != http.MethodDelete {
		t.Fatalf("desktopd calls = %v", methods)
	}
}

func desktopNodeEnrollRig(t *testing.T, desktopdFn func(*http.Request) (int, any), hubFn func(context.Context, string, string, any, any, time.Duration, map[string]string) (int, error)) (*App, *httptest.Server, func() []string) {
	t.Helper()
	a := &App{testHomeDir: t.TempDir()}
	if err := a.SaveConfig(corelib.AppConfig{RemoteHubURL: "https://hub.example.test", RemoteMachineToken: "machine-token"}); err != nil {
		t.Fatal(err)
	}
	restoreDesktopNodeHub(t, hubFn)
	var mu sync.Mutex
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/hub/link" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "token", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()
		code, payload := desktopdFn(r)
		if code == 0 {
			code = http.StatusOK
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if payload == nil {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		_ = json.NewEncoder(w).Encode(payload)
	}))
	t.Cleanup(srv.Close)
	return a, srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), methods...)
	}
}

func writeJSONDest(t *testing.T, dest any, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, dest); err != nil {
		t.Fatal(err)
	}
}

func restoreDesktopNodeHub(t *testing.T, fn func(context.Context, string, string, any, any, time.Duration, map[string]string) (int, error)) {
	t.Helper()
	prev := desktopBotExchangeOverride
	desktopBotExchangeOverride = fn
	t.Cleanup(func() { desktopBotExchangeOverride = prev })
}

func insertDesktopNodeSync(t *testing.T, a *App, rec DesktopNodeRecord) DesktopNodeRecord {
	t.Helper()
	out, err := a.insertDesktopNode(rec)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func writeDesktopNodeHub(t *testing.T, dest any, view hubSelfDesktopView) {
	t.Helper()
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, dest); err != nil {
		t.Fatal(err)
	}
}

func desktopNodeHubScript(t *testing.T, calls *[]string, view hubSelfDesktopView, deleteErr error) func(context.Context, string, string, any, any, time.Duration, map[string]string) (int, error) {
	t.Helper()
	return func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		*calls = append(*calls, method+" "+path)
		if method == http.MethodGet && path == "/api/v1/bots/desktop-node" {
			writeDesktopNodeHub(t, dest, view)
			return http.StatusOK, nil
		}
		if method == http.MethodDelete {
			if deleteErr != nil {
				return http.StatusInternalServerError, deleteErr
			}
			return http.StatusOK, nil
		}
		return http.StatusInternalServerError, fmt.Errorf("unexpected %s %s", method, path)
	}
}

func hasDesktopNodeCall(calls []string, method, path string) bool {
	want := method + " " + path
	for _, call := range calls {
		if call == want {
			return true
		}
	}
	return false
}
