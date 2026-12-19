package guiapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	wailsruntime "github.com/RapidAI/CodeClaw/guiapp/wruntime"
)

// fileCompanionToolsDisabled reports a companion owner. The model request for
// that owner carries no tool definitions. It does not consult pet tool mode.
func fileCompanionToolsDisabled(userID string) bool {
	return strings.HasPrefix(strings.TrimSpace(userID), "file-companion:")
}

// fileCompanionTurnWithoutTools is the start-of-turn gate. A file-companion
// user id or platform is handled before semantic tool routing.
func fileCompanionTurnWithoutTools(userID, platform string) bool {
	if fileCompanionToolsDisabled(userID) {
		return true
	}
	return strings.TrimSpace(platform) == desktopLaunchFileCompanion
}

func fileCompanionLoopPlatform(ctx *LoopContext) string {
	if ctx == nil {
		return ""
	}
	return ctx.Platform
}

// FileCompanionTurnRequest is one chat turn about the open file.
type FileCompanionTurnRequest struct {
	Path           string `json:"path"`
	Text           string `json:"text"`
	Selection      string `json:"selection,omitempty"`
	SelectionStart *int   `json:"selection_start,omitempty"`
	RequestID      string `json:"request_id,omitempty"`
	Lang           string `json:"lang,omitempty"`
	// Purpose "paper" asks for a host-written interpretation PDF.
	// Ordinary chat leaves this empty and still has no tools.
	Purpose string `json:"purpose,omitempty"`
}

// SendFileCompanionMessage runs one turn on the private transcript. The model
// request has no tools. A selection rewrite is appended after the selection
// by the host; the model cannot write a sibling path.
func (a *App) SendFileCompanionMessage(req FileCompanionTurnRequest) error {
	if a == nil {
		return errors.New("app unavailable")
	}
	if !a.fileCompanionAvailable() {
		return errors.New("file companion is not running")
	}
	path := strings.TrimSpace(req.Path)
	text := strings.TrimSpace(req.Text)
	if path == "" || text == "" {
		return errors.New("path and text are required")
	}
	// /clear is a local command. The model turn would append the file path
	// and stop matching the slash command, so handle it before that wrap.
	if fileCompanionIsClearCommand(text) {
		return a.ClearFileCompanionChat(path)
	}
	req = fileCompanionWithCommandAlias(req)
	grant, canonical, err := a.fileCompanionGrant(path)
	if err != nil {
		return err
	}
	if sentence := fileCompanionPurposeConflict(canonical, req); sentence != "" {
		sessionID := fileCompanionSessionID(canonical)
		userID := "file-companion:" + sessionID
		requestID := strings.TrimSpace(req.RequestID)
		if requestID == "" {
			requestID = fmt.Sprintf("file-companion-%d", time.Now().UnixNano())
		}
		return a.fileCompanionFailNote(requestID, userID, sentence)
	}
	if fileCompanionWantsVideoNote(canonical, req) {
		return a.fileCompanionRunVideoNote(path, canonical, req)
	}
	prompt, turn, selection, prefer := fileCompanionOutgoing(canonical, req)
	paper := fileCompanionIsPaperPurpose(req.Purpose)
	teaching := fileCompanionIsTeachingPurpose(req.Purpose)
	if excerpt := a.fileCompanionLoadNoteExcerpt(canonical); excerpt != "" && !paper && !teaching {
		turn = fileCompanionAppendNoteExcerpt(turn, excerpt)
	}
	a.rememberFileCompanionSelection(path, selection, prefer)
	a.noteFileCompanionConfigChanged()
	if _, err := a.LoadConfig(); err != nil {
		logFileCompanion("config reload failed")
	}
	sessionID := fileCompanionSessionID(canonical)
	userID := "file-companion:" + sessionID
	if err := a.ensureFileCompanionHandler(userID, sessionID); err != nil {
		return err
	}
	logFileCompanion("turn start session=%s", sessionID)
	requestID := strings.TrimSpace(req.RequestID)
	if requestID == "" {
		requestID = fmt.Sprintf("file-companion-%d", time.Now().UnixNano())
	}
	// Forget runs after deliver has read the flag. A click during the model
	// call is still visible at the write.
	defer a.fileCompanionForgetChatStop(requestID)
	cancelCtx := a.ctx
	if cancelCtx == nil {
		cancelCtx = context.Background()
	}
	msg := IMUserMessage{
		RequestID:              requestID,
		UserID:                 userID,
		Platform:               desktopLaunchFileCompanion,
		Text:                   turn,
		Lang:                   firstNonEmpty(strings.TrimSpace(req.Lang), strings.TrimSpace(a.CurrentLanguage)),
		NoWorkflowInterception: true,
		AssistantBinding: &agent.AssistantBinding{
			Mode:          "file-companion",
			InitialPrompt: prompt,
		},
		CancelCtx: cancelCtx,
	}
	// The open file travels as implicit context. Drawings do the same: they are
	// already part of the answer's subject, and the model has no tool to go and
	// read them itself.
	var turnFigures []companionFigure
	if fileCompanionTurnUsesFigures(selection, paper, agent.IsImageFilePath(path)) {
		if inventory := a.fileCompanionFigures(canonical); len(inventory) > 0 {
			msg, turnFigures = a.fileCompanionAttachFigures(msg, inventory)
		}
	}
	// The turn's 图N list starts with whatever went out with the question.
	// Companion tools append to the same list, so a rendered page continues
	// the numbering instead of starting its own.
	a.seedFileCompanionTurnFigures(userID, turnFigures)
	// The produced-file list starts empty: a file an earlier turn made belongs
	// to that turn's reply, not to this one.
	a.seedFileCompanionTurnFiles(userID)
	if agent.IsImageFilePath(path) {
		msg = a.attachFileCompanionImage(msg, path)
	}
	streamEvents := newAIAssistantStreamEventEmitter(a, requestID, userID)
	onProgress := func(progressText string) {
		if progressText == "" || progressText == imHeartbeatMsg {
			return
		}
		if !isVisibleAIAssistantProgressText(progressText) {
			return
		}
		streamEvents.emit("ai-assistant-progress", progressText)
	}
	onToken := func(delta string) {
		if delta == "" {
			return
		}
		streamEvents.emit("ai-assistant-token", delta)
	}
	onNewRound := func() {
		streamEvents.emit("ai-assistant-new-round", "")
	}
	onStreamDone := func() {
		streamEvents.emit("ai-assistant-stream-done", "")
	}
	msg = a.fileCompanionPrepareScannedPDF(msg, canonical, text, onProgress)
	// Participants read this question while the model is still answering.
	// The push after the turn sends the answer. A paper turn's stored line is
	// the paper brief, not this text, so it stays with the finished turn.
	if !paper && !teaching {
		if visible := fileCompanionVisibleUserText(text); visible != "" {
			// Freeze the transcript before the model runs. A late read would
			// see this turn's answer and either skip the question or append
			// it after the reply.
			if body, shares, ok := a.prepareFileCompanionShareQuestion(canonical, visible); ok {
				go a.sendFileCompanionShareQuestion(body, shares)
			}
		}
	}
	var resp *IMAgentResponse
	if fileCompanionTurnModelHook != nil {
		resp = fileCompanionTurnModelHook(msg)
	} else {
		resp = a.fileCompanionHandler().HandleIMMessageWithProgressAndStream(msg, onProgress, onToken, onNewRound, onStreamDone)
	}
	// The turn result is a separate event. Flush first so a token still inside
	// the coalesce window cannot land after the finished reply.
	streamEvents.flushTokens()
	if resp != nil {
		// The reply is matched against the whole turn list: the figures the
		// question carried plus any page renders or extracts the tools made
		// while answering.
		if figures := a.fileCompanionTurnFigures(userID); len(figures) > 0 {
			resp.FileCompanionFigures = fileCompanionFiguresForReply(figures, text, resp.Text)
		}
		// A file the model wrote this turn rides on the reply, so the window
		// can offer it as a 产出物 card instead of leaving a bare path in the
		// prose.
		if files := a.fileCompanionTurnFiles(userID); len(files) > 0 {
			resp.FileCompanionFiles = files
		}
	}
	if a.fileCompanionChatStopped(requestID) {
		return a.fileCompanionFinishCancelledTurn(sessionID, userID, requestID, resp)
	}
	if paper {
		return a.fileCompanionDeliverPaper(canonical, sessionID, userID, requestID, resp)
	}
	if teaching {
		return a.fileCompanionDeliverTeaching(canonical, sessionID, userID, requestID, req.Purpose, resp)
	}
	return a.fileCompanionDeliverTurn(path, grant, canonical, sessionID, userID, requestID, selection, prefer, resp)
}

