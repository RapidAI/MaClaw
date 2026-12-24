package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	transporthttp "github.com/RapidAI/CodeClaw/MaClawSrv/transport/http"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/botlog"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"io"
	"log"
	"net/http"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"
)

func (s *HTTPServer) handleListInstances(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.ListInstances(r.Context(), p)
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	page, err := parsePageQuery(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	items, meta := paginateInstances(sanitizeInstancesForAPI(s.svc.DataRoot(), out), page)
	writeJSON(w, http.StatusOK, listResponse(items, meta))
}

func (s *HTTPServer) handleCreateInstance(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	var in agentservice.CreateInstanceInput
	if !decodeJSON(w, r, &in) {
		return
	}
	out, err := s.svc.CreateInstance(r.Context(), p, in)
	if err != nil {
		if errors.Is(err, agentservice.ErrInvalidConfig) {
			validation, vErr := s.svc.ValidateUserConfig(r.Context(), p)
			if vErr == nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error()), "config_validation": sanitizeConfigValidationPtrForAPI(s.svc.DataRoot(), validation)})
				return
			}
		}
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusCreated, sanitizeInstanceForAPI(s.svc.DataRoot(), out))
}

func (s *HTTPServer) handleGetInstance(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.GetInstance(r.Context(), p, r.PathValue("instanceId"))
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, sanitizeInstanceForAPI(s.svc.DataRoot(), out))
}

func (s *HTTPServer) handleUpdateInstance(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	var in agentservice.UpdateInstanceInput
	if !decodeJSON(w, r, &in) {
		return
	}
	out, err := s.svc.UpdateInstance(r.Context(), p, r.PathValue("instanceId"), in)
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, sanitizeInstanceForAPI(s.svc.DataRoot(), out))
}

func (s *HTTPServer) handleDeleteInstance(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if err := s.svc.DeleteInstance(r.Context(), p, r.PathValue("instanceId")); err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	releaseDesktopPerson(r.PathValue("instanceId"))
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *HTTPServer) handleGetInstanceCapabilities(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.GetInstanceCapabilities(r.Context(), p, r.PathValue("instanceId"))
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, sanitizeAgentCapabilitiesForAPI(s.svc.DataRoot(), out))
}

func (s *HTTPServer) handleGetInstanceRuntimeCapabilities(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.DescribeRuntimeCapabilities(r.Context(), p, r.PathValue("instanceId"))
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *HTTPServer) handleStopInstance(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.StopInstance(r.Context(), p, r.PathValue("instanceId"))
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, sanitizeInstanceForAPI(s.svc.DataRoot(), out))
}

func (s *HTTPServer) handleResumeInstance(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.ResumeInstance(r.Context(), p, r.PathValue("instanceId"))
	if err != nil {
		if errors.Is(err, agentservice.ErrInvalidConfig) && out != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": redactSupportBundleText(s.svc.DataRoot(), err.Error()), "instance": sanitizeInstanceForAPI(s.svc.DataRoot(), out), "config_validation": sanitizeConfigValidationForAPI(s.svc.DataRoot(), out.ConfigValidation)})
			return
		}
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, sanitizeInstanceForAPI(s.svc.DataRoot(), out))
}

func (s *HTTPServer) handleRefreshInstanceReadiness(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.RefreshInstanceReadiness(r.Context(), p, r.PathValue("instanceId"))
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, sanitizeInstanceForAPI(s.svc.DataRoot(), out))
}

func (s *HTTPServer) handleGetInstanceSummary(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.GetInstanceSummary(r.Context(), p, r.PathValue("instanceId"))
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, sanitizeInstanceSummaryForAPI(s.svc.DataRoot(), out))
}

func (s *HTTPServer) handleGetInstanceBootstrap(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.GetInstanceBootstrap(r.Context(), p, r.PathValue("instanceId"))
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, sanitizeInstanceBootstrapForAPI(s.svc.DataRoot(), out))
}

// instanceMessageTarget loads the instance for a message send. A missing or
// not-ready instance returns the error PostMessage would, before any caller
// opens the desktop. That open counts as a run, and the matching stop on the
// way out races the next send of the same command.
func instanceMessageTarget(ctx context.Context, svc *agentservice.Service, p agentservice.Principal, instanceID string) (string, map[string]string, error) {
	instanceID = strings.TrimSpace(instanceID)
	if svc == nil {
		return instanceID, nil, nil
	}
	inst, err := svc.GetInstance(ctx, p, instanceID)
	if err != nil || inst == nil {
		return instanceID, nil, err
	}
	if id := strings.TrimSpace(inst.ID); id != "" {
		instanceID = id
	}
	if inst.Ready {
		return instanceID, inst.Metadata, nil
	}
	return instanceID, inst.Metadata, fmt.Errorf("instance is not ready: %s", inst.ReadyReason)
}

