package main

import "testing"

func TestValueMatches(t *testing.T) {
	cases := []struct {
		name string
		got  string
		want string
		ok   bool
	}{
		{"exact", "hello", "hello", true},
		{"crlf normalized", "a\r\nb", "a\nb", true},
		{"trailing newline", "line\n", "line", true},
		{"nbsp normalized", "a\u00a0b", "a b", true},
		{"trim both ends", "  text  ", "text", true},
		{"different", "hello", "world", false},
		{"prefix only", "hello world", "hello", false},
		{"empty vs text", "", "text", false},
	}
	for _, tc := range cases {
		if got := valueMatches(tc.got, tc.want); got != tc.ok {
			t.Fatalf("%s: valueMatches(%q, %q) = %v, want %v", tc.name, tc.got, tc.want, got, tc.ok)
		}
	}
}

func TestNormalizeFolderPath(t *testing.T) {
	cases := map[string]string{
		`"/Users/me/proj/"`: "/Users/me/proj",
		`  /tmp/x  `:        "/tmp/x",
		`"C:\work"`:         `C:\work`,
		`/`:                 "/",
		``:                  "",
	}
	for in, want := range cases {
		if got := normalizeFolderPath(in); got != want {
			t.Fatalf("normalizeFolderPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAnyItemMatchesPath(t *testing.T) {
	home := "/Users/me"
	cases := []struct {
		name       string
		candidates []string
		target     string
		ok         bool
	}{
		{"exact", []string{"/Users/me/proj"}, "/Users/me/proj", true},
		{"suffix path", []string{"/Users/me/proj"}, "proj", true},
		{"basename match", []string{"proj"}, "/Users/me/proj", true},
		{"tilde", []string{"~/proj"}, "/Users/me/proj", true},
		{"tilde suffix", []string{"Recent: ~/proj"}, "/Users/me/proj", true},
		{"other folder", []string{"/Users/me/other"}, "/Users/me/proj", false},
		{"empty target", []string{"proj"}, "", false},
		{"prefix but not suffix", []string{"proj-backup"}, "/Users/me/proj", false},
	}
	for _, tc := range cases {
		if got := anyItemMatchesPath(tc.candidates, tc.target, home); got != tc.ok {
			t.Fatalf("%s: anyItemMatchesPath(%v, %q, %q) = %v, want %v", tc.name, tc.candidates, tc.target, home, got, tc.ok)
		}
	}
}

func TestLabelMatchesModel(t *testing.T) {
	cases := []struct {
		label string
		model string
		ok    bool
	}{
		{"自动", "auto", true},
		{"Auto", "auto", true},
		{"选择模型 Auto", "auto", true},
		{"Helium", "helium", true},
		{"model: helium", "helium", true},
		{"Neon", "neon", true},
		{"Carbon", "carbon", true},
		{"Carbon", "helium", false},
		{"", "auto", false},
		{"exact-42", "exact-42", true},
	}
	for _, tc := range cases {
		if got := labelMatchesModel(tc.label, tc.model); got != tc.ok {
			t.Fatalf("labelMatchesModel(%q, %q) = %v, want %v", tc.label, tc.model, got, tc.ok)
		}
	}
}

func TestStringInList(t *testing.T) {
	list := []string{"Copy", "复制"}
	if !stringInList(" copy ", list) {
		t.Fatal("case/space-insensitive match failed")
	}
	if stringInList("", list) || stringInList("cut", list) {
		t.Fatal("unexpected match")
	}
}

func TestTruncateForLogKeepsValidUTF8(t *testing.T) {
	if got := truncateForLog("a\nb", 80); got != `a\nb` {
		t.Fatalf("newline escaping = %q", got)
	}
	got := truncateForLog("你好世界", 4)
	if got != "你…" {
		t.Fatalf("utf8 truncate = %q", got)
	}
	if got := truncateForLog("", 10); got != "" {
		t.Fatalf("empty = %q", got)
	}
}
