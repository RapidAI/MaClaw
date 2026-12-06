package browser

import (
	"regexp"
	"testing"
	"time"
)

// The editor's draft save answers with the article id, exactly like the
// publish write does (CSDN, 2026-12-06: the bot turned the draft id into
// a "published" post that never existed). A site that declares what its
// publish write looks like is the only one that can tell the two apart, so
// only a write that matches the declaration is evidence.
func TestEvidenceSinceIgnoresAnUnmarkedWrite(t *testing.T) {
	tr := &netTracker{submitBodyRe: []*regexp.Regexp{regexp.MustCompile("status")}}
	now := time.Now()
	tr.log = []netWrite{{
		at:     now.Add(time.Second),
		kind:   netKindWrite,
		path:   "/mp_blog/creation/save",
		ok:     true,
		postID: "171927537",
		answer: "{}",
	}}
	if id, _ := tr.evidenceSince(now); id != "" {
		t.Fatalf("a draft save answered as a publication: id=%q", id)
	}
	if n := tr.draftWritesSince(now); n != 1 {
		t.Fatalf("draft writes = %d, want 1", n)
	}
	if got := tr.publicationWritesSince(now); len(got) != 0 {
		t.Fatalf("an unmarked write counted as a publication: %+v", got)
	}
	tr.log = append(tr.log, netWrite{
		at:           now.Add(2 * time.Second),
		kind:         netKindWrite,
		path:         "/mp_blog/creation/save",
		ok:           true,
		submitMarked: true,
		postID:       "171927537",
	})
	if id, _ := tr.evidenceSince(now); id != "171927537" {
		t.Fatalf("the marked publish write is not evidence: %q", id)
	}
}

// A site without a declaration keeps the old rule: any write that can be
// a submission answers with an id.
func TestEvidenceSinceKeepsTheOldRuleWithoutADeclaration(t *testing.T) {
	tr := &netTracker{}
	now := time.Now()
	tr.log = []netWrite{{at: now.Add(time.Second), kind: netKindWrite, path: "/api/publish", ok: true, postID: "777001"}}
	if id, _ := tr.evidenceSince(now); id != "777001" {
		t.Fatalf("evidence = %q, want 777001", id)
	}
}
