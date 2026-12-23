package guiapp

import (
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const mainWindowFilesDroppedEvent = "maclaw:window-files-dropped"

// mainWindowFileDropPayload carries a native OS file drop delivered by Wails3's
// WindowFilesDropped event (macOS WebviewDrag, Linux GTK, Windows WebView2) to
// the main workbench frontend.
type mainWindowFileDropPayload struct {
	Files   []string          `json:"files"`
	X       int               `json:"x"`
	Y       int               `json:"y"`
	Target  string            `json:"target,omitempty"`
	ID      string            `json:"id,omitempty"`
	Classes []string          `json:"classes,omitempty"`
	Attrs   map[string]string `json:"attrs,omitempty"`
}

func buildMainWindowFileDropPayload(files []string, details *application.DropTargetDetails) (mainWindowFileDropPayload, bool) {
	cleaned := make([]string, 0, len(files))
	seen := make(map[string]struct{}, len(files))
	for _, raw := range files {
		path := strings.TrimSpace(raw)
		if path == "" {
			continue
		}
		if _, dup := seen[path]; dup {
			continue
		}
		seen[path] = struct{}{}
		cleaned = append(cleaned, path)
	}
	if len(cleaned) == 0 {
		return mainWindowFileDropPayload{}, false
	}

	payload := mainWindowFileDropPayload{
		Files: cleaned,
		X:     -1,
		Y:     -1,
	}
	if details != nil {
		payload.X = details.X
		payload.Y = details.Y
		payload.ID = details.ElementID
		if len(details.ClassList) > 0 {
			payload.Classes = append([]string(nil), details.ClassList...)
		}
		if len(details.Attributes) > 0 {
			payload.Attrs = make(map[string]string, len(details.Attributes))
			for k, v := range details.Attributes {
				payload.Attrs[k] = v
			}
			payload.Target = strings.TrimSpace(details.Attributes["data-file-drop-target"])
		}
	}
	return payload, true
}

func registerMainWindowFileDrop(win *application.WebviewWindow, emit func(name string, data any)) {
	if win == nil || emit == nil {
		return
	}
	win.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		if event == nil || event.Context() == nil {
			return
		}
		payload, ok := buildMainWindowFileDropPayload(
			event.Context().DroppedFiles(),
			event.Context().DropTargetDetails(),
		)
		if !ok {
			return
		}
		emit(mainWindowFilesDroppedEvent, payload)
	})
}
