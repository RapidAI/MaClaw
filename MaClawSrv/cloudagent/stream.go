package cloudagent

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

type livePart struct {
	Kind string `json:"kind"`
	Seq  uint64 `json:"seq"`
	Text string `json:"text"`
	Done bool   `json:"done,omitempty"`
}

type liveSnapshot struct {
	RequestID      string                  `json:"request_id"`
	SessionKey     string                  `json:"session_key"`
	ProjectPath    string                  `json:"project_path"`
	DisplayText    string                  `json:"display_text,omitempty"`
	Parts          []livePart              `json:"parts"`
	DeltaFrames    []json.RawMessage       `json:"delta_frames,omitempty"`
	StreamDone     bool                    `json:"stream_done"`
	Responded      bool                    `json:"responded"`
	StartedAt      int64                   `json:"started_at,omitempty"`
	Cursor         uint64                  `json:"cursor,omitempty"`
	Terminal       map[string]any          `json:"terminal,omitempty"`
	LocalFilePaths []string                `json:"local_file_paths,omitempty"`
	VisualPreviews []cloudVisualPreviewRef `json:"visual_previews,omitempty"`
	Workbench      map[string]any          `json:"workbench,omitempty"`
	Workflow       map[string]any          `json:"workflow,omitempty"`
}

// streamCoalesce batches consecutive token/thinking deltas before a viewer
// frame is posted. 25ms matches local GUI (20ms) and platform SSE (25ms)
// fluidity; the very first delta of a round flushes immediately for zero TTFT
// overhead. Tests set it to zero for synchronous per-call delivery.
var streamCoalesce = 25 * time.Millisecond

const (
	// streamCoalesceMaxBytes flushes buffered deltas early so long code blocks
	// stream smoothly without waiting for the coalesce timer.
	streamCoalesceMaxBytes = 2048
	// streamFramePayloadCap keeps every serialized viewer frame strictly under
	// Hub's 256 KiB single-frame limit so Hub 413 never drops a cursor.
	streamFramePayloadCap = 220 << 10
	// streamRingCap bounds the per-lane frame ring buffer used for since_cursor
	// incremental delta replay on cloud_watch_task.
	streamRingCap = 256
	// streamBatchMaxFrames / streamBatchMaxBytes bound one batched HTTP POST to Hub.
	streamBatchMaxFrames = 32
	streamBatchMaxBytes  = 768 << 10
	// streamQueueCap bounds in-memory queued outbound deliveries under severe
	// Hub outage while preserving strict FIFO cursor ordering.
	streamQueueCap = 2048
)

var streamHTTP = &http.Client{
	Timeout: 5 * time.Second,
	Transport: &http.Transport{
		MaxIdleConns:        64,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     90 * time.Second,
	},
}

type streamRingEntry struct {
	cursor int
	frame  []byte
}

type streamOutbound struct {
	inst   *instance
	grants []string
	frames [][]byte
	done   chan struct{}
}

type streamLane struct {
	cursor           int
	lastProgress     string
	token            bytes.Buffer
	tokenReq         string
	tokenReplace     bool
	think            bytes.Buffer
	thinkReq         string
	firstTokenSent   bool
	firstThinkSent   bool
	replaceNextToken bool
	timer            *time.Timer
	requestID        string
	display          string
	body             strings.Builder
	thinking         strings.Builder
	thinkOpen        bool
	responded        bool
	done             bool
	streamDone       bool
	started          int64
	// orderedParts preserves the true chronological interleaving of thinking,
	// progress, and text blocks so mid-turn watch snapshots match live streams.
	orderedParts  []livePart
	progress      []livePart
	progressCount int
	// ring holds the latest serialized frames in monotonic cursor order so
	// cloud_watch_task(since_cursor) can replay only missed frames without
	// resetting the viewer timeline.
	ring []streamRingEntry
	// shots is the latest page picture for this round. Progress is capped;
	// the picture id stays here so a join can still open it.
	shots    []cloudVisualPreviewRef
	terminal map[string]any
	files    []string
}

func (rt *Runtime) ensureStreamWriterLocked() {
	if rt == nil || rt.streamClosed {
		return
	}
	rt.streamOnce.Do(func() {
		rt.streamWake = make(chan struct{}, 1)
		rt.streamStop = make(chan struct{})
		rt.streamStopped = make(chan struct{})
		if rt.streamBatchOK == nil {
			rt.streamBatchOK = map[string]bool{}
		}
		go rt.streamWriterLoop()
	})
}

func (rt *Runtime) closeStreamWriter() {
	if rt == nil {
		return
	}
	rt.streamMu.Lock()
	if rt.streamClosed {
		rt.streamMu.Unlock()
		return
	}
	rt.streamClosed = true
	for _, lane := range rt.stream {
		if lane != nil && lane.timer != nil {
			lane.timer.Stop()
			lane.timer = nil
		}
	}
	stop := rt.streamStop
	stopped := rt.streamStopped
	rt.streamMu.Unlock()
	if stop != nil {
		close(stop)
	}
	if stopped != nil {
		select {
		case <-stopped:
		case <-time.After(2 * time.Second):
		}
	}
}

