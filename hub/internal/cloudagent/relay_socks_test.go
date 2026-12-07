package cloudagent

import (
	"context"
	"testing"
)

// The SOCKS capability belongs to the instance. It is off until the owner
// turns it on, and nobody else may touch it.
func TestRelaySocksIsTheInstanceCapability(t *testing.T) {
	svc := New(openTestDB(t), memSettings{kv: map[string]string{
		SrvSettingsKey("tenant-a"): `{"base_url":"http://127.0.0.1:9","admin_secret":"sec-1"}`,
	}})
	enable(t, svc, "tenant-a", 3, 1)
	inst, err := svc.Create(context.Background(), "tenant-a", "user-1", CreateInput{Name: "会话", Kind: KindSession})
	if err != nil {
		t.Fatal(err)
	}
	on, err := svc.RelaySocksEnabled(context.Background(), inst.ID)
	if err != nil || on {
		t.Fatalf("the general proxy is on by default: %v %v", on, err)
	}
	if _, err := svc.SetRelaySocks(context.Background(), "tenant-a", "user-2", inst.ID, true); err == nil {
		t.Fatal("another user turned the instance capability on")
	}
	if _, err := svc.SetRelaySocks(context.Background(), "tenant-a", "user-1", inst.ID, true); err != nil {
		t.Fatal(err)
	}
	on, err = svc.RelaySocksEnabled(context.Background(), inst.ID)
	if err != nil || !on {
		t.Fatalf("the owner could not turn it on: %v %v", on, err)
	}
	got, err := svc.Get(context.Background(), "tenant-a", "user-1", inst.ID)
	if err != nil || !got.RelaySocksEnabled {
		t.Fatalf("the instance does not carry the bit: %+v %v", got, err)
	}
	if _, err := svc.SetRelaySocks(context.Background(), "tenant-a", "user-1", inst.ID, false); err != nil {
		t.Fatal(err)
	}
	on, err = svc.RelaySocksEnabled(context.Background(), inst.ID)
	if err != nil || on {
		t.Fatalf("the owner could not turn it off: %v %v", on, err)
	}
}
