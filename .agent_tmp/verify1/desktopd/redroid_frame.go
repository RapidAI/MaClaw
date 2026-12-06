package desktopd

import (
	"context"
	"log"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

const (
	// redroidFrameActiveGap is the rest before one background refresh of
	// a screen that is changing. It is zero: the device is photographed as
	// fast as a screencap allows, which is what the viewer polls for. An
	// operator who needs the device to keep a core can put a rest back
	// with DESKTOPD_FRAME_GAP_MS.
	redroidFrameActiveGap = 0

	// redroidFrameRefreshGap is the first rung of the still-screen ladder.
	// A capture of a phone costs about a quarter of a second (measured on
	// the production phone bot), so a screen that stopped changing is
	// photographed less often: the pixels are the same, so the extra
	// captures only cost the device and the host.
	redroidFrameRefreshGap = 250 * time.Millisecond

	// redroidFrameMaxRefreshGap is the rest for a screen that stopped
	// changing. A still phone does not need to be photographed as often:
	// the pixels are the same, so the extra captures only cost the
	// device and the host.
	redroidFrameMaxRefreshGap = 1 * time.Second

	// redroidFrameFreshWindow is how old a cached picture may be before
	// the background refresh hurries to replace it. It is NOT a limit the
	// viewer waits for: a poll is never made to wait for a capture.
	//
	// The value covers one rest (up to redroidFrameMaxRefreshGap) plus one
	// capture (about a quarter of a second on an idle phone, more on a
	// loaded host). A shorter window would make every picture look overdue: the
	// refresh would never rest, and the picture would still be older than
	// the window when the next poll arrived.
	redroidFrameFreshWindow = 3 * time.Second

	// redroidFrameStaleAfter is the backstop of the age check: how old a
	// picture may be before the viewer is told the screen stopped
	// refreshing. It is deliberately generous. A screencap of a busy
	// device costs more than a second, so the picture in hand is already
	// seconds old while the refresh is still running; only a refresh
	// that stopped altogether is that old. A failed capture is the real
	// signal and is reported at once.
	redroidFrameStaleAfter = 15 * time.Second
)

var (
	// redroidCaptureTimeout bounds one background screencap. A hung adb
	// must not hold the device lock, and the viewer with it, for the
	// whole request. It is a var so a test can shrink it.
	redroidCaptureTimeout = 8 * time.Second

	// redroidInteractiveCaptureTimeout bounds one screencap that a person
	// or the bot's own work waits for. It is generous: a loaded host
	// needs seconds for a screencap, and a Computer Use shot must not be
	// cut short.
	redroidInteractiveCaptureTimeout = 30 * time.Second
)

// redroidFrameRefreshAllowed says whether a poll may start a background
// capture. It is off in a test binary: a capture that outlives its test
// calls a stub the test no longer owns, and a stub that calls t.Fatal from
// a finished test takes the whole package down. The repo's rule for
// background side effects applies here too. A test that wants the
// production path turns it on and waits for the capture.
var redroidFrameRefreshAllowed = !testing.Testing()

// redroidFrame is one picture of a redroid display.
type redroidFrame struct {
	// jpeg is the picture the viewer gets. The screencap is a PNG and
	// the PNG of an animating phone screen is much bigger than the same
	// picture in JPEG (measured on the production phone: an 878 KB PNG
	// against a 163 KB JPEG). This route crosses the internet to the
	// viewer, so the smaller picture arrives sooner. The encode runs
	// inside the capture, so it is paid once per capture and never per
	// poll.
	jpeg []byte
	// quality is the JPEG quality of the picture in hand. A viewer that
	// asks for another quality gets another picture, so the cache does
	// not answer one viewer with the bytes of another.
	quality int
	at      time.Time
	// port is the adb port the picture was taken from. A capture that
	// was already running when the device changed must not publish its
	// picture for the new device.
	port int
	// digest is the hash of the captured screen. The PNG of an unchanged
	// screen is byte-identical, so the digest notices a change without
	// encoding the picture again.
	digest string
	// token identifies the bytes the viewer holds. The viewer sends it
	// back, so an unchanged screen is not sent twice.
	token string
	// err is the last capture failure. The picture stays, but the viewer
	// is told the screen is not refreshing.
	err error
	// capture is how long the last capture took.
	capture time.Duration
	// stable counts the captures in a row that showed the same screen.
	// It backs the refresh off for a still picture.
	stable int
	// failures counts the captures in a row that failed. A device that is
	// gone is tried less often than one that is merely slow.
	failures int
}

// redroidFrameStore holds the newest picture of one redroid display.
//
// The viewer polls faster than the device can be photographed, so the frame
// route serves this cached picture and refreshes it behind the request. A
// poll therefore costs a JSON read instead of a screencap, and a device
// that answers slowly no longer stalls the picture.
type redroidFrameStore struct {
	mu sync.Mutex
	// frame is the newest picture. jpeg is empty until the first capture
	// succeeded.
	frame redroidFrame
	// refreshing is true while a background capture is running. Only one
	// capture of a device runs at a time.
	refreshing bool
	// port is the adb port the picture was taken from. A container that
	// came back on another port starts a new picture.
	port int
	// lastFailure is the last capture error that was logged. The same
	// failure is not logged again.
	lastFailure string
}

// redroidFrameStoreFor returns the store of one bot's redroid display. A
// device that moved to another adb port starts over: the old picture
// belongs to a container that is gone.
func (s *Service) redroidFrameStoreFor(key string, adbPort int) *redroidFrameStore {
	if s == nil {
		return nil
	}
	s.redroidFrameMu.Lock()
	defer s.redroidFrameMu.Unlock()
	if s.redroidFrames == nil {
		s.redroidFrames = map[string]*redroidFrameStore{}
	}
	store := s.redroidFrames[key]
	if store == nil {
		store = &redroidFrameStore{}
		s.redroidFrames[key] = store
	}
	store.mu.Lock()
	if store.port != 0 && store.port != adbPort {
		// Another device now owns this bot. The old picture is not this
		// screen any more.
		store.frame = redroidFrame{}
		store.lastFailure = ""
	}
	store.port = adbPort
	store.mu.Unlock()
	return store
}

// snapshot returns the cached picture.
func (st *redroidFrameStore) snapshot() redroidFrame {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.frame
}

// unchanged reports whether the captured screen is the one already in hand.
// The picture is then not encoded again: the bytes the viewer holds are
// still the right ones.
func (st *redroidFrameStore) unchanged(digest string, quality int) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.frame.jpeg) > 0 && digest != "" &&
		st.frame.digest == digest && st.frame.quality == quality
}