func (rt *Runtime) enqueueStreamLocked(inst *instance, grants []string, frames [][]byte, syncWait bool) chan struct{} {
	if rt == nil || inst == nil || len(frames) == 0 || len(grants) == 0 || !hubCallable(inst.meta) || rt.adminSecret == "" || rt.streamClosed {
		return nil
	}
	rt.ensureStreamWriterLocked()
	var done chan struct{}
	if syncWait {
		done = make(chan struct{})
	}
	// Copy grants slice so caller mutation cannot race with the writer.
	grantsCopy := append([]string(nil), grants...)
	if len(rt.streamQueue) >= streamQueueCap {
		// Drop oldest async item if Hub has been unreachable for an extended
		// period; ring-buffer delta replay / watchSnapshot recovers any gap.
		dropped := rt.streamQueue[0]
		rt.streamQueue = rt.streamQueue[1:]
		if dropped.done != nil {
			close(dropped.done)
		}
	}
	rt.streamQueue = append(rt.streamQueue, streamOutbound{
		inst:   inst,
		grants: grantsCopy,
		frames: frames,
		done:   done,
	})
	select {
	case rt.streamWake <- struct{}{}:
	default:
	}
	return done
}

func (rt *Runtime) streamWriterLoop() {
	defer close(rt.streamStopped)
	for {
		batch := rt.takeStreamQueue()
		if len(batch) > 0 {
			rt.deliverStreamBatch(batch)
			continue
		}
		select {
		case <-rt.streamWake:
		case <-rt.streamStop:
			// Final drain on shutdown so terminal frames flush cleanly.
			if final := rt.takeStreamQueue(); len(final) > 0 {
				rt.deliverStreamBatch(final)
			}
			return
		}
	}
}

func (rt *Runtime) takeStreamQueue() []streamOutbound {
	rt.streamMu.Lock()
	defer rt.streamMu.Unlock()
	if len(rt.streamQueue) == 0 {
		return nil
	}
	out := rt.streamQueue
	rt.streamQueue = nil
	return out
}

func (rt *Runtime) deliverStreamBatch(items []streamOutbound) {
	// Deliver in strict FIFO order. When consecutive items target the same
	// Hub loopback and single grant (the common case) AND Hub supports batch
	// frames (X-MaClaw-Stream-Batch: 1) AND callers are async, coalesce them
	// into one ordered batch POST to cut HTTP round-trips and Hub auth load.
	i := 0
	for i < len(items) {
		item := items[i]
		if item.done != nil || len(item.grants) != 1 || !rt.hubSupportsBatch(item.inst) {
			for _, frame := range item.frames {
				rt.postStream(item.inst, item.grants, frame)
			}
			if item.done != nil {
				close(item.done)
			}
			i++
			continue
		}
		endpoint := strings.TrimRight(item.inst.meta.HubLoopback, "/") + "/api/internal/cloud-agents/stream"
		grantID := item.grants[0]
		grouped := make([][]byte, 0, len(item.frames))
		groupedBytes := 0
		grouped = append(grouped, item.frames...)
		for _, f := range item.frames {
			groupedBytes += len(f)
		}
		j := i + 1
		for j < len(items) && len(grouped) < streamBatchMaxFrames && groupedBytes < streamBatchMaxBytes {
			next := items[j]
			if next.done != nil || len(next.grants) != 1 || next.grants[0] != grantID {
				break
			}
			nextEndpoint := strings.TrimRight(next.inst.meta.HubLoopback, "/") + "/api/internal/cloud-agents/stream"
			if nextEndpoint != endpoint {
				break
			}
			nextBytes := 0
			for _, f := range next.frames {
				nextBytes += len(f)
			}
			if len(grouped)+len(next.frames) > streamBatchMaxFrames || groupedBytes+nextBytes > streamBatchMaxBytes {
				break
			}
			grouped = append(grouped, next.frames...)
			groupedBytes += nextBytes
			j++
		}
		if len(grouped) == 1 {
			rt.postStream(item.inst, item.grants, grouped[0])
		} else {
			rt.postStreamBatch(item.inst, grantID, grouped)
		}
		i = j
	}
}

func (rt *Runtime) hubSupportsBatch(inst *instance) bool {
	if rt == nil || inst == nil {
		return false
	}
	endpoint := strings.TrimRight(inst.meta.HubLoopback, "/")
	if endpoint == "" {
		return false
	}
	rt.streamMu.Lock()
	ok := rt.streamBatchOK[endpoint]
	rt.streamMu.Unlock()
	return ok
}

func (rt *Runtime) noteHubBatchSupport(inst *instance, supported bool) {
	if rt == nil || inst == nil {
		return
	}
	endpoint := strings.TrimRight(inst.meta.HubLoopback, "/")
	if endpoint == "" {
		return
	}
	rt.streamMu.Lock()
	if rt.streamBatchOK == nil {
		rt.streamBatchOK = map[string]bool{}
	}
	if supported {
		rt.streamBatchOK[endpoint] = true
	} else {
		delete(rt.streamBatchOK, endpoint)
	}
	rt.streamMu.Unlock()
}

func (rt *Runtime) noteGrant(instanceID, grantID string) {
	instanceID = strings.TrimSpace(instanceID)
	grantID = strings.TrimSpace(grantID)
	if rt == nil || instanceID == "" || grantID == "" {
		return
	}
	rt.streamMu.Lock()
	defer rt.streamMu.Unlock()
	if rt.grants == nil {
		rt.grants = map[string]map[string]struct{}{}
	}
	set := rt.grants[instanceID]
	if set == nil {
		set = map[string]struct{}{}
		rt.grants[instanceID] = set
	}
	set[grantID] = struct{}{}
}

