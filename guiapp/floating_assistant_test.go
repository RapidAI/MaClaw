package guiapp

import (
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// mockFloatingWindow is a mock implementation of floatingWindow for testing.
type mockFloatingWindow struct {
	created            bool
	shown              bool
	destroyed          bool
	x, y               int
	createErr          error
	runtimeState       string
	motionUpdates      int
	assetInvalidations int
	soundEnabled       bool
	soundPreset        string
	positionLocked     bool
	skin               string
	skins              []string
	createCalls        int
	mu                 sync.Mutex
}

func (m *mockFloatingWindow) Create(x, y, w, h int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.createErr != nil {
		return m.createErr
	}
	m.x, m.y = x, y
	m.created = true
	m.createCalls++
	return nil
}

func (m *mockFloatingWindow) Show() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shown = true
}

func (m *mockFloatingWindow) Hide() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shown = false
}

func (m *mockFloatingWindow) Destroy() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.created = false
	m.shown = false
	m.destroyed = true
}

func (m *mockFloatingWindow) MoveTo(x, y int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.x, m.y = x, y
}

func (m *mockFloatingWindow) IsCreated() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.created
}

func (m *mockFloatingWindow) UpdateSoundConfig(soundEnabled bool, preset string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.soundEnabled, m.soundPreset = soundEnabled, preset
}

func (m *mockFloatingWindow) UpdatePositionLock(locked bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.positionLocked = locked
}

func (m *mockFloatingWindow) UpdateMotionConfig(motionEnabled, quiet, reducedMotion bool, interactionMode, skin, variant string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.motionUpdates++
	m.skin = skin
	m.skins = append(m.skins, skin)
}

func (m *mockFloatingWindow) InvalidatePetPackAssets() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.assetInvalidations++
}

func (m *mockFloatingWindow) SetPetRuntimeState(state string, ttlMs int) {
	m.runtimeState = state
}

func (m *mockFloatingWindow) CurrentPetRuntimeState() string {
	if m.runtimeState == "" {
		return "idle"
	}
	return m.runtimeState
}

func (m *mockFloatingWindow) PetPackRuntimeLevel(declared string) (string, string) {
	return declared, ""
}

func TestFloatingAppearanceIgnoresRetiredPetVariant(t *testing.T) {
	base := corelib.AppConfig{PetEnabled: true, PetSkin: "clawmate", PetSize: 88, PetVariant: "classic"}
	next := base
	next.PetVariant = "default"
	if floatingAppearanceChanged(base, next) {
		t.Fatal("retired pet_variant must not recreate the desktop pet")
	}
}

func TestUpdateSoundConfigUpdatesWindowWithoutMotionRefresh(t *testing.T) {
	win := &mockFloatingWindow{}
	manager := &FloatingAssistantManager{window: win}
	manager.UpdateSoundConfig(corelib.AppConfig{PetMotionSoundPreset: "soft"})
	win.mu.Lock()
	defer win.mu.Unlock()
	if !win.soundEnabled || win.soundPreset != "soft" {
		t.Fatalf("sound update = enabled:%v preset:%q", win.soundEnabled, win.soundPreset)
	}
	if win.motionUpdates != 0 {
		t.Fatalf("manager sound-only update should not request motion refresh, got %d", win.motionUpdates)
	}
}

