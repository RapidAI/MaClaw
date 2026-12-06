package guiapp

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestUploadDesktopBotMaterialChunkPostsDecodedBytes(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	prev := desktopBotExchangeOverride
	desktopBotExchangeOverride = func(_ context.Context, method, path string, body any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		gotPath, gotBody = method+" "+path, body.(map[string]any)
		if d, ok := dest.(*DesktopBotMaterialUpload); ok {
			d.Done, d.Path = true, "~/素材/b/a.png"
		}
		return 200, nil
	}
	defer func() { desktopBotExchangeOverride = prev }()
	out, err := (&App{}).UploadDesktopBotMaterialChunk("bot 1", "up-12345678", "a.png", 0, 3, "YWJj", false)
	if err != nil || !out.Done || out.Path != "~/素材/b/a.png" || gotPath != "POST /api/v1/bots/bot%201/desktop/files" {
		t.Fatalf("%v %+v %s", err, out, gotPath)
	}
	if string(gotBody["data"].([]byte)) != "abc" || gotBody["total"].(int64) != 3 {
		t.Fatalf("body %v", gotBody)
	}
	if gotBody["allow_oversize"] != false {
		t.Fatalf("allow_oversize not carried: %v", gotBody)
	}
	if _, err := (&App{}).UploadDesktopBotMaterialChunk("b", "u", "n", 0, 1, "!!", false); err == nil {
		t.Fatal("bad base64 accepted")
	}
}

func TestUploadDesktopBotMaterialChunkResumesAConflict(t *testing.T) {
	prev := desktopBotExchangeOverride
	desktopBotExchangeOverride = func(_ context.Context, _, _ string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if d, ok := dest.(*DesktopBotMaterialUpload); ok {
			d.UploadID = "up-12345678"
			d.Received = 4
			d.Total = 8
			d.Name = "a.png"
		}
		return http.StatusConflict, errors.New("MaClawSrv 不可达")
	}
	defer func() { desktopBotExchangeOverride = prev }()
	out, err := (&App{}).UploadDesktopBotMaterialChunk("b", "up-12345678", "a.png", 4, 8, "YWJj", false)
	if err != nil || out == nil || out.Done || out.Received != 4 || out.UploadID != "up-12345678" || out.Name != "a.png" || out.Total != 8 {
		t.Fatalf("%v %+v", err, out)
	}
}

func TestUploadDesktopBotMaterialChunkSizesTheLastChunkWait(t *testing.T) {
	var waits []time.Duration
	prev := desktopBotExchangeOverride
	desktopBotExchangeOverride = func(_ context.Context, _ string, _ string, _ any, dest any, timeout time.Duration, _ map[string]string) (int, error) {
		waits = append(waits, timeout)
		if d, ok := dest.(*DesktopBotMaterialUpload); ok {
			d.Done, d.Path = true, "~/素材/b/a.bin"
		}
		return 200, nil
	}
	defer func() { desktopBotExchangeOverride = prev }()
	total := int64(300 << 20)
	if _, err := (&App{}).UploadDesktopBotMaterialChunk("b", "up-12345678", "a.bin", 0, total, "YQ==", false); err != nil {
		t.Fatal(err)
	}
	if _, err := (&App{}).UploadDesktopBotMaterialChunk("b", "up-12345678", "a.bin", total-1, total, "YQ==", false); err != nil {
		t.Fatal(err)
	}
	if len(waits) != 2 || waits[0] != 10*time.Minute {
		t.Fatalf("waits %v", waits)
	}
	if want := desktop.UploadBudget(total) + 2*time.Minute; waits[1] != want {
		t.Fatalf("last wait %v want %v", waits[1], want)
	}
}
