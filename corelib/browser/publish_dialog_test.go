package browser

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"
)

// dialogDriver freezes every evaluate (as a page behind a JavaScript dialog
// does) and records how the run settles the dialog.
type dialogDriver struct {
	mu     sync.Mutex
	accept []bool
}

func (d *dialogDriver) Send(method string, params interface{}) (json.RawMessage, error) {
	if method == "Page.handleJavaScriptDialog" {
		if m, ok := params.(map[string]interface{}); ok {
			if a, ok := m["accept"].(bool); ok {
				d.mu.Lock()
				d.accept = append(d.accept, a)
				d.mu.Unlock()
			}
		}
		return json.RawMessage(`{}`), nil
	}
	if method == "Runtime.evaluate" {
		select {} // a frozen page never answers
	}
	return json.RawMessage(`{}`), nil
}

func (d *dialogDriver) ArmChooser([]string) error               { return nil }
func (d *dialogDriver) WaitChooser(time.Duration) (bool, error) { return false, nil }
func (d *dialogDriver) DisarmChooser()                          {}

func (d *dialogDriver) settled(t *testing.T) bool {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		n := len(d.accept)
		d.mu.Unlock()
		if n > 0 {
			d.mu.Lock()
			a := d.accept[0]
			d.mu.Unlock()
			return a
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the run never settled the frozen page's dialog")
	return false
}

// A beforeunload that opens before the submit click is a navigation the run
// did not ask for: cancelling it keeps the unsubmitted writing. After the
// click — or against the run's own deliberate navigation — leaving is the
// intent, so the dialog is accepted (CSDN 2026-11-30: the dirty editor's
// Leave-site dialog froze the publish behind the open panel).
func TestPublishDialogDirectionFollowsTheRunPhase(t *testing.T) {
	d := &dialogDriver{}
	p := &publishRun{d: d, rep: &PublishReport{}}
	if _, err := p.evalWithin("1", 50*time.Millisecond); err == nil {
		t.Fatal("a frozen page must not answer")
	}
	if accept := d.settled(t); accept {
		t.Fatal("before the submit click the dialog must be cancelled, keeping the unsubmitted editor")
	}

	d2 := &dialogDriver{}
	p2 := &publishRun{d: d2, rep: &PublishReport{}}
	p2.submitClicked.Store(true)
	_, _ = p2.evalWithin("1", 50*time.Millisecond)
	if accept := d2.settled(t); !accept {
		t.Fatal("after the submit click the dialog is the success navigation and must be accepted")
	}

	d3 := &dialogDriver{}
	p3 := &publishRun{d: d3, rep: &PublishReport{}}
	p3.navIntent.Add(1)
	_, _ = p3.evalWithin("1", 50*time.Millisecond)
	if accept := d3.settled(t); !accept {
		t.Fatal("the run's own deliberate navigation must not be blocked by the dialog")
	}
}

func TestUploadGatedEditorIsNotASignInWall(t *testing.T) {
	err := fmt.Errorf("no title field found; pass title_selector")
	// No files passed, but the page offers upload inputs: the editor is
	// gated behind the first upload (xiaohongshu), not a login wall.
	if !uploadGatedEditor(PublishSpec{}, err, 1) {
		t.Fatal("file inputs plus a missing title field is an upload-gated editor")
	}
	// Pictures already passed: the pipeline uploads first, so the missing
	// title pre-upload is normal ordering, not this error path.
	if uploadGatedEditor(PublishSpec{Files: []string{"a.png"}}, err, 1) {
		t.Fatal("a run carrying pictures is not upload-gated")
	}
	// No file inputs on the page: nothing suggests an upload-gated editor.
	if uploadGatedEditor(PublishSpec{}, err, 0) {
		t.Fatal("no file inputs means no upload gate evidence")
	}
	if uploadGatedEditor(PublishSpec{}, fmt.Errorf("page did not answer"), 2) {
		t.Fatal("a frozen page is not an upload gate")
	}
}

func TestXiaohongshuProfileMarksImagesAsTheNote(t *testing.T) {
	// The gallery refusal at the desktop layer reads ImageMode off the
	// embedded profile: the chain profile-load -> host match -> Apply must
	// survive, or an imageless xhs publish is refused by nothing.
	prof := ProfileForURL("https://creator.xiaohongshu.com/publish/publish?from=menu")
	if prof == nil {
		t.Fatal("no profile for the xhs editor")
	}
	if prof.ImageMode != "gallery" {
		t.Fatalf("xhs image mode %q, want gallery", prof.ImageMode)
	}
	var spec PublishSpec
	prof.Apply(&spec)
	if spec.ImageMode != "gallery" {
		t.Fatal("Apply did not carry the gallery image mode into the spec")
	}
	if len(spec.ImageTabTexts) == 0 {
		t.Fatal("the image tab texts did not apply")
	}
}
