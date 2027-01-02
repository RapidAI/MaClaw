package desktopd

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// redroidShellDockerfile is desktopd/image/Dockerfile.redroid, embedded so a
// host that only carries the desktopd binary (no image/ directory) can still
// build the shell thin layer during a source prefetch. When image/
// Dockerfile.redroid exists under the working directory it is used instead,
// so operators can patch the layer without rebuilding desktopd.
//
//go:embed image/Dockerfile.redroid
var redroidShellDockerfile []byte

// DefaultImageSource is the public build of desktopd/image/Dockerfile.v2
// (.github/workflows/desktop-image.yml). When maclaw-gui:2 is missing on the
// Docker host, desktopd pulls this reference and tags it maclaw-gui:2.
const DefaultImageSource = "ghcr.io/rapidai/maclaw-gui:2"

// DefaultRedroidImageSource is the public Android 12 image a missing
// maclaw-redroid:12 is pulled from. It is inventoried beside the Linux
// desktop source and is never used to start a Linux desktop.
const DefaultRedroidImageSource = desktop.RedroidImageSource

// DefaultWindowsImageSource is the public PocketNT desktop image a missing
// maclaw-win:1 is pulled from. It is never used to start a Linux desktop.
const DefaultWindowsImageSource = "ghcr.io/rapidai/maclaw-win:1"

// DefaultMacOSImageSource is the public iDroid desktop image a missing
// maclaw-macos:1 is pulled from. It is linux/arm64 and is never used to
// start a Linux or Windows desktop.
const DefaultMacOSImageSource = desktop.MacOSImageSource

// DefaultImagePullTimeout bounds one source pull. The image is ~800 MB
// compressed; slow uplinks (mainland China to ghcr.io) need the margin.
const DefaultImagePullTimeout = 30 * time.Minute

// imagePullRetryAfter keeps a failed source pull from being retried on every
// desktop request; the next attempt after it starts a fresh pull.
const imagePullRetryAfter = time.Minute

// imageContractScript is the check desktopd/remote_deploy.sh runs on a fresh
// build: the files and tools desktop_supervisor.py and desktopd rely on. A
// pulled image that fails it is never tagged as the local image. $tool expands
// inside the container. The image name is filled in here, on the host.
func imageContractScript(image string) string {
	image = strings.Map(func(r rune) rune {
		switch r {
		case '\'', '"', '`', '\\', '\n', '\r', '$', ';':
			return -1
		default:
			return r
		}
	}, strings.TrimSpace(image))
	if image == "" {
		image = DefaultImage
	}
	if image == desktop.RedroidImage {
		// redroid's entrypoint is Android init, not a shell. The contract is
		// the init binary and the adbd port the container always publishes.
		// The Linux desktop tools must not be required here.
		return `test -x /init && test -d /system && echo redroid-contract-ok`
	}
	if image == desktop.WindowsImage {
		// PocketNT is installed after start, so the image contract is the
		// overlay, entrypoint, and display tools. Linux desktop programs
		// such as chromium must not be required here.
		return `test -x /usr/local/bin/maclaw-windows-entry && ` +
			`test -f /usr/local/lib/maclaw/windows_supervisor.py && ` +
			`test -d /opt/pocketnt && test -d /var/lib/maclaw/windows/state && ` +
			`test ! -e /opt/pocketnt/pocketnt-desktop && ` +
			`for tool in python3 Xvfb x11vnc websockify mount tini xclip xdotool; do ` +
			`command -v "$tool" >/dev/null || { echo "Image is missing $tool. This is not the Windows desktop image. Change DESKTOPD_IMAGE_SOURCE and pull again. Do not tag it as ` + image + `."; exit 1; }; done && ` +
			`python3 /usr/local/lib/maclaw/windows_supervisor.py contract`
	}
	if image == desktop.MacOSImage {
		return `test -x /usr/local/bin/maclaw-macos-entry && ` +
			`test -x /usr/bin/websockify && test -f /usr/share/novnc/vnc.html && command -v python3 >/dev/null && command -v ss >/dev/null && ` +
			`test -x /opt/idroid/docker/entrypoint.sh && ` +
			`test -f /opt/idroid/docker/fetch-firmware.py && ` +
			`test -f /opt/idroid/docker/vnc_server.py && ` +
			`test -x /usr/local/bin/fwprep && test -x /usr/local/bin/ikernel && ` +
			`test -d /opt/idroid && test -d /opt/idroid-shared && test -d /var/lib/maclaw/macos/state && ` +
			`test ! -d /opt/idroid/docker/rootfs-base && ` +
			`python3 -c "import os,sys; sys.exit(0 if os.path.isdir('/opt/idroid/docker/guest-mac') else 1)"`
	}
	return `test -f /desktop_supervisor.py && test -f /usr/share/novnc/vnc.html && ` +
		`for tool in python3 Xvfb x11vnc websockify xdotool chromium startxfce4 dbus-launch import; do ` +
		`command -v "$tool" >/dev/null || { echo "Image is missing $tool. This is not a desktop image. Change DESKTOPD_IMAGE_SOURCE and pull again. Do not tag it as ` + image + `."; exit 1; }; done`
}

