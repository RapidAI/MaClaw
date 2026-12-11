package user

import (
	"testing"
	"time"
)

// 本机路径要认得出：盘符、UNC、绝对 POSIX、家目录相对。
func TestContainsLocalPathDetectsMachinePaths(t *testing.T) {
	cases := []string{
		"D:/work/prj",
		`C:\Users\me\project`,
		"把 D:/work/prj 的登录做完",
		`\\server\share\prj`,
		"/home/me/prj",
		"~/projects/prj",
	}
	for _, value := range cases {
		if !ContainsLocalPath(value) {
			t.Errorf("%q 没有被认成本机路径", value)
		}
	}
}

// 人话不是路径：判错了就是白白丢掉一条画像。
func TestContainsLocalPathKeepsHumanPhrases(t *testing.T) {
	cases := []string{
		"简短",
		"先给结论",
		"代码/文档",
		"UI/UX",
		"http://example.com",
		"C++",
		"10:30 之前",
		"Go、Python",
	}
	for _, value := range cases {
		if ContainsLocalPath(value) {
			t.Errorf("%q 被误判成本机路径", value)
		}
	}
}

// 剔路径：取值与证据观测里带路径的都剔掉，干净的那几条留着。
func TestStripLocalPathsDropsPathValuesAndEvidence(t *testing.T) {
	now := time.Now()
	dim := Dimension{
		Value:      "把 D:/work/prj 的登录做完",
		Values:     []string{"把 D:/work/prj 的登录做完"},
		Confidence: 0.5,
		Evidence: []Evidence{
			{Observation: "用户明确纠正: 把 D:/work/prj 的登录做完", Timestamp: now, Source: "correction"},
			{Observation: "中文关键词命中: 先给结论", Timestamp: now, Source: "pattern"},
		},
	}
	cleaned, keep := StripLocalPaths(dim)
	if !keep {
		t.Fatal("这条维度还留着一条干净证据，却没上云")
	}
	if cleaned.DisplayValue() != "" {
		t.Errorf("取值没剔干净: %q", cleaned.DisplayValue())
	}
	if len(cleaned.Evidence) != 1 {
		t.Errorf("证据没剔干净: %+v", cleaned.Evidence)
	}
	if cleaned.Evidence[0].Observation != "中文关键词命中: 先给结论" {
		t.Errorf("留下的不是那条干净证据: %q", cleaned.Evidence[0].Observation)
	}
}

// 多值维度：带路径的那一条剔掉，其余的照旧上云。
func TestStripLocalPathsKeepsCleanValues(t *testing.T) {
	dim := Dimension{
		Value:      "Go",
		Values:     []string{"Go", "D:/work/prj"},
		Confidence: 0.6,
		Evidence:   []Evidence{{Observation: "Mentioned programming language: Go", Timestamp: time.Now(), Source: "pattern"}},
	}
	cleaned, keep := StripLocalPaths(dim)
	if !keep {
		t.Fatal("这条维度还有干净的取值，却没上云")
	}
	if len(cleaned.Values) != 1 || cleaned.Values[0] != "Go" {
		t.Errorf("values = %v, want [Go]", cleaned.Values)
	}
	if cleaned.Value != "Go" {
		t.Errorf("value = %q, want Go", cleaned.Value)
	}
	if len(cleaned.Evidence) != 1 {
		t.Errorf("干净的证据被剔掉了: %+v", cleaned.Evidence)
	}
}
