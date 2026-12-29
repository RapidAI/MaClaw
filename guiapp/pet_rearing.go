package guiapp

import (
	"database/sql"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/guiapp/petpack"
	_ "modernc.org/sqlite"
)

const (
	petRearingDBFile          = "pet-rearing.db"
	petRearingPersistInterval = 5 * time.Minute
)

// petRearingState counts wall time while one pack is the live pet and applies
// the highest stage that time has reached. The user's saved size is not rewritten.
type petRearingState struct {
	mu               sync.Mutex
	db               *sql.DB
	dbPath           string
	pack             string
	loaded           int64
	announced        string
	savedValid       bool
	savedPack        string
	savedLoaded      int64
	savedAnnounced   string
	lastSavedAt      time.Time
	userSize         int
	running          bool
	observed         bool
	last             time.Time
	loopOn           bool
	stop             chan struct{}
	needsDutyHydrate bool
	planSeq          uint64
	// deliverMu serializes window applies. Never take it while holding mu,
	// and never call deliver while the floating-assistant lock is held:
	// the apply takes that lock, then the window lock. delivered* is read
	// only under deliverMu. Recording the look before the apply returns is
	// what stops an older plan from restoring a stale size afterwards.
	deliverMu           sync.Mutex
	deliveredSeq        uint64
	deliveredVariant    string
	deliveredSize       int
	deliveredAdornments []string
}

// rearedWindowSize is the window for this pack's current stage. Creating at
// the saved user size and resizing afterwards flashes the smaller pet.
func rearedWindowSize(app *App, pack string, userSize int) int {
	scale := 1.0
	if app != nil {
		pack = strings.TrimSpace(pack)
		if pack == "" {
			pack = petpack.DefaultPackID
		}
		_, scale = app.petRearingLook(pack)
	}
	return rearingWindowSize(userSize, scale)
}

func rearingWindowSize(userSize int, scale float64) int {
	if userSize <= 0 {
		userSize = defaultPetSize
	}
	if userSize < minPetSize {
		userSize = minPetSize
	}
	if userSize > maxPetSize {
		userSize = maxPetSize
	}
	if scale <= 0 {
		scale = 1
	}
	size := int(math.Round(float64(userSize) * scale))
	if size < minPetSize {
		size = minPetSize
	}
	if size > maxPetSize {
		size = maxPetSize
	}
	return size + 16
}

func petAppearanceVariant(userVariant, rearingVariant string) string {
	if strings.TrimSpace(rearingVariant) != "" {
		return petpack.ResolveVariantForRuntime(rearingVariant)
	}
	return petpack.ResolveVariantForRuntime(userVariant)
}

type rearingWindow struct {
	variant      string
	windowSize   int
	cue          string
	stageID      string
	adornments   []string
	refreshBuddy bool
	// seq is the plan order. Zero was not planned and must not move the
	// delivered high-water mark.
	seq uint64
}

func (a *App) syncPetRearing(packID string, visible bool, userSize int) {
	a.syncPetRearingAt(packID, visible, userSize, time.Now())
}

func (a *App) syncPetRearingAt(packID string, visible bool, userSize int, now time.Time) {
	cmd, live, _ := a.stagePetRearingAt(packID, visible, userSize, now)
	if !live {
		return
	}
	a.deliverPetRearing(cmd)
	a.hydratePetDutyFromRuntimeIfNeeded()
}

// stagePetRearingAt commits the live pack, opens the click gate, and plans
// the window. The plan is the one-shot stage cue: the caller has to deliver
// the returned command. Show and Refresh must use openPetRearingSessionAt
// instead, because they plan again from the deferred sync.
func (a *App) stagePetRearingAt(packID string, visible bool, userSize int, now time.Time) (cmd rearingWindow, live bool, fresh bool) {
	return a.stagePetRearing(packID, visible, userSize, now, true)
}

