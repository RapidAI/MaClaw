package cloudagent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

type executor interface {
	Execute(ctx context.Context, req agentservice.ExecuteRequest) (*agentservice.ExecuteResult, error)
	Close() error
}

// cloudHistoryWindowMax bounds one cloud_get_task page: the largest window
// that still fits the hub's 1MB op relay with events attached.
const cloudHistoryWindowMax = 400

// cloudTurnEventsMax bounds the process rows replayed for one turn — the
// same cap the live lane keeps, so restore and live look identical and a
// chatty coding turn cannot blow the relay on its own. Live delta catch-up
// uses the 256-frame ring buffer (delta_frames) on top of this tail cap.
const cloudTurnEventsMax = 40

type turnBody struct {
	ClientMessageID string `json:"client_message_id"`
	TaskID          string `json:"task_id"`
	Text            string `json:"text"`
	Content         string `json:"content"`
	Title           string `json:"title"`
	Name            string `json:"name"`
	Path            string `json:"path"`
	MaxBytes        int64  `json:"max_bytes"`
	DataBase64      string `json:"data_base64"`
	Offset          int64  `json:"offset"`
	// IncludeDotfiles is cloud_list_dir's transfer mode. The default
	// listing and archive packs stay hidden. The response sets
	// dotfiles_included only when this mode was applied, so an older
	// server that ignores the field cannot look like a tree that
	// simply has no dotfiles.
	IncludeDotfiles  bool   `json:"include_dotfiles"`
	Chunked          bool   `json:"chunked"`
	IncludeBodies    *bool  `json:"include_bodies"`
	ArchiveID        string `json:"archive_id"`
	ExpectedIdentity string `json:"expected_identity"`
	// HistoryLimit windows cloud_get_task: the phone page size for the
	// transcript tail. 0 keeps the historical full-history behavior.
	HistoryLimit int `json:"history_limit"`
	// SinceCursor requests incremental delta_frames from cloud_watch_task
	// when the watcher fell behind by only a few frames.
	SinceCursor uint64 `json:"since_cursor"`
	// Task persona + workflow setup shipped by the desktop at create time.
	ExpertName   string         `json:"expert_name"`
	ExpertPrompt string         `json:"expert_prompt"`
	WorkflowID   string         `json:"workflow_template_id"`
	WorkflowArgs map[string]any `json:"workflow_params"`
	// Values is the cloud_submit_workflow_form body: the gated phase's fields.
	Values map[string]any `json:"values"`
	// PreviewID selects one saved page shot for cloud_visual_preview.
	// It is a content key, not a workspace path.
	PreviewID string `json:"preview_id"`
}

func (b turnBody) text() string {
	if text := strings.TrimSpace(b.Text); text != "" {
		return text
	}
	return strings.TrimSpace(b.Content)
}