// ParseImageSources reads DESKTOPD_IMAGE_SOURCE:
//
//	""                         -> maclaw-gui:2, maclaw-redroid:12, and maclaw-win:1 from their defaults
//	"off" / "none" / "0"       -> no source pulls (build the image on the host)
//	"<ref>"                    -> maclaw-gui:2 from <ref>; redroid and Windows keep their defaults
//	"<local>=<ref>[,...]"      -> each local image name from its own ref
//
// A present local image, Linux or Android, is never pulled over. The Android
// pull also tags maclaw-redroid:12-<id12> before the local name. Replacing a
// present Android image (maclaw-redroid:12-prev plus that pin) is
// remote_deploy.sh with DESKTOPD_REDROID_IMAGE_REPLACE=1.
//
// A ref may pin a digest: ghcr.io/rapidai/maclaw-gui@sha256:<digest> (or
// name:tag@sha256:<digest>); docker then verifies the content it pulls.
func ParseImageSources(raw string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	switch strings.ToLower(raw) {
	case "":
		return defaultImageSources(), nil
	case "off", "none", "0", "false", "disabled":
		return nil, nil
	}
	out := map[string]string{}
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		local, ref := DefaultImage, item
		if i := strings.Index(item, "="); i >= 0 {
			local, ref = strings.TrimSpace(item[:i]), strings.TrimSpace(item[i+1:])
		}
		if !validImageRef(local) || !validImageRef(ref) {
			return nil, fmt.Errorf("%w: invalid image source %q", ErrInvalid, item)
		}
		if strings.Contains(local, "@") {
			return nil, fmt.Errorf("%w: local image %q must be a name, not a digest", ErrInvalid, local)
		}
		out[local] = ref
	}
	if len(out) == 0 {
		return nil, nil
	}
	// A Linux-only override must not drop the Android or Windows image from
	// the same inventory. An explicit entry for either still wins.
	if _, ok := out[desktop.RedroidImage]; !ok {
		out[desktop.RedroidImage] = DefaultRedroidImageSource
	}
	if _, ok := out[desktop.WindowsImage]; !ok {
		out[desktop.WindowsImage] = DefaultWindowsImageSource
	}
	if _, ok := out[desktop.MacOSImage]; !ok {
		out[desktop.MacOSImage] = DefaultMacOSImageSource
	}
	return out, nil
}

func defaultImageSources() map[string]string {
	return map[string]string{
		DefaultImage:         DefaultImageSource,
		desktop.RedroidImage: DefaultRedroidImageSource,
		desktop.WindowsImage: DefaultWindowsImageSource,
		desktop.MacOSImage:   DefaultMacOSImageSource,
	}
}

// validImageRef rejects values docker would read as flags or that could not
// be one image reference.
func validImageRef(ref string) bool {
	if ref == "" || strings.HasPrefix(ref, "-") || len(ref) > 512 {
		return false
	}
	for _, r := range ref {
		if r <= ' ' || r == 0x7f || r == '=' || r == ',' {
			return false
		}
	}
	return true
}