// fileCompanionMarkChatStopped records one request the progress button cancelled.
// An empty id matches nothing, so a click after the turn has finished cannot
// stop the next question.
func (a *App) fileCompanionMarkChatStopped(requestID string) {
	requestID = strings.TrimSpace(requestID)
	if a == nil || requestID == "" {
		return
	}
	st := a.companionRuntime()
	st.chatMu.Lock()
	defer st.chatMu.Unlock()
	if st.chatStop == nil {
		st.chatStop = map[string]struct{}{}
	}
	st.chatStop[requestID] = struct{}{}
}

func (a *App) fileCompanionChatStopped(requestID string) bool {
	requestID = strings.TrimSpace(requestID)
	if a == nil || requestID == "" {
		return false
	}
	st := a.companionRuntime()
	st.chatMu.Lock()
	defer st.chatMu.Unlock()
	if st.chatStop == nil {
		return false
	}
	_, ok := st.chatStop[requestID]
	return ok
}

func (a *App) fileCompanionForgetChatStop(requestID string) {
	requestID = strings.TrimSpace(requestID)
	if a == nil || requestID == "" {
		return
	}
	st := a.companionRuntime()
	st.chatMu.Lock()
	defer st.chatMu.Unlock()
	delete(st.chatStop, requestID)
}

// errFileCompanionTurnCancelled means this request was stopped before its
// bytes became the file the reader has open. Callers keep the partial reply
// and do not surface the sentinel.
var errFileCompanionTurnCancelled = errors.New("file companion turn cancelled")

// fileCompanionBeforeCommitHook runs after the new bytes exist and before
// fileCompanionPublishTurn takes chatMu. Tests cancel the turn from here.
var fileCompanionBeforeCommitHook func()

// fileCompanionPublishTurn commits a file while holding chatMu.
// fileCompanionMarkChatStopped takes that same lock, so a cancel either is
// visible here and commit is skipped, or it lands after commit has returned.
// The slow work (PDF generation, office encoding) stays outside this lock.
func (a *App) fileCompanionPublishTurn(requestID string, commit func() error) error {
	if a == nil {
		return errors.New("app unavailable")
	}
	if fileCompanionBeforeCommitHook != nil {
		fileCompanionBeforeCommitHook()
	}
	requestID = strings.TrimSpace(requestID)
	st := a.companionRuntime()
	st.chatMu.Lock()
	defer st.chatMu.Unlock()
	if requestID != "" && st.chatStop != nil {
		if _, stopped := st.chatStop[requestID]; stopped {
			return errFileCompanionTurnCancelled
		}
	}
	if commit == nil {
		return nil
	}
	return commit()
}

// fileCompanionFinishCancelledTurn ends a turn the reader stopped.
// The partial reply stays on the event. The open file and a paper PDF do not.
func (a *App) fileCompanionFinishCancelledTurn(sessionID, userID, requestID string, resp *IMAgentResponse) error {
	if resp == nil {
		resp = &IMAgentResponse{}
	}
	resp.Error = ""
	resp.LocalFilePath = ""
	resp.LocalFilePaths = nil
	a.emitFileCompanionTurn(requestID, userID, resp)
	logFileCompanion("turn end session=%s cancelled", sessionID)
	return nil
}

