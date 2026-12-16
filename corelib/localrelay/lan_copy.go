package localrelay

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// lan_copy is the LAN half of the relay: the person's computer itself opens
// SSH to a host it can reach and pulls one file. Only two fixed commands are
// ever started remotely (scp -f, with cat as a compatibility fallback); the
// path is shell-quoted data, never a shell fragment. Credentials arrive with
// the request and are not persisted.

type lanPull struct {
	client    *ssh.Client
	session   *ssh.Session
	stdin     io.WriteCloser
	stdout    *bufio.Reader
	stderr    *lanErrCapture
	wait      func() error
	stopWatch func()
	mode      string
	name      string
	size      int64 // -1 when the cat fallback cannot know it up front
}

func lanShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

// lanRemoteOperand quotes one remote path while preserving the ordinary ~
// expansion people expect in a remote path. Only $HOME is expanded; every
// byte after it is quoted text.
func lanRemoteOperand(remote string) string {
	if remote == "~" {
		return `"$HOME"`
	}
	if strings.HasPrefix(remote, "~/") {
		return `"$HOME"/` + lanShellQuote(remote[2:])
	}
	return lanShellQuote(remote)
}

func lanAuthMethods(req Request) ([]ssh.AuthMethod, error) {
	var out []ssh.AuthMethod
	if key := strings.TrimSpace(req.PrivateKey); key != "" {
		var signer ssh.Signer
		var err error
		if req.KeyPassphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(key), []byte(req.KeyPassphrase))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(key))
		}
		if err != nil {
			return nil, &Err{Code: CodeInvalid, Message: "the SSH private key could not be read"}
		}
		out = append(out, ssh.PublicKeys(signer))
	}
	if req.Password != "" {
		out = append(out, ssh.Password(req.Password), ssh.KeyboardInteractive(func(user, instruction string, questions []string, echoes []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range answers {
				answers[i] = req.Password
			}
			return answers, nil
		}))
	}
	if len(out) == 0 {
		return nil, &Err{Code: CodeInvalid, Message: "password or private_key is required for lan_copy"}
	}
	return out, nil
}

// lanHostKeyCallback verifies the SSH host key of a lan_copy. An explicit
// host_key_fingerprint pins one key; otherwise the app's HostKey hook pins
// the first key it sees for host:port (trust on first use). Only when no
// hook is installed does it fall back to no verification.
func (a *Agent) lanHostKeyCallback(req Request) ssh.HostKeyCallback {
	if want := strings.TrimSpace(req.HostKeyFingerprint); want != "" {
		return func(_ string, _ net.Addr, key ssh.PublicKey) error {
			got := ssh.FingerprintSHA256(key)
			if !strings.EqualFold(got, want) {
				return fmt.Errorf("SSH host key mismatch: expected %s, received %s", want, got)
			}
			return nil
		}
	}
	if a != nil && a.HostKey != nil {
		port := req.Port
		if port <= 0 {
			port = 22
		}
		host := net.JoinHostPort(strings.TrimSpace(req.Host), strconv.Itoa(port))
		return func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if err := a.HostKey(host, key); err != nil {
				return fmt.Errorf("SSH host key for %s was refused: %w", host, err)
			}
			return nil
		}
	}
	return ssh.InsecureIgnoreHostKey()
}

func (a *Agent) dialLANSSH(ctx context.Context, addr string, req Request) (*ssh.Client, func(), error) {
	user := strings.TrimSpace(req.User)
	if user == "" {
		return nil, nil, &Err{Code: CodeInvalid, Message: "user is required for lan_copy"}
	}
	auth, err := lanAuthMethods(req)
	if err != nil {
		return nil, nil, err
	}
	dial := a.Dial
	if dial == nil {
		dial = func(ctx context.Context, addr string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", addr)
		}
	}
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	conn, err := dial(dctx, addr)
	cancel()
	if err != nil {
		return nil, nil, &Err{Code: CodeFailed, Message: "this computer could not connect to " + addr + ": " + err.Error()}
	}
	watchDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-watchDone:
		}
	}()
	var stopOnce sync.Once
	stopWatch := func() { stopOnce.Do(func() { close(watchDone) }) }
	cfg := &ssh.ClientConfig{User: user, Auth: auth, HostKeyCallback: a.lanHostKeyCallback(req), Timeout: 15 * time.Second}
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		_ = conn.Close()
		stopWatch()
		return nil, nil, &Err{Code: CodeDenied, Message: "SSH login to " + addr + " failed: " + err.Error()}
	}
	return ssh.NewClient(sshConn, chans, reqs), stopWatch, nil
}

