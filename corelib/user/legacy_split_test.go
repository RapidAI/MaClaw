package user

import (
	"path/filepath"
	"testing"
	"time"
)

// 存量整串取值的迁移（§19.75）的钉子。
//
// 存量画像里多值维度存着的是**整串**（「Go, Python」一条），新写入的那些
// 按拆分尺子落成两条（§19.72）。同一句话，说在升级前后落成两份不同的画像
// —— 整串还是画像里的一条错结论：去重失效、互斥档位判错、渲染成一条。
//
// 这一轮的判据：
//
//   - 迁移用**同一把尺子**（§19.72 的 splitProfileValue）；
//   - **只对含整串的多值维度动**，干净的维度不碰；
//   - 落在**写**那条路上，只读诊断那条路不迁移（§19.61）；
//   - **尊重总开关**：off 模式下画像一个字都不写（§18.1）；
//   - **不刷新时间戳**：迁移不是新证据（§15.3）。

// writeLegacyDimension 把一条「升级前」形状的维度写进存储。
func writeLegacyDimension(t *testing.T, path string, name string, dim Dimension) {
	t.Helper()
	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	if err := m.SetDimension(name, dim); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := m.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// readStoredDimension 直接读存储里那一份（绕过载入时的迁移）。
func readStoredDimension(t *testing.T, path string, name string) Dimension {
	t.Helper()
	store, err := openUserModelStoreReadOnly(path)
	if err != nil {
		t.Fatalf("openUserModelStoreReadOnly: %v", err)
	}
	defer store.db.Close()
	profile, err := loadUserProfile(store.db)
	if err != nil {
		t.Fatalf("loadUserProfile: %v", err)
	}
	dim := profileDimension(&profile, name)
	if dim == nil {
		t.Fatalf("dimension %s is missing", name)
	}
	return *dim
}

// TestLegacyBlobIsSplitOnLoad 是这一轮的主钉子：存量整串在载入时被拆开。
func TestLegacyBlobIsSplitOnLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	writeLegacyDimension(t, path, DimensionPreferredLanguages, Dimension{
		Value:      "Go, Python",
		Values:     []string{"Go, Python"},
		Confidence: 0.6,
		UpdatedAt:  time.Now(),
	})

	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	defer m.Close()

	dim, ok := m.DimensionSnapshot(DimensionPreferredLanguages)
	if !ok {
		t.Fatalf("dimension is missing")
	}
	if len(dim.Values) != 2 || dim.Values[0] != "Go" || dim.Values[1] != "Python" {
		t.Fatalf("values = %v, want [Go Python] —— 存量整串没被拆开", dim.Values)
	}
	if dim.Value != "Go" {
		t.Fatalf("value = %q, want %q —— 主值没跟着重算", dim.Value, "Go")
	}
}

// TestLegacySplitRewritesTheValueOnlyDimension 覆盖老画像的另一种形状：
// Values 是空的，只有 Value（§12.2）。
func TestLegacySplitRewritesTheValueOnlyDimension(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	writeLegacyDimension(t, path, DimensionPreferredLanguages, Dimension{
		Value:      "Go, Python",
		Confidence: 0.5,
		UpdatedAt:  time.Now(),
	})

	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	defer m.Close()

	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if len(dim.Values) != 2 || dim.Values[0] != "Go" || dim.Values[1] != "Python" {
		t.Fatalf("values = %v, want [Go Python] —— 只有 Value 的老形状没被拆开", dim.Values)
	}
}

// TestLegacySplitIsIdempotent：迁移跑第二遍不该再动。
func TestLegacySplitIsIdempotent(t *testing.T) {
	profile := Profile{}
	dim := profileDimension(&profile, DimensionPreferredLanguages)
	dim.Value = "Go, Python"
	dim.Values = []string{"Go, Python"}
	if !migrateLegacySplitValues(&profile) {
		t.Fatalf("the first migration reported no change")
	}
	if migrateLegacySplitValues(&profile) {
		t.Fatalf("the second migration reported a change —— 迁移不幂等")
	}
}

// TestLegacySplitReportsNoChangeForACleanProfile 钉住「干净画像不被重写」
// 这一条：迁移只在真要拆的时候动手 —— 否则每次启动都要把整份画像重写一遍。
func TestLegacySplitReportsNoChangeForACleanProfile(t *testing.T) {
	profile := Profile{}
	dim := profileDimension(&profile, DimensionPreferredLanguages)
	dim.Value = "Go"
	dim.Values = []string{"Go"}
	if migrateLegacySplitValues(&profile) {
		t.Fatalf("a clean profile reported a change —— 每次启动都会白白重写一遍画像")
	}
}

// TestLegacySplitKeepsConfidenceAndTimestamp：迁移不是新证据 —— 置信度与
// 更新时间都不能动。刷新时间戳等于给存量的老取值续命（§15.3）。
func TestLegacySplitKeepsConfidenceAndTimestamp(t *testing.T) {
	before := time.Now().Add(-72 * time.Hour).Truncate(time.Millisecond)
	path := filepath.Join(t.TempDir(), "user_model.json")
	writeLegacyDimension(t, path, DimensionPreferredLanguages, Dimension{
		Value:      "Go, Python",
		Values:     []string{"Go, Python"},
		Confidence: 0.42,
		UpdatedAt:  before,
	})

	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	defer m.Close()

	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if dim.Confidence != 0.42 {
		t.Fatalf("confidence = %v, want 0.42 —— 迁移不是新证据，不该动置信度", dim.Confidence)
	}
	if !dim.UpdatedAt.Equal(before) {
		t.Fatalf("updated_at = %v, want %v —— 迁移给老取值续了命", dim.UpdatedAt, before)
	}
}

