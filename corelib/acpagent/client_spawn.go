package acpagent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// AgentCommand describes an external ACP agent to spawn.
type AgentCommand struct {
	// Command is the executable path or name (resolved via PATH).
	Command string
	// Args are the arguments passed to the agent. ACP agents read NDJSON on
	// stdin/stdout, so no protocol flags are implied by this package.
	Args []string
	// Cwd is the working directory of the agent process.
	Cwd string
	// Env holds extra environment variables for the agent process.
	Env map[string]string
}

// AgentProcess is a running external ACP agent bound to one Client.
type AgentProcess struct {
	Client *Client

	cmd    *exec.Cmd
	stderr *boundedBuffer

	closeOnce sync.Once
}

// SpawnAgent launches an external ACP agent and speaks ACP to it over stdio.
//
// The agent owns stdin/stdout as its NDJSON channel; stderr is captured and
// exposed through Stderr for diagnostics. Cancelling ctx terminates the
// process.
func SpawnAgent(ctx context.Context, spec AgentCommand) (*AgentProcess, error) {
	command := strings.TrimSpace(spec.Command)
	if command == "" {
		return nil, fmt.Errorf("acpagent: empty agent command")
	}
	cmd := exec.Command(command, spec.Args...)
	cmd.Dir = spec.Cwd
	if len(spec.Env) > 0 {
		cmd.Env = os.Environ()
		for key, value := range spec.Env {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	applySpawnAttributes(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("acpagent: stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("acpagent: stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("acpagent: stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("acpagent: start %s: %w", command, err)
	}

	buffer := &boundedBuffer{limit: 64 * 1024}
	go func() {
		_, _ = io.Copy(buffer, stderrPipe)
	}()

	client := NewClient(stdout, stdin)
	proc := &AgentProcess{Client: client, cmd: cmd, stderr: buffer}
	client.SetCloser(proc)

	go func() {
		select {
		case <-ctx.Done():
			_ = proc.Close()
		case <-client.Done():
			// The agent exited on its own; the watcher must not linger.
		}
	}()
	return proc, nil
}

// PID returns the process id of the spawned agent (0 when unknown).
func (p *AgentProcess) PID() int {
	if p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// Stderr returns the captured stderr output of the agent process.
func (p *AgentProcess) Stderr() string {
	if p.stderr == nil {
		return ""
	}
	return p.stderr.String()
}

// Wait blocks until the agent process exits and reports its exit error.
func (p *AgentProcess) Wait() error {
	if p.cmd == nil {
		return nil
	}
	return p.cmd.Wait()
}

// Close terminates the agent process and releases the client.
//
// The client holds this process as its closer, so the process teardown must
// not close the client from inside the once: that would re-enter the same
// sync.Once and deadlock. Closing the client first marks it closed, so the
// nested closer call is a no-op.
func (p *AgentProcess) Close() error {
	var err error
	p.closeOnce.Do(func() {
		if p.cmd != nil && p.cmd.Process != nil {
			err = terminateProcess(p.cmd)
		}
	})
	if p.Client != nil {
		_ = p.Client.Close()
	}
	return err
}

// boundedBuffer keeps at most limit bytes of captured output.
type boundedBuffer struct {
	mu    sync.Mutex
	limit int
	buf   bytes.Buffer
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit > 0 {
		room := b.limit - b.buf.Len()
		if room <= 0 {
			return len(p), nil
		}
		if len(p) > room {
			b.buf.Write(p[:room])
			return len(p), nil
		}
	}
	return b.buf.Write(p)
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