// Control handles one cloud op. cloud_send_message returns before the turn finishes.
func (rt *Runtime) Control(ctx context.Context, id, owner, op string, body json.RawMessage) (json.RawMessage, error) {
	inst, err := rt.instance(id)
	if err != nil {
		return nil, err
	}
	owner = strings.TrimSpace(owner)
	if owner != "" && owner != inst.meta.OwnerUserID {
		return nil, errOwner
	}
	var payload turnBody
	if len(strings.TrimSpace(string(body))) > 0 && string(body) != "null" {
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, errors.New("请求无效")
		}
	}
	switch op {
	case "cloud_send_message":
		return rt.send(ctx, inst, payload)
	case "cloud_submit_workflow_form":
		return rt.submitWorkflowForm(ctx, inst, payload)
	case "cloud_create_task":
		taskID := newID("task_")
		title := payload.Title
		if title == "" {
			title = payload.Name
		}
		if err := inst.book.EnsureTask(taskID, title); err != nil {
			return nil, err
		}
		if name, prompt := strings.TrimSpace(payload.ExpertName), strings.TrimSpace(payload.ExpertPrompt); name != "" || prompt != "" {
			if err := inst.book.SetPersona(taskID, name, prompt); err != nil {
				return nil, err
			}
		}
		var warning string
		if templateID := strings.TrimSpace(payload.WorkflowID); templateID != "" {
			// The task is already recorded, so a bad template id degrades to a
			// warning instead of leaving an orphan sidebar row — same contract
			// the desktop's unified create keeps. The workflow summary is the
			// full first instruction when the caller ships it — ActionCancel-
			// AndExecute replays Summary, and the 48-char title would truncate it.
			summary := payload.text()
			if summary == "" {
				summary = title
			}
			if err := rt.workflowCreate(inst, taskID, templateID, payload.WorkflowArgs, summary); err != nil {
				slog.Warn("cloudagent workflow create failed",
					slog.String("instance", inst.meta.ID), slog.String("task", taskID),
					slog.String("template", templateID), slog.Any("err", err))
				warning = err.Error()
			}
		}
		return json.Marshal(map[string]any{"accepted": true, "task_id": taskID, "workflow_warning": warning})
	case "cloud_list_tasks":
		summaries, err := inst.book.TaskSummaries()
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"tasks": summaries})
	case "cloud_get_task":
		// Clamp the page here: an unbounded window rides straight into the
		// hub's 1MB op relay and comes back silently truncated. 0 stays the
		// legacy full-history behavior for old clients.
		limit := payload.HistoryLimit
		if limit < 0 {
			limit = 0
		}
		if limit > cloudHistoryWindowMax {
			limit = cloudHistoryWindowMax
		}
		lines, flags, files, requestIDs, clientIDs, total, err := inst.book.historyWindow(payload.TaskID, limit)
		if err != nil {
			return nil, err
		}
		turnStatus, err := inst.book.latestTurn(payload.TaskID)
		if err != nil {
			return nil, err
		}
		// Process rows ride on the last row of their request inside this
		// window: the assistant reply carries its round's progress and
		// thinking; a turn that never replied attaches them to the user line.
		// A request entirely outside the window contributes none — the phone
		// widens the page and picks them up.
		eventsByRequest, err := inst.book.turnEventsByTask(payload.TaskID)
		if err != nil {
			return nil, err
		}
		rowEvents := make([][]turnEvent, len(lines))
		rowShots := make([][]cloudVisualPreviewRef, len(lines))
		for i := range rowEvents {
			rowEvents[i] = []turnEvent{}
			rowShots[i] = []cloudVisualPreviewRef{}
		}
		lastIndex := make(map[string]int)
		for i, requestID := range requestIDs {
			if requestID != "" {
				lastIndex[requestID] = i
			}
		}
		for requestID, idx := range lastIndex {
			events := eventsByRequest[requestID]
			// The shot address is read from the whole turn. The progress
			// tail below stays capped; the picture id is not one of those rows.
			texts := make([]string, len(events))
			for i := range events {
				texts[i] = events[i].Text
			}
			if shots := latestCloudVisualPreviews(texts); len(shots) > 0 {
				rowShots[idx] = shots
			}
			if len(events) > cloudTurnEventsMax {
				events = events[len(events)-cloudTurnEventsMax:]
			}
			rowEvents[idx] = events
		}
		return json.Marshal(map[string]any{
			"task_id":            payload.TaskID,
			"messages":           lines,
			"as_error":           flags,
			"files":              files,
			"request_ids":        requestIDs,
			"client_message_ids": clientIDs,
			"message_total":      total,
			"events":             rowEvents,
			"visual_previews":    rowShots,
			"turn_status":        turnStatus,
		})
	case "cloud_rename_task":
		title := payload.Title
		if title == "" {
			title = payload.Name
		}
		if err := inst.book.Rename(payload.TaskID, title); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"ok": true})
	case "cloud_stop_task":
		ids, err := inst.book.CancelRunning(payload.TaskID, time.Now())
		rt.cancelIDsAndDrain(ids, inst)
		if err != nil {
			return nil, err
		}
		// Stopping the task also stops its workflow — same semantic the
		// desktop's stop button applies to a running flow.
		if machine, werr := rt.workflowMachine(inst); werr == nil {
			if state := machine.GetActive(payload.TaskID); state != nil && state.Status == v2.StatusActive {
				if cerr := machine.Cancel(payload.TaskID); cerr == nil {
					rt.publishWorkflowState(inst, payload.TaskID, workflowLatest(machine, payload.TaskID))
				}
			}
		}
		// Emit a clean terminal stream frame for any cancelled active turn so
		// watchers settle immediately without jumping on a local synthetic stop.
		if len(ids) > 0 && strings.TrimSpace(payload.TaskID) != "" {
			rt.publish(inst, payload.TaskID, ids[len(ids)-1], "response", "", map[string]any{
				"cancelled": true,
				"terminal": map[string]any{
					"text":      "",
					"cancelled": true,
				},
			})
		}
		return json.Marshal(map[string]any{"ok": true, "cancelled": ids})
	case "cloud_delete_task":
		if strings.TrimSpace(payload.TaskID) == "" {
			return nil, errors.New("缺少 task_id")
		}
		// Hold the drain lock across cancel + purge: the queue runner's
		// PeekOldest→BeginDrain window must not promote this task's parked
		// input into a turn whose transcript is about to disappear.
		// cancelIDsAndDrain's own drain runs in a goroutine, so this lock
		// never deadlocks — the spawned runner just queues behind it.
		inst.drainMu.Lock()
		ids, err := inst.book.CancelRunning(payload.TaskID, time.Now())
		if err != nil {
			inst.drainMu.Unlock()
			return nil, err
		}
		rt.cancelIDsAndDrain(ids, inst)
		// Deleting also stops the task's workflow — delete is stop plus the
		// transcript removal, never a live task left behind.
		if machine, werr := rt.workflowMachine(inst); werr == nil {
			if state := machine.GetActive(payload.TaskID); state != nil && state.Status == v2.StatusActive {
				if cerr := machine.Cancel(payload.TaskID); cerr == nil {
					rt.publishWorkflowState(inst, payload.TaskID, workflowLatest(machine, payload.TaskID))
				}
			}
		}
		if err := inst.book.DeleteTask(payload.TaskID); err != nil {
			inst.drainMu.Unlock()
			return nil, err
		}
		// Drop the live lane so a watcher snapshot cannot resurrect the
		// deleted task's round.
		rt.dropStreamLane(inst.meta.ID, payload.TaskID)
		inst.drainMu.Unlock()
		return json.Marshal(map[string]any{"ok": true, "cancelled": ids})
	case "cloud_instance_state":
		// Hub-side ground truth reconcile: a lost finish beat leaves a stale
		// running row that pins the send slot for the whole miss window. The
		// book is authoritative — a send blocked by shadow state asks here.
		taskID, requestID := inst.book.Running()
		return json.Marshal(map[string]any{
			"running":    requestID != "",
			"task_id":    taskID,
			"request_id": requestID,
		})
	case "cloud_watch_task":
		return rt.watchSnapshotSince(inst, payload.TaskID, payload.SinceCursor)
	case "cloud_unwatch_task":
		return json.Marshal(map[string]any{"ok": true})
	case "cloud_fetch_file":
		return rt.serveFile(inst, payload.Path)
	case "cloud_list_dir":
		return rt.browseListDir(inst, payload.Path, payload.Offset, payload.IncludeDotfiles)
	case "cloud_repo_wiki_snapshot":
		includeBodies := payload.IncludeBodies == nil || *payload.IncludeBodies
		return rt.browseRepoWikiSnapshot(inst, includeBodies)
	case "cloud_read_file":
		return rt.browseReadFile(inst, payload.Path, payload.MaxBytes)
	case "cloud_visual_preview":
		return rt.serveVisualPreview(inst, payload.PreviewID)
	case "cloud_stat":
		return rt.browseStat(inst, payload.Path)
	case "cloud_delete_file":
		return rt.browseDelete(inst, payload.Path)
	case "cloud_pack_dir":
		if payload.Chunked {
			return rt.browsePackDirChunked(inst, payload.Path)
		}
		return rt.browsePackDir(inst, payload.Path)
	case "cloud_read_archive":
		return rt.browseReadArchive(inst, payload.ArchiveID, payload.Offset, payload.MaxBytes)
	case "cloud_delete_archive":
		return rt.browseDeleteArchive(inst, payload.ArchiveID)
	case "cloud_write_file":
		return rt.browseWriteFile(inst, payload.Path, payload.DataBase64, payload.Offset)
	case "cloud_repo_wiki_write":
		return rt.browseRepoWikiWrite(inst, payload.Path, payload.DataBase64)
	case "cloud_repo_wiki_delete":
		return rt.browseRepoWikiDelete(inst, payload.Path)
	case "cloud_mkdir":
		return rt.browseMkdir(inst, payload.Path)
	case "cloud_repo_wiki_remove":
		return rt.browseRepoWikiRemove(inst, payload.Path, payload.ExpectedIdentity)
	default:
		return nil, errors.New("不支持这个云端操作")
	}
}

