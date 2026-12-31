#!/usr/bin/env bash
# Package a Wails/CGO Linux GUI into an AppImage that can run on a remote host.
#
# The GitHub runner's WebKit is dynamically linked. A bare AppDir that only
# ships the binary will fail on a typical Ubuntu 24.04 VPS that does not have
# libwebkit2gtk installed, and the old AppRun *exited* on that check.
# This script copies WebKitGTK/GTK (and the matching WebKit helper processes +
# injected bundle) into the AppImage, relocates the helper path compiled into
# libwebkit*gtk so the helpers resolve inside the AppImage on non-Ubuntu hosts,
# and points AppRun at them.
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: package_appimage.sh --binary PATH --app-name NAME [options]

Required:
  --binary PATH           CGO GUI binary (e.g. build/bin/MaClaw_amd64_linux)
  --app-name NAME         File-name brand (MaClaw | TigerClaw | MetaStaff)

Optional:
  --display-name TEXT     Desktop Name= (defaults to --app-name)
  --icon PATH             PNG icon
  --arch ARCH             x86_64 | aarch64 (auto)
  --ubuntu-ver VER        24.04 | 26.04
  --ubuntu-label LABEL    u2404 | u2604
  --webkit-api VER        6.0 | 4.1 | 4.0 (auto from linked binary)
  --webkit-soname NAME    libwebkitgtk-6.0.so.4
  --webkit-pkg DEB        libwebkitgtk-6.0-4
  --extra-binary SRC=NAME Extra executable copied into usr/bin (repeatable)
  --output PATH           AppImage output path
  --appdir PATH           AppDir working directory
EOF
}

BINARY=""
APP_NAME=""
DISPLAY_NAME=""
ICON=""
ARCH=""
UBUNTU_VER=""
UBUNTU_LABEL=""
WEBKIT_API=""
WEBKIT_SONAME=""
WEBKIT_PKG=""
OUTPUT=""
APP_DIR=""
EXTRA_BINARIES=()

while [ $# -gt 0 ]; do
  case "$1" in
    --binary) BINARY="${2:-}"; shift 2 ;;
    --app-name) APP_NAME="${2:-}"; shift 2 ;;
    --display-name) DISPLAY_NAME="${2:-}"; shift 2 ;;
    --icon) ICON="${2:-}"; shift 2 ;;
    --arch) ARCH="${2:-}"; shift 2 ;;
    --ubuntu-ver) UBUNTU_VER="${2:-}"; shift 2 ;;
    --ubuntu-label) UBUNTU_LABEL="${2:-}"; shift 2 ;;
    --webkit-api) WEBKIT_API="${2:-}"; shift 2 ;;
    --webkit-soname) WEBKIT_SONAME="${2:-}"; shift 2 ;;
    --webkit-pkg) WEBKIT_PKG="${2:-}"; shift 2 ;;
    --extra-binary) EXTRA_BINARIES+=("${2:-}"); shift 2 ;;
    --output) OUTPUT="${2:-}"; shift 2 ;;
    --appdir) APP_DIR="${2:-}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown argument: $1" >&2; usage >&2; exit 2 ;;
  esac
done

if [ -z "$BINARY" ] || [ -z "$APP_NAME" ]; then
  usage >&2
  exit 2
fi
if [ ! -f "$BINARY" ]; then
  echo "binary not found: $BINARY" >&2
  exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
DISPLAY_NAME="${DISPLAY_NAME:-$APP_NAME}"
ICON="${ICON:-$REPO_ROOT/build/appicon.png}"
OUT_LOWER="$(echo "$APP_NAME" | tr '[:upper:]' '[:lower:]')"

if [ -z "$ARCH" ]; then
  case "$(uname -m)" in
    x86_64|amd64) ARCH=x86_64 ;;
    aarch64|arm64) ARCH=aarch64 ;;
    *) echo "unsupported uname -m: $(uname -m)" >&2; exit 1 ;;
  esac
fi
if [ "$ARCH" = "amd64" ]; then ARCH=x86_64; fi
if [ "$ARCH" = "arm64" ]; then ARCH=aarch64; fi