func (s *HTTPServer) messageTarget(r *http.Request, p agentservice.Principal) (string, map[string]string, error) {
	if r == nil {
		return "", nil, nil
	}
	svc := (*agentservice.Service)(nil)
	if s != nil {
		svc = s.svc
	}
	return instanceMessageTarget(r.Context(), svc, p, r.PathValue("instanceId"))
}

func (s *HTTPServer) handleSendMessage(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	var in agentservice.SendMessageInput
	if !decodeJSON(w, r, &in) {
		return
	}
	botID := strings.TrimSpace(in.ClientSessionKey)
	// A thread of a bot ("bot#t-…" for a parallel run, "bot#xdel-…") logs
	// under the bot itself.
	if i := strings.Index(botID, "#"); i > 0 {
		botID = botID[:i]
	}
	phase := ""
	if in.Metadata != nil {
		phase = strings.TrimSpace(in.Metadata["bot_phase"])
		if botID == "" {
			botID = strings.TrimSpace(in.Metadata["bot_id"])
		}
	}
	started := time.Now()
	status := http.StatusOK
	var callErr error
	var detail []string
	if botID != "" {
		botlog.Write(botID, "srv.http_begin", nil,
			"instance", r.PathValue("instanceId"),
			"phase", phase,
			"content_len", strconv.Itoa(len(in.Content)),
		)
		defer func() {
			fields := []string{
				"instance", r.PathValue("instanceId"),
				"phase", phase,
				"http_status", strconv.Itoa(status),
				"dur_ms", strconv.FormatInt(time.Since(started).Milliseconds(), 10),
			}
			fields = append(fields, detail...)
			botlog.Write(botID, "srv.http_end", callErr, fields...)
		}()
	}
	if key := strings.TrimSpace(r.Header.Get("Idempotency-Key")); key != "" {
		if in.ClientMessageID != "" && strings.TrimSpace(in.ClientMessageID) != key {
			status = http.StatusBadRequest
			callErr = errors.New("Idempotency-Key does not match client_message_id")
			writeJSON(w, status, map[string]string{"error": callErr.Error()})
			return
		}
		in.ClientMessageID = key
	}
	if isReservedCodingRuntimeMetadata(in.Metadata) || isReservedCodingRuntimeMetadata(in.SessionMetadata) {
		status = http.StatusBadRequest
		callErr = errors.New("coding runtime metadata must be created by an explicit workflow runtime endpoint")
		writeJSON(w, status, map[string]string{"error": callErr.Error()})
		return
	}
	wantsAsync, asyncErr := transporthttp.WantsAsyncResponse(r)
	if asyncErr != nil {
		status = http.StatusBadRequest
		callErr = asyncErr
		writeJSON(w, status, map[string]string{"error": asyncErr.Error()})
		return
	}
	instanceID, metadata, notReady := s.messageTarget(r, p)
	if notReady != nil {
		callErr = notReady
		status = errorStatusCode(notReady)
		if strings.Contains(notReady.Error(), "instance is not ready:") {
			detail = []string{"ready", "no"}
		}
		writeRedactedError(w, callErr, s.svc.DataRoot())
		return
	}
	desktopUserID, desktopTenantID := rememberDesktopOwner(instanceID, metadata, p.UserID, p.TenantID)
	noDesktop := desktopPostHasNoDesktop(in.Metadata, metadata)
	desktopCapturePayVaultSecretFromMeta(agentruntime.Scope{TenantID: desktopTenantID, UserID: desktopUserID, InstanceID: instanceID}, in.Metadata)
	if botID != "" {
		desktopNoteBotInstance(instanceID, botID)
		desktopNoteRepoTenant(botID, desktopTenantID)
		in.Content = desktopPrepareUserTurn(botID, in.Content, in.Metadata)
	}
	shotID := strings.TrimSpace(r.PathValue("instanceId"))
	if wantsAsync {
		// Occupy, the screenshot, and the handoff live on the detached run.
		// Returning 202 from this request must not release the desktop.
		ownsRun := false
		in.ExecutionOwner = &ownsRun
		in.PrepareExecution, in.FinishExecution = desktopAsyncHooks(s.svc, desktopTenantID, desktopUserID, shotID, botID, &ownsRun, noDesktop, in.Content)
		sess, run, err := s.svc.SendMessageAsync(r.Context(), p, r.PathValue("instanceId"), in)
		if err != nil {
			callErr = err
			if run != nil {
				status = http.StatusAccepted
				detail = []string{"run", run.ID, "run_status", string(run.Status), "async", "true"}
				writeJSON(w, status, map[string]any{
					"async":      true,
					"session":    sess,
					"run":        sanitizeRunPtrForAPI(s.svc.DataRoot(), run),
					"status_url": fmt.Sprintf("/api/v1/instances/%s/runs/%s", r.PathValue("instanceId"), run.ID),
					"error":      redactSupportBundleText(s.svc.DataRoot(), err.Error()),
				})
				return
			}
			status = http.StatusBadGateway
			writeRedactedError(w, err, s.svc.DataRoot())
			return
		}
		status = http.StatusAccepted
		detail = []string{"run", run.ID, "run_status", string(run.Status), "async", "true"}
		statusURL := fmt.Sprintf("/api/v1/instances/%s/runs/%s", r.PathValue("instanceId"), run.ID)
		w.Header().Set("Preference-Applied", "respond-async")
		w.Header().Set("Location", statusURL)
		writeJSON(w, status, map[string]any{
			"async":      true,
			"session":    sess,
			"run":        sanitizeRunPtrForAPI(s.svc.DataRoot(), run),
			"status_url": statusURL,
		})
		return
	}
	releaseDesktop := occupyUserDesktop(r.Context(), desktopTenantID, desktopUserID, shotID)
	defer releaseDesktop()
	allowMessageResponseWrite(w)
	shotCtx, shot := withDesktopShotSlot(r.Context())
	desktopArmInboundTurn(shotCtx, shot, in.Content, agentruntime.Scope{TenantID: desktopTenantID, UserID: desktopUserID, InstanceID: shotID}, !noDesktop)
	sess, run, msg, err := s.svc.SendMessage(shotCtx, p, shotID, in)
	imageCount := 0
	fileCount := 0
	if err == nil && msg != nil && run != nil && !noDesktop {
		// Hub bot messages arrive here: a turn that delegated replies with
		// one sentence naming who has the task (desktop_delegate_reply.go).
		msg.Content = desktopReplyAfterDelegation(shotID, run.ID, run.SessionID, msg.Content)
	}
	if err == nil && !noDesktop {
		imageCount = attachDesktopShot(msg, shot)
		fileCount = attachDesktopFile(msg, shot)
		if msg != nil {
			msg.Content = correctDesktopAttachClaimWithSlot(msg.Content, len(msg.Attachments), shot)
		}
	} else if err == nil && msg != nil {
		// PDF creation is independent of the desktop, but its file still
		// travels through this turn's reply attachment slot.
		fileCount = attachDesktopFile(msg, shot)
		msg.Content = replaceLeakedMonologue(msg.Content)
		msg.Content = correctNoDesktopAttachClaim(msg.Content, len(msg.Attachments))
	}
	handoff, attention := takeDesktopTurn(desktopTenantID, desktopUserID, shotID, desktopRunID(run))
	// A reply that hands the desktop to a person carries the wall itself:
	// the phone renders the screenshot with a takeover button instead of an
	// answer field, so the picture must be on this message.
	if err == nil && msg != nil && run != nil && attention != "" && !noDesktop {
		imageCount += desktopAttachHandoffShot(msg, run.ID)
	}
	if err != nil {
		callErr = err
		textLen := 0
		if msg != nil {
			textLen = len(msg.Content)
		}
		if run != nil {
			status = http.StatusBadGateway
			if run.Status == agentservice.RunStatusCancelled {
				status = http.StatusConflict
			}
			detail = []string{"run", run.ID, "run_status", string(run.Status), "text_len", strconv.Itoa(textLen), "images", strconv.Itoa(imageCount), "files", strconv.Itoa(fileCount), "handoff", strconv.FormatBool(handoff), "attention", attention}
			writeJSON(w, status, map[string]any{"session": sess, "run": sanitizeRunPtrForAPI(s.svc.DataRoot(), run), "message": msg, "error": redactSupportBundleText(s.svc.DataRoot(), err.Error()), "desktop_handoff": handoff, "attention_reason": attention})
			return
		}
		status = http.StatusBadGateway
		detail = []string{"handoff", strconv.FormatBool(handoff), "attention", attention}
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	textLen := 0
	if msg != nil {
		textLen = len(msg.Content)
	}
	runID := ""
	runStatus := ""
	if run != nil {
		runID = run.ID
		runStatus = string(run.Status)
	}
	detail = []string{"run", runID, "run_status", runStatus, "text_len", strconv.Itoa(textLen), "images", strconv.Itoa(imageCount), "files", strconv.Itoa(fileCount), "handoff", strconv.FormatBool(handoff), "attention", attention}
	writeJSON(w, http.StatusOK, map[string]any{"session": sess, "run": sanitizeRunPtrForAPI(s.svc.DataRoot(), run), "message": msg, "desktop_handoff": handoff, "attention_reason": attention})
}

func (s *HTTPServer) handleListSessions(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	includeArchived, err := parseOptionalBoolQuery(r, "include_archived")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	out, err := s.svc.ListSessions(r.Context(), p, r.PathValue("instanceId"), agentservice.ListSessionsInput{
		IncludeArchived: includeArchived != nil && *includeArchived,
	})
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	page, err := parsePageQuery(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	items, meta := paginateSessions(out, page)
	writeJSON(w, http.StatusOK, listResponse(items, meta))
}

func (s *HTTPServer) handleCreateSession(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	var in agentservice.CreateSessionInput
	if !decodeJSON(w, r, &in) {
		return
	}
	out, err := s.svc.CreateSession(r.Context(), p, r.PathValue("instanceId"), in)
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *HTTPServer) handleGetSession(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.GetSession(r.Context(), p, r.PathValue("instanceId"), r.PathValue("sessionId"))
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *HTTPServer) handleUpdateSession(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	var in agentservice.UpdateSessionInput
	if !decodeJSON(w, r, &in) {
		return
	}
	out, err := s.svc.UpdateSession(r.Context(), p, r.PathValue("instanceId"), r.PathValue("sessionId"), in)
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *HTTPServer) handleDeleteSession(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	if err := s.svc.DeleteSession(r.Context(), p, r.PathValue("instanceId"), r.PathValue("sessionId")); err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *HTTPServer) handleArchiveSession(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.ArchiveSession(r.Context(), p, r.PathValue("instanceId"), r.PathValue("sessionId"))
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *HTTPServer) handleRestoreSession(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.RestoreSession(r.Context(), p, r.PathValue("instanceId"), r.PathValue("sessionId"))
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *HTTPServer) handleListMessages(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	since, err := parseOptionalTimeQuery(r, "since")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	until, err := parseOptionalTimeQuery(r, "until")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	role, ok := parseMessageRole(r.URL.Query().Get("role"))
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid role"})
		return
	}
	out, err := s.svc.ListMessages(r.Context(), p, r.PathValue("instanceId"), r.PathValue("sessionId"), agentservice.ListMessagesInput{
		Role:  role,
		Since: since,
		Until: until,
	})
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	page, err := parsePageQuery(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	items, meta := paginateMessages(out, page)
	writeJSON(w, http.StatusOK, listResponse(items, meta))
}

func (s *HTTPServer) handlePostMessage(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	var in agentservice.PostMessageInput
	if !decodeJSON(w, r, &in) {
		return
	}
	// Both inputs name this field client_message_id at the same JSON position.
	// Checking only metadata here used to let a top-level body value pass the
	// header comparison without being seen: header B against body top-level A
	// matched nothing, and B overwrote A. Compare the resolved value, which
	// Service folds from the same two spellings.
	if key := strings.TrimSpace(r.Header.Get("Idempotency-Key")); key != "" {
		if declared := strings.TrimSpace(in.ClientMessageID); declared != "" && declared != key {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Idempotency-Key does not match client_message_id"})
			return
		}
		in.ClientMessageID = key
	}
	if isReservedCodingRuntimeMetadata(in.Metadata) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "coding runtime metadata must be created by an explicit workflow runtime endpoint"})
		return
	}
	wantsAsync, asyncErr := transporthttp.WantsAsyncResponse(r)
	if asyncErr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": asyncErr.Error()})
		return
	}
	instanceID, metadata, notReady := s.messageTarget(r, p)
	if notReady != nil {
		writeRedactedError(w, notReady, s.svc.DataRoot())
		return
	}
	desktopUserID, desktopTenantID := rememberDesktopOwner(instanceID, metadata, p.UserID, p.TenantID)
	noDesktop := desktopPostHasNoDesktop(in.Metadata, metadata)
	shotID := strings.TrimSpace(r.PathValue("instanceId"))
	desktopCapturePayVaultSecretFromMeta(agentruntime.Scope{TenantID: desktopTenantID, UserID: desktopUserID, InstanceID: shotID}, in.Metadata)
	botID := ""
	if in.Metadata != nil {
		botID = strings.TrimSpace(in.Metadata["bot_id"])
	}
	if botID != "" {
		desktopNoteBotInstance(instanceID, botID)
		desktopNoteRepoTenant(botID, desktopTenantID)
		in.Content = desktopPrepareUserTurn(botID, in.Content, in.Metadata)
	}
	if wantsAsync {
		ownsRun := false
		in.ExecutionOwner = &ownsRun
		in.PrepareExecution, in.FinishExecution = desktopAsyncHooks(s.svc, desktopTenantID, desktopUserID, shotID, botID, &ownsRun, noDesktop, in.Content)
		run, err := s.svc.PostMessageAsync(r.Context(), p, r.PathValue("instanceId"), r.PathValue("sessionId"), in)
		if err != nil {
			writeRedactedError(w, err, s.svc.DataRoot())
			return
		}
		statusURL := fmt.Sprintf("/api/v1/instances/%s/runs/%s", r.PathValue("instanceId"), run.ID)
		w.Header().Set("Preference-Applied", "respond-async")
		w.Header().Set("Location", statusURL)
		writeJSON(w, http.StatusAccepted, map[string]any{
			"async":      true,
			"run":        sanitizeRunPtrForAPI(s.svc.DataRoot(), run),
			"status_url": statusURL,
		})
		return
	}
	releaseDesktop := occupyUserDesktop(r.Context(), desktopTenantID, desktopUserID, shotID)
	defer releaseDesktop()
	allowMessageResponseWrite(w)
	shotCtx, shot := withDesktopShotSlot(r.Context())
	desktopArmInboundTurn(shotCtx, shot, in.Content, agentruntime.Scope{TenantID: desktopTenantID, UserID: desktopUserID, InstanceID: shotID}, !noDesktop)
	run, msg, err := s.svc.PostMessage(shotCtx, p, shotID, r.PathValue("sessionId"), in)
	if err == nil && !noDesktop {
		dropUnaskedDesktopShot(shot, in.Content, msg)
		if msg != nil && run != nil {
			msg.Content = desktopReplyAfterDelegation(shotID, run.ID, run.SessionID, msg.Content)
		}
		images, files := publishDesktopReplyIn(shotCtx, agentruntime.Scope{TenantID: desktopTenantID, UserID: desktopUserID, InstanceID: shotID, RunID: run.ID}, msg, shot)
		desktopPictureNote(shot, msg, images, files)
	} else if err == nil && msg != nil {
		attachDesktopFile(msg, shot)
		msg.Content = replaceLeakedMonologue(msg.Content)
		msg.Content = correctNoDesktopAttachClaim(msg.Content, len(msg.Attachments))
	} else if msg != nil && !noDesktop {
		msg.Content = correctDesktopPathClaim(msg.Content, desktopSavedPath(shot))
	}
	handoff, attention := takeDesktopTurn(desktopTenantID, desktopUserID, shotID, desktopRunID(run))
	// Same person-handoff picture as the SendMessage path above: the phone
	// shows the wall with a takeover button, not an answer field.
	if err == nil && msg != nil && run != nil && attention != "" && !noDesktop {
		desktopAttachHandoffShot(msg, run.ID)
	}
	if err != nil {
		if run != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"run": sanitizeRunPtrForAPI(s.svc.DataRoot(), run), "error": redactSupportBundleText(s.svc.DataRoot(), err.Error()), "desktop_handoff": handoff, "attention_reason": attention})
			return
		}
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": sanitizeRunPtrForAPI(s.svc.DataRoot(), run), "message": msg, "desktop_handoff": handoff, "attention_reason": attention})
}