// ImagePullStatus is what the admin panel shows per configured source.
type ImagePullStatus struct {
	Image   string `json:"image"`
	Source  string `json:"source"`
	State   string `json:"state"` // idle | pulling | pulled | failed
	Message string `json:"message,omitempty"`
	At      string `json:"at,omitempty"`
}

type imagePull struct {
	done   chan struct{}
	err    error
	ended  time.Time
	status ImagePullStatus
}

type imagePulls struct {
	mu    sync.Mutex
	calls map[string]*imagePull
}

func (s *Service) imageSource(image string) (string, bool) {
	ref, ok := s.ImageSources[image]
	return ref, ok && ref != ""
}

func (s *Service) pullTimeout() time.Duration {
	if s.ImagePullTimeout > 0 {
		return s.ImagePullTimeout
	}
	return DefaultImagePullTimeout
}

func (s *Service) imagePresent(ctx context.Context, image string) bool {
	out, err := s.docker(ctx, "image", "inspect", "--format", "{{.Id}}", image)
	if err == nil {
		return true
	}
	if imageMissingErr(out, err) {
		return false
	}
	// The inspect itself failed (the request was cancelled or timed out,
	// docker was busy): that says nothing about the image. Ask once more on
	// a fresh, short context. On papers 2026-11-11 a cancelled request
	// context made every check say "missing", so a present image was
	// "pulled" and contract-checked 50 times in a morning.
	retry, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	out, err = s.docker(retry, "image", "inspect", "--format", "{{.Id}}", image)
	if err == nil {
		return true
	}
	return !imageMissingErr(out, err)
}

// imageMissingErr: docker said the image does not exist.
func imageMissingErr(out string, err error) bool {
	msg := strings.ToLower(out)
	if err != nil {
		msg += " " + strings.ToLower(err.Error())
	}
	return strings.Contains(msg, "no such image") || strings.Contains(msg, "no such object")
}

// installImage makes sure the requested image exists before a desktop is
// (re)created from it. An image that is present is used as is: desktopd never
// pulls over or replaces a local image. A missing image with a configured
// source is pulled from that source, checked, and tagged with the local name.
// Images without a source keep the historical plain `docker pull`.
func (s *Service) installImage(ctx context.Context, image string) error {
	if s.imagePresent(ctx, image) {
		return nil
	}
	source, ok := s.imageSource(image)
	if !ok {
		_, err := s.docker(ctx, "pull", image)
		return err
	}
	call := s.startImagePull(image, source)
	select {
	case <-call.done:
		return call.err
	case <-ctx.Done():
		// The pull keeps running in the background; the next request uses it.
		return fmt.Errorf("%w: image %s is missing and is still being pulled from %s; retry in a few minutes", ErrDocker, image, source)
	}
}

// PrefetchImages pulls every configured source whose local image is missing.
// It runs in the background at startup and never blocks the HTTP server.
func (s *Service) PrefetchImages(ctx context.Context) {
	for image, source := range s.ImageSources {
		if source == "" {
			continue
		}
		if s.imagePresent(ctx, image) {
			log.Printf("[desktopd] image %s is present; not pulling %s", image, source)
			continue
		}
		call := s.startImagePull(image, source)
		select {
		case <-call.done:
		case <-ctx.Done():
			return
		}
	}
}

// startImagePull joins the pull already running for image or starts one. A
// failure is remembered for imagePullRetryAfter so a down registry is not
// hit on every desktop request.
func (s *Service) startImagePull(image, source string) *imagePull {
	s.pulls.mu.Lock()
	defer s.pulls.mu.Unlock()
	if s.pulls.calls == nil {
		s.pulls.calls = map[string]*imagePull{}
	}
	if call := s.pulls.calls[image]; call != nil {
		select {
		case <-call.done:
			if call.err != nil && time.Since(call.ended) < imagePullRetryAfter {
				return call
			}
		default:
			return call
		}
	}
	call := &imagePull{done: make(chan struct{}), status: ImagePullStatus{
		Image: image, Source: source, State: "pulling", At: time.Now().Format(time.RFC3339),
	}}
	s.pulls.calls[image] = call
	go func() {
		err := s.pullImageFromSource(image, source)
		s.pulls.mu.Lock()
		call.err, call.ended = err, time.Now()
		call.status.At = call.ended.Format(time.RFC3339)
		if err != nil {
			call.status.State, call.status.Message = "failed", err.Error()
		} else {
			call.status.State = "pulled"
		}
		s.pulls.mu.Unlock()
		close(call.done)
	}()
	return call
}

