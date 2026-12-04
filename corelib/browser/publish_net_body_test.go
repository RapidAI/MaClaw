package browser

import (
	"encoding/json"
	"regexp"
	"testing"
	"time"
)

func TestSubmitBodyMarkerSeparatesPublishFromDraftOnTheSameEndpoint(t *testing.T) {
	re := regexp.MustCompile(`(?i)"(?:status|pubStatus|pub_status)"\s*:\s*(?:0|"0"|"publish"|"published")`)
	tr := &netTracker{submitBodyRe: []*regexp.Regexp{re}}
	base := time.Now()
	tr.log = append(tr.log, netWrite{at: base, path: "/saveArticle", kind: netKindWrite})
	since := base.Add(time.Millisecond)
	draftBody := `{"title":"x","status":2}`
	publishBody := `{"title":"x","status":0}`
	tr.log = append(tr.log,
		netWrite{at: since.Add(time.Millisecond), path: "/saveArticle", kind: netKindWrite, submitMarked: tr.submitBodyMatch(draftBody)},
		netWrite{at: since.Add(2 * time.Millisecond), path: "/saveArticle", kind: netKindWrite, submitMarked: tr.submitBodyMatch(publishBody)},
	)
	if got := len(tr.submitWritesSince(since)); got != 1 {
		t.Fatalf("submit writes %d", got)
	}
	if got := tr.draftWritesSince(since); got != 1 {
		t.Fatalf("draft writes %d", got)
	}
	if !tr.submitBodyMatch(`{"pubStatus":"publish"}`) {
		t.Fatal("publish marker not matched")
	}
}

func TestNetworkRequestPostDataMarksThePublishWrite(t *testing.T) {
	re := regexp.MustCompile(`"status"\s*:\s*0`)
	tr := &netTracker{open: map[string]string{}, submitBodyRe: []*regexp.Regexp{re}}
	tr.on(CDPEvent{Method: "Network.requestWillBeSent", Params: json.RawMessage(`{"requestId":"1","type":"XHR","request":{"method":"POST","url":"https://x.test/saveArticle","postData":"{\"title\":\"x\",\"status\":0}"}}`)})
	if len(tr.log) != 1 || !tr.log[0].submitMarked {
		t.Fatalf("postData not marked: %+v", tr.log)
	}
}
