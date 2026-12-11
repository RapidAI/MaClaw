package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

func TestKnowledgeCloudTextFileAndImageImportsReachTheOwnerLibrary(t *testing.T) {
	var seen []string
	var textBody string
	var fileBody []byte
	var fileType string
	var fileKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"alice-token","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/knowledge/import/text":
			raw, _ := io.ReadAll(r.Body)
			textBody = string(raw)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"status":"completed","source_id":"src_text"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/knowledge/import/file":
			fileType = r.Header.Get("Content-Type")
			fileKey = r.Header.Get("Idempotency-Key")
			fileBody, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"job_id":"job_file","status":"queued"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/knowledge/import/image":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"imported":1,"source_ids":["src_img"]}`))
		default:
			t.Errorf("unexpected srv call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	raw, err := json.Marshal(map[string]any{
		"base_url": srv.URL,
		"principals": []map[string]any{{
			"hub_user_id": "alice", "tenant_id": "maclaw-tenant",
			"user_id": "user_alice", "api_key": "key-alice", "api_secret": "sec-alice",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	settings := &knowledgeCloudSettings{m: map[string]string{botmgmt.SettingsKey: string(raw)}}
	svc := botmgmt.NewService(settings)
	auth := knowledgeCloudAuth{tenant: "tenant_default", user: "alice", token: "tok-alice"}

	textReq := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/cloud/import/text", strings.NewReader(`{"text":"北京天气","title":"天气"}`))
	textReq.Header.Set("Authorization", "Bearer tok-alice")
	textRec := httptest.NewRecorder()
	PostKnowledgeCloudImportText(svc, auth)(textRec, textReq)
	if textRec.Code != http.StatusCreated || !strings.Contains(textRec.Body.String(), "src_text") {
		t.Fatalf("text relay status=%d body=%s", textRec.Code, textRec.Body.String())
	}
	if !strings.Contains(textBody, `"text":"北京天气"`) || !strings.Contains(textBody, `"labels":"mbot"`) {
		t.Fatalf("text body = %s", textBody)
	}

	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	part, err := writer.CreateFormFile("file", "note.md")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("# note"))
	_ = writer.Close()
	fileReq := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/cloud/import/file", bytes.NewReader(form.Bytes()))
	fileReq.Header.Set("Authorization", "Bearer tok-alice")
	fileReq.Header.Set("Content-Type", writer.FormDataContentType())
	fileReq.Header.Set("Idempotency-Key", "mbotk_test")
	fileRec := httptest.NewRecorder()
	PostKnowledgeCloudImportFile(svc, auth)(fileRec, fileReq)
	if fileRec.Code != http.StatusAccepted || !strings.Contains(fileRec.Body.String(), "job_file") {
		t.Fatalf("file relay status=%d body=%s", fileRec.Code, fileRec.Body.String())
	}
	if fileKey != "mbotk_test" || !strings.HasPrefix(fileType, "multipart/form-data") || !bytes.Contains(fileBody, []byte("# note")) {
		t.Fatalf("file was not forwarded intact: type=%q key=%q body=%q", fileType, fileKey, fileBody)
	}

	imageReq := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/cloud/import/image", bytes.NewReader(form.Bytes()))
	imageReq.Header.Set("Authorization", "Bearer tok-alice")
	imageReq.Header.Set("Content-Type", writer.FormDataContentType())
	imageRec := httptest.NewRecorder()
	PostKnowledgeCloudImportImage(svc, auth)(imageRec, imageReq)
	if imageRec.Code != http.StatusOK || !strings.Contains(imageRec.Body.String(), "src_img") {
		t.Fatalf("image relay status=%d body=%s", imageRec.Code, imageRec.Body.String())
	}

	empty := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/cloud/import/text", strings.NewReader(`{"text":"  "}`))
	empty.Header.Set("Authorization", "Bearer tok-alice")
	emptyRec := httptest.NewRecorder()
	PostKnowledgeCloudImportText(svc, auth)(emptyRec, empty)
	if emptyRec.Code != http.StatusBadRequest {
		t.Fatalf("blank text status = %d", emptyRec.Code)
	}
	plain := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/cloud/import/file", strings.NewReader("not-multipart"))
	plain.Header.Set("Authorization", "Bearer tok-alice")
	plain.Header.Set("Content-Type", "text/plain")
	plainRec := httptest.NewRecorder()
	PostKnowledgeCloudImportFile(svc, auth)(plainRec, plain)
	if plainRec.Code != http.StatusBadRequest {
		t.Fatalf("plain file status = %d", plainRec.Code)
	}
	if len(seen) == 0 {
		t.Fatal("srv saw nothing")
	}
}
