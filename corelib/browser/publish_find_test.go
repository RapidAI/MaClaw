package browser

import (
	"encoding/json"
	"testing"
	"time"
)

func TestPublishListReadPositiveRequiresStructuralEvidence(t *testing.T) {
	spec := PublishSpec{PostURL: "https://www.xiaohongshu.com/explore/{id}"}
	if !publishListReadPositive(spec, publishListReadEvidence{
		URL:   "https://creator.xiaohongshu.com/new/note-manager",
		Links: []string{"https://www.xiaohongshu.com/explore/0123456789abcdef01234567"},
	}) {
		t.Fatal("a post-shaped row link is list-read evidence")
	}
	if publishListReadPositive(spec, publishListReadEvidence{
		URL:   "https://creator.xiaohongshu.com/login",
		Login: true,
		Links: []string{"https://www.xiaohongshu.com/explore/0123456789abcdef01234567"},
	}) {
		t.Fatal("a login page must never be negative-list evidence")
	}
	if !publishListReadPositive(spec, publishListReadEvidence{
		URL:    "https://creator.xiaohongshu.com/new/note-manager",
		Manage: true,
		Empty:  true,
	}) {
		t.Fatal("a management empty state is list-read evidence")
	}
	if publishListReadPositive(spec, publishListReadEvidence{
		URL:    "https://creator.xiaohongshu.com/new/note-manager",
		Manage: true,
	}) {
		t.Fatal("management words alone do not prove the list rendered")
	}
	if publishListReadPositive(spec, publishListReadEvidence{URL: "about:blank"}) {
		t.Fatal("a blank page is not list-read evidence")
	}
	specWithID := PublishSpec{
		PostURL: "https://www.xiaohongshu.com/explore/{id}",
		VerifyURL: "https://creator.xiaohongshu.com/new/note-manager",
	}
	if !publishListReadPositive(specWithID, publishListReadEvidence{
		URL:     "https://creator.xiaohongshu.com/new/note-manager",
		Manage:  true,
		AttrIDs: []string{"6b2c7819000000000c00cf05"},
	}) {
		t.Fatal("a rendered SPA post list with post-id data attributes is structural list-read evidence")
	}
	if publishListReadPositive(specWithID, publishListReadEvidence{
		URL:     "https://creator.xiaohongshu.com/new/note-manager",
		Manage:  true,
		AttrIDs: []string{"not-a-post-id"},
	}) {
		t.Fatal("non-matching data attributes must not count as list-read evidence")
	}
}

func TestListTitleHitRejectsADifferentContinuation(t *testing.T) {
	want := "每日论文综述：2026-11-15 Transformer"
	other := "每日论文综述：2026-11-14 旧模型"
	if clipRunes(want, 12) != clipRunes(other, 12) {
		t.Fatal("fixture does not share the 12-character list key")
	}
	if listTitleHit(want, other) {
		t.Fatal("the other day matched")
	}
	if !listTitleHit(want, want) {
		t.Fatal("exact title")
	}
	if !listTitleHit(want, want+" 审核中") {
		t.Fatal("title plus a status")
	}
	if !listTitleHit(want, "每日论文综述：2026-11-15…") {
		t.Fatal("truncated right title")
	}
	if listTitleHit(want, "每日论文综述：2026-11-14…") {
		t.Fatal("truncated other day")
	}
	if listTitleHit("综述", "论文综述精选") {
		t.Fatal("a short title matched inside a different one")
	}
	if !listTitleHit("综述", "综述") {
		t.Fatal("short exact title")
	}
}

type publishAPIFakeDriver struct{ answer string }

func (d publishAPIFakeDriver) Send(method string, params interface{}) (json.RawMessage, error) {
	if method != "Runtime.evaluate" {
		return json.RawMessage(`{}`), nil
	}
	v, _ := json.Marshal(d.answer)
	return json.RawMessage(`{"result":{"value":` + string(v) + `}}`), nil
}
func (d publishAPIFakeDriver) ArmChooser([]string) error               { return nil }
func (d publishAPIFakeDriver) WaitChooser(time.Duration) (bool, error) { return false, nil }
func (d publishAPIFakeDriver) DisarmChooser()                          {}

func TestPublishAPIReadRequiresARealListAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		answer string
		read   bool
	}{
		"valid empty list": {`{"found":false,"status":200,"arrays":1}`, true},
		"login status":     {`{"found":false,"status":401,"arrays":1}`, false},
		"error object":     {`{"found":false,"status":200,"arrays":0}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := &publishRun{d: publishAPIFakeDriver{answer: tc.answer}, spec: PublishSpec{VerifyAPI: "https://example.com/list", StepBudget: time.Millisecond}, rep: &PublishReport{}}
			_, read, err := p.checkAPIState("标题")
			if err == nil {
				t.Fatal("the fixture must not find the post")
			}
			if read != tc.read {
				t.Fatalf("apiRead=%v want %v", read, tc.read)
			}
		})
	}
}
