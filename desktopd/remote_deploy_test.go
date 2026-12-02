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

// The official redroid image has no shell, so its contract check cannot
// even start. pull_redroid_image must try the contract first, then build
// the shell thin layer and re-check; an upstream that never passes the
// contract must never be tagged as maclaw-redroid:12.
func TestRemoteDeployBuildsShellLayerForShellLessUpstream(t *testing.T) {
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
	check := strings.Index(body, `docker run --rm --entrypoint sh "$id" -c 'test -x /init && test -d /system'`)
	build := strings.Index(body, `docker build`)
	df := strings.Index(body, `Dockerfile.redroid`)
	if check < 0 {
		t.Fatal("the direct contract check on the pulled id is missing")
	}
	if build < 0 || df < 0 || df > build {
		t.Fatal("the shell thin layer build of Dockerfile.redroid is missing")
	}
	if check > build {
		t.Fatal("the contract must be tried on the pulled image before building the thin layer")
	}
	if !strings.Contains(body, `REDROID_SOURCE="$src"`) && !strings.Contains(body, `"REDROID_SOURCE=$src"`) {
		t.Fatal("the thin layer build must use the pulled source as its base")
	}
	// The local name is only ever tagged inside keep_redroid_generation,
	// which runs after a passed contract check. There must be no second,
	// unchecked tagging of the bare upstream id.
	if strings.Contains(body, `docker tag "$id" "$DESKTOPD_REDROID_IMAGE"`) {
		t.Fatal("pull_redroid_image must not tag the local name itself; only the contract-passed generation is tagged")
	}
	// Every failure path returns before a tag: the bare upstream id must
	// not become maclaw-redroid:12 when the contract or the build fails.
	if !strings.Contains(body, "left unchanged") {
		t.Fatal("failure paths must leave the existing image unchanged")
	}
}