func (rt *Runtime) sendSession(inst *instance, payload turnBody) (json.RawMessage, error) {
	text := payload.text()
	if text == "" {
		return nil, errors.New("请输入要发送的内容")
	}
	inst.drainMu.Lock()
	defer inst.drainMu.Unlock()
	requestID, taskID, created, err := rt.begin(inst, payload.ClientMessageID, payload.TaskID, text)
	if errors.Is(err, errBusy) {
		queueID, qerr := inst.book.Enqueue(payload.ClientMessageID, payload.TaskID, text, time.Now())
		if qerr != nil {
			return nil, qerr
		}
		rt.kickDrainIfIdle(inst)
		return json.Marshal(map[string]any{"accepted": true, "queued": true, "queue_id": queueID, "task_id": payload.TaskID})
	}
	if err != nil {
		return nil, err
	}
	if created {
		ctx, cancel := context.WithCancel(context.Background())
		rt.trackTurn(inst, requestID, cancel)
		go rt.runSession(ctx, inst, requestID, taskID, text)
	}
	return json.Marshal(map[string]any{"accepted": true, "request_id": requestID, "task_id": taskID})
}

func (rt *Runtime) kickDrainIfIdle(inst *instance) {
	if inst == nil {
		return
	}
	if _, requestID := inst.book.Running(); requestID == "" {
		go rt.drainQueue(inst)
	}
}

