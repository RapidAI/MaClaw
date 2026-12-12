package user

// 画像的实况（诊断面要的那几样）与从本机存储现算。
//
// 「本机画像在磁盘上」这件事以前只有 GUI 进程知道 —— 另一个进程
// （`maclaw-cli doctor`）读到的是一份空状态，核对面因此看不见画像。

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 实况：有值的有几维、其中几维过期、是哪几维。
func TestProfileFactsOfCountsWhatTheDoctorNeeds(t *testing.T) {
	past := time.Now().Add(-100 * 24 * time.Hour)
	profile := Profile{
		PreferredLanguages: Dimension{Value: "Go", Values: []string{"Go"}, Confidence: 0.6},
		CurrentGoals: Dimension{
			Value: "写周报", Values: []string{"写周报"}, Confidence: 0.5,
			UpdatedAt: past, ExpiredAt: &past,
		},
	}
	facts := ProfileFactsOf(profile)
	if facts.Dimensions != 2 {
		t.Fatalf("dimensions = %d, want 2", facts.Dimensions)
	}
	// 过期维度**也算有值**：值还留着，只是过期了（§15.3）。
	if facts.Expired != 1 {
		t.Fatalf("expired = %d, want 1", facts.Expired)
	}
	if len(facts.DimensionNames) != 2 {
		t.Fatalf("dimension names = %v", facts.DimensionNames)
	}
	// 顺序即维度表顺序（不是发现顺序）。
	if facts.DimensionNames[0] != DimensionPreferredLanguages || facts.DimensionNames[1] != DimensionCurrentGoals {
		t.Fatalf("dimension names = %v", facts.DimensionNames)
	}
}

// 从本机存储现算：另一个进程也能看见本机画像。
func TestLocalProfileFactsReadsTheStore(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "user_model.json")

	model, err := NewModelForOwner(path, DesktopOwnerID)
	if err != nil {
		t.Fatal(err)
	}
	ev := Evidence{Observation: "以后用 Go", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(DimensionPreferredLanguages, "Go", ev); err != nil {
		t.Fatal(err)
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}
	if err := model.Close(); err != nil {
		t.Fatal(err)
	}

	facts, ok, err := LocalProfileFacts(path, DesktopOwnerID)
	if err != nil {
		t.Fatalf("the store could not be read: %v", err)
	}
	if !ok {
		t.Fatal("the store was not read")
	}
	if facts.Dimensions != 1 {
		t.Fatalf("dimensions = %d, want 1", facts.Dimensions)
	}
	if len(facts.DimensionNames) != 1 || facts.DimensionNames[0] != DimensionPreferredLanguages {
		t.Fatalf("dimension names = %v", facts.DimensionNames)
	}
}

// 诊断**只读**：存储不在就报「没有」，绝不凭空造一份画像出来。
func TestLocalProfileFactsDoesNotCreateAStore(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "user_model.json")

	_, ok, err := LocalProfileFacts(path, DesktopOwnerID)
	if err != nil {
		t.Fatalf("a missing store must not be an error: %v", err)
	}
	if ok {
		t.Fatal("a missing store must not be reported as a profile")
	}
	if _, err := os.Stat(userModelDBPath(path)); err == nil {
		t.Fatal("the diagnostic created a profile store")
	}
}
