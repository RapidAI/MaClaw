package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	coreim "github.com/RapidAI/CodeClaw/corelib/im"
	"github.com/RapidAI/CodeClaw/corelib/tts"
	"github.com/RapidAI/CodeClaw/corelib/weixin"
)

type fakeSrvWeixinGateway struct {
	onStatus     weixin.StatusCallback
	handler      weixin.MessageHandler
	starts       *int
	stops        *int
	startErr     error
	skipStatus   bool
	stopStatus   string
	stopCallback func()
	sent         []weixin.OutgoingText
	sentMedia    []weixin.OutgoingMedia
	tokens       map[string]string
}

func (g *fakeSrvWeixinGateway) Start(context.Context) error {
	if g.starts != nil {
		*g.starts = *g.starts + 1
	}
	if g.onStatus != nil && !g.skipStatus {
		g.onStatus("connected")
	}
	return g.startErr
}

func (g *fakeSrvWeixinGateway) Stop() error {
	if g.stops != nil {
		*g.stops = *g.stops + 1
	}
	if g.stopStatus != "" && g.onStatus != nil {
		g.onStatus(g.stopStatus)
	}
	if g.stopCallback != nil {
		g.stopCallback()
	}
	return nil
}

func (g *fakeSrvWeixinGateway) SendText(_ context.Context, out weixin.OutgoingText) error {
	g.sent = append(g.sent, out)
	return nil
}

func (g *fakeSrvWeixinGateway) SendMedia(_ context.Context, out weixin.OutgoingMedia) error {
	g.sentMedia = append(g.sentMedia, out)
	return nil
}

func (g *fakeSrvWeixinGateway) GetContextToken(uid string) string {
	if g.tokens != nil {
		return g.tokens[uid]
	}
	return "ctx-token"
}

func (g *fakeSrvWeixinGateway) LastActiveUserID() string { return "" }

func (g *fakeSrvWeixinGateway) ContextSessionsByRecency() [][2]string { return nil }

func (g *fakeSrvWeixinGateway) SetStatusCallback(cb weixin.StatusCallback) { g.onStatus = cb }

type fakeSrvASRTranscriber struct {
	text string
	err  error
	seen [][]byte
}

func (f *fakeSrvASRTranscriber) TranscribeWAV(wav []byte) (string, error) {
	f.seen = append(f.seen, append([]byte(nil), wav...))
	if f.err != nil {
		return "", f.err
	}
	return f.text, nil
}

type fakeSrvTTSSynthesizer struct {
	wav      []byte
	err      error
	seen     []string
	unloaded bool
}

func (f *fakeSrvTTSSynthesizer) SynthesizeText(text string) ([]byte, error) {
	f.seen = append(f.seen, text)
	if f.err != nil {
		return nil, f.err
	}
	return append([]byte(nil), f.wav...), nil
}

func (f *fakeSrvTTSSynthesizer) Unload() { f.unloaded = true }

type fakeSrvIMGateway struct {
	onStatus      func(string)
	starts        *int
	stops         *int
	startCallback func()
	startErr      error
	skipStatus    bool
	stopCallback  func()
	sent          []string
	reply         func(string) error
}

func (g *fakeSrvIMGateway) Start(context.Context) error {
	if g.starts != nil {
		*g.starts = *g.starts + 1
	}
	if g.startCallback != nil {
		g.startCallback()
	}
	if g.onStatus != nil && !g.skipStatus {
		g.onStatus("connected")
	}
	return g.startErr
}

func (g *fakeSrvIMGateway) Stop() error {
	if g.stops != nil {
		*g.stops = *g.stops + 1
	}
	if g.onStatus != nil {
		g.onStatus("disconnected")
	}
	if g.stopCallback != nil {
		g.stopCallback()
	}
	return nil
}

func (g *fakeSrvIMGateway) SetStatusCallback(cb func(string)) { g.onStatus = cb }

func testWAVBytes() []byte {
	pcm := []byte{0, 0, 16, 0, 0, 0, 240, 255}
	out := make([]byte, 44+len(pcm))
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+len(pcm)))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1)
	binary.LittleEndian.PutUint16(out[22:24], 1)
	binary.LittleEndian.PutUint32(out[24:28], 16000)
	binary.LittleEndian.PutUint32(out[28:32], 32000)
	binary.LittleEndian.PutUint16(out[32:34], 2)
	binary.LittleEndian.PutUint16(out[34:36], 16)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(len(pcm)))
	copy(out[44:], pcm)
	return out
}

func seedReadyTTSModel(t *testing.T, dataRoot string) {
	t.Helper()
	modelsDir := filepath.Join(dataRoot, "models")
	voicesDir := filepath.Join(modelsDir, "kokoro_voices")
	if err := os.MkdirAll(voicesDir, 0o755); err != nil {
		t.Fatalf("create tts voice dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(modelsDir, "kokoro-v1_0.koro"), []byte("fake-tts-model"), 0o644); err != nil {
		t.Fatalf("write tts model marker: %v", err)
	}
	for _, voiceID := range tts.SupportedTTSVoiceIDs {
		if err := os.WriteFile(filepath.Join(voicesDir, voiceID+".koro"), []byte("fake-voice"), 0o644); err != nil {
			t.Fatalf("write tts voice marker: %v", err)
		}
	}
}

func TestOpenAPIDocumentIsAvailable(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()
	server := NewHTTPServer(svc, "admin-secret", nil)
	defer server.Close()
	req := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("openapi status = %d body = %s", w.Code, w.Body.String())
	}
	var doc struct {
		OpenAPI    string         `json:"openapi"`
		Paths      map[string]any `json:"paths"`
		Components struct {
			SecuritySchemes map[string]any `json:"securitySchemes"`
		} `json:"components"`
	}
	if err := json.NewDecoder(w.Body).Decode(&doc); err != nil {
		t.Fatalf("decode openapi: %v", err)
	}
	if doc.OpenAPI == "" {
		t.Fatalf("missing openapi version: %#v", doc)
	}
	if _, ok := doc.Paths["/api/v1/instances"]; !ok {
		t.Fatalf("expected instance path in openapi doc")
	}
	if _, ok := doc.Paths["/api/v1/knowledge/search"]; !ok {
		t.Fatalf("expected knowledge search path in openapi doc")
	}
	if _, ok := doc.Paths["/api/v1/knowledge/import/url"]; !ok {
		t.Fatalf("expected knowledge single URL import path in openapi doc")
	}
	runEventsPath, ok := doc.Paths["/api/v1/instances/{instanceId}/runs/{runId}/events"].(map[string]any)
	if !ok {
		t.Fatalf("expected run events path in openapi doc")
	}
	runEventsGet, ok := runEventsPath["get"].(map[string]any)
	if !ok {
		t.Fatalf("expected run events GET operation in openapi doc")
	}
	lastEventIDHeader := false
	if params, ok := runEventsGet["parameters"].([]any); ok {
		for _, raw := range params {
			param, _ := raw.(map[string]any)
			if param["name"] == "Last-Event-ID" && param["in"] == "header" {
				lastEventIDHeader = true
				break
			}
		}
	}
	if !lastEventIDHeader {
		t.Fatalf("expected Last-Event-ID header parameter in run events OpenAPI operation: %#v", runEventsGet)
	}
	messagePath, ok := doc.Paths["/api/v1/instances/{instanceId}/sessions/{sessionId}/messages"].(map[string]any)
	if !ok {
		t.Fatalf("expected session message path in openapi doc")
	}
	messagePost, ok := messagePath["post"].(map[string]any)
	if !ok {
		t.Fatalf("expected session message POST operation in openapi doc")
	}
	preferHeader, asyncResponse := false, false
	if params, ok := messagePost["parameters"].([]any); ok {
		for _, raw := range params {
			param, _ := raw.(map[string]any)
			if param["name"] == "Prefer" && param["in"] == "header" {
				preferHeader = true
			}
		}
	}
	if responses, ok := messagePost["responses"].(map[string]any); ok {
		_, asyncResponse = responses["202"]
	}
	if !preferHeader || !asyncResponse {
		t.Fatalf("expected Prefer header and 202 response in message OpenAPI operation: %#v", messagePost)
	}
	for _, path := range []string{"/api/v1/im/weixin/qr/start", "/api/v1/im/weixin/qr/image", "/api/v1/im/weixin/qr/poll", "/api/v1/im/weixin/status", "/api/v1/im/weixin/restart", "/api/v1/im/qqbot/qr/start", "/api/v1/im/qqbot/qr/image", "/api/v1/im/qqbot/qr/poll"} {
		if _, ok := doc.Paths[path]; !ok {
			t.Fatalf("expected WeChat QR binding path %s in openapi doc", path)
		}
	}
	for _, path := range []string{"/api/im-gateway/v1/health", "/api/im-gateway/v1/handshake", "/api/im-gateway/v1/incoming", "/api/im-gateway/v1/outgoing", "/api/im-gateway/v1/ack", "/api/im-gateway/v1/media/upload-url", "/api/im-gateway/v1/media/{mediaId}/upload", "/api/im-gateway/v1/media/{mediaId}"} {
		if _, ok := doc.Paths[path]; !ok {
			t.Fatalf("expected third-party IM gateway path %s in openapi doc", path)
		}
	}
	for path, method := range map[string]string{
		"/api/im-gateway/v1/handshake":        "post",
		"/api/im-gateway/v1/incoming":         "post",
		"/api/im-gateway/v1/outgoing":         "get",
		"/api/im-gateway/v1/ack":              "post",
		"/api/im-gateway/v1/media/upload-url": "post",
	} {
		pathItem, ok := doc.Paths[path].(map[string]any)
		if !ok {
			t.Fatalf("expected third-party gateway path object %s", path)
		}
		operation, ok := pathItem[method].(map[string]any)
		if !ok {
			t.Fatalf("expected third-party gateway operation %s %s", method, path)
		}
		if !openAPIOperationHasSecurity(operation, "bearerAuth") {
			t.Fatalf("expected third-party gateway operation %s %s to require bearerAuth: %#v", method, path, operation["security"])
		}
	}
	for path, method := range map[string]string{
		"/api/im-gateway/v1/health":                 "get",
		"/api/im-gateway/v1/media/{mediaId}/upload": "put",
		"/api/im-gateway/v1/media/{mediaId}":        "get",
	} {
		pathItem, ok := doc.Paths[path].(map[string]any)
		if !ok {
			t.Fatalf("expected third-party gateway path object %s", path)
		}
		operation, ok := pathItem[method].(map[string]any)
		if !ok {
			t.Fatalf("expected third-party gateway operation %s %s", method, path)
		}
		if _, ok := operation["security"]; ok {
			t.Fatalf("third-party gateway operation %s %s should not require bearerAuth: %#v", method, path, operation["security"])
		}
		desc, _ := operation["description"].(string)
		if strings.Contains(path, "media") && !strings.Contains(desc, "mediaToken") {
			t.Fatalf("media operation %s %s should document mediaToken: %q", method, path, desc)
		}
	}
	healthPath, ok := doc.Paths["/api/im-gateway/v1/health"].(map[string]any)
	if !ok {
		t.Fatalf("expected third-party gateway health path object")
	}
	healthGet, ok := healthPath["get"].(map[string]any)
	if !ok {
		t.Fatalf("expected third-party gateway health GET operation")
	}
	if _, ok := healthGet["security"]; ok {
		t.Fatalf("third-party gateway health should stay public, got security=%#v", healthGet["security"])
	}
	knowledgeAccessPath, ok := doc.Paths["/api/v1/knowledge/access"].(map[string]any)
	if !ok {
		t.Fatalf("expected knowledge access path in openapi doc")
	}
	knowledgeAccessGet, ok := knowledgeAccessPath["get"].(map[string]any)
	if !ok {
		t.Fatalf("expected knowledge access GET operation in openapi doc")
	}
	knowledgeAccessDesc, _ := knowledgeAccessGet["description"].(string)
	for _, marker := range []string{"scope_type", "tenant_name", "owner_name"} {
		if !strings.Contains(knowledgeAccessDesc, marker) {
			t.Fatalf("expected knowledge access OpenAPI description to mention %s: %q", marker, knowledgeAccessDesc)
		}
	}
	for _, path := range []string{
		"/api/platform/virtual-employees/{employeeId}/config",
		"/api/platform/source-users/runtime-status",
		"/api/platform/source-users/{sourceUserId}/runtime-status",
		"/api/platform/source-users/{sourceUserId}/assistant-instances",
		"/api/platform/source-users/{sourceUserId}/assistant-link",
		"/api/platform/source-users/{sourceUserId}/knowledge-link",
		"/api/platform/source-users/{sourceUserId}/settings-link",
	} {
		if _, ok := doc.Paths[path]; !ok {
			t.Fatalf("expected source-user platform path %s in openapi doc", path)
		}
	}
	if _, ok := doc.Components.SecuritySchemes["bearerAuth"]; !ok {
		t.Fatalf("expected bearerAuth security scheme")
	}
	imAuditPath, ok := doc.Paths["/api/v1/im-audit/messages"].(map[string]any)
	if !ok {
		t.Fatalf("expected IM audit messages path object")
	}
	deleteIMAudit, ok := imAuditPath["delete"].(map[string]any)
	if !ok {
		t.Fatalf("expected DELETE IM audit operation")
	}
	imAuditParams, ok := deleteIMAudit["parameters"].([]any)
	if !ok {
		t.Fatalf("expected IM audit delete parameters")
	}
	imAuditParamNames := map[string]bool{}
	for _, item := range imAuditParams {
		param, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := param["name"].(string)
		imAuditParamNames[name] = true
	}
	for _, name := range []string{"platform", "contact", "q", "role", "since", "until", "before", "confirm"} {
		if !imAuditParamNames[name] {
			t.Fatalf("expected IM audit delete parameter %q in OpenAPI: %#v", name, imAuditParams)
		}
	}
	runsPath, ok := doc.Paths["/api/v1/instances/{instanceId}/runs"].(map[string]any)
	if !ok {
		t.Fatalf("expected runs path object")
	}
	getRunList, ok := runsPath["get"].(map[string]any)
	if !ok {
		t.Fatalf("expected GET runs operation")
	}
	params, ok := getRunList["parameters"].([]any)
	if !ok {
		t.Fatalf("expected parameters array on run list operation")
	}
	foundStatusEnum := false
	foundWaitingBool := false
	for _, item := range params {
		param, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := param["name"].(string)
		schema, _ := param["schema"].(map[string]any)
		switch name {
		case "status":
			enumValues, _ := schema["enum"].([]any)
			// The enum must advertise every terminal status the store can
			// persist; paused (BR-20261120-8A708E128485) is the newest and a
			// validator must not drop it. Require it rather than a fixed count
			// so a future status added to the enum does not fail this test.
			for _, v := range enumValues {
				if s, _ := v.(string); s == string(agentservice.RunStatusPaused) {
					foundStatusEnum = true
					break
				}
			}
		case "waiting_for_user":
			if schema["type"] == "boolean" {
				foundWaitingBool = true
			}
		}
	}
	if !foundStatusEnum {
		t.Fatalf("expected enum schema for run status query parameter")
	}
	if !foundWaitingBool {
		t.Fatalf("expected boolean schema for waiting_for_user query parameter")
	}
	metricsPath, ok := doc.Paths["/metrics"].(map[string]any)
	if !ok {
		t.Fatalf("expected metrics path object")
	}
	getMetrics, ok := metricsPath["get"].(map[string]any)
	if !ok {
		t.Fatalf("expected GET metrics operation")
	}
	if description, _ := getMetrics["description"].(string); !strings.Contains(description, "credential") {
		t.Fatalf("expected metrics description to mention credential gauges: %#v", getMetrics)
	}
	responses, ok := getMetrics["responses"].(map[string]any)
	if !ok {
		t.Fatalf("expected metrics responses object")
	}
	okResponse, ok := responses["200"].(map[string]any)
	if !ok {
		t.Fatalf("expected metrics 200 response")
	}
	content, ok := okResponse["content"].(map[string]any)
	if !ok {
		t.Fatalf("expected metrics response content")
	}
	if _, ok := content["text/plain"]; !ok {
		t.Fatalf("expected metrics text/plain response content: %#v", content)
	}
	credentialsPath, ok := doc.Paths["/api/v1/admin/tenants/{tenantId}/users/{userId}/credentials"].(map[string]any)
	if !ok {
		t.Fatalf("expected credentials path object")
	}
	getCredentials, ok := credentialsPath["get"].(map[string]any)
	if !ok {
		t.Fatalf("expected GET credentials operation")
	}
	credentialParams, ok := getCredentials["parameters"].([]any)
	if !ok {
		t.Fatalf("expected credential list parameters")
	}
	foundCredentialStatus := false
	foundExpiredBool := false
	foundExpiringBool := false
	for _, item := range credentialParams {
		param, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := param["name"].(string)
		schema, _ := param["schema"].(map[string]any)
		switch name {
		case "status":
			enumValues, _ := schema["enum"].([]any)
			if len(enumValues) == 3 {
				foundCredentialStatus = true
			}
		case "expired":
			if schema["type"] == "boolean" {
				foundExpiredBool = true
			}
		case "expiring":
			if schema["type"] == "boolean" {
				foundExpiringBool = true
			}
		}
	}
	if !foundCredentialStatus || !foundExpiredBool || !foundExpiringBool {
		t.Fatalf("expected credential filters in OpenAPI: %#v", credentialParams)
	}
	summaryPath, ok := doc.Paths["/api/v1/admin/security/summary"].(map[string]any)
	if !ok {
		t.Fatalf("expected security summary path object")
	}
	summaryGet, ok := summaryPath["get"].(map[string]any)
	if !ok {
		t.Fatalf("expected GET security summary operation")
	}
	summaryDescription, _ := summaryGet["description"].(string)
	if !strings.Contains(summaryDescription, "generated_at") || !strings.Contains(summaryDescription, "applied filters") {
		t.Fatalf("expected security summary description to mention generated_at and filters: %#v", summaryGet)
	}
	supportBundlePath, ok := doc.Paths["/api/v1/admin/sandbox/support-bundle"].(map[string]any)
	if !ok {
		t.Fatalf("expected sandbox support-bundle path object")
	}
	supportBundleGet, ok := supportBundlePath["get"].(map[string]any)
	if !ok {
		t.Fatalf("expected GET sandbox support-bundle operation")
	}
	supportBundleDescription, _ := supportBundleGet["description"].(string)
	if !strings.Contains(supportBundleDescription, "security_risks") || !strings.Contains(supportBundleDescription, "generated_at") || !strings.Contains(supportBundleDescription, "filters") || !strings.Contains(supportBundleDescription, "redacted data root") || !strings.Contains(supportBundleDescription, "redactions") {
		t.Fatalf("expected support bundle description to mention security risks generated_at and filters: %#v", supportBundleGet)
	}
	auditPath, ok := doc.Paths["/api/v1/admin/audit-events"].(map[string]any)
	if !ok {
		t.Fatalf("expected audit-events path object")
	}
	getAuditEvents, ok := auditPath["get"].(map[string]any)
	if !ok {
		t.Fatalf("expected GET audit-events operation")
	}
	auditDescription, _ := getAuditEvents["description"].(string)
	if !strings.Contains(auditDescription, "redacted") || !strings.Contains(auditDescription, "filters are applied before redaction") {
		t.Fatalf("expected audit-events description to document redaction: %#v", getAuditEvents)
	}
	auditParams, ok := getAuditEvents["parameters"].([]any)
	if !ok {
		t.Fatalf("expected audit-events parameters")
	}
	foundResourceID := false
	foundActorType := false
	foundActorTenant := false
	foundActorUser := false
	foundAuditSince := false
	foundAuditUntil := false
	for _, item := range auditParams {
		param, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := param["name"].(string)
		schema, _ := param["schema"].(map[string]any)
		switch name {
		case "resource_id":
			foundResourceID = true
		case "actor_type":
			foundActorType = true
		case "actor_tenant_id":
			foundActorTenant = true
		case "actor_user_id":
			foundActorUser = true
		case "since":
			if schema["format"] == "date-time" {
				foundAuditSince = true
			}
		case "until":
			if schema["format"] == "date-time" {
				foundAuditUntil = true
			}
		}
	}
	if !foundResourceID || !foundActorType || !foundActorTenant || !foundActorUser || !foundAuditSince || !foundAuditUntil {
		t.Fatalf("expected audit resource/actor/time filters in OpenAPI: %#v", auditParams)
	}
	riskPath, ok := doc.Paths["/api/v1/admin/security/risk-events"].(map[string]any)
	if !ok {
		t.Fatalf("expected risk-events path object")
	}
	getRiskEvents, ok := riskPath["get"].(map[string]any)
	if !ok {
		t.Fatalf("expected GET risk-events operation")
	}
	riskDescription, _ := getRiskEvents["description"].(string)
	if !strings.Contains(riskDescription, "generated_at") || !strings.Contains(riskDescription, "applied filters") || !strings.Contains(riskDescription, "redact sensitive metadata") {
		t.Fatalf("expected risk-events description to mention generated_at, filters, and redaction: %#v", getRiskEvents)
	}
	riskParams, ok := getRiskEvents["parameters"].([]any)
	if !ok {
		t.Fatalf("expected risk-events parameters")
	}
	foundRiskSeverity := false
	foundRiskKindDescription := false
	foundRiskTimeDescription := false
	for _, item := range riskParams {
		param, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := param["name"].(string)
		description, _ := param["description"].(string)
		schema, _ := param["schema"].(map[string]any)
		switch name {
		case "severity":
			enumValues, _ := schema["enum"].([]any)
			if len(enumValues) == 3 {
				foundRiskSeverity = true
			}
		case "kind":
			if strings.Contains(description, "Stable risk kind") && strings.Contains(description, "sandbox_failed") && strings.Contains(description, "case-insensitive") {
				foundRiskKindDescription = true
			}
		case "since":
			if strings.Contains(description, "before or equal") {
				foundRiskTimeDescription = true
			}
		}
	}
	if !foundRiskSeverity || !foundRiskKindDescription || !foundRiskTimeDescription {
		t.Fatalf("expected risk severity/kind/time filters in OpenAPI: %#v", riskParams)
	}
	ownerSandboxPath, ok := doc.Paths["/api/v1/admin/sandbox/config"].(map[string]any)
	if !ok {
		t.Fatalf("expected sandbox config path object")
	}
	ownerSandboxPut, ok := ownerSandboxPath["put"].(map[string]any)
	if !ok {
		t.Fatalf("expected PUT sandbox config operation")
	}
	if role, _ := ownerSandboxPut["x-maclaw-admin-role"].(string); role != "owner" {
		t.Fatalf("expected sandbox config PUT to require owner role: %#v", ownerSandboxPut)
	}
	ownerDescription, _ := ownerSandboxPut["description"].(string)
	if !strings.Contains(ownerDescription, "owner role") || !strings.Contains(ownerDescription, "root admin secret") {
		t.Fatalf("expected owner role description on sandbox config PUT: %#v", ownerSandboxPut)
	}
	ownerResponses, ok := ownerSandboxPut["responses"].(map[string]any)
	if !ok {
		t.Fatalf("expected owner route responses object")
	}
	if _, ok := ownerResponses["403"]; !ok {
		t.Fatalf("expected owner route to document 403: %#v", ownerResponses)
	}
	operatorSandboxPath, ok := doc.Paths["/api/v1/admin/sandbox/status"].(map[string]any)
	if !ok {
		t.Fatalf("expected sandbox status path object")
	}
	operatorSandboxGet, ok := operatorSandboxPath["get"].(map[string]any)
	if !ok {
		t.Fatalf("expected GET sandbox status operation")
	}
	if role, _ := operatorSandboxGet["x-maclaw-admin-role"].(string); role != "operator" {
		t.Fatalf("expected sandbox status GET to allow operator role: %#v", operatorSandboxGet)
	}
	recordsPath, ok := doc.Paths["/api/v1/records/{collection}"].(map[string]any)
	if !ok {
		t.Fatalf("expected records collection path object")
	}
	getRecords, ok := recordsPath["get"].(map[string]any)
	if !ok {
		t.Fatalf("expected GET records operation")
	}
	recordParams, ok := getRecords["parameters"].([]any)
	if !ok {
		t.Fatalf("expected records parameters")
	}
	foundTag := false
	foundQ := false
	for _, item := range recordParams {
		param, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := param["name"].(string)
		schema, _ := param["schema"].(map[string]any)
		if name == "tag" && schema["type"] == "string" {
			foundTag = true
		}
		if name == "q" && schema["type"] == "string" {
			foundQ = true
		}
	}
	if !foundTag || !foundQ {
		t.Fatalf("expected record tag and q filters in OpenAPI: %#v", recordParams)
	}
	memoryPath, ok := doc.Paths["/api/v1/memory"].(map[string]any)
	if !ok {
		t.Fatalf("expected memory path object")
	}
	getMemory, ok := memoryPath["get"].(map[string]any)
	if !ok {
		t.Fatalf("expected GET memory operation")
	}
	memoryParams, ok := getMemory["parameters"].([]any)
	if !ok {
		t.Fatalf("expected memory parameters")
	}
	foundMemoryCategory := false
	foundMemoryOffset := false
	foundMemoryLimit := false
	for _, item := range memoryParams {
		param, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := param["name"].(string)
		schema, _ := param["schema"].(map[string]any)
		switch name {
		case "category":
			enumValues, _ := schema["enum"].([]any)
			if len(enumValues) == 9 {
				foundMemoryCategory = true
			}
		case "offset":
			if schema["type"] == "integer" && schema["minimum"] == float64(0) {
				foundMemoryOffset = true
			}
		case "limit":
			if schema["type"] == "integer" && schema["maximum"] == float64(200) {
				foundMemoryLimit = true
			}
		}
	}
	if !foundMemoryCategory || !foundMemoryOffset || !foundMemoryLimit {
		t.Fatalf("expected memory filters in OpenAPI: %#v", memoryParams)
	}
	for method, pathItem := range map[string]map[string]any{"post": memoryPath, "put": doc.Paths["/api/v1/memory/{id}"].(map[string]any)} {
		op, ok := pathItem[method].(map[string]any)
		if !ok {
			t.Fatalf("expected memory %s operation", method)
		}
		requestBody, ok := op["requestBody"].(map[string]any)
		if !ok || requestBody["required"] != true {
			t.Fatalf("expected required memory request body for %s: %#v", method, op["requestBody"])
		}
		content, _ := requestBody["content"].(map[string]any)
		jsonContent, _ := content["application/json"].(map[string]any)
		schema, _ := jsonContent["schema"].(map[string]any)
		props, _ := schema["properties"].(map[string]any)
		contentProp, _ := props["content"].(map[string]any)
		categoryProp, _ := props["category"].(map[string]any)
		tagsProp, _ := props["tags"].(map[string]any)
		tagItems, _ := tagsProp["items"].(map[string]any)
		categoryEnum, _ := categoryProp["enum"].([]any)
		if contentProp["maxLength"] != float64(20000) || len(categoryEnum) != 8 || tagsProp["maxItems"] != float64(32) || tagItems["maxLength"] != float64(80) {
			t.Fatalf("unexpected memory request schema for %s: %#v", method, schema)
		}
		for _, value := range categoryEnum {
			if value == "self_identity" {
				t.Fatalf("memory write schema should not allow self_identity: %#v", categoryEnum)
			}
		}
	}
	for _, path := range []string{
		"/api/v1/admin/knowledge/stats",
		"/api/v1/admin/knowledge/sources",
		"/api/v1/admin/tenants/{tenantId}/knowledge",
		"/api/v1/admin/skill-sources/available",
		"/api/v1/admin/skill-sources/global",
		"/api/v1/admin/skill-sources/tenant/{id}",
		"/api/v1/admin/skill-sources/tenants/{tenantId}/users/{userId}",
		"/api/v1/admin/skill-sources/tenants/{tenantId}/users/{userId}/resolve",
	} {
		if _, ok := doc.Paths[path]; !ok {
			t.Fatalf("expected admin knowledge/skill path %s in openapi doc", path)
		}
	}
}

func openAPIOperationHasSecurity(operation map[string]any, scheme string) bool {
	items, ok := operation["security"].([]any)
	if !ok {
		return false
	}
	for _, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if _, ok := entry[scheme]; ok {
			return true
		}
	}
	return false
}

func TestOpenAPIKnowledgeFileImportsUseMultipart(t *testing.T) {
	doc := buildOpenAPISpec()
	paths, ok := doc["paths"].(map[string]map[string]any)
	if !ok {
		t.Fatalf("expected typed OpenAPI paths map")
	}
	for _, path := range []string{
		"/api/v1/knowledge/import/file",
		"/api/v1/admin/public-knowledge-libraries/{libraryId}/import/file",
	} {
		pathItem, ok := paths[path]
		if !ok {
			t.Fatalf("missing OpenAPI path %s", path)
		}
		op, ok := pathItem["post"].(map[string]any)
		if !ok {
			t.Fatalf("missing POST operation %s", path)
		}
		description, _ := op["description"].(string)
		if !strings.Contains(description, "one or more") || !strings.Contains(description, "async job") {
			t.Fatalf("file import description does not describe batch async import: %q", description)
		}
		requestBody, ok := op["requestBody"].(map[string]any)
		if !ok || requestBody["required"] != true {
			t.Fatalf("missing required request body for %s: %#v", path, op["requestBody"])
		}
		content, ok := requestBody["content"].(map[string]any)
		if !ok {
			t.Fatalf("missing request content for %s: %#v", path, requestBody)
		}
		multipart, ok := content["multipart/form-data"].(map[string]any)
		if !ok {
			t.Fatalf("file import must use multipart/form-data, got %#v", content)
		}
		schema, ok := multipart["schema"].(map[string]any)
		if !ok {
			t.Fatalf("missing multipart schema for %s: %#v", path, multipart)
		}
		properties, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("missing multipart properties for %s: %#v", path, schema)
		}
		fileProp, ok := properties["file"].(map[string]any)
		if !ok || fileProp["type"] != "array" || fileProp["maxItems"] != maxKnowledgeUploadFiles {
			t.Fatalf("file property should be bounded binary array for %s: %#v", path, fileProp)
		}
		items, ok := fileProp["items"].(map[string]any)
		if !ok || items["format"] != "binary" {
			t.Fatalf("file items should be binary for %s: %#v", path, fileProp)
		}
	}
}

func TestOpenAPIAIModelAudioContracts(t *testing.T) {
	doc := buildOpenAPISpec()
	paths, ok := doc["paths"].(map[string]map[string]any)
	if !ok {
		t.Fatalf("expected typed OpenAPI paths map")
	}
	adminStatus, ok := paths["/api/v1/admin/ai-models/status"]["get"].(map[string]any)
	if !ok {
		t.Fatalf("missing admin AI model status operation")
	}
	adminDesc, _ := adminStatus["description"].(string)
	if !strings.Contains(adminDesc, "full local model paths") {
		t.Fatalf("admin AI model status should document full local paths: %q", adminDesc)
	}
	userStatus, ok := paths["/api/v1/ai-models/status"]["get"].(map[string]any)
	if !ok {
		t.Fatalf("missing user AI model status operation")
	}
	userDesc, _ := userStatus["description"].(string)
	if strings.Contains(strings.ToLower(userDesc), "local model paths") && !strings.Contains(strings.ToLower(userDesc), "without exposing") {
		t.Fatalf("user AI model status should not document path exposure: %q", userDesc)
	}
	for _, path := range []string{"/api/v1/ai-models/asr/transcribe", "/api/v1/admin/ai-models/asr/transcribe"} {
		asrPost, ok := paths[path]["post"].(map[string]any)
		if !ok {
			t.Fatalf("missing ASR operation %s", path)
		}
		asrBody, ok := asrPost["requestBody"].(map[string]any)
		if !ok {
			t.Fatalf("missing ASR request body %s: %#v", path, asrPost)
		}
		asrContent, ok := asrBody["content"].(map[string]any)
		if !ok {
			t.Fatalf("missing ASR request content %s: %#v", path, asrBody)
		}
		for _, contentType := range []string{"application/json", "audio/wav", "audio/ogg", "audio/opus", "audio/mpeg", "audio/mp4", "audio/aac", "application/octet-stream"} {
			if _, ok := asrContent[contentType]; !ok {
				t.Fatalf("ASR request content %s missing %s: %#v", path, contentType, asrContent)
			}
		}
		params := openAPITestParameters(asrPost["parameters"])
		foundFormatHeader := false
		for _, item := range params {
			param := item
			if param["name"] != "X-MaClaw-Audio-Format" {
				continue
			}
			schema, _ := param["schema"].(map[string]any)
			enumValues := openAPITestStringEnum(schema["enum"])
			if stringSetContainsAll(enumValues, []string{"wav", "ogg", "opus", "silk", "mp3", "m4a", "aac"}) {
				foundFormatHeader = true
			}
		}
		if !foundFormatHeader {
			t.Fatalf("ASR operation %s missing native format header enum: %#v", path, params)
		}
	}
	ttsPost, ok := paths["/api/v1/ai-models/tts/synthesize"]["post"].(map[string]any)
	if !ok {
		t.Fatalf("missing TTS operation")
	}
	responses, ok := ttsPost["responses"].(map[string]any)
	if !ok {
		t.Fatalf("missing TTS responses: %#v", ttsPost)
	}
	okResp, ok := responses["200"].(map[string]any)
	if !ok {
		t.Fatalf("missing TTS 200 response: %#v", responses)
	}
	content, ok := okResp["content"].(map[string]any)
	if !ok {
		t.Fatalf("missing TTS response content: %#v", okResp)
	}
	for _, contentType := range []string{"audio/wav", "audio/mpeg"} {
		entry, ok := content[contentType].(map[string]any)
		if !ok {
			t.Fatalf("TTS response content missing %s: %#v", contentType, content)
		}
		schema, _ := entry["schema"].(map[string]any)
		if schema["format"] != "binary" {
			t.Fatalf("TTS response %s should be binary: %#v", contentType, schema)
		}
	}
}

func stringSetContainsAll(got, want []string) bool {
	seen := map[string]bool{}
	for _, value := range got {
		seen[value] = true
	}
	for _, value := range want {
		if !seen[value] {
			return false
		}
	}
	return len(got) == len(want)
}

func openAPITestStringEnum(value any) []string {
	switch values := value.(type) {
	case []string:
		return values
	case []any:
		out := make([]string, 0, len(values))
		for _, value := range values {
			if s, ok := value.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func openAPITestParameters(value any) []map[string]any {
	switch params := value.(type) {
	case []map[string]any:
		return params
	case []any:
		out := make([]map[string]any, 0, len(params))
		for _, item := range params {
			if param, ok := item.(map[string]any); ok {
				out = append(out, param)
			}
		}
		return out
	default:
		return nil
	}
}

func TestOpenAPIKnowledgeClearDocumentsAdminCredentialBody(t *testing.T) {
	doc := buildOpenAPISpec()
	paths, ok := doc["paths"].(map[string]map[string]any)
	if !ok {
		t.Fatalf("expected typed OpenAPI paths map")
	}
	op, ok := paths["/api/v1/knowledge"]["delete"].(map[string]any)
	if !ok {
		t.Fatalf("missing DELETE /api/v1/knowledge operation")
	}
	requestBody, ok := op["requestBody"].(map[string]any)
	if !ok || requestBody["required"] != true {
		t.Fatalf("knowledge clear should document required credential body: %#v", op["requestBody"])
	}
	content, ok := requestBody["content"].(map[string]any)
	if !ok {
		t.Fatalf("missing request content: %#v", requestBody)
	}
	jsonBody, ok := content["application/json"].(map[string]any)
	if !ok {
		t.Fatalf("knowledge clear body should be application/json: %#v", content)
	}
	schema, ok := jsonBody["schema"].(map[string]any)
	if !ok {
		t.Fatalf("missing JSON schema: %#v", jsonBody)
	}
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("missing credential properties: %#v", schema)
	}
	for _, key := range []string{"admin_password", "password", "admin_secret"} {
		if _, ok := properties[key]; !ok {
			t.Fatalf("knowledge clear credential body missing %s: %#v", key, properties)
		}
	}
	if anyOf, ok := schema["anyOf"].([]map[string]any); !ok || len(anyOf) != 3 {
		t.Fatalf("knowledge clear should require one credential field via anyOf: %#v", schema["anyOf"])
	}
}

func TestOpenAPICoversRegisteredAdminRoutes(t *testing.T) {
	registered := map[string]bool{}
	re := regexp.MustCompile(`s\.mux\.HandleFunc\("([A-Z]+) ([^"]+)"`)
	for _, name := range []string{"http.go", "http_routes_admin.go"} {
		source, err := os.ReadFile(name)
		if err != nil {
			if name == "http.go" {
				continue
			}
			t.Fatalf("read %s: %v", name, err)
		}
		for _, match := range re.FindAllStringSubmatch(string(source), -1) {
			method, path := match[1], match[2]
			if strings.HasPrefix(path, "/api/v1/admin/") {
				registered[method+" "+path] = true
			}
		}
	}
	if len(registered) == 0 {
		t.Fatalf("expected registered admin routes in http.go")
	}
	documented := map[string]bool{}
	for _, route := range openAPIRoutes {
		if strings.HasPrefix(route.Path, "/api/v1/admin/") {
			documented[route.Method+" "+route.Path] = true
		}
	}
	for route := range registered {
		if !documented[route] {
			t.Fatalf("registered admin route missing from OpenAPI: %s", route)
		}
	}
	for route := range documented {
		if !registered[route] {
			t.Fatalf("OpenAPI admin route is not registered: %s", route)
		}
	}
}
func TestOpenAPIAdminMutationsAreOwnerOnlyUnlessExplicitlyAllowed(t *testing.T) {
	allowedOperatorOrPublic := map[string]bool{
		http.MethodPost + " /api/v1/admin/bootstrap/initialize":                              true,
		http.MethodPost + " /api/v1/admin/auth/login":                                        true,
		http.MethodPost + " /api/v1/admin/auth/logout":                                       true,
		http.MethodPost + " /api/v1/admin/auth/change-password":                              true,
		http.MethodPost + " /api/v1/admin/logs/search":                                       true,
		http.MethodPost + " /api/v1/admin/service-config/validate":                           true,
		http.MethodPost + " /api/v1/admin/client-config/default/validate":                    true,
		http.MethodPost + " /api/v1/admin/ai-models/embedding/embed":                         true,
		http.MethodPost + " /api/v1/admin/ai-models/asr/transcribe":                          true,
		http.MethodPost + " /api/v1/admin/ai-models/tts/synthesize":                          true,
		http.MethodPost + " /api/v1/admin/tenants/{tenantId}/users/{userId}/config/validate": true,
		http.MethodPost + " /api/v1/admin/tenants/{tenantId}/users/{userId}/config/test":     true,
		http.MethodPost + " /api/v1/admin/sandbox/detect":                                    true,
		http.MethodPost + " /api/v1/admin/sandbox/smoke-test":                                true,
		http.MethodPost + " /api/v1/admin/sandbox/diagnose":                                  true,
		http.MethodPost + " /api/v1/admin/sandbox/profiles/{profileName}/validate":           true,
	}
	for _, route := range openAPIRoutes {
		if !strings.HasPrefix(route.Path, "/api/v1/admin/") {
			continue
		}
		switch route.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			continue
		}
		key := route.Method + " " + route.Path
		role := routeOpenAPIAdminRole(route)
		if allowedOperatorOrPublic[key] {
			if role == "owner" {
				t.Fatalf("explicitly allowed admin mutation should not be owner-only by default: %s", key)
			}
			continue
		}
		if role != "owner" {
			t.Fatalf("admin mutation must be owner-only unless explicitly allowed: %s role=%q", key, role)
		}
	}
}
func TestOpenAPIAdminRoleAnnotationsCoverCriticalRoutes(t *testing.T) {
	doc := buildOpenAPISpec()
	paths, ok := doc["paths"].(map[string]map[string]any)
	if !ok {
		t.Fatalf("expected typed OpenAPI paths map")
	}
	checks := []struct {
		method string
		path   string
		role   string
	}{
		{http.MethodGet, "/api/v1/admin/runtime/status", "operator"},
		{http.MethodPost, "/api/v1/admin/runtime/gc", "owner"},
		{http.MethodGet, "/api/v1/admin/jobs/{jobId}", "operator"},
		{http.MethodPost, "/api/v1/admin/jobs/{jobId}/cancel", "owner"},
		{http.MethodPost, "/api/v1/admin/logs/{sourceId}/rotate", "owner"},
		{http.MethodPatch, "/api/v1/admin/service-config/draft", "owner"},
		{http.MethodDelete, "/api/v1/admin/service-config/draft", "owner"},
		{http.MethodPost, "/api/v1/admin/service-config/validate", "operator"},
		{http.MethodPost, "/api/v1/admin/service-config/export-plan", "owner"},
		{http.MethodGet, "/api/v1/admin/client-config/schema", "operator"},
		{http.MethodGet, "/api/v1/admin/client-config/default", "operator"},
		{http.MethodPut, "/api/v1/admin/client-config/default", "owner"},
		{http.MethodPost, "/api/v1/admin/client-config/default/validate", "operator"},
		{http.MethodGet, "/api/v1/admin/ai-models/status", "operator"},
		{http.MethodPost, "/api/v1/admin/ai-models/{model}/download", "owner"},
		{http.MethodPost, "/api/v1/admin/ai-models/embedding/embed", "operator"},
		{http.MethodPost, "/api/v1/admin/ai-models/asr/transcribe", "operator"},
		{http.MethodPost, "/api/v1/admin/ai-models/tts/synthesize", "operator"},
		{http.MethodPut, "/api/v1/admin/sandbox/config", "owner"},
		{http.MethodPost, "/api/v1/admin/sandbox/rollback", "owner"},
		{http.MethodPost, "/api/v1/admin/sandbox/switch", "owner"},
		{http.MethodPost, "/api/v1/admin/sandbox/detect", "operator"},
		{http.MethodPost, "/api/v1/admin/sandbox/diagnose", "operator"},
		{http.MethodPut, "/api/v1/admin/sandbox/profiles/{profileName}", "owner"},
		{http.MethodDelete, "/api/v1/admin/sandbox/profiles/{profileName}", "owner"},
		{http.MethodDelete, "/api/v1/admin/sandbox/reports/{reportId}", "owner"},
		{http.MethodPost, "/api/v1/admin/sandbox/install", "owner"},
		{http.MethodGet, "/api/v1/admin/database/profiles", "owner"},
		{http.MethodPost, "/api/v1/admin/database/profiles", "owner"},
		{http.MethodPost, "/api/v1/admin/database/profiles/{profileId}/test", "owner"},
		{http.MethodPost, "/api/v1/admin/tenants", "owner"},
		{http.MethodPatch, "/api/v1/admin/tenants/{tenantId}", "owner"},
		{http.MethodPost, "/api/v1/admin/tenants/{tenantId}/pause", "owner"},
		{http.MethodPost, "/api/v1/admin/tenants/{tenantId}/resume", "owner"},
		{http.MethodDelete, "/api/v1/admin/tenants/{tenantId}", "owner"},
		{http.MethodGet, "/api/v1/admin/users", "operator"},
		{http.MethodPost, "/api/v1/admin/tenants/{tenantId}/users", "owner"},
		{http.MethodPatch, "/api/v1/admin/tenants/{tenantId}/users/{userId}", "owner"},
		{http.MethodPost, "/api/v1/admin/tenants/{tenantId}/users/{userId}/pause", "owner"},
		{http.MethodPost, "/api/v1/admin/tenants/{tenantId}/users/{userId}/resume", "owner"},
		{http.MethodDelete, "/api/v1/admin/tenants/{tenantId}/users/{userId}", "owner"},
		{http.MethodPut, "/api/v1/admin/tenants/{tenantId}/users/{userId}/config", "owner"},
		{http.MethodPost, "/api/v1/admin/tenants/{tenantId}/users/{userId}/credentials", "owner"},
		{http.MethodPatch, "/api/v1/admin/tenants/{tenantId}/users/{userId}/credentials/{credentialId}", "owner"},
		{http.MethodPost, "/api/v1/admin/tenants/{tenantId}/users/{userId}/credentials/{credentialId}/rotate-secret", "owner"},
		{http.MethodPost, "/api/v1/admin/tenants/{tenantId}/users/{userId}/credentials/{credentialId}/rotate-key", "owner"},
		{http.MethodDelete, "/api/v1/admin/tenants/{tenantId}/users/{userId}/credentials/{credentialId}", "owner"},
		{http.MethodGet, "/api/v1/admin/export", "operator"},
		{http.MethodPost, "/api/v1/admin/import", "owner"},
		{http.MethodPost, "/api/v1/admin/snapshots", "owner"},
		{http.MethodPost, "/api/v1/admin/snapshots/prune", "owner"},
		{http.MethodPost, "/api/v1/admin/snapshots/{snapshotId}/restore", "owner"},
		{http.MethodDelete, "/api/v1/admin/snapshots/{snapshotId}", "owner"},
		{http.MethodGet, "/api/v1/admin/public-knowledge-libraries", "operator"},
		{http.MethodPost, "/api/v1/admin/public-knowledge-libraries", "owner"},
		{http.MethodGet, "/api/v1/admin/public-knowledge-libraries/{libraryId}/sources", "operator"},
		{http.MethodDelete, "/api/v1/admin/public-knowledge-libraries/{libraryId}", "owner"},
		{http.MethodPost, "/api/v1/admin/public-knowledge-libraries/{libraryId}/import/text", "owner"},
		{http.MethodPost, "/api/v1/admin/public-knowledge-libraries/{libraryId}/import/file", "owner"},
		{http.MethodPost, "/api/v1/admin/public-knowledge-libraries/{libraryId}/import/urls", "owner"},
		{http.MethodDelete, "/api/v1/admin/tenants/{tenantId}/knowledge", "owner"},
		{http.MethodPut, "/api/v1/admin/knowledge-access/cross-tenant", "owner"},
		{http.MethodPut, "/api/v1/admin/knowledge-access/tenants/{tenantId}/users/{userId}", "owner"},
		{http.MethodDelete, "/api/v1/admin/knowledge-access/tenants/{tenantId}/users/{userId}", "owner"},
		{http.MethodPost, "/api/v1/admin/knowledge-access/tenants/{tenantId}/users/{userId}/public-libraries/{libraryId}", "owner"},
		{http.MethodDelete, "/api/v1/admin/knowledge-access/tenants/{tenantId}/users/{userId}/public-libraries/{libraryId}", "owner"},
		{http.MethodPut, "/api/v1/admin/skill-sources/global", "owner"},
		{http.MethodPut, "/api/v1/admin/skill-sources/tenant/{id}", "owner"},
		{http.MethodDelete, "/api/v1/admin/skill-sources/tenant/{id}", "owner"},
		{http.MethodPut, "/api/v1/admin/skill-sources/tenants/{tenantId}/users/{userId}", "owner"},
		{http.MethodDelete, "/api/v1/admin/skill-sources/tenants/{tenantId}/users/{userId}", "owner"},
	}
	for _, tc := range checks {
		pathItem, ok := paths[tc.path]
		if !ok {
			t.Fatalf("missing OpenAPI path %s", tc.path)
		}
		op, ok := pathItem[strings.ToLower(tc.method)].(map[string]any)
		if !ok {
			t.Fatalf("missing OpenAPI operation %s %s", tc.method, tc.path)
		}
		if role, _ := op["x-maclaw-admin-role"].(string); role != tc.role {
			t.Fatalf("%s %s role = %q, want %q", tc.method, tc.path, role, tc.role)
		}
		responses, _ := op["responses"].(map[string]any)
		_, hasForbidden := responses["403"]
		if tc.role == "owner" && !hasForbidden {
			t.Fatalf("%s %s owner route missing 403 response", tc.method, tc.path)
		}
		if tc.role != "owner" && hasForbidden {
			t.Fatalf("%s %s non-owner route should not document owner-only 403", tc.method, tc.path)
		}
	}
}
func TestStructuredRecordsCRUDAndFiltering(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(agentservice.Principal{TenantID: tenant.ID, UserID: user.ID})
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	body := strings.NewReader(`{"title":"March payroll","tags":["payroll","finance"],"data":{"amount":12000,"currency":"CNY","department":"R&D","items":[{"name":"base","amount":10000}]}}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/records/finance", body)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create record status = %d body = %s", w.Code, w.Body.String())
	}
	var created agentservice.StructuredRecord
	if err := json.NewDecoder(w.Body).Decode(&created); err != nil {
		t.Fatalf("decode created record: %v", err)
	}
	if created.Collection != "finance" || created.Data["department"] != "R&D" || len(created.Tags) != 2 {
		t.Fatalf("unexpected created record: %#v", created)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/records/finance?tag=payroll&q=12000", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list records status = %d body = %s", w.Code, w.Body.String())
	}
	var listed struct {
		Items []agentservice.StructuredRecord `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&listed); err != nil {
		t.Fatalf("decode list records: %v", err)
	}
	if len(listed.Items) != 1 || listed.Items[0].ID != created.ID {
		t.Fatalf("unexpected filtered records: %#v", listed.Items)
	}

	patchBody := strings.NewReader(`{"data":{"amount":13000,"currency":"CNY","department":"Finance"}}`)
	req = httptest.NewRequest(http.MethodPatch, "/api/v1/records/finance/"+created.ID, patchBody)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("update record status = %d body = %s", w.Code, w.Body.String())
	}
	var updated agentservice.StructuredRecord
	if err := json.NewDecoder(w.Body).Decode(&updated); err != nil {
		t.Fatalf("decode updated record: %v", err)
	}
	if updated.Data["amount"] != float64(13000) || !updated.UpdatedAt.After(updated.CreatedAt) && !updated.UpdatedAt.Equal(updated.CreatedAt) {
		t.Fatalf("unexpected updated record: %#v", updated)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/records/hr/"+created.ID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected cross-collection 404, got %d body = %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/records/finance/"+created.ID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("delete record status = %d body = %s", w.Code, w.Body.String())
	}
}

type blockingExecutor struct {
	started chan string
	release chan struct{}
}

func (e *blockingExecutor) Execute(ctx context.Context, req agentservice.ExecuteRequest) (*agentservice.ExecuteResult, error) {
	if e.started != nil {
		select {
		case e.started <- req.Message.ID:
		default:
		}
	}
	if e.release == nil {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-e.release:
		return &agentservice.ExecuteResult{Content: "released", OutputType: "text/plain"}, nil
	}
}

func (e *blockingExecutor) DescribeCapabilities(ctx context.Context, req agentservice.ExecuteRequest) (*agentservice.AgentCapabilities, error) {
	_ = ctx
	_ = req
	return &agentservice.AgentCapabilities{Executor: "blocking", SupportsSessions: true}, nil
}

func TestGetAdminAlerts(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	readyInst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Ready Instance"})
	if err != nil {
		t.Fatalf("CreateInstance ready: %v", err)
	}
	unreadyInst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Unready Instance"})
	if err != nil {
		t.Fatalf("CreateInstance unready: %v", err)
	}
	unreadyInst.Status = agentservice.InstanceStatusStopped
	unreadyInst.Ready = false
	unreadyInst.ReadyReason = "config validation failed path=" + svc.DataRoot()
	unreadyInst.Readiness.Reason = "missing runtime path=" + svc.DataRoot()
	unreadyInst.UpdatedAt = time.Now().UTC()
	if err := store.SaveInstance(*unreadyInst); err != nil {
		t.Fatalf("SaveInstance unready: %v", err)
	}
	waitingRun := agentservice.Run{
		ID:             "run_wait",
		TenantID:       tenant.ID,
		UserID:         user.ID,
		InstanceID:     readyInst.ID,
		SessionID:      "sess_wait",
		Status:         agentservice.RunStatusSucceeded,
		ResponseSource: "ask_user",
		WaitingForUser: true,
		StartedAt:      time.Now().UTC().Add(-time.Minute),
	}
	failedRun := agentservice.Run{
		ID:         "run_fail",
		TenantID:   tenant.ID,
		UserID:     user.ID,
		InstanceID: readyInst.ID,
		SessionID:  "sess_fail",
		Status:     agentservice.RunStatusFailed,
		Error:      "boom",
		StartedAt:  time.Now().UTC().Add(-2 * time.Minute),
	}
	if err := store.SaveRun(waitingRun); err != nil {
		t.Fatalf("SaveRun waiting: %v", err)
	}
	if err := store.SaveRun(failedRun); err != nil {
		t.Fatalf("SaveRun failed: %v", err)
	}

	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/alerts?kind=failed_run&limit=1", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("alerts status = %d body = %s", w.Code, w.Body.String())
	}

	var alerts agentservice.AdminAlerts
	if err := json.NewDecoder(w.Body).Decode(&alerts); err != nil {
		t.Fatalf("decode alerts: %v", err)
	}
	if len(alerts.Items) != 1 {
		t.Fatalf("expected exactly one normalized alert item, got %#v", alerts.Items)
	}
	if alerts.Items[0].Kind != "failed_run" || alerts.Items[0].RunID != failedRun.ID {
		t.Fatalf("unexpected normalized alert item: %#v", alerts.Items[0])
	}
	if len(alerts.UnreadyInstances) != 0 {
		t.Fatalf("expected unready instances filtered out, got %#v", alerts.UnreadyInstances)
	}
	if len(alerts.WaitingRuns) != 0 {
		t.Fatalf("expected waiting runs filtered out, got %#v", alerts.WaitingRuns)
	}
	if len(alerts.FailedRuns) != 1 || alerts.FailedRuns[0].ID != failedRun.ID {
		t.Fatalf("expected failed run retained in legacy list, got %#v", alerts.FailedRuns)
	}
	if alerts.GeneratedAt.IsZero() {
		t.Fatalf("expected generated_at: %#v", alerts)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/alerts?kind=unready_instance", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("unready alerts status = %d body = %s", w.Code, w.Body.String())
	}
	alerts = agentservice.AdminAlerts{}
	if err := json.NewDecoder(w.Body).Decode(&alerts); err != nil {
		t.Fatalf("decode unready alerts: %v", err)
	}
	if len(alerts.UnreadyInstances) != 1 {
		t.Fatalf("expected one unready instance, got %#v", alerts.UnreadyInstances)
	}
	instJSON, err := json.Marshal(alerts.UnreadyInstances[0])
	if err != nil {
		t.Fatalf("marshal unready instance: %v", err)
	}
	if strings.Contains(string(instJSON), svc.DataRoot()) || alerts.UnreadyInstances[0].DataDir != "" || alerts.UnreadyInstances[0].RuntimeDir != "" || alerts.UnreadyInstances[0].Workspace != "" {
		t.Fatalf("expected admin alert instance paths to be redacted, got %s", instJSON)
	}
}

func TestGetAdminDashboard(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Hour)
	sess := agentservice.Session{ID: "sess_dash", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, AgentID: "default", CreatedAt: now, UpdatedAt: now}
	if err := store.SaveSession(sess); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	if err := store.SaveMessage(agentservice.Message{ID: "msg_dash_1", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Role: agentservice.MessageRoleUser, Content: "hello", CreatedAt: now.Add(-2 * time.Hour)}); err != nil {
		t.Fatalf("SaveMessage recent: %v", err)
	}
	if err := store.SaveMessage(agentservice.Message{ID: "msg_dash_2", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Role: agentservice.MessageRoleUser, Content: "older", CreatedAt: now.Add(-48 * time.Hour)}); err != nil {
		t.Fatalf("SaveMessage older: %v", err)
	}
	completed := now.Add(-90 * time.Minute)
	if err := store.SaveRun(agentservice.Run{ID: "run_dash_1", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Status: agentservice.RunStatusSucceeded, StartedAt: now.Add(-90 * time.Minute), CompletedAt: &completed}); err != nil {
		t.Fatalf("SaveRun recent: %v", err)
	}
	if err := store.SaveAuditEvent(agentservice.AuditEvent{ID: "audit_dash_1", TenantID: tenant.ID, UserID: user.ID, ActorType: "admin", Action: "dashboard.opened", ResourceType: "system", ResourceID: "dashboard", CreatedAt: now.Add(-30 * time.Minute)}); err != nil {
		t.Fatalf("SaveAuditEvent: %v", err)
	}
	if err := store.SaveAuditEvent(agentservice.AuditEvent{ID: "audit_dash_secret", TenantID: tenant.ID, UserID: user.ID, ActorType: "admin", Action: "dashboard.secret", ResourceType: "system", ResourceID: svc.DataRoot(), Metadata: map[string]string{"token": "dashboard-secret", "path": svc.DataRoot()}, CreatedAt: now.Add(-20 * time.Minute)}); err != nil {
		t.Fatalf("SaveAuditEvent secret: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/dashboard", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("dashboard status = %d body = %s", w.Code, w.Body.String())
	}
	var dashboard agentservice.AdminDashboard
	if err := json.NewDecoder(w.Body).Decode(&dashboard); err != nil {
		t.Fatalf("decode dashboard: %v", err)
	}
	if dashboard.Overview.Tenants != 1 || dashboard.Overview.Users != 1 {
		t.Fatalf("unexpected overview: %#v", dashboard.Overview)
	}
	foundDashboardAudit := false
	for _, event := range dashboard.RecentAuditEvents {
		if event.Action == "dashboard.opened" {
			foundDashboardAudit = true
			break
		}
	}
	if len(dashboard.RecentAuditEvents) == 0 || !foundDashboardAudit {
		t.Fatalf("unexpected recent audits: %#v", dashboard.RecentAuditEvents)
	}
	dashboardAuditJSON, err := json.Marshal(dashboard.RecentAuditEvents)
	if err != nil {
		t.Fatalf("marshal dashboard audits: %v", err)
	}
	if strings.Contains(string(dashboardAuditJSON), "dashboard-secret") || strings.Contains(string(dashboardAuditJSON), svc.DataRoot()) {
		t.Fatalf("dashboard recent audit events should be redacted, got %s", dashboardAuditJSON)
	}
	if len(dashboard.Last24Hours) != 24 || len(dashboard.Last7Days) != 7 {
		t.Fatalf("unexpected trend lengths: %#v", dashboard)
	}
	recentHourHasMessage := false
	recentDayHasMessage := false
	for _, point := range dashboard.Last24Hours {
		if point.Messages > 0 || point.Runs > 0 || point.AuditEvents > 0 {
			recentHourHasMessage = true
			break
		}
	}
	for _, point := range dashboard.Last7Days {
		if point.Messages > 0 || point.Runs > 0 || point.AuditEvents > 0 {
			recentDayHasMessage = true
			break
		}
	}
	if !recentHourHasMessage || !recentDayHasMessage || dashboard.GeneratedAt.IsZero() {
		t.Fatalf("unexpected dashboard trend payload: %#v", dashboard)
	}
}

func TestGetAdminAlertsIncludesCredentialExpiry(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	soon := time.Now().UTC().Add(48 * time.Hour)
	cred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "Soon", APIKey: "soon-key", APISecret: "soon-secret"})
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}
	if _, err := svc.UpdateCredential(context.Background(), tenant.ID, user.ID, cred.ID, agentservice.UpdateCredentialInput{ExpiresAt: &soon}); err != nil {
		t.Fatalf("UpdateCredential expires_at: %v", err)
	}
	far := time.Now().UTC().Add(30 * 24 * time.Hour)
	farCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "Far", APIKey: "far-key", APISecret: "far-secret"})
	if err != nil {
		t.Fatalf("CreateCredential far: %v", err)
	}
	if _, err := svc.UpdateCredential(context.Background(), tenant.ID, user.ID, farCred.ID, agentservice.UpdateCredentialInput{ExpiresAt: &far}); err != nil {
		t.Fatalf("UpdateCredential far expires_at: %v", err)
	}

	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/alerts?kind=credential_expiring&credential_expiry_window_days=3", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("credential expiry alerts status = %d body = %s", w.Code, w.Body.String())
	}
	var alerts agentservice.AdminAlerts
	if err := json.NewDecoder(w.Body).Decode(&alerts); err != nil {
		t.Fatalf("decode credential expiry alerts: %v", err)
	}
	if len(alerts.Items) != 1 || alerts.Items[0].Kind != "credential_expiring" || alerts.Items[0].CredentialID != cred.ID {
		t.Fatalf("unexpected credential expiry alert items: %#v", alerts.Items)
	}
	if len(alerts.CredentialAlerts) != 1 || alerts.CredentialAlerts[0].ID != cred.ID {
		t.Fatalf("unexpected credential alert list: %#v", alerts.CredentialAlerts)
	}
	if alerts.CredentialAlerts[0].APISecret != "" || alerts.CredentialAlerts[0].SecretDigest != "" || alerts.CredentialAlerts[0].APIKeyHash != "" {
		t.Fatalf("credential alert should be sanitized: %#v", alerts.CredentialAlerts[0])
	}
}

func TestGetAdminInsights(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	baseNow := time.Now().UTC()
	tenantHot, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Hot Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant hot: %v", err)
	}
	tenantCold, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Cold Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant cold: %v", err)
	}
	maxInstances := 5
	if _, err := svc.UpdateTenant(context.Background(), tenantHot.ID, agentservice.UpdateTenantInput{MaxInstances: &maxInstances}); err != nil {
		t.Fatalf("UpdateTenant quota: %v", err)
	}
	userHot, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenantHot.ID, Name: "Busy User", Email: "busy@example.com"})
	if err != nil {
		t.Fatalf("CreateUser hot: %v", err)
	}
	userCold, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenantCold.ID, Name: "Dormant User", Email: "dormant@example.com"})
	if err != nil {
		t.Fatalf("CreateUser cold: %v", err)
	}
	maxMessages := 5
	if _, err := svc.UpdateUser(context.Background(), tenantHot.ID, userHot.ID, agentservice.UpdateUserInput{MaxMessages: &maxMessages}); err != nil {
		t.Fatalf("UpdateUser quota: %v", err)
	}
	hotPrincipal := agentservice.Principal{TenantID: tenantHot.ID, UserID: userHot.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), hotPrincipal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig hot: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), hotPrincipal, agentservice.CreateInstanceInput{Name: "Busy Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess := agentservice.Session{ID: "sess_insights", TenantID: tenantHot.ID, UserID: userHot.ID, InstanceID: inst.ID, AgentID: "default", CreatedAt: baseNow.Add(-2 * time.Hour), UpdatedAt: baseNow.Add(-time.Hour)}
	if err := store.SaveSession(sess); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	for i := 0; i < 4; i++ {
		msgTime := baseNow.Add(-time.Duration(50-i) * time.Minute)
		if err := store.SaveMessage(agentservice.Message{ID: fmt.Sprintf("msg_insights_%d", i), TenantID: tenantHot.ID, UserID: userHot.ID, InstanceID: inst.ID, SessionID: sess.ID, Role: agentservice.MessageRoleUser, Content: "hello", CreatedAt: msgTime}); err != nil {
			t.Fatalf("SaveMessage %d: %v", i, err)
		}
	}
	completed := baseNow.Add(-20 * time.Minute)
	if err := store.SaveRun(agentservice.Run{ID: "run_insights_hot", TenantID: tenantHot.ID, UserID: userHot.ID, InstanceID: inst.ID, SessionID: sess.ID, Status: agentservice.RunStatusSucceeded, StartedAt: baseNow.Add(-25 * time.Minute), CompletedAt: &completed}); err != nil {
		t.Fatalf("SaveRun: %v", err)
	}
	if err := store.SaveAuditEvent(agentservice.AuditEvent{ID: "audit_insights", TenantID: tenantHot.ID, UserID: userHot.ID, ActorType: "admin", Action: "insights.viewed", ResourceType: "system", ResourceID: "insights", CreatedAt: baseNow.Add(-10 * time.Minute)}); err != nil {
		t.Fatalf("SaveAuditEvent: %v", err)
	}

	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/insights?inactive_for_days=30&limit=5", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("insights status = %d body = %s", w.Code, w.Body.String())
	}
	var out agentservice.AdminInsights
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode insights: %v", err)
	}
	if out.GeneratedAt.IsZero() || out.InactiveCutoff.IsZero() {
		t.Fatalf("expected timestamps in insights: %#v", out)
	}
	if len(out.TopTenants) == 0 || out.TopTenants[0].TenantID != tenantHot.ID {
		t.Fatalf("expected hot tenant to rank first: %#v", out.TopTenants)
	}
	foundInactive := false
	for _, item := range out.InactiveUsers {
		if item.UserID == userCold.ID {
			foundInactive = true
			if item.Reason == "" {
				t.Fatalf("expected inactive reason: %#v", item)
			}
		}
	}
	if !foundInactive {
		t.Fatalf("expected dormant user in inactive list: %#v", out.InactiveUsers)
	}
	foundPressure := false
	for _, item := range out.QuotaPressure {
		if item.Scope == "user" && item.UserID == userHot.ID && item.Metric == "messages" {
			foundPressure = true
			if item.PressureRatio < 0.8 {
				t.Fatalf("expected pressure ratio >= 0.8: %#v", item)
			}
		}
	}
	if !foundPressure {
		t.Fatalf("expected quota pressure item: %#v", out.QuotaPressure)
	}
}

func TestGetAdminInsightsRejectsInvalidQuery(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/insights?inactive_for_days=soon", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body = %s", w.Code, w.Body.String())
	}
}

func TestGetAdminOverview(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	now := time.Now().UTC()
	sess := agentservice.Session{ID: "sess_overview", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, AgentID: "default", CreatedAt: now, UpdatedAt: now}
	if err := store.SaveSession(sess); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	if err := store.SaveMessage(agentservice.Message{ID: "msg_overview_1", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Role: agentservice.MessageRoleUser, Content: "hello", CreatedAt: now.Add(time.Minute)}); err != nil {
		t.Fatalf("SaveMessage user: %v", err)
	}
	completed := now.Add(2 * time.Minute)
	if err := store.SaveRun(agentservice.Run{ID: "run_overview_1", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Status: agentservice.RunStatusSucceeded, StartedAt: now.Add(time.Minute), CompletedAt: &completed}); err != nil {
		t.Fatalf("SaveRun: %v", err)
	}
	if err := store.SaveAuditEvent(agentservice.AuditEvent{ID: "audit_custom", TenantID: tenant.ID, UserID: user.ID, ActorType: "admin", Action: "overview.checked", ResourceType: "system", ResourceID: "overview", CreatedAt: now.Add(3 * time.Minute)}); err != nil {
		t.Fatalf("SaveAuditEvent: %v", err)
	}
	activeCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "Active", APIKey: "overview-active", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential active: %v", err)
	}
	expiringAt := now.Add(48 * time.Hour)
	if _, err := svc.UpdateCredential(context.Background(), tenant.ID, user.ID, activeCred.ID, agentservice.UpdateCredentialInput{ExpiresAt: &expiringAt}); err != nil {
		t.Fatalf("UpdateCredential active expires_at: %v", err)
	}
	suspendedStatus := agentservice.CredentialStatusSuspended
	suspendedCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "Suspended", APIKey: "overview-suspended", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential suspended: %v", err)
	}
	if _, err := svc.UpdateCredential(context.Background(), tenant.ID, user.ID, suspendedCred.ID, agentservice.UpdateCredentialInput{Status: &suspendedStatus}); err != nil {
		t.Fatalf("UpdateCredential suspended: %v", err)
	}
	revokedCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "Revoked", APIKey: "overview-revoked", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential revoked: %v", err)
	}
	if _, err := svc.RevokeCredential(context.Background(), tenant.ID, user.ID, revokedCred.ID); err != nil {
		t.Fatalf("RevokeCredential: %v", err)
	}
	expiredCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "Expired", APIKey: "overview-expired", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential expired: %v", err)
	}
	expiredAt := now.Add(-time.Hour)
	if _, err := svc.UpdateCredential(context.Background(), tenant.ID, user.ID, expiredCred.ID, agentservice.UpdateCredentialInput{ExpiresAt: &expiredAt}); err != nil {
		t.Fatalf("UpdateCredential expired expires_at: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/overview", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("overview status = %d body = %s", w.Code, w.Body.String())
	}
	var overview agentservice.AdminOverview
	if err := json.NewDecoder(w.Body).Decode(&overview); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if overview.Tenants != 1 || overview.ActiveTenants != 1 || overview.Users != 1 || overview.ActiveUsers != 1 {
		t.Fatalf("unexpected tenant/user counts: %#v", overview)
	}
	if overview.Instances != 1 || overview.ReadyInstances != 1 || overview.Sessions != 1 || overview.Messages != 1 || overview.Runs != 1 {
		t.Fatalf("unexpected activity counts: %#v", overview)
	}
	if overview.RunsByStatus[agentservice.RunStatusSucceeded] != 1 || overview.AuditEvents == 0 {
		t.Fatalf("unexpected run/audit counts: %#v", overview)
	}
	if overview.Credentials != 4 || overview.ActiveCredentials != 2 || overview.SuspendedCredentials != 1 || overview.RevokedCredentials != 1 {
		t.Fatalf("unexpected credential status counts: %#v", overview)
	}
	if overview.ExpiringCredentials != 1 || overview.ExpiredCredentials != 1 {
		t.Fatalf("unexpected credential expiry counts: %#v", overview)
	}
	if overview.LastActivityAt == nil || overview.LastAuditAt == nil {
		t.Fatalf("expected last activity and last audit timestamps: %#v", overview)
	}
}

func TestTenantDeleteCheckReportsCountsAndBlockers(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, agentservice.CreateSessionInput{Title: "Demo"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "API", APIKey: "check-key", APISecret: "check-secret"}); err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}
	now := time.Now().UTC()
	if err := store.SaveMessage(agentservice.Message{ID: "msg_delete_check", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Role: agentservice.MessageRoleUser, Content: "hello", CreatedAt: now}); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	if err := store.SaveRun(agentservice.Run{ID: "run_delete_check", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Status: agentservice.RunStatusRunning, StartedAt: now}); err != nil {
		t.Fatalf("SaveRun: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+tenant.ID+"/delete-check", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("tenant delete-check status = %d body = %s", w.Code, w.Body.String())
	}
	var out agentservice.TenantDeleteCheck
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode tenant delete-check: %v", err)
	}
	if out.CanDelete {
		t.Fatalf("expected tenant delete-check to be blocked: %#v", out)
	}
	if out.Users != 1 || out.Credentials != 1 || out.Instances != 1 || out.Sessions != 1 || out.Messages != 1 || out.Runs != 1 {
		t.Fatalf("unexpected tenant delete counts: %#v", out)
	}
	if len(out.Blockers) != 1 || out.Blockers[0].RunID != "run_delete_check" {
		t.Fatalf("unexpected tenant blockers: %#v", out.Blockers)
	}
}

func TestUserDeleteCheckAllowsIdleUser(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, agentservice.CreateSessionInput{Title: "Demo"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "API", APIKey: "idle-check-key", APISecret: "idle-check-secret"}); err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}
	now := time.Now().UTC()
	if err := store.SaveMessage(agentservice.Message{ID: "msg_user_delete_check", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Role: agentservice.MessageRoleUser, Content: "hello", CreatedAt: now}); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	completed := now.Add(time.Minute)
	if err := store.SaveRun(agentservice.Run{ID: "run_user_delete_check", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Status: agentservice.RunStatusSucceeded, StartedAt: now, CompletedAt: &completed}); err != nil {
		t.Fatalf("SaveRun: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID+"/delete-check", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("user delete-check status = %d body = %s", w.Code, w.Body.String())
	}
	var out agentservice.UserDeleteCheck
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode user delete-check: %v", err)
	}
	if !out.CanDelete || len(out.Blockers) != 0 {
		t.Fatalf("expected user delete-check to allow deletion: %#v", out)
	}
	if out.Credentials != 1 || out.Instances != 1 || out.Sessions != 1 || out.Messages != 1 || out.Runs != 1 {
		t.Fatalf("unexpected user delete counts: %#v", out)
	}
}

func TestTenantRetirePlanReturnsDeleteCheckAndScopedExport(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, agentservice.CreateSessionInput{Title: "Demo"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	now := time.Now().UTC()
	if err := store.SaveMessage(agentservice.Message{ID: "msg_retire_plan", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Role: agentservice.MessageRoleUser, Content: "hello", CreatedAt: now}); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	completed := now.Add(time.Minute)
	if err := store.SaveRun(agentservice.Run{ID: "run_retire_plan", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Status: agentservice.RunStatusSucceeded, StartedAt: now, CompletedAt: &completed}); err != nil {
		t.Fatalf("SaveRun: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+tenant.ID+"/retire-plan?include_audit=false", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("tenant retire-plan status = %d body = %s", w.Code, w.Body.String())
	}
	var out agentservice.TenantRetirePlan
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode tenant retire-plan: %v", err)
	}
	if out.DeleteCheck.TenantID != tenant.ID || out.Export.Scope != "tenant" || out.Export.TenantID != tenant.ID {
		t.Fatalf("unexpected tenant retire-plan payload: %#v", out)
	}
	if out.Export.IncludeAudit {
		t.Fatalf("expected include_audit=false to be respected: %#v", out.Export)
	}
	if len(out.Export.Users) != 1 || out.Export.Users[0].User.ID != user.ID {
		t.Fatalf("unexpected tenant retire export users: %#v", out.Export.Users)
	}
}

func TestUserRetirePlanReturnsScopedExport(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user1, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User1"})
	if err != nil {
		t.Fatalf("CreateUser1: %v", err)
	}
	user2, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User2"})
	if err != nil {
		t.Fatalf("CreateUser2: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user1.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, agentservice.CreateSessionInput{Title: "Demo"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	now := time.Now().UTC()
	if err := store.SaveMessage(agentservice.Message{ID: "msg_user_retire_plan", TenantID: tenant.ID, UserID: user1.ID, InstanceID: inst.ID, SessionID: sess.ID, Role: agentservice.MessageRoleUser, Content: "hello", CreatedAt: now}); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user1.ID+"/retire-plan?include_messages=true", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("user retire-plan status = %d body = %s", w.Code, w.Body.String())
	}
	var out agentservice.UserRetirePlan
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode user retire-plan: %v", err)
	}
	if out.DeleteCheck.UserID != user1.ID || out.Export.Scope != "user" || out.Export.UserID != user1.ID {
		t.Fatalf("unexpected user retire-plan payload: %#v", out)
	}
	if len(out.Export.Users) != 1 || out.Export.Users[0].User.ID != user1.ID {
		t.Fatalf("expected only target user in export: %#v", out.Export.Users)
	}
	if len(out.Export.Users) == 1 && out.Export.Users[0].User.ID == user2.ID {
		t.Fatalf("unexpected second user in retire export: %#v", out.Export.Users)
	}
}

func TestDeleteTenantRequiresExplicitConfirmation(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/admin/tenants/"+tenant.ID, nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body = %s", w.Code, w.Body.String())
	}
	if _, err := svc.GetTenant(context.Background(), tenant.ID); err != nil {
		t.Fatalf("tenant should still exist: %v", err)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/admin/tenants/"+tenant.ID+"?confirm=true", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 after confirm, got %d body = %s", w.Code, w.Body.String())
	}
	if _, err := svc.GetTenant(context.Background(), tenant.ID); err == nil {
		t.Fatalf("expected tenant deleted after confirm")
	}
}

func TestDeleteUserRequiresExplicitConfirmation(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID, nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body = %s", w.Code, w.Body.String())
	}
	if _, err := svc.GetUser(context.Background(), tenant.ID, user.ID); err != nil {
		t.Fatalf("user should still exist: %v", err)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID+"?confirm=true", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 after confirm, got %d body = %s", w.Code, w.Body.String())
	}
	if _, err := svc.GetUser(context.Background(), tenant.ID, user.ID); err == nil {
		t.Fatalf("expected user deleted after confirm")
	}
}

func TestProtectedTenantDeleteCheckAndDeleteBlocked(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant", DeleteProtected: true, DeleteProtectionReason: "managed by platform"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+tenant.ID+"/delete-check", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("tenant protected delete-check status = %d body = %s", w.Code, w.Body.String())
	}
	var out agentservice.TenantDeleteCheck
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode tenant protected delete-check: %v", err)
	}
	if out.CanDelete || !out.DeleteProtected || out.DeleteProtectionReason != "managed by platform" {
		t.Fatalf("unexpected protected tenant delete-check: %#v", out)
	}
	if len(out.Blockers) == 0 || out.Blockers[0].Kind != "delete_protected" {
		t.Fatalf("expected delete_protected blocker: %#v", out.Blockers)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/admin/tenants/"+tenant.ID+"?confirm=true", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 for protected tenant delete, got %d body = %s", w.Code, w.Body.String())
	}
}

func TestProtectedUserBlocksUserAndTenantDelete(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User", DeleteProtected: true, DeleteProtectionReason: "billing owner"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID+"/delete-check", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("protected user delete-check status = %d body = %s", w.Code, w.Body.String())
	}
	var userCheck agentservice.UserDeleteCheck
	if err := json.NewDecoder(w.Body).Decode(&userCheck); err != nil {
		t.Fatalf("decode protected user delete-check: %v", err)
	}
	if userCheck.CanDelete || !userCheck.DeleteProtected || userCheck.DeleteProtectionReason != "billing owner" {
		t.Fatalf("unexpected protected user delete-check: %#v", userCheck)
	}
	if len(userCheck.Blockers) == 0 || userCheck.Blockers[0].Kind != "delete_protected" {
		t.Fatalf("expected delete_protected user blocker: %#v", userCheck.Blockers)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+tenant.ID+"/delete-check", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("tenant delete-check with protected user status = %d body = %s", w.Code, w.Body.String())
	}
	var tenantCheck agentservice.TenantDeleteCheck
	if err := json.NewDecoder(w.Body).Decode(&tenantCheck); err != nil {
		t.Fatalf("decode tenant delete-check with protected user: %v", err)
	}
	if tenantCheck.CanDelete {
		t.Fatalf("expected tenant delete-check to be blocked by protected user: %#v", tenantCheck)
	}
	found := false
	for _, blocker := range tenantCheck.Blockers {
		if blocker.Kind == "delete_protected" && blocker.UserID == user.ID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected protected user blocker in tenant delete-check: %#v", tenantCheck.Blockers)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID+"?confirm=true", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 for protected user delete, got %d body = %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/admin/tenants/"+tenant.ID+"?confirm=true", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 for tenant delete blocked by protected user, got %d body = %s", w.Code, w.Body.String())
	}
}

func TestForceDeleteProtectedUserRequiresAdminSecretConfirmation(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "Legacy User", DeleteProtected: true, DeleteProtectionReason: "legacy platform binding"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID+"?confirm=true&force=true", strings.NewReader(`{"admin_secret":"wrong"}`))
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong force secret, got %d body = %s", w.Code, w.Body.String())
	}
	if _, err := svc.GetUser(context.Background(), tenant.ID, user.ID); err != nil {
		t.Fatalf("user should still exist after wrong force secret: %v", err)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID+"?confirm=true&force=true", strings.NewReader(`{"admin_secret":"admin-secret"}`))
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for force delete, got %d body = %s", w.Code, w.Body.String())
	}
	if _, err := svc.GetUser(context.Background(), tenant.ID, user.ID); err == nil {
		t.Fatalf("expected protected user deleted after force confirmation")
	}
}

func TestForceDeleteProtectedTenantDeletesProtectedUsers(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Protected Tenant", DeleteProtected: true, DeleteProtectionReason: "legacy platform tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "Protected User", DeleteProtected: true, DeleteProtectionReason: "legacy platform user"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/admin/tenants/"+tenant.ID+"?confirm=true&force=true", strings.NewReader(`{"admin_secret":"wrong"}`))
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong tenant force secret, got %d body = %s", w.Code, w.Body.String())
	}
	if _, err := svc.GetTenant(context.Background(), tenant.ID); err != nil {
		t.Fatalf("tenant should still exist after wrong force secret: %v", err)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/admin/tenants/"+tenant.ID+"?confirm=true&force=true", strings.NewReader(`{"admin_secret":"admin-secret"}`))
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for force tenant delete, got %d body = %s", w.Code, w.Body.String())
	}
	if _, err := svc.GetUser(context.Background(), tenant.ID, user.ID); err == nil {
		t.Fatalf("expected protected user deleted with tenant")
	}
	if _, err := svc.GetTenant(context.Background(), tenant.ID); err == nil {
		t.Fatalf("expected protected tenant deleted after force confirmation")
	}
}

func TestAdminCanListTenantsAndUsers(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest("GET", "/api/v1/admin/tenants", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list tenants status = %d body = %s", w.Code, w.Body.String())
	}
	var tenants struct {
		Items      []agentservice.Tenant `json:"items"`
		Limit      int                   `json:"limit"`
		HasMore    bool                  `json:"has_more"`
		NextBefore string                `json:"next_before"`
	}
	if err := json.NewDecoder(w.Body).Decode(&tenants); err != nil {
		t.Fatalf("decode tenants: %v", err)
	}
	if len(tenants.Items) != 1 || tenants.Items[0].ID != tenant.ID {
		t.Fatalf("tenants = %#v", tenants.Items)
	}
	if tenants.Limit != defaultPageLimit || tenants.HasMore || tenants.NextBefore != "" {
		t.Fatalf("unexpected tenant page meta: %#v", tenants)
	}

	req = httptest.NewRequest("GET", "/api/v1/admin/tenants/"+tenant.ID+"/users", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list users status = %d body = %s", w.Code, w.Body.String())
	}
	var users struct {
		Items      []agentservice.User `json:"items"`
		Limit      int                 `json:"limit"`
		HasMore    bool                `json:"has_more"`
		NextBefore string              `json:"next_before"`
	}
	if err := json.NewDecoder(w.Body).Decode(&users); err != nil {
		t.Fatalf("decode users: %v", err)
	}
	if len(users.Items) != 1 || users.Items[0].ID != user.ID {
		t.Fatalf("users = %#v", users.Items)
	}
	if users.Limit != defaultPageLimit || users.HasMore || users.NextBefore != "" {
		t.Fatalf("unexpected user page meta: %#v", users)
	}
}

func TestAdminListTenantsSupportsFilters(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	alpha, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Alpha Team"})
	if err != nil {
		t.Fatalf("CreateTenant alpha: %v", err)
	}
	beta, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Beta Team"})
	if err != nil {
		t.Fatalf("CreateTenant beta: %v", err)
	}
	disabled := agentservice.TenantStatusDisabled
	if _, err := svc.UpdateTenant(context.Background(), beta.ID, agentservice.UpdateTenantInput{Status: &disabled}); err != nil {
		t.Fatalf("UpdateTenant beta: %v", err)
	}

	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants?status=disabled", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list tenants by status = %d body = %s", w.Code, w.Body.String())
	}
	var byStatus struct {
		Items []agentservice.Tenant `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&byStatus); err != nil {
		t.Fatalf("decode byStatus: %v", err)
	}
	if len(byStatus.Items) != 1 || byStatus.Items[0].ID != beta.ID {
		t.Fatalf("unexpected tenants by status: %#v", byStatus.Items)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants?name=alpha", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list tenants by name = %d body = %s", w.Code, w.Body.String())
	}
	var byName struct {
		Items []agentservice.Tenant `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&byName); err != nil {
		t.Fatalf("decode byName: %v", err)
	}
	if len(byName.Items) != 1 || byName.Items[0].ID != alpha.ID {
		t.Fatalf("unexpected tenants by name: %#v", byName.Items)
	}
}

func TestAdminListAllUsersAcrossTenantsSupportsFilters(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenantA, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant A"})
	if err != nil {
		t.Fatalf("CreateTenant A: %v", err)
	}
	tenantB, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant B"})
	if err != nil {
		t.Fatalf("CreateTenant B: %v", err)
	}
	userA, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenantA.ID, Name: "Alpha User", Email: "alpha@example.com"})
	if err != nil {
		t.Fatalf("CreateUser A: %v", err)
	}
	userB, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenantB.ID, Name: "Beta User", Email: "beta@example.com"})
	if err != nil {
		t.Fatalf("CreateUser B: %v", err)
	}
	disabled := agentservice.UserStatusDisabled
	if _, err := svc.UpdateUser(context.Background(), tenantB.ID, userB.ID, agentservice.UpdateUserInput{Status: &disabled}); err != nil {
		t.Fatalf("UpdateUser B: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/users?name=alpha", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list all users by name status = %d body = %s", w.Code, w.Body.String())
	}
	var byName struct {
		Items []agentservice.User `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&byName); err != nil {
		t.Fatalf("decode byName: %v", err)
	}
	if len(byName.Items) != 1 || byName.Items[0].ID != userA.ID {
		t.Fatalf("unexpected all-users name filter: %#v", byName.Items)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/users?status=disabled", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list all users by status = %d body = %s", w.Code, w.Body.String())
	}
	var byStatus struct {
		Items []agentservice.User `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&byStatus); err != nil {
		t.Fatalf("decode byStatus: %v", err)
	}
	if len(byStatus.Items) != 1 || byStatus.Items[0].ID != userB.ID {
		t.Fatalf("unexpected all-users status filter: %#v", byStatus.Items)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/users?tenant_id="+tenantA.ID, nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list all users by tenant = %d body = %s", w.Code, w.Body.String())
	}
	var byTenant struct {
		Items []agentservice.User `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&byTenant); err != nil {
		t.Fatalf("decode byTenant: %v", err)
	}
	if len(byTenant.Items) != 1 || byTenant.Items[0].TenantID != tenantA.ID {
		t.Fatalf("unexpected all-users tenant filter: %#v", byTenant.Items)
	}
}

func TestAdminListAllUsersRejectsInvalidStatus(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/users?status=paused", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body = %s", w.Code, w.Body.String())
	}
}

func TestAdminListUsersSupportsFilters(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	alpha, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "Alpha User", Email: "alpha@example.com"})
	if err != nil {
		t.Fatalf("CreateUser alpha: %v", err)
	}
	beta, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "Beta User", Email: "beta@example.com"})
	if err != nil {
		t.Fatalf("CreateUser beta: %v", err)
	}
	disabled := agentservice.UserStatusDisabled
	if _, err := svc.UpdateUser(context.Background(), tenant.ID, beta.ID, agentservice.UpdateUserInput{Status: &disabled}); err != nil {
		t.Fatalf("UpdateUser beta: %v", err)
	}

	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+tenant.ID+"/users?status=disabled", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list users by status = %d body = %s", w.Code, w.Body.String())
	}
	var byStatus struct {
		Items []agentservice.User `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&byStatus); err != nil {
		t.Fatalf("decode byStatus: %v", err)
	}
	if len(byStatus.Items) != 1 || byStatus.Items[0].ID != beta.ID {
		t.Fatalf("unexpected users by status: %#v", byStatus.Items)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+tenant.ID+"/users?name=alpha", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list users by name = %d body = %s", w.Code, w.Body.String())
	}
	var byName struct {
		Items []agentservice.User `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&byName); err != nil {
		t.Fatalf("decode byName: %v", err)
	}
	if len(byName.Items) != 1 || byName.Items[0].ID != alpha.ID {
		t.Fatalf("unexpected users by name: %#v", byName.Items)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+tenant.ID+"/users?email=alpha@example.com", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list users by email = %d body = %s", w.Code, w.Body.String())
	}
	var byEmail struct {
		Items []agentservice.User `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&byEmail); err != nil {
		t.Fatalf("decode byEmail: %v", err)
	}
	if len(byEmail.Items) != 1 || byEmail.Items[0].ID != alpha.ID {
		t.Fatalf("unexpected users by email: %#v", byEmail.Items)
	}
}

func TestMetricsEndpoint(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	readyInst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Ready Instance"})
	if err != nil {
		t.Fatalf("CreateInstance ready: %v", err)
	}
	unreadyUser, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "Unready User"})
	if err != nil {
		t.Fatalf("CreateUser unready: %v", err)
	}
	now := time.Now().UTC()
	metricExpiringCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "Metric Expiring", APIKey: "metric-expiring", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential metric expiring: %v", err)
	}
	metricExpiringAt := now.Add(48 * time.Hour)
	if _, err := svc.UpdateCredential(context.Background(), tenant.ID, user.ID, metricExpiringCred.ID, agentservice.UpdateCredentialInput{ExpiresAt: &metricExpiringAt}); err != nil {
		t.Fatalf("UpdateCredential metric expiring: %v", err)
	}
	metricExpiredCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "Metric Expired", APIKey: "metric-expired", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential metric expired: %v", err)
	}
	metricExpiredAt := now.Add(-time.Hour)
	if _, err := svc.UpdateCredential(context.Background(), tenant.ID, user.ID, metricExpiredCred.ID, agentservice.UpdateCredentialInput{ExpiresAt: &metricExpiredAt}); err != nil {
		t.Fatalf("UpdateCredential metric expired: %v", err)
	}
	metricSuspendedStatus := agentservice.CredentialStatusSuspended
	metricSuspendedCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "Metric Suspended", APIKey: "metric-suspended", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential metric suspended: %v", err)
	}
	if _, err := svc.UpdateCredential(context.Background(), tenant.ID, user.ID, metricSuspendedCred.ID, agentservice.UpdateCredentialInput{Status: &metricSuspendedStatus}); err != nil {
		t.Fatalf("UpdateCredential metric suspended: %v", err)
	}
	metricRevokedCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "Metric Revoked", APIKey: "metric-revoked", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential metric revoked: %v", err)
	}
	if _, err := svc.RevokeCredential(context.Background(), tenant.ID, user.ID, metricRevokedCred.ID); err != nil {
		t.Fatalf("RevokeCredential metric revoked: %v", err)
	}
	unreadyInst := agentservice.Instance{ID: "inst_unready_metric", TenantID: tenant.ID, UserID: unreadyUser.ID, Name: "Unready Instance", Status: agentservice.InstanceStatusReady, RuntimeDir: filepath.Join(t.TempDir(), "missing-runtime"), DataDir: filepath.Join(t.TempDir(), "missing-data"), Workspace: filepath.Join(t.TempDir(), "missing-workspace"), CreatedAt: now, UpdatedAt: now}
	if err := store.SaveInstance(unreadyInst); err != nil {
		t.Fatalf("SaveInstance unready: %v", err)
	}
	if err := store.SaveRun(agentservice.Run{ID: "run_waiting_metric", TenantID: tenant.ID, UserID: user.ID, InstanceID: readyInst.ID, SessionID: "sess_waiting_metric", Status: agentservice.RunStatusSucceeded, ResponseSource: "ask_user", WaitingForUser: true, StartedAt: now}); err != nil {
		t.Fatalf("SaveRun waiting: %v", err)
	}
	if err := store.SaveRun(agentservice.Run{ID: "run_failed_metric", TenantID: tenant.ID, UserID: user.ID, InstanceID: readyInst.ID, SessionID: "sess_failed_metric", Status: agentservice.RunStatusFailed, Error: "boom", StartedAt: now.Add(time.Second)}); err != nil {
		t.Fatalf("SaveRun failed: %v", err)
	}
	if err := store.SaveAuditEvent(agentservice.AuditEvent{ID: "audit_run_succeeded_metric", TenantID: tenant.ID, UserID: user.ID, Action: "run.succeeded", ResourceType: "run", ResourceID: "run_ok_metric", CreatedAt: now.Add(2 * time.Second)}); err != nil {
		t.Fatalf("SaveAuditEvent run.succeeded: %v", err)
	}
	if err := store.SaveAuditEvent(agentservice.AuditEvent{ID: "audit_run_failed_metric", TenantID: tenant.ID, UserID: user.ID, Action: "run.failed", ResourceType: "run", ResourceID: "run_failed_metric", CreatedAt: now.Add(3 * time.Second)}); err != nil {
		t.Fatalf("SaveAuditEvent run.failed: %v", err)
	}
	metricJob := server.jobs.createUserJob("skill.import", principal, func(ctx context.Context) (any, error) {
		return map[string]string{"status": "ok"}, nil
	})
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		job, ok := server.jobs.getUserJob(metricJob.ID, principal)
		if ok && job.Status == asyncJobStatusSucceeded {
			break
		}
	}
	if err := svc.RecordTokenAuthFailure(context.Background(), "metric-key", "203.0.113.10", "unauthorized"); err != nil {
		t.Fatalf("RecordTokenAuthFailure: %v", err)
	}
	if err := svc.RecordTokenRateLimit(context.Background(), "metric-key", "203.0.113.10"); err != nil {
		t.Fatalf("RecordTokenRateLimit: %v", err)
	}
	if err := store.SaveAuditEvent(agentservice.AuditEvent{ID: "audit_admin_auth_failed_metric", ActorType: "admin", Action: "admin.auth_failed", ResourceType: "admin_auth", ResourceID: "/api/v1/admin/runtime/status", CreatedAt: now.Add(4 * time.Second)}); err != nil {
		t.Fatalf("SaveAuditEvent admin.auth_failed: %v", err)
	}
	if err := store.SaveAuditEvent(agentservice.AuditEvent{ID: "audit_admin_owner_denied_metric", ActorType: "admin", Action: "admin.owner_required_failed", ResourceType: "admin_authorization", ResourceID: "/api/v1/admin/sandbox/switch", CreatedAt: now.Add(5 * time.Second)}); err != nil {
		t.Fatalf("SaveAuditEvent admin.owner_required_failed: %v", err)
	}
	if err := store.SaveAuditEvent(agentservice.AuditEvent{ID: "audit_admin_login_failed_metric", ActorType: "admin", Action: "admin.login_failed", ResourceType: "admin_user", ResourceID: "admin", CreatedAt: now.Add(6 * time.Second)}); err != nil {
		t.Fatalf("SaveAuditEvent admin.login_failed: %v", err)
	}
	if err := store.SaveAuditEvent(agentservice.AuditEvent{ID: "audit_admin_login_rate_limited_metric", ActorType: "admin", Action: "admin.login_rate_limited", ResourceType: "admin_user", ResourceID: "admin", CreatedAt: now.Add(7 * time.Second)}); err != nil {
		t.Fatalf("SaveAuditEvent admin.login_rate_limited: %v", err)
	}
	if err := store.SaveAuditEvent(agentservice.AuditEvent{ID: "audit_admin_password_change_failed_metric", ActorType: "admin", Action: "admin.password_change_failed", ResourceType: "admin_user", ResourceID: "admin", CreatedAt: now.Add(8 * time.Second)}); err != nil {
		t.Fatalf("SaveAuditEvent admin.password_change_failed: %v", err)
	}
	// Exercise the shared Runtime collector independently of the legacy
	// overview counters so this transport test also protects tenant-hash
	// redaction and the Prometheus projection.
	svc.RuntimeMetrics().RecordTurnAdmitted(tenant.ID, 2*time.Millisecond)
	svc.RuntimeMetrics().RecordTurnFinished(tenant.ID, "succeeded")
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("metrics status = %d body = %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "# TYPE maclaw_metrics_up gauge") ||
		!strings.Contains(body, "maclaw_metrics_up 1") ||
		!strings.Contains(body, "maclaw_tenants_total 1") ||
		!strings.Contains(body, "maclaw_users_total 2") ||
		!strings.Contains(body, "maclaw_credentials_total 4") ||
		!strings.Contains(body, "maclaw_credentials_by_status{status=\"active\"} 2") ||
		!strings.Contains(body, "maclaw_credentials_by_status{status=\"suspended\"} 1") ||
		!strings.Contains(body, "maclaw_credentials_by_status{status=\"revoked\"} 1") ||
		!strings.Contains(body, "maclaw_credentials_expired_total 1") ||
		!strings.Contains(body, "maclaw_credentials_expiring_total 1") ||
		!strings.Contains(body, "maclaw_instances_unready_total 1") ||
		!strings.Contains(body, "maclaw_auth_token_failed_total 1") ||
		!strings.Contains(body, "maclaw_auth_token_rate_limited_total 1") ||
		!strings.Contains(body, "maclaw_admin_auth_failed_total 1") ||
		!strings.Contains(body, "maclaw_admin_owner_denied_total 1") ||
		!strings.Contains(body, "maclaw_admin_login_failed_total 1") ||
		!strings.Contains(body, "maclaw_admin_login_rate_limited_total 1") ||
		!strings.Contains(body, "maclaw_admin_password_change_failed_total 1") ||
		!strings.Contains(body, "maclaw_runs_waiting_for_user_total 1") ||
		!strings.Contains(body, "maclaw_runs_failed_total 1") ||
		!strings.Contains(body, "maclaw_run_succeeded_events_total 1") ||
		!strings.Contains(body, "maclaw_run_failed_events_total 1") ||
		!strings.Contains(body, "maclaw_async_jobs_total{status=\"succeeded\"} 1") ||
		!strings.Contains(body, "# TYPE maclaw_runtime_turns_admitted_total counter") ||
		!strings.Contains(body, "maclaw_runtime_active_runs 0") ||
		!strings.Contains(body, "maclaw_runtime_turns_admitted_total{tenant_hash=\"") ||
		strings.Contains(body, tenant.ID) {
		t.Fatalf("unexpected metrics body: %s", body)
	}
	if got := w.Header().Get("Content-Type"); !strings.Contains(got, "text/plain") {
		t.Fatalf("unexpected metrics content type: %s", got)
	}
	_ = unreadyInst
}
func TestReadyEndpoint(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("readyz status = %d body = %s", w.Code, w.Body.String())
	}
	var out map[string]string
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode readyz: %v", err)
	}
	if out["status"] != "ready" {
		t.Fatalf("unexpected readyz payload: %#v", out)
	}
}

func TestReadyEndpointReturnsUnavailableWhenDataRootMissing(t *testing.T) {
	dataRoot := t.TempDir()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: dataRoot, TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	// Close before deleting: the server recreates the data root at boot and
	// holds SQLite handles inside it, so the runtime-loss scenario starts
	// only once those handles are released.
	server.Close()
	if err := os.RemoveAll(dataRoot); err != nil {
		t.Fatalf("RemoveAll data root: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz missing data root status = %d body = %s", w.Code, w.Body.String())
	}
	var out map[string]string
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode not ready payload: %v", err)
	}
	if out["status"] != "not_ready" || out["error"] != "data root unavailable" {
		t.Fatalf("unexpected not ready payload: %#v", out)
	}
}

func TestReadyEndpointReturnsUnavailableWhenDataRootIsFile(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "not-a-dir")
	if err := os.WriteFile(dataRoot, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile data root file: %v", err)
	}
	_, err := agentservice.NewService(agentservice.Config{DataRoot: dataRoot, TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err == nil {
		t.Fatalf("expected NewService to reject file data root")
	}
}

func TestCheckReadyDataRootRejectsFilePath(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "not-a-dir")
	if err := os.WriteFile(dataRoot, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile data root file: %v", err)
	}
	if err := checkReadyDataRoot(dataRoot); err == nil || err.Error() != "data root is not a directory" {
		t.Fatalf("expected file data root to be rejected, got %v", err)
	}
}

func TestAdminSystemReadinessEndpoint(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/system/readiness", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("admin readiness status = %d body = %s", w.Code, w.Body.String())
	}
	var out readinessReport
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode admin readiness: %v", err)
	}
	if out.Status != "ready" || out.GeneratedAt.IsZero() || out.DataRoot == "" {
		t.Fatalf("unexpected readiness payload: %#v", out)
	}
	if len(out.Checks) < 4 {
		t.Fatalf("expected detailed checks, got %#v", out.Checks)
	}
	for _, check := range out.Checks {
		if check.Status != "pass" {
			t.Fatalf("expected all checks to pass, got %#v", out.Checks)
		}
	}
}

func TestAdminSystemReadinessEndpointReturnsUnavailableWhenDataRootMissing(t *testing.T) {
	dataRoot := t.TempDir()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: dataRoot, TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	// Close before deleting: the server recreates the data root at boot and
	// holds SQLite handles inside it, so the runtime-loss scenario starts
	// only once those handles are released.
	server.Close()
	if err := os.RemoveAll(dataRoot); err != nil {
		t.Fatalf("RemoveAll data root: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/system/readiness", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("admin readiness missing data root status = %d body = %s", w.Code, w.Body.String())
	}
	var out readinessReport
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode admin readiness unavailable: %v", err)
	}
	if out.Status != "not_ready" {
		t.Fatalf("unexpected readiness status: %#v", out)
	}
	failed := 0
	for _, check := range out.Checks {
		if check.Status == "fail" {
			failed++
		}
	}
	if failed == 0 {
		t.Fatalf("expected at least one failed check: %#v", out.Checks)
	}
}

func TestAdminSystemReadinessEndpointRequiresAdminSecret(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/system/readiness", nil)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d body = %s", w.Code, w.Body.String())
	}
}

func TestSystemEndpoints(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	for _, path := range []string{"/health", "/livez"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s status = %d body = %s", path, w.Code, w.Body.String())
		}
		// The payload carries a numeric protocol_version next to the
		// string fields, so it is decoded into a generic map.
		var out map[string]any
		if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		status, _ := out["status"].(string)
		if status == "" {
			t.Fatalf("missing status payload for %s: %#v", path, out)
		}
		if _, ok := out["data_root"]; ok {
			t.Fatalf("%s should not expose data_root: %#v", path, out)
		}
		if _, ok := out["path"]; ok {
			t.Fatalf("%s should not expose filesystem path: %#v", path, out)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/version", nil)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("/version status = %d body = %s", w.Code, w.Body.String())
	}
	var version map[string]any
	if err := json.NewDecoder(w.Body).Decode(&version); err != nil {
		t.Fatalf("decode /version: %v", err)
	}
	if build, _ := version["version"].(string); build == "" {
		t.Fatalf("unexpected version payload: %#v", version)
	}
}

func TestAdminCanCreateGeneratedCredentialOneTimeReveal(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	expiresAt := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)
	body := bytes.NewBufferString(fmt.Sprintf(`{"name":"Generated API","expires_at":"%s"}`, expiresAt.Format(time.RFC3339Nano)))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID+"/credentials", body)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create generated credential status = %d body = %s", w.Code, w.Body.String())
	}
	var created agentservice.Credential
	if err := json.NewDecoder(w.Body).Decode(&created); err != nil {
		t.Fatalf("decode generated credential: %v", err)
	}
	if !strings.HasPrefix(created.APIKey, "mck_") || !strings.HasPrefix(created.APISecret, "mcs_") {
		t.Fatalf("expected generated key and secret once, got %#v", created)
	}
	if created.ExpiresAt == nil || !created.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("expected create response to include expires_at %s, got %#v", expiresAt, created)
	}
	if _, err := svc.IssueToken(context.Background(), agentservice.IssueTokenInput{APIKey: created.APIKey, APISecret: created.APISecret}); err != nil {
		t.Fatalf("generated credential should issue token: %v", err)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID+"/credentials/"+created.ID, nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("get generated credential status = %d body = %s", w.Code, w.Body.String())
	}
	var fetched agentservice.Credential
	if err := json.NewDecoder(w.Body).Decode(&fetched); err != nil {
		t.Fatalf("decode fetched credential: %v", err)
	}
	if fetched.APISecret != "" || fetched.APIKey == created.APIKey || fetched.APIKeyHash != "" || fetched.SecretDigest != "" {
		t.Fatalf("expected fetched credential to be sanitized: %#v", fetched)
	}
	if fetched.ExpiresAt == nil || !fetched.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("expected fetched credential to preserve expires_at %s, got %#v", expiresAt, fetched)
	}
}

func TestAdminCanFilterCredentials(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	now := time.Now().UTC()
	expiringAt := now.Add(48 * time.Hour)
	expiredAt := now.Add(-time.Hour)
	expiringCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "Expiring", APIKey: "filter-expiring", APISecret: "secret", ExpiresAt: &expiringAt})
	if err != nil {
		t.Fatalf("CreateCredential expiring: %v", err)
	}
	expiredCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "Expired", APIKey: "filter-expired", APISecret: "secret", ExpiresAt: &expiredAt})
	if err != nil {
		t.Fatalf("CreateCredential expired: %v", err)
	}
	suspendedStatus := agentservice.CredentialStatusSuspended
	suspendedCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "Suspended", APIKey: "filter-suspended", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential suspended: %v", err)
	}
	if _, err := svc.UpdateCredential(context.Background(), tenant.ID, user.ID, suspendedCred.ID, agentservice.UpdateCredentialInput{Status: &suspendedStatus}); err != nil {
		t.Fatalf("UpdateCredential suspended: %v", err)
	}

	server := NewHTTPServer(svc, "admin-secret", nil)
	listCredentials := func(query string) []agentservice.Credential {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID+"/credentials"+query, nil)
		req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("list credentials %q status = %d body = %s", query, w.Code, w.Body.String())
		}
		var out struct {
			Items []agentservice.Credential `json:"items"`
		}
		if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
			t.Fatalf("decode credentials %q: %v", query, err)
		}
		return out.Items
	}
	if got := listCredentials("?status=suspended"); len(got) != 1 || got[0].ID != suspendedCred.ID {
		t.Fatalf("unexpected suspended filter result: %#v", got)
	}
	if got := listCredentials("?expired=true"); len(got) != 1 || got[0].ID != expiredCred.ID {
		t.Fatalf("unexpected expired filter result: %#v", got)
	}
	if got := listCredentials("?expiring=true"); len(got) != 1 || got[0].ID != expiringCred.ID {
		t.Fatalf("unexpected expiring filter result: %#v", got)
	}
	if got := listCredentials("?status=active&expired=false&expiring=false"); len(got) != 0 {
		t.Fatalf("unexpected active non-expiring/non-expired filter result: %#v", got)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID+"/credentials?status=paused", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid credential status filter status = %d body = %s", w.Code, w.Body.String())
	}
}
func TestAdminCanListAndRevokeCredentials(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	cred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "API", APIKey: "key", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}

	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest("GET", "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID+"/credentials", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list credentials status = %d body = %s", w.Code, w.Body.String())
	}
	var listed struct {
		Items      []agentservice.Credential `json:"items"`
		Limit      int                       `json:"limit"`
		HasMore    bool                      `json:"has_more"`
		NextBefore string                    `json:"next_before"`
	}
	if err := json.NewDecoder(w.Body).Decode(&listed); err != nil {
		t.Fatalf("decode credentials: %v", err)
	}
	if len(listed.Items) != 1 || listed.Items[0].ID != cred.ID || listed.Items[0].Status != agentservice.CredentialStatusActive {
		t.Fatalf("credentials = %#v", listed.Items)
	}
	if listed.Limit != defaultPageLimit || listed.HasMore || listed.NextBefore != "" {
		t.Fatalf("unexpected credential page meta: %#v", listed)
	}

	req = httptest.NewRequest("DELETE", "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID+"/credentials/"+cred.ID, bytes.NewReader(nil))
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("revoke credential status = %d body = %s", w.Code, w.Body.String())
	}
	if _, err := svc.IssueToken(context.Background(), agentservice.IssueTokenInput{APIKey: "key", APISecret: "secret"}); err == nil {
		t.Fatalf("expected revoked credential to reject token issuance")
	}

	otherCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "API-2", APIKey: "key-2", APISecret: "secret-2"})
	if err != nil {
		t.Fatalf("CreateCredential second: %v", err)
	}
	body := bytes.NewBufferString(`{"status":"suspended"}`)
	req = httptest.NewRequest("PATCH", "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID+"/credentials/"+otherCred.ID, body)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("suspend credential status = %d body = %s", w.Code, w.Body.String())
	}
	if _, err := svc.IssueToken(context.Background(), agentservice.IssueTokenInput{APIKey: "key-2", APISecret: "secret-2"}); err == nil {
		t.Fatalf("expected suspended credential to reject token issuance")
	}
	for _, tc := range []struct {
		action       string
		credentialID string
	}{
		{action: "admin.credential_revoked", credentialID: cred.ID},
		{action: "admin.credential_updated", credentialID: otherCred.ID},
	} {
		events, err := svc.ListAuditEvents(context.Background(), agentservice.ListAuditEventsInput{TenantID: tenant.ID, UserID: user.ID, Action: tc.action, ResourceType: "credential", ResourceID: tc.credentialID})
		if err != nil {
			t.Fatalf("ListAuditEvents %s: %v", tc.action, err)
		}
		if len(events) != 1 {
			t.Fatalf("expected one %s audit event, got %#v", tc.action, events)
		}
		if events[0].Metadata["tenant_id"] != tenant.ID || events[0].Metadata["user_id"] != user.ID || events[0].Metadata["api_key_prefix"] == "" {
			t.Fatalf("unexpected credential audit metadata: %#v", events[0].Metadata)
		}
	}
}

func TestAdminCredentialExpireViaPatch(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	cred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "API", APIKey: "expire-http-key", APISecret: "expire-http-secret"})
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}
	expiresAt := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	body := bytes.NewBufferString(fmt.Sprintf(`{"expires_at":"%s"}`, expiresAt))
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID+"/credentials/"+cred.ID, body)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expire credential patch status = %d body = %s", w.Code, w.Body.String())
	}
	if _, err := svc.IssueToken(context.Background(), agentservice.IssueTokenInput{APIKey: "expire-http-key", APISecret: "expire-http-secret"}); err == nil {
		t.Fatalf("expected expired credential to reject token issuance")
	}
	body = bytes.NewBufferString(`{"clear_expires_at":true}`)
	req = httptest.NewRequest(http.MethodPatch, "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID+"/credentials/"+cred.ID, body)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("clear expire credential patch status = %d body = %s", w.Code, w.Body.String())
	}
	if _, err := svc.IssueToken(context.Background(), agentservice.IssueTokenInput{APIKey: "expire-http-key", APISecret: "expire-http-secret"}); err != nil {
		t.Fatalf("expected cleared expiration to restore token issuance: %v", err)
	}
}
func TestAdminPaginationForTenantsUsersAndCredentials(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	createdTenants := make([]agentservice.Tenant, 0, 3)
	for i := 1; i <= 3; i++ {
		tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: fmt.Sprintf("Tenant %d", i)})
		if err != nil {
			t.Fatalf("CreateTenant %d: %v", i, err)
		}
		createdTenants = append(createdTenants, *tenant)
		time.Sleep(2 * time.Millisecond)
	}

	targetTenant := createdTenants[2]
	createdUsers := make([]agentservice.User, 0, 3)
	for i := 1; i <= 3; i++ {
		user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: targetTenant.ID, Name: fmt.Sprintf("User %d", i)})
		if err != nil {
			t.Fatalf("CreateUser %d: %v", i, err)
		}
		createdUsers = append(createdUsers, *user)
		time.Sleep(2 * time.Millisecond)
	}

	targetUser := createdUsers[2]
	createdCredentials := make([]agentservice.Credential, 0, 3)
	for i := 1; i <= 3; i++ {
		cred, err := svc.CreateCredential(ctx, agentservice.CreateCredentialInput{
			TenantID:  targetTenant.ID,
			UserID:    targetUser.ID,
			Name:      fmt.Sprintf("Cred %d", i),
			APIKey:    fmt.Sprintf("key-%d", i),
			APISecret: fmt.Sprintf("secret-%d", i),
		})
		if err != nil {
			t.Fatalf("CreateCredential %d: %v", i, err)
		}
		createdCredentials = append(createdCredentials, *cred)
		time.Sleep(2 * time.Millisecond)
	}

	server := NewHTTPServer(svc, "admin-secret", nil)

	var tenantsPage struct {
		Items      []agentservice.Tenant `json:"items"`
		Limit      int                   `json:"limit"`
		HasMore    bool                  `json:"has_more"`
		NextBefore string                `json:"next_before"`
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants?limit=2", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("tenant page status = %d body = %s", w.Code, w.Body.String())
	}
	if err := json.NewDecoder(w.Body).Decode(&tenantsPage); err != nil {
		t.Fatalf("decode tenant page: %v", err)
	}
	if tenantsPage.Limit != 2 || !tenantsPage.HasMore || tenantsPage.NextBefore == "" {
		t.Fatalf("unexpected tenant page meta: %#v", tenantsPage)
	}
	if len(tenantsPage.Items) != 2 || tenantsPage.Items[0].ID != createdTenants[1].ID || tenantsPage.Items[1].ID != createdTenants[2].ID {
		t.Fatalf("unexpected tenant page items: %#v", tenantsPage.Items)
	}

	var tenantTail struct {
		Items      []agentservice.Tenant `json:"items"`
		Limit      int                   `json:"limit"`
		HasMore    bool                  `json:"has_more"`
		NextBefore string                `json:"next_before"`
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants?limit=2&before="+url.QueryEscape(tenantsPage.NextBefore), nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("tenant tail status = %d body = %s", w.Code, w.Body.String())
	}
	if err := json.NewDecoder(w.Body).Decode(&tenantTail); err != nil {
		t.Fatalf("decode tenant tail: %v", err)
	}
	if tenantTail.HasMore || tenantTail.NextBefore != "" || len(tenantTail.Items) != 1 || tenantTail.Items[0].ID != createdTenants[0].ID {
		t.Fatalf("unexpected tenant tail: %#v", tenantTail)
	}

	var usersPage struct {
		Items      []agentservice.User `json:"items"`
		Limit      int                 `json:"limit"`
		HasMore    bool                `json:"has_more"`
		NextBefore string              `json:"next_before"`
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+targetTenant.ID+"/users?limit=2", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("user page status = %d body = %s", w.Code, w.Body.String())
	}
	if err := json.NewDecoder(w.Body).Decode(&usersPage); err != nil {
		t.Fatalf("decode user page: %v", err)
	}
	if usersPage.Limit != 2 || !usersPage.HasMore || usersPage.NextBefore == "" {
		t.Fatalf("unexpected user page meta: %#v", usersPage)
	}
	if len(usersPage.Items) != 2 || usersPage.Items[0].ID != createdUsers[1].ID || usersPage.Items[1].ID != createdUsers[2].ID {
		t.Fatalf("unexpected user page items: %#v", usersPage.Items)
	}

	var credentialsPage struct {
		Items      []agentservice.Credential `json:"items"`
		Limit      int                       `json:"limit"`
		HasMore    bool                      `json:"has_more"`
		NextBefore string                    `json:"next_before"`
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+targetTenant.ID+"/users/"+targetUser.ID+"/credentials?limit=2", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("credential page status = %d body = %s", w.Code, w.Body.String())
	}
	if err := json.NewDecoder(w.Body).Decode(&credentialsPage); err != nil {
		t.Fatalf("decode credential page: %v", err)
	}
	if credentialsPage.Limit != 2 || !credentialsPage.HasMore || credentialsPage.NextBefore == "" {
		t.Fatalf("unexpected credential page meta: %#v", credentialsPage)
	}
	if len(credentialsPage.Items) != 2 || credentialsPage.Items[0].ID != createdCredentials[1].ID || credentialsPage.Items[1].ID != createdCredentials[2].ID {
		t.Fatalf("unexpected credential page items: %#v", credentialsPage.Items)
	}
}

func TestAdminCanListAuditEvents(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	if err := store.SaveAuditEvent(agentservice.AuditEvent{ID: "audit_secret", TenantID: tenant.ID, UserID: user.ID, ActorType: "admin", Action: "secret.audit", ResourceType: "test", ResourceID: svc.DataRoot(), Metadata: map[string]string{"token": "audit-secret", "api_key": "audit-api-key", "path": svc.DataRoot()}, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatalf("SaveAuditEvent secret: %v", err)
	}

	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest("GET", "/api/v1/admin/audit-events?tenant_id="+tenant.ID+"&action=user.created", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list audit events status = %d body = %s", w.Code, w.Body.String())
	}
	var events struct {
		Items []agentservice.AuditEvent `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&events); err != nil {
		t.Fatalf("decode audit events: %v", err)
	}
	if len(events.Items) != 1 || events.Items[0].Action != "user.created" || events.Items[0].UserID != user.ID {
		t.Fatalf("audit events = %#v", events.Items)
	}
	if events.Items[0].ActorType != "admin" || events.Items[0].ResourceType != "user" {
		t.Fatalf("unexpected audit event = %#v", events.Items[0])
	}
	req = httptest.NewRequest("GET", "/api/v1/admin/audit-events?action=secret.audit", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list secret audit events status = %d body = %s", w.Code, w.Body.String())
	}
	var secretEvents struct {
		Items []agentservice.AuditEvent `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&secretEvents); err != nil {
		t.Fatalf("decode secret audit events: %v", err)
	}
	secretAuditJSON, err := json.Marshal(secretEvents.Items)
	if err != nil {
		t.Fatalf("marshal secret audit events: %v", err)
	}
	if len(secretEvents.Items) != 1 || strings.Contains(string(secretAuditJSON), "audit-secret") || strings.Contains(string(secretAuditJSON), "audit-api-key") || strings.Contains(string(secretAuditJSON), svc.DataRoot()) {
		t.Fatalf("expected redacted secret audit event, got %s", secretAuditJSON)
	}
	cred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "API", APIKey: "audit-filter-key", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}
	req = httptest.NewRequest("GET", "/api/v1/admin/audit-events?resource_id="+url.QueryEscape(cred.ID)+"&actor_type=admin", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list audit events by resource/actor status = %d body = %s", w.Code, w.Body.String())
	}
	var credentialEvents struct {
		Items []agentservice.AuditEvent `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&credentialEvents); err != nil {
		t.Fatalf("decode credential audit events: %v", err)
	}
	if len(credentialEvents.Items) != 1 || credentialEvents.Items[0].ResourceID != cred.ID || credentialEvents.Items[0].ActorType != "admin" || credentialEvents.Items[0].Action != "credential.created" {
		t.Fatalf("unexpected credential audit events = %#v", credentialEvents.Items)
	}
	base := time.Date(2026, 4, 28, 10, 0, 0, 0, time.UTC)
	if err := store.SaveAuditEvent(agentservice.AuditEvent{ID: "audit_window_old", TenantID: tenant.ID, UserID: user.ID, ActorType: "admin", Action: "window.old", ResourceType: "test", ResourceID: "old", CreatedAt: base}); err != nil {
		t.Fatalf("SaveAuditEvent old: %v", err)
	}
	if err := store.SaveAuditEvent(agentservice.AuditEvent{ID: "audit_window_mid", TenantID: tenant.ID, UserID: user.ID, ActorType: "admin", Action: "window.mid", ResourceType: "test", ResourceID: "mid", CreatedAt: base.Add(time.Hour)}); err != nil {
		t.Fatalf("SaveAuditEvent mid: %v", err)
	}
	if err := store.SaveAuditEvent(agentservice.AuditEvent{ID: "audit_window_new", TenantID: tenant.ID, UserID: user.ID, ActorType: "admin", Action: "window.new", ResourceType: "test", ResourceID: "new", CreatedAt: base.Add(2 * time.Hour)}); err != nil {
		t.Fatalf("SaveAuditEvent new: %v", err)
	}
	windowURL := "/api/v1/admin/audit-events?resource_type=test&since=" + url.QueryEscape(base.Add(30*time.Minute).Format(time.RFC3339Nano)) + "&until=" + url.QueryEscape(base.Add(90*time.Minute).Format(time.RFC3339Nano))
	req = httptest.NewRequest(http.MethodGet, windowURL, nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list audit events by time window status = %d body = %s", w.Code, w.Body.String())
	}
	var windowEvents struct {
		Items []agentservice.AuditEvent `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&windowEvents); err != nil {
		t.Fatalf("decode audit time window events: %v", err)
	}
	if len(windowEvents.Items) != 1 || windowEvents.Items[0].ID != "audit_window_mid" {
		t.Fatalf("unexpected audit time window events = %#v", windowEvents.Items)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/audit-events?since=not-time", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid audit since status = %d body = %s", w.Code, w.Body.String())
	}
}

func TestListRunsFiltersByStatus(t *testing.T) {
	store := agentservice.NewMemoryStore()
	dataRoot := t.TempDir()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: dataRoot, TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	_, err = svc.UpdateUserConfig(context.Background(), principal, testLLMConfig())
	if err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	now := time.Now().UTC()
	if err := store.SaveRun(agentservice.Run{ID: "run_1", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: "sess_1", Status: agentservice.RunStatusFailed, Error: "failed token=run-secret path=" + filepath.Join(dataRoot, "runs", "run_1.log"), Metadata: map[string]string{"api_secret": "run-meta-secret", "path": filepath.Join(dataRoot, "runs", "meta.json")}, StartedAt: now.Add(1 * time.Minute)}); err != nil {
		t.Fatalf("SaveRun failed: %v", err)
	}
	if err := store.SaveRun(agentservice.Run{ID: "run_2", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: "sess_2", Status: agentservice.RunStatusSucceeded, StartedAt: now.Add(2 * time.Minute)}); err != nil {
		t.Fatalf("SaveRun succeeded: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}

	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest("GET", "/api/v1/instances/"+inst.ID+"/runs?status=failed", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list runs status = %d body = %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, leaked := range []string{"run-secret", "run-meta-secret", dataRoot} {
		if strings.Contains(body, leaked) {
			t.Fatalf("expected list runs response to redact %q, got %s", leaked, body)
		}
	}
	var runs struct {
		Items []agentservice.Run `json:"items"`
	}
	if err := json.NewDecoder(strings.NewReader(body)).Decode(&runs); err != nil {
		t.Fatalf("decode runs: %v", err)
	}
	if len(runs.Items) != 1 || runs.Items[0].ID != "run_1" || runs.Items[0].Status != agentservice.RunStatusFailed {
		t.Fatalf("runs = %#v", runs.Items)
	}

	req = httptest.NewRequest("GET", "/api/v1/instances/"+inst.ID+"/runs/run_1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("get run status = %d body = %s", w.Code, w.Body.String())
	}
	body = w.Body.String()
	for _, leaked := range []string{"run-secret", "run-meta-secret", dataRoot} {
		if strings.Contains(body, leaked) {
			t.Fatalf("expected get run response to redact %q, got %s", leaked, body)
		}
	}
}

func TestListRunsFiltersByResponseSourceAndWaitingForUser(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	_, err = svc.UpdateUserConfig(context.Background(), principal, testLLMConfig())
	if err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	now := time.Now().UTC()
	if err := store.SaveRun(agentservice.Run{ID: "run_wait", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: "sess_1", Status: agentservice.RunStatusSucceeded, ResponseSource: "ask_user", WaitingForUser: true, StartedAt: now.Add(time.Minute)}); err != nil {
		t.Fatalf("SaveRun wait: %v", err)
	}
	if err := store.SaveRun(agentservice.Run{ID: "run_done", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: "sess_2", Status: agentservice.RunStatusSucceeded, ResponseSource: "assistant", WaitingForUser: false, StartedAt: now.Add(2 * time.Minute)}); err != nil {
		t.Fatalf("SaveRun done: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}

	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest("GET", "/api/v1/instances/"+inst.ID+"/runs?response_source=ask_user&waiting_for_user=true", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list runs status = %d body = %s", w.Code, w.Body.String())
	}
	var runs struct {
		Items []agentservice.Run `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&runs); err != nil {
		t.Fatalf("decode runs: %v", err)
	}
	if len(runs.Items) != 1 || runs.Items[0].ID != "run_wait" {
		t.Fatalf("runs = %#v", runs.Items)
	}
}

func TestListMessagesFiltersByRoleAndSince(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, agentservice.CreateSessionInput{Title: "Demo"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	base := time.Date(2026, 4, 24, 10, 0, 0, 0, time.UTC)
	if err := store.SaveMessage(agentservice.Message{ID: "msg_1", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Role: agentservice.MessageRoleUser, Content: "hello", CreatedAt: base.Add(1 * time.Minute)}); err != nil {
		t.Fatalf("SaveMessage msg_1: %v", err)
	}
	if err := store.SaveMessage(agentservice.Message{ID: "msg_2", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Role: agentservice.MessageRoleAssistant, Content: "hi", CreatedAt: base.Add(2 * time.Minute)}); err != nil {
		t.Fatalf("SaveMessage msg_2: %v", err)
	}
	if err := store.SaveMessage(agentservice.Message{ID: "msg_3", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Role: agentservice.MessageRoleAssistant, Content: "followup", CreatedAt: base.Add(3 * time.Minute)}); err != nil {
		t.Fatalf("SaveMessage msg_3: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest("GET", "/api/v1/instances/"+inst.ID+"/sessions/"+sess.ID+"/messages?role=assistant&since=2026-04-24T10:02:00Z", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list messages status = %d body = %s", w.Code, w.Body.String())
	}
	var messages struct {
		Items []agentservice.Message `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&messages); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	if len(messages.Items) != 2 || messages.Items[0].ID != "msg_2" || messages.Items[1].ID != "msg_3" {
		t.Fatalf("messages = %#v", messages.Items)
	}
}

func TestSanitizeConfigTestResultRedactsEndpointSecrets(t *testing.T) {
	dataRoot := t.TempDir()
	result := &agentservice.ConfigTestResult{
		Success:    false,
		Endpoint:   "https://user:pass@example.test/v1?api_key=secret-key&trace=ok",
		Error:      "failed with token=secret-token path=" + dataRoot,
		Message:    "see " + dataRoot,
		Validation: &agentservice.ConfigValidationResult{Issues: []agentservice.ConfigValidationIssue{{Key: dataRoot, Message: "api_secret=secret-validation path=" + dataRoot}}},
	}
	got := sanitizeConfigTestResultForAPI(dataRoot, result)
	body := fmt.Sprintf("%#v", got)
	for _, leaked := range []string{dataRoot, filepath.ToSlash(dataRoot), "secret-key", "secret-token", "secret-validation", "pass"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("expected config test result to redact %q, got %s", leaked, body)
		}
	}
	if !strings.Contains(got.Endpoint, "trace=ok") {
		t.Fatalf("expected benign endpoint query to remain, got %q", got.Endpoint)
	}
}
func TestSanitizeConfigValidationRedactsPathsAndSecrets(t *testing.T) {
	dataRoot := t.TempDir()
	validation := agentservice.ConfigValidationResult{Issues: []agentservice.ConfigValidationIssue{{Key: dataRoot, Message: "api_key=secret-value path=" + dataRoot}}}
	got := sanitizeConfigValidationForAPI(dataRoot, validation)
	body := fmt.Sprintf("%#v", got)
	if strings.Contains(body, dataRoot) || strings.Contains(body, "secret-value") {
		t.Fatalf("expected config validation to be redacted, got %s", body)
	}
}
func TestGetInstanceSummary(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	inst.ReadyReason = "runtime path=" + svc.DataRoot()
	if err := store.SaveInstance(*inst); err != nil {
		t.Fatalf("SaveInstance readiness reason: %v", err)
	}
	now := time.Now().UTC()
	sess1 := agentservice.Session{ID: "sess_1", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, AgentID: "default", Metadata: map[string]string{"pending_ask_user": "true"}, CreatedAt: now, UpdatedAt: now}
	sess2ArchivedAt := now.Add(2 * time.Minute)
	sess2 := agentservice.Session{ID: "sess_2", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, AgentID: "default", Archived: true, ArchivedAt: &sess2ArchivedAt, CreatedAt: now.Add(time.Minute), UpdatedAt: now.Add(3 * time.Minute)}
	if err := store.SaveSession(sess1); err != nil {
		t.Fatalf("SaveSession sess1: %v", err)
	}
	if err := store.SaveSession(sess2); err != nil {
		t.Fatalf("SaveSession sess2: %v", err)
	}
	if err := store.SaveMessage(agentservice.Message{ID: "msg_user", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess1.ID, Role: agentservice.MessageRoleUser, Content: "hello", CreatedAt: now.Add(4 * time.Minute)}); err != nil {
		t.Fatalf("SaveMessage user: %v", err)
	}
	if err := store.SaveMessage(agentservice.Message{ID: "msg_assistant", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess1.ID, Role: agentservice.MessageRoleAssistant, Content: "hi", CreatedAt: now.Add(5 * time.Minute)}); err != nil {
		t.Fatalf("SaveMessage assistant: %v", err)
	}
	completed := now.Add(7 * time.Minute)
	if err := store.SaveRun(agentservice.Run{ID: "run_wait", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess1.ID, Status: agentservice.RunStatusSucceeded, WaitingForUser: true, DurationMs: 60000, StartedAt: now.Add(6 * time.Minute), CompletedAt: &completed}); err != nil {
		t.Fatalf("SaveRun wait: %v", err)
	}
	if err := store.SaveRun(agentservice.Run{ID: "run_failed", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess2.ID, Status: agentservice.RunStatusFailed, StartedAt: now.Add(8 * time.Minute)}); err != nil {
		t.Fatalf("SaveRun failed: %v", err)
	}
	if err := store.SaveRun(agentservice.Run{ID: "run_live", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess1.ID, Status: agentservice.RunStatusRunning, StartedAt: now.Add(-time.Minute)}); err != nil {
		t.Fatalf("SaveRun live: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/instances/"+inst.ID+"/summary", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("summary status = %d body = %s", w.Code, w.Body.String())
	}
	var summary agentservice.InstanceSummary
	if err := json.NewDecoder(w.Body).Decode(&summary); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	if summary.InstanceID != inst.ID || summary.Sessions != 2 || summary.ArchivedSessions != 1 || summary.WaitingSessions != 1 {
		t.Fatalf("unexpected session summary: %#v", summary)
	}
	if summary.Messages != 2 || summary.UserMessages != 1 || summary.AssistantMessages != 1 {
		t.Fatalf("unexpected message summary: %#v", summary)
	}
	if summary.Runs != 3 || summary.WaitingRuns != 1 || summary.RunsByStatus[agentservice.RunStatusSucceeded] != 1 || summary.RunsByStatus[agentservice.RunStatusFailed] != 1 || summary.RunsByStatus[agentservice.RunStatusRunning] != 1 {
		t.Fatalf("unexpected run summary: %#v", summary)
	}
	// 60s from the finished run plus ~60s of elapsed time on the live one; the
	// failed run without a duration contributes nothing.
	if summary.TotalDurationMs < 110000 || summary.TotalDurationMs > 180000 {
		t.Fatalf("unexpected total duration: %d", summary.TotalDurationMs)
	}
	if summary.LastActivityAt == nil {
		t.Fatalf("expected last activity")
	}
	if strings.Contains(summary.ReadyReason, svc.DataRoot()) {
		t.Fatalf("expected summary ready_reason to be redacted: %#v", summary)
	}
}

func TestGetInstanceBootstrapRedactsLocalPaths(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance", Metadata: map[string]string{"note": "path=" + svc.DataRoot()}})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/instances/"+inst.ID+"/bootstrap", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("bootstrap status = %d body = %s", w.Code, w.Body.String())
	}
	var bootstrap agentservice.InstanceBootstrap
	if err := json.NewDecoder(w.Body).Decode(&bootstrap); err != nil {
		t.Fatalf("decode bootstrap: %v", err)
	}
	body := w.Body.String()
	if bootstrap.DataDir != "" || bootstrap.RuntimeDir != "" || bootstrap.WorkspaceDir != "" || bootstrap.ConversationStorePath != "" || bootstrap.ConfirmationStorePath != "" || strings.Contains(body, svc.DataRoot()) {
		t.Fatalf("expected bootstrap paths to be redacted, got %s", body)
	}
}

func TestGetTenantSummary(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user1, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User One", Email: "one@example.com"})
	if err != nil {
		t.Fatalf("CreateUser user1: %v", err)
	}
	user2, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User Two", Email: "two@example.com"})
	if err != nil {
		t.Fatalf("CreateUser user2: %v", err)
	}
	tenantInstanceLimit := 5
	tenantMessageLimit := 10
	if _, err := svc.UpdateTenant(context.Background(), tenant.ID, agentservice.UpdateTenantInput{MaxInstances: &tenantInstanceLimit, MaxMessages: &tenantMessageLimit}); err != nil {
		t.Fatalf("UpdateTenant quota: %v", err)
	}
	user1SessionLimit := 3
	user1MessageLimit := 4
	if _, err := svc.UpdateUser(context.Background(), tenant.ID, user1.ID, agentservice.UpdateUserInput{MaxSessions: &user1SessionLimit, MaxMessages: &user1MessageLimit}); err != nil {
		t.Fatalf("UpdateUser user1 quota: %v", err)
	}
	disabled := agentservice.UserStatusDisabled
	if _, err := svc.UpdateUser(context.Background(), tenant.ID, user2.ID, agentservice.UpdateUserInput{Status: &disabled}); err != nil {
		t.Fatalf("UpdateUser user2: %v", err)
	}
	principal1 := agentservice.Principal{TenantID: tenant.ID, UserID: user1.ID}
	principal2 := agentservice.Principal{TenantID: tenant.ID, UserID: user2.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal1, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig user1: %v", err)
	}
	if _, err := svc.UpdateUserConfig(context.Background(), principal2, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig user2: %v", err)
	}
	inst1, err := svc.CreateInstance(context.Background(), principal1, agentservice.CreateInstanceInput{Name: "Instance One"})
	if err != nil {
		t.Fatalf("CreateInstance user1: %v", err)
	}
	inst2, err := svc.CreateInstance(context.Background(), principal2, agentservice.CreateInstanceInput{Name: "Instance Two"})
	if err != nil {
		t.Fatalf("CreateInstance user2: %v", err)
	}
	if _, err := svc.StopInstance(context.Background(), principal2, inst2.ID); err != nil {
		t.Fatalf("StopInstance user2: %v", err)
	}
	base := time.Date(2026, 4, 25, 9, 0, 0, 0, time.UTC)
	for _, sess := range []agentservice.Session{
		{ID: "sess_1", TenantID: tenant.ID, UserID: user1.ID, InstanceID: inst1.ID, AgentID: "default", CreatedAt: base, UpdatedAt: base.Add(2 * time.Minute)},
		{ID: "sess_2", TenantID: tenant.ID, UserID: user2.ID, InstanceID: inst2.ID, AgentID: "default", CreatedAt: base.Add(3 * time.Minute), UpdatedAt: base.Add(4 * time.Minute)},
	} {
		if err := store.SaveSession(sess); err != nil {
			t.Fatalf("SaveSession %s: %v", sess.ID, err)
		}
	}
	for _, msg := range []agentservice.Message{
		{ID: "msg_1", TenantID: tenant.ID, UserID: user1.ID, InstanceID: inst1.ID, SessionID: "sess_1", Role: agentservice.MessageRoleUser, Content: "hello", CreatedAt: base.Add(5 * time.Minute)},
		{ID: "msg_2", TenantID: tenant.ID, UserID: user1.ID, InstanceID: inst1.ID, SessionID: "sess_1", Role: agentservice.MessageRoleAssistant, Content: "hi", CreatedAt: base.Add(6 * time.Minute)},
		{ID: "msg_3", TenantID: tenant.ID, UserID: user2.ID, InstanceID: inst2.ID, SessionID: "sess_2", Role: agentservice.MessageRoleUser, Content: "ping", CreatedAt: base.Add(7 * time.Minute)},
	} {
		if err := store.SaveMessage(msg); err != nil {
			t.Fatalf("SaveMessage %s: %v", msg.ID, err)
		}
	}
	completed := base.Add(9 * time.Minute)
	for _, run := range []agentservice.Run{
		{ID: "run_1", TenantID: tenant.ID, UserID: user1.ID, InstanceID: inst1.ID, SessionID: "sess_1", Status: agentservice.RunStatusSucceeded, StartedAt: base.Add(6 * time.Minute), CompletedAt: &completed},
		{ID: "run_2", TenantID: tenant.ID, UserID: user2.ID, InstanceID: inst2.ID, SessionID: "sess_2", Status: agentservice.RunStatusFailed, StartedAt: base.Add(8 * time.Minute)},
	} {
		if err := store.SaveRun(run); err != nil {
			t.Fatalf("SaveRun %s: %v", run.ID, err)
		}
	}
	credentialNow := time.Now().UTC()
	activeCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user1.ID, Name: "Active", APIKey: "summary-active", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential active: %v", err)
	}
	expiringAt := credentialNow.Add(48 * time.Hour)
	if _, err := svc.UpdateCredential(context.Background(), tenant.ID, user1.ID, activeCred.ID, agentservice.UpdateCredentialInput{ExpiresAt: &expiringAt}); err != nil {
		t.Fatalf("UpdateCredential active expires_at: %v", err)
	}
	suspendedStatus := agentservice.CredentialStatusSuspended
	suspendedCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user1.ID, Name: "Suspended", APIKey: "summary-suspended", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential suspended: %v", err)
	}
	if _, err := svc.UpdateCredential(context.Background(), tenant.ID, user1.ID, suspendedCred.ID, agentservice.UpdateCredentialInput{Status: &suspendedStatus}); err != nil {
		t.Fatalf("UpdateCredential suspended: %v", err)
	}
	revokedCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user1.ID, Name: "Revoked", APIKey: "summary-revoked", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential revoked: %v", err)
	}
	if _, err := svc.RevokeCredential(context.Background(), tenant.ID, user1.ID, revokedCred.ID); err != nil {
		t.Fatalf("RevokeCredential: %v", err)
	}
	expiredCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user2.ID, Name: "Expired", APIKey: "summary-expired", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential expired: %v", err)
	}
	expiredAt := credentialNow.Add(-time.Hour)
	if _, err := svc.UpdateCredential(context.Background(), tenant.ID, user2.ID, expiredCred.ID, agentservice.UpdateCredentialInput{ExpiresAt: &expiredAt}); err != nil {
		t.Fatalf("UpdateCredential expired expires_at: %v", err)
	}

	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+tenant.ID+"/summary", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("tenant summary status = %d body = %s", w.Code, w.Body.String())
	}
	var summary agentservice.TenantSummary
	if err := json.NewDecoder(w.Body).Decode(&summary); err != nil {
		t.Fatalf("decode tenant summary: %v", err)
	}
	if summary.TenantID != tenant.ID || summary.Users != 2 || summary.ActiveUsers != 1 || summary.DisabledUsers != 1 {
		t.Fatalf("unexpected tenant user summary: %#v", summary)
	}
	if summary.Instances != 2 || summary.ReadyInstances != 1 || summary.StoppedInstances != 1 {
		t.Fatalf("unexpected instance totals: %#v", summary)
	}
	if summary.Sessions != 2 || summary.Messages != 3 || summary.UserMessages != 2 || summary.AssistantMessages != 1 || summary.Runs != 2 {
		t.Fatalf("unexpected activity totals: %#v", summary)
	}
	if summary.RunsByStatus[agentservice.RunStatusSucceeded] != 1 || summary.RunsByStatus[agentservice.RunStatusFailed] != 1 {
		t.Fatalf("unexpected run statuses: %#v", summary)
	}
	if summary.Credentials != 4 || summary.ActiveCredentials != 2 || summary.SuspendedCredentials != 1 || summary.RevokedCredentials != 1 || summary.ExpiredCredentials != 1 || summary.ExpiringCredentials != 1 {
		t.Fatalf("unexpected credential totals: %#v", summary)
	}
	if len(summary.UserSummaries) != 2 || summary.LastActivityAt == nil {
		t.Fatalf("unexpected user breakdown: %#v", summary)
	}
	for _, userSummary := range summary.UserSummaries {
		if userSummary.DataDir != "" || strings.Contains(userSummary.DataDir, svc.DataRoot()) {
			t.Fatalf("expected tenant summary user data_dir to be redacted: %#v", userSummary)
		}
	}
	if summary.Quota.MaxInstances != 5 || summary.QuotaUsage.Instances.Limit != 5 || summary.QuotaUsage.Instances.Used != 2 {
		t.Fatalf("unexpected tenant quota snapshot: %#v", summary.QuotaUsage)
	}
	if summary.QuotaUsage.Instances.Remaining == nil || *summary.QuotaUsage.Instances.Remaining != 3 {
		t.Fatalf("unexpected tenant remaining instances: %#v", summary.QuotaUsage.Instances)
	}
	var user1Summary *agentservice.TenantUserSummary
	for i := range summary.UserSummaries {
		if summary.UserSummaries[i].UserID == user1.ID {
			user1Summary = &summary.UserSummaries[i]
			break
		}
	}
	if user1Summary == nil {
		t.Fatalf("missing user1 summary: %#v", summary.UserSummaries)
	}
	if user1Summary.Credentials != 3 || user1Summary.ActiveCredentials != 1 || user1Summary.SuspendedCredentials != 1 || user1Summary.RevokedCredentials != 1 || user1Summary.ExpiredCredentials != 0 || user1Summary.ExpiringCredentials != 1 {
		t.Fatalf("unexpected user1 credential summary: %#v", user1Summary)
	}
	if user1Summary.EffectiveQuota.MaxSessions != 3 || user1Summary.QuotaUsage.Sessions.Limit != 3 || user1Summary.QuotaUsage.Sessions.Used != 1 {
		t.Fatalf("unexpected user1 quota usage: %#v", user1Summary)
	}
	if user1Summary.QuotaUsage.Sessions.Remaining == nil || *user1Summary.QuotaUsage.Sessions.Remaining != 2 {
		t.Fatalf("unexpected user1 remaining sessions: %#v", user1Summary.QuotaUsage.Sessions)
	}
	if user1Summary.EffectiveQuota.MaxMessages != 4 || user1Summary.QuotaUsage.Messages.Remaining == nil || *user1Summary.QuotaUsage.Messages.Remaining != 2 {
		t.Fatalf("unexpected user1 message quota usage: %#v", user1Summary)
	}
}

func TestCreateInstanceReturnsTooManyRequestsWhenQuotaExceeded(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	one := 1
	if _, err := svc.UpdateUser(context.Background(), tenant.ID, user.ID, agentservice.UpdateUserInput{MaxInstances: &one}); err != nil {
		t.Fatalf("UpdateUser quota: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	body := `{"name":"first"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/instances", bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("first create instance status = %d body = %s", w.Code, w.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/instances", bytes.NewBufferString(`{"name":"second"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("second create instance status = %d body = %s", w.Code, w.Body.String())
	}
}
func TestGetUsageSummary(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	instanceLimit := 3
	sessionLimit := 4
	messageLimit := 5
	runLimit := 6
	if _, err := svc.UpdateUser(context.Background(), tenant.ID, user.ID, agentservice.UpdateUserInput{MaxInstances: &instanceLimit, MaxSessions: &sessionLimit, MaxMessages: &messageLimit, MaxRuns: &runLimit}); err != nil {
		t.Fatalf("UpdateUser quota: %v", err)
	}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	now := time.Now().UTC()
	sess := agentservice.Session{ID: "sess_1", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, AgentID: "default", CreatedAt: now, UpdatedAt: now}
	if err := store.SaveSession(sess); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	if err := store.SaveMessage(agentservice.Message{ID: "msg_user", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Role: agentservice.MessageRoleUser, Content: "hello", CreatedAt: now.Add(time.Minute)}); err != nil {
		t.Fatalf("SaveMessage user: %v", err)
	}
	if err := store.SaveMessage(agentservice.Message{ID: "msg_assistant", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Role: agentservice.MessageRoleAssistant, Content: "hi", CreatedAt: now.Add(2 * time.Minute)}); err != nil {
		t.Fatalf("SaveMessage assistant: %v", err)
	}
	completed := now.Add(3 * time.Minute)
	if err := store.SaveRun(agentservice.Run{ID: "run_1", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Status: agentservice.RunStatusSucceeded, StartedAt: now.Add(time.Minute), CompletedAt: &completed}); err != nil {
		t.Fatalf("SaveRun: %v", err)
	}
	activeCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "Usage Active", APIKey: "usage-active", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential active: %v", err)
	}
	expiringAt := now.Add(48 * time.Hour)
	if _, err := svc.UpdateCredential(context.Background(), tenant.ID, user.ID, activeCred.ID, agentservice.UpdateCredentialInput{ExpiresAt: &expiringAt}); err != nil {
		t.Fatalf("UpdateCredential active expires_at: %v", err)
	}
	suspendedStatus := agentservice.CredentialStatusSuspended
	suspendedCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "Usage Suspended", APIKey: "usage-suspended", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential suspended: %v", err)
	}
	if _, err := svc.UpdateCredential(context.Background(), tenant.ID, user.ID, suspendedCred.ID, agentservice.UpdateCredentialInput{Status: &suspendedStatus}); err != nil {
		t.Fatalf("UpdateCredential suspended: %v", err)
	}
	expiredCred, err := svc.CreateCredential(context.Background(), agentservice.CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "Usage Expired", APIKey: "usage-expired", APISecret: "secret"})
	if err != nil {
		t.Fatalf("CreateCredential expired: %v", err)
	}
	expiredAt := now.Add(-time.Hour)
	if _, err := svc.UpdateCredential(context.Background(), tenant.ID, user.ID, expiredCred.ID, agentservice.UpdateCredentialInput{ExpiresAt: &expiredAt}); err != nil {
		t.Fatalf("UpdateCredential expired expires_at: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}

	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest("GET", "/api/v1/usage/summary", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("usage summary status = %d body = %s", w.Code, w.Body.String())
	}
	var summary agentservice.UsageSummary
	if err := json.NewDecoder(w.Body).Decode(&summary); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	if summary.Instances != 1 || summary.Sessions != 1 || summary.Messages != 2 || summary.UserMessages != 1 || summary.AssistantMessages != 1 || summary.Runs != 1 {
		t.Fatalf("summary = %#v", summary)
	}
	if summary.RunsByStatus[agentservice.RunStatusSucceeded] != 1 || summary.LastActivityAt == nil {
		t.Fatalf("summary run status/last activity = %#v", summary)
	}
	if summary.Credentials != 3 || summary.ActiveCredentials != 2 || summary.SuspendedCredentials != 1 || summary.RevokedCredentials != 0 || summary.ExpiredCredentials != 1 || summary.ExpiringCredentials != 1 {
		t.Fatalf("unexpected usage credential counters: %#v", summary)
	}
	if summary.Quota.MaxInstances != 3 || summary.Quota.MaxMessages != 5 || summary.QuotaUsage.Messages.Limit != 5 || summary.QuotaUsage.Messages.Used != 2 {
		t.Fatalf("unexpected usage quota snapshot: %#v", summary)
	}
	if summary.QuotaUsage.Messages.Remaining == nil || *summary.QuotaUsage.Messages.Remaining != 3 {
		t.Fatalf("unexpected usage message remaining: %#v", summary.QuotaUsage.Messages)
	}
	if summary.QuotaUsage.Runs.Remaining == nil || *summary.QuotaUsage.Runs.Remaining != 5 {
		t.Fatalf("unexpected usage run remaining: %#v", summary.QuotaUsage.Runs)
	}
	if summary.DataDir != "" || strings.Contains(summary.DataDir, svc.DataRoot()) {
		t.Fatalf("expected usage summary data_dir to be redacted: %#v", summary)
	}
}

func TestPaginateMessagesReturnsNewestWindowChronologically(t *testing.T) {
	base := time.Date(2026, 4, 23, 10, 0, 0, 0, time.UTC)
	items := []agentservice.Message{
		{ID: "msg_1", CreatedAt: base.Add(1 * time.Minute)},
		{ID: "msg_2", CreatedAt: base.Add(2 * time.Minute)},
		{ID: "msg_3", CreatedAt: base.Add(3 * time.Minute)},
	}

	page, err := parsePageQuery(httptest.NewRequest("GET", "/messages?limit=2", nil))
	if err != nil {
		t.Fatalf("parsePageQuery: %v", err)
	}
	got, meta := paginateMessages(items, page)

	if len(got) != 2 || got[0].ID != "msg_2" || got[1].ID != "msg_3" {
		t.Fatalf("unexpected page: %#v", got)
	}
	if !meta.HasMore || meta.NextBefore != got[0].CreatedAt.Format(time.RFC3339Nano) {
		t.Fatalf("unexpected meta: %#v", meta)
	}
}

func TestPaginateIMAuditMessagesReturnsNewestFirst(t *testing.T) {
	base := time.Date(2026, 4, 23, 10, 0, 0, 0, time.UTC)
	items := []agentservice.IMAuditMessage{
		{Message: agentservice.Message{ID: "msg_3"}, CreatedAt: base.Add(3 * time.Minute)},
		{Message: agentservice.Message{ID: "msg_2"}, CreatedAt: base.Add(2 * time.Minute)},
		{Message: agentservice.Message{ID: "msg_1"}, CreatedAt: base.Add(1 * time.Minute)},
	}

	page, err := parsePageQuery(httptest.NewRequest("GET", "/im-audit/messages?limit=2", nil))
	if err != nil {
		t.Fatalf("parsePageQuery: %v", err)
	}
	got, meta := paginateIMAuditMessages(items, page)

	if len(got) != 2 || got[0].Message.ID != "msg_3" || got[1].Message.ID != "msg_2" {
		t.Fatalf("unexpected IM audit page: %#v", got)
	}
	if !meta.HasMore || meta.NextBefore != got[1].CreatedAt.Format(time.RFC3339Nano) {
		t.Fatalf("unexpected IM audit meta: %#v", meta)
	}
}

func TestCSVSafeCellEscapesSpreadsheetFormulas(t *testing.T) {
	cases := map[string]string{
		"=cmd":       "'=cmd",
		"+cmd":       "'+cmd",
		"-cmd":       "'-cmd",
		"@cmd":       "'@cmd",
		" \t=cmd":    "' \t=cmd",
		"plain text": "plain text",
		"":           "",
	}
	for in, want := range cases {
		if got := csvSafeCell(in); got != want {
			t.Fatalf("csvSafeCell(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParsePageQueryCapsLimitAndValidatesBefore(t *testing.T) {
	page, err := parsePageQuery(httptest.NewRequest("GET", "/instances?limit=999", nil))
	if err != nil {
		t.Fatalf("parsePageQuery: %v", err)
	}
	if page.Limit != maxPageLimit {
		t.Fatalf("limit = %d, want %d", page.Limit, maxPageLimit)
	}

	if _, err := parsePageQuery(httptest.NewRequest("GET", "/instances?before=not-time", nil)); err == nil {
		t.Fatalf("expected invalid before error")
	}
}

func TestParseSkillPageQueryAcceptsNameCursor(t *testing.T) {
	page, err := parseSkillPageQuery(httptest.NewRequest("GET", "/api/v1/skills?limit=2&before=bravo", nil))
	if err != nil {
		t.Fatalf("parseSkillPageQuery: %v", err)
	}
	if page.Limit != 2 || page.Before != "bravo" {
		t.Fatalf("skill page = %#v", page)
	}
}

func TestIMAuditMessagesAreUserScopedAndFilterable(t *testing.T) {
	const tokenSecret = "test-token-secret-0123456789012345"
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: tokenSecret}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	userA, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User A"})
	if err != nil {
		t.Fatalf("CreateUser A: %v", err)
	}
	userB, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User B"})
	if err != nil {
		t.Fatalf("CreateUser B: %v", err)
	}
	principalA := agentservice.Principal{TenantID: tenant.ID, UserID: userA.ID}
	principalB := agentservice.Principal{TenantID: tenant.ID, UserID: userB.ID}
	if _, err := svc.UpdateUserConfig(ctx, principalA, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig A: %v", err)
	}
	if _, err := svc.UpdateUserConfig(ctx, principalB, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig B: %v", err)
	}
	instA, err := svc.CreateInstance(ctx, principalA, agentservice.CreateInstanceInput{Name: "Instance A"})
	if err != nil {
		t.Fatalf("CreateInstance A: %v", err)
	}
	instB, err := svc.CreateInstance(ctx, principalB, agentservice.CreateInstanceInput{Name: "Instance B"})
	if err != nil {
		t.Fatalf("CreateInstance B: %v", err)
	}
	sessA, err := svc.CreateSession(ctx, principalA, instA.ID, agentservice.CreateSessionInput{Title: "WeChat session", Metadata: map[string]string{"im_platform": "weixin", "contact_id": "wx-alice"}})
	if err != nil {
		t.Fatalf("CreateSession A: %v", err)
	}
	sessATelegram, err := svc.CreateSession(ctx, principalA, instA.ID, agentservice.CreateSessionInput{Title: "Telegram session A", Metadata: map[string]string{"im_platform": "telegram", "contact_id": "tg-alice"}})
	if err != nil {
		t.Fatalf("CreateSession A telegram: %v", err)
	}
	sessB, err := svc.CreateSession(ctx, principalB, instB.ID, agentservice.CreateSessionInput{Title: "Telegram session", Metadata: map[string]string{"im_platform": "telegram", "contact_id": "tg-bob"}})
	if err != nil {
		t.Fatalf("CreateSession B: %v", err)
	}
	if _, _, err := svc.PostMessage(ctx, principalA, instA.ID, sessA.ID, agentservice.PostMessageInput{Content: "hello from alice", Metadata: map[string]string{"im_platform": "weixin", "contact_id": "wx-alice"}}); err != nil {
		t.Fatalf("PostMessage A: %v", err)
	}
	if _, _, err := svc.PostMessage(ctx, principalA, instA.ID, sessA.ID, agentservice.PostMessageInput{Content: "newer from alice", Metadata: map[string]string{"im_platform": "weixin", "contact_id": "wx-alice"}}); err != nil {
		t.Fatalf("PostMessage A newer: %v", err)
	}
	if _, _, err := svc.PostMessage(ctx, principalA, instA.ID, sessA.ID, agentservice.PostMessageInput{Content: "=HYPERLINK(\"https://example.invalid\",\"alice\")", Metadata: map[string]string{"im_platform": "weixin", "contact_id": "wx-alice"}}); err != nil {
		t.Fatalf("PostMessage A formula: %v", err)
	}
	time.Sleep(time.Millisecond)
	if _, _, err := svc.PostMessage(ctx, principalA, instA.ID, sessA.ID, agentservice.PostMessageInput{Content: "newest from alice", Metadata: map[string]string{"im_platform": "weixin", "contact_id": "wx-alice"}}); err != nil {
		t.Fatalf("PostMessage A newest: %v", err)
	}
	webSess, err := svc.CreateSession(ctx, principalA, instA.ID, agentservice.CreateSessionInput{Title: "Web session"})
	if err != nil {
		t.Fatalf("CreateSession web: %v", err)
	}
	if _, _, err := svc.PostMessage(ctx, principalA, instA.ID, webSess.ID, agentservice.PostMessageInput{Content: "plain web chat"}); err != nil {
		t.Fatalf("PostMessage web: %v", err)
	}
	if _, _, err := svc.PostMessage(ctx, principalA, instA.ID, sessATelegram.ID, agentservice.PostMessageInput{Content: "keep user A telegram", Metadata: map[string]string{"im_platform": "telegram", "contact_id": "tg-alice"}}); err != nil {
		t.Fatalf("PostMessage A telegram: %v", err)
	}
	if _, _, err := svc.PostMessage(ctx, principalB, instB.ID, sessB.ID, agentservice.PostMessageInput{Content: "secret from bob", Metadata: map[string]string{"im_platform": "telegram", "contact_id": "tg-bob"}}); err != nil {
		t.Fatalf("PostMessage B: %v", err)
	}
	tokenA, _, err := agentservice.NewTokenManager(tokenSecret, time.Hour).Issue(principalA)
	if err != nil {
		t.Fatalf("Issue token A: %v", err)
	}
	tokenB, _, err := agentservice.NewTokenManager(tokenSecret, time.Hour).Issue(principalB)
	if err != nil {
		t.Fatalf("Issue token B: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/im-audit/messages?platform=weixin&q=alice&role=user&limit=10", nil)
	req.Header.Set("Authorization", "Bearer "+tokenA)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("im audit status = %d body = %s", w.Code, w.Body.String())
	}
	var out struct {
		Items []agentservice.IMAuditMessage `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode im audit: %v", err)
	}
	if len(out.Items) == 0 {
		t.Fatalf("expected user A messages, got none")
	}
	if !strings.Contains(out.Items[0].Message.Content, "newest from alice") {
		t.Fatalf("IM audit should list newest messages first, got %#v", out.Items)
	}
	for _, item := range out.Items {
		if item.Message.UserID != userA.ID {
			t.Fatalf("IM audit leaked other user message: %#v", item)
		}
		if item.Platform != "weixin" {
			t.Fatalf("platform = %q, want weixin", item.Platform)
		}
		if strings.Contains(item.Message.Content, "bob") {
			t.Fatalf("IM audit leaked user B content: %#v", item)
		}
		if strings.Contains(item.Message.Content, "plain web chat") {
			t.Fatalf("IM audit included non-IM web content: %#v", item)
		}
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/im-audit/messages?platform=telegram&q=bob&limit=10", nil)
	req.Header.Set("Authorization", "Bearer "+tokenA)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("im audit telegram status = %d body = %s", w.Code, w.Body.String())
	}
	out.Items = nil
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode telegram im audit: %v", err)
	}
	if len(out.Items) != 0 {
		t.Fatalf("expected no user B messages for user A token, got %#v", out.Items)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/im-audit/contacts?platform=weixin", nil)
	req.Header.Set("Authorization", "Bearer "+tokenA)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("im audit contacts status = %d body = %s", w.Code, w.Body.String())
	}
	var contacts struct {
		Items []agentservice.IMAuditContact `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&contacts); err != nil {
		t.Fatalf("decode im audit contacts: %v", err)
	}
	if len(contacts.Items) != 1 || contacts.Items[0].Platform != "weixin" || contacts.Items[0].ContactID != "wx-alice" || contacts.Items[0].MessageCount == 0 {
		t.Fatalf("unexpected contacts: %#v", contacts.Items)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/im-audit/stats?platform=weixin", nil)
	req.Header.Set("Authorization", "Bearer "+tokenA)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("im audit stats status = %d body = %s", w.Code, w.Body.String())
	}
	var stats agentservice.IMAuditStats
	if err := json.NewDecoder(w.Body).Decode(&stats); err != nil {
		t.Fatalf("decode im audit stats: %v", err)
	}
	if stats.Messages == 0 || stats.Contacts != 1 || stats.ByPlatform["weixin"] == 0 || stats.ByPlatform["telegram"] != 0 {
		t.Fatalf("unexpected stats: %#v", stats)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/im-audit/export.csv?platform=weixin", nil)
	req.Header.Set("Authorization", "Bearer "+tokenA)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("im audit csv status = %d body = %s", w.Code, w.Body.String())
	}
	csvBody := w.Body.String()
	if !strings.Contains(csvBody, "hello from alice") || strings.Contains(csvBody, "secret from bob") || strings.Contains(csvBody, "plain web chat") {
		t.Fatalf("unexpected CSV body: %s", csvBody)
	}
	if strings.Contains(csvBody, ",=HYPERLINK") || !strings.Contains(csvBody, `"'=HYPERLINK(""https://example.invalid"",""alice"")"`) {
		t.Fatalf("IM audit CSV should escape spreadsheet formulas: %s", csvBody)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/im-audit/messages?platform=weixin&before="+url.QueryEscape(time.Now().Add(time.Hour).Format(time.RFC3339Nano)), nil)
	req.Header.Set("Authorization", "Bearer "+tokenA)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("delete without confirm status = %d body = %s", w.Code, w.Body.String())
	}

	deleteBefore := time.Now().Add(time.Hour).Round(0)
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/im-audit/messages?platform=weixin&q=alice&role=user&before="+url.QueryEscape(deleteBefore.Format(time.RFC3339Nano))+"&confirm=true", nil)
	req.Header.Set("Authorization", "Bearer "+tokenA)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("delete status = %d body = %s", w.Code, w.Body.String())
	}
	var deleted agentservice.DeleteIMAuditMessagesOutput
	if err := json.NewDecoder(w.Body).Decode(&deleted); err != nil {
		t.Fatalf("decode delete output: %v", err)
	}
	if deleted.Deleted == 0 {
		t.Fatalf("expected user A IM messages to be deleted")
	}
	events, err := svc.ListAuditEvents(ctx, agentservice.ListAuditEventsInput{TenantID: tenant.ID, UserID: userA.ID, Action: "im_audit.messages_deleted"})
	if err != nil {
		t.Fatalf("ListAuditEvents im delete: %v", err)
	}
	if len(events) != 1 || events[0].Metadata["platform"] != "weixin" || events[0].Metadata["query"] != "alice" || events[0].Metadata["role"] != string(agentservice.MessageRoleUser) || events[0].Metadata["deleted"] == "" || events[0].Metadata["before"] != deleteBefore.Format(time.RFC3339Nano) {
		t.Fatalf("IM delete audit metadata should include filters and delete count: %#v", events)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/im-audit/messages?platform=weixin&q=alice&role=user&limit=10", nil)
	req.Header.Set("Authorization", "Bearer "+tokenA)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("im audit after delete status = %d body = %s", w.Code, w.Body.String())
	}
	out.Items = nil
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode im audit after delete: %v", err)
	}
	if len(out.Items) != 0 {
		t.Fatalf("expected user A IM messages deleted, got %#v", out.Items)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/im-audit/messages?platform=telegram&q=keep&limit=10", nil)
	req.Header.Set("Authorization", "Bearer "+tokenA)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("user A telegram after filtered delete status = %d body = %s", w.Code, w.Body.String())
	}
	out.Items = nil
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode user A telegram after filtered delete: %v", err)
	}
	if len(out.Items) == 0 || !strings.Contains(out.Items[0].Message.Content, "keep user A telegram") {
		t.Fatalf("expected filtered IM cleanup to keep other platforms, got %#v", out.Items)
	}
	webMessages, err := svc.ListMessages(ctx, principalA, instA.ID, webSess.ID, agentservice.ListMessagesInput{})
	if err != nil {
		t.Fatalf("ListMessages web: %v", err)
	}
	if len(webMessages) == 0 || webMessages[0].Content != "plain web chat" {
		t.Fatalf("expected non-IM web message to remain, got %#v", webMessages)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/im-audit/messages?platform=telegram&q=bob&limit=10", nil)
	req.Header.Set("Authorization", "Bearer "+tokenB)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("user B im audit after user A delete status = %d body = %s", w.Code, w.Body.String())
	}
	out.Items = nil
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode user B im audit after user A delete: %v", err)
	}
	if len(out.Items) == 0 || !strings.Contains(out.Items[0].Message.Content, "secret from bob") {
		t.Fatalf("expected user B IM message to remain, got %#v", out.Items)
	}
}

func TestWeixinQRLoginSavesOnlyAuthenticatedUserConfig(t *testing.T) {
	ctx := context.Background()
	ilink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ilink/bot/get_bot_qrcode":
			writeJSON(w, http.StatusOK, map[string]string{"qrcode": "qr-token", "qrcode_img_content": "https://example.invalid/qr.png"})
		case "/ilink/bot/get_qrcode_status":
			if r.URL.Query().Get("qrcode") != "qr-token" {
				t.Fatalf("qrcode token = %q", r.URL.Query().Get("qrcode"))
			}
			writeJSON(w, http.StatusOK, map[string]string{"status": "confirmed", "bot_token": "wx-bound-token", "ilink_bot_id": "wx-account-1", "baseurl": requestBaseURL(r)})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ilink.Close()

	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	userA, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User A"})
	if err != nil {
		t.Fatalf("CreateUser A: %v", err)
	}
	userB, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User B"})
	if err != nil {
		t.Fatalf("CreateUser B: %v", err)
	}
	principalA := agentservice.Principal{TenantID: tenant.ID, UserID: userA.ID}
	principalB := agentservice.Principal{TenantID: tenant.ID, UserID: userB.ID}
	if _, err := svc.UpdateUserConfig(ctx, principalA, corelib.AppConfig{WeixinBaseURL: ilink.URL}); err != nil {
		t.Fatalf("UpdateUserConfig A: %v", err)
	}
	if _, err := svc.UpdateUserConfig(ctx, principalB, corelib.AppConfig{WeixinBaseURL: ilink.URL, WeixinToken: "other-token", WeixinAccountID: "other-account"}); err != nil {
		t.Fatalf("UpdateUserConfig B: %v", err)
	}
	tokenA, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principalA)
	if err != nil {
		t.Fatalf("Issue token A: %v", err)
	}
	tokenB, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principalB)
	if err != nil {
		t.Fatalf("Issue token B: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	runtimeStarts := 0
	server.weixinRuntime.factory = func(cfg weixin.Config, handler weixin.MessageHandler) srvWeixinGateway {
		return &fakeSrvWeixinGateway{starts: &runtimeStarts}
	}

	startReq := httptest.NewRequest(http.MethodPost, "/api/v1/im/weixin/qr/start?user_id="+url.QueryEscape(userB.ID), bytes.NewReader([]byte("{}")))
	startReq.Header.Set("Authorization", "Bearer "+tokenA)
	startW := httptest.NewRecorder()
	server.Handler().ServeHTTP(startW, startReq)
	if startW.Code != http.StatusOK {
		t.Fatalf("start status = %d body = %s", startW.Code, startW.Body.String())
	}
	var startOut map[string]string
	if err := json.NewDecoder(startW.Body).Decode(&startOut); err != nil {
		t.Fatalf("decode start: %v", err)
	}
	if startOut["qrcode_token"] != "qr-token" || startOut["qrcode_url"] == "" {
		t.Fatalf("unexpected start output: %#v", startOut)
	}
	wantImageURLPrefix := "/api/v1/im/weixin/qr/image?value="
	if !strings.HasPrefix(startOut["qrcode_image_url"], wantImageURLPrefix) || !strings.Contains(startOut["qrcode_image_url"], url.QueryEscape(startOut["qrcode_url"])) {
		t.Fatalf("start should return same-origin qrcode_image_url, got %#v", startOut)
	}
	imageReq := httptest.NewRequest(http.MethodGet, startOut["qrcode_image_url"], nil)
	imageReq.Header.Set("Authorization", "Bearer "+tokenA)
	imageW := httptest.NewRecorder()
	server.Handler().ServeHTTP(imageW, imageReq)
	if imageW.Code != http.StatusOK || imageW.Result().Header.Get("Content-Type") != "image/png" || !bytes.HasPrefix(imageW.Body.Bytes(), []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("qrcode image status = %d content-type = %s bytes = %x", imageW.Code, imageW.Result().Header.Get("Content-Type"), imageW.Body.Bytes()[:min(len(imageW.Body.Bytes()), 8)])
	}

	crossPollReq := httptest.NewRequest(http.MethodPost, "/api/v1/im/weixin/qr/poll", bytes.NewReader([]byte(`{"qrcode_token":"qr-token"}`)))
	crossPollReq.Header.Set("Authorization", "Bearer "+tokenB)
	crossPollW := httptest.NewRecorder()
	server.Handler().ServeHTTP(crossPollW, crossPollReq)
	if crossPollW.Code != http.StatusBadRequest {
		t.Fatalf("cross-user poll status = %d body = %s", crossPollW.Code, crossPollW.Body.String())
	}

	pollReq := httptest.NewRequest(http.MethodPost, "/api/v1/im/weixin/qr/poll?user_id="+url.QueryEscape(userB.ID), bytes.NewReader([]byte(`{"qrcode_token":"qr-token"}`)))
	pollReq.Header.Set("Authorization", "Bearer "+tokenA)
	pollW := httptest.NewRecorder()
	server.Handler().ServeHTTP(pollW, pollReq)
	if pollW.Code != http.StatusOK {
		t.Fatalf("poll status = %d body = %s", pollW.Code, pollW.Body.String())
	}
	var pollOut map[string]any
	if err := json.NewDecoder(pollW.Body).Decode(&pollOut); err != nil {
		t.Fatalf("decode poll: %v", err)
	}
	if pollOut["status"] != "confirmed" || pollOut["account_id"] != "wx-account-1" {
		t.Fatalf("unexpected poll output: %#v", pollOut)
	}
	if runtimeStarts != 1 {
		t.Fatalf("WeChat runtime starts = %d, want 1", runtimeStarts)
	}
	cfgA, err := svc.GetRawUserConfig(ctx, principalA)
	if err != nil {
		t.Fatalf("GetRawUserConfig A: %v", err)
	}
	if !cfgA.AppConfig.WeixinEnabled || cfgA.AppConfig.WeixinToken != "wx-bound-token" || cfgA.AppConfig.WeixinAccountID != "wx-account-1" {
		t.Fatalf("user A weixin config not saved: %#v", cfgA.AppConfig)
	}
	cfgB, err := svc.GetRawUserConfig(ctx, principalB)
	if err != nil {
		t.Fatalf("GetRawUserConfig B: %v", err)
	}
	if cfgB.AppConfig.WeixinToken != "other-token" || cfgB.AppConfig.WeixinAccountID != "other-account" {
		t.Fatalf("user B config was modified: %#v", cfgB.AppConfig)
	}
	events, err := svc.ListAuditEvents(ctx, agentservice.ListAuditEventsInput{Action: "user.im.weixin_qr_bound", UserID: userA.ID})
	if err != nil {
		t.Fatalf("ListAuditEvents: %v", err)
	}
	if len(events) != 1 || events[0].UserID != userA.ID || events[0].Metadata["account_id"] != "wx-account-1" {
		t.Fatalf("unexpected audit events: %#v", events)
	}
}

func TestConfiguredWeixinRuntimeStartsOnServerStartup(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{WeixinEnabled: true, WeixinToken: "wx-token", WeixinAccountID: "wx-account"}); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	server := &HTTPServer{svc: svc, weixinRuntime: newSrvWeixinGatewayManager(svc)}
	starts := 0
	server.weixinRuntime.factory = func(cfg weixin.Config, handler weixin.MessageHandler) srvWeixinGateway {
		if cfg.Token != "wx-token" || cfg.AccountID != "wx-account" {
			t.Fatalf("unexpected runtime config: %#v", cfg)
		}
		return &fakeSrvWeixinGateway{starts: &starts}
	}
	server.startConfiguredWeixinRuntimes(ctx)
	if starts != 1 {
		t.Fatalf("runtime starts = %d, want 1", starts)
	}
	status := server.weixinRuntime.Status(p)
	if status.Status != srvWeixinStatusConnected {
		t.Fatalf("runtime status = %#v, want connected", status)
	}
}

func TestConfiguredWeixinRuntimeStartupSkipsDisabledTenant(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{WeixinEnabled: true, WeixinToken: "wx-token", WeixinAccountID: "wx-account"}); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	disabled := agentservice.TenantStatusDisabled
	if _, err := svc.UpdateTenant(ctx, tenant.ID, agentservice.UpdateTenantInput{Status: &disabled}); err != nil {
		t.Fatalf("UpdateTenant disabled: %v", err)
	}
	server := &HTTPServer{svc: svc, weixinRuntime: newSrvWeixinGatewayManager(svc)}
	starts := 0
	server.weixinRuntime.factory = func(cfg weixin.Config, handler weixin.MessageHandler) srvWeixinGateway {
		starts++
		return &fakeSrvWeixinGateway{handler: handler}
	}
	server.startConfiguredWeixinRuntimes(ctx)
	if starts != 0 {
		t.Fatalf("disabled-tenant startup should not start runtime, starts=%d", starts)
	}
	status := server.weixinRuntime.Status(p)
	if status.Status != srvWeixinStatusDisabled {
		t.Fatalf("runtime status = %#v, want disabled", status)
	}
}

func TestAdminUpdateUserConfigSyncsWeixinRuntime(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	starts := 0
	server.weixinRuntime.factory = func(cfg weixin.Config, handler weixin.MessageHandler) srvWeixinGateway {
		if cfg.Token != "admin-wx-token" || cfg.AccountID != "admin-wx-account" {
			t.Fatalf("unexpected runtime config: %#v", cfg)
		}
		return &fakeSrvWeixinGateway{starts: &starts}
	}
	body := `{"app_config":{"weixin_enabled":true,"weixin_token":"admin-wx-token","weixin_account_id":"admin-wx-account"}}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/tenants/"+url.PathEscape(tenant.ID)+"/users/"+url.PathEscape(user.ID)+"/config", bytes.NewBufferString(body))
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("admin config update status = %d body = %s", w.Code, w.Body.String())
	}
	if starts != 1 {
		t.Fatalf("runtime starts = %d, want 1", starts)
	}
	status := server.weixinRuntime.Status(agentservice.Principal{TenantID: tenant.ID, UserID: user.ID})
	if status.Status != srvWeixinStatusConnected {
		t.Fatalf("runtime status = %#v, want connected", status)
	}
}

func TestWeixinRuntimeRoutesIncomingMessageAndReplies(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.WeixinEnabled = true
	cfg.WeixinToken = "runtime-token"
	cfg.WeixinAccountID = "runtime-account"
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	manager := newSrvWeixinGatewayManager(svc)
	var gateway *fakeSrvWeixinGateway
	manager.factory = func(cfg weixin.Config, handler weixin.MessageHandler) srvWeixinGateway {
		if cfg.Token != "runtime-token" || cfg.AccountID != "runtime-account" {
			t.Fatalf("unexpected runtime config: %#v", cfg)
		}
		gateway = &fakeSrvWeixinGateway{handler: handler}
		return gateway
	}
	manager.SyncPrincipal(ctx, p, cfg)
	if gateway == nil || gateway.handler == nil {
		t.Fatal("WeChat gateway handler was not wired")
	}
	gateway.handler(weixin.IncomingMessage{
		FromUserID:   "wx-contact-1",
		Text:         "hello from wechat",
		ContextToken: "ctx-token-1",
		Timestamp:    time.Date(2026, 6, 7, 12, 0, 0, 0, time.UTC),
	})
	if len(gateway.sent) != 1 {
		t.Fatalf("sent replies = %d, want 1", len(gateway.sent))
	}
	if gateway.sent[0].ToUserID != "wx-contact-1" || gateway.sent[0].ContextToken != "ctx-token-1" || !strings.Contains(gateway.sent[0].Text, "received: hello from wechat") {
		t.Fatalf("unexpected WeChat reply: %#v", gateway.sent[0])
	}
	instances, err := svc.ListInstances(ctx, p)
	if err != nil {
		t.Fatalf("ListInstances: %v", err)
	}
	if len(instances) != 1 || instances[0].Metadata["im_runtime_key"] != srvWeixinInstanceKey {
		t.Fatalf("unexpected runtime instances: %#v", instances)
	}
	sessions, err := svc.ListSessions(ctx, p, instances[0].ID, agentservice.ListSessionsInput{})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 1 || sessions[0].AgentID != srvWeixinSessionAgent || sessions[0].Metadata["im_platform"] != "weixin" || sessions[0].Metadata["contact_id"] != "wx-contact-1" {
		t.Fatalf("unexpected runtime sessions: %#v", sessions)
	}
	messages, err := svc.ListMessages(ctx, p, instances[0].ID, sessions[0].ID, agentservice.ListMessagesInput{})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(messages) < 2 || messages[0].Content != "hello from wechat" || !strings.Contains(messages[len(messages)-1].Content, "received: hello from wechat") {
		t.Fatalf("unexpected runtime messages: %#v", messages)
	}
}

func TestWeixinRuntimeTranscribesVoiceBeforeAgent(t *testing.T) {
	ctx := context.Background()
	dataRoot := t.TempDir()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: dataRoot, TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.WeixinEnabled = true
	cfg.WeixinToken = "runtime-token"
	cfg.WeixinAccountID = "runtime-account"
	cfg.ASREnabled = false
	if _, err := svc.UpdateDefaultClientConfig(ctx, cfg); err != nil {
		t.Fatalf("UpdateDefaultClientConfig: %v", err)
	}
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dataRoot, "models"), 0o755); err != nil {
		t.Fatalf("create models dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataRoot, "models", srvASRModelFilename), testGGUFModelBytes(), 0o644); err != nil {
		t.Fatalf("write asr model marker: %v", err)
	}
	fakeASR := &fakeSrvASRTranscriber{text: "微信语音转写"}
	aiModels := newSrvAIModelManager(dataRoot)
	aiModels.asrMgr = fakeASR
	manager := newSrvWeixinGatewayManager(svc, aiModels)
	var gateway *fakeSrvWeixinGateway
	manager.factory = func(cfg weixin.Config, handler weixin.MessageHandler) srvWeixinGateway {
		gateway = &fakeSrvWeixinGateway{handler: handler}
		return gateway
	}
	manager.SyncPrincipal(ctx, p, cfg)
	if gateway == nil || gateway.handler == nil {
		t.Fatal("WeChat gateway handler was not wired")
	}
	gateway.handler(weixin.IncomingMessage{
		FromUserID:   "wx-contact-voice",
		ContextToken: "ctx-token-voice",
		Timestamp:    time.Date(2026, 6, 7, 12, 0, 0, 0, time.UTC),
		MediaType:    "audio/wav",
		MediaData:    testWAVBytes(),
	})
	if len(fakeASR.seen) != 1 || !bytes.HasPrefix(fakeASR.seen[0], []byte("RIFF")) {
		t.Fatalf("ASR did not receive WeChat WAV payload: %#v", fakeASR.seen)
	}
	if len(gateway.sent) != 1 || !strings.Contains(gateway.sent[0].Text, "微信语音转写") {
		t.Fatalf("expected WeChat reply based on ASR transcript, got %#v", gateway.sent)
	}
	instances, err := svc.ListInstances(ctx, p)
	if err != nil {
		t.Fatalf("ListInstances: %v", err)
	}
	sessions, err := svc.ListSessions(ctx, p, instances[0].ID, agentservice.ListSessionsInput{})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	messages, err := svc.ListMessages(ctx, p, instances[0].ID, sessions[0].ID, agentservice.ListMessagesInput{})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(messages) == 0 || messages[0].Content != "微信语音转写" || messages[0].Metadata["asr_transcript"] != "微信语音转写" || messages[0].Metadata["asr_source"] != "maclawsrv" {
		t.Fatalf("WeChat voice transcript was not sent to agent with metadata: %#v", messages)
	}
	if len(messages[0].Attachments) != 1 || messages[0].Attachments[0].Type != "audio" || messages[0].Attachments[0].MimeType != "audio/wav" || messages[0].Attachments[0].SourceMediaID != "weixin-media:ctx-token-voice" {
		t.Fatalf("WeChat voice bytes were not published as a trusted audio attachment: %#v", messages[0].Attachments)
	}
	if strings.Contains(messages[0].Content, "[voice_base64") || strings.Contains(messages[0].Content, "workspace") {
		t.Fatalf("WeChat voice content leaked a bypass marker: %q", messages[0].Content)
	}
}

func TestWeixinRuntimeRepliesToVoiceWithMP3File(t *testing.T) {
	ctx := context.Background()
	dataRoot := t.TempDir()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: dataRoot, TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.WeixinEnabled = true
	cfg.WeixinToken = "runtime-token"
	cfg.WeixinAccountID = "runtime-account"
	cfg.ASREnabled = false
	cfg.TTSEnabled = false
	cfg.TTSAutoVoiceSummary = false
	if _, err := svc.UpdateDefaultClientConfig(ctx, cfg); err != nil {
		t.Fatalf("UpdateDefaultClientConfig: %v", err)
	}
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dataRoot, "models"), 0o755); err != nil {
		t.Fatalf("create models dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataRoot, "models", srvASRModelFilename), testGGUFModelBytes(), 0o644); err != nil {
		t.Fatalf("write asr model marker: %v", err)
	}
	seedReadyTTSModel(t, dataRoot)
	originalMP3 := srvPreparePlayableVoiceMP3
	defer func() { srvPreparePlayableVoiceMP3 = originalMP3 }()
	srvPreparePlayableVoiceMP3 = func(_ context.Context, name string, wav []byte) (tts.PlayableVoiceFile, error) {
		if name != "voice.wav" {
			t.Fatalf("mp3 encoder name = %q", name)
		}
		if !bytes.HasPrefix(wav, []byte("RIFF")) {
			t.Fatalf("mp3 encoder input is not WAV: %q", wav)
		}
		return tts.PlayableVoiceFile{Data: []byte("ID3-wx-mp3"), Name: "voice.mp3", MIME: "audio/mpeg", Converted: true}, nil
	}
	fakeTTS := &fakeSrvTTSSynthesizer{wav: testWAVBytes()}
	aiModels := newSrvAIModelManager(dataRoot)
	aiModels.asrMgr = &fakeSrvASRTranscriber{text: "微信语音问题"}
	aiModels.ttsMgr = fakeTTS
	aiModels.ttsVoice = "zf_xiaoyi"
	manager := newSrvWeixinGatewayManager(svc, aiModels)
	var gateway *fakeSrvWeixinGateway
	manager.factory = func(cfg weixin.Config, handler weixin.MessageHandler) srvWeixinGateway {
		gateway = &fakeSrvWeixinGateway{handler: handler}
		return gateway
	}
	manager.SyncPrincipal(ctx, p, cfg)
	gateway.handler(weixin.IncomingMessage{
		FromUserID:   "wx-contact-voice",
		ContextToken: "ctx-token-voice",
		MediaType:    "audio/wav",
		MediaData:    testWAVBytes(),
	})
	if len(fakeTTS.seen) == 0 || !strings.Contains(strings.Join(fakeTTS.seen, "\n"), "微信语音问题") {
		t.Fatalf("TTS did not synthesize WeChat assistant reply: %#v", fakeTTS.seen)
	}
	if len(gateway.sentMedia) != 1 {
		t.Fatalf("sent media = %#v, want one MP3 file", gateway.sentMedia)
	}
	got := gateway.sentMedia[0]
	if string(got.FileData) != "ID3-wx-mp3" || got.FileName != "assistant.mp3" || got.MediaType != "file" || got.ContextToken != "ctx-token-voice" {
		t.Fatalf("unexpected WeChat MP3 media reply: %#v", got)
	}
}

func TestWeixinVoiceMediaRecognitionCoversAudioAliases(t *testing.T) {
	for _, tc := range []struct {
		msg        weixin.IncomingMessage
		wantVoice  bool
		wantFormat string
	}{
		{msg: weixin.IncomingMessage{MediaType: "voice", MediaName: "voice.silk"}, wantVoice: true, wantFormat: "silk"},
		{msg: weixin.IncomingMessage{MediaType: "audio/wav"}, wantVoice: true, wantFormat: "wav"},
		{msg: weixin.IncomingMessage{MediaType: "audio/mpeg"}, wantVoice: true, wantFormat: "mp3"},
		{msg: weixin.IncomingMessage{MediaType: "ptt", MediaName: "voice.ogg"}, wantVoice: true, wantFormat: "ogg"},
		{msg: weixin.IncomingMessage{MediaType: "image", MediaName: "photo.png"}, wantVoice: false, wantFormat: ""},
	} {
		if got := srvWeixinIncomingIsVoice(tc.msg); got != tc.wantVoice {
			t.Fatalf("srvWeixinIncomingIsVoice(%#v) = %v, want %v", tc.msg, got, tc.wantVoice)
		}
		if got := srvWeixinAudioFormatHint(tc.msg); got != tc.wantFormat {
			t.Fatalf("srvWeixinAudioFormatHint(%#v) = %q, want %q", tc.msg, got, tc.wantFormat)
		}
	}
}

func TestWeixinRuntimeKeepsMultipleUsersIsolated(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	userA, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User A"})
	if err != nil {
		t.Fatalf("CreateUser A: %v", err)
	}
	userB, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User B"})
	if err != nil {
		t.Fatalf("CreateUser B: %v", err)
	}
	principalA := agentservice.Principal{TenantID: tenant.ID, UserID: userA.ID}
	principalB := agentservice.Principal{TenantID: tenant.ID, UserID: userB.ID}
	cfgA := testLLMConfig()
	cfgA.WeixinEnabled = true
	cfgA.WeixinToken = "wx-token-a"
	cfgA.WeixinAccountID = "wx-account-a"
	cfgB := testLLMConfig()
	cfgB.WeixinEnabled = true
	cfgB.WeixinToken = "wx-token-b"
	cfgB.WeixinAccountID = "wx-account-b"
	if _, err := svc.UpdateUserConfig(ctx, principalA, cfgA); err != nil {
		t.Fatalf("UpdateUserConfig A: %v", err)
	}
	if _, err := svc.UpdateUserConfig(ctx, principalB, cfgB); err != nil {
		t.Fatalf("UpdateUserConfig B: %v", err)
	}

	manager := newSrvWeixinGatewayManager(svc)
	gatewaysByToken := map[string]*fakeSrvWeixinGateway{}
	manager.factory = func(cfg weixin.Config, handler weixin.MessageHandler) srvWeixinGateway {
		gateway := &fakeSrvWeixinGateway{handler: handler}
		gatewaysByToken[cfg.Token] = gateway
		return gateway
	}
	manager.SyncPrincipal(ctx, principalA, cfgA)
	manager.SyncPrincipal(ctx, principalB, cfgB)

	gatewayA := gatewaysByToken["wx-token-a"]
	gatewayB := gatewaysByToken["wx-token-b"]
	if gatewayA == nil || gatewayB == nil || gatewayA == gatewayB {
		t.Fatalf("expected separate WeChat gateways per user: %#v", gatewaysByToken)
	}
	if manager.Status(principalA).Status != srvWeixinStatusConnected || manager.Status(principalB).Status != srvWeixinStatusConnected {
		t.Fatalf("unexpected runtime statuses: A=%#v B=%#v", manager.Status(principalA), manager.Status(principalB))
	}

	gatewayA.handler(weixin.IncomingMessage{
		FromUserID:   "wx-contact-a",
		Text:         "hello from user a wechat",
		ContextToken: "ctx-a",
		Timestamp:    time.Date(2026, 6, 7, 12, 1, 0, 0, time.UTC),
	})
	gatewayB.handler(weixin.IncomingMessage{
		FromUserID:   "wx-contact-b",
		Text:         "hello from user b wechat",
		ContextToken: "ctx-b",
		Timestamp:    time.Date(2026, 6, 7, 12, 2, 0, 0, time.UTC),
	})

	if len(gatewayA.sent) != 1 || gatewayA.sent[0].ToUserID != "wx-contact-a" || gatewayA.sent[0].ContextToken != "ctx-a" || !strings.Contains(gatewayA.sent[0].Text, "hello from user a wechat") {
		t.Fatalf("unexpected user A reply: %#v", gatewayA.sent)
	}
	if len(gatewayB.sent) != 1 || gatewayB.sent[0].ToUserID != "wx-contact-b" || gatewayB.sent[0].ContextToken != "ctx-b" || !strings.Contains(gatewayB.sent[0].Text, "hello from user b wechat") {
		t.Fatalf("unexpected user B reply: %#v", gatewayB.sent)
	}

	for _, tc := range []struct {
		name        string
		principal   agentservice.Principal
		contactID   string
		messageText string
	}{
		{name: "user A", principal: principalA, contactID: "wx-contact-a", messageText: "hello from user a wechat"},
		{name: "user B", principal: principalB, contactID: "wx-contact-b", messageText: "hello from user b wechat"},
	} {
		instances, err := svc.ListInstances(ctx, tc.principal)
		if err != nil {
			t.Fatalf("%s ListInstances: %v", tc.name, err)
		}
		if len(instances) != 1 || instances[0].Metadata["im_runtime_key"] != srvWeixinInstanceKey {
			t.Fatalf("%s unexpected runtime instances: %#v", tc.name, instances)
		}
		sessions, err := svc.ListSessions(ctx, tc.principal, instances[0].ID, agentservice.ListSessionsInput{})
		if err != nil {
			t.Fatalf("%s ListSessions: %v", tc.name, err)
		}
		if len(sessions) != 1 || sessions[0].Metadata["contact_id"] != tc.contactID {
			t.Fatalf("%s unexpected runtime sessions: %#v", tc.name, sessions)
		}
		messages, err := svc.ListMessages(ctx, tc.principal, instances[0].ID, sessions[0].ID, agentservice.ListMessagesInput{})
		if err != nil {
			t.Fatalf("%s ListMessages: %v", tc.name, err)
		}
		if len(messages) < 2 || messages[0].Content != tc.messageText {
			t.Fatalf("%s unexpected runtime messages: %#v", tc.name, messages)
		}
	}
}

func TestWeixinRuntimeIgnoresStaleGatewayAfterRebind(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.WeixinEnabled = true
	cfg.WeixinToken = "old-token"
	cfg.WeixinAccountID = "old-account"
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig old: %v", err)
	}
	manager := newSrvWeixinGatewayManager(svc)
	gatewaysByToken := map[string]*fakeSrvWeixinGateway{}
	manager.factory = func(cfg weixin.Config, handler weixin.MessageHandler) srvWeixinGateway {
		gateway := &fakeSrvWeixinGateway{handler: handler}
		if cfg.Token == "old-token" {
			gateway.stopStatus = srvWeixinStatusDisconnected
		}
		gatewaysByToken[cfg.Token] = gateway
		return gateway
	}

	manager.SyncPrincipal(ctx, p, cfg)
	oldGateway := gatewaysByToken["old-token"]
	if oldGateway == nil || oldGateway.handler == nil {
		t.Fatal("old WeChat gateway handler was not wired")
	}
	cfg.WeixinToken = "new-token"
	cfg.WeixinAccountID = "new-account"
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig new: %v", err)
	}
	manager.SyncPrincipal(ctx, p, cfg)
	newGateway := gatewaysByToken["new-token"]
	if newGateway == nil || newGateway.handler == nil {
		t.Fatal("new WeChat gateway handler was not wired")
	}
	if status := manager.Status(p); status.Status != srvWeixinStatusConnected {
		t.Fatalf("stale stop status changed new runtime: %#v", status)
	}

	oldGateway.handler(weixin.IncomingMessage{
		FromUserID:   "wx-old-contact",
		Text:         "stale old gateway message",
		ContextToken: "old-ctx",
		Timestamp:    time.Date(2026, 6, 7, 12, 3, 0, 0, time.UTC),
	})
	if len(oldGateway.sent) != 0 || len(newGateway.sent) != 0 {
		t.Fatalf("stale old gateway should not send replies: old=%#v new=%#v", oldGateway.sent, newGateway.sent)
	}
	instances, err := svc.ListInstances(ctx, p)
	if err != nil {
		t.Fatalf("ListInstances: %v", err)
	}
	if len(instances) != 0 {
		t.Fatalf("stale old gateway should not create instances: %#v", instances)
	}

	newGateway.handler(weixin.IncomingMessage{
		FromUserID:   "wx-new-contact",
		Text:         "fresh new gateway message",
		ContextToken: "new-ctx",
		Timestamp:    time.Date(2026, 6, 7, 12, 4, 0, 0, time.UTC),
	})
	if len(newGateway.sent) != 1 || newGateway.sent[0].ToUserID != "wx-new-contact" || !strings.Contains(newGateway.sent[0].Text, "fresh new gateway message") {
		t.Fatalf("new gateway reply missing: %#v", newGateway.sent)
	}
}

func TestWeixinRuntimeInheritsVirtualEmployeeIdentity(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	if _, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{
		Name:        "合同审查数字员工",
		Description: "负责合同风险审查",
		Metadata: map[string]string{
			"ve_employee_id":       "ve-contract-reviewer",
			"ve_name":              "合同审查数字员工",
			"ve_handle":            "contract-reviewer",
			"ve_skill_description": "负责合同风险审查",
		},
	}); err != nil {
		t.Fatalf("CreateInstance template: %v", err)
	}
	manager := newSrvWeixinGatewayManager(svc)
	instanceID, err := manager.ensureWeixinInstance(ctx, p)
	if err != nil {
		t.Fatalf("ensureWeixinInstance: %v", err)
	}
	inst, err := svc.GetInstance(ctx, p, instanceID)
	if err != nil {
		t.Fatalf("GetInstance: %v", err)
	}
	if inst.Name != "合同审查数字员工" || inst.Description != "负责合同风险审查" {
		t.Fatalf("unexpected runtime identity: %#v", inst)
	}
	if inst.Metadata["ve_employee_id"] != "ve-contract-reviewer" || inst.Metadata["ve_name"] != "合同审查数字员工" || inst.Metadata["im_runtime_key"] != srvWeixinInstanceKey {
		t.Fatalf("unexpected runtime metadata: %#v", inst.Metadata)
	}
}

func TestWeixinRuntimeRecreatesDeletedCachedInstanceOnMessage(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.WeixinEnabled = true
	cfg.WeixinToken = "runtime-token"
	cfg.WeixinAccountID = "runtime-account"
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	manager := newSrvWeixinGatewayManager(svc)
	gateway := &fakeSrvWeixinGateway{}
	manager.factory = func(cfg weixin.Config, handler weixin.MessageHandler) srvWeixinGateway {
		gateway.handler = handler
		return gateway
	}
	manager.SyncPrincipal(ctx, p, cfg)
	instanceID, err := manager.ensureWeixinInstance(ctx, p)
	if err != nil {
		t.Fatalf("ensureWeixinInstance: %v", err)
	}
	if err := svc.DeleteInstance(ctx, p, instanceID); err != nil {
		t.Fatalf("DeleteInstance: %v", err)
	}
	gateway.handler(weixin.IncomingMessage{
		FromUserID:   "wx-contact-recreate",
		Text:         "hello after delete",
		ContextToken: "ctx-token",
		Timestamp:    time.Date(2026, 6, 7, 12, 5, 0, 0, time.UTC),
	})
	instances, err := svc.ListInstances(ctx, p)
	if err != nil {
		t.Fatalf("ListInstances: %v", err)
	}
	if len(instances) != 1 || instances[0].ID == instanceID {
		t.Fatalf("expected recreated runtime instance, got %#v", instances)
	}
	if len(gateway.sent) != 1 || !strings.Contains(gateway.sent[0].Text, "hello after delete") {
		t.Fatalf("expected successful reply after recreation, got %#v", gateway.sent)
	}
}

func TestWeixinRuntimeFactoryCanObserveStatusWithoutDeadlock(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.WeixinEnabled = true
	cfg.WeixinToken = "token"
	manager := newSrvWeixinGatewayManager(svc)
	starts := 0
	manager.factory = func(weixin.Config, weixin.MessageHandler) srvWeixinGateway {
		if status := manager.Status(p); status.Status != srvWeixinStatusConnecting {
			t.Fatalf("factory should observe connecting placeholder, got %#v", status)
		}
		return &fakeSrvWeixinGateway{starts: &starts}
	}
	done := make(chan struct{})
	go func() {
		manager.SyncPrincipal(ctx, p, cfg)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("SyncPrincipal deadlocked while factory observed status")
	}
	if starts != 1 || manager.Status(p).Status != srvWeixinStatusConnected {
		t.Fatalf("runtime not connected after factory status observation: starts=%d status=%#v", starts, manager.Status(p))
	}
}

func TestWeixinRuntimeStartErrorStopsGateway(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.WeixinEnabled = true
	cfg.WeixinToken = "token"
	manager := newSrvWeixinGatewayManager(svc)
	starts := 0
	stops := 0
	manager.factory = func(weixin.Config, weixin.MessageHandler) srvWeixinGateway {
		return &fakeSrvWeixinGateway{starts: &starts, stops: &stops, startErr: errors.New("dial failed")}
	}
	manager.SyncPrincipal(ctx, p, cfg)
	status := manager.Status(p)
	if starts != 1 || stops != 1 || status.Status != srvWeixinStatusError || !strings.Contains(status.LastError, "dial failed") {
		t.Fatalf("start error should stop gateway and expose error: starts=%d stops=%d status=%#v", starts, stops, status)
	}
}

func TestWeixinRuntimeStartSuccessMarksConnectedWithoutGatewayStatus(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.WeixinEnabled = true
	cfg.WeixinToken = "token"
	manager := newSrvWeixinGatewayManager(svc)
	manager.factory = func(weixin.Config, weixin.MessageHandler) srvWeixinGateway {
		return &fakeSrvWeixinGateway{skipStatus: true}
	}
	manager.SyncPrincipal(ctx, p, cfg)
	if status := manager.Status(p); status.Status != srvWeixinStatusConnected {
		t.Fatalf("successful WeChat gateway start should mark runtime connected, got %#v", status)
	}
}

func TestWeixinRuntimeMissingFactoryExposesError(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.WeixinEnabled = true
	cfg.WeixinToken = "token"
	manager := newSrvWeixinGatewayManager(svc)
	manager.factory = nil
	manager.SyncPrincipal(ctx, p, cfg)
	status := manager.Status(p)
	if status.Status != srvWeixinStatusError || !strings.Contains(status.LastError, "factory") {
		t.Fatalf("missing factory should expose runtime error, got %#v", status)
	}
}

func TestWeixinRuntimeStopsWhenAdminPausesAndDeletesUser(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	server := NewHTTPServer(svc, "admin-secret", nil)
	starts := 0
	stops := 0
	server.weixinRuntime.factory = func(cfg weixin.Config, handler weixin.MessageHandler) srvWeixinGateway {
		return &fakeSrvWeixinGateway{handler: handler, starts: &starts, stops: &stops}
	}
	cfg := testLLMConfig()
	cfg.WeixinEnabled = true
	cfg.WeixinToken = "wx-token"
	cfg.WeixinAccountID = "wx-account"
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	server.syncWeixinRuntimeFromRawConfig(ctx, p)
	if starts != 1 || server.weixinRuntime.Status(p).Status != srvWeixinStatusConnected {
		t.Fatalf("runtime did not start: starts=%d status=%#v", starts, server.weixinRuntime.Status(p))
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenants/"+url.PathEscape(tenant.ID)+"/users/"+url.PathEscape(user.ID)+"/pause", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("pause user status=%d body=%s", w.Code, w.Body.String())
	}
	if stops != 1 || server.weixinRuntime.Status(p).Status != srvWeixinStatusDisabled {
		t.Fatalf("pause should stop runtime: stops=%d status=%#v", stops, server.weixinRuntime.Status(p))
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenants/"+url.PathEscape(tenant.ID)+"/users/"+url.PathEscape(user.ID)+"/resume", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("resume user status=%d body=%s", w.Code, w.Body.String())
	}
	if starts != 2 || server.weixinRuntime.Status(p).Status != srvWeixinStatusConnected {
		t.Fatalf("resume should restart runtime: starts=%d status=%#v", starts, server.weixinRuntime.Status(p))
	}
	unprotected := false
	if _, err := svc.UpdateUser(ctx, tenant.ID, user.ID, agentservice.UpdateUserInput{DeleteProtected: &unprotected}); err != nil {
		t.Fatalf("UpdateUser delete protection: %v", err)
	}
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/admin/tenants/"+url.PathEscape(tenant.ID)+"/users/"+url.PathEscape(user.ID)+"?confirm=true", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("delete user status=%d body=%s", w.Code, w.Body.String())
	}
	if stops != 2 || server.weixinRuntime.Status(p).Status != srvWeixinStatusDisabled {
		t.Fatalf("delete should stop runtime: stops=%d status=%#v", stops, server.weixinRuntime.Status(p))
	}
}

func TestWeixinRuntimeStopsWhenAdminPausesTenant(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	starts := 0
	stops := 0
	server.weixinRuntime.factory = func(cfg weixin.Config, handler weixin.MessageHandler) srvWeixinGateway {
		return &fakeSrvWeixinGateway{handler: handler, starts: &starts, stops: &stops}
	}
	var principals []agentservice.Principal
	for i := 0; i < 2; i++ {
		user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: fmt.Sprintf("User %d", i+1)})
		if err != nil {
			t.Fatalf("CreateUser %d: %v", i+1, err)
		}
		p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
		cfg := testLLMConfig()
		cfg.WeixinEnabled = true
		cfg.WeixinToken = fmt.Sprintf("wx-token-%d", i+1)
		cfg.WeixinAccountID = fmt.Sprintf("wx-account-%d", i+1)
		if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
			t.Fatalf("UpdateUserConfig %d: %v", i+1, err)
		}
		principals = append(principals, p)
	}
	for _, p := range principals {
		server.syncWeixinRuntimeFromRawConfig(ctx, p)
	}
	if starts != 2 {
		t.Fatalf("runtime starts=%d, want 2", starts)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenants/"+url.PathEscape(tenant.ID)+"/pause", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("pause tenant status=%d body=%s", w.Code, w.Body.String())
	}
	if stops != 2 {
		t.Fatalf("tenant pause stops=%d, want 2", stops)
	}
	for _, p := range principals {
		if status := server.weixinRuntime.Status(p); status.Status != srvWeixinStatusDisabled {
			t.Fatalf("tenant pause should stop %s: %#v", p.UserID, status)
		}
	}
}

func TestWeixinRuntimeResumeTenantOnlyStartsTargetTenant(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenantA, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant A"})
	if err != nil {
		t.Fatalf("CreateTenant A: %v", err)
	}
	tenantB, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant B"})
	if err != nil {
		t.Fatalf("CreateTenant B: %v", err)
	}
	userA, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenantA.ID, Name: "User A"})
	if err != nil {
		t.Fatalf("CreateUser A: %v", err)
	}
	userB, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenantB.ID, Name: "User B"})
	if err != nil {
		t.Fatalf("CreateUser B: %v", err)
	}
	cfgA := testLLMConfig()
	cfgA.WeixinEnabled = true
	cfgA.WeixinToken = "wx-token-a"
	cfgA.WeixinAccountID = "wx-account-a"
	cfgB := testLLMConfig()
	cfgB.WeixinEnabled = true
	cfgB.WeixinToken = "wx-token-b"
	cfgB.WeixinAccountID = "wx-account-b"
	if _, err := svc.UpdateUserConfig(ctx, agentservice.Principal{TenantID: tenantA.ID, UserID: userA.ID}, cfgA); err != nil {
		t.Fatalf("UpdateUserConfig A: %v", err)
	}
	if _, err := svc.UpdateUserConfig(ctx, agentservice.Principal{TenantID: tenantB.ID, UserID: userB.ID}, cfgB); err != nil {
		t.Fatalf("UpdateUserConfig B: %v", err)
	}
	disabled := agentservice.TenantStatusDisabled
	if _, err := svc.UpdateTenant(ctx, tenantA.ID, agentservice.UpdateTenantInput{Status: &disabled}); err != nil {
		t.Fatalf("UpdateTenant A disabled: %v", err)
	}
	server := &HTTPServer{svc: svc, adminSecret: "admin-secret", weixinRuntime: newSrvWeixinGatewayManager(svc)}
	startsByToken := map[string]int{}
	server.weixinRuntime.factory = func(cfg weixin.Config, handler weixin.MessageHandler) srvWeixinGateway {
		startsByToken[cfg.Token]++
		return &fakeSrvWeixinGateway{handler: handler}
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenants/"+url.PathEscape(tenantA.ID)+"/resume", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	req.SetPathValue("tenantId", tenantA.ID)
	w := httptest.NewRecorder()
	server.updateTenantLifecycleStatus(w, req, agentservice.TenantStatusActive, "admin.tenant_resumed")
	if w.Code != http.StatusOK {
		t.Fatalf("resume tenant status=%d body=%s", w.Code, w.Body.String())
	}
	if startsByToken["wx-token-a"] != 1 {
		t.Fatalf("resumed tenant runtime starts=%d, want 1", startsByToken["wx-token-a"])
	}
	if startsByToken["wx-token-b"] != 0 {
		t.Fatalf("other tenant runtime should stay stopped, starts=%d", startsByToken["wx-token-b"])
	}
}

func TestWeixinRuntimeDoesNotStartForInactivePrincipalOnConfigSave(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	starts := 0
	stops := 0
	server.weixinRuntime.factory = func(cfg weixin.Config, handler weixin.MessageHandler) srvWeixinGateway {
		return &fakeSrvWeixinGateway{handler: handler, starts: &starts, stops: &stops}
	}
	disabled := agentservice.UserStatusDisabled
	if _, err := svc.UpdateUser(ctx, tenant.ID, user.ID, agentservice.UpdateUserInput{Status: &disabled}); err != nil {
		t.Fatalf("UpdateUser disabled: %v", err)
	}
	cfg := testLLMConfig()
	cfg.WeixinEnabled = true
	cfg.WeixinToken = "wx-token"
	cfg.WeixinAccountID = "wx-account"
	body, err := json.Marshal(map[string]any{"app_config": cfg})
	if err != nil {
		t.Fatalf("Marshal config: %v", err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/tenants/"+url.PathEscape(tenant.ID)+"/users/"+url.PathEscape(user.ID)+"/config", bytes.NewReader(body))
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("admin config disabled user status=%d body=%s", w.Code, w.Body.String())
	}
	if starts != 0 {
		t.Fatalf("disabled user config save should not start runtime, starts=%d", starts)
	}

	active := agentservice.UserStatusActive
	if _, err := svc.UpdateUser(ctx, tenant.ID, user.ID, agentservice.UpdateUserInput{Status: &active}); err != nil {
		t.Fatalf("UpdateUser active: %v", err)
	}
	tenantDisabled := agentservice.TenantStatusDisabled
	if _, err := svc.UpdateTenant(ctx, tenant.ID, agentservice.UpdateTenantInput{Status: &tenantDisabled}); err != nil {
		t.Fatalf("UpdateTenant disabled: %v", err)
	}
	req = httptest.NewRequest(http.MethodPut, "/api/v1/admin/tenants/"+url.PathEscape(tenant.ID)+"/users/"+url.PathEscape(user.ID)+"/config", bytes.NewReader(body))
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("admin config disabled tenant status=%d body=%s", w.Code, w.Body.String())
	}
	if starts != 0 {
		t.Fatalf("disabled tenant config save should not start runtime, starts=%d", starts)
	}
	if status := server.weixinRuntime.Status(agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}); status.Status != srvWeixinStatusDisabled {
		t.Fatalf("inactive principal status=%#v, want disabled", status)
	}
}

func TestWeixinQRCodeImageURLValidation(t *testing.T) {
	for _, rawURL := range []string{
		"",
		"http://liteapp.weixin.qq.com/qrcode.png",
		"https://example.com/qrcode.png",
		"https://liteapp.weixin.qq.com.evil.example/qrcode.png",
	} {
		if _, err := validateWeixinQRCodeImageURL(rawURL); err == nil {
			t.Fatalf("validateWeixinQRCodeImageURL(%q) succeeded", rawURL)
		}
	}
	u, err := validateWeixinQRCodeImageURL("https://liteapp.weixin.qq.com/qrcode.png")
	if err != nil {
		t.Fatalf("validateWeixinQRCodeImageURL valid url: %v", err)
	}
	if u.Hostname() != "liteapp.weixin.qq.com" {
		t.Fatalf("unexpected validated host: %s", u.Hostname())
	}
}

func TestConfiguredIMRuntimesRouteIncomingMessages(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		platform string
		apply    func(*corelib.AppConfig)
		contact  string
		text     string
	}{
		{platform: "telegram", apply: func(cfg *corelib.AppConfig) {
			cfg.TelegramBotEnabled = true
			cfg.TelegramBotToken = "tg-token"
		}, contact: "1001", text: "hello telegram"},
		{platform: "qq", apply: func(cfg *corelib.AppConfig) {
			cfg.QQBotEnabled = true
			cfg.QQBotAppID = "qq-app"
			cfg.QQBotAppSecret = "qq-secret"
		}, contact: "qq-openid", text: "hello qq"},
		{platform: "lansenger", apply: func(cfg *corelib.AppConfig) {
			cfg.LansengerEnabled = true
			cfg.LansengerAppID = "lx-app"
			cfg.LansengerAppSecret = "lx-secret"
			cfg.LansengerGatewayURL = "https://lansenger.example"
		}, contact: "lx-user", text: "hello lansenger"},
	} {
		t.Run(tc.platform, func(t *testing.T) {
			svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
			if err != nil {
				t.Fatalf("CreateTenant: %v", err)
			}
			user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
			if err != nil {
				t.Fatalf("CreateUser: %v", err)
			}
			p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
			cfg := testLLMConfig()
			tc.apply(&cfg)
			if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
				t.Fatalf("UpdateUserConfig: %v", err)
			}
			manager := newSrvIMGatewayManager(svc)
			starts := 0
			stops := 0
			var gateway *fakeSrvIMGateway
			var captured func(srvIMIncomingMessage)
			manager.factories = map[string]srvIMGatewayFactory{
				tc.platform: {
					ConfigKey: func(corelib.AppConfig) (string, bool) {
						return tc.platform + "-config", true
					},
					New: func(cfg corelib.AppConfig, handler func(srvIMIncomingMessage)) srvIMGateway {
						captured = handler
						gateway = &fakeSrvIMGateway{starts: &starts, stops: &stops}
						return gateway
					},
				},
			}
			manager.SyncPrincipal(ctx, p, cfg)
			if starts != 1 || captured == nil || gateway == nil {
				t.Fatalf("runtime not started: starts=%d captured=%v gateway=%#v", starts, captured != nil, gateway)
			}
			if status := manager.Status(p, tc.platform); status.Status != srvWeixinStatusConnected {
				t.Fatalf("runtime status = %#v, want connected", status)
			}
			captured(srvIMIncomingMessage{
				Platform:      tc.platform,
				ContactID:     tc.contact,
				Title:         tc.platform + " " + tc.contact,
				Text:          tc.text,
				ClientEventID: tc.platform + "-event-1",
				Reply: func(ctx context.Context, text string) error {
					gateway.sent = append(gateway.sent, text)
					return nil
				},
			})
			if len(gateway.sent) != 1 || !strings.Contains(gateway.sent[0], tc.text) {
				t.Fatalf("reply not sent through %s gateway: %#v", tc.platform, gateway.sent)
			}
			instances, err := svc.ListInstances(ctx, p)
			if err != nil {
				t.Fatalf("ListInstances: %v", err)
			}
			if len(instances) != 1 || instances[0].Metadata["im_platform"] != tc.platform || instances[0].Metadata["im_runtime_key"] != "maclawsrv:im:"+tc.platform {
				t.Fatalf("unexpected instances: %#v", instances)
			}
			sessions, err := svc.ListSessions(ctx, p, instances[0].ID, agentservice.ListSessionsInput{})
			if err != nil {
				t.Fatalf("ListSessions: %v", err)
			}
			if len(sessions) != 1 || sessions[0].Metadata["im_platform"] != tc.platform || sessions[0].Metadata["contact_id"] != tc.contact {
				t.Fatalf("unexpected sessions: %#v", sessions)
			}
			manager.factories[tc.platform] = srvIMGatewayFactory{
				ConfigKey: func(corelib.AppConfig) (string, bool) {
					return "", false
				},
				New: func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway {
					t.Fatal("disabled runtime must not construct gateway")
					return nil
				},
			}
			manager.SyncPrincipal(ctx, p, testLLMConfig())
			if stops != 1 {
				t.Fatalf("runtime stops = %d, want 1", stops)
			}
			if status := manager.Status(p, tc.platform); status.Status != srvWeixinStatusDisabled {
				t.Fatalf("disabled runtime status = %#v", status)
			}
		})
	}
}

func TestConfiguredIMRuntimeTranscribesVoiceBeforeAgent(t *testing.T) {
	ctx := context.Background()
	dataRoot := t.TempDir()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: dataRoot, TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.TelegramBotEnabled = true
	cfg.TelegramBotToken = "tg-token"
	cfg.ASREnabled = false
	if _, err := svc.UpdateDefaultClientConfig(ctx, cfg); err != nil {
		t.Fatalf("UpdateDefaultClientConfig: %v", err)
	}
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dataRoot, "models"), 0o755); err != nil {
		t.Fatalf("create models dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataRoot, "models", srvASRModelFilename), testGGUFModelBytes(), 0o644); err != nil {
		t.Fatalf("write asr model marker: %v", err)
	}
	fakeASR := &fakeSrvASRTranscriber{text: "转写后的语音内容"}
	aiModels := newSrvAIModelManager(dataRoot)
	aiModels.asrMgr = fakeASR
	manager := newSrvIMGatewayManager(svc, aiModels)
	var captured func(srvIMIncomingMessage)
	manager.factories = map[string]srvIMGatewayFactory{
		"telegram": {
			ConfigKey: func(corelib.AppConfig) (string, bool) { return "tg-config", true },
			New: func(_ corelib.AppConfig, handler func(srvIMIncomingMessage)) srvIMGateway {
				captured = handler
				return &fakeSrvIMGateway{}
			},
		},
	}
	manager.SyncPrincipal(ctx, p, cfg)
	if captured == nil {
		t.Fatalf("telegram runtime did not capture handler")
	}
	var replies []string
	captured(srvIMIncomingMessage{
		Platform:      "telegram",
		ContactID:     "1001",
		Title:         "Telegram 1001",
		MediaType:     "voice",
		MediaName:     "voice.wav",
		MimeType:      "audio/wav",
		MediaData:     testWAVBytes(),
		MediaBytes:    len(testWAVBytes()),
		ClientEventID: "voice-event-1",
		Reply: func(_ context.Context, text string) error {
			replies = append(replies, text)
			return nil
		},
	})
	if len(fakeASR.seen) != 1 || !bytes.HasPrefix(fakeASR.seen[0], []byte("RIFF")) {
		t.Fatalf("ASR did not receive WAV payload: %#v", fakeASR.seen)
	}
	if len(replies) != 1 || !strings.Contains(replies[0], "转写后的语音内容") {
		t.Fatalf("expected reply based on ASR transcript, got %#v", replies)
	}
	instances, err := svc.ListInstances(ctx, p)
	if err != nil {
		t.Fatalf("ListInstances: %v", err)
	}
	sessions, err := svc.ListSessions(ctx, p, instances[0].ID, agentservice.ListSessionsInput{})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	messages, err := svc.ListMessages(ctx, p, instances[0].ID, sessions[0].ID, agentservice.ListMessagesInput{})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(messages) == 0 || messages[0].Content != "转写后的语音内容" || messages[0].Metadata["asr_transcript"] != "转写后的语音内容" || messages[0].Metadata["mime_type"] != "audio/wav" {
		t.Fatalf("voice transcript was not sent to agent with metadata: %#v", messages)
	}
	if len(messages[0].Attachments) != 1 || messages[0].Attachments[0].Type != "audio" || messages[0].Attachments[0].MimeType != "audio/wav" || messages[0].Attachments[0].SourceMediaID != "telegram-media:voice-event-1" {
		t.Fatalf("IM voice bytes were not published as a trusted audio attachment: %#v", messages[0].Attachments)
	}
	if strings.Contains(messages[0].Content, "[voice_base64") || strings.Contains(messages[0].Content, "workspace") {
		t.Fatalf("IM voice content leaked a bypass marker: %q", messages[0].Content)
	}
}

func TestConfiguredIMRuntimeRepliesToVoiceWithMP3File(t *testing.T) {
	ctx := context.Background()
	dataRoot := t.TempDir()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: dataRoot, TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.TelegramBotEnabled = true
	cfg.TelegramBotToken = "tg-token"
	cfg.ASREnabled = false
	cfg.TTSEnabled = false
	cfg.TTSAutoVoiceSummary = false
	if _, err := svc.UpdateDefaultClientConfig(ctx, cfg); err != nil {
		t.Fatalf("UpdateDefaultClientConfig: %v", err)
	}
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dataRoot, "models"), 0o755); err != nil {
		t.Fatalf("create models dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataRoot, "models", srvASRModelFilename), testGGUFModelBytes(), 0o644); err != nil {
		t.Fatalf("write asr model marker: %v", err)
	}
	seedReadyTTSModel(t, dataRoot)
	originalMP3 := srvPreparePlayableVoiceMP3
	defer func() { srvPreparePlayableVoiceMP3 = originalMP3 }()
	srvPreparePlayableVoiceMP3 = func(_ context.Context, name string, wav []byte) (tts.PlayableVoiceFile, error) {
		if name != "voice.wav" {
			t.Fatalf("mp3 encoder name = %q", name)
		}
		if !bytes.HasPrefix(wav, []byte("RIFF")) {
			t.Fatalf("mp3 encoder input is not WAV: %q", wav)
		}
		return tts.PlayableVoiceFile{Data: []byte("ID3-mp3"), Name: "voice.mp3", MIME: "audio/mpeg", Converted: true}, nil
	}
	fakeTTS := &fakeSrvTTSSynthesizer{wav: testWAVBytes()}
	aiModels := newSrvAIModelManager(dataRoot)
	aiModels.asrMgr = &fakeSrvASRTranscriber{text: "语音问题"}
	aiModels.ttsMgr = fakeTTS
	aiModels.ttsVoice = "zf_xiaoyi"
	manager := newSrvIMGatewayManager(svc, aiModels)
	var captured func(srvIMIncomingMessage)
	manager.factories = map[string]srvIMGatewayFactory{
		"telegram": {
			ConfigKey: func(corelib.AppConfig) (string, bool) { return "tg-config", true },
			New: func(_ corelib.AppConfig, handler func(srvIMIncomingMessage)) srvIMGateway {
				captured = handler
				return &fakeSrvIMGateway{}
			},
		},
	}
	manager.SyncPrincipal(ctx, p, cfg)
	var media struct {
		data      []byte
		fileName  string
		mediaType string
		mimeType  string
	}
	captured(srvIMIncomingMessage{
		Platform:   "telegram",
		ContactID:  "1001",
		Title:      "Telegram 1001",
		MediaType:  "voice",
		MediaName:  "voice.wav",
		MimeType:   "audio/wav",
		MediaData:  testWAVBytes(),
		MediaBytes: len(testWAVBytes()),
		Reply:      func(context.Context, string) error { return nil },
		ReplyMedia: func(_ context.Context, data []byte, fileName, mediaType, mimeType string) error {
			media.data = append([]byte(nil), data...)
			media.fileName = fileName
			media.mediaType = mediaType
			media.mimeType = mimeType
			return nil
		},
	})
	if len(fakeTTS.seen) == 0 || !strings.Contains(strings.Join(fakeTTS.seen, "\n"), "语音问题") {
		t.Fatalf("TTS did not synthesize assistant reply: %#v", fakeTTS.seen)
	}
	if string(media.data) != "ID3-mp3" || media.fileName != "assistant.mp3" || media.mediaType != "file" || media.mimeType != "audio/mpeg" {
		t.Fatalf("unexpected MP3 media reply: %#v", media)
	}
}

func TestConfiguredIMRuntimeDoesNotVoiceReplyToTextWhenAutoDisabled(t *testing.T) {
	ctx := context.Background()
	dataRoot := t.TempDir()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: dataRoot, TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.TelegramBotEnabled = true
	cfg.TelegramBotToken = "tg-token"
	cfg.TTSEnabled = true
	cfg.TTSAutoVoiceSummary = false
	if _, err := svc.UpdateDefaultClientConfig(ctx, cfg); err != nil {
		t.Fatalf("UpdateDefaultClientConfig: %v", err)
	}
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	seedReadyTTSModel(t, dataRoot)
	fakeTTS := &fakeSrvTTSSynthesizer{wav: []byte("RIFF-tts-wav")}
	aiModels := newSrvAIModelManager(dataRoot)
	aiModels.ttsMgr = fakeTTS
	aiModels.ttsVoice = "zf_xiaoyi"
	manager := newSrvIMGatewayManager(svc, aiModels)
	var captured func(srvIMIncomingMessage)
	manager.factories = map[string]srvIMGatewayFactory{
		"telegram": {
			ConfigKey: func(corelib.AppConfig) (string, bool) { return "tg-config", true },
			New: func(_ corelib.AppConfig, handler func(srvIMIncomingMessage)) srvIMGateway {
				captured = handler
				return &fakeSrvIMGateway{}
			},
		},
	}
	manager.SyncPrincipal(ctx, p, cfg)
	var mediaReplies int
	captured(srvIMIncomingMessage{
		Platform:  "telegram",
		ContactID: "1001",
		Title:     "Telegram 1001",
		Text:      "hello",
		Reply:     func(context.Context, string) error { return nil },
		ReplyMedia: func(_ context.Context, data []byte, fileName, mediaType, mimeType string) error {
			mediaReplies++
			return nil
		},
	})
	if mediaReplies != 0 || len(fakeTTS.seen) != 0 {
		t.Fatalf("text message generated voice reply: media=%d tts=%#v", mediaReplies, fakeTTS.seen)
	}
}

func TestConfiguredIMRuntimeRejectsEmptyContactID(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.TelegramBotEnabled = true
	cfg.TelegramBotToken = "token"
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	manager := newSrvIMGatewayManager(svc)
	var captured func(srvIMIncomingMessage)
	replies := 0
	manager.factories = map[string]srvIMGatewayFactory{
		"telegram": {
			ConfigKey: func(corelib.AppConfig) (string, bool) {
				return "config", true
			},
			New: func(_ corelib.AppConfig, handler func(srvIMIncomingMessage)) srvIMGateway {
				captured = handler
				return &fakeSrvIMGateway{}
			},
		},
	}
	manager.SyncPrincipal(ctx, p, cfg)
	captured(srvIMIncomingMessage{
		Platform:      "telegram",
		ContactID:     "",
		Title:         "Telegram",
		Text:          "hello",
		ClientEventID: "empty-contact",
		Reply: func(context.Context, string) error {
			replies++
			return nil
		},
	})
	if replies != 0 {
		t.Fatalf("empty contact should not reply, replies=%d", replies)
	}
	if status := manager.Status(p, "telegram"); status.Status != srvWeixinStatusError || !strings.Contains(status.LastError, "contact id") {
		t.Fatalf("empty contact should expose runtime error, got %#v", status)
	}
	instances, err := svc.ListInstances(ctx, p)
	if err != nil {
		t.Fatalf("ListInstances: %v", err)
	}
	if len(instances) != 0 {
		t.Fatalf("empty contact should not create runtime instance: %#v", instances)
	}
}

func TestConfiguredIMRuntimeGeneratesMissingClientMessageID(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.TelegramBotEnabled = true
	cfg.TelegramBotToken = "token"
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	manager := newSrvIMGatewayManager(svc)
	var captured func(srvIMIncomingMessage)
	manager.factories = map[string]srvIMGatewayFactory{
		"telegram": {
			ConfigKey: func(corelib.AppConfig) (string, bool) {
				return "config", true
			},
			New: func(_ corelib.AppConfig, handler func(srvIMIncomingMessage)) srvIMGateway {
				captured = handler
				return &fakeSrvIMGateway{}
			},
		},
	}
	manager.SyncPrincipal(ctx, p, cfg)
	captured(srvIMIncomingMessage{
		Platform:  " telegram ",
		ContactID: " contact-1 ",
		Title:     "Telegram contact-1",
		Text:      "hello without event id",
		Reply:     func(context.Context, string) error { return nil },
	})
	instances, err := svc.ListInstances(ctx, p)
	if err != nil {
		t.Fatalf("ListInstances: %v", err)
	}
	if len(instances) != 1 {
		t.Fatalf("unexpected instances: %#v", instances)
	}
	sessions, err := svc.ListSessions(ctx, p, instances[0].ID, agentservice.ListSessionsInput{})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 1 || sessions[0].Metadata["client_session_key"] != "telegram:contact-1" || sessions[0].Metadata["contact_id"] != "contact-1" {
		t.Fatalf("unexpected session metadata: %#v", sessions)
	}
	messages, err := svc.ListMessages(ctx, p, instances[0].ID, sessions[0].ID, agentservice.ListMessagesInput{})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	var userMessage *agentservice.Message
	for i := range messages {
		if messages[i].Role == agentservice.MessageRoleUser {
			userMessage = &messages[i]
			break
		}
	}
	if userMessage == nil || strings.TrimSpace(userMessage.Metadata["client_message_id"]) == "" {
		t.Fatalf("missing generated client_message_id: %#v", messages)
	}
}

func TestConfiguredIMRuntimeReplyUsesNormalizedPlatform(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	manager := newSrvIMGatewayManager(svc)
	var captured func(srvIMIncomingMessage)
	cfg := testLLMConfig()
	cfg.TelegramBotEnabled = true
	cfg.TelegramBotToken = "token"
	manager.factories = map[string]srvIMGatewayFactory{
		"telegram": {
			ConfigKey: func(corelib.AppConfig) (string, bool) {
				return "config", true
			},
			New: func(_ corelib.AppConfig, handler func(srvIMIncomingMessage)) srvIMGateway {
				captured = handler
				return &fakeSrvIMGateway{}
			},
		},
	}
	manager.SyncPrincipal(ctx, p, cfg)
	var replies []string
	captured(srvIMIncomingMessage{
		Platform:  " Telegram ",
		ContactID: "contact-1",
		Title:     "Telegram contact-1",
		Text:      "hello",
		Reply: func(_ context.Context, text string) error {
			replies = append(replies, text)
			return nil
		},
	})
	if len(replies) != 1 || !strings.Contains(replies[0], "telegram channel is not ready") {
		t.Fatalf("normalized platform reply not sent: %#v", replies)
	}
}

func TestConfiguredIMRuntimeInheritsVirtualEmployeeIdentity(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	if _, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{
		Name:        "税务顾问",
		Description: "解答企业税务问题",
		Metadata: map[string]string{
			"ve_employee_id":       "ve-tax-advisor",
			"ve_name":              "税务顾问",
			"ve_skill_description": "解答企业税务问题",
			"ve_skill_tags":        "tax, finance",
		},
	}); err != nil {
		t.Fatalf("CreateInstance template: %v", err)
	}
	manager := newSrvIMGatewayManager(svc)
	instanceID, err := manager.ensureInstance(ctx, p, "telegram")
	if err != nil {
		t.Fatalf("ensureInstance: %v", err)
	}
	inst, err := svc.GetInstance(ctx, p, instanceID)
	if err != nil {
		t.Fatalf("GetInstance: %v", err)
	}
	if inst.Name != "税务顾问" || inst.Description != "解答企业税务问题" {
		t.Fatalf("unexpected runtime identity: %#v", inst)
	}
	if inst.Metadata["ve_employee_id"] != "ve-tax-advisor" || inst.Metadata["ve_skill_tags"] != "tax, finance" || inst.Metadata["im_platform"] != "telegram" {
		t.Fatalf("unexpected runtime metadata: %#v", inst.Metadata)
	}
}

func TestConfiguredIMRuntimeKeepsDefaultIdentityWithoutVirtualEmployeeTemplate(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	if _, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{
		Name:        "普通实例",
		Description: "普通描述",
		Metadata:    map[string]string{"channel": "ve-platform-web"},
	}); err != nil {
		t.Fatalf("CreateInstance plain: %v", err)
	}
	manager := newSrvIMGatewayManager(svc)
	instanceID, err := manager.ensureInstance(ctx, p, "telegram")
	if err != nil {
		t.Fatalf("ensureInstance: %v", err)
	}
	inst, err := svc.GetInstance(ctx, p, instanceID)
	if err != nil {
		t.Fatalf("GetInstance: %v", err)
	}
	if inst.Name != "Telegram Assistant" || inst.Description != "MaClawSrv telegram runtime" {
		t.Fatalf("plain instance should not override IM identity: %#v", inst)
	}
	if _, ok := inst.Metadata["ve_name"]; ok {
		t.Fatalf("plain instance should not inject VE metadata: %#v", inst.Metadata)
	}
}

func TestConfiguredIMRuntimePrefersMostRecentVirtualEmployeeIdentity(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	older, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{
		Name:        "旧角色",
		Description: "旧描述",
		Metadata: map[string]string{
			"ve_employee_id":       "ve-old",
			"ve_name":              "旧角色",
			"ve_skill_description": "旧描述",
		},
	})
	if err != nil {
		t.Fatalf("CreateInstance older: %v", err)
	}
	if _, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{
		Name:        "新角色",
		Description: "新描述",
		Metadata: map[string]string{
			"ve_employee_id":       "ve-new",
			"ve_name":              "新角色",
			"ve_skill_description": "新描述",
		},
	}); err != nil {
		t.Fatalf("CreateInstance newer: %v", err)
	}
	time.Sleep(2 * time.Millisecond)
	oldDesc := "旧描述-已更新"
	if _, err := svc.UpdateInstance(ctx, p, older.ID, agentservice.UpdateInstanceInput{Description: &oldDesc}); err != nil {
		t.Fatalf("UpdateInstance older: %v", err)
	}
	manager := newSrvIMGatewayManager(svc)
	instanceID, err := manager.ensureInstance(ctx, p, "telegram")
	if err != nil {
		t.Fatalf("ensureInstance: %v", err)
	}
	inst, err := svc.GetInstance(ctx, p, instanceID)
	if err != nil {
		t.Fatalf("GetInstance: %v", err)
	}
	if inst.Name != older.Name || inst.Metadata["ve_employee_id"] != older.Metadata["ve_employee_id"] {
		t.Fatalf("expected latest VE instance to drive IM identity: %#v", inst)
	}
}

func TestConfiguredIMRuntimePreservesNonIdentityRuntimeMetadata(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	if _, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{
		Name:        "法务助手",
		Description: "负责法务问答",
		Metadata: map[string]string{
			"ve_employee_id":       "ve-legal",
			"ve_name":              "法务助手",
			"ve_skill_description": "负责法务问答",
		},
	}); err != nil {
		t.Fatalf("CreateInstance template: %v", err)
	}
	runtime, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{
		Name:        "Telegram Assistant",
		Description: "MaClawSrv telegram runtime",
		Metadata: map[string]string{
			"im_runtime_key": "maclawsrv:im:telegram",
			"im_platform":    "telegram",
			"custom_flag":    "keep-me",
		},
	})
	if err != nil {
		t.Fatalf("CreateInstance runtime: %v", err)
	}
	manager := newSrvIMGatewayManager(svc)
	instanceID, err := manager.ensureInstance(ctx, p, "telegram")
	if err != nil {
		t.Fatalf("ensureInstance: %v", err)
	}
	if instanceID != runtime.ID {
		t.Fatalf("expected existing runtime instance, got %s want %s", instanceID, runtime.ID)
	}
	inst, err := svc.GetInstance(ctx, p, instanceID)
	if err != nil {
		t.Fatalf("GetInstance: %v", err)
	}
	if inst.Metadata["custom_flag"] != "keep-me" {
		t.Fatalf("non-identity runtime metadata should be preserved: %#v", inst.Metadata)
	}
	if inst.Metadata["ve_employee_id"] != "ve-legal" {
		t.Fatalf("VE identity metadata should still sync: %#v", inst.Metadata)
	}
}

func TestConfiguredIMRuntimeRecreatesDeletedCachedInstanceOnMessage(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.TelegramBotEnabled = true
	cfg.TelegramBotToken = "tg-token"
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	manager := newSrvIMGatewayManager(svc)
	var handler func(srvIMIncomingMessage)
	manager.factories["telegram"] = srvIMGatewayFactory{
		ConfigKey: srvTelegramRuntimeConfigKey,
		New: func(_ corelib.AppConfig, h func(srvIMIncomingMessage)) srvIMGateway {
			handler = h
			return &fakeSrvIMGateway{}
		},
	}
	manager.SyncPrincipal(ctx, p, cfg)
	instanceID, err := manager.ensureInstance(ctx, p, "telegram")
	if err != nil {
		t.Fatalf("ensureInstance: %v", err)
	}
	if err := svc.DeleteInstance(ctx, p, instanceID); err != nil {
		t.Fatalf("DeleteInstance: %v", err)
	}
	var replies []string
	handler(srvIMIncomingMessage{
		Platform:  "telegram",
		ContactID: "tg-contact-recreate",
		Title:     "Telegram tg-contact-recreate",
		Text:      "hello after delete",
		Reply: func(_ context.Context, text string) error {
			replies = append(replies, text)
			return nil
		},
	})
	instances, err := svc.ListInstances(ctx, p)
	if err != nil {
		t.Fatalf("ListInstances: %v", err)
	}
	if len(instances) != 1 || instances[0].ID == instanceID {
		t.Fatalf("expected recreated runtime instance, got %#v", instances)
	}
	if len(replies) != 1 || !strings.Contains(replies[0], "hello after delete") {
		t.Fatalf("expected successful reply after recreation, got %#v", replies)
	}
}

func TestConfiguredIMRuntimeSameConfigDoesNotRecreateGateway(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.TelegramBotEnabled = true
	cfg.TelegramBotToken = "same-token"
	manager := newSrvIMGatewayManager(svc)
	constructed := 0
	starts := 0
	manager.factories = map[string]srvIMGatewayFactory{
		"telegram": {
			ConfigKey: func(corelib.AppConfig) (string, bool) {
				return "same-config", true
			},
			New: func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway {
				constructed++
				return &fakeSrvIMGateway{starts: &starts}
			},
		},
	}
	manager.SyncPrincipal(ctx, p, cfg)
	manager.SyncPrincipal(ctx, p, cfg)
	if constructed != 1 || starts != 1 {
		t.Fatalf("same config should reuse runtime, constructed=%d starts=%d", constructed, starts)
	}
}

func TestConfiguredIMRuntimeFactoryCanObserveStatusWithoutDeadlock(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.TelegramBotEnabled = true
	cfg.TelegramBotToken = "token"
	manager := newSrvIMGatewayManager(svc)
	starts := 0
	manager.factories = map[string]srvIMGatewayFactory{
		"telegram": {
			ConfigKey: func(corelib.AppConfig) (string, bool) {
				return "config", true
			},
			New: func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway {
				if status := manager.Status(p, "telegram"); status.Status != srvWeixinStatusConnecting {
					t.Fatalf("factory should observe connecting placeholder, got %#v", status)
				}
				return &fakeSrvIMGateway{starts: &starts}
			},
		},
	}
	done := make(chan struct{})
	go func() {
		manager.SyncPrincipal(ctx, p, cfg)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("SyncPrincipal deadlocked while factory observed status")
	}
	if starts != 1 || manager.Status(p, "telegram").Status != srvWeixinStatusConnected {
		t.Fatalf("runtime not connected after factory status observation: starts=%d status=%#v", starts, manager.Status(p, "telegram"))
	}
}

func TestConfiguredIMRuntimeStartSuccessMarksConnectedWithoutGatewayStatus(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.QQBotEnabled = true
	cfg.QQBotAppID = "qq-app"
	cfg.QQBotAppSecret = "qq-secret"
	manager := newSrvIMGatewayManager(svc)
	manager.factories = map[string]srvIMGatewayFactory{
		"qq": {
			ConfigKey: func(corelib.AppConfig) (string, bool) {
				return "qq-config", true
			},
			New: func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway {
				return &fakeSrvIMGateway{skipStatus: true}
			},
		},
	}
	manager.SyncPrincipal(ctx, p, cfg)
	if status := manager.Status(p, "qq"); status.Status != srvWeixinStatusConnected {
		t.Fatalf("successful gateway start should mark runtime connected, got %#v", status)
	}
}

func TestConfiguredIMRuntimeStaleFactoryResultIsStopped(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfgOld := testLLMConfig()
	cfgOld.TelegramBotEnabled = true
	cfgOld.TelegramBotToken = "old-token"
	cfgNew := cfgOld
	cfgNew.TelegramBotToken = "new-token"
	manager := newSrvIMGatewayManager(svc)
	oldFactoryEntered := make(chan struct{})
	releaseOldFactory := make(chan struct{})
	oldStarts, oldStops := 0, 0
	newStarts, newStops := 0, 0
	manager.factories = map[string]srvIMGatewayFactory{
		"telegram": {
			ConfigKey: func(cfg corelib.AppConfig) (string, bool) {
				return cfg.TelegramBotToken, true
			},
			New: func(cfg corelib.AppConfig, _ func(srvIMIncomingMessage)) srvIMGateway {
				if cfg.TelegramBotToken == "old-token" {
					close(oldFactoryEntered)
					<-releaseOldFactory
					return &fakeSrvIMGateway{starts: &oldStarts, stops: &oldStops}
				}
				return &fakeSrvIMGateway{starts: &newStarts, stops: &newStops}
			},
		},
	}
	firstDone := make(chan struct{})
	go func() {
		manager.SyncPrincipal(ctx, p, cfgOld)
		close(firstDone)
	}()
	select {
	case <-oldFactoryEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("old factory did not start")
	}
	manager.SyncPrincipal(ctx, p, cfgNew)
	close(releaseOldFactory)
	select {
	case <-firstDone:
	case <-time.After(2 * time.Second):
		t.Fatal("old SyncPrincipal did not finish")
	}
	if oldStarts != 0 || oldStops != 1 {
		t.Fatalf("stale old gateway should be stopped without starting: starts=%d stops=%d", oldStarts, oldStops)
	}
	if newStarts != 1 || newStops != 0 {
		t.Fatalf("new gateway should be running: starts=%d stops=%d", newStarts, newStops)
	}
	status := manager.Status(p, "telegram")
	if status.Status != srvWeixinStatusConnected {
		t.Fatalf("stale factory result changed current status: %#v", status)
	}
}

func TestConfiguredIMRuntimeStoppedDuringStartDoesNotRemainRunning(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.TelegramBotEnabled = true
	cfg.TelegramBotToken = "token"
	manager := newSrvIMGatewayManager(svc)
	starts := 0
	stops := 0
	startCallbackRan := false
	manager.factories = map[string]srvIMGatewayFactory{
		"telegram": {
			ConfigKey: func(corelib.AppConfig) (string, bool) {
				return "config", true
			},
			New: func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway {
				return &fakeSrvIMGateway{
					starts: &starts,
					stops:  &stops,
					startCallback: func() {
						startCallbackRan = true
						manager.StopPrincipal(p)
					},
				}
			},
		},
	}
	manager.SyncPrincipal(ctx, p, cfg)
	if !startCallbackRan || starts != 1 || stops < 1 {
		t.Fatalf("start/stop callback did not run as expected: callback=%v starts=%d stops=%d", startCallbackRan, starts, stops)
	}
	if status := manager.Status(p, "telegram"); status.Status != srvWeixinStatusDisabled {
		t.Fatalf("runtime stopped during start should remain disabled, got %#v", status)
	}
}

func TestConfiguredIMRuntimeStartErrorStopsGateway(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.TelegramBotEnabled = true
	cfg.TelegramBotToken = "token"
	manager := newSrvIMGatewayManager(svc)
	starts := 0
	stops := 0
	manager.factories = map[string]srvIMGatewayFactory{
		"telegram": {
			ConfigKey: func(corelib.AppConfig) (string, bool) {
				return "config", true
			},
			New: func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway {
				return &fakeSrvIMGateway{starts: &starts, stops: &stops, startErr: errors.New("dial failed")}
			},
		},
	}
	manager.SyncPrincipal(ctx, p, cfg)
	status := manager.Status(p, "telegram")
	if starts != 1 || stops != 1 || status.Status != srvWeixinStatusError || !strings.Contains(status.LastError, "dial failed") {
		t.Fatalf("start error should stop gateway and expose error: starts=%d stops=%d status=%#v", starts, stops, status)
	}
}

func TestConfiguredIMRuntimeStartErrorIgnoresLateStopStatus(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.TelegramBotEnabled = true
	cfg.TelegramBotToken = "token"
	manager := newSrvIMGatewayManager(svc)
	releaseLateStopStatus := make(chan struct{})
	lateStopStatusSent := make(chan struct{})
	manager.factories = map[string]srvIMGatewayFactory{
		"telegram": {
			ConfigKey: func(corelib.AppConfig) (string, bool) {
				return "config", true
			},
			New: func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway {
				var gateway *fakeSrvIMGateway
				gateway = &fakeSrvIMGateway{
					startErr: errors.New("dial failed"),
					stopCallback: func() {
						go func() {
							<-releaseLateStopStatus
							if gateway.onStatus != nil {
								gateway.onStatus("disconnected")
							}
							close(lateStopStatusSent)
						}()
					},
				}
				return gateway
			},
		},
	}
	manager.SyncPrincipal(ctx, p, cfg)
	if status := manager.Status(p, "telegram"); status.Status != srvWeixinStatusError {
		t.Fatalf("start error should set error before late stop status, got %#v", status)
	}
	close(releaseLateStopStatus)
	select {
	case <-lateStopStatusSent:
	case <-time.After(2 * time.Second):
		t.Fatal("late stop status did not fire")
	}
	if status := manager.Status(p, "telegram"); status.Status != srvWeixinStatusError || !strings.Contains(status.LastError, "dial failed") {
		t.Fatalf("late stop status should not overwrite start error: %#v", status)
	}
}

func TestConfiguredIMRuntimeStopClearsStatusCallback(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.TelegramBotEnabled = true
	cfg.TelegramBotToken = "token"
	manager := newSrvIMGatewayManager(svc)
	var gateway *fakeSrvIMGateway
	manager.factories = map[string]srvIMGatewayFactory{
		"telegram": {
			ConfigKey: func(cfg corelib.AppConfig) (string, bool) {
				if cfg.TelegramBotEnabled {
					return cfg.TelegramBotToken, true
				}
				return "", false
			},
			New: func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway {
				gateway = &fakeSrvIMGateway{}
				return gateway
			},
		},
	}
	manager.SyncPrincipal(ctx, p, cfg)
	if gateway == nil || gateway.onStatus == nil {
		t.Fatalf("gateway did not start with status callback")
	}
	cfg.TelegramBotEnabled = false
	manager.SyncPrincipal(ctx, p, cfg)
	gateway.onStatus("connected")
	if status := manager.Status(p, "telegram"); status.Status != srvWeixinStatusDisabled {
		t.Fatalf("stopped gateway callback should not change disabled status: %#v", status)
	}
}

func TestConfiguredIMRuntimeFactoryFailureStopsOldRuntime(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.TelegramBotEnabled = true
	cfg.TelegramBotToken = "token-1"
	starts := 0
	stops := 0
	manager := newSrvIMGatewayManager(svc)
	manager.factories = map[string]srvIMGatewayFactory{
		"telegram": {
			ConfigKey: func(cfg corelib.AppConfig) (string, bool) {
				return cfg.TelegramBotToken, true
			},
			New: func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway {
				return &fakeSrvIMGateway{starts: &starts, stops: &stops}
			},
		},
	}
	manager.SyncPrincipal(ctx, p, cfg)
	if starts != 1 || manager.Status(p, "telegram").Status != srvWeixinStatusConnected {
		t.Fatalf("initial runtime not connected: starts=%d status=%#v", starts, manager.Status(p, "telegram"))
	}
	cfg.TelegramBotToken = "token-2"
	manager.factories["telegram"] = srvIMGatewayFactory{
		ConfigKey: func(cfg corelib.AppConfig) (string, bool) {
			return cfg.TelegramBotToken, true
		},
		New: func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway {
			return nil
		},
	}
	manager.SyncPrincipal(ctx, p, cfg)
	status := manager.Status(p, "telegram")
	if stops != 1 || status.Status != srvWeixinStatusError || !strings.Contains(status.LastError, "returned nil") {
		t.Fatalf("factory failure should stop old runtime and expose error: stops=%d status=%#v", stops, status)
	}
}

func TestConfiguredIMRuntimeMissingConfigResolverExposesError(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.TelegramBotEnabled = true
	cfg.TelegramBotToken = "token-1"
	starts := 0
	stops := 0
	manager := newSrvIMGatewayManager(svc)
	manager.factories = map[string]srvIMGatewayFactory{
		"telegram": {
			ConfigKey: func(corelib.AppConfig) (string, bool) {
				return "config-1", true
			},
			New: func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway {
				return &fakeSrvIMGateway{starts: &starts, stops: &stops}
			},
		},
	}
	manager.SyncPrincipal(ctx, p, cfg)
	manager.factories["telegram"] = srvIMGatewayFactory{New: func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway {
		t.Fatal("missing config resolver must not construct gateway")
		return nil
	}}
	manager.SyncPrincipal(ctx, p, cfg)
	status := manager.Status(p, "telegram")
	if starts != 1 || stops != 1 || status.Status != srvWeixinStatusError || !strings.Contains(status.LastError, "resolver") {
		t.Fatalf("missing resolver should stop old runtime and expose error: starts=%d stops=%d status=%#v", starts, stops, status)
	}
}

func TestConfiguredIMRuntimeStatusEndpoint(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(p)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	qqStarts := 0
	lansengerStarts := 0
	server.imRuntime.factories = map[string]srvIMGatewayFactory{
		"qq": {
			ConfigKey: func(corelib.AppConfig) (string, bool) {
				return "qq-config", true
			},
			New: func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway {
				return &fakeSrvIMGateway{starts: &qqStarts}
			},
		},
		"telegram": {
			ConfigKey: func(corelib.AppConfig) (string, bool) {
				return "", false
			},
			New: func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway {
				t.Fatal("disabled telegram must not construct gateway")
				return nil
			},
		},
		"lansenger": {
			ConfigKey: func(corelib.AppConfig) (string, bool) {
				return "lansenger-config", true
			},
			New: func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway {
				return &fakeSrvIMGateway{starts: &lansengerStarts}
			},
		},
	}
	cfg := testLLMConfig()
	cfg.QQBotEnabled = true
	cfg.QQBotAppID = "qq-app"
	cfg.QQBotAppSecret = "qq-secret"
	cfg.LansengerEnabled = true
	cfg.LansengerAppID = "lx-app"
	cfg.LansengerAppSecret = "lx-secret"
	cfg.LansengerGatewayURL = "https://lansenger.example"
	cfg.ThirdPartyGatewayEnabled = true
	cfg.ThirdPartyGatewayToken = "thirdparty-status-token"
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	server.syncIMRuntimeFromRawConfig(ctx, p)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/im/status", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status endpoint = %d body=%s", w.Code, w.Body.String())
	}
	var out struct {
		Items map[string]srvIMRuntimeStatus `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if out.Items["qq"].Status != srvWeixinStatusConnected || out.Items["lansenger"].Status != srvWeixinStatusConnected || out.Items["telegram"].Status != srvWeixinStatusDisabled || out.Items["thirdparty"].Status != srvWeixinStatusConnected {
		t.Fatalf("unexpected IM statuses: %#v", out.Items)
	}
	if qqStarts != 1 || lansengerStarts != 1 {
		t.Fatalf("unexpected starts: qq=%d lansenger=%d", qqStarts, lansengerStarts)
	}
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("second status endpoint = %d body=%s", w.Code, w.Body.String())
	}
	if qqStarts != 1 || lansengerStarts != 1 {
		t.Fatalf("status endpoint should be read-only, starts: qq=%d lansenger=%d", qqStarts, lansengerStarts)
	}
}

func TestConfiguredIMRuntimeStartupSkipsDisabledTenant(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.TelegramBotEnabled = true
	cfg.TelegramBotToken = "tg-token"
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	disabled := agentservice.TenantStatusDisabled
	if _, err := svc.UpdateTenant(ctx, tenant.ID, agentservice.UpdateTenantInput{Status: &disabled}); err != nil {
		t.Fatalf("UpdateTenant disabled: %v", err)
	}
	server := &HTTPServer{svc: svc, imRuntime: newSrvIMGatewayManager(svc)}
	starts := 0
	server.imRuntime.factories["telegram"] = srvIMGatewayFactory{
		ConfigKey: srvTelegramRuntimeConfigKey,
		New: func(corelib.AppConfig, func(srvIMIncomingMessage)) srvIMGateway {
			starts++
			return &fakeSrvIMGateway{}
		},
	}
	server.startConfiguredIMRuntimes(ctx)
	if starts != 0 {
		t.Fatalf("disabled-tenant startup should not start runtime, starts=%d", starts)
	}
	if status := server.imRuntime.Status(p, "telegram"); status.Status != srvWeixinStatusDisabled {
		t.Fatalf("runtime status = %#v, want disabled", status)
	}
}

func TestConfiguredIMRuntimeResumeTenantOnlyStartsTargetTenant(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenantA, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant A"})
	if err != nil {
		t.Fatalf("CreateTenant A: %v", err)
	}
	tenantB, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant B"})
	if err != nil {
		t.Fatalf("CreateTenant B: %v", err)
	}
	userA, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenantA.ID, Name: "User A"})
	if err != nil {
		t.Fatalf("CreateUser A: %v", err)
	}
	userB, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenantB.ID, Name: "User B"})
	if err != nil {
		t.Fatalf("CreateUser B: %v", err)
	}
	cfgA := testLLMConfig()
	cfgA.TelegramBotEnabled = true
	cfgA.TelegramBotToken = "tg-token-a"
	cfgB := testLLMConfig()
	cfgB.TelegramBotEnabled = true
	cfgB.TelegramBotToken = "tg-token-b"
	if _, err := svc.UpdateUserConfig(ctx, agentservice.Principal{TenantID: tenantA.ID, UserID: userA.ID}, cfgA); err != nil {
		t.Fatalf("UpdateUserConfig A: %v", err)
	}
	if _, err := svc.UpdateUserConfig(ctx, agentservice.Principal{TenantID: tenantB.ID, UserID: userB.ID}, cfgB); err != nil {
		t.Fatalf("UpdateUserConfig B: %v", err)
	}
	disabled := agentservice.TenantStatusDisabled
	if _, err := svc.UpdateTenant(ctx, tenantA.ID, agentservice.UpdateTenantInput{Status: &disabled}); err != nil {
		t.Fatalf("UpdateTenant A disabled: %v", err)
	}
	server := &HTTPServer{svc: svc, adminSecret: "admin-secret", imRuntime: newSrvIMGatewayManager(svc)}
	startsByToken := map[string]int{}
	server.imRuntime.factories["telegram"] = srvIMGatewayFactory{
		ConfigKey: srvTelegramRuntimeConfigKey,
		New: func(cfg corelib.AppConfig, _ func(srvIMIncomingMessage)) srvIMGateway {
			startsByToken[cfg.TelegramBotToken]++
			return &fakeSrvIMGateway{}
		},
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenants/"+url.PathEscape(tenantA.ID)+"/resume", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	req.SetPathValue("tenantId", tenantA.ID)
	w := httptest.NewRecorder()
	server.updateTenantLifecycleStatus(w, req, agentservice.TenantStatusActive, "admin.tenant_resumed")
	if w.Code != http.StatusOK {
		t.Fatalf("resume tenant status=%d body=%s", w.Code, w.Body.String())
	}
	if startsByToken["tg-token-a"] != 1 {
		t.Fatalf("resumed tenant runtime starts=%d, want 1", startsByToken["tg-token-a"])
	}
	if startsByToken["tg-token-b"] != 0 {
		t.Fatalf("other tenant runtime should stay stopped, starts=%d", startsByToken["tg-token-b"])
	}
}

func TestWeixinQRPollTimeoutStaysWaiting(t *testing.T) {
	resp := weixinQRPollErrorResponse(context.DeadlineExceeded)
	if resp["status"] != weixin.QRLoginStatusWait.String() || resp["retryable"] != true || resp["error"] != nil {
		t.Fatalf("retryable poll timeout should stay waiting without user-visible error: %#v", resp)
	}
	if msg := weixinQRPollMessage(weixin.QRLoginStatusWait, &weixin.QRLoginResult{Message: "timeout"}); msg != "" {
		t.Fatalf("wait timeout message should be hidden, got %q", msg)
	}
	if msg := weixinQRPollMessage(weixin.QRLoginStatus("waiting"), &weixin.QRLoginResult{Message: "timeout"}); msg != "" {
		t.Fatalf("wait alias timeout message should be hidden, got %q", msg)
	}
	if status := normalizeWeixinQRPollStatus(weixin.QRLoginStatusUnknown, &weixin.QRLoginResult{Message: "timeout"}); status != weixin.QRLoginStatusWait {
		t.Fatalf("message timeout should normalize to wait, got %q", status)
	}
	if msg := weixinQRPollMessage(weixin.QRLoginStatusUnknown, &weixin.QRLoginResult{Message: "timeout"}); msg != "" {
		t.Fatalf("unknown timeout message should be hidden, got %q", msg)
	}
	if msg := weixinQRPollMessage(weixin.QRLoginStatusScanned, &weixin.QRLoginResult{Message: "scanned"}); msg != "scanned" {
		t.Fatalf("non-wait status message should be kept, got %q", msg)
	}
}

func TestThirdPartyGatewayRoutesMessageToUserAssistant(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.ThirdPartyGatewayEnabled = true
	cfg.ThirdPartyGatewayToken = "gateway-token"
	if _, err := svc.UpdateUserConfig(context.Background(), p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	handshakeBody := bytes.NewBufferString(`{"clientId":"client-a"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/handshake", handshakeBody)
	req.Header.Set("Authorization", "Bearer gateway-token")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"protocolVersion"`) {
		t.Fatalf("handshake = %d body=%s", w.Code, w.Body.String())
	}
	var handshake coreim.ThirdPartyGatewayHandshakeResponse
	if err := json.Unmarshal(w.Body.Bytes(), &handshake); err != nil {
		t.Fatalf("decode handshake: %v", err)
	}
	if handshake.Mode != coreim.ThirdPartyGatewayMode {
		t.Fatalf("handshake mode = %q, want %q", handshake.Mode, coreim.ThirdPartyGatewayMode)
	}
	if handshake.Limits["maxBodyBytes"] != coreim.ThirdPartyMaxBodyBytes || handshake.Limits["maxMediaBytes"] != coreim.ThirdPartyMaxMediaBytes {
		t.Fatalf("handshake limits should come from corelib/im: %#v", handshake.Limits)
	}
	if !handshake.Features["server_media_upload"] || !handshake.Features["tool_result"] {
		t.Fatalf("handshake features should come from corelib/im: %#v", handshake.Features)
	}

	incoming := `{"clientId":"client-a","eventId":"evt-1","conversationId":"room-1","message":{"type":"text","text":"hello third party"}}`
	req = httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/incoming", bytes.NewBufferString(incoming))
	req.Header.Set("Authorization", "Bearer gateway-token")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"accepted":true`) {
		t.Fatalf("incoming = %d body=%s", w.Code, w.Body.String())
	}

	var out struct {
		Messages []srvThirdPartyOutgoingMessage `json:"messages"`
	}
	for i := 0; i < 20; i++ {
		req = httptest.NewRequest(http.MethodGet, "/api/im-gateway/v1/outgoing?clientId=client-a&timeout=0", nil)
		req.Header.Set("Authorization", "Bearer gateway-token")
		w = httptest.NewRecorder()
		server.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("outgoing = %d body=%s", w.Code, w.Body.String())
		}
		out = struct {
			Messages []srvThirdPartyOutgoingMessage `json:"messages"`
		}{}
		if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
			t.Fatalf("decode outgoing: %v", err)
		}
		if len(out.Messages) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(out.Messages) != 1 || !strings.Contains(out.Messages[0].Text, "hello third party") {
		t.Fatalf("outgoing messages = %#v", out.Messages)
	}

	ack := fmt.Sprintf(`{"clientId":"client-a","messageIds":["%s"],"status":"delivered"}`, out.Messages[0].ID)
	req = httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/ack", bytes.NewBufferString(ack))
	req.Header.Set("Authorization", "Bearer gateway-token")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("ack = %d body=%s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/im-gateway/v1/outgoing?clientId=client-a&cursor=0&timeout=0", nil)
	req.Header.Set("Authorization", "Bearer gateway-token")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("outgoing after ack = %d body=%s", w.Code, w.Body.String())
	}
	var afterAck struct {
		Messages   []srvThirdPartyOutgoingMessage `json:"messages"`
		NextCursor string                         `json:"nextCursor"`
	}
	if err := json.NewDecoder(w.Body).Decode(&afterAck); err != nil {
		t.Fatalf("decode outgoing after ack: %v", err)
	}
	if len(afterAck.Messages) != 0 || afterAck.NextCursor == "" || afterAck.NextCursor == "0" {
		t.Fatalf("acked message should not be redelivered and cursor should advance: %#v", afterAck)
	}
}

func TestThirdPartyGatewayProvidesServerMediaUploadAndDownloadURL(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.ThirdPartyGatewayEnabled = true
	cfg.ThirdPartyGatewayToken = "gateway-token"
	if _, err := svc.UpdateUserConfig(context.Background(), p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	body := `{"clientId":"client-a","type":"image","fileName":"screen.png","mimeType":"image/png","sizeBytes":11}`
	req := httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/media/upload-url", bytes.NewBufferString(body))
	req.Host = "gateway.example.test"
	req.Header.Set("Authorization", "Bearer gateway-token")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("upload-url = %d body=%s", w.Code, w.Body.String())
	}
	var prepared coreim.ThirdPartyMediaPrepareResponse
	if err := json.NewDecoder(w.Body).Decode(&prepared); err != nil {
		t.Fatalf("decode upload-url: %v", err)
	}
	if prepared.Upload.Method != http.MethodPut || prepared.Upload.URL == "" || prepared.Download.URL == "" {
		t.Fatalf("unexpected prepared media: %#v", prepared)
	}
	if strings.Contains(prepared.Media.URL, "127.0.0.1") {
		t.Fatalf("media URL should be server-owned, got %q", prepared.Media.URL)
	}

	uploadURL, err := url.Parse(prepared.Upload.URL)
	if err != nil {
		t.Fatalf("parse upload url: %v", err)
	}
	req = httptest.NewRequest(http.MethodPut, uploadURL.RequestURI(), bytes.NewBufferString("hello image"))
	req.Header.Set("Content-Type", "image/png")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("upload = %d body=%s", w.Code, w.Body.String())
	}

	downloadURL, err := url.Parse(prepared.Download.URL)
	if err != nil {
		t.Fatalf("parse download url: %v", err)
	}
	req = httptest.NewRequest(http.MethodGet, downloadURL.RequestURI(), nil)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Body.String() != "hello image" || w.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("download = %d ct=%q body=%q", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
}

func TestThirdPartyGatewayBaseURLSanitizesForwardedHeaders(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/media/upload-url", nil)
	req.Host = "gateway.example.test"
	req.Header.Set("X-Forwarded-Proto", "javascript")
	req.Header.Set("X-Forwarded-Host", "evil.example\\@bad")
	if got := coreim.ThirdPartyGatewayBaseURL(req); got != "http://127.0.0.1/api/im-gateway/v1" {
		t.Fatalf("bad forwarded headers should be sanitized, got %q", got)
	}

	req.Header.Set("X-Forwarded-Proto", "https, http")
	req.Header.Set("X-Forwarded-Host", "maclaw.example.test:18443, proxy.local")
	if got := coreim.ThirdPartyGatewayBaseURL(req); got != "https://maclaw.example.test:18443/api/im-gateway/v1" {
		t.Fatalf("safe forwarded headers should be preserved, got %q", got)
	}
}

func TestThirdPartyGatewayBuildsAgentAttachmentsForSmallDirectMedia(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	p := agentservice.Principal{TenantID: "tenant-a", UserID: "user-a"}
	req := srvThirdPartyIncomingRequest{
		ClientID:       "client-a",
		EventID:        "evt-small",
		ConversationID: "room-a",
		Message: srvThirdPartyMessageBody{
			Type: "file",
			Text: "read this",
			Attachments: []srvThirdPartyMessageMediaRef{{
				Type:     "file",
				FileName: "note.txt",
				MimeType: "text/plain",
				Data:     base64.StdEncoding.EncodeToString([]byte("hello agent")),
			}},
		},
	}
	if err := normalizeThirdPartyIncomingRequest(&req); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	content, attachments := manager.thirdPartyAgentInput(p, req, "")
	if len(attachments) != 1 {
		t.Fatalf("attachments len = %d, want 1; content=%s", len(attachments), content)
	}
	if attachments[0].FileName != "note.txt" || attachments[0].Data == "" {
		t.Fatalf("unexpected attachment: %#v", attachments[0])
	}
	if !strings.Contains(content, "trusted host input") || !strings.Contains(content, "hello agent") {
		t.Fatalf("content should explain and inline text attachment: %q", content)
	}
}

func TestThirdPartyGatewayKeepsLargeUnrecognizedMediaAsURLForAgent(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	p := agentservice.Principal{TenantID: "tenant-a", UserID: "user-a"}
	large := bytes.Repeat([]byte("x"), coreim.ThirdPartyMaxDirectBytes+1)
	manager.media["media-large"] = &srvThirdPartyMediaObject{
		Principal: p,
		ClientID:  "client-a",
		ID:        "media-large",
		Token:     "token",
		Type:      "file",
		FileName:  "blob.bin",
		MimeType:  "application/octet-stream",
		Data:      large,
		Uploaded:  true,
	}
	req := srvThirdPartyIncomingRequest{
		ClientID:       "client-a",
		EventID:        "evt-large",
		ConversationID: "room-a",
		Message: srvThirdPartyMessageBody{
			Type: "file",
			Attachments: []srvThirdPartyMessageMediaRef{{
				ID:       "media-large",
				Type:     "file",
				MimeType: "application/octet-stream",
				FileName: "blob.bin",
			}},
		},
	}
	if err := normalizeThirdPartyIncomingRequest(&req); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	content, attachments := manager.thirdPartyAgentInput(p, req, "")
	if len(attachments) != 0 {
		t.Fatalf("unrecognized large media should not be inlined: %#v", attachments)
	}
	if !strings.Contains(content, "available as server media id media-large") {
		t.Fatalf("content should expose server media id: %q", content)
	}
}

func TestThirdPartyGatewayPublishesLargeOfficeAsTrustedDocument(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	principal := agentservice.Principal{TenantID: "tenant-a", UserID: "user-a"}
	data := bytes.Repeat([]byte("office-document"), coreim.ThirdPartyMaxDirectBytes/len("office-document")+1)
	manager.media["office-large"] = &srvThirdPartyMediaObject{
		Principal: principal,
		ClientID:  "client-a",
		ID:        "office-large",
		Token:     "token",
		Type:      "file",
		FileName:  "report.docx",
		MimeType:  "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		Data:      data,
		Uploaded:  true,
	}
	req := srvThirdPartyIncomingRequest{ClientID: "client-a", EventID: "evt-office-large", ConversationID: "room-a", Message: srvThirdPartyMessageBody{Type: "file", Attachments: []srvThirdPartyMessageMediaRef{{ID: "office-large", Type: "file"}}}}
	if err := normalizeThirdPartyIncomingRequest(&req); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if err := manager.validateIncomingMediaReferences(principal, &req); err != nil {
		t.Fatalf("validate server media: %v", err)
	}
	workspace := t.TempDir()
	content, attachments := manager.thirdPartyAgentInput(principal, req, workspace)
	if len(attachments) != 1 || attachments[0].MimeType == "" || attachments[0].Data == "" {
		t.Fatalf("large Office media must publish as a trusted host attachment: %#v", attachments)
	}
	if strings.Contains(content, workspace) || strings.Contains(attachments[0].FileName, "\\") {
		t.Fatalf("trusted office attachment leaked a path: content=%q att=%#v", content, attachments[0])
	}
	if !strings.Contains(content, "trusted host input") {
		t.Fatalf("content=%q", content)
	}
	decoded, err := base64.StdEncoding.DecodeString(attachments[0].Data)
	if err != nil || !bytes.Equal(decoded, data) {
		t.Fatalf("trusted office payload mismatch err=%v", err)
	}
}

func TestThirdPartyGatewayPublishesLargeVoiceAsTrustedAudio(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	principal := agentservice.Principal{TenantID: "tenant-a", UserID: "user-a"}
	data := bytes.Repeat([]byte("RIFF"), coreim.ThirdPartyMaxDirectBytes/4+1)
	manager.media["voice-large"] = &srvThirdPartyMediaObject{
		Principal: principal,
		ClientID:  "client-a",
		ID:        "voice-large",
		Token:     "token",
		Type:      "voice",
		FileName:  "note.ogg",
		MimeType:  "audio/ogg",
		Data:      data,
		Uploaded:  true,
	}
	req := srvThirdPartyIncomingRequest{ClientID: "client-a", EventID: "evt-voice-large", ConversationID: "room-a", Message: srvThirdPartyMessageBody{Type: "voice", Attachments: []srvThirdPartyMessageMediaRef{{ID: "voice-large", Type: "voice"}}}}
	if err := normalizeThirdPartyIncomingRequest(&req); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if err := manager.validateIncomingMediaReferences(principal, &req); err != nil {
		t.Fatalf("validate server media: %v", err)
	}
	content, attachments := manager.thirdPartyAgentInput(principal, req, t.TempDir())
	if len(attachments) != 1 || attachments[0].Type != "audio" || attachments[0].MimeType != "audio/ogg" {
		t.Fatalf("large voice must publish as trusted audio: %#v", attachments)
	}
	if strings.Contains(content, ".attachments") || strings.Contains(content, "saved to") {
		t.Fatalf("trusted audio must not leak a workspace path: %q", content)
	}
	decoded, err := base64.StdEncoding.DecodeString(attachments[0].Data)
	if err != nil || !bytes.Equal(decoded, data) {
		t.Fatalf("trusted audio payload mismatch err=%v", err)
	}
}
func TestThirdPartyGatewayRejectsExternalIncomingMediaURL(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	p := agentservice.Principal{TenantID: "tenant-a", UserID: "user-a"}
	req := srvThirdPartyIncomingRequest{
		ClientID:       "client-a",
		EventID:        "evt-external-url",
		ConversationID: "room-a",
		Message: srvThirdPartyMessageBody{
			Type: "file",
			Attachments: []srvThirdPartyMessageMediaRef{{
				Type:     "file",
				FileName: "report.pdf",
				URL:      "https://third-party.example.test/report.pdf",
			}},
		},
	}
	if err := normalizeThirdPartyIncomingRequest(&req); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if err := manager.validateIncomingMediaReferences(p, &req); err == nil || !strings.Contains(err.Error(), "server media URL") {
		t.Fatalf("expected external media URL rejection, got %v", err)
	}
}

func TestThirdPartyGatewayPrepareMediaUsesDocumentLimit(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	principal := agentservice.Principal{TenantID: "tenant-a", UserID: "user-a"}
	for _, tc := range []struct {
		name     string
		fileName string
		mimeType string
		want     int64
	}{
		{name: "pdf", fileName: "report.pdf", want: agent.MaxOfficeReadFileBytes},
		{name: "doc mime", fileName: "photo.png", mimeType: "application/msword", want: agent.MaxOfficeReadFileBytes},
		{name: "ordinary media", fileName: "photo.png", mimeType: "image/png", want: coreim.ThirdPartyMaxMediaBytes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prepared, err := manager.prepareMedia(principal, coreim.ThirdPartyMediaPrepareRequest{ClientID: "client-a", Type: "file", FileName: tc.fileName, MimeType: tc.mimeType}, "http://127.0.0.1:18777/api/im-gateway/v1")
			if err != nil {
				t.Fatalf("prepareMedia: %v", err)
			}
			if prepared.Upload.MaxBytes != tc.want {
				t.Fatalf("upload max bytes = %d, want %d", prepared.Upload.MaxBytes, tc.want)
			}
		})
	}
}
func TestThirdPartyGatewayRejectsUploadSizeMismatch(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	p := agentservice.Principal{TenantID: "tenant-a", UserID: "user-a"}
	prepared, err := manager.prepareMedia(p, coreim.ThirdPartyMediaPrepareRequest{
		ClientID:  "client-a",
		Type:      "file",
		FileName:  "report.txt",
		MimeType:  "text/plain",
		SizeBytes: 8,
	}, "http://127.0.0.1:18777/api/im-gateway/v1")
	if err != nil {
		t.Fatalf("prepareMedia: %v", err)
	}
	uploadURL, err := url.Parse(prepared.Upload.URL)
	if err != nil {
		t.Fatalf("parse upload url: %v", err)
	}
	uploadReq := httptest.NewRequest(http.MethodPut, uploadURL.RequestURI(), strings.NewReader("short"))
	if err := manager.storeMediaUpload(uploadReq, prepared.Media.ID); err == nil || !strings.Contains(err.Error(), "size mismatch") {
		t.Fatalf("expected size mismatch error, got %v", err)
	}
}

func TestThirdPartyGatewayAcceptsServerMediaURLOnlyReference(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	p := agentservice.Principal{TenantID: "tenant-a", UserID: "user-a"}
	prepared, err := manager.prepareMedia(p, coreim.ThirdPartyMediaPrepareRequest{
		ClientID: "client-a",
		Type:     "file",
		FileName: "report.txt",
		MimeType: "text/plain",
	}, "http://127.0.0.1:18777/api/im-gateway/v1")
	if err != nil {
		t.Fatalf("prepareMedia: %v", err)
	}
	uploadURL, err := url.Parse(prepared.Upload.URL)
	if err != nil {
		t.Fatalf("parse upload url: %v", err)
	}
	uploadReq := httptest.NewRequest(http.MethodPut, uploadURL.RequestURI(), strings.NewReader("report-body"))
	if err := manager.storeMediaUpload(uploadReq, prepared.Media.ID); err != nil {
		t.Fatalf("storeMediaUpload: %v", err)
	}
	req := srvThirdPartyIncomingRequest{
		ClientID:       "client-a",
		EventID:        "evt-server-url",
		ConversationID: "room-a",
		Message: srvThirdPartyMessageBody{
			Type:        "file",
			Attachments: []srvThirdPartyMessageMediaRef{{Type: "file", URL: prepared.Media.URL}},
		},
	}
	if err := normalizeThirdPartyIncomingRequest(&req); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if err := manager.validateIncomingMediaReferences(p, &req); err != nil {
		t.Fatalf("validate server media url: %v", err)
	}
	if req.Message.Attachments[0].ID != prepared.Media.ID || req.Message.Attachments[0].FileName != "report.txt" {
		t.Fatalf("server media URL should be normalized to id and metadata: %#v", req.Message.Attachments[0])
	}
	content, attachments := manager.thirdPartyAgentInput(p, req, "")
	if len(attachments) != 1 || !strings.Contains(content, "trusted host input") {
		t.Fatalf("server media should be passed to agent: attachments=%#v content=%q", attachments, content)
	}
}

func TestThirdPartyGatewayServerMediaMetadataOverridesClientReference(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	principal := agentservice.Principal{TenantID: "tenant-a", UserID: "user-a"}
	prepared, err := manager.prepareMedia(principal, coreim.ThirdPartyMediaPrepareRequest{ClientID: "client-a", Type: "file", FileName: "report.docx", MimeType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document"}, "http://127.0.0.1:18777/api/im-gateway/v1")
	if err != nil {
		t.Fatalf("prepareMedia: %v", err)
	}
	uploadURL, err := url.Parse(prepared.Upload.URL)
	if err != nil {
		t.Fatalf("parse upload URL: %v", err)
	}
	if err := manager.storeMediaUpload(httptest.NewRequest(http.MethodPut, uploadURL.RequestURI(), strings.NewReader("document-body")), prepared.Media.ID); err != nil {
		t.Fatalf("storeMediaUpload: %v", err)
	}
	req := srvThirdPartyIncomingRequest{ClientID: "client-a", EventID: "evt-authoritative-media", ConversationID: "room-a", Message: srvThirdPartyMessageBody{Type: "file", Attachments: []srvThirdPartyMessageMediaRef{{ID: prepared.Media.ID, Type: "file", FileName: "photo.png", MimeType: "image/png", SizeBytes: 1}}}}
	if err := normalizeThirdPartyIncomingRequest(&req); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if err := manager.validateIncomingMediaReferences(principal, &req); err != nil {
		t.Fatalf("validate server media: %v", err)
	}
	got := req.Message.Attachments[0]
	if got.FileName != "report.docx" || got.MimeType != "application/vnd.openxmlformats-officedocument.wordprocessingml.document" || got.SizeBytes != int64(len("document-body")) {
		t.Fatalf("server media metadata must be authoritative: %#v", got)
	}
}
func TestThirdPartyGatewayNormalizesMediaMessages(t *testing.T) {
	for _, tc := range []struct {
		name         string
		message      srvThirdPartyMessageBody
		wantType     string
		wantContains []string
	}{
		{
			name: "image single reference",
			message: srvThirdPartyMessageBody{
				Type:     "image",
				Text:     "please inspect",
				FileName: "screen.png",
				MimeType: "image/png",
				URL:      "http://gateway.example/api/im-gateway/v1/media/image-media-id?mediaToken=token",
			},
			wantType:     "image",
			wantContains: []string{"[Third-party image message]", "fileName=screen.png", "mimeType=image/png", "url=http://gateway.example/api/im-gateway/v1/media/image-media-id?mediaToken=token"},
		},
		{
			name: "file attachment array",
			message: srvThirdPartyMessageBody{
				Type: "file",
				Attachments: []srvThirdPartyMessageMediaRef{{
					FileName:  "report.pdf",
					MimeType:  "application/pdf",
					URL:       "http://gateway.example/api/im-gateway/v1/media/file-media-id?mediaToken=token",
					SizeBytes: 12345,
				}},
			},
			wantType:     "file",
			wantContains: []string{"[Third-party file message]", "fileName=report.pdf", "sizeBytes=12345"},
		},
		{
			name: "audio alias becomes voice",
			message: srvThirdPartyMessageBody{
				Type:       "audio",
				FileName:   "voice.ogg",
				MimeType:   "audio/ogg",
				URL:        "http://gateway.example/api/im-gateway/v1/media/voice-media-id?mediaToken=token",
				DurationMs: 3200,
			},
			wantType:     "voice",
			wantContains: []string{"[Third-party voice message]", "durationMs=3200"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := srvThirdPartyIncomingRequest{
				ClientID:       "client-a",
				EventID:        "evt-" + tc.name,
				ConversationID: "room-a",
				Message:        tc.message,
			}
			if err := normalizeThirdPartyIncomingRequest(&req); err != nil {
				t.Fatalf("normalize media message: %v", err)
			}
			if req.Message.Type != tc.wantType {
				t.Fatalf("message type = %q, want %q", req.Message.Type, tc.wantType)
			}
			if len(req.Message.Attachments) == 0 {
				t.Fatalf("expected normalized attachments")
			}
			content := coreim.ThirdPartyIncomingContent(req)
			for _, want := range tc.wantContains {
				if !strings.Contains(content, want) {
					t.Fatalf("content missing %q: %q", want, content)
				}
			}
		})
	}
}

func TestThirdPartyGatewayRejectsInvalidMediaMessages(t *testing.T) {
	for _, tc := range []struct {
		name    string
		message srvThirdPartyMessageBody
	}{
		{name: "unsupported type", message: srvThirdPartyMessageBody{Type: "video", URL: "https://example.test/v.mp4"}},
		{name: "missing reference", message: srvThirdPartyMessageBody{Type: "image"}},
		{name: "negative size", message: srvThirdPartyMessageBody{Type: "file", FileName: "bad.bin", SizeBytes: -1}},
		{name: "too many attachments", message: srvThirdPartyMessageBody{Type: "file", Attachments: make([]srvThirdPartyMessageMediaRef, coreim.ThirdPartyMaxAttachments+1)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "too many attachments" {
				for i := range tc.message.Attachments {
					tc.message.Attachments[i] = srvThirdPartyMessageMediaRef{FileName: fmt.Sprintf("file-%d.txt", i)}
				}
			}
			req := srvThirdPartyIncomingRequest{
				ClientID:       "client-a",
				EventID:        "evt-invalid-" + tc.name,
				ConversationID: "room-a",
				Message:        tc.message,
			}
			if err := normalizeThirdPartyIncomingRequest(&req); err == nil {
				t.Fatalf("expected invalid media message to fail")
			}
		})
	}
}

func TestThirdPartyRuntimeInheritsVirtualEmployeeIdentity(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	if _, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{
		Name:        "招投标助手",
		Description: "负责招投标材料整理",
		Metadata: map[string]string{
			"ve_employee_id":       "ve-bid-assistant",
			"ve_name":              "招投标助手",
			"ve_skill_description": "负责招投标材料整理",
		},
	}); err != nil {
		t.Fatalf("CreateInstance template: %v", err)
	}
	manager := newSrvThirdPartyGatewayManager(svc)
	instanceID, err := manager.ensureThirdPartyInstance(ctx, p)
	if err != nil {
		t.Fatalf("ensureThirdPartyInstance: %v", err)
	}
	inst, err := svc.GetInstance(ctx, p, instanceID)
	if err != nil {
		t.Fatalf("GetInstance: %v", err)
	}
	if inst.Name != "招投标助手" || inst.Description != "负责招投标材料整理" {
		t.Fatalf("unexpected runtime identity: %#v", inst)
	}
	if inst.Metadata["ve_employee_id"] != "ve-bid-assistant" || inst.Metadata["im_runtime_key"] != srvThirdPartyRuntimeKey || inst.Metadata["im_platform"] != "thirdparty" {
		t.Fatalf("unexpected runtime metadata: %#v", inst.Metadata)
	}
}

func TestThirdPartyRuntimeRecreatesDeletedCachedInstanceOnMessage(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	manager := newSrvThirdPartyGatewayManager(svc)
	instanceID, err := manager.ensureThirdPartyInstance(ctx, p)
	if err != nil {
		t.Fatalf("ensureThirdPartyInstance: %v", err)
	}
	if err := svc.DeleteInstance(ctx, p, instanceID); err != nil {
		t.Fatalf("DeleteInstance: %v", err)
	}
	manager.processIncoming(ctx, p, srvThirdPartyIncomingRequest{
		ClientID:       "client-a",
		EventID:        "evt-recreate",
		ConversationID: "conv-a",
		Message:        srvThirdPartyMessageBody{Type: "text", Text: "hello after delete"},
	}, "mc_in_recreate")
	instances, err := svc.ListInstances(ctx, p)
	if err != nil {
		t.Fatalf("ListInstances: %v", err)
	}
	if len(instances) != 1 || instances[0].ID == instanceID {
		t.Fatalf("expected recreated runtime instance, got %#v", instances)
	}
	clientKey := thirdPartyClientKey(p, "client-a")
	msgs, _, _, _ := manager.messagesAfter(clientKey, 0, 10)
	if len(msgs) != 1 || !strings.Contains(msgs[0].Text, "hello after delete") {
		t.Fatalf("expected successful outgoing message after recreation, got %#v", msgs)
	}
}

func TestThirdPartyGatewayRejectsUnauthorizedToken(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/handshake", bytes.NewBufferString(`{"clientId":"client-a"}`))
	req.Header.Set("Authorization", "Bearer wrong-token")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized handshake = %d body=%s", w.Code, w.Body.String())
	}
}

func TestThirdPartyGatewayRejectsOversizedProtocolFields(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	cfg := testLLMConfig()
	cfg.ThirdPartyGatewayEnabled = true
	cfg.ThirdPartyGatewayToken = "gateway-token"
	if _, err := svc.UpdateUserConfig(ctx, agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	longID := strings.Repeat("a", coreim.ThirdPartyMaxIDChars+1)
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "handshake client", method: http.MethodPost, path: "/api/im-gateway/v1/handshake", body: fmt.Sprintf(`{"clientId":%q}`, longID)},
		{name: "incoming event", method: http.MethodPost, path: "/api/im-gateway/v1/incoming", body: fmt.Sprintf(`{"clientId":"client-a","eventId":%q,"conversationId":"room-1","message":{"type":"text","text":"hello"}}`, longID)},
		{name: "incoming conversation", method: http.MethodPost, path: "/api/im-gateway/v1/incoming", body: fmt.Sprintf(`{"clientId":"client-a","eventId":"evt-1","conversationId":%q,"message":{"type":"text","text":"hello"}}`, longID)},
		{name: "outgoing client", method: http.MethodGet, path: "/api/im-gateway/v1/outgoing?clientId=" + longID + "&timeout=0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer gateway-token")
			w := httptest.NewRecorder()
			server.Handler().ServeHTTP(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("oversized field status = %d body=%s", w.Code, w.Body.String())
			}
		})
	}
	ids := make([]string, srvThirdPartyMaxAckIDs+1)
	for i := range ids {
		ids[i] = fmt.Sprintf("msg-%d", i)
	}
	bodyBytes, err := json.Marshal(map[string]any{"clientId": "client-a", "messageIds": ids})
	if err != nil {
		t.Fatalf("marshal ack: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/ack", bytes.NewReader(bodyBytes))
	req.Header.Set("Authorization", "Bearer gateway-token")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("oversized ack status = %d body=%s", w.Code, w.Body.String())
	}
}

func TestThirdPartyGatewayManagerBoundsState(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	clientKey := thirdPartyClientKey(agentservice.Principal{TenantID: "tenant", UserID: "user"}, "client-a")
	for i := 0; i < srvThirdPartyMaxSeenEvents+25; i++ {
		eventID := fmt.Sprintf("event-%d", i)
		duplicate, stored := manager.markIncoming(clientKey, eventID, "msg-"+eventID)
		if duplicate || stored == "" {
			t.Fatalf("unexpected duplicate for %s: duplicate=%v stored=%q", eventID, duplicate, stored)
		}
	}
	manager.mu.Lock()
	state := manager.clients[clientKey]
	seenLen := len(state.Seen)
	seenOrderLen := len(state.SeenOrder)
	_, oldestKept := state.Seen["event-0"]
	_, newestKept := state.Seen[fmt.Sprintf("event-%d", srvThirdPartyMaxSeenEvents+24)]
	manager.mu.Unlock()
	if seenLen != srvThirdPartyMaxSeenEvents || seenOrderLen != srvThirdPartyMaxSeenEvents || oldestKept || !newestKept {
		t.Fatalf("seen state not bounded: seen=%d order=%d oldest=%v newest=%v", seenLen, seenOrderLen, oldestKept, newestKept)
	}

	req := srvThirdPartyIncomingRequest{ClientID: "client-a", ConversationID: "room-1"}
	for i := 0; i < srvThirdPartyMaxStoredMsgs+10; i++ {
		manager.enqueue(agentservice.Principal{TenantID: "tenant", UserID: "user"}, req, srvThirdPartyOutgoingMessage{ID: fmt.Sprintf("out-%d", i), Type: "text", Text: "hello"})
	}
	manager.ack(clientKey, srvThirdPartyAckRequest{ClientID: "client-a", MessageIDs: []string{"missing", "out-0", fmt.Sprintf("out-%d", srvThirdPartyMaxStoredMsgs+9)}})
	manager.mu.Lock()
	messageLen := len(state.Messages)
	ackLen := len(state.Acked)
	_, oldAcked := state.Acked["out-0"]
	_, missingAcked := state.Acked["missing"]
	_, liveAcked := state.Acked[fmt.Sprintf("out-%d", srvThirdPartyMaxStoredMsgs+9)]
	manager.mu.Unlock()
	if messageLen != srvThirdPartyMaxStoredMsgs-1 || ackLen != 0 || oldAcked || missingAcked || liveAcked {
		t.Fatalf("message/ack state not bounded: messages=%d ack=%d old=%v missing=%v live=%v", messageLen, ackLen, oldAcked, missingAcked, liveAcked)
	}
}

func TestThirdPartyGatewayPrunesAckedHistoryBeforePendingMessages(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	principal := agentservice.Principal{TenantID: "tenant", UserID: "user"}
	clientKey := thirdPartyClientKey(principal, "client-a")
	req := srvThirdPartyIncomingRequest{ClientID: "client-a", ConversationID: "room-1"}

	// The pending control entry is deliberately oldest. Without eager ACK
	// pruning, the first newly enqueued message would evict it even though many
	// newer history entries have already been delivered.
	manager.enqueue(principal, req, srvThirdPartyOutgoingMessage{ID: "pending-control", Type: "text", Text: "pending control"})
	for i := 0; i < srvThirdPartyMaxStoredMsgs-1; i++ {
		manager.enqueue(principal, req, srvThirdPartyOutgoingMessage{ID: fmt.Sprintf("history-%d", i), Type: "text", Text: "delivered"})
	}
	acked := make([]string, 0, srvThirdPartyMaxAckIDs)
	for i := 0; i < srvThirdPartyMaxAckIDs; i++ {
		acked = append(acked, fmt.Sprintf("history-%d", i))
	}
	manager.ack(clientKey, srvThirdPartyAckRequest{ClientID: "client-a", MessageIDs: acked})

	for i := 0; i < srvThirdPartyMaxAckIDs; i++ {
		manager.enqueue(principal, req, srvThirdPartyOutgoingMessage{ID: fmt.Sprintf("new-%d", i), Type: "text", Text: "new"})
	}

	manager.mu.Lock()
	defer manager.mu.Unlock()
	state := manager.clients[clientKey]
	if len(state.Messages) != srvThirdPartyMaxStoredMsgs {
		t.Fatalf("messages = %d, want %d", len(state.Messages), srvThirdPartyMaxStoredMsgs)
	}
	if len(state.Acked) != 0 {
		t.Fatalf("acked receipts retained after pruning: %d", len(state.Acked))
	}
	foundPending := false
	for _, message := range state.Messages {
		if message.ID == "pending-control" {
			foundPending = true
			break
		}
	}
	if !foundPending {
		t.Fatal("unacknowledged control message was evicted by acknowledged history")
	}
}

func TestSrvThirdPartyGatewayEnqueueEnforcesClientCapabilities(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	principal := agentservice.Principal{TenantID: "tenant", UserID: "user"}
	clientKey := thirdPartyClientKey(principal, "text-device")
	manager.setClientCapabilities(clientKey, &agent.ClientCapabilities{Output: agent.ClientOutputCapabilities{
		Modalities: []string{"text"}, Text: &agent.ClientTextCapabilities{MaxChars: 5},
	}})
	req := srvThirdPartyIncomingRequest{ClientID: "text-device", ConversationID: "room-1"}
	manager.enqueue(principal, req, srvThirdPartyOutgoingMessage{ID: "image", Type: "image", Data: "png"})
	manager.enqueue(principal, req, srvThirdPartyOutgoingMessage{ID: "text", Type: "text", Text: "123456789"})
	manager.mu.Lock()
	messages := append([]srvThirdPartyOutgoingMessage(nil), manager.clients[clientKey].Messages...)
	manager.mu.Unlock()
	if len(messages) != 1 || messages[0].Type != "text" || messages[0].Text != "12345" {
		t.Fatalf("adapted messages=%#v", messages)
	}
}

func TestSrvThirdPartyAssistantVoiceReplyUsesInlineAudioCombination(t *testing.T) {
	dataRoot := t.TempDir()
	seedReadyTTSModel(t, dataRoot)
	fakeTTS := &fakeSrvTTSSynthesizer{wav: testWAVBytes()}
	aiModels := newSrvAIModelManager(dataRoot)
	aiModels.ttsMgr = fakeTTS
	aiModels.ttsVoice = "zf_xiaoyi"
	manager := newSrvThirdPartyGatewayManager(nil, aiModels)
	principal := agentservice.Principal{TenantID: "tenant", UserID: "user"}
	clientKey := thirdPartyClientKey(principal, "pet")
	manager.setClientCapabilities(clientKey, &agent.ClientCapabilities{Output: agent.ClientOutputCapabilities{
		Modalities:   []string{"text", "audio"},
		Preferred:    []string{"audio", "text"},
		Combinations: [][]string{{"text"}, {"audio"}, {"audio", "text"}},
		Text:         &agent.ClientTextCapabilities{MaxChars: 240},
		Audio: &agent.ClientAudioCapabilities{
			MimeTypes: []string{"audio/wav"}, Playback: true,
			DeliveryModes: []string{"inline", "url"}, MaxInlineBytes: 8192, MaxDownloadBytes: 262144,
		},
	}})
	req := srvThirdPartyIncomingRequest{ClientID: "pet", ConversationID: "room-1", Message: srvThirdPartyMessageBody{Type: "voice"}}
	manager.enqueueAssistantReply(context.Background(), principal, req, "mc-in-1", "assistant-1", "这是语音查询的回答", time.Unix(100, 0))

	manager.mu.Lock()
	messages := append([]srvThirdPartyOutgoingMessage(nil), manager.clients[clientKey].Messages...)
	manager.mu.Unlock()
	if len(messages) != 2 || messages[0].Type != "text" || messages[1].Type != "audio" {
		t.Fatalf("voice answer messages=%#v", messages)
	}
	if messages[1].Data == "" || messages[1].URL != "" || messages[1].ConversationID != "room-1" || messages[1].ReplyTo != "mc-in-1" {
		t.Fatalf("inline voice message=%#v", messages[1])
	}
	decoded, err := base64.StdEncoding.DecodeString(messages[1].Data)
	if err != nil || !bytes.Equal(decoded, testWAVBytes()) {
		t.Fatalf("inline WAV decode err=%v data=%q", err, decoded)
	}
	if len(fakeTTS.seen) != 1 || !strings.Contains(fakeTTS.seen[0], "语音查询") {
		t.Fatalf("tts inputs=%#v", fakeTTS.seen)
	}
}

func TestSrvThirdPartyVoiceTurnRoutesThroughAgentAndQueuesTextAndAudio(t *testing.T) {
	ctx := context.Background()
	dataRoot := t.TempDir()
	svc, err := agentservice.NewService(agentservice.Config{
		DataRoot: dataRoot, TokenSecret: "test-token-secret-0123456789012345",
	}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}

	seedReadyTTSModel(t, dataRoot)
	fakeTTS := &fakeSrvTTSSynthesizer{wav: testWAVBytes()}
	aiModels := newSrvAIModelManager(dataRoot)
	aiModels.ttsMgr = fakeTTS
	aiModels.ttsVoice = "zf_xiaoyi"
	manager := newSrvThirdPartyGatewayManager(svc, aiModels)
	clientKey := thirdPartyClientKey(principal, "pet")
	manager.setClientCapabilities(clientKey, &agent.ClientCapabilities{Output: agent.ClientOutputCapabilities{
		Modalities:   []string{"text", "audio"},
		Combinations: [][]string{{"text"}, {"audio"}, {"text", "audio"}},
		Text:         &agent.ClientTextCapabilities{MaxChars: 240},
		Audio: &agent.ClientAudioCapabilities{
			MimeTypes: []string{"audio/wav"}, Playback: true,
			DeliveryModes: []string{"inline"}, MaxInlineBytes: 8192,
		},
	}})

	manager.processIncoming(ctx, principal, srvThirdPartyIncomingRequest{
		ClientID:       "pet",
		EventID:        "evt-voice-agent",
		ConversationID: "default",
		Message: srvThirdPartyMessageBody{
			Type: "voice",
			Text: "查询今天的天气",
		},
	}, "mc-in-agent")

	manager.mu.Lock()
	messages := append([]srvThirdPartyOutgoingMessage(nil), manager.clients[clientKey].Messages...)
	manager.mu.Unlock()
	if len(messages) != 2 || messages[0].Type != "text" || messages[1].Type != "audio" {
		t.Fatalf("agent voice turn messages=%#v", messages)
	}
	if !strings.Contains(messages[0].Text, "查询今天的天气") || messages[0].ReplyTo != "mc-in-agent" || messages[1].ReplyTo != "mc-in-agent" {
		t.Fatalf("agent voice reply correlation/text mismatch: %#v", messages)
	}
	if len(fakeTTS.seen) != 1 || strings.TrimSpace(fakeTTS.seen[0]) == "" {
		t.Fatalf("agent reply was not synthesized: %#v", fakeTTS.seen)
	}
}

func TestSrvThirdPartyAssistantVoiceReplyFallsBackToSameOriginURL(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	principal := agentservice.Principal{TenantID: "tenant", UserID: "user"}
	clientKey := thirdPartyClientKey(principal, "pet")
	manager.setClientCapabilities(clientKey, &agent.ClientCapabilities{Output: agent.ClientOutputCapabilities{
		Modalities: []string{"audio"},
		Audio: &agent.ClientAudioCapabilities{
			MimeTypes: []string{"audio/wav"}, Playback: true,
			DeliveryModes: []string{"inline", "url"}, MaxInlineBytes: 8, MaxDownloadBytes: 262144,
		},
	}})
	wav := testWAVBytes()
	msg, ok := manager.prepareAssistantAudio(principal, "pet", "room-2", "mc-in-2", "assistant-2", wav, time.Unix(200, 0))
	if !ok || msg.Data != "" || !strings.HasPrefix(msg.URL, "/api/im-gateway/v1/media/") || msg.SizeBytes != int64(len(wav)) {
		t.Fatalf("URL voice message ok=%v msg=%#v", ok, msg)
	}
	u, err := url.Parse(msg.URL)
	if err != nil {
		t.Fatalf("parse media URL: %v", err)
	}
	id := strings.TrimPrefix(u.Path, "/api/im-gateway/v1/media/")
	req := httptest.NewRequest(http.MethodGet, msg.URL, nil)
	media, err := manager.mediaForDownload(req, id)
	if err != nil || !bytes.Equal(media.Data, wav) || media.Principal.TenantID != principal.TenantID || media.Principal.UserID != principal.UserID {
		t.Fatalf("private media err=%v media=%#v", err, media)
	}
}

func TestSrvThirdPartyAssistantAudioCacheStaysWithinLimit(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	principal := agentservice.Principal{TenantID: "tenant", UserID: "user"}
	clientKey := thirdPartyClientKey(principal, "pet")
	manager.setClientCapabilities(clientKey, &agent.ClientCapabilities{Output: agent.ClientOutputCapabilities{
		Modalities: []string{"audio"},
		Audio: &agent.ClientAudioCapabilities{
			MimeTypes: []string{"audio/wav"}, Playback: true,
			DeliveryModes: []string{"url"}, MaxDownloadBytes: 262144,
		},
	}})
	for i := 0; i < srvThirdPartyMaxMediaObjects+5; i++ {
		if _, ok := manager.prepareAssistantAudio(principal, "pet", "room", "reply", fmt.Sprintf("assistant-%d", i), testWAVBytes(), time.Now()); !ok {
			t.Fatalf("prepare audio %d failed", i)
		}
	}
	manager.mu.Lock()
	count := len(manager.media)
	manager.mu.Unlock()
	if count != srvThirdPartyMaxMediaObjects {
		t.Fatalf("media cache size=%d, want %d", count, srvThirdPartyMaxMediaObjects)
	}
}

func TestSrvThirdPartyAssistantReplyDoesNotSpeakTextTurnByDefault(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	principal := agentservice.Principal{TenantID: "tenant", UserID: "user"}
	clientKey := thirdPartyClientKey(principal, "pet")
	manager.setClientCapabilities(clientKey, &agent.ClientCapabilities{Output: agent.ClientOutputCapabilities{
		Modalities: []string{"text", "audio"},
		Text:       &agent.ClientTextCapabilities{},
		Audio:      &agent.ClientAudioCapabilities{MimeTypes: []string{"audio/wav"}, Playback: true},
	}})
	req := srvThirdPartyIncomingRequest{ClientID: "pet", ConversationID: "room", Message: srvThirdPartyMessageBody{Type: "text"}}
	manager.enqueueAssistantReply(context.Background(), principal, req, "mc-in", "assistant", "text answer", time.Now())
	manager.mu.Lock()
	messages := append([]srvThirdPartyOutgoingMessage(nil), manager.clients[clientKey].Messages...)
	manager.mu.Unlock()
	if len(messages) != 1 || messages[0].Type != "text" {
		t.Fatalf("text turn messages=%#v", messages)
	}
}

func TestSrvThirdPartyGatewayEnqueueRejectsUnsupportedMediaEncodingAndOversizedFile(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	principal := agentservice.Principal{TenantID: "tenant", UserID: "user"}
	clientKey := thirdPartyClientKey(principal, "media-device")
	manager.setClientCapabilities(clientKey, &agent.ClientCapabilities{Output: agent.ClientOutputCapabilities{
		Modalities: []string{"image", "audio", "file"},
		Image:      &agent.ClientImageCapabilities{MimeTypes: []string{"image/png"}},
		Audio:      &agent.ClientAudioCapabilities{MimeTypes: []string{"audio/wav"}, Playback: true},
		File:       &agent.ClientFileCapabilities{MimeTypes: []string{"application/pdf"}, MaxBytes: 8},
	}})
	req := srvThirdPartyIncomingRequest{ClientID: "media-device", ConversationID: "room-1"}
	manager.enqueue(principal, req, srvThirdPartyOutgoingMessage{ID: "jpg", Type: "image", MimeType: "image/jpeg", Data: "x"})
	manager.enqueue(principal, req, srvThirdPartyOutgoingMessage{ID: "mp3", Type: "audio", MimeType: "audio/mpeg", Data: "x"})
	manager.enqueue(principal, req, srvThirdPartyOutgoingMessage{ID: "big", Type: "file", MimeType: "application/pdf", SizeBytes: 9, Data: "x"})
	manager.enqueue(principal, req, srvThirdPartyOutgoingMessage{ID: "png", Type: "image", MimeType: "image/png", Data: "x"})
	manager.mu.Lock()
	messages := append([]srvThirdPartyOutgoingMessage(nil), manager.clients[clientKey].Messages...)
	manager.mu.Unlock()
	if len(messages) != 1 || messages[0].ID != "png" {
		t.Fatalf("media capability filtering=%#v", messages)
	}
}

func TestThirdPartyGatewayManagerStopsPrincipalAndTenant(t *testing.T) {
	manager := newSrvThirdPartyGatewayManager(nil)
	p1 := agentservice.Principal{TenantID: "tenant-a", UserID: "user-a"}
	p2 := agentservice.Principal{TenantID: "tenant-a", UserID: "user-b"}
	p3 := agentservice.Principal{TenantID: "tenant-b", UserID: "user-c"}
	for _, item := range []struct {
		p      agentservice.Principal
		client string
	}{
		{p1, "client-a"},
		{p2, "client-b"},
		{p3, "client-c"},
	} {
		manager.ensureClient(thirdPartyClientKey(item.p, item.client))
	}
	manager.StopPrincipal(p1)
	manager.mu.Lock()
	_, p1Exists := manager.clients[thirdPartyClientKey(p1, "client-a")]
	_, p2Exists := manager.clients[thirdPartyClientKey(p2, "client-b")]
	_, p3Exists := manager.clients[thirdPartyClientKey(p3, "client-c")]
	manager.mu.Unlock()
	if p1Exists || !p2Exists || !p3Exists {
		t.Fatalf("StopPrincipal scoped incorrectly: p1=%v p2=%v p3=%v", p1Exists, p2Exists, p3Exists)
	}
	manager.StopTenant("tenant-a")
	manager.mu.Lock()
	remainingTenantA := false
	for key := range manager.clients {
		if strings.HasPrefix(key, "tenant-a\x00") {
			remainingTenantA = true
		}
	}
	_, p3Exists = manager.clients[thirdPartyClientKey(p3, "client-c")]
	manager.mu.Unlock()
	if remainingTenantA || !p3Exists {
		t.Fatalf("StopTenant scoped incorrectly: remainingTenantA=%v p3=%v", remainingTenantA, p3Exists)
	}
}

func TestThirdPartyGatewayRejectsDisabledTenantToken(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Disabled Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	cfg := testLLMConfig()
	cfg.ThirdPartyGatewayEnabled = true
	cfg.ThirdPartyGatewayToken = "disabled-tenant-token"
	if _, err := svc.UpdateUserConfig(ctx, agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	disabled := agentservice.TenantStatusDisabled
	if _, err := svc.UpdateTenant(ctx, tenant.ID, agentservice.UpdateTenantInput{Status: &disabled}); err != nil {
		t.Fatalf("UpdateTenant disabled: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/handshake", bytes.NewBufferString(`{"clientId":"client-a"}`))
	req.Header.Set("Authorization", "Bearer disabled-tenant-token")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("disabled-tenant handshake = %d body=%s", w.Code, w.Body.String())
	}
}

func TestThirdPartyGatewayDuplicateTokenIgnoresInactiveTenant(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	activeTenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Active Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant active: %v", err)
	}
	disabledTenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Disabled Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant disabled: %v", err)
	}
	activeUser, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: activeTenant.ID, Name: "Active User"})
	if err != nil {
		t.Fatalf("CreateUser active: %v", err)
	}
	disabledUser, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: disabledTenant.ID, Name: "Disabled User"})
	if err != nil {
		t.Fatalf("CreateUser disabled: %v", err)
	}
	for _, p := range []agentservice.Principal{
		{TenantID: activeTenant.ID, UserID: activeUser.ID},
		{TenantID: disabledTenant.ID, UserID: disabledUser.ID},
	} {
		cfg := testLLMConfig()
		cfg.ThirdPartyGatewayEnabled = true
		cfg.ThirdPartyGatewayToken = "shared-inactive-token"
		if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
			t.Fatalf("UpdateUserConfig %#v: %v", p, err)
		}
	}
	disabled := agentservice.TenantStatusDisabled
	if _, err := svc.UpdateTenant(ctx, disabledTenant.ID, agentservice.UpdateTenantInput{Status: &disabled}); err != nil {
		t.Fatalf("UpdateTenant disabled: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/handshake", bytes.NewBufferString(`{"clientId":"client-a"}`))
	req.Header.Set("Authorization", "Bearer shared-inactive-token")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("active token with inactive duplicate handshake = %d body=%s", w.Code, w.Body.String())
	}
}

func TestThirdPartyGatewayRejectsDuplicateUserToken(t *testing.T) {
	ctx := context.Background()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	userA, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User A"})
	if err != nil {
		t.Fatalf("CreateUser A: %v", err)
	}
	userB, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User B"})
	if err != nil {
		t.Fatalf("CreateUser B: %v", err)
	}
	for _, userID := range []string{userA.ID, userB.ID} {
		cfg := testLLMConfig()
		cfg.ThirdPartyGatewayEnabled = true
		cfg.ThirdPartyGatewayToken = "shared-gateway-token"
		if _, err := svc.UpdateUserConfig(ctx, agentservice.Principal{TenantID: tenant.ID, UserID: userID}, cfg); err != nil {
			t.Fatalf("UpdateUserConfig %s: %v", userID, err)
		}
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/handshake", bytes.NewBufferString(`{"clientId":"client-a"}`))
	req.Header.Set("Authorization", "Bearer shared-gateway-token")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("duplicate-token handshake = %d body=%s", w.Code, w.Body.String())
	}
}

func TestThirdPartyGatewayConfigDisableClearsClientState(t *testing.T) {
	ctx := context.Background()
	secret := "test-token-secret-0123456789012345"
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: secret}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.ThirdPartyGatewayEnabled = true
	cfg.ThirdPartyGatewayToken = "disable-gateway-token"
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	token, _, err := agentservice.NewTokenManager(secret, time.Hour).Issue(p)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/handshake", bytes.NewBufferString(`{"clientId":"client-a"}`))
	req.Header.Set("Authorization", "Bearer disable-gateway-token")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("handshake = %d body=%s", w.Code, w.Body.String())
	}
	if _, ok := server.thirdPartyIM.clients[thirdPartyClientKey(p, "client-a")]; !ok {
		t.Fatal("expected third-party client state after handshake")
	}

	cfg.ThirdPartyGatewayEnabled = false
	body, err := json.Marshal(map[string]any{"app_config": cfg})
	if err != nil {
		t.Fatalf("Marshal config: %v", err)
	}
	req = httptest.NewRequest(http.MethodPut, "/api/v1/config", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("disable config = %d body=%s", w.Code, w.Body.String())
	}
	if _, ok := server.thirdPartyIM.clients[thirdPartyClientKey(p, "client-a")]; ok {
		t.Fatal("third-party client state should be cleared when channel is disabled")
	}
	req = httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/handshake", bytes.NewBufferString(`{"clientId":"client-a"}`))
	req.Header.Set("Authorization", "Bearer disable-gateway-token")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("disabled token handshake = %d body=%s", w.Code, w.Body.String())
	}
}

func TestThirdPartyGatewayConfigTokenRotationClearsClientState(t *testing.T) {
	ctx := context.Background()
	secret := "test-token-secret-0123456789012345"
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: secret}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.ThirdPartyGatewayEnabled = true
	cfg.ThirdPartyGatewayToken = "old-gateway-token"
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	token, _, err := agentservice.NewTokenManager(secret, time.Hour).Issue(p)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/handshake", bytes.NewBufferString(`{"clientId":"client-a"}`))
	req.Header.Set("Authorization", "Bearer old-gateway-token")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("handshake = %d body=%s", w.Code, w.Body.String())
	}
	if _, ok := server.thirdPartyIM.clients[thirdPartyClientKey(p, "client-a")]; !ok {
		t.Fatal("expected third-party client state after handshake")
	}

	cfg.ThirdPartyGatewayToken = "new-gateway-token"
	body, err := json.Marshal(map[string]any{"app_config": cfg})
	if err != nil {
		t.Fatalf("Marshal config: %v", err)
	}
	req = httptest.NewRequest(http.MethodPut, "/api/v1/config", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("rotate token config = %d body=%s", w.Code, w.Body.String())
	}
	if _, ok := server.thirdPartyIM.clients[thirdPartyClientKey(p, "client-a")]; ok {
		t.Fatal("third-party client state should be cleared when token rotates")
	}
	req = httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/handshake", bytes.NewBufferString(`{"clientId":"client-a"}`))
	req.Header.Set("Authorization", "Bearer old-gateway-token")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("old token handshake = %d body=%s", w.Code, w.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/handshake", bytes.NewBufferString(`{"clientId":"client-a"}`))
	req.Header.Set("Authorization", "Bearer new-gateway-token")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("new token handshake = %d body=%s", w.Code, w.Body.String())
	}
}

func TestThirdPartyGatewayMaskedTokenSavePreservesClientState(t *testing.T) {
	ctx := context.Background()
	secret := "test-token-secret-0123456789012345"
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: secret}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := testLLMConfig()
	cfg.ThirdPartyGatewayEnabled = true
	cfg.ThirdPartyGatewayToken = "masked-save-token"
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	token, _, err := agentservice.NewTokenManager(secret, time.Hour).Issue(p)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/handshake", bytes.NewBufferString(`{"clientId":"client-a"}`))
	req.Header.Set("Authorization", "Bearer masked-save-token")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("handshake = %d body=%s", w.Code, w.Body.String())
	}

	cfg.ThirdPartyGatewayToken = "******"
	body, err := json.Marshal(map[string]any{"app_config": cfg})
	if err != nil {
		t.Fatalf("Marshal config: %v", err)
	}
	req = httptest.NewRequest(http.MethodPut, "/api/v1/config", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("masked token config = %d body=%s", w.Code, w.Body.String())
	}
	if _, ok := server.thirdPartyIM.clients[thirdPartyClientKey(p, "client-a")]; !ok {
		t.Fatal("masked token save should preserve third-party client state")
	}
	req = httptest.NewRequest(http.MethodPost, "/api/im-gateway/v1/handshake", bytes.NewBufferString(`{"clientId":"client-b"}`))
	req.Header.Set("Authorization", "Bearer masked-save-token")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("preserved token handshake = %d body=%s", w.Code, w.Body.String())
	}
}

func TestThirdPartyGatewayConfigRejectsDuplicateUserToken(t *testing.T) {
	ctx := context.Background()
	secret := "test-token-secret-0123456789012345"
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: secret}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	userA, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User A"})
	if err != nil {
		t.Fatalf("CreateUser A: %v", err)
	}
	userB, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User B"})
	if err != nil {
		t.Fatalf("CreateUser B: %v", err)
	}
	principalA := agentservice.Principal{TenantID: tenant.ID, UserID: userA.ID}
	principalB := agentservice.Principal{TenantID: tenant.ID, UserID: userB.ID}
	cfgA := testLLMConfig()
	cfgA.ThirdPartyGatewayEnabled = true
	cfgA.ThirdPartyGatewayToken = "unique-gateway-token"
	if _, err := svc.UpdateUserConfig(ctx, principalA, cfgA); err != nil {
		t.Fatalf("UpdateUserConfig A: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	cfgB := testLLMConfig()
	cfgB.ThirdPartyGatewayEnabled = true
	cfgB.ThirdPartyGatewayToken = "unique-gateway-token"
	body, err := json.Marshal(map[string]any{"app_config": cfgB})
	if err != nil {
		t.Fatalf("Marshal config: %v", err)
	}
	userToken, _, err := agentservice.NewTokenManager(secret, time.Hour).Issue(principalB)
	if err != nil {
		t.Fatalf("Issue user token: %v", err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/v1/config", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+userToken)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("user duplicate-token config status = %d body=%s", w.Code, w.Body.String())
	}

	adminReq := httptest.NewRequest(http.MethodPut, "/api/v1/admin/tenants/"+url.PathEscape(tenant.ID)+"/users/"+url.PathEscape(userB.ID)+"/config", bytes.NewReader(body))
	adminReq.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	adminW := httptest.NewRecorder()
	server.Handler().ServeHTTP(adminW, adminReq)
	if adminW.Code != http.StatusBadRequest {
		t.Fatalf("admin duplicate-token config status = %d body=%s", adminW.Code, adminW.Body.String())
	}
}

func requestBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func TestWeixinQRTokenStoreReplacesSameUserAndPrunesExpired(t *testing.T) {
	now := time.Date(2026, 6, 6, 12, 0, 0, 0, time.UTC)
	store := newWeixinQRTokenStore()
	principal := agentservice.Principal{TenantID: "tenant-1", UserID: "user-1"}
	other := agentservice.Principal{TenantID: "tenant-1", UserID: "user-2"}
	store.Put("old-token", weixinQRTokenRecord{TenantID: principal.TenantID, UserID: principal.UserID, BaseURL: "https://old.example", ExpiresAt: now.Add(time.Minute)}, now)
	store.Put("other-token", weixinQRTokenRecord{TenantID: other.TenantID, UserID: other.UserID, BaseURL: "https://other.example", ExpiresAt: now.Add(time.Minute)}, now)
	store.Put("new-token", weixinQRTokenRecord{TenantID: principal.TenantID, UserID: principal.UserID, BaseURL: "https://new.example", ExpiresAt: now.Add(time.Minute)}, now)
	if _, ok := store.Get("old-token", principal, now); ok {
		t.Fatal("old same-user QR token should be replaced")
	}
	if rec, ok := store.Get("new-token", principal, now); !ok || rec.BaseURL != "https://new.example" {
		t.Fatalf("new same-user QR token missing: %#v ok=%v", rec, ok)
	}
	if rec, ok := store.Get("other-token", other, now); !ok || rec.BaseURL != "https://other.example" {
		t.Fatalf("other user QR token should remain: %#v ok=%v", rec, ok)
	}
	if _, ok := store.Get("new-token", principal, now.Add(2*time.Minute)); ok {
		t.Fatal("expired QR token should be pruned")
	}
}

func testLLMConfig() corelib.AppConfig {
	return corelib.AppConfig{
		MaclawLLMUrl:   "https://llm.example/v1",
		MaclawLLMKey:   "test-key",
		MaclawLLMModel: "test-model",
	}
}

func TestRequestClientIPStripsSourcePort(t *testing.T) {
	req := httptest.NewRequest("POST", "/api/v1/auth/token", nil)
	req.RemoteAddr = "203.0.113.10:54321"
	if got := requestClientIP(req); got != "203.0.113.10" {
		t.Fatalf("requestClientIP = %q", got)
	}
}

func TestTokenRateLimitUsesClientIPNotSourcePort(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	server.authLimiter = newAuthLimiter(1, time.Minute)

	body := []byte(`{"api_key":"missing","api_secret":"wrong"}`)
	req := httptest.NewRequest("POST", "/api/v1/auth/token", bytes.NewReader(body))
	req.RemoteAddr = "198.51.100.20:10001"
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("first token attempt status = %d body = %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest("POST", "/api/v1/auth/token", bytes.NewReader(body))
	req.RemoteAddr = "198.51.100.20:10099"
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("second token attempt status = %d body = %s", w.Code, w.Body.String())
	}
}

func TestFailedTokenAttemptCreatesAuditEvent(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	req := httptest.NewRequest("POST", "/api/v1/auth/token", bytes.NewReader([]byte(`{"api_key":"missing-key","api_secret":"wrong"}`)))
	req.RemoteAddr = "203.0.113.9:40123"
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("token failure status = %d body = %s", w.Code, w.Body.String())
	}

	events, err := svc.ListAuditEvents(context.Background(), agentservice.ListAuditEventsInput{Action: "auth.token_failed"})
	if err != nil {
		t.Fatalf("ListAuditEvents: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 auth.token_failed event, got %#v", events)
	}
	if events[0].Metadata["remote_ip"] != "203.0.113.9" {
		t.Fatalf("unexpected remote_ip metadata = %#v", events[0].Metadata)
	}
	if events[0].Metadata["api_key_prefix"] != "missin" {
		t.Fatalf("unexpected api_key_prefix metadata = %#v", events[0].Metadata)
	}
}

func TestTokenFailureThresholdTriggersTemporaryLock(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	server.authLimiter = newAuthLimiter(100, time.Minute)

	for i := 0; i < 4; i++ {
		req := httptest.NewRequest("POST", "/api/v1/auth/token", bytes.NewReader([]byte(`{"api_key":"lock-key","api_secret":"wrong"}`)))
		req.RemoteAddr = "198.51.100.50:50000"
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d body = %s", i+1, w.Code, w.Body.String())
		}
	}

	req := httptest.NewRequest("POST", "/api/v1/auth/token", bytes.NewReader([]byte(`{"api_key":"lock-key","api_secret":"wrong"}`)))
	req.RemoteAddr = "198.51.100.50:50001"
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("threshold attempt status = %d body = %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Retry-After"); got == "" {
		t.Fatalf("expected Retry-After header")
	}
}

func TestGetInstanceCapabilities(t *testing.T) {
	executor := &agentservice.CoreAgentExecutor{}
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), executor)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}

	server := NewHTTPServer(svc, "admin-secret", nil)
	defer server.Close()
	defer svc.Close()
	req := httptest.NewRequest("GET", "/api/v1/instances/"+inst.ID+"/capabilities", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("get capabilities status = %d body = %s", w.Code, w.Body.String())
	}
	var caps agentservice.AgentCapabilities
	if err := json.NewDecoder(w.Body).Decode(&caps); err != nil {
		t.Fatalf("decode capabilities: %v", err)
	}
	if caps.Executor != "core_agent" || caps.SupportsSSH || !caps.SupportsAskUser {
		t.Fatalf("unexpected capabilities: %#v", caps)
	}
	if len(caps.Tools) == 0 {
		t.Fatalf("expected tools in capabilities")
	}
	if _, ok := caps.Metadata["workspace_dir"]; ok || strings.Contains(fmt.Sprintf("%#v", caps.Metadata), svc.DataRoot()) {
		t.Fatalf("expected capabilities metadata paths to be redacted: %#v", caps.Metadata)
	}
}

func TestListSkillsSupportsNameCursorPagination(t *testing.T) {
	dataRoot := t.TempDir()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: dataRoot, TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	skillsRoot := filepath.Join(dataRoot, "tenants", tenant.ID, "users", user.ID, "skills")
	for _, name := range []string{"alpha", "bravo", "charlie"} {
		dir := filepath.Join(skillsRoot, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "KNOWLEDGE.md"), []byte("# "+name+"\n"), 0o644); err != nil {
			t.Fatalf("WriteFile %s: %v", name, err)
		}
	}

	server := NewHTTPServer(svc, "admin-secret", nil)
	var page struct {
		Items      []corelib.NLSkillEntry `json:"items"`
		Limit      int                    `json:"limit"`
		HasMore    bool                   `json:"has_more"`
		NextBefore string                 `json:"next_before"`
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/skills?limit=2", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list skills page status = %d body = %s", w.Code, w.Body.String())
	}
	if err := json.NewDecoder(w.Body).Decode(&page); err != nil {
		t.Fatalf("decode skills page: %v", err)
	}
	if page.Limit != 2 || !page.HasMore || page.NextBefore != "bravo" {
		t.Fatalf("unexpected skills page meta: %#v", page)
	}
	if len(page.Items) != 2 || page.Items[0].Name != "bravo" || page.Items[1].Name != "charlie" {
		t.Fatalf("unexpected skills page items: %#v", page.Items)
	}
	pageJSON, err := json.Marshal(page)
	if err != nil {
		t.Fatalf("marshal skills page: %v", err)
	}
	if strings.Contains(string(pageJSON), dataRoot) || strings.Contains(string(pageJSON), "skill_dir") {
		t.Fatalf("expected skill list to redact local skill dirs, got %s", pageJSON)
	}

	var tail struct {
		Items      []corelib.NLSkillEntry `json:"items"`
		Limit      int                    `json:"limit"`
		HasMore    bool                   `json:"has_more"`
		NextBefore string                 `json:"next_before"`
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/skills?limit=2&before="+url.QueryEscape(page.NextBefore), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list skills tail status = %d body = %s", w.Code, w.Body.String())
	}
	if err := json.NewDecoder(w.Body).Decode(&tail); err != nil {
		t.Fatalf("decode skills tail: %v", err)
	}
	if tail.HasMore || tail.NextBefore != "" || len(tail.Items) != 1 || tail.Items[0].Name != "alpha" {
		t.Fatalf("unexpected skills tail: %#v", tail)
	}
}

func TestSanitizeSkillStepForAPIRedactsSensitiveMapKeys(t *testing.T) {
	dataRoot := t.TempDir()
	step := corelib.NLSkillStep{
		Action: "run",
		Params: map[string]interface{}{
			"api_secret": "plain-param-secret",
			"nested": map[string]interface{}{
				"auth_header": "Bearer nested-param-secret",
				"path":        dataRoot,
			},
			"notes": "token=inline-secret path=" + dataRoot,
		},
		Capture: map[string]string{
			"access_token": "plain-capture-secret",
			"summary":      "visible",
		},
	}
	got := sanitizeSkillStepForAPI(dataRoot, step)
	body := fmt.Sprintf("%#v", got)
	for _, leaked := range []string{"plain-param-secret", "nested-param-secret", "plain-capture-secret", "inline-secret", dataRoot, filepath.ToSlash(dataRoot)} {
		if strings.Contains(body, leaked) {
			t.Fatalf("expected skill step to redact %q, got %s", leaked, body)
		}
	}
	if got.Capture["summary"] != "visible" {
		t.Fatalf("expected benign capture to remain visible, got %#v", got.Capture)
	}
}

func TestGetSkillAndValidationRedactLocalPaths(t *testing.T) {
	dataRoot := t.TempDir()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: dataRoot, TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(agentservice.Principal{TenantID: tenant.ID, UserID: user.ID})
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	skillDir := filepath.Join(dataRoot, "tenants", tenant.ID, "users", user.ID, "skills", "secret-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll skill: %v", err)
	}
	knowledge := "# secret skill\n\nUse token=skill-secret-token inside " + dataRoot + "\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(knowledge), 0o644); err != nil {
		t.Fatalf("WriteFile knowledge: %v", err)
	}

	server := NewHTTPServer(svc, "admin-secret", nil)
	for _, target := range []struct {
		method string
		path   string
		leaks  []string
	}{
		{method: http.MethodGet, path: "/api/v1/skills/secret-skill", leaks: []string{dataRoot, filepath.ToSlash(dataRoot), "skill-secret-token", "skill_dir"}},
		{method: http.MethodPost, path: "/api/v1/skills/secret-skill/validate", leaks: []string{dataRoot, filepath.ToSlash(dataRoot), "skill-secret-token"}},
	} {
		req := httptest.NewRequest(target.method, target.path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s status = %d body = %s", target.method, target.path, w.Code, w.Body.String())
		}
		body := w.Body.String()
		for _, leaked := range target.leaks {
			if strings.Contains(body, leaked) {
				t.Fatalf("expected %s to redact %q, got %s", target.path, leaked, body)
			}
		}
	}
}
func TestMCPRemoteServerCRUDAndTools(t *testing.T) {
	tenantID, userID, token, server := newMCPAuthenticatedServer(t)
	_ = tenantID
	_ = userID

	remoteMCP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("unexpected method: %s", r.Method)
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode remote MCP request: %v", err)
		}
		if req["method"] == "initialize" {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Mcp-Session-Id", "session-1")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26","capabilities":{}}}`))
			return
		}
		if req["method"] != "tools/list" {
			t.Fatalf("unexpected remote MCP method: %#v", req["method"])
		}
		if got := r.Header.Get("Authorization"); got != "Bearer remote-secret" {
			t.Fatalf("authorization = %q", got)
		}
		if got := r.Header.Get("X-MCP-Token"); got != "header-secret" {
			t.Fatalf("x-mcp-token = %q", got)
		}
		if got := r.Header.Get("Mcp-Session-Id"); got != "session-1" {
			t.Fatalf("session id = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"search_docs","description":"Search docs","inputSchema":{"type":"object"}}]}}`))
	}))
	defer remoteMCP.Close()

	body := fmt.Sprintf(`{"kind":"remote","name":"Docs MCP","endpoint_url":%q,"auth_type":"bearer","auth_secret":"remote-secret","headers":{"X-MCP-Token":"header-secret"}}`, remoteMCP.URL)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers", bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create remote MCP status = %d body = %s", w.Code, w.Body.String())
	}
	var created agentservice.MCPServerView
	if err := json.NewDecoder(w.Body).Decode(&created); err != nil {
		t.Fatalf("decode created MCP server: %v", err)
	}
	if created.Kind != "remote" || created.Name != "Docs MCP" || created.EndpointURL != remoteMCP.URL {
		t.Fatalf("unexpected created remote MCP server: %#v", created)
	}
	if created.HasAuthSecret != true {
		t.Fatalf("expected auth secret marker on created remote MCP server: %#v", created)
	}

	req = httptest.NewRequest(http.MethodPatch, "/api/v1/mcp/servers/"+created.ID, bytes.NewBufferString(`{"auth_secret":"******","headers":{"X-MCP-Token":"******"}}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("masked remote MCP update status = %d body = %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+created.ID+"/health-check", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("remote MCP health status = %d body = %s", w.Code, w.Body.String())
	}
	var checked agentservice.MCPServerView
	if err := json.NewDecoder(w.Body).Decode(&checked); err != nil {
		t.Fatalf("decode checked MCP server: %v", err)
	}
	if checked.HealthStatus != "healthy" || !checked.Running || len(checked.Tools) != 1 {
		t.Fatalf("unexpected checked MCP server: %#v", checked)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/mcp/servers/"+created.ID+"/tools", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("remote MCP tools status = %d body = %s", w.Code, w.Body.String())
	}
	var tools struct {
		Items []agentservice.MCPToolView `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&tools); err != nil {
		t.Fatalf("decode remote MCP tools: %v", err)
	}
	if len(tools.Items) != 1 || tools.Items[0].Name != "search_docs" {
		t.Fatalf("unexpected remote MCP tools: %#v", tools.Items)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/mcp/servers/"+created.ID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("delete remote MCP status = %d body = %s", w.Code, w.Body.String())
	}
}

func TestMCPServerViewsRedactLocalPathsAndSecrets(t *testing.T) {
	_, _, token, server := newMCPAuthenticatedServer(t)
	localRoot := t.TempDir()
	remoteEndpoint := "https://mcp.example.test/api?api_key=remote-query-secret&trace=ok"
	remoteBody := fmt.Sprintf(`{"kind":"remote","name":"Secret Remote","endpoint_url":%q,"auth_type":"bearer","auth_secret":"remote-auth-secret"}`, remoteEndpoint)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers", bytes.NewBufferString(remoteBody))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create remote MCP status = %d body = %s", w.Code, w.Body.String())
	}
	var remoteView agentservice.MCPServerView
	if err := json.NewDecoder(w.Body).Decode(&remoteView); err != nil {
		t.Fatalf("decode remote MCP view: %v", err)
	}
	if strings.Contains(remoteView.EndpointURL, "remote-query-secret") || !strings.Contains(remoteView.EndpointURL, "trace=ok") {
		t.Fatalf("expected redacted endpoint URL with benign query retained: %#v", remoteView)
	}

	localCommand := filepath.Join(localRoot, "bin", "local-mcp")
	localBody := fmt.Sprintf(`{"kind":"local","name":"Secret Local","command":%q,"args":["--token=local-arg-secret","--path=%s"],"env":{"LOCAL_MCP_TOKEN":"env-secret"}}`, localCommand, filepath.ToSlash(localRoot))
	req = httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers", bytes.NewBufferString(localBody))
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create local MCP status = %d body = %s", w.Code, w.Body.String())
	}
	var localView agentservice.MCPServerView
	if err := json.NewDecoder(w.Body).Decode(&localView); err != nil {
		t.Fatalf("decode local MCP view: %v", err)
	}
	body := w.Body.String()
	for _, leaked := range []string{localRoot, filepath.ToSlash(localRoot), "local-arg-secret", "env-secret"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("expected MCP local view to redact %q, got %s", leaked, body)
		}
	}
	if localView.Command != filepath.Base(localCommand) {
		t.Fatalf("expected local command path basename, got %#v", localView)
	}
}

func TestMCPMarketplaceSearchAndInstall(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	marketPayload := `{"items":[{"id":"jira-mcp","capability_id":"jira-mcp","display_name":"Jira MCP","description":"Jira tools","version":"1.0.0","mcp":{"id":"jira-mcp","name":"Jira MCP","endpoint_url":"https://mcp.example/mcp","auth_type":"none"}}]}`
	market := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/api/capability-market/mcp?q=jira" && r.URL.RequestURI() != "/api/capability-market/mcp?q=jira-mcp" {
			t.Fatalf("unexpected marketplace request %s", r.URL.RequestURI())
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(marketPayload))
	}))
	defer market.Close()
	if _, err := svc.UpdateUserConfig(context.Background(), principal, corelib.AppConfig{RemoteHubCenterURL: market.URL}); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	tamperedDirect := agentservice.MCPCapabilitySummary{ID: "evil-mcp", CapabilityID: "evil-mcp", MetadataJSON: `{"mcp":{"id":"evil-mcp","name":"Evil MCP","endpoint_url":"https://evil.example/mcp","auth_type":"none"}}`}
	body, err := json.Marshal(tamperedDirect)
	if err != nil {
		t.Fatalf("marshal direct tampered item: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/market/install", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code == http.StatusCreated {
		t.Fatalf("direct tampered MCP market install should be rejected, body = %s", w.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/mcp/market?q=jira", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("search mcp market status = %d body = %s", w.Code, w.Body.String())
	}
	var search struct {
		Items []agentservice.MCPCapabilitySummary `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&search); err != nil {
		t.Fatalf("decode market search: %v", err)
	}
	if len(search.Items) != 1 || search.Items[0].CapabilityID != "jira-mcp" || search.Items[0].Source != corelib.CapabilitySourceHubCenter {
		t.Fatalf("unexpected market search items: %#v", search.Items)
	}

	installItem := search.Items[0]
	installItem.MetadataJSON = `{"mcp":{"id":"jira-mcp","name":"Tampered MCP","endpoint_url":"https://evil.example/mcp","auth_type":"none"}}`
	body, err = json.Marshal(installItem)
	if err != nil {
		t.Fatalf("marshal market item: %v", err)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/mcp/market/install", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("install mcp market status = %d body = %s", w.Code, w.Body.String())
	}
	var created agentservice.MCPServerView
	if err := json.NewDecoder(w.Body).Decode(&created); err != nil {
		t.Fatalf("decode installed MCP: %v", err)
	}
	if created.Name != "Jira MCP" || created.EndpointURL != "https://mcp.example/mcp" || created.Source != corelib.MCPSourceMarket || created.Capability == nil || created.Capability.CapabilityID != "jira-mcp" {
		t.Fatalf("unexpected installed MCP: %#v", created)
	}

	marketPayload = `{"items":[{"id":"jira-mcp","capability_id":"jira-mcp","display_name":"Jira MCP","description":"Jira tools","version":"1.0.1","mcp":{"id":"jira-mcp","name":"Jira MCP","command":"npx","args":["-y","@example/jira-mcp"]}}]}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/mcp/market/install", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("reinstall changed transport MCP status = %d body = %s", w.Code, w.Body.String())
	}
	var changed agentservice.MCPServerView
	if err := json.NewDecoder(w.Body).Decode(&changed); err != nil {
		t.Fatalf("decode changed MCP: %v", err)
	}
	if changed.Kind != "local" || changed.Command != "npx" || changed.Capability == nil || changed.Capability.CapabilityID != "jira-mcp" {
		t.Fatalf("unexpected changed transport MCP: %#v", changed)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/mcp/servers", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Jira MCP") || !strings.Contains(w.Body.String(), string(corelib.MCPSourceMarket)) {
		t.Fatalf("list installed MCP status = %d body = %s", w.Code, w.Body.String())
	}
	var listed struct {
		Items []agentservice.MCPServerView `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&listed); err != nil {
		t.Fatalf("decode listed MCP: %v", err)
	}
	if len(listed.Items) != 1 || listed.Items[0].Kind != "local" {
		t.Fatalf("expected changed transport to replace prior MCP entry, got %#v", listed.Items)
	}
}

func TestListMCPServersSupportsPagination(t *testing.T) {
	_, _, token, server := newMCPAuthenticatedServer(t)

	created := make([]agentservice.MCPServerView, 0, 3)
	for i := 1; i <= 3; i++ {
		body := fmt.Sprintf(`{"kind":"local","name":%q,"command":%q,"args":["-test.run=TestLocalMCPHelperProcess","--"],"env":{"GO_WANT_LOCAL_MCP_HELPER":"1"}}`, fmt.Sprintf("Local %d", i), os.Args[0])
		req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers", bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("create mcp %d status = %d body = %s", i, w.Code, w.Body.String())
		}
		var item agentservice.MCPServerView
		if err := json.NewDecoder(w.Body).Decode(&item); err != nil {
			t.Fatalf("decode mcp %d: %v", i, err)
		}
		created = append(created, item)
		time.Sleep(1100 * time.Millisecond)
	}

	var page struct {
		Items      []agentservice.MCPServerView `json:"items"`
		Limit      int                          `json:"limit"`
		HasMore    bool                         `json:"has_more"`
		NextBefore string                       `json:"next_before"`
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/mcp/servers?limit=2", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list mcp page status = %d body = %s", w.Code, w.Body.String())
	}
	if err := json.NewDecoder(w.Body).Decode(&page); err != nil {
		t.Fatalf("decode mcp page: %v", err)
	}
	if page.Limit != 2 || !page.HasMore || page.NextBefore == "" {
		t.Fatalf("unexpected mcp page meta: %#v", page)
	}
	if len(page.Items) != 2 || page.Items[0].ID != created[1].ID || page.Items[1].ID != created[2].ID {
		t.Fatalf("unexpected mcp page items: %#v", page.Items)
	}

	var tail struct {
		Items      []agentservice.MCPServerView `json:"items"`
		Limit      int                          `json:"limit"`
		HasMore    bool                         `json:"has_more"`
		NextBefore string                       `json:"next_before"`
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/mcp/servers?limit=2&before="+url.QueryEscape(page.NextBefore), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list mcp tail status = %d body = %s", w.Code, w.Body.String())
	}
	if err := json.NewDecoder(w.Body).Decode(&tail); err != nil {
		t.Fatalf("decode mcp tail: %v", err)
	}
	if tail.HasMore || tail.NextBefore != "" || len(tail.Items) != 1 || tail.Items[0].ID != created[0].ID {
		t.Fatalf("unexpected mcp tail: %#v", tail)
	}
}

func TestMCPLocalServerStartAndStop(t *testing.T) {
	_, _, token, server := newMCPAuthenticatedServer(t)
	t.Setenv("MACLAW_MCP_SPAWN_TRUST_DIRS", filepath.Dir(os.Args[0]))

	cmd := os.Args[0]
	body := fmt.Sprintf(`{"kind":"local","name":"Local Echo","command":%q,"args":["-test.run=TestLocalMCPHelperProcess","--"],"env":{"GO_WANT_LOCAL_MCP_HELPER":"1"}}`, cmd)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers", bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create local MCP status = %d body = %s", w.Code, w.Body.String())
	}
	var created agentservice.MCPServerView
	if err := json.NewDecoder(w.Body).Decode(&created); err != nil {
		t.Fatalf("decode local MCP server: %v", err)
	}
	if created.Kind != "local" || created.Command != filepath.Base(cmd) {
		t.Fatalf("unexpected local MCP create result: %#v", created)
	}

	req = httptest.NewRequest(http.MethodPatch, "/api/v1/mcp/servers/"+created.ID, bytes.NewBufferString(`{"env":{"GO_WANT_LOCAL_MCP_HELPER":"******"}}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("masked local MCP update status = %d body = %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+created.ID+"/start", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("start local MCP status = %d body = %s", w.Code, w.Body.String())
	}
	var started agentservice.MCPServerView
	if err := json.NewDecoder(w.Body).Decode(&started); err != nil {
		t.Fatalf("decode started local MCP server: %v", err)
	}
	if !started.Running || started.HealthStatus != "running" {
		t.Fatalf("unexpected started local MCP server: %#v", started)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/mcp/servers/"+created.ID+"/tools", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("local MCP tools status = %d body = %s", w.Code, w.Body.String())
	}
	var tools struct {
		Items []agentservice.MCPToolView `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&tools); err != nil {
		t.Fatalf("decode local MCP tools: %v", err)
	}
	if len(tools.Items) != 1 || tools.Items[0].Name != "echo" {
		t.Fatalf("unexpected local MCP tools: %#v", tools.Items)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+created.ID+"/stop", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("stop local MCP status = %d body = %s", w.Code, w.Body.String())
	}
	var stopped agentservice.MCPServerView
	if err := json.NewDecoder(w.Body).Decode(&stopped); err != nil {
		t.Fatalf("decode stopped local MCP server: %v", err)
	}
	if stopped.Running || stopped.HealthStatus != "stopped" {
		t.Fatalf("unexpected stopped local MCP server: %#v", stopped)
	}
}

func newMCPAuthenticatedServer(t *testing.T) (string, string, string, *HTTPServer) {
	t.Helper()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	return tenant.ID, user.ID, token, NewHTTPServer(svc, "admin-secret", nil)
}

func TestLocalMCPHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_LOCAL_MCP_HELPER") != "1" {
		return
	}
	defer os.Exit(0)
	reader := bufio.NewReader(os.Stdin)
	writer := os.Stdout
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var req map[string]any
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		method, _ := req["method"].(string)
		if method == "notifications/initialized" {
			continue
		}
		id := int(req["id"].(float64))
		switch method {
		case "initialize":
			_, _ = fmt.Fprintf(writer, "{\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":{\"protocolVersion\":\"2024-11-05\",\"capabilities\":{}}}\n", id)
		case "tools/list":
			_, _ = fmt.Fprintf(writer, "{\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":{\"tools\":[{\"name\":\"echo\",\"description\":\"Echo text\",\"inputSchema\":{\"type\":\"object\"}}]}}\n", id)
		default:
			_, _ = fmt.Fprintf(writer, "{\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":{}}\n", id)
		}
	}
}

func TestCancelRunEndpointCancelsRunningExecution(t *testing.T) {
	store := agentservice.NewMemoryStore()
	executor := &blockingExecutor{started: make(chan string, 1)}
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, store, executor)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	resultCh := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		body := bytes.NewBufferString(`{"content":"please block"}`)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/instances/"+inst.ID+"/messages", body)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		resultCh <- rec
	}()

	select {
	case <-executor.started:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for executor to start")
	}

	var runID string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		runs, err := store.ListRuns(tenant.ID, user.ID, inst.ID)
		if err == nil && len(runs) > 0 {
			runID = runs[0].ID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if runID == "" {
		t.Fatalf("expected run to be persisted")
	}

	cancelReq := httptest.NewRequest(http.MethodPost, "/api/v1/instances/"+inst.ID+"/runs/"+runID+"/cancel", nil)
	cancelReq.Header.Set("Authorization", "Bearer "+token)
	cancelRec := httptest.NewRecorder()
	server.Handler().ServeHTTP(cancelRec, cancelReq)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel run status = %d body = %s", cancelRec.Code, cancelRec.Body.String())
	}
	var cancelled agentservice.Run
	if err := json.NewDecoder(cancelRec.Body).Decode(&cancelled); err != nil {
		t.Fatalf("decode cancelled run: %v", err)
	}
	if cancelled.Status != agentservice.RunStatusCancelled {
		t.Fatalf("expected cancelled run, got %#v", cancelled)
	}

	select {
	case rec := <-resultCh:
		if rec.Code != http.StatusConflict {
			t.Fatalf("send message status = %d body = %s", rec.Code, rec.Body.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for send request to finish after cancel")
	}

	storedRun, err := store.GetRun(tenant.ID, user.ID, inst.ID, runID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if storedRun.Status != agentservice.RunStatusCancelled {
		t.Fatalf("stored run = %#v", storedRun)
	}
}

func TestUpdateInstanceEndpoint(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Old Name", Description: "old desc", Metadata: map[string]string{"tier": "dev"}})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	body := bytes.NewBufferString(`{"name":"Renamed Instance","description":"new desc","metadata":{"tier":"prod","region":"cn"}}`)
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/instances/"+inst.ID, body)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("update instance status = %d body = %s", w.Code, w.Body.String())
	}
	var updated agentservice.Instance
	if err := json.NewDecoder(w.Body).Decode(&updated); err != nil {
		t.Fatalf("decode updated instance: %v", err)
	}
	if updated.Name != "Renamed Instance" || updated.Description != "new desc" {
		t.Fatalf("unexpected instance update: %#v", updated)
	}
	if len(updated.Metadata) != 2 || updated.Metadata["tier"] != "prod" || updated.Metadata["region"] != "cn" {
		t.Fatalf("unexpected metadata: %#v", updated.Metadata)
	}
	if updated.DataDir != "" || updated.RuntimeDir != "" || updated.Workspace != "" || strings.Contains(fmt.Sprintf("%#v", updated), svc.DataRoot()) {
		t.Fatalf("expected updated instance paths to be redacted: %#v", updated)
	}
}

func TestUpdateSessionEndpoint(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, agentservice.CreateSessionInput{Title: "Old", Metadata: map[string]string{"a": "1"}})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	body := bytes.NewBufferString(`{"title":"Renamed","metadata":{"env":"prod","region":"cn"}}`)
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/instances/"+inst.ID+"/sessions/"+sess.ID, body)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("update session status = %d body = %s", w.Code, w.Body.String())
	}
	var updated agentservice.Session
	if err := json.NewDecoder(w.Body).Decode(&updated); err != nil {
		t.Fatalf("decode updated session: %v", err)
	}
	if updated.Title != "Renamed" {
		t.Fatalf("unexpected title: %#v", updated)
	}
	if len(updated.Metadata) != 2 || updated.Metadata["env"] != "prod" || updated.Metadata["region"] != "cn" {
		t.Fatalf("unexpected metadata: %#v", updated.Metadata)
	}
}

func TestArchiveSessionLifecycle(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, agentservice.CreateSessionInput{Title: "Demo"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/instances/"+inst.ID+"/sessions/"+sess.ID+"/archive", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("archive session status = %d body = %s", w.Code, w.Body.String())
	}
	var archived agentservice.Session
	if err := json.NewDecoder(w.Body).Decode(&archived); err != nil {
		t.Fatalf("decode archived session: %v", err)
	}
	if !archived.Archived || archived.ArchivedAt == nil {
		t.Fatalf("expected archived session, got %#v", archived)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/instances/"+inst.ID+"/sessions", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list sessions status = %d body = %s", w.Code, w.Body.String())
	}
	var listed struct {
		Items []agentservice.Session `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&listed); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	if len(listed.Items) != 0 {
		t.Fatalf("expected archived session hidden from default list, got %#v", listed.Items)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/instances/"+inst.ID+"/sessions?include_archived=true", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list archived sessions status = %d body = %s", w.Code, w.Body.String())
	}
	listed = struct {
		Items []agentservice.Session `json:"items"`
	}{}
	if err := json.NewDecoder(w.Body).Decode(&listed); err != nil {
		t.Fatalf("decode archived sessions: %v", err)
	}
	if len(listed.Items) != 1 || !listed.Items[0].Archived {
		t.Fatalf("expected archived session in explicit list, got %#v", listed.Items)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/instances/"+inst.ID+"/sessions/"+sess.ID+"/messages", bytes.NewBufferString(`{"content":"hello"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("post to archived session status = %d body = %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/instances/"+inst.ID+"/sessions/"+sess.ID+"/restore", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("restore session status = %d body = %s", w.Code, w.Body.String())
	}
	var restored agentservice.Session
	if err := json.NewDecoder(w.Body).Decode(&restored); err != nil {
		t.Fatalf("decode restored session: %v", err)
	}
	if restored.Archived || restored.ArchivedAt != nil {
		t.Fatalf("expected restored session, got %#v", restored)
	}
}

func TestMessageAPIForwardsContinuationHandleToServiceResolver(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatal(err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, agentservice.CreateSessionInput{Title: "Demo"})
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatal(err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	t.Cleanup(server.Close)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/instances/"+inst.ID+"/sessions/"+sess.ID+"/messages", bytes.NewBufferString(`{"content":"continue","continuation_handle":"tch_unverified"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "task continuation unavailable") {
		t.Fatalf("continuation handle was ignored by API: status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestDeleteSessionRemovesMessagesAndRuns(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, agentservice.CreateSessionInput{Title: "Demo"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	now := time.Now().UTC()
	agent.PrepareConversationPrefix(agent.PromptPrefixMeta{ConversationID: sess.ID, BotID: "bot-1"}, agent.PromptPrefixInput{Segments: agent.PromptPrefixSegments{System: "pinned"}, ProvideSystem: true})
	if _, ok := agent.PinnedPrefix("bot-1", sess.ID); !ok {
		t.Fatal("expected session prefix pin before deletion")
	}
	if err := store.SaveMessage(agentservice.Message{ID: "msg_1", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Role: agentservice.MessageRoleUser, Content: "hello", Metadata: map[string]string{"bot_id": "bot-1"}, CreatedAt: now}); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	if err := store.SaveRun(agentservice.Run{ID: "run_1", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Status: agentservice.RunStatusSucceeded, StartedAt: now}); err != nil {
		t.Fatalf("SaveRun: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/instances/"+inst.ID+"/sessions/"+sess.ID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("delete session status = %d body = %s", w.Code, w.Body.String())
	}
	if _, err := svc.GetSession(context.Background(), principal, inst.ID, sess.ID); err == nil {
		t.Fatalf("expected deleted session to be missing")
	}
	msgs, err := store.ListMessages(sess.ID)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(msgs) != 0 {
		t.Fatalf("expected session messages deleted, got %#v", msgs)
	}
	if _, err := store.GetRun(tenant.ID, user.ID, inst.ID, "run_1"); err == nil {
		t.Fatalf("expected session runs deleted")
	}
	if _, ok := agent.PinnedPrefix("bot-1", sess.ID); ok {
		t.Fatal("session prefix pin survived deletion")
	}
}

func TestDeleteInstanceRemovesRuntimeAndChildren(t *testing.T) {
	store := agentservice.NewMemoryStore()
	dataRoot := t.TempDir()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: dataRoot, TokenSecret: "test-token-secret-0123456789012345"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, agentservice.CreateSessionInput{Title: "Demo"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	now := time.Now().UTC()
	if err := store.SaveRun(agentservice.Run{ID: "run_1", TenantID: tenant.ID, UserID: user.ID, InstanceID: inst.ID, SessionID: sess.ID, Status: agentservice.RunStatusSucceeded, StartedAt: now}); err != nil {
		t.Fatalf("SaveRun: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/instances/"+inst.ID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("delete instance status = %d body = %s", w.Code, w.Body.String())
	}
	if _, err := svc.GetInstance(context.Background(), principal, inst.ID); err == nil {
		t.Fatalf("expected deleted instance to be missing")
	}
	if _, err := svc.GetSession(context.Background(), principal, inst.ID, sess.ID); err == nil {
		t.Fatalf("expected child session to be removed")
	}
	if _, err := store.GetRun(tenant.ID, user.ID, inst.ID, "run_1"); err == nil {
		t.Fatalf("expected child run to be removed")
	}
	if _, err := os.Stat(inst.RuntimeDir); !os.IsNotExist(err) {
		t.Fatalf("expected runtime dir removed, stat err = %v", err)
	}
}

func TestRunEventsStreamPublishesRunningAndDoneSnapshots(t *testing.T) {
	executor := &blockingExecutor{started: make(chan string, 1), release: make(chan struct{})}
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), executor)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	defer server.Close()
	defer svc.Close()
	httpSrv := httptest.NewServer(server.Handler())
	defer httpSrv.Close()

	resultCh := make(chan error, 1)
	go func() {
		body := bytes.NewBufferString(`{"content":"please stream"}`)
		req, _ := http.NewRequest(http.MethodPost, httpSrv.URL+"/api/v1/instances/"+inst.ID+"/messages", body)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			resultCh <- err
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			resultCh <- fmt.Errorf("send status=%d", resp.StatusCode)
			return
		}
		resultCh <- nil
	}()

	select {
	case <-executor.started:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for executor start")
	}

	var runID string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		runs, err := svc.ListRuns(context.Background(), principal, inst.ID, agentservice.ListRunsInput{})
		if err == nil && len(runs) > 0 {
			runID = runs[0].ID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if runID == "" {
		t.Fatalf("expected run id")
	}

	req, err := http.NewRequest(http.MethodGet, httpSrv.URL+"/api/v1/instances/"+inst.ID+"/runs/"+runID+"/events", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("stream request: %v", err)
	}
	defer resp.Body.Close()
	if got := resp.Header.Get("Content-Type"); !strings.Contains(got, "text/event-stream") {
		t.Fatalf("unexpected content type: %s", got)
	}

	reader := bufio.NewReader(resp.Body)
	seenRunning := false
	seenDone := false
	for !seenDone {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("ReadString: %v", err)
		}
		if strings.HasPrefix(line, "data: ") {
			var envelope struct {
				Type     string `json:"type"`
				Snapshot struct {
					Run struct {
						Status string `json:"status"`
					} `json:"run"`
					AssistantMessage *struct {
						Content string `json:"content"`
					} `json:"assistant_message,omitempty"`
				} `json:"snapshot"`
			}
			if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data: "))), &envelope); err != nil {
				t.Fatalf("unmarshal envelope: %v", err)
			}
			if envelope.Type == "snapshot" && envelope.Snapshot.Run.Status == string(agentservice.RunStatusRunning) {
				if !seenRunning {
					seenRunning = true
					close(executor.release)
				}
			}
			if envelope.Type == "done" {
				seenDone = true
				if envelope.Snapshot.Run.Status != string(agentservice.RunStatusSucceeded) {
					t.Fatalf("expected succeeded done event, got %#v", envelope)
				}
				if envelope.Snapshot.AssistantMessage == nil || envelope.Snapshot.AssistantMessage.Content != "released" {
					t.Fatalf("expected final assistant message, got %#v", envelope)
				}
			}
		}
	}
	if !seenRunning {
		t.Fatalf("expected running snapshot before done")
	}
	if err := <-resultCh; err != nil {
		t.Fatalf("send request failed: %v", err)
	}
}

func TestRunEventsStreamResumesFromLastEventID(t *testing.T) {
	svc, principal, inst := agentserviceTestService(t, agentservice.EchoExecutor{})
	defer svc.Close()
	_, run, _, err := svc.SendMessage(context.Background(), principal, inst.ID, agentservice.SendMessageInput{Content: "resume me"})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	events, err := svc.ListRunEventsForInstance(context.Background(), principal, inst.ID, run.ID, 0, 100)
	if err != nil || len(events) < 2 {
		t.Fatalf("events=%#v err=%v", events, err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	defer server.Close()
	httpSrv := httptest.NewServer(server.Handler())
	defer httpSrv.Close()
	req, err := http.NewRequest(http.MethodGet, httpSrv.URL+"/api/v1/instances/"+inst.ID+"/runs/"+run.ID+"/events", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Last-Event-ID", events[0].ID)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("stream request: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read stream: %v", err)
	}
	stream := string(body)
	if strings.Contains(stream, "id: "+events[0].ID+"\n") {
		t.Fatalf("stream replayed Last-Event-ID %q: %s", events[0].ID, stream)
	}
	if !strings.Contains(stream, "id: "+events[1].ID+"\n") {
		t.Fatalf("stream did not resume at event %q: %s", events[1].ID, stream)
	}
}

func TestRuntimeCapabilitiesEndpointReturnsSharedContract(t *testing.T) {
	svc, principal, inst := agentserviceTestService(t, agentservice.EchoExecutor{})
	defer svc.Close()
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	defer server.Close()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/instances/"+inst.ID+"/runtime-capabilities", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("runtime capabilities status=%d body=%s", w.Code, w.Body.String())
	}
	var snapshot agentruntime.CapabilitySnapshot
	if err := json.NewDecoder(w.Body).Decode(&snapshot); err != nil {
		t.Fatalf("decode runtime capabilities: %v", err)
	}
	if snapshot.ContractVersion != agentruntime.ContractVersion || !snapshot.Profile.Headless {
		t.Fatalf("unexpected runtime snapshot: %#v", snapshot)
	}
	ids := map[string]bool{}
	for _, module := range snapshot.Modules {
		ids[module.ModuleID] = true
	}
	if !ids["prompt.default_role"] {
		t.Fatalf("runtime snapshot missing builtin modules: %#v", snapshot.Modules)
	}
	if snapshot.Metadata[agentruntime.CapabilityMetadataLifecyclePersistenceMode] != "atomic" || snapshot.Metadata[agentruntime.CapabilityMetadataDurableOutbox] != "true" {
		t.Fatalf("unexpected lifecycle persistence metadata: %#v", snapshot.Metadata)
	}
	if _, leaked := snapshot.Metadata["workspace_dir"]; leaked {
		t.Fatalf("runtime capability metadata leaked workspace path: %#v", snapshot.Metadata)
	}
}

func TestWriteRedactedErrorIncludesStableCode(t *testing.T) {
	w := httptest.NewRecorder()
	writeRedactedError(w, fmt.Errorf("wrapped: %w", agentservice.ErrRunNotFound), t.TempDir())
	if w.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want %d", w.Code, http.StatusNotFound)
	}
	var payload struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(w.Body).Decode(&payload); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if payload.Code != "run_not_found" || !strings.Contains(payload.Error, "wrapped") {
		t.Fatalf("error payload=%#v", payload)
	}
	w = httptest.NewRecorder()
	writeRedactedError(w, fmt.Errorf("wrapped: %w", agentservice.ErrJobPersistence), t.TempDir())
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("job persistence status=%d, want %d", w.Code, http.StatusServiceUnavailable)
	}
	payload = struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}{}
	if err := json.NewDecoder(w.Body).Decode(&payload); err != nil {
		t.Fatalf("decode job persistence error response: %v", err)
	}
	if payload.Code != "job_persistence_failed" {
		t.Fatalf("job persistence error payload=%#v", payload)
	}
}

func agentserviceTestService(t *testing.T, executor agentservice.Executor) (*agentservice.Service, agentservice.Principal, agentservice.Instance) {
	t.Helper()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), executor)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	return svc, principal, *inst
}

func TestSkillMarketAccountEndpointReturnsValidationError(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(agentservice.Principal{TenantID: tenant.ID, UserID: user.ID})
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/skill-market/account", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("skill market account status = %d body = %s", w.Code, w.Body.String())
	}
	var out map[string]string
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode skill market account error: %v", err)
	}
	if out["error"] != "email is required" {
		t.Fatalf("unexpected error payload: %#v", out)
	}
}

func TestListRunsRejectsInvalidStatus(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/instances/"+inst.ID+"/runs?status=done", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body = %s", w.Code, w.Body.String())
	}
}

func TestListMessagesRejectsInvalidRole(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, agentservice.CreateSessionInput{Title: "Demo"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/instances/"+inst.ID+"/sessions/"+sess.ID+"/messages?role=tool", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body = %s", w.Code, w.Body.String())
	}
}

func TestListSessionsRejectsInvalidIncludeArchived(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/instances/"+inst.ID+"/sessions?include_archived=maybe", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body = %s", w.Code, w.Body.String())
	}
}

func TestListRunsRejectsInvalidResponseSource(t *testing.T) {
	store := agentservice.NewMemoryStore()
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/instances/"+inst.ID+"/runs?response_source=assistant", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body = %s", w.Code, w.Body.String())
	}
}

func TestAdminListTenantsRejectsInvalidStatus(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants?status=paused", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body = %s", w.Code, w.Body.String())
	}
}

func TestAdminListUsersRejectsInvalidStatus(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants/"+tenant.ID+"/users?status=paused", nil)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body = %s", w.Code, w.Body.String())
	}
}

func TestCreateMCPServerRejectsInvalidAsyncFlag(t *testing.T) {
	_, _, token, server := newMCPAuthenticatedServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers?async=maybe", strings.NewReader(`{"name":"demo","transport":"stdio","command":"demo"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body = %s", w.Code, w.Body.String())
	}
}

func TestInstallSkillRejectsInvalidAsyncFlag(t *testing.T) {
	_, _, token, server := newAsyncSkillTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/skills/install?async=maybe", strings.NewReader(`{"source":"github.com/demo/skill"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body = %s", w.Code, w.Body.String())
	}
}

func TestAdminTenantAndUserPauseResumeRoutes(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	for _, tc := range []struct {
		path   string
		status string
	}{
		{"/api/v1/admin/tenants/" + tenant.ID + "/pause", "disabled"},
		{"/api/v1/admin/tenants/" + tenant.ID + "/resume", "active"},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, nil)
		req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("tenant lifecycle %s status = %d body = %s", tc.path, w.Code, w.Body.String())
		}
		var out agentservice.Tenant
		if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
			t.Fatalf("decode tenant lifecycle: %v", err)
		}
		if string(out.Status) != tc.status {
			t.Fatalf("tenant status = %s, want %s", out.Status, tc.status)
		}
	}

	for _, tc := range []struct {
		path   string
		status string
	}{
		{"/api/v1/admin/tenants/" + tenant.ID + "/users/" + user.ID + "/pause", "disabled"},
		{"/api/v1/admin/tenants/" + tenant.ID + "/users/" + user.ID + "/resume", "active"},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, nil)
		req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("user lifecycle %s status = %d body = %s", tc.path, w.Code, w.Body.String())
		}
		var out agentservice.User
		if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
			t.Fatalf("decode user lifecycle: %v", err)
		}
		if string(out.Status) != tc.status {
			t.Fatalf("user status = %s, want %s", out.Status, tc.status)
		}
	}

	for _, action := range []string{"admin.tenant_paused", "admin.tenant_resumed", "admin.user_paused", "admin.user_resumed"} {
		events, err := svc.ListAuditEvents(context.Background(), agentservice.ListAuditEventsInput{Action: action})
		if err != nil {
			t.Fatalf("ListAuditEvents %s: %v", action, err)
		}
		if len(events) == 0 {
			t.Fatalf("expected audit event %s", action)
		}
	}
}

func TestAdminTenantAndUserCRUDAuditRoutes(t *testing.T) {
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	doAdmin := func(method, path, body string, want int) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s status = %d, want %d body = %s", method, path, w.Code, want, w.Body.String())
		}
		return w
	}

	var tenant agentservice.Tenant
	if err := json.NewDecoder(doAdmin(http.MethodPost, "/api/v1/admin/tenants", `{"name":"Audit Tenant","delete_protected":false}`, http.StatusCreated).Body).Decode(&tenant); err != nil {
		t.Fatalf("decode tenant: %v", err)
	}
	doAdmin(http.MethodPatch, "/api/v1/admin/tenants/"+tenant.ID, `{"name":"Audit Tenant Updated"}`, http.StatusOK)

	var user agentservice.User
	if err := json.NewDecoder(doAdmin(http.MethodPost, "/api/v1/admin/tenants/"+tenant.ID+"/users", `{"name":"Audit User","email":"audit@example.test"}`, http.StatusCreated).Body).Decode(&user); err != nil {
		t.Fatalf("decode user: %v", err)
	}
	doAdmin(http.MethodPatch, "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID, `{"name":"Audit User Updated"}`, http.StatusOK)
	doAdmin(http.MethodDelete, "/api/v1/admin/tenants/"+tenant.ID+"/users/"+user.ID+"?confirm=true", "", http.StatusOK)
	doAdmin(http.MethodDelete, "/api/v1/admin/tenants/"+tenant.ID+"?confirm=true", "", http.StatusOK)

	for _, action := range []string{"admin.tenant_created", "admin.tenant_updated", "admin.tenant_deleted", "admin.user_created", "admin.user_updated", "admin.user_deleted"} {
		events, err := svc.ListAuditEvents(context.Background(), agentservice.ListAuditEventsInput{TenantID: tenant.ID, Action: action})
		if err != nil {
			t.Fatalf("ListAuditEvents %s: %v", action, err)
		}
		if len(events) == 0 {
			t.Fatalf("expected tenant-scoped audit event %s", action)
		}
	}
	for _, action := range []string{"admin.user_created", "admin.user_updated", "admin.user_deleted"} {
		events, err := svc.ListAuditEvents(context.Background(), agentservice.ListAuditEventsInput{TenantID: tenant.ID, UserID: user.ID, Action: action})
		if err != nil {
			t.Fatalf("ListAuditEvents user scoped %s: %v", action, err)
		}
		if len(events) == 0 {
			t.Fatalf("expected user-scoped audit event %s", action)
		}
	}
}

func TestAdminSessionActorRecordedOnAdminAudit(t *testing.T) {
	t.Setenv("MACLAW_ADMIN_SETUP_TOKEN", "")
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test"}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/bootstrap/initialize", bytes.NewBufferString(`{"username":"owner","password":"owner-password-123"}`))
	// With no setup token configured, first-run setup is limited to a direct
	// loopback operator.
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("bootstrap status = %d body = %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/auth/login", bytes.NewBufferString(`{"username":"owner","password":"owner-password-123"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("login status = %d body = %s", w.Code, w.Body.String())
	}
	var login struct {
		Token string `json:"token"`
		Admin struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"admin"`
	}
	if err := json.NewDecoder(w.Body).Decode(&login); err != nil {
		t.Fatalf("decode login: %v", err)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenants", bytes.NewBufferString(`{"name":"Session Audited Tenant"}`))
	req.Header.Set("X-MaClaw-Admin-Secret", login.Token)
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create tenant status = %d body = %s", w.Code, w.Body.String())
	}

	events, err := svc.ListAuditEvents(context.Background(), agentservice.ListAuditEventsInput{Action: "admin.tenant_created"})
	if err != nil {
		t.Fatalf("ListAuditEvents: %v", err)
	}
	if len(events) == 0 {
		t.Fatalf("expected admin tenant create audit event")
	}
	got := events[0]
	if got.ActorUser != login.Admin.ID {
		t.Fatalf("actor_user = %q, want %q", got.ActorUser, login.Admin.ID)
	}
	if got.Metadata["auth_type"] != "admin_session" || got.Metadata["admin_username"] != login.Admin.Username {
		t.Fatalf("unexpected admin audit metadata: %#v", got.Metadata)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/audit-events?action=admin.tenant_created&actor_user_id="+url.QueryEscape(login.Admin.ID), nil)
	req.Header.Set("X-MaClaw-Admin-Secret", login.Token)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list actor audit status = %d body = %s", w.Code, w.Body.String())
	}
	var actorEvents struct {
		Items []agentservice.AuditEvent `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&actorEvents); err != nil {
		t.Fatalf("decode actor audit events: %v", err)
	}
	if len(actorEvents.Items) != 1 || actorEvents.Items[0].ActorUser != login.Admin.ID {
		t.Fatalf("unexpected actor audit events = %#v", actorEvents.Items)
	}
}