// drainQueue starts the next parked message once the running turn is
// done. Parked rows survive a GUI shutdown and an srv restart because they
// live in this instance's transcript db; Recover kicks the drain back up.
// The queue is per instance, so the runner is the instance's own kind.
func (rt *Runtime) drainQueue(inst *instance) {
	if got, err := rt.instance(inst.meta.ID); err != nil || got != inst {
		return
	}
	inst.drainMu.Lock()
	defer inst.drainMu.Unlock()
	run := rt.runSession
	if inst.meta.Kind == KindCoding {
		run = rt.runCoding
	}
	for {
		if got, err := rt.instance(inst.meta.ID); err != nil || got != inst {
			return
		}
		msg, ok, err := inst.book.PeekOldest()
		if err != nil || !ok {
			return
		}
		if _, running := inst.book.Running(); running != "" {
			return
		}
		// A row can already be terminal in the book while its goroutine is
		// still unwinding a tool call. Never overlap the next turn with that
		// teardown. The wait happens under drainMu because that mutex is also
		// the admission fence: a send cannot commit a durable row and then
		// leave it untracked while a drain is already past this check.
		if waits := rt.instanceTurnWaits(inst.meta.ID); len(waits) > 0 {
			for _, done := range waits {
				<-done
			}
			continue
		}
		if inst.meta.Kind == KindCoding {
			// Gate interpretation belongs to the moment the message executes,
			// not only to the moment it was accepted. This covers rows parked
			// before a crash or before the planner had written its record.
			rt.routePlanAnswer(inst, msg.TaskID, msg.Text)
		}
		requestID, taskID, created, err := rt.beginDrain(inst, msg.ClientID, msg.TaskID, msg.Text)
		if err != nil {
			return
		}
		if !created {
			_ = inst.book.DropQueued(msg.QueueID)
			continue
		}
		if err := inst.book.DropQueued(msg.QueueID); err != nil {
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		rt.trackTurn(inst, requestID, cancel)
		go run(ctx, inst, requestID, taskID, msg.Text)
		return
	}
}

func (rt *Runtime) begin(inst *instance, clientID, taskID, text string) (requestID, gotTask string, created bool, err error) {
	return rt.beginBook(inst, clientID, taskID, text, false)
}

func (rt *Runtime) beginDrain(inst *instance, clientID, taskID, text string) (requestID, gotTask string, created bool, err error) {
	return rt.beginBook(inst, clientID, taskID, text, true)
}

func (rt *Runtime) beginBook(inst *instance, clientID, taskID, text string, draining bool) (requestID, gotTask string, created bool, err error) {
	if draining {
		requestID, created, err = inst.book.BeginDrain(clientID, taskID, text, time.Now())
	} else {
		requestID, created, err = inst.book.Begin(clientID, taskID, text, time.Now())
	}
	if err != nil || !created && requestID == "" {
		return requestID, taskID, created, err
	}
	gotTask, err = inst.book.TaskOf(requestID)
	if err != nil {
		return requestID, taskID, created, err
	}
	return requestID, gotTask, created, nil
}

func (rt *Runtime) runSession(ctx context.Context, inst *instance, requestID, taskID, text string) {
	defer rt.untrack(requestID)
	rt.mu.Lock()
	rt.inFlight++
	rt.lastUsed = time.Now()
	rt.mu.Unlock()
	defer func() {
		rt.mu.Lock()
		rt.inFlight--
		rt.lastUsed = time.Now()
		rt.mu.Unlock()
	}()
	if ctx.Err() != nil {
		return
	}
	// The checkpoint of an interrupted turn is read before the start
	// beat, so building the prompt never waits on the database.
	ctx = withRecoveryNote(ctx, rt.turnRecoveryNote(inst, taskID))
	rt.noteTurnStarted(inst, taskID, requestID)
	rt.publish(inst, taskID, requestID, "round_started", text, map[string]any{"display_text": text})
	route := rt.workflowRoute(inst, taskID, text)
	var content string
	var asError bool
	var files []string
	if route.notice != "" {
		// A workflow gate answers the turn itself — no agent loop, but the
		// transcript keeps the same user/assistant pair a model turn leaves.
		rt.publishTerminal(inst, taskID, requestID, route.notice, false, nil, map[string]any{
			"terminal": map[string]any{"text": route.notice},
		})
		content = route.notice
	} else {
		content, asError, files = rt.sessionResult(ctx, inst, taskID, requestID, route.modelText, route.phasePrompt)
	}
	if ctx.Err() != nil {
		return
	}
	if route.phaseRan && !asError {
		rt.workflowRecordOutput(inst, taskID, content)
	}
	// sessionResult owns the terminal response frame — publishing another
	// here would give viewers two "response" events for one turn.
	rt.finishTurn(inst, requestID, taskID, content, asError, files, time.Now())
	rt.untrack(requestID)
	rt.drainQueue(inst)
}

// sessionResult runs the session turn through the same agent kernel the
// coding kind uses — one shared host, one tool-routing implementation, real
// token streaming. The host asks the process semantic resolver for this
// turn's capability needs and publishes that surface when the reading is
// managed and runnable in the jail. A nil resolver, an error, or an
// unmanaged reading keeps the workspace tools.
func (rt *Runtime) sessionResult(ctx context.Context, inst *instance, taskID, requestID, text, phasePrompt string) (string, bool, []string) {
	fail := func(msg string) (string, bool, []string) {
		rt.publishTerminal(inst, taskID, requestID, msg, true, nil, map[string]any{
			"terminal": map[string]any{"text": msg},
		})
		return msg, true, nil
	}
	if inst.meta.LLMMode != llmCustom {
		if err := officialReady(inst.meta); err != nil {
			return fail(err.Error())
		}
	}
	cfg := rt.maclawCfg(inst)
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		// maclawCfg flattens llmConfig's error into an empty config; re-read
		// it so a broken custom llm.json reports its own reason instead of
		// blaming the official endpoint.
		if _, lerr := rt.llmConfig(inst); lerr != nil {
			return fail(lerr.Error())
		}
		return fail("云端官方模型未接通")
	}
	root, err := jailRoot(inst.dir, inst.meta.Kind)
	if err != nil {
		return fail(err.Error())
	}
	history, err := inst.book.History(taskID)
	if err != nil {
		return fail(err.Error())
	}
	host := &agentHost{
		rt:              rt,
		inst:            inst,
		task:            taskID,
		request:         requestID,
		root:            root,
		turn:            ctx,
		cfg:             cfg,
		userRequirement: text,
		started:         time.Now(),
	}
	defer host.CloseVisualPreview()
	host.phasePrompt = phasePrompt
	result := agentruntime.RunAgentTurn(host, text, codingHistory(history), rt.httpClient)
	if ctx.Err() != nil {
		return "", true, nil
	}
	files := host.producedFiles()
	// publishTerminal seals the book row before the frame is queued.
	// Stage the same keys so a fetch still works when that seal did not store.
	inst.stageProduced(files)
	rt.publishTurnReasoning(host, result)
	rt.publishTurnContextUsage(host, result)
	if len(files) > 0 {
		slog.Info("cloudagent turn produced files",
			slog.String("instance", inst.meta.ID), slog.String("task", taskID),
			slog.String("request", requestID), slog.Any("files", files))
	}
	if result.AskUser != nil {
		question := strings.TrimSpace(result.AskUser.Question)
		if strings.TrimSpace(result.Text) != "" {
			question = strings.TrimSpace(result.Text) + "\n" + question
		}
		rt.publishTerminal(inst, taskID, requestID, question, false, files, map[string]any{
			"terminal": attachInlineThumbnail(attachFiles(askUserTerminal(result.AskUser, question, taskID), files), root, files),
		})
		return question, false, files
	}
	if strings.TrimSpace(result.Error) != "" {
		errText := cloudTerminalErrorText(inst, result.Error)
		rt.publishTerminal(inst, taskID, requestID, errText, true, files, map[string]any{
			"terminal": attachInlineThumbnail(attachFiles(map[string]any{"text": errText}, files), root, files),
		})
		return errText, true, files
	}
	rt.publishTerminal(inst, taskID, requestID, result.Text, false, files, map[string]any{
		"terminal": attachInlineThumbnail(attachFiles(map[string]any{"text": result.Text}, files), root, files),
	})
	return result.Text, false, files
}