// publish records the outcome of one capture. A failed capture keeps the
// last picture but records the failure, so the viewer is told the screen
// stopped refreshing instead of being handed an old picture as if it were
// live. A capture that shows the same screen keeps the bytes the viewer
// already has and only moves the clock.
func (st *redroidFrameStore) publish(frame redroidFrame) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if frame.port != 0 && st.port != 0 && frame.port != st.port {
		// The picture belongs to a device that is gone. The store now
		// answers for another one.
		return
	}
	if frame.err != nil {
		st.frame.err = frame.err
		st.frame.capture = frame.capture
		st.frame.failures++
		return
	}
	if st.frame.jpeg != nil && frame.digest != "" &&
		st.frame.digest == frame.digest && st.frame.quality == frame.quality {
		st.frame.at = frame.at
		st.frame.err = nil
		st.frame.capture = frame.capture
		st.frame.stable++
		return
	}
	st.frame = frame
	st.frame.stable = 0
	st.frame.failures = 0
	st.lastFailure = ""
}

// startRefresh begins one background capture. A capture that is already
// running is not joined: the viewer gets the picture it has.
func (st *redroidFrameStore) startRefresh() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.refreshing {
		return false
	}
	st.refreshing = true
	return true
}

func (st *redroidFrameStore) endRefresh() {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.refreshing = false
}

// isRefreshing reports whether a capture of this device is running.
func (st *redroidFrameStore) isRefreshing() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.refreshing
}

// stableCount is how many captures in a row showed the same screen.
func (st *redroidFrameStore) stableCount() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.frame.stable
}

// failureCount is how many captures in a row failed.
func (st *redroidFrameStore) failureCount() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.frame.failures
}