type lanErrCapture struct {
	mu  sync.Mutex
	buf []byte
}

func (b *lanErrCapture) Write(p []byte) (int, error) {
	b.mu.Lock()
	if room := 8192 - len(b.buf); room > 0 {
		if len(p) > room {
			p = p[:room]
		}
		b.buf = append(b.buf, p...)
	}
	b.mu.Unlock()
	return len(p), nil
}

func (b *lanErrCapture) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}

func (p *lanPull) close() {
	if p == nil {
		return
	}
	if p.stopWatch != nil {
		p.stopWatch()
	}
	if p.stdin != nil {
		_ = p.stdin.Close()
	}
	if p.session != nil {
		_ = p.session.Close()
	}
	if p.client != nil {
		_ = p.client.Close()
	}
}

func readSCPReply(r *bufio.Reader) error {
	code, err := r.ReadByte()
	if err != nil {
		return err
	}
	switch code {
	case 0:
		return nil
	case 1, 2:
		line, _ := r.ReadString('\n')
		return errors.New(strings.TrimSpace(line))
	default:
		return fmt.Errorf("unexpected scp response byte %d", code)
	}
}

func parseSCPFileHeader(line string) (name string, size int64, err error) {
	// C0644 12345 filename
	fields := strings.SplitN(strings.TrimSuffix(line, "\n"), " ", 3)
	if len(fields) != 3 || len(fields[0]) != 5 || fields[0][0] != 'C' {
		return "", 0, fmt.Errorf("bad scp file header")
	}
	size, err = strconv.ParseInt(fields[1], 10, 64)
	if err != nil || size < 0 {
		return "", 0, fmt.Errorf("bad scp file size")
	}
	name = strings.TrimSpace(fields[2])
	if name == "" || name == "." || name == ".." {
		return "", 0, fmt.Errorf("bad scp file name")
	}
	return name, size, nil
}

func startSCPPull(client *ssh.Client, remote string) (*lanPull, string, error) {
	session, err := client.NewSession()
	if err != nil {
		return nil, "", err
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		_ = session.Close()
		return nil, "", err
	}
	stdoutPipe, err := session.StdoutPipe()
	if err != nil {
		_ = session.Close()
		return nil, "", err
	}
	stderr := &lanErrCapture{}
	session.Stderr = stderr
	command := "scp -f -- " + lanRemoteOperand(remote)
	if err := session.Start(command); err != nil {
		_ = session.Close()
		return nil, "", err
	}
	stdout := bufio.NewReader(stdoutPipe)
	if _, err := stdin.Write([]byte{0}); err != nil {
		_ = session.Close()
		return nil, "", err
	}
	for {
		code, err := stdout.ReadByte()
		if err != nil {
			_ = session.Close()
			return nil, stderr.String(), err
		}
		switch code {
		case 0:
			continue
		case 1, 2:
			line, _ := stdout.ReadString('\n')
			msg := strings.TrimSpace(line)
			if msg == "" {
				msg = stderr.String()
			}
			_ = session.Close()
			return nil, msg, errors.New(msg)
		case 'T':
			// A times record may precede the file record; it is metadata only.
			if _, err := stdout.ReadString('\n'); err != nil {
				_ = session.Close()
				return nil, stderr.String(), err
			}
			if err := readSCPReplyAfterWrite(stdin); err != nil {
				_ = session.Close()
				return nil, stderr.String(), err
			}
			continue
		case 'C':
			rest, err := stdout.ReadString('\n')
			if err != nil {
				_ = session.Close()
				return nil, stderr.String(), err
			}
			name, size, err := parseSCPFileHeader("C" + rest)
			if err != nil {
				_ = session.Close()
				return nil, stderr.String(), err
			}
			return &lanPull{client: client, session: session, stdin: stdin, stdout: stdout, stderr: stderr, wait: session.Wait, mode: "scp", name: name, size: size}, "", nil
		case 'D':
			_, _ = stdout.ReadString('\n')
			_ = session.Close()
			return nil, "", &Err{Code: CodeInvalid, Message: "remote_path is a folder; zip it first or copy one file"}
		default:
			_ = session.Close()
			return nil, stderr.String(), fmt.Errorf("unexpected scp response byte %d", code)
		}
	}
}

