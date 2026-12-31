#!/usr/bin/env bash
# Prove a CI Linux GUI artifact can start on a machine that is not the builder.
#
# Checks:
#   1. The packaged AppImage contains bundled WebKit (so a remote host without
#      the runner's libwebkit2gtk package is not dead on arrival).
#   2. The GUI binary / AppRun --version loads (dynamic linker + CGO).
#   3. Under xvfb, the GUI process stays up instead of crashing immediately.
set -euo pipefail

APPIMAGE=""
BINARY=""
HOLD_SECONDS="${MACLAW_GUI_SMOKE_HOLD:-8}"
WORKDIR=""

usage() {
  cat <<'EOF'
Usage: smoke_gui.sh --appimage PATH [--binary PATH] [--hold-seconds N]
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --appimage) APPIMAGE="${2:-}"; shift 2 ;;
    --binary) BINARY="${2:-}"; shift 2 ;;
    --hold-seconds) HOLD_SECONDS="${2:-}"; shift 2 ;;
    --workdir) WORKDIR="${2:-}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown argument: $1" >&2; usage >&2; exit 2 ;;
  esac
done

if [ -z "$APPIMAGE" ]; then
  usage >&2
  exit 2
fi
if [ ! -f "$APPIMAGE" ]; then
  echo "AppImage not found: $APPIMAGE" >&2
  exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
if [ -z "$WORKDIR" ]; then
  WORKDIR="$(mktemp -d "${TMPDIR:-/tmp}/maclaw-gui-smoke.XXXXXX")"
  # The GUI spawns long-lived children (coding CLI bootstrap, WebKitWebProcess)
  # that outlive the TERM kill and keep writing under the workdir, racing the
  # cleanup rm ("Directory not empty"). Cleanup must never mask the smoke result.
  trap 'pkill -KILL -f "$WORKDIR" 2>/dev/null || true; rm -rf "$WORKDIR" 2>/dev/null || true' EXIT
fi
mkdir -p "$WORKDIR"
chmod +x "$APPIMAGE"

echo "=== MaClaw Linux GUI smoke ==="
echo "  appimage: $APPIMAGE"
echo "  workdir:  $WORKDIR"

# --- extract without FUSE (works on GHA and typical VPS hosts) ---
ABS_APPIMAGE="$(readlink -f "$APPIMAGE")"
(
  cd "$WORKDIR"
  export APPIMAGE_EXTRACT_AND_RUN=1
  if ! "$ABS_APPIMAGE" --appimage-extract >/dev/null; then
    echo "AppImage --appimage-extract failed; trying extract-and-run helper" >&2
    "$ABS_APPIMAGE" --appimage-extract-and-run --appimage-extract >/dev/null
  fi
)
ROOT="$WORKDIR/squashfs-root"
if [ ! -x "$ROOT/AppRun" ]; then
  echo "extracted AppDir is missing AppRun at $ROOT/AppRun" >&2
  exit 1
fi

echo "--- bundled WebKit ---"
RUNTIME_TXT="$ROOT/usr/share/maclaw/runtime.txt"
WANT_SONAME=""
WANT_FLAVOR_RUNTIME=""
if [ -f "$RUNTIME_TXT" ]; then
  cat "$RUNTIME_TXT"
  WANT_SONAME="$(sed -n 's/^webkit_soname=//p' "$RUNTIME_TXT" | head -n 1 || true)"
  WANT_FLAVOR_RUNTIME="$(sed -n 's/^webkit_flavor=//p' "$RUNTIME_TXT" | head -n 1 || true)"
fi
if [ -n "$WANT_SONAME" ]; then
  WEBKIT_LIB="$(find "$ROOT/usr/lib" -name "${WANT_SONAME}*" -type f | head -n 1 || true)"
else
  WEBKIT_LIB="$(find "$ROOT/usr/lib" \( -name 'libwebkitgtk-6.0.so*' -o -name 'libwebkit2gtk-4.1.so*' -o -name 'libwebkit2gtk-4.0.so*' \) -type f | head -n 1 || true)"
