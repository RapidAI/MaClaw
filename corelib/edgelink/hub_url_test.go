package edgelink

import "testing"

func TestSameHubURLTreatsTheDefaultPortAsTheSameHub(t *testing.T) {
	if !SameHubURL("https://hub.example.test:443", "https://hub.example.test/") {
		t.Fatal("https default port")
	}
	if !SameHubURL("http://Hub.Example.test:80", "http://hub.example.test") {
		t.Fatal("http default port and host case")
	}
	if SameHubURL("https://hub.example.test:8443", "https://hub.example.test") {
		t.Fatal("non-default port")
	}
	if SameHubURL("http://hub.example.test", "https://hub.example.test") {
		t.Fatal("scheme")
	}
	if SameHubURL("https://hub.example.test/edge", "https://hub.example.test") {
		t.Fatal("path")
	}
	if !SameHubURL("https://hub.example.test/edge/", "https://hub.example.test/edge") {
		t.Fatal("trailing slash on the same path")
	}
}
