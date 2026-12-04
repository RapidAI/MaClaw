package main

import "testing"

func TestDesktopBoughtProductMemoryRoundTrip(t *testing.T) {
	runID := "run_test_cartmem"
	desktopBoughtProducts.Delete(runID)
	if got := desktopBoughtProduct(runID); got != "" {
		t.Fatalf("empty memory must yield empty expectation, got %q", got)
	}
	desktopRememberBoughtProduct(runID, "金银花罗汉果茶饮 单瓶")
	if got := desktopBoughtProduct(runID); got != "金银花罗汉果茶饮 单瓶" {
		t.Fatalf("memory round trip = %q", got)
	}
	desktopRememberBoughtProduct(runID, "")
	if got := desktopBoughtProduct(runID); got != "金银花罗汉果茶饮 单瓶" {
		t.Fatalf("empty product must not overwrite memory, got %q", got)
	}
	desktopRememberBoughtProduct("", "x")
	desktopBoughtProducts.Delete(runID)
}
