package slack

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGatewaySkipsMessagesAlreadyInHistory(t *testing.T) {
	ts := fmt.Sprintf("%d.000000", time.Now().Add(-30*time.Second).Unix())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth.test":
			_, _ = io.WriteString(w, `{"ok":true,"user_id":"UBOT"}`)
		case "/conversations.list":
			_, _ = io.WriteString(w, `{"ok":true,"channels":[{"id":"D1"}]}`)
		case "/conversations.history":
			_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"`+ts+`","user":"U2","text":"already there"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	got := make(chan IncomingMessage, 1)
	gw := NewGateway("xoxb-test", "", func(msg IncomingMessage) {
		select {
		case got <- msg:
		default:
		}
	})
	gw.apiBase = srv.URL
	gw.pollEvery = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer gw.Stop()

	select {
	case msg := <-got:
		t.Fatalf("replayed history = %#v", msg)
	case <-time.After(250 * time.Millisecond):
	}
}

func TestGatewayDeliversNewDirectMessage(t *testing.T) {
	ts := fmt.Sprintf("%d.000000", time.Now().Add(time.Minute).Unix())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer xoxb-test" {
			t.Errorf("auth = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth.test":
			_, _ = io.WriteString(w, `{"ok":true,"user_id":"UBOT"}`)
		case "/conversations.list":
			_, _ = io.WriteString(w, `{"ok":true,"channels":[{"id":"D1"}]}`)
		case "/conversations.history":
			_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"`+ts+`","user":"U2","text":"hello &amp; slack"},{"ts":"1.000000","user":"UOLD","text":"old"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	got := make(chan IncomingMessage, 1)
	gw := NewGateway("xoxb-test", "", func(msg IncomingMessage) {
		select {
		case got <- msg:
		default:
		}
	})
	gw.apiBase = srv.URL
	gw.pollEvery = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer gw.Stop()

	select {
	case msg := <-got:
		if msg.ChannelID != "D1" || msg.UserID != "U2" || msg.Text != "hello & slack" {
			t.Fatalf("msg = %#v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for slack message")
	}
}

func TestGatewayKeepsWatermarksPerChannel(t *testing.T) {
	newer := fmt.Sprintf("%d.000000", time.Now().Add(2*time.Minute).Unix())
	older := fmt.Sprintf("%d.000000", time.Now().Add(30*time.Second).Unix())
	var d1 atomic.Int32
	var d2 atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth.test":
			_, _ = io.WriteString(w, `{"ok":true,"user_id":"UBOT"}`)
		case "/conversations.list":
			_, _ = io.WriteString(w, `{"ok":true,"channels":[{"id":"D1"},{"id":"D2"}]}`)
		case "/conversations.history":
			switch r.URL.Query().Get("channel") {
			case "D1":
				if d1.Add(1) == 1 {
					_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"1.000000","user":"UOLD","text":"old"}]}`)
					return
				}
				_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"`+newer+`","user":"U2","text":"from-d1"}]}`)
			case "D2":
				n := d2.Add(1)
				if n == 1 {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				if n == 2 {
					_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"1.000000","user":"UOLD","text":"old"}]}`)
					return
				}
				_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"`+older+`","user":"U3","text":"from-d2"}]}`)
			default:
				_, _ = io.WriteString(w, `{"ok":true,"messages":[]}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var mu sync.Mutex
	got := map[string]IncomingMessage{}
	gw := NewGateway("xoxb-test", "", func(msg IncomingMessage) {
		mu.Lock()
		got[msg.Text] = msg
		mu.Unlock()
	})
	gw.apiBase = srv.URL
	gw.pollEvery = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer gw.Stop()

	deadline := time.After(2 * time.Second)
	for {
		mu.Lock()
		_, ok1 := got["from-d1"]
		_, ok2 := got["from-d2"]
		mu.Unlock()
		if ok1 && ok2 {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("messages = %#v", got)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestGatewayDeliversThreadReply(t *testing.T) {
	replyTS := fmt.Sprintf("%d.000000", time.Now().Add(time.Minute).Unix())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth.test":
			_, _ = io.WriteString(w, `{"ok":true,"user_id":"UBOT"}`)
		case "/conversations.list":
			_, _ = io.WriteString(w, `{"ok":true,"channels":[{"id":"D1"}]}`)
		case "/conversations.history":
			if r.URL.Query().Get("oldest") == "" {
				_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"10.000000","user":"U2","text":"parent","reply_count":1}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"messages":[]}`)
		case "/conversations.replies":
			_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"10.000000","thread_ts":"10.000000","user":"U2","text":"parent"},{"ts":"`+replyTS+`","thread_ts":"10.000000","user":"U2","text":"thread reply"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	got := make(chan IncomingMessage, 1)
	gw := NewGateway("xoxb-test", "", func(msg IncomingMessage) {
		select {
		case got <- msg:
		default:
		}
	})
	gw.apiBase = srv.URL
	gw.pollEvery = 20 * time.Millisecond
	gw.threadScanEvery = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer gw.Stop()

	select {
	case msg := <-got:
		if msg.ChannelID != "D1" || msg.Text != "thread reply" || msg.ThreadTS != "10.000000" {
			t.Fatalf("msg = %#v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for thread reply")
	}
}

func TestGatewayDeliversThreadReplyBesideNewerTopLevel(t *testing.T) {
	replyTS := fmt.Sprintf("%d.000000", time.Now().Add(30*time.Second).Unix())
	topTS := fmt.Sprintf("%d.000000", time.Now().Add(2*time.Minute).Unix())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth.test":
			_, _ = io.WriteString(w, `{"ok":true,"user_id":"UBOT"}`)
		case "/conversations.list":
			_, _ = io.WriteString(w, `{"ok":true,"channels":[{"id":"D1"}]}`)
		case "/conversations.history":
			if r.URL.Query().Get("oldest") == "" {
				_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"10.000000","user":"U2","text":"parent","reply_count":1}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"`+topTS+`","user":"U2","text":"top"}]}`)
		case "/conversations.replies":
			_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"10.000000","thread_ts":"10.000000","user":"U2","text":"parent"},{"ts":"`+replyTS+`","thread_ts":"10.000000","user":"U2","text":"thread reply"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var mu sync.Mutex
	got := map[string]IncomingMessage{}
	gw := NewGateway("xoxb-test", "", func(msg IncomingMessage) {
		mu.Lock()
		got[msg.Text] = msg
		mu.Unlock()
	})
	gw.apiBase = srv.URL
	gw.pollEvery = 20 * time.Millisecond
	gw.threadScanEvery = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer gw.Stop()

	deadline := time.After(2 * time.Second)
	for {
		mu.Lock()
		top, okTop := got["top"]
		reply, okReply := got["thread reply"]
		mu.Unlock()
		if okTop && okReply {
			if top.ThreadTS != "" || reply.ThreadTS != "10.000000" || reply.TS != replyTS {
				t.Fatalf("top = %#v reply = %#v", top, reply)
			}
			return
		}
		select {
		case <-deadline:
			t.Fatalf("messages = %#v", got)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestGatewayDeliversThreadReplyAfterHistoryMoves(t *testing.T) {
	replyTS := fmt.Sprintf("%d.000000", time.Now().Add(30*time.Second).Unix())
	topTS := fmt.Sprintf("%d.000000", time.Now().Add(2*time.Minute).Unix())
	var parentLists atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth.test":
			_, _ = io.WriteString(w, `{"ok":true,"user_id":"UBOT"}`)
		case "/conversations.list":
			_, _ = io.WriteString(w, `{"ok":true,"channels":[{"id":"D1"}]}`)
		case "/conversations.history":
			if r.URL.Query().Get("oldest") == "" {
				count := 0
				if parentLists.Add(1) > 1 {
					count = 1
				}
				_, _ = io.WriteString(w, fmt.Sprintf(`{"ok":true,"messages":[{"ts":"10.000000","user":"U2","text":"parent","reply_count":%d}]}`, count))
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"`+topTS+`","user":"U2","text":"top"}]}`)
		case "/conversations.replies":
			oldest := r.URL.Query().Get("oldest")
			if oldest != "" && !slackTSAfter(replyTS, oldest) {
				_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"10.000000","thread_ts":"10.000000","user":"U2","text":"parent"}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"10.000000","thread_ts":"10.000000","user":"U2","text":"parent"},{"ts":"`+replyTS+`","thread_ts":"10.000000","user":"U2","text":"thread reply"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var mu sync.Mutex
	got := map[string]IncomingMessage{}
	gw := NewGateway("xoxb-test", "", func(msg IncomingMessage) {
		mu.Lock()
		got[msg.Text] = msg
		mu.Unlock()
	})
	gw.apiBase = srv.URL
	gw.pollEvery = 20 * time.Millisecond
	gw.threadScanEvery = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer gw.Stop()

	deadline := time.After(2 * time.Second)
	for {
		mu.Lock()
		_, okTop := got["top"]
		reply, okReply := got["thread reply"]
		mu.Unlock()
		if okTop && okReply {
			if reply.TS != replyTS || reply.ThreadTS != "10.000000" {
				t.Fatalf("reply = %#v", reply)
			}
			return
		}
		select {
		case <-deadline:
			mu.Lock()
			defer mu.Unlock()
			t.Fatalf("messages = %#v", got)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestGatewayDoesNotSealATruncatedReplyPage(t *testing.T) {
	base := time.Now().Add(time.Minute).Unix()
	var calls atomic.Int32
	var oldestMu sync.Mutex
	var oldest []string
	page := replyPageJSON(base, 50, false)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/conversations.history":
			_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"10.000000","user":"U2","text":"parent","reply_count":80}]}`)
		case "/conversations.replies":
			calls.Add(1)
			oldestMu.Lock()
			oldest = append(oldest, r.URL.Query().Get("oldest"))
			oldestMu.Unlock()
			_, _ = io.WriteString(w, page)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	gw := NewGateway("xoxb-test", "UBOT", nil)
	gw.apiBase = srv.URL
	gw.startedAt = slackTSNowOffset(-initialLookback)
	gw.threadScanEvery = time.Hour
	ctx := context.Background()
	if err := gw.consumeThreadReplies(ctx, "D1", gw.threadCursorOf("D1")); err != nil {
		t.Fatal(err)
	}
	if got := gw.replyCount("D1\x0010.000000"); got != 0 {
		t.Fatalf("reply count = %d, truncated page sealed the parent", got)
	}
	gw.mu.Lock()
	gw.threadScanAt["D1"] = time.Time{}
	gw.mu.Unlock()
	if err := gw.consumeThreadReplies(ctx, "D1", gw.threadCursorOf("D1")); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("replies calls = %d, want the parent scanned again", got)
	}
	oldestMu.Lock()
	defer oldestMu.Unlock()
	if len(oldest) != 2 || !slackTSAfter(oldest[1], oldest[0]) {
		t.Fatalf("oldest = %#v", oldest)
	}
}

func TestGatewaySealsAFullReplyPageWhenSlackSaysItIsComplete(t *testing.T) {
	base := time.Now().Add(time.Minute).Unix()
	var calls atomic.Int32
	page := replyPageJSON(base, 50, true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/conversations.history":
			_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"10.000000","user":"U2","text":"parent","reply_count":50}]}`)
		case "/conversations.replies":
			calls.Add(1)
			_, _ = io.WriteString(w, page)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	gw := NewGateway("xoxb-test", "UBOT", nil)
	gw.apiBase = srv.URL
	gw.startedAt = slackTSNowOffset(-initialLookback)
	gw.threadScanEvery = time.Hour
	ctx := context.Background()
	if err := gw.consumeThreadReplies(ctx, "D1", gw.threadCursorOf("D1")); err != nil {
		t.Fatal(err)
	}
	if got := gw.replyCount("D1\x0010.000000"); got != 50 {
		t.Fatalf("reply count = %d, complete page was not sealed", got)
	}
	gw.mu.Lock()
	gw.threadScanAt["D1"] = time.Time{}
	gw.mu.Unlock()
	if err := gw.consumeThreadReplies(ctx, "D1", gw.threadCursorOf("D1")); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("replies calls = %d, sealed parent was fetched again", got)
	}
}