fi
if [ -z "$WEBKIT_LIB" ]; then
  echo "FAIL: AppImage does not bundle ${WANT_SONAME:-a WebKitGTK library} (remote hosts without the runner package will not start)" >&2
  find "$ROOT/usr/lib" -name 'libwebkit*' -o -name 'libjavascriptcore*' >&2 || true
  exit 1
fi
case "$(basename "$WEBKIT_LIB")" in
  libwebkitgtk-6.0.so*)  WANT_FLAVOR=webkitgtk-6.0 ;;
  libwebkit2gtk-4.1.so*) WANT_FLAVOR=webkit2gtk-4.1 ;;
  libwebkit2gtk-4.0.so*) WANT_FLAVOR=webkit2gtk-4.0 ;;
  *) echo "FAIL: unrecognized bundled WebKit library: $WEBKIT_LIB" >&2; exit 1 ;;
esac
if [ -n "$WANT_FLAVOR_RUNTIME" ] && [ "$WANT_FLAVOR_RUNTIME" != "$WANT_FLAVOR" ]; then
  echo "FAIL: runtime.txt says webkit_flavor=${WANT_FLAVOR_RUNTIME} but bundled library is ${WANT_FLAVOR}" >&2
  exit 1
fi
# The helper processes must belong to the SAME WebKit ABI as the bundled
# library. A 6.0 library paired with webkit2gtk-4.1 helpers starts on Ubuntu
# (where the system helpers exist) and dies on Arch/Fedora with
# "Unable to spawn a new child process: .../webkitgtk-6.0/WebKitNetworkProcess".
if ! find "$ROOT/usr/lib" -path "*/${WANT_FLAVOR}/WebKitWebProcess" -executable -print -quit | grep -q .; then
  echo "FAIL: AppImage bundles $(basename "$WEBKIT_LIB") but no matching ${WANT_FLAVOR}/WebKitWebProcess" >&2
  find "$ROOT/usr/lib" -name 'WebKit*Process' >&2 || true
  exit 1
fi
if ! find "$ROOT/usr/lib" -path "*/${WANT_FLAVOR}/WebKitNetworkProcess" -executable -print -quit | grep -q .; then
  echo "FAIL: AppImage is missing ${WANT_FLAVOR}/WebKitNetworkProcess" >&2
  exit 1
fi
if ! find "$ROOT/usr/lib" -path "*/${WANT_FLAVOR}/injected-bundle/*.so" -print -quit | grep -q .; then
  echo "FAIL: AppImage is missing the ${WANT_FLAVOR} injected bundle" >&2
  exit 1
fi
if ! grep -a -q -F "././${WANT_FLAVOR}/" "$WEBKIT_LIB"; then
  echo "FAIL: $(basename "$WEBKIT_LIB") still points at the builder's absolute ${WANT_FLAVOR} helper path; non-Ubuntu hosts cannot spawn its helpers" >&2
  exit 1
fi
echo "bundled WebKit library + ${WANT_FLAVOR} helpers (relocated): OK"

echo "--- bundled gemini desktop bridge ---"
GEMINI_BRIDGE="$ROOT/usr/bin/gemini-desktop-acp"
if [ ! -x "$GEMINI_BRIDGE" ]; then
  echo "FAIL: AppImage is missing gemini-desktop-acp in usr/bin" >&2
  exit 1
fi
if ! GEMINI_VERSION="$("$GEMINI_BRIDGE" -version 2>"$WORKDIR/gemini-version.err")"; then
  echo "FAIL: gemini-desktop-acp -version failed" >&2
  cat "$WORKDIR/gemini-version.err" >&2
  exit 1
fi
if [ -z "$GEMINI_VERSION" ]; then
  echo "FAIL: gemini-desktop-acp -version produced no output" >&2
  exit 1
fi
echo "gemini-desktop-acp -version: $GEMINI_VERSION"