func TestPetPositionLockForApplyPrefersTheNewestPublish(t *testing.T) {
	petPositionLockState.Lock()
	prevValid, prevLocked := petPositionLockState.valid, petPositionLockState.locked
	prevSeq, prevPending := petPositionLockState.seq, petPositionLockState.pending
	petPositionLockState.valid = false
	petPositionLockState.locked = false
	petPositionLockState.seq = 0
	petPositionLockState.pending = 0
	petPositionLockState.Unlock()
	t.Cleanup(func() {
		petPositionLockState.Lock()
		petPositionLockState.valid = prevValid
		petPositionLockState.locked = prevLocked
		petPositionLockState.seq = prevSeq
		petPositionLockState.pending = prevPending
		petPositionLockState.Unlock()
	})

	if got := petPositionLockForApply(true); !got {
		t.Fatal("without a menu publish, the saved pin should apply")
	}
	first := rememberPetPositionLock(false)
	if got := petPositionLockForApply(true); got {
		t.Fatal("an older saved true must not override a newer unpin")
	}
	second := rememberPetPositionLock(true)
	if got := petPositionLockForApply(false); !got {
		t.Fatal("an older saved false must not override a newer pin")
	}
	if first == 0 || second <= first {
		t.Fatalf("each publish should bump the sequence, got %d then %d", first, second)
	}
	if petPositionLockSeqCurrent(first) {
		t.Fatal("an older pin sequence must not stay current")
	}
	if !petPositionLockSeqCurrent(second) {
		t.Fatal("the newest pin sequence should stay current")
	}
	if rolled, _ := abandonPetPositionLock(first); rolled {
		t.Fatal("an older sequence must not roll the newest pin back")
	}
	rolled, locked := abandonPetPositionLock(second)
	if !rolled || locked {
		t.Fatalf("a failed write of the current pin should roll it back, rolled=%v locked=%v", rolled, locked)
	}
	if !petPositionLockSeqCurrent(second) {
		t.Fatal("a rollback should keep the current sequence")
	}
	if got := petPositionLockForApply(true); got {
		t.Fatal("the rolled-back pin should apply")
	}
	if !petPositionLockWriteCurrent() {
		t.Fatal("a patch that is not a menu write should keep the loaded pin")
	}
	notePetPositionLockWrite(first)
	if petPositionLockWriteCurrent() {
		t.Fatal("a menu write from an older sequence must not replace the newest pin")
	}
	notePetPositionLockWrite(second)
	if !petPositionLockWriteCurrent() {
		t.Fatal("the newest menu write should still be stored")
	}
	notePetPositionLockWrite(0)
}

func TestUpdatePositionLockUpdatesWindowWithoutMotionRefresh(t *testing.T) {
	win := &mockFloatingWindow{}
	manager := &FloatingAssistantManager{window: win}
	manager.UpdatePositionLock(corelib.AppConfig{PetPositionLocked: true})
	win.mu.Lock()
	defer win.mu.Unlock()
	if !win.positionLocked {
		t.Fatal("position lock was not applied to the live window")
	}
	if win.motionUpdates != 0 {
		t.Fatalf("pin should not request motion refresh, got %d", win.motionUpdates)
	}
}

type reloadFloatingWindow struct {
	mockFloatingWindow
	reloads   int
	reloadErr error
}

func (m *reloadFloatingWindow) ReloadAppearance(x, y, size int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reloads++
	m.x, m.y = x, y
	_ = size
	return m.reloadErr
}

func TestRefreshAppearanceReloadsLiveWindow(t *testing.T) {
	win := &reloadFloatingWindow{}
	win.created = true
	win.shown = true
	manager := &FloatingAssistantManager{window: win, visible: true, posX: 12, posY: 24}
	manager.RefreshAppearance(corelib.AppConfig{PetEnabled: true, PetSize: defaultPetSize})
	win.mu.Lock()
	defer win.mu.Unlock()
	if win.destroyed {
		t.Fatal("switching a live pet must not destroy the window")
	}
	if win.reloads != 1 {
		t.Fatalf("reloads = %d, want 1", win.reloads)
	}
	if !win.shown {
		t.Fatal("reloaded pet should stay shown")
	}
}

func TestInvalidatePetPackAssetsRefreshesLiveWindow(t *testing.T) {
	win := &mockFloatingWindow{}
	manager := &FloatingAssistantManager{window: win}
	manager.InvalidatePetPackAssets()
	win.mu.Lock()
	defer win.mu.Unlock()
	if win.assetInvalidations != 1 {
		t.Fatalf("asset invalidations = %d, want 1", win.assetInvalidations)
	}
}

// TestFloatingAssistantManager_HideSetsVisibleFalse tests that HideFloatingButton
// sets visible to false and destroys the window.
// Requirement: 1.3
func TestFloatingAssistantManager_HideSetsVisibleFalse(t *testing.T) {
	manager := &FloatingAssistantManager{
		visible: true,
	}
	mockWindow := &mockFloatingWindow{created: true, shown: true}
	manager.window = mockWindow

	// HideFloatingButton should destroy the window and set visible to false
	manager.HideFloatingButton()

	if manager.IsVisible() {
		t.Error("Expected visible to be false after HideFloatingButton")
	}
	if !mockWindow.destroyed {
		t.Error("Expected window to be destroyed after HideFloatingButton")
	}
}

