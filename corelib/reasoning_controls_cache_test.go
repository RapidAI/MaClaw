package corelib

import (
	"fmt"
	"testing"
)

func TestRememberThinkingFloorStaysBounded(t *testing.T) {
	t.Cleanup(func() {
		thinkingFloors.Range(func(k, _ any) bool {
			thinkingFloors.Delete(k)
			return true
		})
	})
	for i := 0; i < thinkingFloorsMaxEntries+20; i++ {
		cfg := MaclawLLMConfig{
			URL:   fmt.Sprintf("https://host-%d.example/v1", i),
			Model: fmt.Sprintf("model-%d", i),
		}
		RememberThinkingFloor(cfg, "low")
	}
	live := 0
	thinkingFloors.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > thinkingFloorsMaxEntries {
		t.Fatalf("thinkingFloors size = %d, want <= %d", live, thinkingFloorsMaxEntries)
	}
	newest := MaclawLLMConfig{
		URL:   fmt.Sprintf("https://host-%d.example/v1", thinkingFloorsMaxEntries+19),
		Model: fmt.Sprintf("model-%d", thinkingFloorsMaxEntries+19),
	}
	if got := rememberedThinkingFloor(newest); got != "low" {
		t.Fatalf("newest thinkingFloor = %q, want %q", got, "low")
	}
}