// openPetRearingSessionAt starts the visible-pet clock and the click gate
// without planning. A plan here would announce a crossing and then throw
// that cue away when the deferred sync plans again.
func (a *App) openPetRearingSessionAt(packID string, visible bool, userSize int, now time.Time) (live bool, fresh bool) {
	_, live, fresh = a.stagePetRearing(packID, visible, userSize, now, false)
	return live, fresh
}

func (a *App) stagePetRearing(packID string, visible bool, userSize int, now time.Time, plan bool) (cmd rearingWindow, live bool, fresh bool) {
	if a == nil {
		return rearingWindow{}, false, false
	}
	a.petRearing.mu.Lock()
	wasRunning := a.petRearing.running
	nextPack := strings.TrimSpace(packID)
	hiding := !visible || nextPack == ""
	switching := !hiding && wasRunning && a.petRearing.pack != "" && a.petRearing.pack != nextPack
	if hiding || switching {
		// The open burst belongs to this pet session. Retire it before the
		// pack or the visibility bit changes, so the timer cannot credit the
		// next pet or open the main window after this one is gone.
		a.retirePetClickBurst()
	}
	if !hiding {
		// The window can already be on screen (a skin change) or is about to
		// be created visible. Open the gate before flush and plan, both of
		// which take the database. apply waits on this mutex, so a click
		// recorded now credits the pack committed below. Process exit keeps
		// the gate shut.
		a.allowDesktopPetClick()
	}
	a.flushPetRearingLocked(now)
	if hiding {
		// The clock stops while this pack is not the live pet. Leaving last
		// at the hide time made the next show count up to a minute of the gap.
		a.petRearing.running = false
		a.petRearing.last = time.Time{}
		a.petRearing.needsDutyHydrate = false
		a.closePetRearingDBLocked()
		a.petRearing.mu.Unlock()
		return rearingWindow{}, false, false
	}
	packID = nextPack
	if a.petRearing.pack != packID {
		a.petRearing.pack = packID
		a.petRearing.loaded, a.petRearing.announced = a.loadPetRearingLocked(packID)
		a.petRearing.observed = false
		a.petRearing.last = now
	}
	a.petRearing.userSize = userSize
	a.petRearing.running = true
	if !wasRunning || a.petRearing.last.IsZero() {
		a.petRearing.last = now
		fresh = !wasRunning
	}
	if !wasRunning {
		a.petRearing.needsDutyHydrate = true
	}
	if plan {
		cmd = a.planPetRearingLocked()
	}
	a.ensurePetRearingLoopLocked()
	a.petRearing.mu.Unlock()
	return cmd, true, fresh
}

// rebasePetRearingClock forgets time that passed before the pet could be
// seen. The session starts early so a click during window creation still has
// a pack; that gap is not time on screen.
func (a *App) rebasePetRearingClock(now time.Time) {
	if a == nil {
		return
	}
	a.petRearing.mu.Lock()
	if a.petRearing.running {
		a.petRearing.last = now
	}
	a.petRearing.mu.Unlock()
}

func (a *App) hydratePetDutyFromRuntimeIfNeeded() {
	if a == nil {
		return
	}
	a.petRearing.mu.Lock()
	need := a.petRearing.needsDutyHydrate
	if need {
		a.petRearing.needsDutyHydrate = false
	}
	a.petRearing.mu.Unlock()
	if need {
		a.hydratePetDutyFromRuntime()
	}
}

// flushPetRearingForExit writes the open interval before the process is
// killed. The 30s loop would otherwise leave that tail only in memory.
func (a *App) flushPetRearingForExit() {
	if a == nil {
		return
	}
	a.flushPetRearingForExitAt(time.Now())
}

func (a *App) flushPetRearingForExitAt(now time.Time) {
	if a == nil {
		return
	}
	a.petRearing.mu.Lock()
	a.flushPetRearingLocked(now)
	a.closePetRearingDBLocked()
	a.petRearing.mu.Unlock()
}