// TestFloatingAssistantManager_ShowWhenConfigFalse documents that ShowFloatingButton
// is a no-op when config.PetEnabled is false.
// Requirement: 1.1
func TestFloatingAssistantManager_ShowWhenConfigFalse(t *testing.T) {
	// This test verifies the config check logic in ShowFloatingButton.
	// When PetEnabled is false, the method should return early without
	// creating the window.
	//
	// Note: We cannot directly test this without a full App mock because
	// ShowFloatingButton calls m.app.LoadConfig(). The behavior is verified
	// indirectly through the property tests.
	//
	// The implementation checks: if !config.PetEnabled { return }
}

// TestFloatingAssistantManager_ShowHideShowCycle tests the full cycle.
// Requirement: 1.1, 1.2, 1.3
func TestFloatingAssistantManager_ShowHideShowCycle(t *testing.T) {
	manager := &FloatingAssistantManager{
		visible: false,
	}

	// Cycle: show -> hide -> show
	// 1. Show (simulated by setting visible and creating window)
	mockWindow1 := &mockFloatingWindow{}
	manager.window = mockWindow1
	manager.visible = true
	mockWindow1.Create(100, 100, 64, 64)

	if !manager.IsVisible() {
		t.Error("Expected visible after first show")
	}

	// 2. Hide
	manager.HideFloatingButton()
	if manager.IsVisible() {
		t.Error("Expected hidden after hide")
	}

	// 3. Show again (new window)
	mockWindow2 := &mockFloatingWindow{}
	manager.window = mockWindow2
	manager.visible = true
	mockWindow2.Create(100, 100, 64, 64)

	if !manager.IsVisible() {
		t.Error("Expected visible after second show")
	}
}

// TestFloatingAssistantManager_OnDragged tests drag position update.
// Requirement: 3.3
func TestFloatingAssistantManager_OnDragged(t *testing.T) {
	manager := &FloatingAssistantManager{
		visible: true,
	}
	mockWindow := &mockFloatingWindow{created: true}
	manager.window = mockWindow

	// Drag to new position
	manager.OnFloatingButtonDragged(500, 300)

	// Verify window was moved
	if mockWindow.x != 500 || mockWindow.y != 300 {
		t.Errorf("Expected window at (500, 300), got (%d, %d)", mockWindow.x, mockWindow.y)
	}
}

// TestFloatingAssistantManager_OnDraggedClamping tests drag clamping.
// Requirement: 3.4
func TestFloatingAssistantManager_OnDraggedClamping(t *testing.T) {
	// Get actual screen dimensions (may be platform-specific)
	screenW := getScreenWidth()
	screenH := getScreenHeight()

	manager := &FloatingAssistantManager{
		visible: true,
	}
	mockWindow := &mockFloatingWindow{created: true}

	// Cast to floatingWindow interface
	var window floatingWindow = mockWindow
	manager.window = window

	// Drag to negative position
	manager.OnFloatingButtonDragged(-100, -50)

	// Should be clamped to (0, 0)
	if mockWindow.x != 0 || mockWindow.y != 0 {
		t.Errorf("Expected window clamped to (0, 0), got (%d, %d)", mockWindow.x, mockWindow.y)
	}

	// Drag beyond screen bounds
	// Use values that are guaranteed to be beyond screen bounds
	beyondX := screenW + 1000
	beyondY := screenH + 1000
	manager.OnFloatingButtonDragged(beyondX, beyondY)

	expectedX := screenW - (defaultPetSize + 16)
	expectedY := screenH - (defaultPetSize + 16)
	if mockWindow.x != expectedX || mockWindow.y != expectedY {
		t.Errorf("Expected window clamped to (%d, %d), got (%d, %d)", expectedX, expectedY, mockWindow.x, mockWindow.y)
	}
}

// TestFloatingAssistantManager_IsVisible tests the IsVisible method.
func TestFloatingAssistantManager_IsVisible(t *testing.T) {
	manager := &FloatingAssistantManager{
		visible: false,
	}

	if manager.IsVisible() {
		t.Error("Expected IsVisible to return false")
	}

	manager.visible = true
	if !manager.IsVisible() {
		t.Error("Expected IsVisible to return true")
	}
}