MULTIARCH="x86_64-linux-gnu"
if [ "$ARCH" = "aarch64" ]; then
  MULTIARCH="aarch64-linux-gnu"
fi

# The linked WebKit soname is the source of truth: a wails3 Linux build uses
# GTK4 + WebKitGTK 6.0 (libwebkitgtk-6.0.so.4) unless the legacy `gtk3` tag
# selects GTK3 + WebKit2GTK 4.1. Soname, helper-process directory and
# injected-bundle name all have to match that choice.
WEBKIT_FLAVOR=""
WEBKIT_INJECTED=""
detect_webkit_flavor() {
  local needed
  needed="$(ldd "$BINARY" 2>/dev/null || true)"
  case "$needed" in
    *libwebkitgtk-6.0.so*)
      echo "6.0|webkitgtk-6.0|libwebkitgtk-6.0.so.4|libwebkitgtk-6.0-4|libwebkitgtkinjectedbundle.so" ;;
    *libwebkit2gtk-4.1.so*)
      echo "4.1|webkit2gtk-4.1|libwebkit2gtk-4.1.so.0|libwebkit2gtk-4.1-0|libwebkit2gtkinjectedbundle.so" ;;
    *libwebkit2gtk-4.0.so*)
      echo "4.0|webkit2gtk-4.0|libwebkit2gtk-4.0.so.37|libwebkit2gtk-4.0-37|libwebkit2gtkinjectedbundle.so" ;;
  esac
}

detected_webkit="$(detect_webkit_flavor)"
if [ -n "$detected_webkit" ]; then
  IFS='|' read -r d_api WEBKIT_FLAVOR d_soname d_pkg WEBKIT_INJECTED <<< "$detected_webkit"
  if [ -n "$WEBKIT_API" ] && [ "$WEBKIT_API" != "$d_api" ]; then
    echo "warning: --webkit-api $WEBKIT_API does not match the binary ($d_api); using $d_api" >&2
  fi
  if [ -n "$WEBKIT_SONAME" ] && [ "$WEBKIT_SONAME" != "$d_soname" ]; then
    echo "warning: --webkit-soname $WEBKIT_SONAME does not match the binary ($d_soname); using $d_soname" >&2
  fi
  WEBKIT_API="$d_api"
  WEBKIT_SONAME="$d_soname"
  WEBKIT_PKG="$d_pkg"
else
  WEBKIT_API="${WEBKIT_API:-6.0}"
  case "$WEBKIT_API" in
    6.0)
      WEBKIT_FLAVOR="webkitgtk-6.0"
      WEBKIT_SONAME="${WEBKIT_SONAME:-libwebkitgtk-6.0.so.4}"
      WEBKIT_PKG="${WEBKIT_PKG:-libwebkitgtk-6.0-4}"
      WEBKIT_INJECTED="libwebkitgtkinjectedbundle.so"
      ;;
    4.1)
      WEBKIT_FLAVOR="webkit2gtk-4.1"
      WEBKIT_SONAME="${WEBKIT_SONAME:-libwebkit2gtk-4.1.so.0}"
      WEBKIT_PKG="${WEBKIT_PKG:-libwebkit2gtk-4.1-0}"
      WEBKIT_INJECTED="libwebkit2gtkinjectedbundle.so"
      ;;
    4.0)
      WEBKIT_FLAVOR="webkit2gtk-4.0"
      WEBKIT_SONAME="${WEBKIT_SONAME:-libwebkit2gtk-4.0.so.37}"
      WEBKIT_PKG="${WEBKIT_PKG:-libwebkit2gtk-4.0-37}"
      WEBKIT_INJECTED="libwebkit2gtkinjectedbundle.so"
      ;;
    *)
      echo "unsupported --webkit-api: $WEBKIT_API (expected 6.0, 4.1 or 4.0)" >&2
      exit 2
      ;;
  esac
fi
if [ -z "$UBUNTU_VER" ]; then
  if [ -f /etc/os-release ]; then
    ver=$(grep -E '^VERSION_ID=' /etc/os-release 2>/dev/null | cut -d= -f2 | tr -d '"' | tr -d "'" | cut -d. -f1,2)
    if [ -n "$ver" ]; then
      UBUNTU_VER="$ver"
    fi
  fi
  UBUNTU_VER="${UBUNTU_VER:-24.04}"