func replyPageJSON(base int64, n int, complete bool) string {
	var b strings.Builder
	b.WriteString(`{"ok":true`)
	if complete {
		b.WriteString(`,"has_more":false`)
	}
	b.WriteString(`,"messages":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"ts":"%d.%06d","thread_ts":"10.000000","user":"U2","text":"r%d"}`, base, i, i)
	}
	b.WriteString(`]}`)
	return b.String()
}

func TestGatewayDeliversAReplyWhenTheCountDoesNotGrow(t *testing.T) {
	var phase atomic.Int32
	var fetches atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/conversations.history":
			latest := "20.000000"
			if phase.Load() > 0 {
				latest = "40.000000"
			}
			_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"10.000000","user":"U2","text":"parent","reply_count":1,"latest_reply":"`+latest+`"}]}`)
		case "/conversations.replies":
			fetches.Add(1)
			replyTS, text := "20.000000", "first reply"
			if phase.Load() > 0 {
				replyTS, text = "40.000000", "replaced reply"
			}
			_, _ = io.WriteString(w, `{"ok":true,"has_more":false,"messages":[`+
				`{"ts":"10.000000","thread_ts":"10.000000","user":"U2","text":"parent"},`+
				`{"ts":"`+replyTS+`","thread_ts":"10.000000","user":"U2","text":"`+text+`"}`+
				`]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var mu sync.Mutex
	got := map[string]int{}
	gw := NewGateway("xoxb-test", "UBOT", func(msg IncomingMessage) {
		mu.Lock()
		got[msg.Text]++
		mu.Unlock()
	})
	gw.apiBase = srv.URL
	gw.startedAt = "1.000000"
	gw.threadScanEvery = time.Hour
	ctx := context.Background()
	floor := gw.threadCursorOf("D1")
	if err := gw.consumeThreadReplies(ctx, "D1", floor); err != nil {
		t.Fatal(err)
	}
	waitForSlackText(t, &mu, got, "first reply")
	phase.Store(1)
	gw.mu.Lock()
	gw.threadScanAt["D1"] = time.Time{}
	gw.mu.Unlock()
	if err := gw.consumeThreadReplies(ctx, "D1", floor); err != nil {
		t.Fatal(err)
	}
	waitForSlackText(t, &mu, got, "replaced reply")
	gw.mu.Lock()
	gw.threadScanAt["D1"] = time.Time{}
	gw.mu.Unlock()
	if err := gw.consumeThreadReplies(ctx, "D1", floor); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got["first reply"] != 1 || got["replaced reply"] != 1 {
		t.Fatalf("deliveries = %#v", got)
	}
	if fetches.Load() != 2 {
		t.Fatalf("replies fetches = %d, want the replacement once and then silence", fetches.Load())
	}
}

