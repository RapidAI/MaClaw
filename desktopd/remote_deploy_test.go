package desktopd

import (
	"os"
	"strings"
	"testing"
)

func TestRemoteDeployKeepsPresentRedroidImage(t *testing.T) {
	raw, err := os.ReadFile("remote_deploy.sh")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	start := strings.Index(text, "pull_redroid_image() {")
	end := strings.Index(text, "provide_desktop_image() {")
	if start < 0 || end < start {
		t.Fatal("pull_redroid_image is missing")
	}
	body := text[start:end]
	present := strings.Index(body, `docker image inspect "$DESKTOPD_REDROID_IMAGE"`)
	pull := strings.Index(body, `docker pull "$src"`)
	if present < 0 || pull < 0 || present > pull {
		t.Fatalf("a present redroid image must be kept before any pull")
	}
	if !strings.Contains(body, "DESKTOPD_REDROID_IMAGE_REPLACE") {
		t.Fatal("explicit replace switch is missing")
	}
	if !strings.Contains(body, "not pulling") {
		t.Fatal("present image must skip the pull")
	}
	keep := text[strings.Index(text, "keep_redroid_generation() {"):start]
	if strings.Contains(keep, `docker rmi "$DESKTOPD_REDROID_IMAGE"`) {
		t.Fatal("replacing the local name must not rmi it; the previous id has to stay pinned")
	}
	pin := strings.Index(keep, `${DESKTOPD_REDROID_IMAGE}-${short}`)
	prev := strings.Index(keep, `docker tag "$DESKTOPD_REDROID_IMAGE" "$DESKTOPD_REDROID_IMAGE_PREV"`)
	local := strings.LastIndex(keep, `docker tag "$id" "$DESKTOPD_REDROID_IMAGE"`)
	if pin < 0 || prev < 0 || local < 0 || !(pin < prev && prev < local) {
		t.Fatal("pin, previous generation, then local name is out of order")
	}
	// desktopd only reads DESKTOPD_IMAGE_SOURCE. An explicit redroid pin has
	// to be written into that same list, or the next missing pull floats.
	write := strings.Index(text, `REDROID_SOURCE_GIVEN=`)
	env := strings.Index(text, `set_env_key DESKTOPD_IMAGE_SOURCE "$inventory"`)
	if write < 0 || env < 0 || !strings.Contains(text, `${DESKTOPD_REDROID_IMAGE}=$DESKTOPD_REDROID_IMAGE_SOURCE`) {
		t.Fatal("explicit redroid source is not inventoried into DESKTOPD_IMAGE_SOURCE")
	}
}
