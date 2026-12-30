package tool

import (
	"reflect"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/proxyutil"
)

func TestAugmentCommandEnvWithoutHost(t *testing.T) {
	env := []string{"Path=C:\\Windows", "OS=Windows_NT"}
	if got := AugmentCommandEnv(env); !reflect.DeepEqual(got, env) {
		t.Fatalf("unset augmenter changed the env: %v", got)
	}
}

func TestSetCommandEnvAugmenter(t *testing.T) {
	commandEnvAugmenterMu.Lock()
	prev := commandEnvAugmenter
	commandEnvAugmenterMu.Unlock()
	t.Cleanup(func() {
		commandEnvAugmenterMu.Lock()
		commandEnvAugmenter = prev
		commandEnvAugmenterMu.Unlock()
	})

	SetCommandEnvAugmenter(func(env []string) []string {
		return append([]string{"Path=C:\\Tools"}, env...)
	})
	got := AugmentCommandEnv([]string{"Path=C:\\Windows"})
	if len(got) != 2 || got[0] != "Path=C:\\Tools" {
		t.Fatalf("augmenter not applied: %v", got)
	}
}

// Concurrent AugmentCommandEnv callers must never race the installer.
func TestAugmentCommandEnvConcurrent(t *testing.T) {
	commandEnvAugmenterMu.Lock()
	prev := commandEnvAugmenter
	commandEnvAugmenterMu.Unlock()
	t.Cleanup(func() {
		commandEnvAugmenterMu.Lock()
		commandEnvAugmenter = prev
		commandEnvAugmenterMu.Unlock()
	})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				SetCommandEnvAugmenter(func(env []string) []string { return env })
				_ = AugmentCommandEnv([]string{"A=1"})
			}
		}()
	}
	wg.Wait()
}

func TestAugmentCommandEnvAppliesProxyConfig(t *testing.T) {
	t.Cleanup(func() {
		SetProxyConfig(proxyutil.Config{})
	})

	SetProxyConfig(proxyutil.Config{
		Enabled:  true,
		Protocol: "http",
		Host:     "127.0.0.1",
		Port:     "7890",
		Bypass:   "corp.local",
	})
	got := AugmentCommandEnv([]string{"OS=Windows_NT"})
	foundHTTP := false
	foundNoProxy := false
	for _, kv := range got {
		if kv == "HTTP_PROXY=http://127.0.0.1:7890" {
			foundHTTP = true
		}
		if kv == "NO_PROXY=corp.local,localhost,127.0.0.1,::1" {
			foundNoProxy = true
		}
	}
	if !foundHTTP || !foundNoProxy {
		t.Fatalf("proxy env not injected into AugmentCommandEnv: %v", got)
	}

	SetProxyConfig(proxyutil.Config{Enabled: false})
	gotOff := AugmentCommandEnv([]string{"OS=Windows_NT"})
	if !reflect.DeepEqual(gotOff, []string{"OS=Windows_NT"}) {
		t.Fatalf("disabled proxy should leave env unchanged, got %v", gotOff)
	}
}
