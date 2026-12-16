package guiapp

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// localACPProcess is one ACP agent process started for a single relay stream.
// stdout is consumed by the permission gate; stderr is kept (bounded) so a
// failed handshake can report the agent's own error text.
type localACPProcess struct {
	command string
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	stderr  localACPCapBuffer

	waitCh     chan struct{}
	waitErr    error
	exited     atomic.Bool
	closeOnce  sync.Once
	closeError error
}

const localACPProcessStderrCap = 16 * 1024

// localACPCapBuffer keeps the newest bytes of an ACP agent's stderr.
type localACPCapBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *localACPCapBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(p) >= localACPProcessStderrCap {
		b.buf = append(b.buf[:0], p[len(p)-localACPProcessStderrCap:]...)
		return len(p), nil
	}
	b.buf = append(b.buf, p...)
	if len(b.buf) > localACPProcessStderrCap {
		b.buf = append(b.buf[:0], b.buf[len(b.buf)-localACPProcessStderrCap:]...)
	}
	return len(p), nil
}

func (b *localACPCapBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

// startLocalACPAgentProcess starts one absolute-path ACP agent. It never goes
// through a shell, except for .bat/.cmd candidates which are explicitly run
// through cmd.exe /c with a fixed command line.
func startLocalACPAgentProcess(command string, args []string, cwd string, env map[string]string) (*localACPProcess, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return nil, fmt.Errorf("启动命令不能为空")
	}
	if !filepath.IsAbs(command) {
		return nil, fmt.Errorf("启动命令必须是绝对路径：%s", command)
	}
	if strings.ContainsAny(command, "\r\n\x00") {
		return nil, fmt.Errorf("启动命令包含非法字符")
	}
	info, err := os.Stat(command)
	if err != nil {
		return nil, fmt.Errorf("启动命令不存在：%s", filepath.Base(command))
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("启动命令不是文件：%s", filepath.Base(command))
	}
	for _, arg := range args {
		if strings.ContainsAny(arg, "\x00\r\n") {
			return nil, fmt.Errorf("启动参数包含非法字符")
		}
	}
	for key, value := range env {
		if strings.ContainsAny(key, "=\x00") {
			return nil, fmt.Errorf("环境变量名包含非法字符")
		}
		if strings.ContainsAny(value, "\x00") {
			return nil, fmt.Errorf("环境变量 %q 的值包含非法字符", key)
		}
	}
	if strings.TrimSpace(cwd) != "" {
		cwd = strings.TrimSpace(cwd)
		if !filepath.IsAbs(cwd) {
			return nil, fmt.Errorf("工作目录必须是绝对路径：%s", cwd)
		}
		if dirInfo, statErr := os.Stat(cwd); statErr != nil || !dirInfo.IsDir() {
			return nil, fmt.Errorf("工作目录不存在：%s", cwd)
		}
	}

	cmd := buildLocalACPExecCommand(command, args)
	cmd.Dir = cwd
	cmd.Env = mergeLocalACPEnv(os.Environ(), env)
	configureLocalACPCommand(cmd)

	p := &localACPProcess{command: command, cmd: cmd, waitCh: make(chan struct{})}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("无法创建目标输入管道：%v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("无法创建目标输出管道：%v", err)
	}
	cmd.Stderr = &p.stderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("启动本地 ACP 目标失败（%s）：%v", filepath.Base(command), err)
	}
	p.stdin = stdin
	p.stdout = stdout
	go func() {
		p.waitErr = cmd.Wait()
		p.exited.Store(true)
		close(p.waitCh)
	}()
	return p, nil
}

func buildLocalACPExecCommand(command string, args []string) *exec.Cmd {
	ext := strings.ToLower(filepath.Ext(command))
	if runtime.GOOS == "windows" && (ext == ".bat" || ext == ".cmd") {
		return newLocalACPBatCommand(command, args)
	}
	return exec.Command(command, args...)
}

func mergeLocalACPEnv(base []string, extra map[string]string) []string {
	if len(extra) == 0 {
		return base
	}
	normalizeKey := func(key string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(key)
		}
		return key
	}
	values := make(map[string]string, len(base)+len(extra))
	order := make([]string, 0, len(base)+len(extra))
	for _, item := range base {
		idx := strings.IndexByte(item, '=')
		if idx <= 0 {
			continue
		}
		key := item[:idx]
		norm := normalizeKey(key)
		if _, exists := values[norm]; !exists {
			order = append(order, norm)
		}
		values[norm] = key + "=" + item[idx+1:]
	}
	for key, value := range extra {
		key = strings.TrimSpace(key)
		if key == "" || strings.ContainsAny(key, "=\x00") {
			continue
		}
		norm := normalizeKey(key)
		if _, exists := values[norm]; !exists {
			order = append(order, norm)
		}
		values[norm] = key + "=" + value
	}
	out := make([]string, 0, len(values))
	for _, key := range order {
		if item, ok := values[key]; ok {
			out = append(out, item)
		}
	}
	return out
}

// stderrText returns the captured stderr (trimmed by the caller if needed).
func (p *localACPProcess) stderrText() string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(p.stderr.String())
}

// Pid returns the process id, or 0 when the process never started.
func (p *localACPProcess) Pid() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// Close kills the whole process tree and releases the pipes. It is safe to
// call more than once and from the pump goroutine.
func (p *localACPProcess) Close() error {
	if p == nil {
		return nil
	}
	p.closeOnce.Do(func() {
		if p.cmd != nil && p.cmd.Process != nil && !p.exited.Load() {
			terminateLocalACPProcessTree(p.cmd.Process)
		}
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		if p.stdout != nil {
			_ = p.stdout.Close()
		}
		if p.waitCh != nil {
			select {
			case <-p.waitCh:
			case <-time.After(5 * time.Second):
				if p.cmd != nil && p.cmd.Process != nil {
					terminateLocalACPProcessTree(p.cmd.Process)
				}
				select {
				case <-p.waitCh:
				case <-time.After(2 * time.Second):
				}
			}
		}
	})
	return p.closeError
}