fi
if [ -z "$UBUNTU_LABEL" ]; then
  UBUNTU_LABEL="u${UBUNTU_VER/./}"
fi
if [ -z "$APP_DIR" ]; then
  APP_DIR="$REPO_ROOT/build/linux/AppDir_${ARCH}"
fi
if [ -z "$OUTPUT" ]; then
  mkdir -p "$REPO_ROOT/dist"
  OUTPUT="$REPO_ROOT/dist/${APP_NAME}-${ARCH}-${UBUNTU_LABEL}.AppImage"
fi

echo "Packaging $APP_NAME AppImage"
echo "  binary:        $BINARY"
echo "  arch:          $ARCH ($MULTIARCH)"
echo "  webkit:        $WEBKIT_API ($WEBKIT_SONAME, $WEBKIT_FLAVOR)"
echo "  ubuntu label:  $UBUNTU_LABEL"
echo "  appdir:        $APP_DIR"
echo "  output:        $OUTPUT"

rm -rf "$APP_DIR"
mkdir -p \
  "$APP_DIR/usr/bin" \
  "$APP_DIR/usr/lib/$MULTIARCH" \
  "$APP_DIR/usr/share/applications" \
  "$APP_DIR/usr/share/icons/hicolor/512x512/apps" \
  "$APP_DIR/usr/share/maclaw" \
  "$APP_DIR/usr/share/glib-2.0/schemas"

cp "$BINARY" "$APP_DIR/usr/bin/$OUT_LOWER"
chmod +x "$APP_DIR/usr/bin/$OUT_LOWER"

# Helpers bundled next to the GUI binary (e.g. gemini-desktop-acp). The GUI
# resolves them via os.Executable()'s directory, which inside the AppImage is
# usr/bin, so they must land there under their runtime file name.
for spec in "${EXTRA_BINARIES[@]}"; do
  src="${spec%%=*}"
  name="${spec#*=}"
  if [ -z "$src" ]; then
    echo "error: invalid --extra-binary value: $spec" >&2
    exit 2
  fi
  if [ "$name" = "$spec" ]; then
    name="$(basename "$src")"
  fi
  if [ -z "$name" ] || [ "$name" != "$(basename "$name")" ]; then
    echo "error: invalid --extra-binary destination name: $name" >&2
    exit 2
  fi
  if [ ! -f "$src" ]; then
    echo "error: extra binary not found: $src" >&2
    exit 1
  fi
  cp "$src" "$APP_DIR/usr/bin/$name"
  chmod +x "$APP_DIR/usr/bin/$name"
  echo "  bundled extra binary: $src -> usr/bin/$name"
done

if [ -f "$ICON" ]; then
  cp "$ICON" "$APP_DIR/${OUT_LOWER}.png"
  cp "$ICON" "$APP_DIR/.DirIcon"
  cp "$ICON" "$APP_DIR/usr/share/icons/hicolor/512x512/apps/${OUT_LOWER}.png"
else
  echo "warning: icon not found at $ICON" >&2
fi

cat > "$APP_DIR/${OUT_LOWER}.desktop" <<EOF
[Desktop Entry]
Name=${DISPLAY_NAME}
Exec=${OUT_LOWER}
Icon=${OUT_LOWER}
Type=Application
Categories=Development;
MimeType=x-scheme-handler/maclaw;
Terminal=false
X-AppImage-Arch=${ARCH}
X-AppImage-Ubuntu=${UBUNTU_LABEL}
X-AppImage-WebKit=${WEBKIT_API}
EOF
cp "$APP_DIR/${OUT_LOWER}.desktop" "$APP_DIR/usr/share/applications/${OUT_LOWER}.desktop"