func TestGatewayKeepsAThreadReplyWhenAnotherThreadFails(t *testing.T) {
	var olderAttempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/conversations.history":
			// Newest parent first, so a shared cursor would move to its reply
			// before the older thread is read.
			_, _ = io.WriteString(w, `{"ok":true,"messages":[`+
				`{"ts":"200.000000","user":"U2","text":"newer parent","reply_count":1},`+
				`{"ts":"100.000000","user":"U2","text":"older parent","reply_count":1}`+
				`]}`)
		case "/conversations.replies":
			switch r.URL.Query().Get("ts") {
			case "200.000000":
				_, _ = io.WriteString(w, `{"ok":true,"has_more":false,"messages":[`+
					`{"ts":"200.000000","thread_ts":"200.000000","user":"U2","text":"newer parent"},`+
					`{"ts":"300.000000","thread_ts":"200.000000","user":"U2","text":"newer thread"}`+
					`]}`)
			case "100.000000":
				if olderAttempts.Add(1) == 1 {
					http.Error(w, "unavailable", http.StatusInternalServerError)
					return
				}
				_, _ = io.WriteString(w, `{"ok":true,"has_more":false,"messages":[`+
					`{"ts":"100.000000","thread_ts":"100.000000","user":"U2","text":"older parent"},`+
					`{"ts":"150.000000","thread_ts":"100.000000","user":"U2","text":"older thread"}`+
					`]}`)
			default:
				http.NotFound(w, r)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var mu sync.Mutex
	got := map[string]int{}
	gw := NewGateway("xoxb-test", "UBOT", func(msg IncomingMessage) {
		mu.Lock()
		got[msg.Text]++
		mu.Unlock()
	})
	gw.apiBase = srv.URL
	gw.startedAt = "1.000000"
	gw.threadScanEvery = time.Hour
	ctx := context.Background()
	floor := gw.threadCursorOf("D1")
	if err := gw.consumeThreadReplies(ctx, "D1", floor); err == nil {
		t.Fatal("the failed thread did not surface")
	}
	waitForSlackText(t, &mu, got, "newer thread")
	if err := gw.consumeThreadReplies(ctx, "D1", floor); err != nil {
		t.Fatal(err)
	}
	waitForSlackText(t, &mu, got, "older thread")
	mu.Lock()
	defer mu.Unlock()
	if got["newer thread"] != 1 || got["older thread"] != 1 {
		t.Fatalf("deliveries = %#v", got)
	}
	if olderAttempts.Load() != 2 {
		t.Fatalf("older thread fetches = %d", olderAttempts.Load())
	}
}

func waitForSlackText(t *testing.T, mu *sync.Mutex, got map[string]int, text string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		mu.Lock()
		n := got[text]
		mu.Unlock()
		if n > 0 {
			return
		}
		select {
		case <-deadline:
			mu.Lock()
			defer mu.Unlock()
			t.Fatalf("missing %s, deliveries = %#v", text, got)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestGatewayKeepsAReplyOnAParentThatLeftTheRecentWindow(t *testing.T) {
	var phase atomic.Int32
	var repliesA atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/conversations.history":
			q := r.URL.Query()
			if q.Get("inclusive") == "true" {
				if q.Get("oldest") != "10.000000" {
					_, _ = io.WriteString(w, `{"ok":true,"messages":[]}`)
					return
				}
				_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"10.000000","user":"U2","text":"parent A","reply_count":1,"latest_reply":"11.000000"}]}`)
				return
			}
			if phase.Load() == 0 {
				_, _ = io.WriteString(w, `{"ok":true,"messages":[`+
					`{"ts":"30.000000","user":"U2","text":"parent B","reply_count":0},`+
					`{"ts":"10.000000","user":"U2","text":"parent A","reply_count":0}`+
					`]}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"30.000000","user":"U2","text":"parent B","reply_count":1,"latest_reply":"40.000000"}]}`)
		case "/conversations.replies":
			switch r.URL.Query().Get("ts") {
			case "10.000000":
				repliesA.Add(1)
				_, _ = io.WriteString(w, `{"ok":true,"has_more":false,"messages":[`+
					`{"ts":"10.000000","thread_ts":"10.000000","user":"U2","text":"parent A"},`+
					`{"ts":"11.000000","thread_ts":"10.000000","user":"U2","text":"old thread reply"}`+
					`]}`)
			case "30.000000":
				_, _ = io.WriteString(w, `{"ok":true,"has_more":false,"messages":[`+
					`{"ts":"30.000000","thread_ts":"30.000000","user":"U2","text":"parent B"},`+
					`{"ts":"40.000000","thread_ts":"30.000000","user":"U2","text":"new thread reply"}`+
					`]}`)
			default:
				http.NotFound(w, r)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var mu sync.Mutex
	got := map[string]int{}
	gw := NewGateway("xoxb-test", "UBOT", func(msg IncomingMessage) {
		mu.Lock()
		got[msg.Text]++
		mu.Unlock()
	})
	gw.apiBase = srv.URL
	gw.startedAt = "1.000000"
	gw.threadScanEvery = time.Hour
	ctx := context.Background()
	floor := gw.threadCursorOf("D1")
	if err := gw.consumeThreadReplies(ctx, "D1", floor); err != nil {
		t.Fatal(err)
	}
	phase.Store(1)
	gw.mu.Lock()
	gw.threadScanAt["D1"] = time.Time{}
	gw.mu.Unlock()
	if err := gw.consumeThreadReplies(ctx, "D1", floor); err != nil {
		t.Fatal(err)
	}
	waitForSlackText(t, &mu, got, "old thread reply")
	waitForSlackText(t, &mu, got, "new thread reply")
	gw.mu.Lock()
	gw.threadScanAt["D1"] = time.Time{}
	gw.mu.Unlock()
	if err := gw.consumeThreadReplies(ctx, "D1", floor); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got["old thread reply"] != 1 || got["new thread reply"] != 1 {
		t.Fatalf("deliveries = %#v", got)
	}
	if repliesA.Load() != 1 {
		t.Fatalf("parent A replies fetches = %d", repliesA.Load())
	}
}

func TestGatewayRegistersAParentNamedOnlyByAThreadBroadcast(t *testing.T) {
	const broadcast = `{"subtype":"thread_broadcast","ts":"40.000000","thread_ts":"10.000000","user":"U2","text":"also send this"}`
	for _, livePage := range []bool{false, true} {
		name := "history page"
		if livePage {
			name = "newest page"
		}
		t.Run(name, func(t *testing.T) {
			var replies atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/conversations.list":
					_, _ = io.WriteString(w, `{"ok":true,"channels":[{"id":"D1"}]}`)
				case "/conversations.history":
					q := r.URL.Query()
					if q.Get("inclusive") == "true" {
						if q.Get("oldest") != "10.000000" {
							_, _ = io.WriteString(w, `{"ok":true,"messages":[]}`)
							return
						}
						_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"10.000000","user":"U2","text":"parent A","reply_count":1,"latest_reply":"40.000000"}]}`)
						return
					}
					if q.Get("limit") == "20" {
						if livePage {
							_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"30.000000","user":"U2","text":"m1"}]}`)
							return
						}
						_, _ = io.WriteString(w, `{"ok":true,"messages":[`+broadcast+`]}`)
						return
					}
					if livePage {
						_, _ = io.WriteString(w, `{"ok":true,"messages":[`+broadcast+`]}`)
						return
					}
					_, _ = io.WriteString(w, `{"ok":true,"messages":[]}`)
				case "/conversations.replies":
					if r.URL.Query().Get("ts") != "10.000000" {
						http.NotFound(w, r)
						return
					}
					replies.Add(1)
					_, _ = io.WriteString(w, `{"ok":true,"has_more":false,"messages":[`+
						`{"ts":"10.000000","thread_ts":"10.000000","user":"U2","text":"parent A"},`+
						`{"subtype":"thread_broadcast","ts":"40.000000","thread_ts":"10.000000","user":"U2","text":"also send this"}`+
						`]}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			var mu sync.Mutex
			got := map[string]int{}
			gw := NewGateway("xoxb-test", "UBOT", func(msg IncomingMessage) {
				mu.Lock()
				got[msg.Text]++
				mu.Unlock()
			})
			gw.apiBase = srv.URL
			gw.startedAt = "1.000000"
			gw.threadScanEvery = time.Hour
			if err := gw.pollOnce(context.Background()); err != nil {
				t.Fatal(err)
			}
			waitForSlackText(t, &mu, got, "also send this")
			mu.Lock()
			defer mu.Unlock()
			if got["also send this"] != 1 {
				t.Fatalf("deliveries = %#v", got)
			}
			if replies.Load() != 1 {
				t.Fatalf("replies fetches = %d", replies.Load())
			}
		})
	}
}

