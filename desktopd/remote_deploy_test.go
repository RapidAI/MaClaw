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

// The host needs adb to drive the redroid containers. install_host_adb must
// leave a working adb alone, then prefer the distribution package with a
// noninteractive apt-get install, and must not leave the deploy dead when
// apt is absent or the install fails (the platform-tools fallback is wired
// in a later step; here we pin the apt branch itself).
func TestRemoteDeployInstallsHostAdbWithApt(t *testing.T) {
	raw, err := os.ReadFile("remote_deploy.sh")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	start := strings.Index(text, "install_host_adb() {")
	if start < 0 {
		t.Fatal("install_host_adb is missing")
	}
	end := strings.Index(text[start:], "\ninstall_supervisor() {")
	if end < 0 {
		t.Fatal("install_host_adb body end not found")
	}
	body := text[start : start+end]
	skip := strings.Index(body, "command -v adb")
	if skip < 0 {
		t.Fatal("an existing working adb must be detected first")
	}
	if !strings.Contains(body, "adb version") {
		t.Fatal("the skip check must verify adb actually runs (adb version)")
	}
	aptget := strings.Index(body, "apt-get install -y android-tools-adb")
	if aptget < 0 {
		t.Fatal("the apt-get install of android-tools-adb is missing")
	}
	if skip > aptget {
		t.Fatal("the working-adb check must run before any apt install")
	}
	if !strings.Contains(body, "DEBIAN_FRONTEND=noninteractive") {
		t.Fatal("apt-get must run noninteractively")
	}
	if !strings.Contains(body, "command -v apt-get") {
		t.Fatal("the apt branch must be gated on apt-get existing")
	}
	// The install must be re-verified: apt succeeding without a working
	// binary must not count as success.
	ver := strings.Index(body[aptget:], "adb version")
	if ver < 0 {
		t.Fatal("the apt install must be re-verified with adb version")
	}
	// The deploy must call it in the main flow, not just define it.
	// The deploy must call it in the main flow after install_supervisor,
	// guarded so its failure does not abort under set -eu.
	supervisor := strings.Index(text, "\ninstall_supervisor\n")
	call := strings.Index(text, "if ! install_host_adb; then")
	if supervisor < 0 || call < 0 || call < supervisor {
		t.Fatal("install_host_adb is not wired into the deploy flow after install_supervisor")
	}
}

// When the distribution package is unavailable or broken, install_host_adb
// must fall through to install_platform_tools_adb, which downloads Google's
// official platform-tools zip and installs adb into /usr/local/bin or
// $DESKTOPD_DEPLOY_DIR/bin. The script must never embed a password or token:
// the download is a public unauthenticated artifact.
func TestRemoteDeployFallsBackToOfficialPlatformTools(t *testing.T) {
	raw, err := os.ReadFile("remote_deploy.sh")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)

	// install_host_adb must end by calling the platform-tools fallback.
	start := strings.Index(text, "install_host_adb() {")
	end := strings.Index(text, "install_platform_tools_adb() {")
	if start < 0 || end < start {
		t.Fatal("install_host_adb or install_platform_tools_adb is missing")
	}
	host := text[start:end]
	if !strings.Contains(host, "install_platform_tools_adb\n}") &&
		!strings.Contains(host, "install_platform_tools_adb\r") &&
		!strings.Contains(host, "\tinstall_platform_tools_adb") &&
		!strings.Contains(host, "  install_platform_tools_adb") {
		t.Fatal("install_host_adb must fall through to install_platform_tools_adb")
	}

	// The fallback body.
	fend := strings.Index(text[end:], "\ninstall_supervisor() {")
	if fend < 0 {
		t.Fatal("install_platform_tools_adb body end not found")
	}
	body := text[end : end+fend]

	if !strings.Contains(body, "platform-tools-latest-linux.zip") {
		t.Fatal("the official Google platform-tools zip URL is missing")
	}
	if !strings.Contains(body, "dl.google.com/android/repository/") {
		t.Fatal("the download must come from Google's official repository host")
	}
	if !strings.Contains(body, "curl") || !strings.Contains(body, "wget") {
		t.Fatal("the download must support curl or wget")
	}
	if !strings.Contains(body, "unzip") {
		t.Fatal("zip extraction via unzip is missing")
	}
	if !strings.Contains(body, "$out/platform-tools/adb") {
		t.Fatal("the extracted adb binary path check is missing")
	}
	if !strings.Contains(body, "/usr/local/bin/adb") {
		t.Fatal("the /usr/local/bin/adb install target is missing")
	}
	if !strings.Contains(body, "$DESKTOPD_DEPLOY_DIR/bin/adb") {
		t.Fatal("the $DESKTOPD_DEPLOY_DIR/bin/adb fallback target is missing")
	}
	if !strings.Contains(body, `ln -sf "$DESKTOPD_DEPLOY_DIR/bin/adb" /usr/local/bin/adb`) {
		t.Fatal("installing under DESKTOPD_DEPLOY_DIR must still link into /usr/local/bin when possible")
	}
	if !strings.Contains(body, "version") {
		t.Fatal("the fallback must verify adb actually runs before declaring success")
	}

	// No credential may be baked into the script: adb install uses only a
	// public unauthenticated download, and the deploy token must not leak
	// into the adb install path.
	if strings.Contains(body, "DESKTOPD_TOKEN") || strings.Contains(body, "PASSWORD") {
		t.Fatal("the adb install path must not reference any password or token")
	}
}

