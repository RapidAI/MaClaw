package user

import (
	"path/filepath"
	"testing"
)

// newTestModel 建一份只属于这个测试的画像存储。
//
// 以前这一包的测试共用一个固定路径（/tmp/nonexistent.json）：谁往里写
// 一条，后面每一个测试都看得见 —— 画像一旦落盘（§10.3 的纠正要留住），
// 整包测试就互相串味，谁先跑谁倒霉，而且换个平台路径还不一样。每个测试
// 用自己的临时目录，串不起来。
func newTestModel(t *testing.T) *Model {
	t.Helper()
	m, err := NewModel(filepath.Join(t.TempDir(), "user_model.json"))
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m
}