func (rt *Runtime) dropGrant(instanceID, grantID string) {
	instanceID = strings.TrimSpace(instanceID)
	grantID = strings.TrimSpace(grantID)
	if rt == nil || instanceID == "" || grantID == "" {
		return
	}
	rt.streamMu.Lock()
	defer rt.streamMu.Unlock()
	delete(rt.grants[instanceID], grantID)
	if len(rt.grants[instanceID]) == 0 {
		delete(rt.grants, instanceID)
	}
}

// dropInstance removes every watcher grant and stream lane of a deleted
// instance — otherwise each delete leaks the maps for the life of the process.
func (rt *Runtime) dropInstance(instanceID string) {
	if rt == nil {
		return
	}
	rt.streamMu.Lock()
	defer rt.streamMu.Unlock()
	delete(rt.grants, instanceID)
	prefix := instanceID + "\n"
	for key, lane := range rt.stream {
		if strings.HasPrefix(key, prefix) {
			if lane.timer != nil {
				lane.timer.Stop()
			}
			delete(rt.stream, key)
		}
	}
}

func (rt *Runtime) grantIDsLocked(instanceID string) []string {
	set := rt.grants[instanceID]
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	return out
}

func (rt *Runtime) grantIDs(instanceID string) []string {
	rt.streamMu.Lock()
	defer rt.streamMu.Unlock()
	return rt.grantIDsLocked(instanceID)
}

// publishTerminal stores the assistant reply, then posts the response frame.
// The desktop reloads history as soon as that frame is queued, so the row
// has to be committed first. Status stays running until finishTurn: a second
// send cannot begin while the frame is still going out. finishTurn inserts
// the row only when this seal did not store it.
func (rt *Runtime) publishTerminal(inst *instance, taskID, requestID, content string, asError bool, files []string, extra map[string]any) {
	if inst != nil && inst.book != nil {
		// The round's reasoning is sealed with the reply so a page reload
		// restores the thinking block too. A retried seal replaces its row.
		if thinking := rt.laneThinkingText(inst.meta.ID, taskID); thinking != "" {
			if err := inst.book.SealThinking(requestID, taskID, thinking, time.Now()); err != nil {
				slog.Warn("cloudagent seal thinking",
					slog.String("instance", inst.meta.ID),
					slog.String("request", requestID),
					slog.Any("err", err))
			}
		}
		if _, err := inst.book.sealReply(requestID, content, asError, files, time.Now()); err != nil {
			slog.Warn("cloudagent seal reply",
				slog.String("instance", inst.meta.ID),
				slog.String("request", requestID),
				slog.Any("err", err))
		}
	}
	rt.publish(inst, taskID, requestID, "response", content, extra)
}

// laneThinkingText snapshots the round's accumulated thinking for the
// transcript. Empty when the task has no live lane.
func (rt *Runtime) laneThinkingText(instanceID, taskID string) string {
	if rt == nil {
		return ""
	}
	rt.streamMu.Lock()
	defer rt.streamMu.Unlock()
	lane := rt.stream[instanceID+"\n"+taskID]
	if lane == nil {
		return ""
	}
	return strings.TrimSpace(lane.thinking.String())
}

// dropStreamLane removes one task's live lane and stops its coalesce timer.
// A deleted task must not be restorable through cloud_watch_task.
func (rt *Runtime) dropStreamLane(instanceID, taskID string) {
	if rt == nil {
		return
	}
	rt.streamMu.Lock()
	defer rt.streamMu.Unlock()
	key := instanceID + "\n" + taskID
	if lane := rt.stream[key]; lane != nil && lane.timer != nil {
		lane.timer.Stop()
	}
	delete(rt.stream, key)
}