// markActive forgets the still-screen backoff. A person touched the
// device, so the next picture is wanted right away.
func (st *redroidFrameStore) markActive() {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.frame.stable = 0
}

// noteFailure logs a capture failure once per failure run. The picture
// itself is never logged.
func (st *redroidFrameStore) noteFailure(serial string, err error) {
	if err == nil {
		return
	}
	st.mu.Lock()
	text := err.Error()
	if text == st.lastFailure {
		st.mu.Unlock()
		return
	}
	st.lastFailure = text
	st.mu.Unlock()
	log.Printf("[desktopd] redroid frame %s: %v", serial, err)
}

// redroidViewerFrame is the picture of one redroid display for the
// 电脑-tab viewer.
//
// The first poll of an unwatched device waits for a capture, because there
// is no picture to serve. Every later poll is answered from the cache at
// once and asks the device for the next picture in the background, so the
// viewer never waits for a screencap that costs more than the poll
// interval.
func (s *Service) redroidViewerFrame(ctx context.Context, spec Spec, view redroidDisplay, quality int) (redroidFrame, error) {
	key := redroidDisplayKey(spec.TenantID, desktop.BotDesktopUser(spec.UserID, spec.BotID))
	store := s.redroidFrameStoreFor(key, view.ADBPort)
	if store == nil {
		return s.captureRedroidViewerFrame(ctx, nil, view, false, quality)
	}
	frame := store.snapshot()
	switch {
	case len(frame.jpeg) == 0:
		// Nothing has been photographed yet. The viewer waits for the
		// first picture once.
		fresh, err := s.captureRedroidViewerFrame(ctx, store, view, false, quality)
		if err != nil {
			return redroidFrame{}, err
		}
		store.publish(fresh)
		return store.snapshot(), nil
	case store.isRefreshing():
		// A capture is already running. Serve the picture in hand; the
		// running capture brings the next one.
		return frame, nil
	default:
		// The picture in hand is served as it is. The next capture runs
		// behind this request, so the viewer never waits for the device.
		//
		// An old picture is not captured here either. A capture costs
		// more than the poll interval, so waiting for one would make the
		// next poll wait too: the picture is older still when it
		// arrives, and the slow path keeps itself alive. The background
		// refresh hurries instead, and a failed capture stays in the
		// frame so the viewer is told the screen stopped refreshing.
		if redroidFrameRefreshAllowed && store.startRefresh() {
			go s.refreshRedroidViewerFrame(store, view, quality)
		}
		return frame, nil
	}
}

// refreshRedroidViewerFrame is the background capture behind one poll. It
// runs the device's screencap at a lower priority than a person or a
// Computer Use shot, and it only runs while somebody is polling.
func (s *Service) refreshRedroidViewerFrame(store *redroidFrameStore, view redroidDisplay, quality int) {
	defer store.endRefresh()
	ctx, cancel := context.WithTimeout(context.Background(), redroidCaptureTimeout)
	defer cancel()
	// Rest before the capture: the viewer polls several times a second
	// and the device must not be photographed for every one of them. A
	// screen that stopped changing is photographed even less often, and a
	// device that failed is tried less often still.
	//
	// A picture that is already older than a viewer accepts is captured
	// right away: resting on top of it would only make it older.
	current := store.snapshot()
	active := s.redroidFrameActiveGap()
	delay := redroidFrameRefreshGapFor(active, store.stableCount())
	if failed := redroidFrameRefreshGapFor(active, store.failureCount()); failed > delay {
		delay = failed
	}
	if current.err == nil && time.Since(current.at) >= redroidFrameFreshWindow {
		delay = 0
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(delay):
	}
	frame, err := s.captureRedroidViewerFrame(ctx, store, view, true, quality)
	if err != nil {
		store.noteFailure(view.Serial, err)
		store.publish(redroidFrame{err: err, port: view.ADBPort})
		return
	}
	store.publish(frame)
}