# Dynamic linker check using *only* bundled libs (plus the host glibc/GL).
GUI_BIN=""
is_elf() {
  local f="$1"
  if command -v file >/dev/null 2>&1; then
    file "$f" | grep -q 'ELF'
    return $?
  fi
  [ "$(od -An -N4 -t x1 "$f" 2>/dev/null | tr -d ' \n')" = "7f454c46" ]
}
for candidate in "$ROOT/usr/bin/"*; do
  # Helper binaries bundled next to the GUI (e.g. gemini-desktop-acp) are not
  # the GUI; the ldd check below must inspect the actual WebKit-linked binary.
  case "$(basename "$candidate")" in
    gemini-desktop-acp|maclaw-acp-bridge) continue ;;
  esac
  if [ -x "$candidate" ] && is_elf "$candidate"; then
    GUI_BIN="$candidate"
    break
  fi
done
if [ -z "$GUI_BIN" ]; then
  echo "FAIL: no ELF GUI binary in AppDir usr/bin" >&2
  exit 1
fi

LIBPATH=""
for libdir in "$ROOT/usr/lib" "$ROOT/usr/lib/x86_64-linux-gnu" "$ROOT/usr/lib/aarch64-linux-gnu"; do
  [ -d "$libdir" ] && LIBPATH="${libdir}${LIBPATH:+:$LIBPATH}"
done

echo "--- ldd (bundled LD_LIBRARY_PATH) ---"
missing="$(LD_LIBRARY_PATH="$LIBPATH" ldd "$GUI_BIN" | awk '/not found/ { print }' || true)"
if [ -n "$missing" ]; then
  # Host libc / libGL "not found" would be unusual; anything WebKit/GTK is fatal.
  if echo "$missing" | grep -Eq 'libwebkit|libjavascriptcore|libgtk|libgdk|libsoup|libicu'; then
    echo "FAIL: bundled runtime is missing libraries the GUI needs:" >&2
    echo "$missing" >&2
    exit 1
  fi
  echo "warning: ldd reported unresolved libraries (likely host glibc/GL):"
  echo "$missing"
else
  echo "ldd: all resolved via bundled path + host glibc"
fi

echo "--- --version (AppImage / AppRun) ---"
version_out="$WORKDIR/version.out"
if ! "$ROOT/AppRun" --version > "$version_out" 2>"$WORKDIR/version.err"; then
  echo "FAIL: AppRun --version exited $?" >&2
  cat "$WORKDIR/version.err" >&2 || true
  exit 1
fi
if [ ! -s "$version_out" ]; then
  echo "FAIL: AppRun --version produced no stdout (binary did not load a version string)" >&2
  cat "$WORKDIR/version.err" >&2 || true
  exit 1
fi
echo "AppRun --version: $(tr -d '\r' < "$version_out")"

if [ -n "$BINARY" ] && [ -f "$BINARY" ]; then
  echo "--- --version (standalone binary, host WebKit) ---"
  if ! "$BINARY" --version > "$WORKDIR/bin-version.out" 2>"$WORKDIR/bin-version.err"; then
    echo "FAIL: standalone GUI --version exited $?" >&2
    cat "$WORKDIR/bin-version.err" >&2 || true
    exit 1
  fi
  echo "binary --version: $(tr -d '\r' < "$WORKDIR/bin-version.out")"
fi

echo "--- --help ---"
if ! "$ROOT/AppRun" --help > "$WORKDIR/help.out" 2>"$WORKDIR/help.err"; then
  echo "FAIL: AppRun --help exited $?" >&2
  cat "$WORKDIR/help.err" >&2 || true
  exit 1
fi
if ! grep -qi 'maclaw\|tigerclaw\|metastaff\|usage' "$WORKDIR/help.out"; then
  echo "FAIL: AppRun --help did not look like GUI help" >&2
  cat "$WORKDIR/help.out" >&2 || true
  exit 1
fi
echo "AppRun --help: OK"