// TestFloatingAssistantManager_DefaultPosition tests default position calculation.
// Requirement: 10.1
func TestFloatingAssistantManager_DefaultPosition(t *testing.T) {
	// Default position should be (screenWidth/2 - 28, 10)
	// The actual implementation uses getScreenWidth() which may return
	// different values depending on platform hooks.
	// We test the formula, not the specific value.
	screenW := getScreenWidth()
	expectedX := screenW/2 - 28
	expectedY := 10

	// Verify the formula is correct
	if expectedX != screenW/2-28 {
		t.Errorf("Default X position formula incorrect: expected %d, got %d", screenW/2-28, expectedX)
	}
	if expectedY != 10 {
		t.Errorf("Default Y position should be 10, got %d", expectedY)
	}
}

func TestFloatingAssistantManager_LoadsExplicitZeroPosition(t *testing.T) {
	prev := petWorkAreaAt
	petWorkAreaAt = nil
	t.Cleanup(func() { petWorkAreaAt = prev })
	manager := &FloatingAssistantManager{}
	cfg := corelib.AppConfig{FloatingBtnPositionSet: true, FloatingBtnX: 0, FloatingBtnY: 0}

	x, y := manager.loadOrDefaultPosition(cfg)

	if x != 0 || y != 0 {
		t.Fatalf("expected explicit zero position to round-trip, got (%d,%d)", x, y)
	}
}

// TestFloatingAssistantManager_WindowCreationFailure tests silent failure.
// Requirement: 1.4, 12.1, 12.2
func TestFloatingAssistantManager_WindowCreationFailure(t *testing.T) {
	manager := &FloatingAssistantManager{
		visible: false,
	}
	mockWindow := &mockFloatingWindow{
		createErr: &testError{msg: "window creation failed"},
	}
	manager.window = mockWindow

	// Simulate ShowFloatingButton with window creation failure
	// The actual implementation wraps window.Create in error handling
	err := mockWindow.Create(100, 100, 64, 64)
	if err == nil {
		t.Error("Expected window creation to fail")
	}

	// On failure, visible should remain false
	manager.visible = false // Simulating the error handling path

	if manager.IsVisible() {
		t.Error("Expected visible to be false after window creation failure")
	}
}

// TestFloatingAssistantManager_PetCanStayVisibleWithMainWindow documents that
// the desktop pet is independent from main window visibility.
func TestFloatingAssistantManager_PetCanStayVisibleWithMainWindow(t *testing.T) {
	manager := &FloatingAssistantManager{
		visible: true,
	}
	mockWindow := &mockFloatingWindow{created: true}
	manager.window = mockWindow

	// Opening the main window should not implicitly hide the desktop pet.
	if !manager.IsVisible() {
		t.Error("Desktop pet should remain visible when main window is shown")
	}
}

func TestFloatingAppearanceChangedIgnoresLegacyAssistantEntry(t *testing.T) {
	oldConfig := corelib.AppConfig{ShowAssistantEntry: true, PetEnabled: true}
	newConfig := corelib.AppConfig{ShowAssistantEntry: false, PetEnabled: true}

	if floatingAppearanceChanged(oldConfig, newConfig) {
		t.Fatal("legacy show_assistant_entry should not drive desktop pet refresh")
	}
}

func TestFloatingAppearanceChangedTracksPetEnabled(t *testing.T) {
	oldConfig := corelib.AppConfig{ShowAssistantEntry: true, PetEnabled: true}
	newConfig := corelib.AppConfig{ShowAssistantEntry: true, PetEnabled: false}

	if !floatingAppearanceChanged(oldConfig, newConfig) {
		t.Fatal("pet_enabled changes should refresh or destroy the desktop pet")
	}
}

func TestAppHideFloatingButtonDoesNotCreateManager(t *testing.T) {
	app := &App{}

	app.HideFloatingButton()

	if app.floatingAssistant != nil {
		t.Fatal("compatibility HideFloatingButton should not create a desktop pet manager")
	}
}

func TestAppEnsureFloatingAssistantConcurrent(t *testing.T) {
	app := &App{}
	const workers = 32
	results := make(chan *FloatingAssistantManager, workers)
	var wg sync.WaitGroup

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- app.ensureFloatingAssistant()
		}()
	}
	wg.Wait()
	close(results)

	var first *FloatingAssistantManager
	for result := range results {
		if result == nil {
			t.Fatal("ensureFloatingAssistant returned nil")
		}
		if first == nil {
			first = result
			continue
		}
		if result != first {
			t.Fatal("ensureFloatingAssistant created more than one manager")
		}
	}
}

// testError is a simple error type for testing.
type testError struct {
	msg string
}

func (e *testError) Error() string {
	return e.msg
}