func TestGatewayFinishesHistoryBeforeMovingTheWatermark(t *testing.T) {
	var page atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/conversations.list":
			_, _ = io.WriteString(w, `{"ok":true,"channels":[{"id":"D1"}]}`)
		case "/conversations.history":
			if r.URL.Query().Get("limit") != "20" {
				_, _ = io.WriteString(w, `{"ok":true,"messages":[]}`)
				return
			}
			n := int(page.Add(1))
			ts := 41 - n
			next := "more"
			if n >= 5 {
				ts = 21
				next = ""
			}
			fmt.Fprintf(w, `{"ok":true,"messages":[{"ts":"%d.000000","user":"U2","text":"m%d"}],"response_metadata":{"next_cursor":"%s"}}`, ts, n, next)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var mu sync.Mutex
	got := map[string]int{}
	gw := NewGateway("xoxb-test", "UBOT", func(msg IncomingMessage) {
		mu.Lock()
		got[msg.Text]++
		mu.Unlock()
	})
	gw.apiBase = srv.URL
	gw.startedAt = "1.000000"
	gw.threadScanEvery = time.Hour
	ctx := context.Background()
	if err := gw.pollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	waitForSlackText(t, &mu, got, "m1")
	waitForSlackText(t, &mu, got, "m4")
	if wm := gw.cursorOf("D1"); wm != "1.000000" {
		t.Fatalf("watermark = %q, the unread tail was skipped", wm)
	}
	if err := gw.pollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	waitForSlackText(t, &mu, got, "m5")
	if wm := gw.cursorOf("D1"); wm != "40.000000" {
		t.Fatalf("watermark = %q", wm)
	}
	mu.Lock()
	defer mu.Unlock()
	if got["m5"] != 1 || got["m1"] != 1 {
		t.Fatalf("deliveries = %#v", got)
	}
}