// CancelFileCompanionGeneration stops one file's in-flight chat.
// requestID is the turn the window started. The transcript and chat generation
// stay. A note that is running for this file is cancelled as well.
func (a *App) CancelFileCompanionGeneration(path, requestID string) error {
	if a == nil {
		return errors.New("app unavailable")
	}
	if !a.fileCompanionAvailable() {
		return errors.New("file companion is not running")
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("path is required")
	}
	_, canonical, err := a.fileCompanionGrant(path)
	if err != nil {
		return err
	}
	sessionID := fileCompanionSessionID(canonical)
	userID := "file-companion:" + sessionID
	a.fileCompanionMarkChatStopped(requestID)
	a.fileCompanionMarkNoteStopped(sessionID, requestID)
	if a.fileCompanionHandler() != nil {
		_, _ = a.fileCompanionHandler().RequestCancelSessionForUser(userID)
	}
	return nil
}

// InjectFileCompanionGuideReference interjects a queued companion line into
// the turn that is running now (插话). It uses the same live-steer path as the
// main AI assistant's input-buffer guide launch: the text lands as a user-role
// steering message on the next agent loop iteration instead of starting a new
// turn. True means the running turn accepted it; false lets the caller keep
// the line queued for the next turn.
func (a *App) InjectFileCompanionGuideReference(sessionID, text, launchID, expectedRequestID string) (bool, error) {
	if a == nil {
		return false, errors.New("app unavailable")
	}
	if !a.fileCompanionAvailable() {
		return false, errors.New("file companion is not running")
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false, errors.New("session id is required")
	}
	handler := a.fileCompanionHandler()
	if handler == nil {
		return false, nil
	}
	return handler.InjectGuideReferenceWithID("file-companion:"+sessionID, text, launchID, expectedRequestID), nil
}

func (a *App) fileCompanionDeliverTurn(path string, grant *fileCompanionGrant, canonical, sessionID, userID, requestID, selection string, selectionStart int, resp *IMAgentResponse) error {
	if a.fileCompanionChatStopped(requestID) {
		return a.fileCompanionFinishCancelledTurn(sessionID, userID, requestID, resp)
	}
	if resp == nil {
		logFileCompanion("turn end session=%s empty", sessionID)
		return errors.New("empty response")
	}
	if strings.TrimSpace(resp.Error) != "" {
		logFileCompanion("turn end session=%s error", sessionID)
		a.emitFileCompanionTurn(requestID, userID, resp)
		return errors.New(resp.Error)
	}
	reply := strings.TrimSpace(resp.Text)
	ext := strings.ToLower(filepath.Ext(canonical))
	if ext == ".xlsx" || ext == ".pptx" {
		if a.fileCompanionChatStopped(requestID) {
			return a.fileCompanionFinishCancelledTurn(sessionID, userID, requestID, resp)
		}
		applied, officeErr := a.fileCompanionApplyModelOfficeReply(canonical, requestID, reply)
		if errors.Is(officeErr, errFileCompanionTurnCancelled) {
			return a.fileCompanionFinishCancelledTurn(sessionID, userID, requestID, resp)
		}
		if officeErr != nil {
			logFileCompanion("turn end session=%s office-refused", sessionID)
			if strings.TrimSpace(resp.Error) == "" {
				resp.Error = officeErr.Error()
			}
			a.emitFileCompanionTurn(requestID, userID, resp)
			return officeErr
		}
		if applied {
			resp.LocalFilePath = canonical
		}
	} else if strings.TrimSpace(selection) != "" && grant != nil && grant.Editable && reply != "" {
		if a.fileCompanionChatStopped(requestID) {
			return a.fileCompanionFinishCancelledTurn(sessionID, userID, requestID, resp)
		}
		result, appendErr := a.fileCompanionWriteText(path, grant.LoadedHash, requestID, func(current string) (string, error) {
			return fileCompanionAppendAfterSelection(current, selection, reply, selectionStart), nil
		})
		if errors.Is(appendErr, errFileCompanionTurnCancelled) {
			return a.fileCompanionFinishCancelledTurn(sessionID, userID, requestID, resp)
		}
		if appendErr != nil {
			logFileCompanion("turn end session=%s append-refused", sessionID)
			if strings.TrimSpace(resp.Error) == "" {
				resp.Error = appendErr.Error()
			}
			a.emitFileCompanionTurn(requestID, userID, resp)
			return appendErr
		}
		if result.Conflict || !result.Saved {
			if result.Conflict {
				logFileCompanion("turn end session=%s conflict", sessionID)
			} else {
				logFileCompanion("turn end session=%s append-refused", sessionID)
			}
			if strings.TrimSpace(resp.Error) == "" {
				if result.Error != "" {
					resp.Error = result.Error
				} else {
					resp.Error = "file changed on disk"
				}
			}
			a.emitFileCompanionTurn(requestID, userID, resp)
			return errors.New(resp.Error)
		}
		resp.LocalFilePath = canonical
	}
	a.emitFileCompanionTurn(requestID, userID, resp)
	logFileCompanion("turn end session=%s", sessionID)
	return nil
}

func (a *App) emitFileCompanionTurn(requestID, sessionKey string, resp *IMAgentResponse) {
	if a == nil {
		return
	}
	if resp == nil {
		resp = &IMAgentResponse{}
	}
	resp.RequestID = requestID
	resp.SessionKey = sessionKey
	payload, err := json.Marshal(resp)
	if err != nil {
		logFileCompanion("turn emit failed")
		return
	}
	a.recordCompanionEvent("ai-assistant-response", string(payload))
	a.emitEvent("ai-assistant-response", string(payload))
}

func (a *App) recordCompanionEvent(name, data string) {
	if a == nil {
		return
	}
	st := a.companionRuntime()
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.recordEvents {
		return
	}
	st.events = append(st.events, recordedCompanionEvent{Name: name, Data: data})
}

// fileCompanionWebLookupPrompt is the literature-lookup contract. It is short
// on purpose: the PDF prompt already explains page tools and pdf_generate,
// and repeating that contract made the model follow the shorter copy.
func fileCompanionWebLookupPrompt() string {
	return "文献比对用 web_search 和 web_fetch：前者检索公开网页，后者打开结果里的 http 或 https 链接。query 只放题名、作者或短检索词，不要粘贴正文。公开论文（arXiv、直接 PDF、论文落地页）由 web_fetch 经论文下载保存到文档管理并打开，返回值里是论文正文；还没读完就用同一 url 的 offset 续读。不能指定保存路径，不能下载论文以外的文件，不能访问内网，也不能使用浏览器登录态。没有检索到就说明没核实到，不要把未核实的背景知识写成检索结果。"
}