func priorHistory(rows []string) []agentservice.Message {
	out := make([]agentservice.Message, 0, len(rows))
	for _, row := range rows {
		role, content, _ := strings.Cut(row, "\n")
		out = append(out, agentservice.Message{Role: agentservice.MessageRole(role), Content: content})
	}
	if n := len(out); n > 0 && out[n-1].Role == agentservice.MessageRoleUser {
		out = out[:n-1]
	}
	return out
}

func (rt *Runtime) executor() executor {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.exec == nil {
		rt.exec = &agentservice.CoreAgentExecutor{HTTPClient: rt.httpClient}
	}
	return rt.exec
}

func (rt *Runtime) fetchFile(inst *instance, rel string) (json.RawMessage, error) {
	return rt.readWorkspaceFile(inst, "", rel)
}

// readWorkspaceFile reads rel. An empty root uses the published jail; a
// turn passes the root it adopted under jailMu so the read matches the write.
func (rt *Runtime) readWorkspaceFile(inst *instance, root, rel string) (json.RawMessage, error) {
	var err error
	if strings.TrimSpace(root) == "" {
		root, err = jailRoot(inst.dir, inst.meta.Kind)
		if err != nil {
			return nil, err
		}
	}
	path, err := resolveInJail(root, rel)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		if alt, _, ok := strandedRegular(inst.dir, root, canonicalArtifactRel(root, path)); ok {
			file, err = os.Open(alt)
		}
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 1<<20))
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"path": rel, "content": string(raw)})
}