// publish posts one viewer event to every grant watching this instance.
// A repeated progress line is dropped before a cursor is allocated.
// project_path stays empty: the cloud page does not key on it.
func (rt *Runtime) publish(inst *instance, taskID, requestID, event, text string, extra map[string]any) {
	if rt == nil || inst == nil {
		return
	}
	taskID = strings.TrimSpace(taskID)
	event = strings.TrimSpace(event)
	if taskID == "" || event == "" {
		return
	}
	extra = withRoundClientMessage(inst, requestID, event, extra)
	rt.streamMu.Lock()
	grants := rt.grantIDsLocked(inst.meta.ID)
	key := inst.meta.ID + "\n" + taskID
	lane := rt.lane(key)
	if event == "progress" && text == lane.lastProgress {
		rt.streamMu.Unlock()
		return
	}
	if event == "progress" {
		lane.lastProgress = text
	}
	// A sealing event closes an open thinking block first — the desktop relay
	// emits thinking/done ahead of new_round, stream_done, and the terminal
	// response. Capture pre-state: noteLive clears it.
	sealThink := lane.thinkOpen && sealThinkingEvent(event)
	thinkClose := ""
	if sealThink {
		thinkClose = lane.thinking.String()
	}
	// A response also ends the stream: stream_done goes out before the
	// terminal frame, the same order the local loop produces.
	emitDone := event == "response" && !lane.streamDone
	if event == "workbench_steps" {
		// A workbench decision retires the plan confirmation card even when the
		// next execution turn is still queued. Otherwise a watch snapshot would
		// keep resurrecting actions whose backing gate is already closed.
		if terminal := lane.terminal; terminal != nil {
			if confirmation, _ := terminal["confirmation"].(map[string]any); confirmation != nil &&
				strings.HasPrefix(asString(confirmation["id"]), "plan-approval;") {
				lane.terminal = nil
			}
		}
	}
	// Explicit replace token (e.g. rejected round reset \x02) bypasses buffering
	// and resets the draft body cleanly.
	explicitReplace := event == "token" && extra != nil && extra["replace"] == true
	if event == "token" && !explicitReplace && lane.replaceNextToken && text != "" {
		lane.replaceNextToken = false
		lane.tokenReplace = true
	}
	rt.noteLive(lane, requestID, event, text, extra)
	// Process rows ride along as they stream — progress is persisted
	// regardless of watchers, so a page reload restores the how, not just
	// the what. Failures log and never break the round.
	persistProgress := event == "progress" && requestID != "" && strings.TrimSpace(text) != ""
	if (event == "token" && !explicitReplace) || event == "thinking" {
		if text == "" {
			rt.streamMu.Unlock()
			return
		}
		flushNow := streamCoalesce <= 0
		if event == "token" {
			lane.token.WriteString(text)
			lane.tokenReq = requestID
			if !lane.firstTokenSent || lane.token.Len() >= streamCoalesceMaxBytes {
				lane.firstTokenSent = true
				flushNow = true
			}
		} else {
			lane.think.WriteString(text)
			lane.thinkReq = requestID
			if !lane.firstThinkSent || lane.think.Len() >= streamCoalesceMaxBytes {
				lane.firstThinkSent = true
				flushNow = true
			}
		}
		if flushNow {
			if lane.timer != nil {
				lane.timer.Stop()
				lane.timer = nil
			}
			pending := rt.takePending(lane, inst.meta.ID, taskID)
			done := rt.enqueueStreamLocked(inst, grants, pending, streamCoalesce <= 0)
			rt.streamMu.Unlock()
			if done != nil {
				<-done
			}
			return
		}
		if lane.timer == nil {
			lane.timer = time.AfterFunc(streamCoalesce, func() {
				rt.flushPending(inst, taskID)
			})
		}
		rt.streamMu.Unlock()
		return
	}
	if lane.timer != nil {
		lane.timer.Stop()
		lane.timer = nil
	}
	if explicitReplace {
		lane.token.Reset()
		lane.tokenReplace = false
	}
	pending := rt.takePending(lane, inst.meta.ID, taskID)
	if sealThink {
		pending = append(pending, rt.nextFrame(lane, inst.meta.ID, taskID, requestID, "thinking", thinkClose, map[string]any{"state": "done"}))
	}
	if emitDone {
		lane.streamDone = true
		pending = append(pending, rt.nextFrame(lane, inst.meta.ID, taskID, requestID, "stream_done", "", nil))
	}
	body := rt.nextFrame(lane, inst.meta.ID, taskID, requestID, event, text, extra)
	if len(body) > 0 {
		pending = append(pending, body)
	}
	files := lane.files
	syncWait := streamCoalesce <= 0 || event == "response"
	done := rt.enqueueStreamLocked(inst, grants, pending, syncWait)
	rt.streamMu.Unlock()
	if persistProgress && inst.book != nil {
		if err := inst.book.AppendTurnEvent(requestID, taskID, "progress", text, time.Now()); err != nil {
			slog.Warn("cloudagent turn event",
				slog.String("instance", inst.meta.ID),
				slog.String("task", taskID),
				slog.String("request", requestID),
				slog.Any("err", err))
		}
	}
	attrs := []any{
		slog.String("instance", inst.meta.ID), slog.String("task", taskID), slog.String("request", requestID),
		slog.String("event", event), slog.String("lane", eventLane(event)),
		slog.Int("frames", len(pending)), slog.Int("watchers", len(grants)),
		slog.Bool("sealed_thinking", sealThink), slog.Bool("stream_done", emitDone), slog.Int("text_len", len(text)),
	}
	if event == "response" && len(files) > 0 {
		attrs = append(attrs, slog.Any("artifacts", files))
	}
	slog.Debug("cloudagent publish", attrs...)
	if done != nil {
		<-done
	}
}

func (rt *Runtime) flushPending(inst *instance, taskID string) {
	if rt == nil || inst == nil {
		return
	}
	rt.streamMu.Lock()
	grants := rt.grantIDsLocked(inst.meta.ID)
	lane := rt.stream[inst.meta.ID+"\n"+taskID]
	if lane != nil && lane.timer != nil {
		lane.timer.Stop()
		lane.timer = nil
	}
	var pending [][]byte
	if lane != nil {
		pending = rt.takePending(lane, inst.meta.ID, taskID)
	}
	done := rt.enqueueStreamLocked(inst, grants, pending, streamCoalesce <= 0)
	rt.streamMu.Unlock()
	if done != nil {
		<-done
	}
}

func (rt *Runtime) lane(key string) *streamLane {
	if rt.stream == nil {
		rt.stream = map[string]*streamLane{}
	}
	lane := rt.stream[key]
	if lane == nil {
		lane = &streamLane{}
		rt.stream[key] = lane
	}
	return lane
}