func (s *HTTPServer) handleGetRun(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.GetRun(r.Context(), p, r.PathValue("instanceId"), r.PathValue("runId"))
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, desktopRunAPIBody(s.svc.DataRoot(), out, desktopStoredTerminalMessage(r.Context(), s.svc, p, out)))
}

// desktopAsyncHooks hold the desktop for the detached run. The HTTP handler
// returns as soon as the run exists. Finish stores the screenshot and the
// handoff so a later read of the run can deliver them.
// desktopReceiptHold runs at the start of finish, after the run is already
// terminal, so a test can observe that the pre-receipt row is not readable
// as final. desktopReceiptSkipFinish drops the receipt, as a crash would.
var (
	desktopReceiptHold       func()
	desktopReceiptSkipFinish bool
)

// persistDesktopReceipt writes the message and the run together. Tests
// replace it to prove a failed write is not published as a final reply.
var persistDesktopReceipt = func(svc *agentservice.Service, run *agentservice.Run, msg *agentservice.Message) error {
	if svc == nil || run == nil || msg == nil {
		return nil
	}
	return svc.PersistRunReceipt(run, msg)
}

func desktopAsyncHooks(svc *agentservice.Service, tenantID, userID, instanceID, botID string, owns *bool, noDesktop bool, request ...string) (
	func(context.Context) context.Context,
	func(context.Context, *agentservice.Run, *agentservice.Message, error),
) {
	var release func()
	var occupyOwned *bool
	var shot *desktopShotSlot
	prepare := func(ctx context.Context) context.Context {
		if noDesktop {
			release, occupyOwned = func() {}, nil
		} else {
			release, occupyOwned = occupyUserDesktopRun(ctx, tenantID, userID, instanceID)
		}
		next, slot := withDesktopShotSlot(ctx)
		shot = slot
		text := ""
		if len(request) > 0 {
			text = request[0]
		}
		desktopArmInboundTurn(next, slot, text, agentruntime.Scope{TenantID: tenantID, UserID: userID, InstanceID: instanceID}, !noDesktop)
		botlog.Write(botID, "srv.desktop_prepare", nil, "instance", instanceID)
		return next
	}
	finish := func(_ context.Context, run *agentservice.Run, msg *agentservice.Message, err error) {
		if run != nil {
			defer agentservice.ClearRunReceiptInFlight(run.ID)
		}
		owner := owns == nil || *owns
		if occupyOwned != nil {
			*occupyOwned = owner
		}
		defer func() {
			if release != nil {
				release()
			}
		}()
		// A repeated Idempotency-Key still occupies, then returns the run
		// that is already executing. Release that extra count here. Taking
		// the handoff or storing a result would publish the other run early.
		if !owner {
			runID := ""
			runStatus := ""
			if run != nil {
				runID = run.ID
				runStatus = string(run.Status)
			}
			botlog.Write(botID, "srv.desktop_finish", err,
				"instance", instanceID,
				"run", runID,
				"status", runStatus,
				"replay", "yes",
			)
			return
		}
		images := 0
		files := 0
		if err == nil && !noDesktop {
			if len(request) > 0 {
				dropUnaskedDesktopShot(shot, request[0], msg)
			}
			runID := ""
			if run != nil {
				runID = run.ID
			}
			images, files = publishDesktopReplyIn(context.Background(), agentruntime.Scope{TenantID: tenantID, UserID: userID, InstanceID: instanceID, RunID: runID}, msg, shot)
			desktopPictureNote(shot, msg, images, files)
		} else if err == nil && msg != nil {
			files = attachDesktopFile(msg, shot)
			msg.Content = replaceLeakedMonologue(msg.Content)
			msg.Content = correctNoDesktopAttachClaim(msg.Content, len(msg.Attachments))
		} else if msg != nil && !noDesktop {
			msg.Content = correctDesktopPathClaim(msg.Content, desktopSavedPath(shot))
		}
		if err == nil && msg != nil && run != nil && !noDesktop {
			desktopSnapshotPosts(run.ID)
			msg.Content = desktopReplyAfterDelegation(instanceID, run.ID, run.SessionID, msg.Content)
			msg.Content = desktopReplyWithLink(run.ID, msg.Content)
			if msg.Metadata == nil && strings.Contains(msg.Content, desktopUnconfirmedReply) {
				msg.Metadata = map[string]string{}
			}
			desktopDropAskAfterPost(msg.Content, msg.Metadata)
		}
		if err == nil && msg != nil && !noDesktop {
			noteDesktopReplyHandoff(tenantID, userID, instanceID, msg.Content, desktopRunID(run))
		}
		if desktopReceiptHold != nil {
			desktopReceiptHold()
		}
		if desktopReceiptSkipFinish {
			return
		}
		handoff, attention := takeDesktopTurn(tenantID, userID, instanceID, desktopRunID(run))
		// A reply that hands the desktop to a person carries the wall itself:
		// the phone renders the screenshot with a takeover button instead of
		// an answer field, so the picture must be on the stored receipt.
		if err == nil && msg != nil && run != nil && attention != "" && !noDesktop {
			desktopAttachHandoffShot(msg, run.ID)
		}
		// A failed run keeps one result: the receipt revises the message
		// the service already stored for it, so the person reads one message
		// instead of the agent's stop sentence and the receipt side by side.
		if err != nil && msg == nil && run != nil {
			msg = desktopFailedRunMessage(svc, tenantID, userID, run)
		}
		// Exactly one result per task, on success and on failure.
		msg = desktopEnsureReceipt(agentruntime.Scope{TenantID: tenantID, UserID: userID, InstanceID: instanceID}, run, msg, err, handoff, noDesktop)
		// A person-blocker escalation raises its takeover WHILE the receipt
		// is being composed, so the drain above had already run. Take the
		// flags this run raised now: they belong to this run and must not
		// stay behind for the next one, and the reply that carries the
		// takeover needs the wall's picture on it.
		if escalated, escalatedAttention := takeDesktopTurn(tenantID, userID, instanceID, desktopRunID(run)); escalatedAttention != "" {
			handoff = handoff || escalated
			attention = escalatedAttention
			if msg != nil && run != nil && !noDesktop {
				desktopAttachHandoffShot(msg, run.ID)
			}
		}
		// A reply that repeats, word for word, the message the person read
		// just before says nothing new the second time.
		if msg != nil && run != nil {
			desktopTurnSettleSilenceRepeat(context.Background(), svc, agentruntime.Scope{TenantID: tenantID, UserID: userID, InstanceID: instanceID}, run, msg)
		}
		if perr := persistDesktopReceipt(svc, run, msg); perr != nil {
			log.Printf("[desktop-receipt] run persist failed: %v", perr)
			storeDesktopTurnFailure(run, perr)
			return
		}
		// The receipt is stored, so the files on it reached the person. A
		// delivery is materialized on the reply, and this is the only point
		// where that is true: a run continued after a restart delivers the
		// same file again unless the earlier reply really went out.
		noteDesktopPublishedDeliveries(run, msg)
		storeDesktopTurnResult(run, msg, handoff, attention)
		runID := ""
		runStatus := ""
		if run != nil {
			runID = run.ID
			runStatus = string(run.Status)
		}
		textLen := 0
		if msg != nil {
			textLen = len(msg.Content)
		}
		botlog.Write(botID, "srv.desktop_finish", err,
			"instance", instanceID,
			"run", runID,
			"status", runStatus,
			"text_len", strconv.Itoa(textLen),
			"images", strconv.Itoa(images),
			"files", strconv.Itoa(files),
			"handoff", strconv.FormatBool(handoff),
			"attention", attention,
		)
	}
	return prepare, finish
}