should_skip_lib() {
  local base
  base="$(basename "$1")"
  case "$base" in
    linux-vdso.so*|ld-linux*.so*|ld-linux-*) return 0 ;;
    libc.so.*|libm.so.*|libpthread.so.*|libdl.so.*|librt.so.*|libutil.so.*) return 0 ;;
    libc_malloc_debug.so.*|libanl.so.*|libnsl.so.*|libresolv.so.*|libcidn.so.*) return 0 ;;
    libcrypt.so.*) return 0 ;;
    libGL.so.*|libOpenGL.so.*|libGLdispatch.so.*|libGLX.so.*|libEGL.so.*) return 0 ;;
    libGLX_*.so.*|libEGL_*.so.*|libGLESv2.so.*) return 0 ;;
    libdrm.so.*|libdrm_*.so.*|libgbm.so.*) return 0 ;;
    libnvidia*|libcuda.so*|libwayland-egl.so.*) return 0 ;;
  esac
  return 1
}

copy_lib() {
  local src="$1"
  local dest_dir="$2"
  [ -e "$src" ] || return 0
  mkdir -p "$dest_dir"
  local base real realbase
  base="$(basename "$src")"
  if [ -L "$src" ]; then
    real="$(readlink -f "$src" || true)"
    if [ -n "$real" ] && [ -f "$real" ]; then
      realbase="$(basename "$real")"
      if [ ! -e "$dest_dir/$realbase" ]; then
        cp -L "$real" "$dest_dir/$realbase"
      fi
      if [ ! -e "$dest_dir/$base" ]; then
        ln -s "$realbase" "$dest_dir/$base"
      fi
      return 0
    fi
  fi
  if [ ! -e "$dest_dir/$base" ]; then
    cp -L "$src" "$dest_dir/$base"
  fi
}

collect_needed() {
  local file="$1"
  ldd "$file" 2>/dev/null | awk '
    $1 ~ /^\// { print $1 }
    $2 == "=>" && $3 ~ /^\// { print $3 }
  '
}

declare -A SEEN_FILES=()
QUEUE=("$APP_DIR/usr/bin/$OUT_LOWER")

# WebKit helper processes + injected bundle (dlopened, not in the GUI NEEDED).
# Ubuntu/Debian install WebKitGTK 6.0 under /usr/lib/<triplet>/webkitgtk-6.0
# (GTK3 builds: webkit2gtk-4.1); some distros use /usr/libexec/<flavor>. They
# MUST match the linked WebKit soname — mixing 6.0 libs with 4.1 helpers
# crashes at startup with "Unable to spawn a new child process".
WEBKIT_HELPER_SRC=""
for candidate in \
  "/usr/lib/${MULTIARCH}/${WEBKIT_FLAVOR}" \
  "/usr/lib/${WEBKIT_FLAVOR}" \
  "/usr/libexec/${WEBKIT_FLAVOR}"
do
  if [ -x "$candidate/WebKitWebProcess" ]; then
    WEBKIT_HELPER_SRC="$candidate"
    break
  fi
done
if [ -z "$WEBKIT_HELPER_SRC" ]; then
  WEBKIT_HELPER_SRC="$(find /usr/lib /usr/libexec -type d -name "$WEBKIT_FLAVOR" 2>/dev/null | while read -r d; do [ -x "$d/WebKitWebProcess" ] && { echo "$d"; break; }; done | head -n 1 || true)"
fi
if [ -z "$WEBKIT_HELPER_SRC" ]; then
  echo "error: cannot find $WEBKIT_FLAVOR helper processes (WebKitWebProcess) for $WEBKIT_SONAME on the builder" >&2
  echo "       install the matching runtime package (Ubuntu/Debian: $WEBKIT_PKG) and repackage" >&2
  exit 1
fi
WEBKIT_HELPER_SRC="$(cd "$WEBKIT_HELPER_SRC" && pwd -P)"
dest_helper="$APP_DIR/usr/lib/${WEBKIT_FLAVOR}"
mkdir -p "$dest_helper"
cp -a "$WEBKIT_HELPER_SRC/." "$dest_helper/"
echo "  bundled WebKit helpers from $WEBKIT_HELPER_SRC -> usr/lib/${WEBKIT_FLAVOR}"
if [ ! -x "$dest_helper/WebKitNetworkProcess" ]; then
  echo "error: $WEBKIT_HELPER_SRC has no WebKitNetworkProcess; the packaged WebKit cannot spawn its network helper" >&2
  exit 1