// fileCompanionSharedToolPrompt introduces the one tool list on documents
// whose older prompt forbade tools. forbidOtherTools keeps the sentence those
// prompts are tested for. The PDF prompt must not contain that sentence.
func fileCompanionSharedToolPrompt(forbidOtherTools bool) string {
	text := "所有文档使用同一套工具。读正文用 read_document，不要传路径。它支持 Word、Excel、PowerPoint、PDF、纯文本、Markdown、EPUB、MOBI 和邮件。长文用返回的 offset 续读。read_document 读不出需要的结构时，用 craft_tool 生成一次性脚本，从当前文档提取或整理数据。task 只描述要提取什么，不要粘贴正文，不要写路径，也不要带网址。脚本不能修改当前文件。" + fileCompanionWebLookupPrompt() + "pdf_read_pages、pdf_render_page、pdf_extract_images、pdf_restore 只在当前文件是 PDF 时可用。pdf_generate 对所有文档都可用：用户要笔记、讲义、总结或复习提纲时，把完整正文放进 markdown。回答里只写一句说明并让用户点产出物卡片的「保存」，不要再抄一遍正文，也不要指定保存路径。只有 pdf_generate 返回了结果，才可以说文件已经生成。"
	if forbidOtherTools {
		text += "除了这一套工具，不要使用工具去读写本机其它文件或执行命令。"
	}
	return text
}

// fileCompanionTeXMathRule is the reply-format contract for formulas. The GUI
// renders TeX with KaTeX; a formula wrapped in backticks or a code fence
// reaches the reader as raw source because code stays literal by design.
const fileCompanionTeXMathRule = "数学公式用 TeX 写：行内用 $...$，独立成行用 $$...$$。不要用反引号或代码块包公式；代码块只放代码。"

func fileCompanionPrompt(name, ext string) string {
	base := "你是文件伴读。只讨论当前打开的这一个文件：" + name + "。不要引用其他文件。用户没有要求生成新文件时，不要声称已经生成或发送了 PDF。" + fileCompanionTeXMathRule
	switch strings.ToLower(ext) {
	case ".pdf":
		return base + "查看这份 PDF 可以用工具：pdf_read_pages 读指定页原文；pdf_render_page 裁出某一页上的插图（Figure / 图）和图注，不包含同页正文和表格；pdf_extract_images 提取文档内嵌位图。要看某一张图时传 figure（图号，如 1）。不传 figure 时，该页有图注就只返回裁好的图。只有用户明确要看整页版式时才传 full=true。不要为了展示一张图去要整页。工具生成的图在本轮从「图1」重新编号，和上一轮的图号无关。回答里写工具刚刚返回的那个「图N」，宿主会把这张原图放在回答下面展示给用户；不要沿用上一轮的编号，也不要自己加一。扫描页没有文字层时，pdf_read_pages 会先用本机 PP-OCRv6 识别再返回文字。不要安装其他识别引擎。用户要把扫描版转成按原版式重新生成的 PDF 时，调用 pdf_restore。它用本机版面分析、PP-OCRv6 和已经接入的公式模型重做每一页：正文每一行按识别到的原位置写回，公式还原到公式框里，插图从扫描图里裁出来放回原处，有线表格恢复成表格。不覆盖当前打开的文件。单次最多 16 页，没做完就再调用一次。只有 pdf_restore 返回了结果，才可以说已经生成。不要安装其他识别引擎。用户要成品文件（笔记、讲义、总结、复习提纲、复习 PDF）时，调用 pdf_generate，把完整的成品正文放进 markdown，标题放进 title；正文里可以写「图N」指代这一轮的原图，宿主会把这些图附在 PDF 末尾。回答里只写一句说明并让用户点产出物卡片的「保存」，不要把正文再抄一遍，也不要贴出文件的完整路径（只有用户明确问文件在哪时才给）。文件由宿主写进它自己的结果目录，宿主会把它作为「产出物」放在回答下面，用户可以点「保存」自己选目录；你不能指定保存路径，也不要声称已经保存到了某个目录。只有 pdf_generate 返回了结果，才可以说文件已经生成。如果用户只是明确要把这段回答原样存成 PDF，告诉他点回答下面的「导出为 PDF」，不要调用 pdf_generate。整篇文本用 read_document，不要传路径；按页、看图和扫描识别仍用上面的 PDF 工具。内置阅读不够时用 craft_tool 生成一次性脚本提取当前文档里的结构。task 只描述要提取什么，不要粘贴正文，不要写路径，也不要带网址。脚本不能修改当前文件。" + fileCompanionWebLookupPrompt()
	case ".xlsx":
		return base + fileCompanionSharedToolPrompt(true) + "如果用户要求修改这个工作簿，只返回一个完整的 JSON 对象 {\"sheets\":[...]}，不要附加说明。宿主会在工具循环之外整本替换当前文件。只讨论内容时用普通文字回答，不要返回 sheets JSON。"
	case ".pptx":
		return base + fileCompanionSharedToolPrompt(true) + "如果用户要求修改这个幻灯片，只返回一个完整的 JSON 对象 {\"title\":\"\",\"slides\":[...]}，不要附加说明。宿主会在工具循环之外整本替换当前文件。只讨论内容时用普通文字回答，不要返回 slides JSON。"
	case ".mp4", ".m4v", ".webm", ".mov", ".avi", ".mkv",
		".mp3", ".wav", ".ogg", ".oga", ".m4a", ".aac", ".flac":
		return base + fileCompanionSharedToolPrompt(true) + "当前提示里只有文件名，没有画面、字幕或转写。直接回答，语言遵循系统提示的回复语言规则，不要复述系统说明，也不要写出分析步骤。不要在没有证据时编造情节、人名或数字。不要凭文件名调用 pdf_generate 编一份笔记。如果用户想要笔记，告诉他们点「生成笔记」或发送「生成笔记」。"
	default:
		return base + fileCompanionSharedToolPrompt(true) + "用户选中一段并要求翻译或改写时，只返回改写后的文字。宿主会把这段文字追加到选区之后，原文保留。"
	}
}

