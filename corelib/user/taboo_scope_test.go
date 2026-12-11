package user

import (
	"path/filepath"
	"strings"
	"testing"
)

// 一次性吐槽在任何一条路上都不该变成雷区（§17.1）。
//
// 「这次别用 PDF」是一次性吐槽；「以后别再生成 PDF」是长期雷区。
// 关键词那条路与纠正那条路（correction.go）都要守这一条 —— 两边判法
// 不一样的话，同一句话会一会儿进雷区一会儿不进。
func TestOneOffComplaintNeverBecomesATaboo(t *testing.T) {
	dir := t.TempDir()
	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	collector := NewCollector(m)
	collector.Analyze("这次别再生成 PDF")
	profile := m.GetProfile()
	if got := profile.Taboos.DisplayValue(); got != "" {
		t.Fatalf("one-off complaint became a taboo: %q", got)
	}

	// 「这次」管不着后半句：站在往后的立场上的那一半仍然是雷区。
	collector2 := NewCollector(m)
	collector2.Analyze("这次做完了，下次别再生成 PDF")
	profile = m.GetProfile()
	taboos := profile.Taboos.DisplayValue()
	if !strings.Contains(taboos, "PDF") {
		t.Fatalf("standing taboo lost: %q", taboos)
	}
}

// 长期雷区照旧进画像（既有口径一条不能松）。
func TestStandingTabooStillReachesTheProfile(t *testing.T) {
	dir := t.TempDir()
	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	collector := NewCollector(m)
	collector.Analyze("以后别再生成 PDF 了")
	profile := m.GetProfile()
	taboos := profile.Taboos.DisplayValue()
	if taboos == "" {
		t.Fatal("standing taboo did not reach the profile")
	}
	if !strings.Contains(taboos, "PDF") {
		t.Fatalf("taboo lost its object: %q", taboos)
	}
}
