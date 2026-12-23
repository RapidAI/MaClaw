package guiapp

import (
	"reflect"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestBuildMainWindowFileDropPayload(t *testing.T) {
	t.Run("drops empty and duplicate paths and copies target details", func(t *testing.T) {
		details := &application.DropTargetDetails{
			X:         320,
			Y:         540,
			ElementID: "composer-box",
			ClassList: []string{"ai-composer", "file-drop-target-active"},
			Attributes: map[string]string{
				"data-file-drop-target": "ai-composer",
				"data-testid":           "ai-input-bar",
			},
		}
		got, ok := buildMainWindowFileDropPayload(
			[]string{"", "  /Users/alice/doc.pdf  ", "/Users/alice/doc.pdf", "/Users/alice/pic.png"},
			details,
		)
		if !ok {
			t.Fatal("expected ok=true")
		}
		wantFiles := []string{"/Users/alice/doc.pdf", "/Users/alice/pic.png"}
		if !reflect.DeepEqual(got.Files, wantFiles) {
			t.Fatalf("Files = %v, want %v", got.Files, wantFiles)
		}
		if got.X != 320 || got.Y != 540 {
			t.Fatalf("coords = (%d, %d), want (320, 540)", got.X, got.Y)
		}
		if got.Target != "ai-composer" {
			t.Fatalf("Target = %q, want %q", got.Target, "ai-composer")
		}
		if got.ID != "composer-box" {
			t.Fatalf("ID = %q, want %q", got.ID, "composer-box")
		}
		if !reflect.DeepEqual(got.Classes, []string{"ai-composer", "file-drop-target-active"}) {
			t.Fatalf("Classes = %v", got.Classes)
		}
		if got.Attrs["data-testid"] != "ai-input-bar" {
			t.Fatalf("Attrs = %v", got.Attrs)
		}
	})

	t.Run("empty file list returns ok=false", func(t *testing.T) {
		if _, ok := buildMainWindowFileDropPayload([]string{"", "   "}, nil); ok {
			t.Fatal("expected ok=false for blank paths")
		}
	})

	t.Run("nil details uses negative sentinel coordinates", func(t *testing.T) {
		got, ok := buildMainWindowFileDropPayload([]string{"C:\\tmp\\a.txt"}, nil)
		if !ok {
			t.Fatal("expected ok=true")
		}
		if got.X != -1 || got.Y != -1 {
			t.Fatalf("coords = (%d, %d), want (-1, -1)", got.X, got.Y)
		}
	})
}
