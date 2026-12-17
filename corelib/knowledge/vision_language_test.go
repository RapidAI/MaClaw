package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVisionPromptFollowsInterfaceReplyLanguage(t *testing.T) {
	hints := ImageHints{FileName: "diagram.png", SourceTitle: "manual.pdf"}
	cases := []struct {
		lang string
		want string
	}{
		{"en", "Interface language: English (en)"},
		{"zh-Hans", "界面语言：简体中文"},
		{"", "## Reply language"},
	}
	for _, tc := range cases {
		prompt := buildVisionPrompt(hints, tc.lang)
		if !strings.Contains(prompt, tc.want) {
			t.Fatalf("lang %q prompt missing %q:\n%s", tc.lang, tc.want, prompt)
		}
		if strings.Contains(prompt, "用中文") {
			t.Fatalf("lang %q prompt still forces Chinese: %s", tc.lang, prompt)
		}
	}
	again := buildVisionPrompt(hints, "en")
	if strings.Count(again, "## Reply language") != 1 {
		t.Fatalf("reply-language rule is not idempotent: %s", again)
	}
}

func TestVisionDescriberResolvesInterfaceLanguagePerCall(t *testing.T) {
	var captured struct {
		Messages []struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"messages"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"title\":\"t\",\"description\":\"d\",\"text_content\":\"\",\"entities\":[]}"}}]}`))
	}))
	defer srv.Close()

	imagePath := filepath.Join(t.TempDir(), "sample.png")
	if err := os.WriteFile(imagePath, []byte("png-bytes"), 0o600); err != nil {
		t.Fatalf("write image: %v", err)
	}
	describer := NewVisionDescriber(&VisionLLMConfig{Enabled: true, BaseURL: srv.URL, APIKey: "k", Model: "m"}, nil)
	lang := "en"
	describer.SetLanguageResolver(func() string { return lang })

	if _, err := describer.Describe(context.Background(), imagePath, ImageHints{}); err != nil {
		t.Fatalf("Describe english: %v", err)
	}
	if len(captured.Messages) == 0 || len(captured.Messages[0].Content) == 0 || !strings.Contains(captured.Messages[0].Content[0].Text, "Interface language: English (en)") {
		t.Fatalf("english prompt not sent: %+v", captured)
	}

	lang = "zh-Hans"
	if _, err := describer.Describe(context.Background(), imagePath, ImageHints{}); err != nil {
		t.Fatalf("Describe chinese: %v", err)
	}
	if !strings.Contains(captured.Messages[0].Content[0].Text, "界面语言：简体中文") {
		t.Fatalf("runtime language switch not applied: %+v", captured)
	}
}