// desktopResumeExecutionHooks is the reply slot for a run continued after a
// process restart. The HTTP handler installs this slot for a normal turn.
// A restart continuation does not come through HTTP, and without the slot
// deliver reports that the turn has no reply that can carry files.
// desktopRunID is the run's id, or empty when there is no run. A takeover
// flag belongs to the run that set it, so the reply that carries the flag is
// looked up by that id.
func desktopRunID(run *agentservice.Run) string {
	if run == nil {
		return ""
	}
	return strings.TrimSpace(run.ID)
}

func desktopResumeExecutionHooks(svc *agentservice.Service, p agentservice.Principal, inst agentservice.Instance, ask string) (
	func(context.Context) context.Context,
	func(context.Context, *agentservice.Run, *agentservice.Message, error),
) {
	user, tenant := rememberDesktopOwner(inst.ID, inst.Metadata, p.UserID, p.TenantID)
	botID := ""
	if inst.Metadata != nil {
		botID = strings.TrimSpace(inst.Metadata[desktopBotMetadataKey])
	}
	return desktopAsyncHooks(svc, tenant, user, inst.ID, botID, nil, strings.TrimSpace(inst.Metadata["hub_bot_desktop"]) == desktop.BotDesktopModeNone, ask)
}

func (s *HTTPServer) handleStreamRunEvents(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
		return
	}
	// This stream lives as long as the run: it polls the event outbox every
	// 300ms and ends when the run leaves the running state. The server write
	// deadline is absolute (120s from the request headers) and writing frames
	// does not move it, so a long run loses its stream in the middle - the
	// same cut the platform runtime SSE hit on 2026-12-10. Extend it with the
	// same budget the synchronous /messages path uses.
	allowMessageResponseWrite(w)
	instanceID := r.PathValue("instanceId")
	runID := r.PathValue("runId")
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	var lastSnapshot *runStreamSnapshot
	sendSnapshot := func(eventType string, snap *runStreamSnapshot) bool {
		if eventType == "snapshot" && reflect.DeepEqual(snap, lastSnapshot) {
			return true
		}
		payload, err := json.Marshal(runStreamEnvelope{Type: eventType, Snapshot: snap})
		if err != nil {
			return false
		}
		if eventType == "snapshot" {
			lastSnapshot = snap
		}
		if _, err := w.Write([]byte("event: " + eventType + "\n")); err != nil {
			return false
		}
		if _, err := w.Write([]byte("data: ")); err != nil {
			return false
		}
		if _, err := w.Write(payload); err != nil {
			return false
		}
		if _, err := w.Write([]byte("\n\n")); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	snapshot, err := s.loadRunStreamSnapshot(r.Context(), p, instanceID, runID)
	if err != nil {
		writeSSEError(w, flusher, err, s.svc.DataRoot())
		return
	}
	if !sendSnapshot("snapshot", snapshot) {
		return
	}
	lastEventSequence := uint64(0)
	if rawLastID := strings.TrimSpace(r.Header.Get("Last-Event-ID")); rawLastID != "" {
		// Numeric ids are accepted for stores that expose sequence ids directly;
		// normal event ids are resolved through the optional durable-store index.
		parsed, opaqueID := transporthttp.ParseLastEventID(rawLastID)
		if opaqueID == "" {
			lastEventSequence = parsed
		} else if resolved, found, resolveErr := s.svc.RunEventSequenceForID(r.Context(), p, runID, opaqueID); resolveErr == nil && found {
			lastEventSequence = resolved
		}
	}
	sendRunEvents := func() bool {
		// Scope was verified by the snapshot load above and is re-verified on
		// every snapshot tick (1s). Avoid the redundant GetRun lookup on each
		// 300ms event poll while keeping the same instance/run filtering on
		// the returned outbox rows.
		events, err := s.svc.ListRunEvents(r.Context(), p, runID, lastEventSequence, 100)
		if err != nil {
			return true // event outbox is optional for legacy/custom stores
		}
		for i := range events {
			if events[i].RunID != "" && events[i].RunID != runID {
				continue
			}
			if events[i].InstanceID != "" && events[i].InstanceID != instanceID {
				continue
			}
			event := sanitizeRunEventForAPI(s.svc.DataRoot(), events[i])
			if event.Sequence > lastEventSequence {
				lastEventSequence = event.Sequence
			}
			payload, marshalErr := json.Marshal(runStreamEnvelope{Type: event.Type, Event: &event})
			if marshalErr != nil {
				continue
			}
			if writeErr := transporthttp.WriteSSEEvent(w, flusher, event.ID, event.Type, payload); writeErr != nil {
				return false
			}
		}
		return true
	}
	eventNotify, stopEventNotify := s.svc.SubscribeRunEvents(p, runID)
	defer stopEventNotify()
	if !sendRunEvents() {
		return
	}
	if snapshot.Run != nil && snapshot.Run.Status != agentservice.RunStatusRunning {
		_ = sendSnapshot("done", snapshot)
		return
	}

	// Wake immediately when this process appends an event (in-process notifier),
	// and keep a 1s fallback tick for events written by another process plus the
	// run snapshot refresh. This replaces the old 300ms outbox poll that queried
	// SQLite even while the run was idle.
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	nextSnapshot := time.Now().Add(time.Second)
	for {
		select {
		case <-r.Context().Done():
			return
		case <-eventNotify:
			if !sendRunEvents() {
				return
			}
		case now := <-ticker.C:
			if !sendRunEvents() {
				return
			}
			if now.Before(nextSnapshot) {
				continue
			}
			snapshot, err := s.loadRunStreamSnapshot(r.Context(), p, instanceID, runID)
			if err != nil {
				writeSSEError(w, flusher, err, s.svc.DataRoot())
				return
			}
			nextSnapshot = time.Now().Add(time.Second)
			if !sendSnapshot("snapshot", snapshot) {
				return
			}
			if snapshot.Run != nil && snapshot.Run.Status != agentservice.RunStatusRunning {
				_ = sendSnapshot("done", snapshot)
				return
			}
		}
	}
}