// takePending drains the coalesced token and thinking buffers. Thinking is
// flushed first: a visible token seals the open block on the viewer, which
// matches the loop's real order of reasoning before answer text.
func (rt *Runtime) takePending(lane *streamLane, instanceID, taskID string) [][]byte {
	if lane == nil {
		return nil
	}
	var frames [][]byte
	if lane.think.Len() > 0 {
		frames = append(frames, rt.nextFrame(lane, instanceID, taskID, lane.thinkReq, "thinking", lane.think.String(), map[string]any{"state": "delta"}))
		lane.think.Reset()
	}
	if lane.token.Len() > 0 {
		var extra map[string]any
		if lane.tokenReplace {
			extra = map[string]any{"replace": true}
			lane.tokenReplace = false
		}
		frames = append(frames, rt.nextFrame(lane, instanceID, taskID, lane.tokenReq, "token", lane.token.String(), extra))
		lane.token.Reset()
	}
	return frames
}

// sealThinkingEvent names the events after which an open thinking block is
// over — the same set the desktop relay closes thinking on.
func sealThinkingEvent(event string) bool {
	switch event {
	case "new_round", "round_started", "stream_done", "response":
		return true
	}
	return false
}

// eventLane mirrors the desktop viewer lanes so a shared consumer sorts the
// frame the same way for local and cloud turns.
func eventLane(event string) string {
	switch event {
	case "token":
		return "content"
	case "thinking":
		return "reasoning"
	case "progress":
		return "progress"
	}
	return "control"
}

func (rt *Runtime) nextFrame(lane *streamLane, instanceID, taskID, requestID, event, text string, extra map[string]any) []byte {
	lane.cursor++
	cursor := lane.cursor
	frame := map[string]any{
		"session_key":  "cloud-agent:" + instanceID + ":" + taskID,
		"request_id":   requestID,
		"event":        event,
		"seq":          cursor,
		"proto":        2,
		"cursor":       cursor,
		"cursor_from":  cursor,
		"lane":         eventLane(event),
		"project_path": "",
		"text":         text,
	}
	if event == "round_started" {
		frame["display_text"] = cloudDisplay(text)
	}
	for key, value := range extra {
		if key == "display_text" {
			frame[key] = cloudDisplay(asString(value))
			continue
		}
		frame[key] = value
	}
	raw, err := marshalCappedFrame(frame)
	if err != nil {
		return nil
	}
	lane.ring = append(lane.ring, streamRingEntry{cursor: cursor, frame: raw})
	if len(lane.ring) > streamRingCap {
		lane.ring = lane.ring[len(lane.ring)-streamRingCap:]
	}
	return raw
}

// marshalCappedFrame serializes a stream frame and guarantees it stays below
// streamFramePayloadCap (220 KiB, safely under Hub's 256 KiB ceiling) by
// trimming oversized text fields on UTF-8 boundaries instead of letting Hub
// reject the frame with HTTP 413 and punch a hole in the cursor sequence.
func marshalCappedFrame(frame map[string]any) ([]byte, error) {
	raw, err := json.Marshal(frame)
	if err != nil || len(raw) <= streamFramePayloadCap {
		return raw, err
	}
	// Reserve overhead for envelope fields, JSON escaping, and grant_id stamp.
	budget := streamFramePayloadCap - (16 << 10)
	if text, ok := frame["text"].(string); ok && len(text) > budget/2 {
		frame["text"] = trimUTF8Bytes(text, budget/2)
		frame["truncated"] = true
	}
	if term, ok := frame["terminal"].(map[string]any); ok && term != nil {
		if ttext, ok := term["text"].(string); ok && len(ttext) > budget/2 {
			cloned := make(map[string]any, len(term))
			for k, v := range term {
				cloned[k] = v
			}
			cloned["text"] = trimUTF8Bytes(ttext, budget/2)
			frame["terminal"] = cloned
			frame["truncated"] = true
		}
	}
	raw, err = json.Marshal(frame)
	if err != nil || len(raw) <= streamFramePayloadCap {
		return raw, err
	}
	// Final hard clamp on text if JSON escaping doubled byte length.
	if text, ok := frame["text"].(string); ok && len(text) > 32<<10 {
		frame["text"] = trimUTF8Bytes(text, 32<<10)
		frame["truncated"] = true
	}
	if term, ok := frame["terminal"].(map[string]any); ok && term != nil {
		if ttext, ok := term["text"].(string); ok && len(ttext) > 32<<10 {
			cloned := make(map[string]any, len(term))
			for k, v := range term {
				cloned[k] = v
			}
			cloned["text"] = trimUTF8Bytes(ttext, 32<<10)
			frame["terminal"] = cloned
			frame["truncated"] = true
		}
	}
	raw, err = json.Marshal(frame)
	if err != nil || len(raw) <= streamFramePayloadCap {
		return raw, err
	}
	// If an inline thumbnail still pushes the frame over the cap, omit it
	// (the full image file remains fetchable via cloud_fetch_file).
	if term, ok := frame["terminal"].(map[string]any); ok && term != nil {
		if _, hasThumb := term["thumbnail_base64"]; hasThumb {
			cloned := make(map[string]any, len(term))
			for k, v := range term {
				if k == "thumbnail_base64" || k == "thumbnail_mime_type" {
					continue
				}
				cloned[k] = v
			}
			frame["terminal"] = cloned
			return json.Marshal(frame)
		}
	}
	return raw, nil
}

func trimUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// withRoundClientMessage stamps the desktop's client message id onto
// round_started. The ack for a parked send can still be in flight when this
// frame arrives; the id is the join, not the display text.
func withRoundClientMessage(inst *instance, requestID, event string, extra map[string]any) map[string]any {
	if event != "round_started" || inst == nil || inst.book == nil {
		return extra
	}
	clientID := inst.book.clientMessageID(requestID)
	if clientID == "" {
		return extra
	}
	if extra == nil {
		extra = map[string]any{}
	}
	if _, ok := extra["client_message_id"]; !ok {
		extra["client_message_id"] = clientID
	}
	return extra
}

func cloudDisplay(text string) string {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "〔") {
		return text
	}
	if text == "" {
		return "〔云端〕"
	}
	return "〔云端〕" + text
}

func asString(value any) string {
	text, _ := value.(string)
	return text
}

func (rt *Runtime) noteLive(lane *streamLane, requestID, event, text string, extra map[string]any) {
	if lane == nil || ((event == "token" && (extra == nil || extra["replace"] != true)) || event == "thinking") && text == "" {
		return
	}
	if requestID != "" {
		lane.requestID = requestID
	}
	switch event {
	case "round_started":
		lane.body.Reset()
		lane.thinking.Reset()
		lane.thinkOpen = false
		lane.responded = false
		lane.done = false
		lane.streamDone = false
		lane.firstTokenSent = false
		lane.firstThinkSent = false
		lane.replaceNextToken = false
		lane.tokenReplace = false
		lane.lastProgress = ""
		lane.orderedParts = nil
		lane.progress = nil
		lane.progressCount = 0
		lane.shots = nil
		lane.terminal = nil
		lane.files = nil
		lane.started = time.Now().UnixMilli()
		display := text
		if extra != nil {
			if value, ok := extra["display_text"].(string); ok && strings.TrimSpace(value) != "" {
				display = value
			}
		}
		lane.display = cloudDisplay(display)
	case "new_round":
		lane.sealOrderedThinking()
		lane.thinkOpen = false
		lane.firstTokenSent = false
		lane.firstThinkSent = false
		lane.replaceNextToken = true
		lane.lastProgress = ""
	case "token":
		lane.sealOrderedThinking()
		lane.thinkOpen = false
		if lane.tokenReplace || (extra != nil && extra["replace"] == true) {
			lane.body.Reset()
			lane.dropOrderedTextParts()
		}
		if text != "" {
			lane.body.WriteString(text)
			lane.appendOrderedText(text)
		}
	case "thinking":
		lane.thinking.WriteString(text)
		lane.thinkOpen = true
		lane.appendOrderedThinking(text)
	case "stream_done":
		lane.sealOrderedThinking()
		lane.thinkOpen = false
		lane.done = true
		lane.streamDone = true
	case "response":
		lane.sealOrderedThinking()
		lane.thinkOpen = false
		lane.responded = true
		lane.done = true
		lane.terminal = confirmationTerminal(extra)
		lane.files = artifactPathsOf(extra)
		if strings.TrimSpace(text) != "" {
			lane.body.Reset()
			lane.body.WriteString(text)
			lane.dropOrderedTextParts()
			lane.appendOrderedText(text)
		}
	case "progress":
		lane.sealOrderedThinking()
		lane.orderedParts = append(lane.orderedParts, livePart{Kind: "progress", Text: text})
		lane.progress = append(lane.progress, livePart{Kind: "progress", Seq: uint64(len(lane.progress) + 1), Text: text})
		lane.progressCount++
		lane.shots = noteCloudVisualPreview(lane.shots, text)
		if len(lane.progress) > cloudTurnEventsMax {
			lane.progress = lane.progress[len(lane.progress)-cloudTurnEventsMax:]
		}
		if lane.progressCount > cloudTurnEventsMax {
			lane.trimOldestProgress()
		}
	}
}

func (lane *streamLane) sealOrderedThinking() {
	for i := len(lane.orderedParts) - 1; i >= 0; i-- {
		if lane.orderedParts[i].Kind == "thinking" {
			lane.orderedParts[i].Done = true
			break
		}
	}
}

func (lane *streamLane) appendOrderedThinking(text string) {
	if text == "" {
		return
	}
	if n := len(lane.orderedParts); n > 0 && lane.orderedParts[n-1].Kind == "thinking" && !lane.orderedParts[n-1].Done {
		lane.orderedParts[n-1].Text += text
		return
	}
	lane.orderedParts = append(lane.orderedParts, livePart{Kind: "thinking", Text: text, Done: false})
}

func (lane *streamLane) appendOrderedText(text string) {
	if text == "" {
		return
	}
	if n := len(lane.orderedParts); n > 0 && lane.orderedParts[n-1].Kind == "text" {
		lane.orderedParts[n-1].Text += text
		return
	}
	lane.orderedParts = append(lane.orderedParts, livePart{Kind: "text", Text: text})
}

func (lane *streamLane) dropOrderedTextParts() {
	if len(lane.orderedParts) == 0 {
		return
	}
	kept := lane.orderedParts[:0]
	for _, p := range lane.orderedParts {
		if p.Kind != "text" {
			kept = append(kept, p)
		}
	}
	lane.orderedParts = kept
}

