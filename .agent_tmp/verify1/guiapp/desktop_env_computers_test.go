package guiapp

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The list of computers is the account's list on the hub, not what this
// machine installed: a computer another machine of the same account
// registered is in it too, and that is the list the create-bot dialog
// offers.
func TestGetDesktopEnvComputersReadsTheAccountListFromTheHub(t *testing.T) {
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/bots/desktop-node" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"enabled":true,"nodes":[
			{"node_id":"node-mac","server_id":"srv-mac","name":"MacBook-Pro","online":true,"device_kind":"macos","with_srv":false},
			{"node_id":"node-other","server_id":"srv-other","name":"Office-PC","online":false,"device_kind":"","with_srv":true}
		]}`))
	}))
	defer hub.Close()
	app := desktopEnvTestApp(t, hub.URL)

	list, err := app.GetDesktopEnvComputers()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("the account list has %d computers: %+v", len(list), list)
	}
	byID := map[string]DesktopEnvComputer{}
	for _, item := range list {
		byID[item.NodeID] = item
	}
	mac, ok := byID["node-mac"]
	if !ok {
		t.Fatalf("the mac is missing: %+v", list)
	}
	if mac.Name != "MacBook-Pro" || mac.DeviceKind != "macos" || !mac.Online || mac.WithSrv {
		t.Fatalf("the mac is %+v", mac)
	}
	other, ok := byID["node-other"]
	if !ok {
		t.Fatalf("the computer of the other machine is missing: %+v", list)
	}
	if other.Name != "Office-PC" || other.DeviceKind != "" || other.Online || !other.WithSrv {
		t.Fatalf("the other computer is %+v", other)
	}
}