fi
if ! find "$dest_helper" -name "$WEBKIT_INJECTED" -print -quit | grep -q .; then
  echo "error: $WEBKIT_HELPER_SRC has no injected bundle ($WEBKIT_INJECTED); WebKit cannot initialise its web process" >&2
  exit 1
fi
while IFS= read -r -d '' helper; do
  QUEUE+=("$helper")
done < <(find "$dest_helper" -type f \( -executable -o -name '*.so' -o -name '*.so.*' \) -print0 2>/dev/null)

idx=0
while [ "$idx" -lt "${#QUEUE[@]}" ]; do
  current="${QUEUE[$idx]}"
  idx=$((idx + 1))
  [ -f "$current" ] || continue
  [ -z "${SEEN_FILES[$current]:-}" ] || continue
  SEEN_FILES[$current]=1
  while IFS= read -r lib; do
    [ -n "$lib" ] || continue
    if should_skip_lib "$lib"; then
      continue
    fi
    if [ -z "${SEEN_FILES[$lib]:-}" ]; then
      QUEUE+=("$lib")
    fi
    copy_lib "$lib" "$APP_DIR/usr/lib"
    copy_lib "$lib" "$APP_DIR/usr/lib/$MULTIARCH"
  done < <(collect_needed "$current")
done

if [ ! -e "$APP_DIR/usr/lib/$WEBKIT_SONAME" ] && [ ! -e "$APP_DIR/usr/lib/$MULTIARCH/$WEBKIT_SONAME" ]; then
  echo "error: failed to bundle $WEBKIT_SONAME — is $WEBKIT_PKG installed on the builder?" >&2
  ldd "$BINARY" >&2 || true
  exit 1
fi

# WebKitGTK release builds look for helper processes in a directory compiled
# into libwebkit*gtk-*.so and ignore WEBKIT_EXEC_PATH. The builder's path
# (e.g. /usr/lib/x86_64-linux-gnu/webkitgtk-6.0) does not exist on Arch/Fedora,
# which fails with "Unable to spawn a new child process". Point the bundled
# library at "././<flavor>/" (same byte length, NUL-padded) and let AppRun
# chdir to usr/lib, where the helpers were copied above. The injected bundle
# path stays absolute; AppRun exports WEBKIT_INJECTED_BUNDLE_PATH for it.
if ! command -v python3 >/dev/null 2>&1; then
  echo "error: python3 is required to relocate the WebKit helper path" >&2
  exit 1
fi
python3 - "$APP_DIR/usr/lib" "$WEBKIT_FLAVOR" "$WEBKIT_HELPER_SRC" <<'PY'
import os
import sys

lib_root, flavor, *fallback_dirs = sys.argv[1:]
flavor_b = flavor.encode()
marker = b"/" + flavor_b + b"\x00"
rel = b"././" + flavor_b + b"/"

targets = []
seen = set()
for dirpath, _dirs, names in os.walk(lib_root):
    for name in names:
        if not (name.startswith("libwebkit") and "gtk" in name and ".so" in name):
            continue
        path = os.path.join(dirpath, name)
        if not os.path.isfile(path):
            continue
        real = os.path.realpath(path)
        if real in seen:
            continue
        seen.add(real)
        targets.append(real)

if not targets:
    sys.exit("error: no bundled libwebkit*gtk library under " + lib_root)

changed = 0
for path in targets:
    with open(path, "rb") as fh:
        data = fh.read()
    found = set()
    pos = 0
    while True:
        idx = data.find(marker, pos)
        if idx < 0:
            break
        start = data.rfind(b"\x00", 0, idx + 1) + 1
        candidate = data[start:idx + len(marker) - 1]
        # Require a real multi-component absolute path; this rejects stray
        # occurrences like "\0/webkitgtk-6.0\0" in unrelated rodata.
        if (candidate.startswith(b"/") and candidate.count(b"/") >= 2
                and all(32 <= b < 127 for b in candidate)):
            found.add(candidate)
        pos = idx + 1
    for candidate in fallback_dirs:
        raw = candidate.rstrip("/").encode()
        if data.count(raw + b"\x00"):
            found.add(raw)
    if not found:
        continue
    patched = data
    for original in sorted(found, key=len, reverse=True):
        old = original + b"\x00"
        if len(rel) >= len(old):
            sys.exit("error: WebKit helper path %r is too short to relocate in place" % original.decode("utf-8", "replace"))
        new = rel + b"\x00" * (len(old) - len(rel))
        if old in patched:
            patched = patched.replace(old, new)
            changed += 1
    if patched != data:
        st = os.stat(path)
        with open(path, "wb") as fh:
            fh.write(patched)
        os.chmod(path, st.st_mode & 0o777)
        print("  relocated WebKit helper path in %s" % os.path.relpath(path, lib_root))