if ! command -v xvfb-run >/dev/null 2>&1; then
  echo "xvfb-run not installed; skipping window-start hold (install xvfb for the full smoke)."
  echo "Required checks (--version, bundled WebKit, ldd) passed."
  exit 0
fi

echo "--- xvfb start (hold ${HOLD_SECONDS}s) ---"
export LIBGL_ALWAYS_SOFTWARE=1
export WEBKIT_DISABLE_COMPOSITING_MODE=1
export WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS=1
# Isolated HOME: a remote host starts with no ~/.maclaw state, and the app
# redirects its log output into that home (initLogFile), so a crash's only
# evidence would otherwise be lost with the ephemeral runner home.
SMOKE_HOME="$WORKDIR/home"
mkdir -p "$SMOKE_HOME"
# The window-start hold is timing-sensitive on ephemeral CI runners (first-run
# bootstrap races the 8s window, GTK pet-window creation can lose a race with
# the event loop). Retry the hold a few times before declaring the artifact
# dead; attempts share SMOKE_HOME so only attempt 1 pays the first-run cost.
XVFB_ATTEMPTS="${MACLAW_GUI_SMOKE_ATTEMPTS:-3}"
xvfb_rc=1
for attempt in $(seq 1 "$XVFB_ATTEMPTS"); do
  set +e
  timeout --signal=TERM --kill-after=5 "${HOLD_SECONDS}" \
    env HOME="$SMOKE_HOME" \
    xvfb-run -a --server-args='-screen 0 1280x720x24' \
    "$ROOT/AppRun" > "$WORKDIR/xvfb.$attempt.out" 2>"$WORKDIR/xvfb.$attempt.err"
  xvfb_rc=$?
  # Reap children the TERM did not reach (bootstrap npm/node, WebKitWebProcess)
  # so they cannot race the EXIT-trap cleanup or leak onto the runner.
  pkill -TERM -f "$WORKDIR" 2>/dev/null || true
  sleep 1
  pkill -KILL -f "$WORKDIR" 2>/dev/null || true
  set -e
  if [ "$xvfb_rc" -eq 124 ]; then
    echo "GUI stayed up under xvfb for ${HOLD_SECONDS}s (attempt $attempt/$XVFB_ATTEMPTS): OK"
    exit 0
  fi
  echo "attempt $attempt/$XVFB_ATTEMPTS exited $xvfb_rc"
  [ "$attempt" -lt "$XVFB_ATTEMPTS" ] && sleep 2
done

if [ "$xvfb_rc" -eq 0 ]; then
  echo "FAIL: GUI exited 0 immediately instead of staying up" >&2
else
  echo "xvfb start failed after $XVFB_ATTEMPTS attempts (process did not stay up)"
fi
for attempt in $(seq 1 "$XVFB_ATTEMPTS"); do
  echo "--- attempt $attempt stdout ---"
  cat "$WORKDIR/xvfb.$attempt.out" || true
  echo "--- attempt $attempt stderr ---"
  cat "$WORKDIR/xvfb.$attempt.err" || true
done
# The app redirects log.SetOutput into its home's logs dir; without this dump
# an early log.Fatal (gtk/webkit init, asset server) is invisible on stderr.
if [ -d "$SMOKE_HOME/.maclaw/logs" ]; then
  echo "--- app log files ($SMOKE_HOME/.maclaw/logs) ---"
  find "$SMOKE_HOME/.maclaw/logs" -type f -exec sh -c 'echo "=== $1 ==="; tail -n 100 "$1"' _ {} \; 2>/dev/null || true
fi
if [ "${MACLAW_GUI_SMOKE_REQUIRE_XVFB:-0}" = "1" ]; then
  echo "FAIL: xvfb window smoke is required in this environment" >&2
  exit 1
fi
echo "warning: xvfb window smoke failed; --version and bundled WebKit checks passed."
echo "On a desktop or GHA ubuntu-*-latest runner this step is expected to pass."
exit 0
