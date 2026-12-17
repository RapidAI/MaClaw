package guiapp

import (
	"strings"
	"testing"
)

func TestFileToolOutputLangFollowsInterfaceLanguage(t *testing.T) {
	for in, want := range map[string]string{
		"":        "zh",
		"zh":      "zh",
		"zh-Hans": "zh",
		"zh-Hant": "zh",
		"en":      "en",
		"en-US":   "en",
		"mn":      "en",
	} {
		if got := fileToolOutputLang(in); got != want {
			t.Fatalf("fileToolOutputLang(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIMReadFileToolCopyFollowsInterfaceLanguage(t *testing.T) {
	en := &IMMessageHandler{app: &App{CurrentLanguage: "en"}}
	if got := en.toolReadFile(map[string]interface{}{"path": ""}); !strings.Contains(got, "missing path parameter") {
		t.Fatalf("English interface read_file error = %q", got)
	}
	zh := &IMMessageHandler{app: &App{CurrentLanguage: "zh-Hans"}}
	if got := zh.toolReadFile(map[string]interface{}{"path": ""}); !strings.Contains(got, "缺少 path 参数") {
		t.Fatalf("Chinese interface read_file error = %q", got)
	}
	bare := &IMMessageHandler{}
	if got := bare.toolReadFile(map[string]interface{}{"path": ""}); !strings.Contains(got, "缺少 path 参数") {
		t.Fatalf("default read_file error must stay Chinese = %q", got)
	}
}