func fileCompanionUserTurn(path, text, selection string) string {
	var b strings.Builder
	b.WriteString(text)
	if strings.TrimSpace(selection) != "" {
		b.WriteString("\n\n选中的原文：\n")
		b.WriteString(selection)
	}
	b.WriteString("\n\n")
	b.WriteString(agent.FilePathPromptPrefix)
	b.WriteString("\n")
	b.WriteString(path)
	b.WriteString("\n")
	return b.String()
}

func (a *App) attachFileCompanionImage(msg IMUserMessage, path string) IMUserMessage {
	if a == nil || a.fileCompanionHandler() == nil {
		return msg
	}
	cfg := a.fileCompanionHandler().getMaclawLLMConfig()
	if !cfg.SupportsVision {
		msg.Text += "\n\n当前模型不能看图，只保留文件名：" + filepath.Base(path)
		return msg
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 || info.Size() > 20<<20 {
		msg.Text += "\n\n当前模型不能看图，只保留文件名：" + filepath.Base(path)
		return msg
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		msg.Text += "\n\n当前模型不能看图，只保留文件名：" + filepath.Base(path)
		return msg
	}
	msg.Attachments = []agent.MessageAttachment{{
		Type:     "image",
		FileName: filepath.Base(path),
		MimeType: fileCompanionImageMime(path),
		Data:     base64.StdEncoding.EncodeToString(raw),
		Size:     info.Size(),
	}}
	return msg
}

func fileCompanionImageMime(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	case ".svg":
		return "image/svg+xml"
	default:
		return "image/png"
	}
}

// fileCompanionIsClearCommand reports /new, /reset, and /clear. A fullwidth
// slash and any letter case match. Extra words stay a normal question.
func fileCompanionIsClearCommand(text string) bool {
	text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "\uFEFF"))
	if strings.HasPrefix(text, "／") {
		text = "/" + strings.TrimPrefix(text, "／")
	}
	switch strings.ToLower(text) {
	case "/new", "/reset", "/clear":
		return true
	default:
		return false
	}
}

// ClearFileCompanionChat drops the right-hand chat for one open file.
// The file itself is left as it is. A turn that is still running is cancelled
// and cannot write the old transcript back.
func (a *App) ClearFileCompanionChat(path string) error {
	if a == nil {
		return errors.New("app unavailable")
	}
	if !a.fileCompanionAvailable() {
		return errors.New("file companion is not running")
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("path is required")
	}
	_, canonical, err := a.fileCompanionGrant(path)
	if err != nil {
		return err
	}
	sessionID := fileCompanionSessionID(canonical)
	userID := "file-companion:" + sessionID
	if err := a.ensureFileCompanionHandler(userID, sessionID); err != nil {
		return err
	}
	a.fileCompanionCancelNote(sessionID)
	if a.fileCompanionHandler() != nil {
		_, _ = a.fileCompanionHandler().RequestCancelSessionForUser(userID)
	}
	side := filepath.Join(a.GetDataDir(), "file-companion", "sessions", sessionID+".json")
	if err := a.fileCompanionDropChat(userID, side); err != nil {
		return err
	}
	logFileCompanion("chat cleared session=%s", sessionID)
	return nil
}

// fileCompanionSnapshotChat reads one companion transcript and the generation
// a later save must still match. Both are taken under chatMu. A sync bumps
// that generation and writes its transcript before releasing the same lock,
// so this turn cannot keep the old messages and the new generation.
func (a *App) fileCompanionSnapshotChat(userID string) ([]agent.ConversationEntry, uint64, bool) {
	if a == nil {
		return nil, 0, false
	}
	userID = strings.TrimSpace(userID)
	if !fileCompanionToolsDisabled(userID) {
		return nil, 0, false
	}
	st := a.companionRuntime()
	st.chatMu.Lock()
	defer st.chatMu.Unlock()
	if st.chatDiscard != nil {
		st.chatDiscard[userID] = false
	}
	gen := uint64(0)
	if st.chatGen != nil {
		gen = st.chatGen[userID]
	}
	var entries []agent.ConversationEntry
	if a.fileCompanionHandler() != nil && a.fileCompanionHandler().memory != nil {
		// Load already returns a slice this caller owns; no second full copy.
		entries = a.fileCompanionHandler().memory.Load(userID)
	}
	return entries, gen, true
}

// fileCompanionReplaceChat installs a transcript and retires a turn that
// already read the previous one. The bump and the save share chatMu with
// fileCompanionSnapshotChat. A turn cannot observe the new generation while
// the old messages are still what Load returns.
func (a *App) fileCompanionReplaceChat(userID string, entries []agent.ConversationEntry) bool {
	if a == nil || a.fileCompanionHandler() == nil || a.fileCompanionHandler().memory == nil {
		return false
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false
	}
	st := a.companionRuntime()
	st.chatMu.Lock()
	defer st.chatMu.Unlock()
	if st.chatGen == nil {
		st.chatGen = map[string]uint64{}
	}
	st.chatGen[userID]++
	if st.chatDiscard == nil {
		st.chatDiscard = map[string]bool{}
	}
	st.chatDiscard[userID] = true
	a.fileCompanionHandler().memory.Save(userID, entries)
	return true
}

// fileCompanionCaptureChatGen records that the next companion turn may save.
// It returns the clear generation that turn must still match at save time.
func (a *App) fileCompanionCaptureChatGen(userID string) uint64 {
	if a == nil {
		return 0
	}
	st := a.companionRuntime()
	st.chatMu.Lock()
	defer st.chatMu.Unlock()
	if st.chatDiscard != nil {
		st.chatDiscard[userID] = false
	}
	if st.chatGen == nil {
		return 0
	}
	return st.chatGen[userID]
}

