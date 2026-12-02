package guiapp

import "testing"

func TestFilterOnlineVirtualEmployeesPinsHelp(t *testing.T) {
	got := filterOnlineVirtualEmployees([]VirtualEmployeeEntry{
		{ID: "ve-1", Name: "Translator", OnlineStatus: "online"},
		{ID: "maclaw-help", Name: "MaClaw Help", OnlineStatus: "offline"},
		{ID: "ve-off", Name: "Away", OnlineStatus: "offline"},
	})
	if len(got) != 2 || got[0].ID != "maclaw-help" || got[0].OnlineStatus != "offline" || got[1].ID != "ve-1" {
		t.Fatalf("pinned help = %+v", got)
	}

	onlineOnly := filterOnlineVirtualEmployees([]VirtualEmployeeEntry{
		{ID: "ve-1", OnlineStatus: "online"},
		{ID: "ve-2", OnlineStatus: " OFFLINE "},
	})
	if len(onlineOnly) != 1 || onlineOnly[0].ID != "ve-1" {
		t.Fatalf("online only = %+v", onlineOnly)
	}

	alreadyFirst := filterOnlineVirtualEmployees([]VirtualEmployeeEntry{
		{ID: "MaClaw-Help", OnlineStatus: "online"},
		{ID: "ve-1", OnlineStatus: "online"},
		{ID: "maclaw-help", OnlineStatus: "online"},
	})
	if len(alreadyFirst) != 2 || alreadyFirst[0].ID != "MaClaw-Help" || alreadyFirst[1].ID != "ve-1" {
		t.Fatalf("duplicate help = %+v", alreadyFirst)
	}
}