func (lane *streamLane) trimOldestProgress() {
	for i, p := range lane.orderedParts {
		if p.Kind == "progress" {
			lane.orderedParts = append(lane.orderedParts[:i], lane.orderedParts[i+1:]...)
			lane.progressCount--
			return
		}
	}
}

// artifactPathsOf reads the produced-file list off a response terminal so
// the watch snapshot can offer the same artifacts the stream carried.
func artifactPathsOf(extra map[string]any) []string {
	if extra == nil {
		return nil
	}
	raw, _ := extra["terminal"].(map[string]any)
	if raw == nil {
		return nil
	}
	list, _ := raw["local_file_paths"].([]any)
	if len(list) == 0 {
		if typed, ok := raw["local_file_paths"].([]string); ok && len(typed) > 0 {
			return append([]string(nil), typed...)
		}
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if path := strings.TrimSpace(asString(item)); path != "" {
			out = append(out, path)
		}
	}
	return out
}

// confirmationTerminal keeps a push ask on the lane so a later watch can
// restore the card. A plain text terminal is not an ask.
func confirmationTerminal(extra map[string]any) map[string]any {
	if extra == nil {
		return nil
	}
	raw, _ := extra["terminal"].(map[string]any)
	if raw == nil {
		return nil
	}
	if confirmation, _ := raw["confirmation"].(map[string]any); confirmation != nil && strings.TrimSpace(asString(confirmation["id"])) != "" {
		return raw
	}
	if strings.TrimSpace(asString(raw["ask_user_question"])) != "" || strings.TrimSpace(asString(raw["ask_user_options_json"])) != "" {
		return raw
	}
	return nil
}

// watchSnapshot is the cloud_watch_task body. An empty project path stays empty.
func (rt *Runtime) watchSnapshot(inst *instance, taskID string) (json.RawMessage, error) {
	return rt.watchSnapshotSince(inst, taskID, 0)
}

// watchSnapshotSince serves cloud_watch_task with optional cursor-based delta
// replay. When sinceCursor > 0 and every frame from sinceCursor+1..lane.cursor
// is still inside the lane's ring buffer, delta_frames carries only those
// missed frames so the GUI catches up seamlessly with zero timeline flicker.
func (rt *Runtime) watchSnapshotSince(inst *instance, taskID string, sinceCursor uint64) (json.RawMessage, error) {
	taskID = strings.TrimSpace(taskID)
	snap := liveSnapshot{ProjectPath: ""}
	if inst != nil {
		snap.SessionKey = "cloud-agent:" + inst.meta.ID + ":" + taskID
	}
	if rt != nil && inst != nil && taskID != "" {
		rt.streamMu.Lock()
		lane := rt.stream[inst.meta.ID+"\n"+taskID]
		if lane != nil {
			snap.RequestID = lane.requestID
			snap.DisplayText = lane.display
			snap.Responded = lane.responded
			snap.StreamDone = lane.done
			snap.StartedAt = lane.started
			snap.Cursor = uint64(lane.cursor)
			if sinceCursor > 0 && sinceCursor <= uint64(lane.cursor) {
				if deltas, ok := lane.deltaFramesSince(int(sinceCursor)); ok {
					snap.DeltaFrames = deltas
				}
			}
			// Always populate ordered parts so older viewers that ignore
			// delta_frames still decode a faithful interleaved snapshot.
			if len(lane.orderedParts) > 0 {
				snap.Parts = make([]livePart, len(lane.orderedParts))
				for i, part := range lane.orderedParts {
					part.Seq = uint64(i + 1)
					snap.Parts[i] = part
				}
			}
			if len(lane.shots) > 0 {
				snap.VisualPreviews = append([]cloudVisualPreviewRef(nil), lane.shots...)
			}
			snap.Terminal = lane.terminal
			snap.LocalFilePaths = lane.files
		}
		rt.streamMu.Unlock()
	}
	if snap.Parts == nil {
		snap.Parts = []livePart{}
	}
	// The workbench is task state, not lane state: it is rebuilt from the
	// book so a watcher also restores it after a srv restart. The workflow
	// snapshot is the same — rebuilt from the machine's own store.
	snap.Workbench = rt.workbenchSnapshot(inst, taskID)
	snap.Workflow = rt.workflowSnapshot(inst, taskID)
	// The lane is process memory, but the plan gate is durable task state.
	// After a srv restart a still-pending gate must come back with its
	// actions; otherwise the user is left with a checklist that cannot be
	// answered except by guessing the exact command text.
	if snap.Terminal == nil && inst != nil && inst.book != nil {
		if rec := inst.book.planLoadOrNil(taskID); rec != nil && rec.State == planStatePending {
			snap.Terminal = planTerminal(taskID)
		}
	}
	instID := ""
	if inst != nil {
		instID = inst.meta.ID
	}
	slog.Debug("cloudagent watch snapshot",
		slog.String("instance", instID), slog.String("task", taskID),
		slog.String("request", snap.RequestID), slog.Bool("responded", snap.Responded),
		slog.Bool("stream_done", snap.StreamDone), slog.Int("parts", len(snap.Parts)),
		slog.Int("deltas", len(snap.DeltaFrames)),
		slog.Int("artifacts", len(snap.LocalFilePaths)), slog.Int("cursor", int(snap.Cursor)))
	return json.Marshal(snap)
}