// fileCompanionCommitChat runs save only when this turn is still the chat
// the user has not cleared. Clear holds the same lock, so a save cannot
// land between the generation bump and the empty transcript.
func (a *App) fileCompanionCommitChat(userID string, turn *inFlightTurn, save func()) bool {
	if a == nil || save == nil {
		return false
	}
	st := a.companionRuntime()
	st.chatMu.Lock()
	defer st.chatMu.Unlock()
	current := uint64(0)
	if st.chatGen != nil {
		current = st.chatGen[userID]
	}
	if turn != nil && turn.clearGen != current {
		return false
	}
	if turn == nil && st.chatDiscard != nil && st.chatDiscard[userID] {
		return false
	}
	save()
	return true
}

// fileCompanionDropChat forgets one companion transcript. The side file is
// removed after the flush, so a reopen cannot restore the cleared bubbles.
func (a *App) fileCompanionDropChat(userID, side string) error {
	if a == nil {
		return errors.New("app unavailable")
	}
	st := a.companionRuntime()
	st.chatMu.Lock()
	if st.chatGen == nil {
		st.chatGen = map[string]uint64{}
	}
	st.chatGen[userID]++
	if st.chatDiscard == nil {
		st.chatDiscard = map[string]bool{}
	}
	st.chatDiscard[userID] = true
	// The turn registry lives under the runtime lock. A cleared chat drops its
	// live figures and their servable paths, so a reopen cannot show a render
	// from a transcript that no longer exists.
	st.mu.Lock()
	if st.turnFigures != nil {
		delete(st.turnFigures, userID)
	}
	if st.figureLedger != nil {
		delete(st.figureLedger, userID)
	}
	if st.turnFiles != nil {
		delete(st.turnFiles, userID)
	}
	st.mu.Unlock()
	st.chatMu.Unlock()
	// The files this session produced are dropped with the transcript: the
	// cards that showed them are gone, so the manifest must not put them
	// back on a later answer.
	if sessionID := fileCompanionSessionOf(userID); sessionID != "" {
		if path := a.fileCompanionGeneratedManifestPathBySession(sessionID); path != "" {
			_ = os.Remove(path)
		}
	}
	if a.fileCompanionHandler() != nil && a.fileCompanionHandler().memory != nil {
		a.fileCompanionHandler().memory.Clear(userID)
		_ = a.fileCompanionHandler().memory.FlushNow()
	}
	if strings.TrimSpace(side) == "" {
		return nil
	}
	if err := os.Remove(side); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (a *App) fileCompanionAvailable() bool {
	return a != nil
}

func (a *App) fileCompanionHandler() *IMMessageHandler {
	if a == nil {
		return nil
	}
	st := a.companionRuntime()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.handler
}

// ensureFileCompanionHandler builds the companion IM handler on a private
// store. It does not call ensureConversationMemory, so the main assistant
// transcript is neither opened nor rewritten.
func (a *App) ensureFileCompanionHandler(userID, sessionID string) error {
	if a == nil {
		return errors.New("app unavailable")
	}
	dir := filepath.Join(a.GetDataDir(), "file-companion")
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0o755); err != nil {
		return err
	}
	st := a.companionRuntime()
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.handler == nil {
		mem := agent.NewPersistentConversationMemory(filepath.Join(dir, "conversations.json"))
		if err := mem.EnsureStoreFile(); err != nil {
			return err
		}
		st.handler = newIMMessageHandler(a, a.remoteSessions, mem, nil)
	}
	if st.handler == nil || st.handler.memory == nil {
		return errors.New("file companion transcript is unavailable")
	}
	side := filepath.Join(dir, "sessions", sessionID+".json")
	return st.handler.memory.UseSeparateSessionFile(userID, side)
}

// fileCompanionReplaceOffice wholly replaces the current .xlsx or .pptx.
// It runs outside the agent loop and calls the existing writers directly.
func (a *App) fileCompanionReplaceOffice(path string, payload map[string]interface{}) error {
	_, err := a.fileCompanionWriteOffice(path, "", payload)
	return err
}

// fileCompanionWriteOffice writes payload to target. An empty target is the
// open file, and that path also reloads the preview. A staged target is the
// model reply's temp file: the caller publishes it under chatMu.
func (a *App) fileCompanionWriteOffice(path, target string, payload map[string]interface{}) (string, error) {
	if a == nil {
		return "", errors.New("app unavailable")
	}
	grant, canonical, err := a.fileCompanionGrant(path)
	if err != nil {
		return "", err
	}
	ext := strings.ToLower(filepath.Ext(canonical))
	switch ext {
	case ".xlsx", ".pptx":
	default:
		return "", fmt.Errorf("office replace refused for %s", ext)
	}
	if a.fileCompanionExtractTruncated(canonical) {
		return "", errors.New("truncated extract cannot be written")
	}
	dest := canonical
	staged := strings.TrimSpace(target) != ""
	if staged {
		dest = target
	}
	args := map[string]interface{}{
		"file_path": dest,
		"data":      payload,
	}
	var writeErr error
	if ext == ".pptx" {
		_, writeErr = agent.WritePPTXDetailed(args)
	} else {
		_, writeErr = agent.WriteExcelDetailed(args)
	}
	if writeErr != nil {
		logFileCompanion("office replace refused ext=%s", ext)
		return "", writeErr
	}
	if staged {
		return canonical, nil
	}
	logFileCompanion("office replace ext=%s", ext)
	a.emitEvent("file-companion:preview-reload", map[string]string{
		"path": canonical,
		"ext":  ext,
	})
	_, _ = a.FileCompanionOpen(grant.UserPath)
	return canonical, nil
}

// FileCompanionReplaceOffice wholly replaces the open .xlsx or .pptx from a
// JSON payload. The companion window and the model reply both call it outside
// the agent tool loop.
func (a *App) FileCompanionReplaceOffice(path, payloadJSON string) error {
	payloadJSON = strings.TrimSpace(payloadJSON)
	if payloadJSON == "" {
		return errors.New("office payload is empty")
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(payloadJSON), &payload); err != nil {
		return err
	}
	return a.fileCompanionReplaceOffice(path, payload)
}