func (s *Service) pullImageFromSource(image, source string) error {
	ctx, cancel := context.WithTimeout(context.Background(), s.pullTimeout())
	defer cancel()
	started := time.Now()
	log.Printf("[desktopd] image %s is missing; pulling %s (timeout %s)", image, source, s.pullTimeout())
	fail := func(step string, err error) error {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			step += " (timed out)"
		}
		log.Printf("[desktopd] %s for %s failed after %s: %v; build it on this host instead "+
			"(desktopd/remote_deploy.sh, or DESKTOPD_IMAGE_SOURCE=off to stop pulling)", step, image, time.Since(started).Round(time.Second), err)
		return fmt.Errorf("%w: image %s is missing and %s from %s failed: %v", ErrDocker, image, step, source, err)
	}
	if _, err := s.docker(ctx, "pull", source); err != nil {
		return fail("pull", err)
	}
	id, err := s.docker(ctx, "image", "inspect", "--format", "{{.Id}}", source)
	if err != nil || strings.TrimSpace(id) == "" {
		if err == nil {
			err = errors.New("pulled image has no id")
		}
		return fail("inspect", err)
	}
	id = strings.TrimSpace(id)
	if out, err := s.docker(ctx, "run", "--rm", "--entrypoint", "sh", id, "-c", imageContractScript(image)); err != nil {
		// The official redroid image ships no shell at all, so its contract
		// check can never even start. Build the shell thin layer of
		// image/Dockerfile.redroid over the pulled source and check that
		// instead. Only an id that passes the contract is ever tagged as the
		// local image; the bare upstream id is not.
		if image != desktop.RedroidImage {
			if strings.TrimSpace(out) != "" {
				err = fmt.Errorf("%v (%s)", err, strings.TrimSpace(out))
			}
			return fail("contract check", err)
		}
		log.Printf("[desktopd] %s has no usable shell (%v); building the shell thin layer over it", source, err)
		var scratch string
		id, scratch, err = s.buildRedroidShellLayer(ctx, source)
		if err != nil {
			return fail("shell layer build", err)
		}
		// The scratch tag is the only name the freshly built layer has, and
		// docker deletes an image whose last tag is removed. It may only go
		// once the durable names below exist, the same order
		// remote_deploy.sh uses.
		defer s.removeImageTag(ctx, scratch)
		if out, err := s.docker(ctx, "run", "--rm", "--entrypoint", "sh", id, "-c", imageContractScript(image)); err != nil {
			if strings.TrimSpace(out) != "" {
				err = fmt.Errorf("%v (%s)", err, strings.TrimSpace(out))
			}
			return fail("contract check", err)
		}
	}
	// Someone may have built or loaded the image while this pull ran. Never
	// replace a local image: the operator's copy wins.
	if s.imagePresent(ctx, image) {
		log.Printf("[desktopd] image %s appeared while pulling %s; keeping the local image", image, source)
		return nil
	}
	// Pin before the local name. A failed pin must leave the name missing so
	// the next request retries it; a name that is already present is never
	// pulled again.
	if err := s.keepImageGeneration(ctx, image, id); err != nil {
		return fail("retain", err)
	}
	if _, err := s.docker(ctx, "tag", id, image); err != nil {
		return fail("tag", err)
	}
	log.Printf("[desktopd] image %s ready from %s (%s) in %s", image, source, id, time.Since(started).Round(time.Second))
	return nil
}