// redroidFrameRefreshGapFor is the rest before the next background capture.
// A screen that keeps changing is photographed as fast as the device can
// be photographed; a still one backs off along the ladder, because
// photographing the same pixels again only costs the device.
func redroidFrameRefreshGapFor(active time.Duration, stable int) time.Duration {
	if stable <= 0 {
		return active
	}
	gap := redroidFrameRefreshGap
	for i := 1; i < stable; i++ {
		gap *= 2
		if gap >= redroidFrameMaxRefreshGap {
			return redroidFrameMaxRefreshGap
		}
	}
	return gap
}

// redroidFrameActiveGap is the rest between two captures of a screen that
// is changing. The operator's setting wins when it is set.
func (s *Service) redroidFrameActiveGap() time.Duration {
	if s != nil && s.RedroidFrameGap > 0 {
		return s.RedroidFrameGap
	}
	return redroidFrameActiveGap
}

// RedroidFrameGapFromEnv reads DESKTOPD_FRAME_GAP_MS: the rest between two
// captures of a screen that is changing, in milliseconds. Empty or zero is
// the fastest cadence; a positive value keeps a rest, which trades the
// frame rate for the device's CPU.
func RedroidFrameGapFromEnv(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	ms, err := strconv.Atoi(raw)
	if err != nil || ms < 0 {
		return 0
	}
	return time.Duration(ms) * time.Millisecond
}

// captureRedroidViewerFrame takes one picture of a device and encodes it
// for the viewer. A screen that did not change keeps the picture the
// viewer already has: the capture is compared first, so a still screen is
// not encoded again.
func (s *Service) captureRedroidViewerFrame(ctx context.Context, store *redroidFrameStore, view redroidDisplay, background bool, quality int) (redroidFrame, error) {
	started := time.Now()
	png, err := s.captureRedroidScreenAs(ctx, view.ADBPort, background)
	if err != nil {
		return redroidFrame{err: err, port: view.ADBPort, capture: time.Since(started)}, err
	}
	// captured is how long the device took to be photographed. The
	// encode below is not part of it: the viewer reads the capture time
	// as the device's cost.
	captured := time.Since(started)
	digest := redroidFrameHash(png)
	at := time.Now()
	if store != nil && store.unchanged(digest, quality) {
		// The screen did not change. The bytes the viewer holds are
		// still the right ones, so nothing is encoded and nothing is
		// sent.
		return redroidFrame{
			digest:  digest,
			quality: quality,
			at:      at,
			port:    view.ADBPort,
			capture: captured,
		}, nil
	}
	// The viewer gets a JPEG of the capture. The PNG of an animating
	// phone screen is much bigger than the same picture in JPEG
	// (measured on the production phone: an 878 KB PNG against a 163 KB
	// JPEG), and this route crosses the internet to the viewer: the
	// smaller picture arrives sooner, so the viewer shows a fresher
	// screen. The encode runs here, inside the capture, so it is paid
	// once per capture and never per poll.
	encoded, err := redroidViewerJPEG(png, quality)
	if err != nil {
		return redroidFrame{err: err, port: view.ADBPort, capture: captured}, err
	}
	return redroidFrame{
		jpeg:    encoded,
		quality: quality,
		at:      at,
		port:    view.ADBPort,
		digest:  digest,
		token:   redroidFrameHash(encoded),
		capture: captured,
	}, nil
}

// redroidFrameHash is the identity of some bytes. The token of a picture
// and the digest of a screen both only have to notice that the bytes
// changed, so a cheap checksum is enough.
func redroidFrameHash(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	// FNV-1a.
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	hash := uint64(offset64)
	for _, b := range data {
		hash ^= uint64(b)
		hash *= prime64
	}
	return strconv.FormatUint(hash, 16)
}

// redroidFrameState is what the viewer is told about the picture: live
// when the device answered recently, stale when the screen stopped
// refreshing. A stale picture is still delivered: the viewer keeps the
// last thing it saw and says so.
func redroidFrameState(frame redroidFrame) string {
	if len(frame.jpeg) == 0 {
		return "unavailable"
	}
	if frame.err != nil {
		// The last capture failed. The picture in hand is the last thing
		// the device showed, and it is not live.
		return "stale"
	}
	if time.Since(frame.at) > redroidFrameStaleAfter {
		// The refresh stopped without failing: nothing new for a long
		// time.
		return "stale"
	}
	return "live"
}