func (a *App) advancePetRearingClockLocked(now time.Time) bool {
	if !a.petRearing.running || a.petRearing.pack == "" || a.petRearing.last.IsZero() {
		return false
	}
	dt := now.Sub(a.petRearing.last)
	if dt < 0 {
		dt = 0
	}
	if dt > time.Minute {
		dt = time.Minute
	}
	a.petRearing.loaded += dt.Milliseconds()
	a.petRearing.last = now
	return true
}

func (a *App) flushPetRearingLocked(now time.Time) {
	if !a.advancePetRearingClockLocked(now) {
		return
	}
	a.savePetRearingLocked()
}

func (a *App) planPetRearingLocked() rearingWindow {
	stageID := ""
	variant := ""
	scale := 1.0
	cue := ""
	var adornments []string
	reg := petpack.EnsureGlobal()
	if reg != nil {
		if manifest, ok := reg.Get(a.petRearing.pack); ok && manifest != nil {
			adornments = petpack.ActiveAdornmentSlots(manifest, a.petRearing.loaded)
			if stage, found := petpack.ActiveRearingStage(manifest.Rearing.Stages, a.petRearing.loaded); found {
				stageID = stage.ID
				variant = stage.Variant
				scale = petpack.StageScale(&stage)
				cue = stage.Cue
			}
		}
	}
	// The first observation only records the stage. Startup already sends the
	// reel for that stage. A later crossing resends it once.
	changed := stageID != a.petRearing.announced
	play := ""
	if changed && a.petRearing.observed && !a.petDutyCueRecent() {
		play = cue
	}
	refresh := changed && a.petRearing.observed
	a.petRearing.announced = stageID
	a.petRearing.observed = true
	if changed && stageID != "" {
		a.unlockPetMilestoneLocked(a.petRearing.pack, "rearing_"+stageID, 1, time.Now())
	}
	if changed || !a.petRearing.savedValid || a.petRearing.savedPack != a.petRearing.pack {
		a.savePetRearingLocked()
	}
	a.petRearing.planSeq++
	return rearingWindow{
		variant:      variant,
		windowSize:   rearingWindowSize(a.petRearing.userSize, scale),
		cue:          play,
		stageID:      stageID,
		adornments:   adornments,
		refreshBuddy: refresh,
		seq:          a.petRearing.planSeq,
	}
}

func sameAdornmentSlots(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (a *App) deliverPetRearing(cmd rearingWindow) {
	if a == nil {
		return
	}
	a.petRearing.deliverMu.Lock()
	unchanged := a.petRearing.deliveredSeq > 0 &&
		cmd.cue == "" &&
		!cmd.refreshBuddy &&
		cmd.variant == a.petRearing.deliveredVariant &&
		cmd.windowSize == a.petRearing.deliveredSize &&
		sameAdornmentSlots(cmd.adornments, a.petRearing.deliveredAdornments)
	cmd = a.adoptPetRearingDeliveryLocked(cmd)
	if unchanged {
		a.petRearing.deliverMu.Unlock()
		return
	}
	a.pushPetRearing(cmd)
	refresh := cmd.refreshBuddy
	stageID := cmd.stageID
	a.petRearing.deliverMu.Unlock()
	if refresh {
		go a.refreshBuddyPetFromRearing(stageID)
	}
}

// adoptPetRearingDeliveryLocked keeps the newest stage look when an older
// plan arrives late. The late plan still plays its cue: that one-shot is
// what announces the crossing, and dropping the whole command would skip it.
// Caller holds deliverMu.
func (a *App) adoptPetRearingDeliveryLocked(cmd rearingWindow) rearingWindow {
	if cmd.seq > 0 && cmd.seq < a.petRearing.deliveredSeq {
		cmd.variant = a.petRearing.deliveredVariant
		cmd.windowSize = a.petRearing.deliveredSize
		cmd.adornments = append([]string(nil), a.petRearing.deliveredAdornments...)
		return cmd
	}
	if cmd.seq > a.petRearing.deliveredSeq {
		a.petRearing.deliveredSeq = cmd.seq
		a.petRearing.deliveredVariant = cmd.variant
		a.petRearing.deliveredSize = cmd.windowSize
		a.petRearing.deliveredAdornments = append([]string(nil), cmd.adornments...)
	}
	return cmd
}

func (a *App) pushPetRearing(cmd rearingWindow) {
	fa := a.existingFloatingAssistant()
	if fa == nil {
		return
	}
	fa.applyRearing(cmd)
}

func (a *App) ensurePetRearingLoopLocked() {
	if a.petRearing.loopOn || testing.Testing() {
		return
	}
	a.petRearing.loopOn = true
	stop := make(chan struct{})
	a.petRearing.stop = stop
	go a.petRearingLoop(stop)
}

func (a *App) petRearingLoop(stop <-chan struct{}) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case now := <-ticker.C:
			a.petRearing.mu.Lock()
			if !a.petRearing.running {
				a.petRearing.mu.Unlock()
				continue
			}
			a.advancePetRearingClockLocked(now)
			cmd := a.planPetRearingLocked()
			// Coalesce steady-state wall-time flushes to every 5 minutes;
			// stage crossings, pack switches, hides, and exit still flush immediately.
			if a.petRearing.lastSavedAt.IsZero() || now.Sub(a.petRearing.lastSavedAt) >= petRearingPersistInterval {
				a.savePetRearingLocked()
			}
			a.petRearing.mu.Unlock()
			a.deliverPetRearing(cmd)
		}
	}
}

