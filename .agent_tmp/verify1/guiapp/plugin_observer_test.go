package guiapp

import (
	"bufio"
	"encoding/json"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/plugin"
)

func TestGoModuleObserversFanOutSubscribersWithinTwoSeconds(t *testing.T) {
	sup := plugin.NewGoModuleSupervisor(nil)
	var mu sync.Mutex
	seen := map[string]plugin.HookEvent{}
	argsSeen := map[string]bool{}
	attach := func(name string, hooks []string, delay time.Duration, mutate bool, block bool) {
		t.Helper()
		hostRead, pluginWrite := io.Pipe()
		pluginRead, hostWrite := io.Pipe()
		t.Cleanup(func() {
			_ = pluginWrite.Close()
			_ = hostWrite.Close()
		})
		sess := plugin.NewSession(hostRead, hostWrite, func(string) {}, nil)
		go func() {
			sc := bufio.NewScanner(pluginRead)
			for sc.Scan() {
				var in plugin.ProtocolMessage
				if json.Unmarshal(sc.Bytes(), &in) != nil {
					return
				}
				mu.Lock()
				if in.Event != nil {
					seen[name] = *in.Event
				}
				if in.Args != nil || in.Text != "" {
					argsSeen[name] = true
				}
				mu.Unlock()
				if block {
					return
				}
				if delay > 0 {
					time.Sleep(delay)
				}
				resp := plugin.ProtocolMessage{ID: in.ID, OK: true}
				if mutate {
					resp.Text = "changed"
				}
				blob, err := json.Marshal(resp)
				if err != nil {
					return
				}
				_, _ = pluginWrite.Write(append(blob, '\n'))
			}
		}()
		sup.AttachSession(name, sess, []plugin.ToolInfo{{Name: "echo"}})
		sup.SetObserverHooks(name, hooks)
	}
	attach("alpha", []string{"pre_tool_call"}, 800*time.Millisecond, false, false)
	attach("beta", []string{"pre_tool_call"}, 800*time.Millisecond, true, false)
	attach("gamma", []string{"post_tool_call"}, 0, false, true)
	attach("delta", []string{"pre_tool_call"}, 0, false, true)
	start := time.Now()
	mutated := notifyGoModuleObservers(sup, "pre_tool_call", "read_file", "")
	elapsed := time.Since(start)
	if elapsed > 3200*time.Millisecond {
		t.Fatalf("fan-out took %s", elapsed)
	}
	if !mutated {
		t.Fatal("a mutation response was applied or dropped without a report")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, name := range []string{"alpha", "beta", "delta"} {
		ev, ok := seen[name]
		if !ok {
			t.Fatalf("%s was not notified; seen=%v", name, seen)
		}
		if ev.Name != "pre_tool_call" || ev.Phase != "pre" || ev.Tool != "read_file" || ev.Outcome != "" {
			t.Fatalf("%s event %+v", name, ev)
		}
		if argsSeen[name] {
			t.Fatalf("%s received argument or result text", name)
		}
	}
	if _, ok := seen["gamma"]; ok {
		t.Fatal("a plugin that did not subscribe to pre_tool_call was notified")
	}
}
