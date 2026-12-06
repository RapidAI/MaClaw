package cloudagent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
)

const cloudPreviewTinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func cloudPreviewHost(t *testing.T, vision bool) (*Runtime, *instance, *agentHost) {
	t.Helper()
	rt := openRuntime(t)
	spec := putCoding(t, rt, "http://127.0.0.1:9")
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	root, err := jailRoot(inst.dir, KindCoding)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	h := &agentHost{
		rt: rt, inst: inst, task: "task-preview", request: "req-preview", coding: true,
		cfg: corelib.MaclawLLMConfig{SupportsVision: vision},
	}
	t.Cleanup(h.CloseVisualPreview)
	return rt, inst, h
}

func cloudPreviewWriteArgs(path, content string) string {
	raw, err := json.Marshal(map[string]string{"path": path, "content": content})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func cloudPreviewFinished(t *testing.T, rt *Runtime, id string) []string {
	t.Helper()
	raw, err := rt.Control(context.Background(), id, "user-a", "cloud_watch_task", []byte(`{"task_id":"task-preview"}`))
	if err != nil {
		t.Fatal(err)
	}
	var snap struct {
		Parts []struct {
			Text string `json:"text"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, part := range snap.Parts {
		if strings.Contains(part.Text, `"event":"tool_finished"`) {
			out = append(out, part.Text)
		}
	}
	return out
}

func cloudPreviewGet(t *testing.T, rawURL string) (int, []byte) {
	t.Helper()
	var last error
	for i := 0; i < 20; i++ {
		resp, err := http.Get(rawURL)
		if err != nil {
			last = err
			time.Sleep(20 * time.Millisecond)
			continue
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			last = readErr
			time.Sleep(20 * time.Millisecond)
			continue
		}
		return resp.StatusCode, body
	}
	t.Fatalf("get failed: %v", last)
	return 0, nil
}

func TestCloudPagePreviewShowsTheModelAndTheEvent(t *testing.T) {
	rt, inst, h := cloudPreviewHost(t, true)
	var seen []string
	h.visualCapture = func(pageURL string) (string, error) {
		seen = append(seen, pageURL)
		code, body := cloudPreviewGet(t, pageURL)
		if code != http.StatusOK || !strings.Contains(string(body), "<h1>Hi</h1>") {
			t.Fatalf("page status=%d body=%q", code, body)
		}
		return cloudPreviewTinyPNG, nil
	}
	got := h.ExecuteToolStructured("write_file", cloudPreviewWriteArgs("web/index.html", "<h1>Hi</h1>\n"))
	if !strings.Contains(got.Result, "已写入 web/index.html") || !strings.Contains(got.Result, "预览图已附上") {
		t.Fatalf("result = %q", got.Result)
	}
	if strings.Contains(got.Result, "iVBOR") || strings.Contains(got.Result, "127.0.0.1") {
		t.Fatalf("result leaked the shot: %q", got.Result)
	}
	if len(got.ModelImages) != 1 || got.ModelImages[0].Purpose != agent.VisualPreviewImagePurpose || got.ModelImages[0].Base64 != cloudPreviewTinyPNG {
		t.Fatalf("images = %+v", got.ModelImages)
	}
	if len(seen) != 1 || !strings.HasSuffix(seen[0], "/index.html") || !strings.Contains(seen[0], "127.0.0.1") {
		t.Fatalf("capture urls = %v", seen)
	}
	events := cloudPreviewFinished(t, rt, inst.meta.ID)
	if len(events) != 1 {
		t.Fatalf("events = %v", events)
	}
	var payload struct {
		VisualPreview struct {
			ID   string `json:"id"`
			Page string `json:"page"`
		} `json:"visual_preview"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(events[0], "Coding Agent Event:")), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.VisualPreview.Page != "web/index.html" || !cloudVisualPreviewID(payload.VisualPreview.ID) {
		t.Fatalf("visual_preview = %+v", payload.VisualPreview)
	}
	if strings.Contains(events[0], "iVBOR") || strings.Contains(events[0], "127.0.0.1") {
		t.Fatalf("event leaked the shot: %s", events[0])
	}
	pngPath := filepath.Join(inst.dir, "visual-preview", payload.VisualPreview.ID+".png")
	workspace := filepath.Join(inst.dir, "workspace")
	if insideRoot(workspace, pngPath) {
		t.Fatalf("png %s is inside %s", pngPath, workspace)
	}
	raw, err := os.ReadFile(pngPath)
	if err != nil || !pngMagicOK(raw) {
		t.Fatalf("saved png err=%v", err)
	}
	served, err := rt.Control(context.Background(), inst.meta.ID, "user-a", "cloud_visual_preview", []byte(`{"preview_id":"`+payload.VisualPreview.ID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		MIME string `json:"mime"`
		Data string `json:"data_base64"`
	}
	if err := json.Unmarshal(served, &body); err != nil || body.MIME != "image/png" || body.Data != cloudPreviewTinyPNG {
		t.Fatalf("served = %s err=%v", served, err)
	}
}

func TestCloudPagePreviewFailureKeepsTheWrite(t *testing.T) {
	rt, inst, h := cloudPreviewHost(t, true)
	h.visualCapture = func(string) (string, error) {
		return "", fmt.Errorf("127.0.0.1/token iVBOR")
	}
	got := h.ExecuteToolStructured("write_file", cloudPreviewWriteArgs("web/index.html", "<h1>Hi</h1>\n"))
	if !strings.Contains(got.Result, "已写入 web/index.html") || !strings.Contains(got.Result, "没有预览图") {
		t.Fatalf("result = %q", got.Result)
	}
	if strings.Contains(got.Result, "iVBOR") || strings.Contains(got.Result, "127.0.0.1") {
		t.Fatalf("result leaked the failure: %q", got.Result)
	}
	if len(got.ModelImages) != 0 {
		t.Fatalf("images = %+v", got.ModelImages)
	}
	events := cloudPreviewFinished(t, rt, inst.meta.ID)
	if len(events) != 1 || strings.Contains(events[0], "visual_preview") || strings.Contains(events[0], "iVBOR") || strings.Contains(events[0], "127.0.0.1") {
		t.Fatalf("events = %v", events)
	}
	if !strings.Contains(events[0], `"outcome":"success"`) {
		t.Fatalf("write was failed: %s", events[0])
	}
}

func TestCloudPagePreviewNonVisionStillSavesForTheDesktop(t *testing.T) {
	rt, inst, h := cloudPreviewHost(t, false)
	h.visualCapture = func(string) (string, error) { return cloudPreviewTinyPNG, nil }
	got := h.ExecuteToolStructured("write_file", cloudPreviewWriteArgs("web/index.html", "<h1>Hi</h1>\n"))
	if !strings.Contains(got.Result, "当前模型看不到画面") || len(got.ModelImages) != 0 {
		t.Fatalf("result=%q images=%d", got.Result, len(got.ModelImages))
	}
	events := cloudPreviewFinished(t, rt, inst.meta.ID)
	if len(events) != 1 || !strings.Contains(events[0], `"visual_preview"`) || strings.Contains(events[0], "iVBOR") {
		t.Fatalf("events = %v", events)
	}
}

func TestCloudPagePreviewSessionDoesNotCapture(t *testing.T) {
	rt := openRuntime(t)
	spec := putKind(t, rt, KindSession)
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jailRoot(inst.dir, KindSession); err != nil {
		t.Fatal(err)
	}
	h := &agentHost{rt: rt, inst: inst, task: "task-preview", request: "req-preview"}
	h.visualCapture = func(string) (string, error) {
		t.Fatal("session turn captured a page")
		return "", nil
	}
	got := h.ExecuteTool("write_file", cloudPreviewWriteArgs("index.html", "<h1>Hi</h1>\n"))
	if !strings.Contains(got, "已写入 index.html") || strings.Contains(got, "预览") {
		t.Fatalf("result = %q", got)
	}
}

func TestCloudPagePreviewStylesheetUsesIndex(t *testing.T) {
	_, _, h := cloudPreviewHost(t, true)
	var seen []string
	h.visualCapture = func(pageURL string) (string, error) {
		seen = append(seen, pageURL)
		code, body := cloudPreviewGet(t, pageURL)
		if code != http.StatusOK {
			t.Fatalf("page status=%d", code)
		}
		if strings.HasSuffix(pageURL, "/index.html") && len(seen) > 1 {
			cssURL := strings.TrimSuffix(pageURL, "index.html") + "app.css"
			cssCode, cssBody := cloudPreviewGet(t, cssURL)
			if cssCode != http.StatusOK || string(cssBody) != "body{color:red}\n" {
				t.Fatalf("css status=%d body=%q", cssCode, cssBody)
			}
			dirCode, _ := cloudPreviewGet(t, strings.TrimSuffix(pageURL, "index.html"))
			if dirCode != http.StatusNotFound {
				t.Fatalf("directory status=%d", dirCode)
			}
		}
		if !strings.Contains(string(body), "<h1>") && len(seen) == 1 {
			t.Fatalf("first page = %q", body)
		}
		return cloudPreviewTinyPNG, nil
	}
	css := h.ExecuteToolStructured("write_file", cloudPreviewWriteArgs("web/app.css", "body{}\n"))
	if len(seen) != 0 || strings.Contains(css.Result, "预览") {
		t.Fatalf("css-only captures=%d result=%q", len(seen), css.Result)
	}
	page := h.ExecuteToolStructured("write_file", cloudPreviewWriteArgs("web/index.html", "<h1>Hi</h1>\n"))
	if len(seen) != 1 || !strings.HasSuffix(seen[0], "/index.html") || !strings.Contains(page.Result, "预览图已附上") {
		t.Fatalf("index captures=%v result=%q", seen, page.Result)
	}
	again := h.ExecuteToolStructured("write_file", cloudPreviewWriteArgs("web/app.css", "body{color:red}\n"))
	if len(seen) != 2 || !strings.HasSuffix(seen[1], "/index.html") || !strings.Contains(again.Result, "预览图已附上") {
		t.Fatalf("css recapture=%v result=%q", seen, again.Result)
	}
}

func TestCloudPagePreviewReusesTheSamePNG(t *testing.T) {
	rt, inst, h := cloudPreviewHost(t, true)
	calls := 0
	h.visualCapture = func(string) (string, error) {
		calls++
		return cloudPreviewTinyPNG, nil
	}
	h.ExecuteToolStructured("write_file", cloudPreviewWriteArgs("web/index.html", "<h1>One</h1>\n"))
	h.ExecuteToolStructured("write_file", cloudPreviewWriteArgs("web/index.html", "<h1>Two</h1>\n"))
	if calls != 2 {
		t.Fatalf("captures = %d", calls)
	}
	events := cloudPreviewFinished(t, rt, inst.meta.ID)
	if len(events) != 2 {
		t.Fatalf("events = %d", len(events))
	}
	id := previewIDFromEvent(t, events[0])
	if id == "" || id != previewIDFromEvent(t, events[1]) {
		t.Fatalf("ids = %q %q", id, previewIDFromEvent(t, events[1]))
	}
	entries, err := os.ReadDir(filepath.Join(inst.dir, "visual-preview"))
	if err != nil || len(entries) != 1 || entries[0].Name() != id+".png" {
		t.Fatalf("files=%v err=%v", entries, err)
	}
}

func TestCloudPreviewSafePathAndHandler(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("<h1>Hi</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "app.css"), []byte("body{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"../secret.txt", "%2e%2e/secret.txt", `%2E%2E/secret.txt`, `..\secret.txt`, "index.html/../app.css"} {
		if _, err := cloudPreviewSafePath(root, rel); err == nil {
			t.Fatalf("accepted %q", rel)
		}
	}
	token := "0123456789abcdef0123456789abcdef"
	handler := newCloudPreviewHandler(root, token)
	status := func(method, path string) int {
		t.Helper()
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, nil)
		handler.ServeHTTP(rr, req)
		return rr.Code
	}
	if code := status(http.MethodGet, "/v/"+token+"/"); code != http.StatusNotFound {
		t.Fatalf("directory = %d", code)
	}
	if code := status(http.MethodPost, "/v/"+token+"/index.html"); code != http.StatusMethodNotAllowed {
		t.Fatalf("post = %d", code)
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/v/"+token+"/app.css", nil))
	if rr.Code != http.StatusOK || rr.Body.String() != "body{}" {
		t.Fatalf("css = %d %q", rr.Code, rr.Body.String())
	}
	if code := status(http.MethodGet, "/v/"+token+"/%2e%2e/secret.txt"); code != http.StatusNotFound {
		t.Fatalf("encoded parent = %d", code)
	}
	if code := status(http.MethodGet, "/v/ffffffffffffffffffffffffffffffff/index.html"); code != http.StatusNotFound {
		t.Fatalf("wrong token = %d", code)
	}
}

func TestCloudVisualPreviewServeRejectsBadFiles(t *testing.T) {
	rt := openRuntime(t)
	spec := putCoding(t, rt, "http://127.0.0.1:9")
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(inst.dir, "visual-preview")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const textID = "aaaaaaaaaaaaaaaa"
	if err := os.WriteFile(filepath.Join(dir, textID+".png"), []byte("not a png"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Control(context.Background(), spec.ID, "user-a", "cloud_visual_preview", []byte(`{"preview_id":"`+textID+`"}`)); err == nil || !strings.Contains(err.Error(), "没有找到这张预览图") {
		t.Fatalf("text file err=%v", err)
	}
	if _, err := rt.Control(context.Background(), spec.ID, "user-a", "cloud_visual_preview", []byte(`{"preview_id":"../secret"}`)); err == nil || !strings.Contains(err.Error(), "预览图无效") {
		t.Fatalf("bad id err=%v", err)
	}
	if _, err := rt.Control(context.Background(), spec.ID, "user-a", "cloud_visual_preview", []byte(`{"preview_id":"ABCDEF0123456789"}`)); err == nil || !strings.Contains(err.Error(), "预览图无效") {
		t.Fatalf("uppercase id err=%v", err)
	}
	png, err := base64.StdEncoding.DecodeString(cloudPreviewTinyPNG)
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(t.TempDir(), "real.png")
	if err := os.WriteFile(real, png, 0o600); err != nil {
		t.Fatal(err)
	}
	const linkID = "bbbbbbbbbbbbbbbb"
	if err := os.Symlink(real, filepath.Join(dir, linkID+".png")); err != nil {
		t.Logf("symlink skipped: %v", err)
		return
	}
	if _, err := rt.serveVisualPreview(inst, linkID); err == nil || !strings.Contains(err.Error(), "没有找到这张预览图") {
		t.Fatalf("symlink err=%v", err)
	}
}

func TestOfficialCloudConfigSeesImages(t *testing.T) {
	t.Setenv("MACLAW_HUB_URL", "https://hub.example")
	rt := openRuntime(t)
	spec := putKind(t, rt, KindCoding)
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	cfg := rt.maclawCfg(inst)
	if !cfg.SupportsVision || cfg.Model != "auto" {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestSaveVisualPreviewRewritesAShortFile(t *testing.T) {
	_, inst, h := cloudPreviewHost(t, true)
	id, err := h.saveVisualPreview(cloudPreviewTinyPNG)
	if err != nil || id == "" {
		t.Fatalf("save %v %q", err, id)
	}
	dest := filepath.Join(inst.dir, "visual-preview", id+".png")
	if err := os.WriteFile(dest, []byte{0x89, 'P', 'N', 'G'}, 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := h.saveVisualPreview(cloudPreviewTinyPNG)
	if err != nil || again != id {
		t.Fatalf("rewrite %v %q", err, again)
	}
	got, err := os.ReadFile(dest)
	raw, decErr := base64.StdEncoding.DecodeString(cloudPreviewTinyPNG)
	if err != nil || decErr != nil || !bytes.Equal(got, raw) {
		t.Fatalf("file %d err %v %v", len(got), err, decErr)
	}
}

func TestShrinkCloudPreviewPNGKeepsAHumanPicture(t *testing.T) {
	stored, modelOK, err := shrinkCloudPreviewPNG(cloudPreviewTinyPNG, 1, serveFileMaxBytes)
	if err != nil || modelOK {
		t.Fatalf("human picture model=%v err=%v", modelOK, err)
	}
	raw, err := base64.StdEncoding.DecodeString(stored)
	if err != nil || !pngMagicOK(raw) || len(raw) > serveFileMaxBytes {
		t.Fatalf("png %d err %v", len(raw), err)
	}
	if _, _, err := shrinkCloudPreviewPNG(cloudPreviewTinyPNG, 1, len(raw)-1); err == nil {
		t.Fatal("expected the serve cap to drop the picture")
	}
	same, ok, err := shrinkCloudPreviewPNG(cloudPreviewTinyPNG, cloudPreviewVisionMaxBytes, serveFileMaxBytes)
	if err != nil || !ok || same != cloudPreviewTinyPNG {
		t.Fatalf("tiny model=%v err=%v", ok, err)
	}
}

func TestLatestCloudVisualPreviewIgnoresAFailedWrite(t *testing.T) {
	got := latestCloudVisualPreviews([]string{
		`Coding Agent Event: {"event":"tool_finished","detail":"write_file","outcome":"failed","visual_preview":{"id":"0123456789abcdef","page":"web/index.html"}}`,
		`Coding Agent Event: {"event":"tool_finished","detail":"write_file","outcome":"success","visual_preview":{"id":"fedcba9876543210","page":"web/about.html"}}`,
		`Coding Agent Event: {"event":"tool_finished","detail":"write_file","outcome":"success","visual_preview":{"id":"aaaaaaaaaaaaaaaa","page":"web/about.html"}}`,
	})
	if len(got) != 1 || got[0].ID != "aaaaaaaaaaaaaaaa" || got[0].Page != "web/about.html" {
		t.Fatalf("shots %+v", got)
	}
}

func TestLiveLaneKeepsAgedPageShot(t *testing.T) {
	rt, inst, _ := cloudPreviewHost(t, true)
	const shot = `Coding Agent Event: {"event":"tool_finished","detail":"write_file","outcome":"success","visual_preview":{"id":"0123456789abcdef","page":"web/index.html"}}`
	lane := &streamLane{}
	rt.noteLive(lane, "req", "progress", shot, nil)
	for i := 0; i < 45; i++ {
		rt.noteLive(lane, "req", "progress", fmt.Sprintf("步骤%d", i), nil)
	}
	if len(lane.progress) != cloudTurnEventsMax {
		t.Fatalf("progress %d", len(lane.progress))
	}
	if strings.Contains(lane.progress[0].Text, "0123456789abcdef") {
		t.Fatal("aged shot stayed in the progress tail")
	}
	if len(lane.shots) != 1 || lane.shots[0].ID != "0123456789abcdef" || lane.shots[0].Page != "web/index.html" {
		t.Fatalf("shots %+v", lane.shots)
	}
	rt.streamMu.Lock()
	if rt.stream == nil {
		rt.stream = map[string]*streamLane{}
	}
	rt.stream[inst.meta.ID+"\ntask-preview"] = lane
	rt.streamMu.Unlock()
	raw, err := rt.watchSnapshot(inst, "task-preview")
	if err != nil {
		t.Fatal(err)
	}
	var snap struct {
		Parts []struct {
			Text string `json:"text"`
		} `json:"parts"`
		VisualPreviews []struct {
			ID   string `json:"id"`
			Page string `json:"page"`
		} `json:"visual_previews"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.VisualPreviews) != 1 || snap.VisualPreviews[0].ID != "0123456789abcdef" || snap.VisualPreviews[0].Page != "web/index.html" {
		t.Fatalf("snapshot shots %+v", snap.VisualPreviews)
	}
	for _, part := range snap.Parts {
		if strings.Contains(part.Text, "0123456789abcdef") {
			t.Fatal("snapshot parts copied the aged shot")
		}
	}
}

func previewIDFromEvent(t *testing.T, text string) string {
	t.Helper()
	var payload struct {
		VisualPreview struct {
			ID string `json:"id"`
		} `json:"visual_preview"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(text, "Coding Agent Event:")), &payload); err != nil {
		t.Fatal(err)
	}
	return payload.VisualPreview.ID
}