// petRearingLook is the variant and scale the buddy bakes into its frames.
// A running pet uses the in-memory counter. Otherwise the saved loaded time
// is read and the database is closed again when this call opened it.
func (a *App) petRearingLook(packID string) (string, float64) {
	if a == nil {
		return "", 1
	}
	return petRearingLookFor(packID, a.petRearingLoadedMS(packID))
}

func (a *App) petRearingLoadedMS(packID string) int64 {
	if a == nil {
		return 0
	}
	packID = strings.TrimSpace(packID)
	if packID == "" {
		return 0
	}
	a.petRearing.mu.Lock()
	defer a.petRearing.mu.Unlock()
	if a.petRearing.running && a.petRearing.pack == packID {
		return a.petRearing.loaded
	}
	opened := a.petRearing.db == nil
	loaded, _ := a.loadPetRearingLocked(packID)
	if opened {
		a.closePetRearingDBLocked()
	}
	return loaded
}

func petRearingLookFor(packID string, loaded int64) (string, float64) {
	reg := petpack.EnsureGlobal()
	if reg == nil {
		return "", 1
	}
	manifest, ok := reg.Get(packID)
	if !ok || manifest == nil {
		return "", 1
	}
	stage, found := petpack.ActiveRearingStage(manifest.Rearing.Stages, loaded)
	if !found {
		return "", 1
	}
	return stage.Variant, petpack.StageScale(&stage)
}

// petRearingAdornmentSlots is the prop set baked into the buddy reel.
// No stage, or a stage that lists nothing, wears nothing.
func (a *App) petRearingAdornmentSlots(packID string) []string {
	if a == nil {
		return nil
	}
	return petRearingAdornmentSlotsFor(packID, a.petRearingLoadedMS(packID))
}

// copyPetRearingAdornmentSlots is the prop list for the first paint. Create
// draws that frame before the deferred rearing apply, so the saved slots
// have to be copied up front or the props pop in afterwards.
func (a *App) copyPetRearingAdornmentSlots(packID string) []string {
	if a == nil {
		return nil
	}
	return append([]string(nil), a.petRearingAdornmentSlots(packID)...)
}

func petRearingAdornmentSlotsFor(packID string, loaded int64) []string {
	reg := petpack.EnsureGlobal()
	if reg == nil {
		return nil
	}
	manifest, ok := reg.Get(strings.TrimSpace(packID))
	if !ok || manifest == nil {
		return nil
	}
	return petpack.ActiveAdornmentSlots(manifest, loaded)
}