func (s *HTTPServer) handleListRuns(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	waitingForUser, err := parseOptionalBoolQuery(r, "waiting_for_user")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	status, ok := parseRunStatus(r.URL.Query().Get("status"))
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid status"})
		return
	}
	responseSource, ok := parseRunResponseSource(r.URL.Query().Get("response_source"))
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid response_source"})
		return
	}
	out, err := s.svc.ListRuns(r.Context(), p, r.PathValue("instanceId"), agentservice.ListRunsInput{
		Status:         status,
		SessionID:      strings.TrimSpace(r.URL.Query().Get("session_id")),
		ResponseSource: responseSource,
		WaitingForUser: waitingForUser,
	})
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	page, err := parsePageQuery(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	items, meta := paginateRuns(out, page)
	writeJSON(w, http.StatusOK, listResponse(sanitizeRunsForAPI(s.svc.DataRoot(), items), meta))
}

// handleSupplementRun accepts supplementary input for a run still executing.
// It is addressed by run id and resolves ownership inside the service, so a
// caller cannot aim input at another principal's run.
func (s *HTTPServer) handleSupplementRun(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	// Kill switch (design doc §3.1f). The GUI classifier short-circuits on the
	// same variable, so this only stops a caller that bypassed it; refusing
	// here keeps the server-side door shut while the feature is off.
	if strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SUPPLEMENT")), "off") {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "supplement disabled"})
		return
	}
	var in struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	out, err := s.svc.AppendRunSupplement(r.Context(), p, r.PathValue("instanceId"), r.PathValue("runId"), in.Content)
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handleListRunSupplements reports the supplements recorded for one run, so the
// client can tell which reached the loop and which arrived too late.
func (s *HTTPServer) handleListRunSupplements(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	out, err := s.svc.RunSupplements(r.Context(), p, r.PathValue("instanceId"), r.PathValue("runId"))
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// handleCancelRun stops a run. The reason is optional — a client with
// nothing to say about the stop sends no body at all — and it is what the
// reader gets instead of a bare "run cancelled" (2026-12-07, Bot 2's
// cancelled test run reached nobody). A malformed body does not block the
// stop: the run is stopped without the reason, which is still better than a
// run that keeps going.
func (s *HTTPServer) handleCancelRun(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	reason := ""
	if r.Body != nil {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if trimmed := strings.TrimSpace(string(body)); trimmed != "" {
			var in struct {
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal([]byte(trimmed), &in); err != nil {
				log.Printf("[http] cancel run %s: unreadable reason body: %v", r.PathValue("runId"), err)
			} else {
				reason = strings.TrimSpace(in.Reason)
			}
		}
	}
	out, err := s.svc.CancelRunWithReason(r.Context(), p, r.PathValue("instanceId"), r.PathValue("runId"), reason)
	if err != nil {
		writeRedactedError(w, err, s.svc.DataRoot())
		return
	}
	writeJSON(w, http.StatusOK, sanitizeRunPtrForAPI(s.svc.DataRoot(), out))
}