func (lane *streamLane) deltaFramesSince(since int) ([]json.RawMessage, bool) {
	if lane == nil || since <= 0 {
		return nil, false
	}
	if since == lane.cursor {
		return []json.RawMessage{}, true
	}
	if len(lane.ring) == 0 || lane.ring[0].cursor > since+1 {
		return nil, false
	}
	out := make([]json.RawMessage, 0, lane.cursor-since)
	expected := since + 1
	for _, entry := range lane.ring {
		if entry.cursor < expected {
			continue
		}
		if entry.cursor != expected {
			return nil, false
		}
		out = append(out, json.RawMessage(entry.frame))
		expected++
	}
	if expected != lane.cursor+1 {
		return nil, false
	}
	return out, true
}

func stampGrantOnFrame(frame []byte, grantID string) []byte {
	// Fast path: splice "grant_id":"..." right after the opening '{' without
	// unmarshaling and re-marshaling every token frame.
	trimmed := bytes.TrimSpace(frame)
	if len(trimmed) < 2 || trimmed[0] != '{' {
		return frame
	}
	encodedGrant, err := json.Marshal(grantID)
	if err != nil {
		return frame
	}
	var buf bytes.Buffer
	buf.Grow(len(trimmed) + len(encodedGrant) + 16)
	buf.WriteByte('{')
	buf.WriteString(`"grant_id":`)
	buf.Write(encodedGrant)
	if len(trimmed) > 2 {
		buf.WriteByte(',')
	}
	buf.Write(trimmed[1:])
	return buf.Bytes()
}

func (rt *Runtime) postStream(inst *instance, grants []string, frame []byte) {
	if inst == nil || len(frame) == 0 || !hubCallable(inst.meta) || rt.adminSecret == "" {
		return
	}
	endpoint := strings.TrimRight(inst.meta.HubLoopback, "/") + "/api/internal/cloud-agents/stream"
	for _, grantID := range grants {
		payload := stampGrantOnFrame(frame, grantID)
		rt.postStreamPayload(inst, endpoint, payload)
	}
}

func (rt *Runtime) postStreamBatch(inst *instance, grantID string, frames [][]byte) {
	if inst == nil || len(frames) == 0 || grantID == "" || !hubCallable(inst.meta) || rt.adminSecret == "" {
		return
	}
	rawFrames := make([]json.RawMessage, len(frames))
	for i, f := range frames {
		rawFrames[i] = json.RawMessage(f)
	}
	payload, err := json.Marshal(map[string]any{
		"grant_id": grantID,
		"frames":   rawFrames,
	})
	if err != nil {
		return
	}
	endpoint := strings.TrimRight(inst.meta.HubLoopback, "/") + "/api/internal/cloud-agents/stream"
	status := rt.postStreamPayload(inst, endpoint, payload)
	// Fallback cleanly to single frames if an older Hub rejects batch payloads.
	if status == http.StatusBadRequest {
		rt.noteHubBatchSupport(inst, false)
		for _, f := range frames {
			rt.postStream(inst, []string{grantID}, f)
		}
	}
}

func (rt *Runtime) postStreamPayload(inst *instance, endpoint string, payload []byte) int {
	backoffs := []time.Duration{40 * time.Millisecond, 100 * time.Millisecond}
	var lastStatus int
	for attempt := 0; attempt <= len(backoffs); attempt++ {
		req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return 0
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-MaClaw-Admin-Secret", rt.adminSecret)
		resp, err := streamHTTP.Do(req)
		if err != nil {
			if attempt < len(backoffs) && !rt.isStreamClosed() {
				time.Sleep(backoffs[attempt])
				continue
			}
			rt.noteHubPostFailure(inst.meta.ID, "stream", err.Error())
			return 0
		}
		lastStatus = resp.StatusCode
		batchHeader := resp.Header.Get("X-MaClaw-Stream-Batch") == "1"
		// Drain the small JSON response body so net/http can reuse the
		// keep-alive TCP connection instead of tearing down a socket every 25ms.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if lastStatus == http.StatusOK {
			if batchHeader {
				rt.noteHubBatchSupport(inst, true)
			}
			return lastStatus
		}
		retryable := lastStatus == http.StatusTooManyRequests || lastStatus >= 500
		if retryable && attempt < len(backoffs) && !rt.isStreamClosed() {
			time.Sleep(backoffs[attempt])
			continue
		}
		rt.noteHubPostFailure(inst.meta.ID, "stream", http.StatusText(lastStatus))
		return lastStatus
	}
	return lastStatus
}

func (rt *Runtime) isStreamClosed() bool {
	if rt == nil {
		return true
	}
	rt.streamMu.Lock()
	closed := rt.streamClosed
	rt.streamMu.Unlock()
	return closed
}

// noteHubPostFailure logs a hub-post failure at most once a minute. Stream
// frames and heartbeats ride over different paths, so a dead feed must not
// stay invisible — but token bursts must not flood the log either.
func (rt *Runtime) noteHubPostFailure(instanceID, path, detail string) {
	rt.streamMu.Lock()
	defer rt.streamMu.Unlock()
	if time.Since(rt.streamLogAt) < time.Minute {
		return
	}
	rt.streamLogAt = time.Now()
	log.Printf("cloud-agent %s post to hub failed for %s: %s", path, instanceID, detail)
}