if changed == 0:
    sys.exit("error: no bundled WebKit library referenced the %s helper directory" % flavor)
PY

# gdk-pixbuf loaders so GTK can decode the desktop icon / any PNG chrome.
PIXBUF_LOADERS=""
for candidate in \
  "/usr/lib/${MULTIARCH}/gdk-pixbuf-2.0" \
  "/usr/lib/gdk-pixbuf-2.0"
do
  if [ -d "$candidate" ]; then
    PIXBUF_LOADERS="$candidate"
    break
  fi
done
if [ -n "$PIXBUF_LOADERS" ]; then
  dest_pix="$APP_DIR/usr/lib/${MULTIARCH}/gdk-pixbuf-2.0"
  mkdir -p "$dest_pix"
  cp -a "$PIXBUF_LOADERS/." "$dest_pix/"
  loader_dir="$(find "$dest_pix" -type d -name loaders | head -n 1 || true)"
  if [ -n "$loader_dir" ] && command -v gdk-pixbuf-query-loaders >/dev/null 2>&1; then
    host_loader_dir="$(find "$PIXBUF_LOADERS" -type d -name loaders | head -n 1 || true)"
    if [ -n "$host_loader_dir" ]; then
      gdk-pixbuf-query-loaders "$host_loader_dir"/* > "$APP_DIR/usr/share/maclaw/gdk-pixbuf-loaders.cache.in" || true
      if [ -s "$APP_DIR/usr/share/maclaw/gdk-pixbuf-loaders.cache.in" ]; then
        sed -i "s|$host_loader_dir|@APPDIR@/usr/lib/${MULTIARCH}/gdk-pixbuf-2.0/$(basename "$(dirname "$host_loader_dir")")/loaders|g" \
          "$APP_DIR/usr/share/maclaw/gdk-pixbuf-loaders.cache.in"
      fi
    fi
    while IFS= read -r -d '' loader; do
      QUEUE+=("$loader")
    done < <(find "$loader_dir" -type f \( -name '*.so' -o -name '*.so.*' \) -print0 2>/dev/null)
    # Second pass for loader deps.
    for loader in "$loader_dir"/*.so; do
      [ -f "$loader" ] || continue
      while IFS= read -r lib; do
        [ -n "$lib" ] || continue
        should_skip_lib "$lib" && continue
        copy_lib "$lib" "$APP_DIR/usr/lib"
        copy_lib "$lib" "$APP_DIR/usr/lib/$MULTIARCH"
      done < <(collect_needed "$loader")
    done
  fi
fi

if [ -d /usr/share/glib-2.0/schemas ]; then
  cp -a /usr/share/glib-2.0/schemas/*.xml "$APP_DIR/usr/share/glib-2.0/schemas/" 2>/dev/null || true
  if command -v glib-compile-schemas >/dev/null 2>&1; then
    glib-compile-schemas "$APP_DIR/usr/share/glib-2.0/schemas" 2>/dev/null || true
  fi
fi

if command -v patchelf >/dev/null 2>&1; then
  rpath_gui="\$ORIGIN/../lib:\$ORIGIN/../lib/${MULTIARCH}"
  patchelf --force-rpath --set-rpath "$rpath_gui" "$APP_DIR/usr/bin/$OUT_LOWER" || true
  if [ -n "${dest_helper:-}" ]; then
    while IFS= read -r -d '' helper; do
      patchelf --force-rpath --set-rpath "\$ORIGIN:\$ORIGIN/..:\$ORIGIN/../.." "$helper" || true
    done < <(find "$dest_helper" -type f -executable -print0 2>/dev/null)
  fi
else
  echo "  patchelf not found; AppRun LD_LIBRARY_PATH will locate bundled libs"
fi

APPRUN_SRC="$SCRIPT_DIR/AppRun.sh"
if [ ! -f "$APPRUN_SRC" ]; then
  echo "missing $APPRUN_SRC" >&2
  exit 1
fi
sed \
  -e "s|__BIN_NAME__|${OUT_LOWER}|g" \
  -e "s|__WEBKIT_API__|${WEBKIT_API}|g" \
  -e "s|__WEBKIT_FLAVOR__|${WEBKIT_FLAVOR}|g" \
  -e "s|__WEBKIT_SONAME__|${WEBKIT_SONAME}|g" \
  -e "s|__WEBKIT_PKG__|${WEBKIT_PKG}|g" \
  -e "s|__UBUNTU_VER__|${UBUNTU_VER}|g" \
  "$APPRUN_SRC" > "$APP_DIR/AppRun"
chmod +x "$APP_DIR/AppRun"

# Record what was bundled so smoke tests / humans can inspect the artifact.
{
  echo "app=${APP_NAME}"
  echo "arch=${ARCH}"
  echo "ubuntu_label=${UBUNTU_LABEL}"
  echo "webkit_api=${WEBKIT_API}"
  echo "webkit_flavor=${WEBKIT_FLAVOR}"
  echo "webkit_soname=${WEBKIT_SONAME}"
  echo "webkit_helper_dir=usr/lib/${WEBKIT_FLAVOR}"
  echo "webkit_helpers=relocated"
  echo "bundled_webkit=yes"
} > "$APP_DIR/usr/share/maclaw/runtime.txt"
if [ -e "$APP_DIR/usr/lib/$WEBKIT_SONAME" ] || [ -e "$APP_DIR/usr/lib/$MULTIARCH/$WEBKIT_SONAME" ]; then
  echo "webkit_lib=present" >> "$APP_DIR/usr/share/maclaw/runtime.txt"
fi
if [ -x "${dest_helper:-/nonexistent}/WebKitWebProcess" ]; then
  echo "webkit_webprocess=present" >> "$APP_DIR/usr/share/maclaw/runtime.txt"
fi
if [ -x "${dest_helper:-/nonexistent}/WebKitNetworkProcess" ]; then
  echo "webkit_networkprocess=present" >> "$APP_DIR/usr/share/maclaw/runtime.txt"
fi
if [ -x "${dest_helper:-/nonexistent}/WebKitGPUProcess" ]; then
  echo "webkit_gpuprocess=present" >> "$APP_DIR/usr/share/maclaw/runtime.txt"
fi
if [ -n "${dest_helper:-}" ] && find "$dest_helper" -name "$WEBKIT_INJECTED" -print -quit | grep -q .; then
  echo "webkit_injected_bundle=present" >> "$APP_DIR/usr/share/maclaw/runtime.txt"
fi

mkdir -p "$(dirname "$OUTPUT")"

download_appimagetool() {
  local url dest
  dest="${1:-}"
  url="https://github.com/AppImage/appimagetool/releases/download/continuous/appimagetool-${ARCH}.AppImage"
  echo "  downloading appimagetool from $url"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL -o "$dest" "$url"
  else
    wget -q -O "$dest" "$url"
  fi
  chmod +x "$dest"
}

if ! command -v appimagetool >/dev/null 2>&1; then
  TOOL="$REPO_ROOT/appimagetool"
  if [ ! -x "$TOOL" ]; then
    download_appimagetool "$TOOL"
  fi
  APPIMAGETOOL="$TOOL"
else
  APPIMAGETOOL="$(command -v appimagetool)"
fi

export APPIMAGE_EXTRACT_AND_RUN=1
ARCH="$ARCH" "$APPIMAGETOOL" --appimage-extract-and-run --no-appstream \
  "$APP_DIR" "$OUTPUT"

chmod +x "$OUTPUT"
echo "Created $OUTPUT ($(wc -c < "$OUTPUT") bytes)"