func readSCPReplyAfterWrite(stdin io.Writer) error {
	_, err := stdin.Write([]byte{0})
	return err
}

func scpCommandMissing(errText string) bool {
	lower := strings.ToLower(errText)
	return strings.Contains(lower, "scp: command not found") || strings.Contains(lower, "scp: not found") || strings.Contains(lower, "exit status 127")
}

func startCatPull(client *ssh.Client, remote string) (*lanPull, error) {
	session, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	stdoutPipe, err := session.StdoutPipe()
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	stderr := &lanErrCapture{}
	session.Stderr = stderr
	// cat's input redirection is a fixed shell operation and the path is not
	// an argv option, so even a relative name beginning with '-' stays data.
	if err := session.Start("cat < " + lanRemoteOperand(remote)); err != nil {
		_ = session.Close()
		return nil, err
	}
	base := path.Base(strings.ReplaceAll(remote, `\`, "/"))
	return &lanPull{client: client, session: session, stdin: stdin, stdout: bufio.NewReader(stdoutPipe), stderr: stderr, wait: session.Wait, mode: "cat", name: base, size: -1}, nil
}

func (a *Agent) startLanPull(ctx context.Context, decision NetDecision, req Request) (*lanPull, error) {
	client, stopWatch, err := a.dialLANSSH(ctx, decision.Addr, req)
	if err != nil {
		return nil, err
	}
	pull, scpErrText, err := startSCPPull(client, req.RemotePath)
	if err == nil {
		pull.stopWatch = stopWatch
		return pull, nil
	}
	if !scpCommandMissing(scpErrText+" "+err.Error()) && !errors.Is(err, io.EOF) {
		stopWatch()
		_ = client.Close()
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "no such file") || strings.Contains(lower, "not found") {
			return nil, &Err{Code: CodeNotFound, Message: "the remote file was not found: " + err.Error()}
		}
		return nil, &Err{Code: CodeFailed, Message: "the remote scp pull failed before the file started: " + err.Error()}
	}
	stopWatch()
	_ = client.Close()
	client, stopWatch, err = a.dialLANSSH(ctx, decision.Addr, req)
	if err != nil {
		return nil, err
	}
	pull, err = startCatPull(client, req.RemotePath)
	if err != nil {
		stopWatch()
		_ = client.Close()
		return nil, &Err{Code: CodeFailed, Message: "the remote file pull could not start: " + err.Error()}
	}
	pull.stopWatch = stopWatch
	return pull, nil
}

// lanCopyBuffer is the size of one read/write step of a LAN copy. The
// default of io.Copy is 32 KB, so a 1.5 GB file needs about 50,000 reads
// from the SSH channel and 50,000 writes to disk; a larger buffer cuts
// both to a few thousand without changing what is transferred.
const lanCopyBuffer = 256 << 10

// copyStream moves at most limit bytes from src to dst in steps of bufSize.
// It is the whole data path of a LAN copy, so the step size can be measured
// against a real transfer instead of guessed.
func copyStream(dst io.Writer, src io.Reader, limit int64, bufSize int) (int64, error) {
	if bufSize <= 0 {
		bufSize = lanCopyBuffer
	}
	return io.CopyBuffer(dst, io.LimitReader(src, limit), make([]byte, bufSize))
}

func copyLanPull(p *lanPull, w io.Writer, maxBytes int64, progress func(int64)) (int64, error) {
	if p.mode == "scp" {
		if _, err := p.stdin.Write([]byte{0}); err != nil {
			return 0, err
		}
	}
	var done int64
	pw := &progressWriter{w: w, done: &done, progress: progress}
	limit := p.size
	if limit < 0 {
		limit = maxBytes + 1
	}
	if maxBytes > 0 && (limit > maxBytes || p.mode != "scp") {
		limit = maxBytes + 1
	}
	_, err := copyStream(pw, p.stdout, limit, lanCopyBuffer)
	if err != nil {
		return done, err
	}
	if maxBytes > 0 && done > maxBytes {
		return done, &Err{Code: CodeTooLarge, Message: "the remote file is above the size limit set on this computer"}
	}
	if p.mode == "scp" {
		if done != p.size {
			return done, io.ErrUnexpectedEOF
		}
		if err := readSCPReply(p.stdout); err != nil {
			return done, err
		}
		_, _ = p.stdin.Write([]byte{0})
	}
	if p.stdin != nil {
		_ = p.stdin.Close()
	}
	if err := p.wait(); err != nil {
		if p.stderr != nil {
			if msg := p.stderr.String(); msg != "" {
				err = errors.New(msg)
			}
		}
		if p.mode == "cat" {
			return done, err
		}
		// scp can report a nonzero status after a complete file when the
		// remote server closes noisily; the protocol reply above is authoritative.
		if done != p.size {
			return done, err
		}
	}
	return done, nil
}

func remoteBaseName(remote string) string {
	remote = strings.TrimSpace(strings.ReplaceAll(remote, `\`, "/"))
	if remote == "" {
		return ""
	}
	return path.Base(remote)
}

// credentialFor replaces a named saved SSH login into the request before it
// reaches the network. Only the name came across Hub; the secret is read on
// this computer. Plaintext fields stay supported for older callers.
func (a *Agent) credentialFor(req *Request) error {
	name := strings.TrimSpace(req.Credential)
	if name == "" {
		return nil
	}
	if a == nil || a.Credential == nil {
		return &Err{Code: CodeInvalid, Message: "no SSH credential named " + name + " is saved on this computer"}
	}
	cred, err := a.Credential(name)
	if err != nil {
		var e *Err
		if errors.As(err, &e) {
			return e
		}
		return &Err{Code: CodeInvalid, Message: "the saved SSH credential " + name + " could not be used: " + err.Error()}
	}
	if strings.TrimSpace(req.User) == "" {
		req.User = strings.TrimSpace(cred.User)
	}
	// The named login wins over anything plaintext in the request: a stale
	// password or passphrase must not survive next to a saved credential.
	req.Password = cred.Password
	req.PrivateKey = cred.PrivateKey
	req.KeyPassphrase = cred.KeyPassphrase
	return nil
}

// probeLanFileSize asks the remote host how many bytes one file has. It runs
// one fixed command (wc -c < path) so the write approval can show the real
// size and refuse an oversized file before any file transfer starts.
func probeLanFileSize(client *ssh.Client, remote string) (int64, error) {
	session, err := client.NewSession()
	if err != nil {
		return 0, &Err{Code: CodeFailed, Message: "the remote file size could not be checked: " + err.Error()}
	}
	defer session.Close()
	// Keep stdout and stderr apart: a login banner or a warning on stderr
	// must not turn the byte count on stdout into a parse failure.
	var stdout, stderr strings.Builder
	session.Stdout = &stdout
	session.Stderr = &stderr
	err = session.Run("wc -c < " + lanRemoteOperand(remote))
	out := strings.TrimSpace(stdout.String())
	errText := strings.TrimSpace(stderr.String())
	if err != nil {
		lower := strings.ToLower(errText + " " + out + " " + err.Error())
		if strings.Contains(lower, "is a directory") {
			return 0, &Err{Code: CodeInvalid, Message: "the remote path is a folder, not a file: " + firstNonEmpty(errText, out, err.Error())}
		}
		if strings.Contains(lower, "no such file") || strings.Contains(lower, "not found") ||
			strings.Contains(lower, "cannot open") || strings.Contains(lower, "cannot stat") {
			return 0, &Err{Code: CodeNotFound, Message: "the remote file was not found: " + firstNonEmpty(errText, err.Error())}
		}
		return 0, &Err{Code: CodeFailed, Message: "the remote file size could not be checked: " + firstNonEmpty(errText, err.Error())}
	}
	size, perr := strconv.ParseInt(out, 10, 64)
	if perr != nil || size < 0 {
		return 0, &Err{Code: CodeFailed, Message: "the remote file size could not be read: " + firstNonEmpty(out, "unexpected answer")}
	}
	return size, nil
}

// lanCopy answers OpLanCopy. Bytes travel only between the SSH host and this
// computer; Hub carries only the small request/response headers.
func (a *Agent) lanCopy(ctx context.Context, stream net.Conn, s Settings, req Request) error {
	remote := strings.TrimSpace(req.RemotePath)
	if remote == "" || strings.ContainsRune(remote, '\x00') {
		return &Err{Code: CodeInvalid, Message: "remote_path is required"}
	}
	if req.Port <= 0 {
		req.Port = 22
	}
	if err := a.credentialFor(&req); err != nil {
		return err
	}
	// Resolve the local destination before touching the network: a folder
	// that does not exist or is not a folder refuses the copy without
	// opening SSH to the remote machine (and without prompting for it).
	folder, err := a.writeFolder(s, req)
	if err != nil {
		return err
	}
	d, err := s.CheckPath(folder, a.Home, AccessWrite)
	if err != nil {
		return err
	}
	if info, err := os.Stat(d.Resolved); err != nil || !info.IsDir() {
		return &Err{Code: CodeInvalid, Message: d.Resolved + " is not a folder"}
	}
	nd, err := s.CheckNet(req.Host, req.Port, a.Lookup)
	if err != nil {
		return err
	}
	target := net.JoinHostPort(req.Host, strconv.Itoa(req.Port))
	if !nd.Allowed {
		if err := a.approve(ctx, s, CallerOf(req.Caller), resourceNetwork, req.BotID, nd.Class, Prompt{BotID: req.BotID, BotName: req.BotName, Kind: "network", Target: target, Private: nd.Private, Local: nd.Local}); err != nil {
			return err
		}
	}
	// Probe the size before asking about the write: an oversized file is
	// refused without a write prompt, and the prompt shows the real size.
	// The pull command itself starts only after the write is approved.
	probeClient, probeStop, err := a.dialLANSSH(ctx, nd.Addr, req)
	if err != nil {
		return err
	}
	probedSize, err := probeLanFileSize(probeClient, remote)
	probeStop()
	_ = probeClient.Close()
	if err != nil {
		return err
	}
	if probedSize > s.MaxBytes() {
		return &Err{Code: CodeTooLarge, Message: fmt.Sprintf("the remote file is %s, above the %d MB limit set on this computer", HumanSize(probedSize), s.MaxTransferMB)}
	}
	name := SafeName(firstNonEmpty(req.Name, remoteBaseName(remote)))
	if name == "" {
		return &Err{Code: CodeInvalid, Message: "the remote file name is empty or invalid"}
	}
	shownSize := probedSize
	remoteShown := target + ":" + remote
	if err := a.approve(ctx, s, CallerOf(req.Caller), resourceFiles, req.BotID, d.Class, Prompt{BotID: req.BotID, BotName: req.BotName, Kind: "write", Target: filepath.Join(d.Resolved, name), Folder: d.Resolved, Remote: remoteShown, Outside: d.Outside, Size: shownSize}); err != nil {
		return err
	}
	pull, err := a.startLanPull(ctx, nd, req)
	if err != nil {
		return err
	}
	defer pull.close()
	if pull.size >= 0 && pull.size > s.MaxBytes() {
		return &Err{Code: CodeTooLarge, Message: fmt.Sprintf("the remote file changed to %s, above the %d MB limit set on this computer", HumanSize(pull.size), s.MaxTransferMB)}
	}
	if pull.size >= 0 {
		shownSize = pull.size
	}
	if err := WriteLine(stream, Response{OK: true, Path: d.Resolved, Name: name, Size: shownSize, State: "running"}); err != nil {
		return nil
	}

	f, full, err := CreateUnique(d.Resolved, name)
	if err != nil {
		respondErr(stream, &Err{Code: CodeFailed, Message: err.Error()})
		return nil
	}
	ev := TransferEvent{ID: newID(), BotID: req.BotID, BotName: req.BotName, RunID: req.RunID, Direction: "to_local", Name: filepath.Base(full), LocalPath: full, Remote: remoteShown, Size: shownSize, State: "running"}
	a.notify(ev)
	n, cerr := copyLanPull(pull, f, s.MaxBytes(), func(done int64) {
		ev.Done = done
		a.notify(ev)
	})
	if serr := f.Sync(); cerr == nil {
		cerr = serr
	}
	if clerr := f.Close(); cerr == nil {
		cerr = clerr
	}
	ev.Done = n
	if cerr != nil {
		_ = os.Remove(full)
		ev.State, ev.Error = "failed", cerr.Error()
		a.notify(ev)
		respondErr(stream, cerr)
		return nil
	}
	ev.State, ev.Done, ev.Size, ev.Name = "done", n, n, filepath.Base(full)
	a.notify(ev)
	_ = WriteLine(stream, Response{OK: true, Path: full, Name: filepath.Base(full), Size: n, State: "done"})
	return nil
}