// adb installed outside the systemd unit's PATH must be exposed through
// /usr/local/bin/adb instead of editing the unit: rewriting the unit's
// Environment=PATH would need a daemon-reload and restart of the already
// running desktopd, which the deploy must never trigger.
func TestRemoteDeployLinksAdbIntoSystemdPath(t *testing.T) {
	raw, err := os.ReadFile("remote_deploy.sh")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)

	start := strings.Index(text, "ensure_adb_on_systemd_path() {")
	if start < 0 {
		t.Fatal("ensure_adb_on_systemd_path is missing")
	}
	end := strings.Index(text[start:], "\n}\n")
	if end < 0 {
		t.Fatal("ensure_adb_on_systemd_path body end not found")
	}
	body := text[start : start+end]

	// Already visible prefixes of the unit PATH must be left alone.
	for _, prefix := range []string{"/usr/local/bin/*", "/usr/bin/*", "/sbin/*", "/bin/*"} {
		if !strings.Contains(body, prefix) {
			t.Fatalf("the systemd PATH prefix %s must short-circuit the relink", prefix)
		}
	}
	// Off-PATH adb must be linked into /usr/local/bin without touching the unit.
	if !strings.Contains(body, "ln -sf \"$adb_bin\" /usr/local/bin/adb") {
		t.Fatal("off-PATH adb must be symlinked into /usr/local/bin/adb")
	}
	if strings.Contains(body, "Environment=PATH") {
		t.Fatal("the systemd unit PATH must not be rewritten; that would force a desktopd restart")
	}
	// Both the pre-existing-adb path and the apt-installed path must use it.
	for _, anchor := range []string{
		"adb is already available:",
		"adb installed from the distribution package:",
	} {
		pos := strings.Index(text, anchor)
		if pos < 0 {
			t.Fatalf("install log %q is missing", anchor)
		}
		window := text[pos:]
		if len(window) > 400 {
			window = window[:400]
		}
		if !strings.Contains(window, "ensure_adb_on_systemd_path") {
			t.Fatalf("the %q path must call ensure_adb_on_systemd_path", anchor)
		}
	}
}

// A failed adb provisioning must be logged as a warning and must never abort
// the deploy script: set -eu plus a bare `install_host_adb` call would stop
// the script before the systemd unit is rewritten and desktopd is restarted,
// effectively rolling back the desktop image install that already completed.
func TestRemoteDeployAdbFailureDoesNotAbortDeploy(t *testing.T) {
	raw, err := os.ReadFile("remote_deploy.sh")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)

	// The call site must guard the failure explicitly.
	if !strings.Contains(text, "if ! install_host_adb; then") {
		t.Fatal("install_host_adb must be invoked under an explicit failure guard")
	}
	if !strings.Contains(text, "WARNING: host adb provisioning failed") {
		t.Fatal("a failed adb provisioning must be logged as an explicit warning")
	}

	// A bare `install_host_adb` on its own line would abort under set -eu.
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "install_host_adb" {
			t.Fatal("bare install_host_adb aborts the deploy under set -eu; it must be guarded")
		}
	}

	// The service install and desktopd restart must come after the guard, so
	// the desktop deployment completes regardless of the adb outcome.
	guard := strings.Index(text, "if ! install_host_adb; then")
	unit := strings.Index(text, "maclaw-desktopd.service << SERVICEEOF")
	restart := strings.Index(text, "systemctl restart maclaw-desktopd.service")
	if guard < 0 || unit < 0 || restart < 0 {
		t.Fatal("adb guard, unit install or desktopd restart is missing")
	}
	if !(guard < unit && unit < restart) {
		t.Fatal("the systemd unit install and desktopd restart must come after the adb failure guard")
	}
}