// TestLegacySplitLeavesSingleValueDimensionsAlone：单值维度一条就是一条
// （§19.72），**拆分**迁移不碰它。
//
// 这一条以前是端到端的（载入一份老画像，看那一维还在不在）—— §19.77 加了
// 存量归一之后，单值维度**会**被归一迁移改写（「高级」→「senior」），端到端
// 就分不清是拆分还是归一动的手了。改成单元级：直接调拆分迁移，断言它一个
// 字都不改单值维度。端到端那层由 legacy_normalize_test.go 盯着。
func TestLegacySplitLeavesSingleValueDimensionsAlone(t *testing.T) {
	profile := Profile{}
	profile.TechnicalLevel = Dimension{
		Value:      "高级",
		Confidence: 0.8,
		UpdatedAt:  time.Now(),
	}
	if migrateLegacySplitValues(&profile) {
		t.Fatalf("split migration reported a change on a profile with no blob")
	}
	if profile.TechnicalLevel.Value != "高级" {
		t.Fatalf("value = %q, want %q —— 拆分迁移不碰单值维度", profile.TechnicalLevel.Value, "高级")
	}
}

// TestLegacySplitKeepsSlashInsideOneValue：斜杠不是分隔符（§19.72）。
// 同一维里既有整串也有带斜杠的取值时，带斜杠那条必须原样留下。
func TestLegacySplitKeepsSlashInsideOneValue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	writeLegacyDimension(t, path, DimensionPreferredLanguages, Dimension{
		Value:      "C/C++, Go, Python",
		Values:     []string{"C/C++", "Go, Python"},
		Confidence: 0.6,
		UpdatedAt:  time.Now(),
	})

	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	defer m.Close()

	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if len(dim.Values) != 3 {
		t.Fatalf("values = %v, want three values", dim.Values)
	}
	joined := ""
	for _, value := range dim.Values {
		joined += value + "|"
	}
	if joined != "C/C++|Go|Python|" {
		t.Fatalf("values = %v, want C/C++ / Go / Python —— 斜杠那条被劈开了", dim.Values)
	}
}

// TestLegacySplitDoesNotTouchCleanDimensions：只有含整串的那一维被改。
func TestLegacySplitDoesNotTouchCleanDimensions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	writeLegacyDimension(t, path, DimensionToolPreferences, Dimension{
		Value:      "VS Code",
		Values:     []string{"VS Code"},
		Confidence: 0.6,
		UpdatedAt:  time.Now(),
	})

	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	defer m.Close()

	dim, _ := m.DimensionSnapshot(DimensionToolPreferences)
	if len(dim.Values) != 1 || dim.Values[0] != "VS Code" {
		t.Fatalf("values = %v, want [VS Code] —— 干净的维度被动了", dim.Values)
	}
}

// TestLegacySplitSkipsInOffMode：off 模式下画像一个字都不写（§18.1）。
func TestLegacySplitSkipsInOffMode(t *testing.T) {
	t.Setenv(ProfileModeEnvVar, ProfileModeOff)
	path := filepath.Join(t.TempDir(), "user_model.json")
	writeLegacyDimension(t, path, DimensionPreferredLanguages, Dimension{
		Value:      "Go, Python",
		Values:     []string{"Go, Python"},
		Confidence: 0.6,
		UpdatedAt:  time.Now(),
	})

	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	defer m.Close()

	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if len(dim.Values) != 1 || dim.Values[0] != "Go, Python" {
		t.Fatalf("values = %v, want the blob untouched —— off 档下画像一个字都不该写", dim.Values)
	}
}

// TestLegacySplitDoesNotWriteOnTheReadOnlyPath：诊断是读，不是写
// （§19.61）。只读那条路不能顺手把整串拆了。
func TestLegacySplitDoesNotWriteOnTheReadOnlyPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	writeLegacyDimension(t, path, DimensionPreferredLanguages, Dimension{
		Value:      "Go, Python",
		Values:     []string{"Go, Python"},
		Confidence: 0.6,
		UpdatedAt:  time.Now(),
	})

	if _, ok, err := LocalProfileFacts(path, DesktopOwnerID); err != nil || !ok {
		t.Fatalf("LocalProfileFacts: ok=%v err=%v", ok, err)
	}

	dim := readStoredDimension(t, path, DimensionPreferredLanguages)
	if len(dim.Values) != 1 || dim.Values[0] != "Go, Python" {
		t.Fatalf("values = %v, want the blob untouched —— 只读诊断改了库", dim.Values)
	}
}

// TestLegacySplitPersistsToDisk：迁移完要真的落盘 —— 否则下次启动还是
// 那条整串，迁移等于没做。
func TestLegacySplitPersistsToDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	writeLegacyDimension(t, path, DimensionPreferredLanguages, Dimension{
		Value:      "Go, Python",
		Values:     []string{"Go, Python"},
		Confidence: 0.6,
		UpdatedAt:  time.Now(),
	})

	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	dim := readStoredDimension(t, path, DimensionPreferredLanguages)
	if len(dim.Values) != 2 || dim.Values[0] != "Go" || dim.Values[1] != "Python" {
		t.Fatalf("values = %v, want [Go Python] —— 迁移没落盘", dim.Values)
	}
}