func (a *App) fileCompanionApplyModelOfficeReply(path, requestID, reply string) (bool, error) {
	ext := strings.ToLower(filepath.Ext(path))
	raw, ok := fileCompanionOfficePayloadJSON(reply, ext)
	if !ok {
		return false, nil
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return false, err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), "companion-*"+ext)
	if err != nil {
		return false, err
	}
	tempName := temp.Name()
	_ = temp.Close()
	_ = os.Remove(tempName)
	canonical, err := a.fileCompanionWriteOffice(path, tempName, payload)
	if err != nil {
		_ = os.Remove(tempName)
		return false, err
	}
	pubErr := a.fileCompanionPublishTurn(requestID, func() error {
		backup, replaceErr := fileCompanionReplaceFile(tempName, canonical)
		if replaceErr != nil {
			return replaceErr
		}
		if backup != "" {
			_ = os.Remove(backup)
		}
		return nil
	})
	if pubErr != nil {
		_ = os.Remove(tempName)
		return false, pubErr
	}
	logFileCompanion("office replace ext=%s", ext)
	a.emitEvent("file-companion:preview-reload", map[string]string{
		"path": canonical,
		"ext":  ext,
	})
	openPath := path
	if grant, _, grantErr := a.fileCompanionGrant(path); grantErr == nil && grant.UserPath != "" {
		openPath = grant.UserPath
	}
	_, _ = a.FileCompanionOpen(openPath)
	return true, nil
}

func fileCompanionOfficePayloadJSON(reply, ext string) (string, bool) {
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext != ".xlsx" && ext != ".pptx" {
		return "", false
	}
	raw := strings.TrimSpace(reply)
	if strings.HasPrefix(raw, "```") {
		if i := strings.Index(raw, "\n"); i >= 0 {
			raw = raw[i+1:]
		}
		raw = strings.TrimSpace(raw)
		raw = strings.TrimSuffix(raw, "```")
		raw = strings.TrimSpace(raw)
	}
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start < 0 || end <= start {
		return "", false
	}
	body := raw[start : end+1]
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return "", false
	}
	switch ext {
	case ".xlsx":
		if _, ok := payload["sheets"]; !ok {
			return "", false
		}
	case ".pptx":
		if _, ok := payload["slides"]; !ok {
			return "", false
		}
	}
	return body, true
}

// fileCompanionExtractTruncated uses the shared injector at
// EffectiveContextTokens. A begin line with truncated=true means the extract's
// token estimate does not fit that budget.
func (a *App) fileCompanionExtractTruncated(path string) bool {
	tokens := 0
	if a != nil {
		tokens = a.GetMaclawLLMConfig().EffectiveContextTokens()
	}
	probe := agent.FilePathPromptPrefix + "\n" + path + "\n"
	block := agent.ExpandUserSelectedFilePathsWithContext(probe, tokens)
	return fileCompanionBeginTruncated(block)
}

// fileCompanionBeginTruncated reads the live begin line. The injection notice
// mentions truncated=true as an instruction even when the document is whole.
func fileCompanionBeginTruncated(block string) bool {
	for _, line := range strings.Split(block, "\n") {
		if strings.Contains(line, agent.AutoExtractBeginMarker) && strings.Contains(line, "truncated=true") {
			return true
		}
	}
	return false
}

func (a *App) fileCompanionHistory(sessionID string) []FileCompanionMessage {
	sessionID = strings.TrimSpace(sessionID)
	if a == nil || sessionID == "" {
		return nil
	}
	userID := "file-companion:" + sessionID
	// Restored bubbles resolve the same figure numbers the live reply did, so a
	// reopened window still shows the drawings the answer was talking about.
	// The lookup stays cheap: opening a tab must not start a PDF parse.
	// Tool-produced figures ride along: they sit in the turn registry, not in
	// the document inventory.
	inventory := append([]companionFigure(nil), a.fileCompanionFiguresBounded(a.fileCompanionSessionPath(sessionID), true)...)
	inventory = append(inventory, a.fileCompanionTurnFigures(userID)...)
	restore := func(entries []agent.ConversationEntry) []FileCompanionMessage {
		messages := a.fileCompanionAttachVideoNoteBody(sessionID, a.fileCompanionAttachTeachingResults(sessionID, a.fileCompanionAttachPaperResult(sessionID, fileCompanionDisplayMessages(entries, inventory))))
		return a.fileCompanionAttachGeneratedFiles(sessionID, messages)
	}
	if a.fileCompanionHandler() != nil && a.fileCompanionHandler().memory != nil {
		if entries := a.fileCompanionHandler().memory.Load(userID); len(entries) > 0 {
			return restore(entries)
		}
	}
	side := filepath.Join(a.GetDataDir(), "file-companion", "sessions", sessionID+".json")
	entries, err := agent.LoadSeparateSessionEntries(side, userID)
	if err != nil {
		logFileCompanion("history unreadable session=%s", sessionID)
		return nil
	}
	return restore(entries)
}

// fileCompanionSessionPath is the open file behind one session id. A share
// discussion session is not an open tab, so it resolves through its own map.
func (a *App) fileCompanionSessionPath(sessionID string) string {
	if a == nil {
		return ""
	}
	st := a.companionRuntime()
	st.mu.Lock()
	defer st.mu.Unlock()
	for canonical := range st.grants {
		if fileCompanionSessionID(canonical) == sessionID {
			return canonical
		}
	}
	if canonical := st.discussionPaths[sessionID]; canonical != "" {
		if _, ok := st.grants[canonical]; ok {
			return canonical
		}
	}
	return ""
}