func TestGatewayFollowsHistoryCursorWhenAPageIsEmpty(t *testing.T) {
	var page atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/conversations.list":
			_, _ = io.WriteString(w, `{"ok":true,"channels":[{"id":"D1"}]}`)
		case "/conversations.history":
			if r.URL.Query().Get("limit") != "20" {
				_, _ = io.WriteString(w, `{"ok":true,"messages":[]}`)
				return
			}
			n := int(page.Add(1))
			switch n {
			case 1:
				_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"40.000000","user":"U2","text":"m1"}],"response_metadata":{"next_cursor":"c2"}}`)
			case 2:
				_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"39.000000","user":"U2","text":"m2"}],"response_metadata":{"next_cursor":"c3"}}`)
			case 3:
				_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"38.000000","user":"U2","text":"m3"}],"response_metadata":{"next_cursor":"c4"}}`)
			case 4:
				_, _ = io.WriteString(w, `{"ok":true,"messages":[],"response_metadata":{"next_cursor":"c5"}}`)
			default:
				_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"21.000000","user":"U2","text":"m5"}]}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var mu sync.Mutex
	got := map[string]int{}
	gw := NewGateway("xoxb-test", "UBOT", func(msg IncomingMessage) {
		mu.Lock()
		got[msg.Text]++
		mu.Unlock()
	})
	gw.apiBase = srv.URL
	gw.startedAt = "1.000000"
	gw.threadScanEvery = time.Hour
	ctx := context.Background()
	if err := gw.pollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	waitForSlackText(t, &mu, got, "m1")
	if wm := gw.cursorOf("D1"); wm != "1.000000" {
		t.Fatalf("watermark = %q, an empty page was treated as the end", wm)
	}
	if cur := gw.historyResume("D1"); cur != "c5" {
		t.Fatalf("resume = %q", cur)
	}
	if err := gw.pollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	waitForSlackText(t, &mu, got, "m5")
	if wm := gw.cursorOf("D1"); wm != "40.000000" {
		t.Fatalf("watermark = %q", wm)
	}
	mu.Lock()
	defer mu.Unlock()
	if got["m5"] != 1 || got["m1"] != 1 {
		t.Fatalf("deliveries = %#v", got)
	}
}

func TestGatewayReadsChannelsPastTheFirstListPages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/conversations.list" {
			http.NotFound(w, r)
			return
		}
		id, next := "C1", "c1"
		switch r.URL.Query().Get("cursor") {
		case "":
			id, next = "C1", "c1"
		case "c1":
			id, next = "C2", "c2"
		case "c2":
			id, next = "C3", "c3"
		case "c3":
			id, next = "C4", "c4"
		case "c4":
			id, next = "C5", "c5"
		case "c5":
			id, next = "C6", ""
		default:
			http.Error(w, "bad cursor", http.StatusInternalServerError)
			return
		}
		fmt.Fprintf(w, `{"ok":true,"channels":[{"id":"%s"}],"response_metadata":{"next_cursor":"%s"}}`, id, next)
	}))
	defer srv.Close()

	gw := NewGateway("xoxb-test", "UBOT", nil)
	gw.apiBase = srv.URL
	ctx := context.Background()
	if err := gw.refreshChannels(ctx); err != nil {
		t.Fatal(err)
	}
	gw.mu.Lock()
	first := append([]string{}, gw.channelIDs...)
	gw.channelsAt = time.Time{}
	gw.mu.Unlock()
	if joined := strings.Join(first, ","); joined != "C1,C2,C3,C4,C5" {
		t.Fatalf("first walk = %v", first)
	}
	if err := gw.refreshChannels(ctx); err != nil {
		t.Fatal(err)
	}
	gw.mu.Lock()
	second := append([]string{}, gw.channelIDs...)
	gw.channelsAt = time.Time{}
	gw.mu.Unlock()
	if joined := strings.Join(second, ","); joined != "C1,C2,C3,C4,C5,C6" {
		t.Fatalf("continued walk = %v", second)
	}
	if err := gw.refreshChannels(ctx); err != nil {
		t.Fatal(err)
	}
	gw.mu.Lock()
	defer gw.mu.Unlock()
	if joined := strings.Join(gw.channelIDs, ","); !strings.Contains(joined, "C6") || !strings.Contains(joined, "C1") {
		t.Fatalf("rewalk dropped a channel: %v", gw.channelIDs)
	}
}

func TestGatewayBacksOffWhenRateLimited(t *testing.T) {
	var lists atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth.test":
			_, _ = io.WriteString(w, `{"ok":true,"user_id":"UBOT"}`)
		case "/conversations.list":
			lists.Add(1)
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	gw := NewGateway("xoxb-test", "", nil)
	gw.apiBase = srv.URL
	gw.pollEvery = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	gw.Stop()
	if got := lists.Load(); got > 2 {
		t.Fatalf("list calls = %d, want backoff after the first 429", got)
	}
}

func TestGatewayStopsRetryingADeadToken(t *testing.T) {
	var lists atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth.test":
			_, _ = io.WriteString(w, `{"ok":true,"user_id":"UBOT"}`)
		case "/conversations.list":
			lists.Add(1)
			_, _ = io.WriteString(w, `{"ok":false,"error":"invalid_auth"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	gw := NewGateway("xoxb-test", "", nil)
	gw.apiBase = srv.URL
	gw.pollEvery = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	gw.Stop()
	if got := lists.Load(); got > 2 {
		t.Fatalf("list calls = %d, want a long pause after invalid_auth", got)
	}
	if gw.LastError() != "Slack 令牌已失效，请重新登录" {
		t.Fatalf("last error = %q", gw.LastError())
	}
}

