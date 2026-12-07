package guiapp

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A private service without a desktop is not a computer: adopting it as a
// desktop record would put a desktop card on a service that shows no screen.
func TestAdoptHubDesktopNodesSkipsAServiceWithoutADesktop(t *testing.T) {
	hasSrv := true
	records, changed := adoptHubDesktopNodes(nil, []hubSelfDesktopNode{
		{NodeID: "node-srv", Name: "private-srv", NoDesktop: true, WithSrv: &hasSrv},
		{NodeID: "node-desk", Name: "desk", ServerID: "srv-desk", AccessToken: "key"},
	})
	if len(records) != 1 {
		t.Fatalf("records = %+v", records)
	}
	if records[0].NodeID != "node-desk" {
		t.Fatalf("the service without a desktop was adopted: %+v", records)
	}
	if !changed {
		t.Fatal("the desktop node must still be adopted")
	}
}

// A private service without a desktop (私有云端服务) is the account's own
// service, but it shows no screen: it is not a computer a bot can drive, so
// the computer list leaves it out and the service list names it.
func TestGetDesktopEnvServicesKeepsTheServicesWithoutADesktop(t *testing.T) {
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/bots/desktop-node" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"enabled":true,"nodes":[
			{"node_id":"node-mac","server_id":"srv-mac","name":"MacBook-Pro","online":true,"device_kind":"macos","with_srv":false},
			{"node_id":"node-srv","name":"root@42.192.45.37","online":true,"no_desktop":true,"with_srv":true}
		]}`))
	}))
	defer hub.Close()
	app := desktopEnvTestApp(t, hub.URL)

	computers, err := app.GetDesktopEnvComputers()
	if err != nil {
		t.Fatal(err)
	}
	if len(computers) != 1 || computers[0].NodeID != "node-mac" {
		t.Fatalf("a service without a desktop must not be a computer: %+v", computers)
	}
	services, err := app.GetSelfDesktopServices()
	if err != nil {
		t.Fatal(err)
	}
	if len(services) != 1 {
		t.Fatalf("services = %+v", services)
	}
	if services[0].NodeID != "node-srv" || services[0].Name != "root@42.192.45.37" {
		t.Fatalf("service = %+v", services[0])
	}
	if !services[0].Online || !services[0].WithSrv {
		t.Fatalf("service = %+v", services[0])
	}
}
// A private service without a desktop has no Hub server record, so it must
// not answer a server id: the account list carries it so the owner finds
// the service, but a delete must not ask the Hub to delete an empty id.
func TestHubServerIDForNodeSkipsAServiceWithoutADesktop(t *testing.T) {
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/bots/desktop-node" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"enabled":true,"nodes":[
			{"node_id":"node-mac","server_id":"srv-mac","name":"MacBook-Pro","online":true},
			{"node_id":"node-srv","name":"root@42.192.45.37","online":true,"no_desktop":true,"with_srv":true}
		]}`))
	}))
	defer hub.Close()
	app := desktopEnvTestApp(t, hub.URL)

	if _, err := app.hubServerIDForNode("node-srv"); err == nil {
		t.Fatal("a service without a desktop must not answer a server id")
	}
	id, err := app.hubServerIDForNode("node-mac")
	if err != nil || id != "srv-mac" {
		t.Fatalf("id = %q err=%v", id, err)
	}
}