func fileCompanionDisplayMessages(entries []agent.ConversationEntry, figures []companionFigure) []FileCompanionMessage {
	if len(entries) == 0 {
		return nil
	}
	out := make([]FileCompanionMessage, 0, len(entries))
	asked := ""
	pendingPlan := ""
	for _, entry := range entries {
		role := strings.ToLower(strings.TrimSpace(entry.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		raw := strings.TrimSpace(fileCompanionEntryText(entry.Content))
		kind := ""
		if role == "user" {
			kind = fileCompanionResultKindFromUserText(raw)
		}
		paper := kind == "paper"
		text := raw
		if role == "user" {
			if pendingPlan != "" {
				out = append(out, FileCompanionMessage{Role: "assistant", Reasoning: pendingPlan})
				pendingPlan = ""
			}
			text = fileCompanionVisibleUserText(text)
			if !paper && kind == "" {
				asked = text
			}
			if text == "" {
				continue
			}
			out = append(out, FileCompanionMessage{Role: role, Text: text, Paper: paper, ResultKind: kind})
			continue
		}
		reasoning := strings.TrimSpace(entry.ReasoningContent)
		// The plan is copied into content when that field was empty. That row
		// is not an answer. A different sentence written beside the call stays
		// its own bubble, and the plan still waits for the closing answer.
		if fileCompanionPlanningOnly(entry) {
			pendingPlan = fileCompanionJoinReasoning(pendingPlan, fileCompanionPlanningText(entry))
			continue
		}
		if text == "" && reasoning == "" {
			continue
		}
		if !fileCompanionEntryHasToolCall(entry) {
			reasoning = fileCompanionJoinReasoning(pendingPlan, reasoning)
			pendingPlan = ""
		}
		out = append(out, FileCompanionMessage{
			Role:      role,
			Text:      text,
			Reasoning: reasoning,
			Paper:     false,
			Figures:   fileCompanionFiguresForReply(figures, asked, text),
		})
	}
	if pendingPlan != "" {
		out = append(out, FileCompanionMessage{Role: "assistant", Reasoning: pendingPlan})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func fileCompanionPlanningOnly(entry agent.ConversationEntry) bool {
	if !fileCompanionEntryHasToolCall(entry) {
		return false
	}
	content := strings.TrimSpace(fileCompanionEntryText(entry.Content))
	return content == "" || content == strings.TrimSpace(entry.ReasoningContent)
}

func fileCompanionEntryHasToolCall(entry agent.ConversationEntry) bool {
	if strings.EqualFold(strings.TrimSpace(entry.FinishReason), "tool_calls") {
		return true
	}
	if entry.ToolCalls == nil {
		return false
	}
	value := reflect.ValueOf(entry.ToolCalls)
	switch value.Kind() {
	case reflect.Slice, reflect.Array:
		return value.Len() > 0
	default:
		return false
	}
}

func fileCompanionPlanningText(entry agent.ConversationEntry) string {
	return fileCompanionJoinReasoning(entry.ReasoningContent, fileCompanionEntryText(entry.Content))
}

func fileCompanionJoinReasoning(prior, next string) string {
	prior = strings.TrimSpace(prior)
	next = strings.TrimSpace(next)
	if prior == "" {
		return next
	}
	if next == "" || prior == next || strings.Contains(prior, next) {
		return prior
	}
	if strings.Contains(next, prior) {
		return next
	}
	return prior + "\n\n" + next
}

func fileCompanionVisibleUserText(text string) string {
	text = fileCompanionStripNoteExcerptText(text)
	if idx := strings.Index(text, "\n\n选中的原文："); idx >= 0 {
		text = text[:idx]
	}
	marker := "\n\n" + agent.FilePathPromptPrefix
	if idx := strings.Index(text, marker); idx >= 0 {
		text = text[:idx]
	}
	if idx := strings.Index(text, fileCompanionPaperMarker); idx >= 0 {
		text = text[:idx]
	}
	if idx := strings.Index(text, fileCompanionVideoNoteMarker); idx >= 0 {
		text = text[:idx]
	}
	return strings.TrimSpace(text)
}

func fileCompanionEntryText(content interface{}) string {
	switch v := content.(type) {
	case string:
		return v
	case []interface{}:
		// A vision turn stores the question as multimodal blocks: one text
		// block plus one block per attached drawing. Only the text blocks are
		// displayable — marshalling the whole shape would print base64 into
		// the bubble and hide the markers the visible-text cut looks for.
		var parts []string
		for _, block := range v {
			bm, ok := block.(map[string]interface{})
			if !ok {
				continue
			}
			kind, _ := bm["type"].(string)
			if !normalizeIMContentBlockKind(kind).IsText() {
				continue
			}
			if text, ok := bm["text"].(string); ok && strings.TrimSpace(text) != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n\n")
	case nil:
		return ""
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		return string(raw)
	}
}

// FileCompanionImportKnowledge imports the open file into the desktop
// knowledge base as the personal desktop user. The local original stays.
func (a *App) FileCompanionImportKnowledge(path string) (knowledge.DirectoryImportResult, error) {
	if _, _, err := a.fileCompanionGrant(path); err != nil {
		return knowledge.DirectoryImportResult{}, err
	}
	return a.KnowledgeImportFiles(context.Background(), knowledge.DirectoryImportRequest{
		OwnerID:   desktopUserID,
		SaveScope: knowledge.SaveScopePersonal,
	}, []string{path})
}

// FileCompanionUploadCloud uploads the open file through the existing cloud
// drive (mobile document library). The local original stays.
func (a *App) FileCompanionUploadCloud(path string) (*MobileDocumentDraftSummary, error) {
	if _, _, err := a.fileCompanionGrant(path); err != nil {
		return nil, err
	}
	return a.ImportMobileDocumentFromPath(context.Background(), path)
}

// ChooseFileCompanionFiles opens the system file dialog and returns the
// selected paths. The caller decides whether to open them in an existing
// companion window or reveal a new one.
// Only files that exist are returned. A missing path or a directory is not a document.
func (a *App) ChooseFileCompanionFiles() ([]string, error) {
	if a == nil {
		return nil, errors.New("app unavailable")
	}
	var files []string
	var err error
	if a.processHooks.chooseFiles != nil {
		files, err = a.processHooks.chooseFiles()
	} else {
		if a.ctx == nil {
			return nil, errors.New("app unavailable")
		}
		files, err = wailsruntime.OpenMultipleFilesDialog(a.ctx, wailsruntime.OpenDialogOptions{
			Title: "用伴读打开",
		})
	}
	if err != nil {
		return nil, err
	}
	cleaned := fileCompanionExistingFiles(files)
	if len(cleaned) == 0 {
		return nil, nil
	}
	return cleaned, nil
}