func (a *App) refreshBuddyPetFromRearing(stageID string) {
	if a == nil {
		return
	}
	a.buddyMu.Lock()
	runner := a.buddyRunner
	a.buddyMu.Unlock()
	if runner == nil {
		return
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		logBuddyf("[buddy] pet rearing refresh skipped: %v", err)
		return
	}
	logBuddyf("[buddy] pet rearing stage %q; resending frames", stageID)
	a.refreshBuddyPetForConfig(cfg)
}

func (a *App) openPetRearingDBLocked() {
	if a == nil || a.petRearing.db != nil {
		return
	}
	// A test that never set a home would otherwise create the real profile db.
	if testing.Testing() && strings.TrimSpace(a.testHomeDir) == "" {
		return
	}
	dir := strings.TrimSpace(a.GetDataDir())
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("[pet-rearing] mkdir: %v", err)
		return
	}
	path := filepath.Join(dir, petRearingDBFile)
	// modernc.org/sqlite ignores the mattn-style _journal_mode/_busy_timeout
	// params — they must ride _pragma.
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		log.Printf("[pet-rearing] open: %v", err)
		return
	}
	db.SetMaxOpenConns(1)
	if testing.Testing() {
		db.SetMaxIdleConns(0)
	} else {
		db.SetMaxIdleConns(1)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS pet_rearing (
		pack_id TEXT PRIMARY KEY,
		loaded_ms INTEGER NOT NULL,
		announced TEXT NOT NULL DEFAULT '',
		updated_unix INTEGER NOT NULL
	)`); err != nil {
		log.Printf("[pet-rearing] schema: %v", err)
		_ = db.Close()
		return
	}
	if err := ensurePetNurtureSchema(db); err != nil {
		log.Printf("[pet-nurture] schema: %v", err)
		_ = db.Close()
		return
	}
	a.petRearing.db = db
	a.petRearing.dbPath = path
}

func (a *App) closePetRearingDBLocked() {
	if a.petRearing.db == nil {
		return
	}
	_ = a.petRearing.db.Close()
	a.petRearing.db = nil
}

func (a *App) loadPetRearingLocked(packID string) (int64, string) {
	a.openPetRearingDBLocked()
	if a.petRearing.db == nil {
		return 0, ""
	}
	var loaded int64
	var announced string
	err := a.petRearing.db.QueryRow(`SELECT loaded_ms, announced FROM pet_rearing WHERE pack_id = ?`, packID).Scan(&loaded, &announced)
	if err != nil {
		return 0, ""
	}
	if loaded < 0 {
		loaded = 0
	}
	a.petRearing.savedValid = true
	a.petRearing.savedPack = packID
	a.petRearing.savedLoaded = loaded
	a.petRearing.savedAnnounced = announced
	a.petRearing.lastSavedAt = time.Now()
	return loaded, announced
}

func (a *App) savePetRearingLocked() {
	if a.petRearing.pack == "" {
		return
	}
	if a.petRearing.savedValid &&
		a.petRearing.savedPack == a.petRearing.pack &&
		a.petRearing.savedLoaded == a.petRearing.loaded &&
		a.petRearing.savedAnnounced == a.petRearing.announced {
		return
	}
	a.openPetRearingDBLocked()
	if a.petRearing.db == nil {
		return
	}
	now := time.Now()
	_, err := a.petRearing.db.Exec(`INSERT INTO pet_rearing(pack_id, loaded_ms, announced, updated_unix)
		VALUES(?, ?, ?, ?)
		ON CONFLICT(pack_id) DO UPDATE SET
			loaded_ms = excluded.loaded_ms,
			announced = excluded.announced,
			updated_unix = excluded.updated_unix`,
		a.petRearing.pack, a.petRearing.loaded, a.petRearing.announced, now.Unix())
	if err != nil {
		log.Printf("[pet-rearing] save: %v", err)
		return
	}
	a.petRearing.savedValid = true
	a.petRearing.savedPack = a.petRearing.pack
	a.petRearing.savedLoaded = a.petRearing.loaded
	a.petRearing.savedAnnounced = a.petRearing.announced
	a.petRearing.lastSavedAt = now
}