// serveFileMaxBytes matches the desktop fetch_file cap so the same download
// path handles local-remote and cloud artifacts identically.
const serveFileMaxBytes = 4 << 20

// serveFile returns one produced file the desktop fetch_file shape — name,
// size, base64 bytes. Like the desktop op it only serves paths a turn
// recorded as produced, never an arbitrary workspace read.
func (rt *Runtime) serveFile(inst *instance, rel string) (json.RawMessage, error) {
	if inst != nil {
		inst.jailMu.Lock()
		defer inst.jailMu.Unlock()
	}
	deny := func(reason string, err error) (json.RawMessage, error) {
		slog.Warn("cloudagent fetch artifact denied",
			slog.String("instance", inst.meta.ID), slog.String("path", rel), slog.String("reason", reason))
		return nil, err
	}
	root, err := jailRoot(inst.dir, inst.meta.Kind)
	if err != nil {
		return deny("jail-root", err)
	}
	path, err := resolveInJail(root, rel)
	if err != nil {
		return deny("jail", err)
	}
	key := canonicalArtifactRel(root, path)
	// sealReply commits the book row before the response frame. Finish drops
	// the staged key only after the turn closes. Check staged first so a seal
	// that did not store (the turn was already interrupted) still serves, and
	// a book read of an uncommitted insert cannot lose to clearStaged.
	if key == "" || (!inst.stagedHas(key) && !inst.book.producedPaths()[key]) {
		return deny("not-produced", errors.New("没有找到这个文件"))
	}
	// Lstat like the desktop fetch: a recorded path swapped for a symlink or
	// special file after the turn must not leak an unrelated target. A miss
	// inside the checkout can still be a file left beside it, before
	// ConnectGit merged the loose workspace. A name collision is not guessed
	// here: the merge rewrites the book key to the path that landed.
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		if alt, altInfo, ok := strandedRegular(inst.dir, root, key); ok {
			path, info = alt, altInfo
		} else {
			return deny("missing", errors.New("这个文件已经不在了"))
		}
	}
	if info.Size() > serveFileMaxBytes {
		return deny("too-large", fmt.Errorf("文件太大（%.1f MB），暂不支持回传", float64(info.Size())/(1<<20)))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return deny("read-failed", errors.New("这个文件暂时读取失败"))
	}
	slog.Info("cloudagent fetch artifact",
		slog.String("instance", inst.meta.ID), slog.String("path", rel), slog.Int64("size", info.Size()))
	return json.Marshal(map[string]any{
		"name":        filepath.Base(path),
		"size":        info.Size(),
		"data_base64": base64.StdEncoding.EncodeToString(raw),
	})
}