// buildRedroidShellLayer builds the shell-only thin layer of
// image/Dockerfile.redroid over the pulled redroid source and returns the
// new image id plus the scratch tag that names it. The Dockerfile under the
// working directory is used when present; otherwise the embedded copy is
// written to a temp dir, so a host that only carries the desktopd binary can
// still finish the prefetch. A build failure never touches any existing
// image.
//
// The scratch tag is returned instead of being dropped here: it is the only
// name the new image has, and docker deletes an image whose last tag is
// removed. The caller applies the durable names first and drops the scratch
// tag afterwards.
func (s *Service) buildRedroidShellLayer(ctx context.Context, source string) (string, string, error) {
	dir, err := os.MkdirTemp("", "maclaw-redroid-build")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(dir)
	dockerfile := filepath.Join("image", "Dockerfile.redroid")
	if _, err := os.Stat(dockerfile); err != nil {
		dockerfile = filepath.Join(dir, "Dockerfile.redroid")
		if err := os.WriteFile(dockerfile, redroidShellDockerfile, 0o644); err != nil {
			return "", "", err
		}
	}
	tag := fmt.Sprintf("maclaw-redroid-build:%d", os.Getpid())
	if out, err := s.docker(ctx, "build", "-f", dockerfile,
		"--build-arg", "REDROID_SOURCE="+source,
		"-t", tag, dir); err != nil {
		if strings.TrimSpace(out) != "" {
			err = fmt.Errorf("%v (%s)", err, lastLines(out, 5))
		}
		return "", "", err
	}
	id, err := s.docker(ctx, "image", "inspect", "--format", "{{.Id}}", tag)
	if err != nil || strings.TrimSpace(id) == "" {
		if err == nil {
			err = errors.New("built image has no id")
		}
		// A build without a usable id leaves the scratch tag behind.
		// Dropping it now removes the half-built image with it.
		s.removeImageTag(ctx, tag)
		return "", "", err
	}
	return strings.TrimSpace(id), tag, nil
}

// removeImageTag drops one scratch tag. Docker deletes an image when its
// last tag is removed, so this may only run once a durable name of the image
// exists. A failed removal is logged and never fails the inventory.
func (s *Service) removeImageTag(ctx context.Context, tag string) {
	if strings.TrimSpace(tag) == "" {
		return
	}
	if _, err := s.docker(ctx, "rmi", tag); err != nil {
		log.Printf("[desktopd] removing temporary build tag %s failed: %v", tag, err)
	}
}

// lastLines returns the last n non-empty lines of build output, so a build
// failure message stays readable in the log without the full layer trace.
func lastLines(out string, n int) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	kept := lines[:0]
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			kept = append(kept, strings.TrimSpace(line))
		}
	}
	if len(kept) > n {
		kept = kept[len(kept)-n:]
	}
	return strings.Join(kept, " | ")
}

// keepImageGeneration pins the pulled Android id as maclaw-redroid:12-<id>
// before the local name is tagged. A present local image is never pulled
// over, same as maclaw-gui:2, so this path only runs when the name is
// missing and does not move an old name aside. Replacing an existing
// Android image, and keeping the old one as maclaw-redroid:12-prev plus
// its digest pin, is remote_deploy.sh. Linux pins stay in the image
// workflow.
func (s *Service) keepImageGeneration(ctx context.Context, image, id string) error {
	pin := imageGenerationTag(image, id)
	if pin == "" {
		return nil
	}
	if _, err := s.docker(ctx, "tag", id, pin); err != nil {
		return err
	}
	log.Printf("[desktopd] retained %s as %s", image, pin)
	return nil
}

// imageGenerationTag is the retained pin for one pulled image id. Only the
// Android image is pinned here; Linux pins are published by the image
// workflow and must not gain a second local tag from a desktop request.
func imageGenerationTag(image, id string) string {
	if image != desktop.RedroidImage {
		return ""
	}
	id = strings.TrimPrefix(strings.TrimSpace(id), "sha256:")
	if len(id) < 12 {
		return ""
	}
	return desktop.RedroidImage + "-" + id[:12]
}

// ImagePullStatuses reports each configured source for the admin panel.
func (s *Service) ImagePullStatuses() []ImagePullStatus {
	s.pulls.mu.Lock()
	defer s.pulls.mu.Unlock()
	out := make([]ImagePullStatus, 0, len(s.ImageSources))
	for image, source := range s.ImageSources {
		status := ImagePullStatus{Image: image, Source: source, State: "idle"}
		if call := s.pulls.calls[image]; call != nil {
			status = call.status
		}
		out = append(out, status)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Image < out[j].Image })
	return out
}