func TestGatewaySurfacesMissingScope(t *testing.T) {
	var histories atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth.test":
			_, _ = io.WriteString(w, `{"ok":true,"user_id":"UBOT"}`)
		case "/conversations.list":
			_, _ = io.WriteString(w, `{"ok":true,"channels":[{"id":"D1"}]}`)
		case "/conversations.history":
			histories.Add(1)
			_, _ = io.WriteString(w, `{"ok":false,"error":"missing_scope"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	gw := NewGateway("xoxb-test", "", nil)
	gw.apiBase = srv.URL
	gw.pollEvery = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	gw.Stop()
	if got := histories.Load(); got > 2 {
		t.Fatalf("history calls = %d, want a long pause after missing_scope", got)
	}
	if gw.LastError() != "Slack 权限不足，请断开后重新登录" {
		t.Fatalf("last error = %q", gw.LastError())
	}
}

func TestSendTextPostsPlainChunks(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()

	gw := NewGateway("xoxb-test", "UBOT", nil)
	gw.apiBase = srv.URL
	text := strings.Repeat("a", slackTextLimit) + "\n" + strings.Repeat("b", 10)
	if err := gw.SendText(context.Background(), "D1", text); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(bodies) != 2 {
		t.Fatalf("posts = %d, bodies = %v", len(bodies), bodies)
	}
	for _, body := range bodies {
		if !strings.Contains(body, `"mrkdwn":false`) || strings.Contains(body, `"thread_ts"`) {
			t.Fatalf("body = %s", body)
		}
	}
	mu.Unlock()
	if err := gw.SendThreadText(context.Background(), "D1", "10.000000", "in thread"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	last := bodies[len(bodies)-1]
	mu.Unlock()
	if !strings.Contains(last, `"thread_ts":"10.000000"`) {
		t.Fatalf("thread body = %s", last)
	}
}

func TestSplitSlackTextKeepsShortMessages(t *testing.T) {
	if got := splitSlackText("hello"); len(got) != 1 || got[0] != "hello" {
		t.Fatalf("split = %#v", got)
	}
}
