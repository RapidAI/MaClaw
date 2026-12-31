#!/bin/sh
# Install the desktopd binary on the Docker host and restart it.
# Called by deploy_desktopd.cmd. Does not print DESKTOPD_TOKEN.
set -eu

: "${REMOTE_TMP_DIR:=/tmp/maclaw_desktopd_deploy}"
: "${DESKTOPD_DEPLOY_DIR:=/data/soft/maclaw_desktopd}"
BIND_ADDR_GIVEN="${DESKTOPD_BIND_ADDR+x}"
: "${DESKTOPD_BIND_ADDR:=127.0.0.1:18081}"
: "${DESKTOPD_PORT:=18081}"
: "${DESKTOPD_ADVERTISE_HOST:=}"
# 1 marks a desktop installed from the MaClaw GUI. It lives on the user's
# network and has no public name; Hub reaches it through the node's link.
INTRANET_GIVEN="${DESKTOPD_INTRANET+x}"
: "${DESKTOPD_INTRANET:=0}"
# Accept the same truthy values as desktopd.IntranetEnv, then stick to 1/0.
case "$(printf '%s' "$DESKTOPD_INTRANET" | tr '[:upper:]' '[:lower:]')" in
  1|true|yes|on) DESKTOPD_INTRANET=1 ;;
  *) DESKTOPD_INTRANET=0 ;;
esac
# An existing install keeps its flag when the caller didn't pass one this
# run: otherwise a rerun could demote an intranet desktop to public, which
# also forces its LAN bind back to loopback below.
if [ -z "$INTRANET_GIVEN" ] && grep -qiE '^DESKTOPD_INTRANET=(1|true|yes|on)[[:space:]]*$' "$DESKTOPD_DEPLOY_DIR/.env" 2>/dev/null; then
  DESKTOPD_INTRANET=1
fi
# The intranet default listens on every interface so the GUI can dial the
# port directly; a public install keeps its loopback default.
if [ "$DESKTOPD_INTRANET" = "1" ] && [ -z "$BIND_ADDR_GIVEN" ]; then
  DESKTOPD_BIND_ADDR=":18081"
fi
: "${DESKTOPD_IMAGE:=maclaw-gui:2}"
# Build inputs for maclaw-gui:2 (desktopd/image/Dockerfile.v2). Empty means
# auto: Tencent Cloud mirrors when the Tencent metadata service answers (no
# Docker Hub there), Docker Hub and deb.debian.org otherwise. APT_MIRROR=none
# forces Debian's own apt sources.
: "${DESKTOPD_BASE_IMAGE:=}"
: "${DESKTOPD_APT_MIRROR:=}"
# 1 skips the image build and requires DESKTOPD_IMAGE to exist already.
: "${DESKTOPD_SKIP_IMAGE_BUILD:=0}"
# Outbound forward proxy SERVED BY THIS desktopd (overseas host). DESKTOPD_PROXY=1
# enables it on DESKTOPD_PROXY_ADDR (default :18082); the proxy key defaults to
# DESKTOPD_TOKEN when DESKTOPD_PROXY_TOKEN is empty.
: "${DESKTOPD_PROXY:=}"
: "${DESKTOPD_PROXY_ADDR:=}"
: "${DESKTOPD_PROXY_TOKEN:=}"
# TLS wrap for the proxy listener: a public certificate/key pair. Consumers
# then reach the proxy with an https:// proxy URL (their CONNECT and key
# cross the internet inside TLS).
: "${DESKTOPD_PROXY_TLS_CERT:=}"
: "${DESKTOPD_PROXY_TLS_KEY:=}"
# Consumer side (mainland host): egress through another desktopd's forward
# proxy. DESKTOPD_UPSTREAM_PROXY is the proxy URL, e.g.
#   http://docker:<key>@<overseas-host>:18082
# With it set, the image build receives HTTP(S)_PROXY/NO_PROXY build args and
# the desktopd process chains its own bridge listener to it.
# DESKTOPD_UPSTREAM_PROXY_APPLY=1 additionally writes the dockerd systemd
# drop-in and restarts docker: running desktops come back through their
# restart policy, but open sessions are cut, so deploy at a quiet time.
# DESKTOPD_DESKTOP_PROXY_URL is the proxy URL desktop containers receive
# (http://<bridge-gateway>:<port>, e.g. http://172.17.0.1:18083); the
# unauthenticated bridge listener binds that host:port on this machine.
: "${DESKTOPD_UPSTREAM_PROXY:=}"
: "${DESKTOPD_UPSTREAM_PROXY_APPLY:=0}"
: "${DESKTOPD_UPSTREAM_PROXY_NO_PROXY:=}"
: "${DESKTOPD_DESKTOP_PROXY_URL:=}"

# Where the deploy gets maclaw-gui:2 from:
#   build (default)  docker build Dockerfile.v2 on this host (production: Tencent mirrors)
#   pull             docker pull DESKTOPD_IMAGE_SOURCE, check it, tag it DESKTOPD_IMAGE
#   auto             pull with DESKTOPD_IMAGE_PULL_TIMEOUT, build when that fails
# Either way the image is checked before it is tagged, and a failure leaves
# the existing image alone.
: "${DESKTOPD_IMAGE_FROM:=build}"
# Remember whether the caller chose these, so only explicit values reach .env
# (desktopd itself defaults to ghcr.io/rapidai/maclaw-gui:2 for a missing image).
IMAGE_SOURCE_GIVEN="${DESKTOPD_IMAGE_SOURCE+x}"
REDROID_SOURCE_GIVEN="${DESKTOPD_REDROID_IMAGE_SOURCE+x}"
PULL_TIMEOUT_GIVEN="${DESKTOPD_IMAGE_PULL_TIMEOUT+x}"
: "${DESKTOPD_IMAGE_SOURCE:=ghcr.io/rapidai/maclaw-gui:2}"
# Android/redroid is inventoried beside the Linux image. Empty uses the
# public 64-bit Android 12 tag and stores it as maclaw-redroid:12. "off"
# skips it. A present local image is not replaced, the same rule as
# maclaw-gui:2. Replacing a different local id keeps one generation as
# maclaw-redroid:12-prev and also pins maclaw-redroid:12-<id12>.
: "${DESKTOPD_REDROID_IMAGE:=maclaw-redroid:12}"
: "${DESKTOPD_REDROID_IMAGE_PREV:=maclaw-redroid:12-prev}"
: "${DESKTOPD_REDROID_IMAGE_SOURCE:=redroid/redroid:12.0.0_64only-latest}"
# coreutils timeout syntax: 30m, 1800s, 1h.
: "${DESKTOPD_IMAGE_PULL_TIMEOUT:=30m}"

rand_secret() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -base64 48 | tr -d '\n'
  else
    dd if=/dev/urandom bs=48 count=1 2>/dev/null | base64 | tr -d '\n'
  fi
}

# rand_hex is URL-safe by construction. The proxy key ends up embedded in
# proxy URLs on consumer hosts, and the base64 DESKTOPD_TOKEN fallback can
# carry "/" which cuts userinfo parsing there.
rand_hex() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex 24
  else
    dd if=/dev/urandom bs=24 count=1 2>/dev/null | od -An -tx1 | tr -d ' \n'
  fi
}

case "$DESKTOPD_IMAGE_FROM" in
  build|pull|auto) ;;
  *) echo "[remote] DESKTOPD_IMAGE_FROM must be build, pull, or auto (got $DESKTOPD_IMAGE_FROM). Set DESKTOPD_IMAGE_FROM=auto and rerun." >&2; exit 1 ;;
esac

if [ "$DESKTOPD_INTRANET" = "1" ]; then
  DESKTOPD_ADVERTISE_HOST=""
elif [ -z "$DESKTOPD_ADVERTISE_HOST" ]; then
  echo "[remote] DESKTOPD_ADVERTISE_HOST is unset. export DESKTOPD_ADVERTISE_HOST=<this host's public address> and rerun remote_deploy.sh." >&2
  exit 1
fi

# Go's proxy-URL parser needs the scheme; a bare host:port upstream would be
# misparsed on the consumer side. Warn here, at deploy time, not in a pull.
# The value embeds the proxy key and is never printed as is.
if [ -n "$DESKTOPD_UPSTREAM_PROXY" ]; then
  case "$DESKTOPD_UPSTREAM_PROXY" in
    http://*|https://*) ;;
    *) echo "[remote] warning: DESKTOPD_UPSTREAM_PROXY should start with http:// or https://" >&2 ;;
  esac
fi

SRC="$REMOTE_TMP_DIR/src"
ARCHIVE_PATH="$REMOTE_TMP_DIR/desktopd-deploy.tar.gz"
rm -rf "$SRC"
mkdir -p "$SRC" "$DESKTOPD_DEPLOY_DIR/bin" "$DESKTOPD_DEPLOY_DIR/logs"
tar -xzf "$ARCHIVE_PATH" -C "$SRC"
cp -f "$SRC/bin/desktopd" "$DESKTOPD_DEPLOY_DIR/bin/desktopd"
# The whole image directory is kept so the image can be rebuilt by hand:
#   docker build -f $DESKTOPD_DEPLOY_DIR/image/Dockerfile.v2 ... $DESKTOPD_DEPLOY_DIR/image
# Replace it wholesale: subdirectories (theme/) and renames must land, and
# files dropped upstream must not linger as stale build-context entries.
# Stage-then-swap so a bad archive never deletes the working copy.
rm -rf "$DESKTOPD_DEPLOY_DIR/image.new"
cp -a "$SRC/image" "$DESKTOPD_DEPLOY_DIR/image.new"
rm -rf "$DESKTOPD_DEPLOY_DIR/image"
mv "$DESKTOPD_DEPLOY_DIR/image.new" "$DESKTOPD_DEPLOY_DIR/image"
chmod 755 "$DESKTOPD_DEPLOY_DIR/bin/desktopd" "$DESKTOPD_DEPLOY_DIR/image/desktop_supervisor.py"
# Shell scripts COPY'd into /usr/bin must keep their exec bit even when the
# tarball was packed on Windows, which stores no unix modes.
find "$DESKTOPD_DEPLOY_DIR/image" -name '*.sh' -exec chmod 755 {} +

if [ ! -f "$DESKTOPD_DEPLOY_DIR/.env" ]; then
  TOKEN="$(rand_secret)"
  cat > "$DESKTOPD_DEPLOY_DIR/.env" << ENVEOF
DESKTOPD_ADDR=$DESKTOPD_BIND_ADDR
DESKTOPD_TOKEN=$TOKEN
DESKTOPD_STATE_DIR=$DESKTOPD_DEPLOY_DIR/state
ENVEOF
  if [ "$DESKTOPD_INTRANET" = "1" ]; then
    echo "DESKTOPD_INTRANET=1" >> "$DESKTOPD_DEPLOY_DIR/.env"
  elif [ -n "$DESKTOPD_ADVERTISE_HOST" ]; then
    echo "DESKTOPD_ADVERTISE_HOST=$DESKTOPD_ADVERTISE_HOST" >> "$DESKTOPD_DEPLOY_DIR/.env"
  fi
  chmod 600 "$DESKTOPD_DEPLOY_DIR/.env"
  echo "[remote] Created $DESKTOPD_DEPLOY_DIR/.env with a generated token."
else
  grep -q '^DESKTOPD_ADDR=' "$DESKTOPD_DEPLOY_DIR/.env" || echo "DESKTOPD_ADDR=$DESKTOPD_BIND_ADDR" >> "$DESKTOPD_DEPLOY_DIR/.env"
  grep -q '^DESKTOPD_TOKEN=' "$DESKTOPD_DEPLOY_DIR/.env" || echo "DESKTOPD_TOKEN=$(rand_secret)" >> "$DESKTOPD_DEPLOY_DIR/.env"
  if [ "$DESKTOPD_INTRANET" != "1" ]; then
    grep -q '^DESKTOPD_ADVERTISE_HOST=' "$DESKTOPD_DEPLOY_DIR/.env" || echo "DESKTOPD_ADVERTISE_HOST=$DESKTOPD_ADVERTISE_HOST" >> "$DESKTOPD_DEPLOY_DIR/.env"
  fi
  grep -q '^DESKTOPD_STATE_DIR=' "$DESKTOPD_DEPLOY_DIR/.env" || echo "DESKTOPD_STATE_DIR=$DESKTOPD_DEPLOY_DIR/state" >> "$DESKTOPD_DEPLOY_DIR/.env"
fi
# The public name only proxies this API, so a public desktopd must not sit
# on every interface — force its bind back to loopback, fresh or upgraded.
# An intranet desktop is the opposite: the GUI dials this port directly,
# so its LAN bind is kept.
if [ "$DESKTOPD_INTRANET" != "1" ]; then
  if grep -q '^DESKTOPD_ADDR=:' "$DESKTOPD_DEPLOY_DIR/.env" || grep -q '^DESKTOPD_ADDR=0\.0\.0\.0:' "$DESKTOPD_DEPLOY_DIR/.env" || grep -qi '^DESKTOPD_ADDR=\[::\]:' "$DESKTOPD_DEPLOY_DIR/.env"; then
    sed -i "s/^DESKTOPD_ADDR=.*/DESKTOPD_ADDR=127.0.0.1:${DESKTOPD_PORT}/" "$DESKTOPD_DEPLOY_DIR/.env"
  fi
fi
mkdir -p "$DESKTOPD_DEPLOY_DIR/state"

# Persist the proxy-server feature flags into .env when the caller provided
# them, in both the fresh and the existing .env branch above.
if [ -n "$DESKTOPD_PROXY" ]; then
  grep -q '^DESKTOPD_PROXY=' "$DESKTOPD_DEPLOY_DIR/.env" || echo "DESKTOPD_PROXY=$DESKTOPD_PROXY" >> "$DESKTOPD_DEPLOY_DIR/.env"
fi
if [ -n "$DESKTOPD_PROXY_ADDR" ]; then
  grep -q '^DESKTOPD_PROXY_ADDR=' "$DESKTOPD_DEPLOY_DIR/.env" || echo "DESKTOPD_PROXY_ADDR=$DESKTOPD_PROXY_ADDR" >> "$DESKTOPD_DEPLOY_DIR/.env"
fi
if [ -n "$DESKTOPD_PROXY_TOKEN" ]; then
  grep -q '^DESKTOPD_PROXY_TOKEN=' "$DESKTOPD_DEPLOY_DIR/.env" || echo "DESKTOPD_PROXY_TOKEN=$DESKTOPD_PROXY_TOKEN" >> "$DESKTOPD_DEPLOY_DIR/.env"
fi
if [ -n "$DESKTOPD_PROXY_TLS_CERT" ]; then
  grep -q '^DESKTOPD_PROXY_TLS_CERT=' "$DESKTOPD_DEPLOY_DIR/.env" || echo "DESKTOPD_PROXY_TLS_CERT=$DESKTOPD_PROXY_TLS_CERT" >> "$DESKTOPD_DEPLOY_DIR/.env"
fi
if [ -n "$DESKTOPD_PROXY_TLS_KEY" ]; then
  grep -q '^DESKTOPD_PROXY_TLS_KEY=' "$DESKTOPD_DEPLOY_DIR/.env" || echo "DESKTOPD_PROXY_TLS_KEY=$DESKTOPD_PROXY_TLS_KEY" >> "$DESKTOPD_DEPLOY_DIR/.env"
fi
# Proxy enabled without an explicit key: generate the URL-safe one now, so
# consumers never inherit a base64 token that may contain "/".
if [ -n "$DESKTOPD_PROXY" ] && ! grep -q '^DESKTOPD_PROXY_TOKEN=' "$DESKTOPD_DEPLOY_DIR/.env"; then
  echo "DESKTOPD_PROXY_TOKEN=$(rand_hex)" >> "$DESKTOPD_DEPLOY_DIR/.env"
fi
# Consumer side: the desktopd process reads DESKTOPD_UPSTREAM_PROXY (its
# bridge listener chains to the overseas proxy) and DESKTOPD_DESKTOP_PROXY_URL
# (injected into desktop containers), so both live in .env.
if [ -n "$DESKTOPD_UPSTREAM_PROXY" ]; then
  grep -q '^DESKTOPD_UPSTREAM_PROXY=' "$DESKTOPD_DEPLOY_DIR/.env" || echo "DESKTOPD_UPSTREAM_PROXY=$DESKTOPD_UPSTREAM_PROXY" >> "$DESKTOPD_DEPLOY_DIR/.env"
fi
if [ -n "$DESKTOPD_DESKTOP_PROXY_URL" ]; then
  grep -q '^DESKTOPD_DESKTOP_PROXY_URL=' "$DESKTOPD_DEPLOY_DIR/.env" || echo "DESKTOPD_DESKTOP_PROXY_URL=$DESKTOPD_DESKTOP_PROXY_URL" >> "$DESKTOPD_DEPLOY_DIR/.env"
fi

# upstream_no_proxy keeps domestic/LAN traffic off the proxy: Tencent's
# metadata service and internal mirrors are only reachable without one. Both
# wildcard and dot forms are listed because dockerd's parser has shifted
# between releases.
upstream_no_proxy="${DESKTOPD_UPSTREAM_PROXY_NO_PROXY:-localhost,127.0.0.1,::1,*.tencentyun.com,.tencentyun.com,mirror.ccs.tencentyun.com,mirrors.tencentyun.com,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16}"

# configure_docker_proxy points this host's dockerd at the upstream forward
# proxy (pulls), and is called before the image build so the build args and
# the daemon agree on the egress path. The drop-in is idempotent: unchanged
# content does not restart docker, so routine deploys do not bounce desktops.
configure_docker_proxy() {
  [ -n "$DESKTOPD_UPSTREAM_PROXY" ] || return 0
  if [ "$DESKTOPD_UPSTREAM_PROXY_APPLY" != "1" ]; then
    echo "[remote] DESKTOPD_UPSTREAM_PROXY set: image build gets proxy build args (APPLY=1 would also configure dockerd; desktop containers need DESKTOPD_DESKTOP_PROXY_URL)"
    return 0
  fi
  if ! command -v systemctl >/dev/null 2>&1; then
    echo "[remote] no systemd; configure dockerd proxy manually (HTTP_PROXY/HTTPS_PROXY env)" >&2
    return 0
  fi
  mkdir -p /etc/systemd/system/docker.service.d
  dropin=/etc/systemd/system/docker.service.d/maclaw-proxy.conf
  candidate="$(mktemp)"
  cat > "$candidate" << PROXYEOF
[Service]
Environment="HTTP_PROXY=$DESKTOPD_UPSTREAM_PROXY"
Environment="HTTPS_PROXY=$DESKTOPD_UPSTREAM_PROXY"
Environment="NO_PROXY=$upstream_no_proxy"
PROXYEOF
  if [ -f "$dropin" ] && cmp -s "$candidate" "$dropin"; then
    rm -f "$candidate"
    echo "[remote] dockerd proxy drop-in unchanged; docker not restarted"
    return 0
  fi
  mv "$candidate" "$dropin"
  echo "[remote] Wrote $dropin; restarting docker (desktops restart via their restart policy)"
  systemctl daemon-reload
  systemctl restart docker
}

# set_env_key KEY VALUE replaces or appends one .env line (values are image
# references or durations; no secrets).
set_env_key() {
  envfile="$DESKTOPD_DEPLOY_DIR/.env"
  if grep -q "^$1=" "$envfile"; then
    sed -i "s|^$1=.*|$1=$2|" "$envfile"
  else
    # A missing trailing newline would glue this key onto the previous line,
    # which can swallow DESKTOPD_TOKEN.
    if [ -s "$envfile" ]; then
      last=$(tail -c 1 "$envfile" || true)
      if [ -n "$last" ]; then
        echo >> "$envfile"
      fi
    fi
    echo "$1=$2" >> "$envfile"
  fi
  chmod 600 "$envfile"
}
# A GUI install is an intranet desktop. Replace a previous 0, and delete a
# public name or DESKTOPD_PUBLIC_URL in place. A second copy of the token file
# is not created, and a missing line does not abort under set -e.
if [ "$DESKTOPD_INTRANET" = "1" ]; then
  sed -i -e '/^DESKTOPD_ADVERTISE_HOST=/d' -e '/^DESKTOPD_PUBLIC_URL=/d' "$DESKTOPD_DEPLOY_DIR/.env"
  set_env_key DESKTOPD_INTRANET 1
  chmod 600 "$DESKTOPD_DEPLOY_DIR/.env"
fi
if [ -n "$IMAGE_SOURCE_GIVEN" ] || [ -n "$REDROID_SOURCE_GIVEN" ]; then
  # desktopd reads one inventory (DESKTOPD_IMAGE_SOURCE). A digest pin for
  # either image has to land there, or the next missing-image pull uses the
  # floating default and drops the version this deploy just kept.
  inventory="$DESKTOPD_IMAGE_SOURCE"
  case "$inventory" in
    ""|off|none|0|false|disabled) inventory="" ;;
  esac
  case "$inventory" in
    *=*) ;;
    "") ;;
    *) inventory="${DESKTOPD_IMAGE}=${inventory}" ;;
  esac
  case "$DESKTOPD_REDROID_IMAGE_SOURCE" in
    ""|off|none) ;;
    *)
      case ",$inventory," in
        *",$DESKTOPD_REDROID_IMAGE="*) ;;
        *)
          if [ -n "$inventory" ]; then inventory="$inventory,"; fi
          inventory="${inventory}${DESKTOPD_REDROID_IMAGE}=$DESKTOPD_REDROID_IMAGE_SOURCE"
          ;;
      esac
      ;;
  esac
  if [ -n "$inventory" ]; then set_env_key DESKTOPD_IMAGE_SOURCE "$inventory"; fi
fi
if [ -n "$PULL_TIMEOUT_GIVEN" ]; then set_env_key DESKTOPD_IMAGE_PULL_TIMEOUT "$DESKTOPD_IMAGE_PULL_TIMEOUT"; fi

on_tencent_cloud() {
  command -v curl >/dev/null 2>&1 &&
    curl -fsS -m 2 http://metadata.tencentyun.com/latest/meta-data/instance-id >/dev/null 2>&1
}

# check_image_contract IMAGE: the files and tools desktopd and
# desktop_supervisor.py rely on. desktopd runs the same check after its own
# source pulls (imageContractScript in desktopd/image_source.go).
check_image_contract() {
  image_name=$(printf '%s' "$DESKTOPD_IMAGE" | tr -d "'\"\\\$")
  docker run --rm --entrypoint sh "$1" -c '
      test -f /desktop_supervisor.py && test -f /usr/share/novnc/vnc.html &&
      for tool in python3 Xvfb x11vnc websockify xdotool chromium startxfce4 dbus-launch import; do
        command -v "$tool" >/dev/null || { echo "Image is missing $tool. This is not a desktop image. Change DESKTOPD_IMAGE_SOURCE and pull again. Do not tag it as '"$image_name"'."; exit 1; }
      done' >&2
}

# pull_desktop_image pulls DESKTOPD_IMAGE_SOURCE (a tag or an @sha256 digest),
# checks it, and tags it DESKTOPD_IMAGE. Returns 1 without touching
# DESKTOPD_IMAGE when the pull or the check fails.
pull_desktop_image() {
  src="$DESKTOPD_IMAGE_SOURCE"
  case "$src" in
    ""|off|none) echo "[remote] DESKTOPD_IMAGE_SOURCE is off; nothing to pull" >&2; return 1 ;;
  esac
  log="$DESKTOPD_DEPLOY_DIR/logs/image-pull.log"
  echo "[remote] Pulling $src for $DESKTOPD_IMAGE (timeout $DESKTOPD_IMAGE_PULL_TIMEOUT); log: $log"
  if command -v timeout >/dev/null 2>&1; then
    timeout "$DESKTOPD_IMAGE_PULL_TIMEOUT" docker pull "$src" > "$log" 2>&1 || {
      tail -n 5 "$log" >&2 || true
      echo "[remote] Pulling $src failed or timed out. Read the last 5 lines of $log. If the mirror timed out, raise DESKTOPD_IMAGE_PULL_TIMEOUT and rerun. If auth failed, change DESKTOPD_IMAGE_SOURCE. $DESKTOPD_IMAGE was left unchanged." >&2
      return 1
    }
  else
    docker pull "$src" > "$log" 2>&1 || { tail -n 5 "$log" >&2 || true; echo "[remote] Pulling $src failed or timed out. Read the last 5 lines of $log. If the mirror timed out, raise DESKTOPD_IMAGE_PULL_TIMEOUT and rerun. If auth failed, change DESKTOPD_IMAGE_SOURCE. $DESKTOPD_IMAGE was left unchanged." >&2; return 1; }
  fi
  id="$(docker image inspect --format '{{.Id}}' "$src" 2>/dev/null)" || { echo "[remote] Pull finished but $src is not local. Read $log, then run docker pull $src again. Do not tag $DESKTOPD_IMAGE." >&2; return 1; }
  if ! check_image_contract "$id"; then
    echo "[remote] $src does not provide the desktop contract; $DESKTOPD_IMAGE left unchanged" >&2
    return 1
  fi
  docker tag "$id" "$DESKTOPD_IMAGE" || return 1
  echo "[remote] Pulled $DESKTOPD_IMAGE from $src ($id)"
}

# keep_redroid_generation tags the pulled id as maclaw-redroid:12-<id12> and,
# when the local name already exists and differs, also tags that name as
# maclaw-redroid:12-prev before pointing the local name at the new id.
# The previous id keeps its digest pin, so one rmi cannot drop it. A failed
# pull never reaches here, so the running Android image stays put.
keep_redroid_generation() {
  id="$1"
  short=$(printf '%s' "$id" | sed 's/^sha256://' | cut -c1-12)
  # Pin the id before moving the local name. A failed pin must not retire
  # the image containers are already created from.
  if [ -n "$short" ]; then
    docker tag "$id" "${DESKTOPD_REDROID_IMAGE}-${short}" || return 1
  fi
  if docker image inspect "$DESKTOPD_REDROID_IMAGE" >/dev/null 2>&1; then
    current="$(docker image inspect --format '{{.Id}}' "$DESKTOPD_REDROID_IMAGE" 2>/dev/null || true)"
    if [ "$current" = "$id" ]; then
      echo "[remote] $DESKTOPD_REDROID_IMAGE already is $id; previous generation kept"
      return 0
    fi
    docker tag "$DESKTOPD_REDROID_IMAGE" "$DESKTOPD_REDROID_IMAGE_PREV" || return 1
    echo "[remote] Kept previous $DESKTOPD_REDROID_IMAGE as $DESKTOPD_REDROID_IMAGE_PREV"
  fi
  docker tag "$id" "$DESKTOPD_REDROID_IMAGE" || return 1
}

# pull_redroid_image inventories the Android image the same way
# pull_desktop_image inventories maclaw-gui:2. The contract is Android init,
# not the Linux desktop tools. Failure leaves both images unchanged.
pull_redroid_image() {
  src="$DESKTOPD_REDROID_IMAGE_SOURCE"
  case "$src" in
    ""|off|none) echo "[remote] DESKTOPD_REDROID_IMAGE_SOURCE is off; redroid image left unchanged"; return 0 ;;
  esac
  # Same rule as a present maclaw-gui:2: do not pull over or retag it.
  # Replacing it is an explicit operator action (remove the local name, or
  # set DESKTOPD_REDROID_IMAGE_REPLACE=1). A failed pull never reaches the
  # retag, so a running Android image stays put either way.
  if docker image inspect "$DESKTOPD_REDROID_IMAGE" >/dev/null 2>&1; then
    case "${DESKTOPD_REDROID_IMAGE_REPLACE:-}" in
      1|true|yes) ;;
      *)
        echo "[remote] $DESKTOPD_REDROID_IMAGE is present; not pulling $src"
        return 0
        ;;
    esac
  fi
  log="$DESKTOPD_DEPLOY_DIR/logs/redroid-image-pull.log"
  echo "[remote] Pulling $src for $DESKTOPD_REDROID_IMAGE (timeout $DESKTOPD_IMAGE_PULL_TIMEOUT); log: $log"
  if command -v timeout >/dev/null 2>&1; then
    timeout "$DESKTOPD_IMAGE_PULL_TIMEOUT" docker pull "$src" > "$log" 2>&1 || {
      tail -n 5 "$log" >&2 || true
      echo "[remote] Pulling $src failed; $DESKTOPD_REDROID_IMAGE and $DESKTOPD_IMAGE left unchanged" >&2
      return 1
    }
  else
    docker pull "$src" > "$log" 2>&1 || {
      tail -n 5 "$log" >&2 || true
      echo "[remote] Pulling $src failed; $DESKTOPD_REDROID_IMAGE and $DESKTOPD_IMAGE left unchanged" >&2
      return 1
    }
  fi
  id="$(docker image inspect --format '{{.Id}}' "$src" 2>/dev/null)" || {
    echo "[remote] Pull finished but $src is not local. $DESKTOPD_REDROID_IMAGE left unchanged." >&2
    return 1
  }
  # redroid's entrypoint is Android init. Do not run it. Try the plain
  # contract first: a mirror or an already layered source that ships a shell
  # passes directly and needs no build.
  if docker run --rm --entrypoint sh "$id" -c 'test -x /init && test -d /system' >/dev/null 2>&1; then
    keep_redroid_generation "$id" || return 1
    echo "[remote] Inventoried $DESKTOPD_REDROID_IMAGE from $src ($id)"
    return 0
  fi
  # The contract failed. On the official image the reason is that it ships
  # no shell at all (exec /bin/sh: no such file or directory), so build the
  # thin shell layer of Dockerfile.redroid on top of the pulled source and
  # check the result. Only an image passing the contract is ever tagged as
  # maclaw-redroid:12; the bare upstream id never is.
  dockerfile="$DESKTOPD_DEPLOY_DIR/image/Dockerfile.redroid"
  if [ ! -f "$dockerfile" ]; then
    echo "[remote] $src fails the redroid contract and $dockerfile is missing; cannot add the shell layer. $DESKTOPD_REDROID_IMAGE left unchanged." >&2
    return 1
  fi
  echo "[remote] $src has no contract shell (the official redroid image ships none); building the shell layer from $dockerfile"
  buildtag="maclaw-redroid-build-$$"
  buildlog="$DESKTOPD_DEPLOY_DIR/logs/redroid-image-build.log"
  if ! docker build -f "$dockerfile" --build-arg "REDROID_SOURCE=$src" -t "$buildtag" "$DESKTOPD_DEPLOY_DIR/image" > "$buildlog" 2>&1; then
    tail -n 5 "$buildlog" >&2 || true
    echo "[remote] Building the redroid shell layer failed. Read the last 5 lines of $buildlog. $DESKTOPD_REDROID_IMAGE left unchanged." >&2
    docker rmi "$buildtag" >/dev/null 2>&1 || true
    return 1
  fi
  bid="$(docker image inspect --format '{{.Id}}' "$buildtag" 2>/dev/null)" || {
    echo "[remote] Built $buildtag but it is not local. $DESKTOPD_REDROID_IMAGE left unchanged." >&2
    docker rmi "$buildtag" >/dev/null 2>&1 || true
    return 1
  }
  if ! docker run --rm --entrypoint sh "$bid" -c 'test -x /init && test -d /system' >/dev/null 2>&1; then
    echo "[remote] Even with the shell layer $src fails the redroid contract; it is not a redroid image. $DESKTOPD_REDROID_IMAGE left unchanged." >&2
    docker rmi "$buildtag" >/dev/null 2>&1 || true
    return 1
  fi
  if ! keep_redroid_generation "$bid"; then
    docker rmi "$buildtag" >/dev/null 2>&1 || true
    return 1
  fi
  # The build tag is a scratch name; the pinned maclaw-redroid:12-<id12>
  # tag keeps the image, so dropping the scratch tag frees no layers.
  docker rmi "$buildtag" >/dev/null 2>&1 || true
  echo "[remote] Inventoried $DESKTOPD_REDROID_IMAGE from $src plus the shell layer ($bid)"
}

# provide_desktop_image applies DESKTOPD_SKIP_IMAGE_BUILD / DESKTOPD_IMAGE_FROM.
provide_desktop_image() {
  if [ "$DESKTOPD_SKIP_IMAGE_BUILD" = "1" ]; then
    if ! docker image inspect "$DESKTOPD_IMAGE" >/dev/null 2>&1; then
      echo "[remote] DESKTOPD_SKIP_IMAGE_BUILD=1 but $DESKTOPD_IMAGE does not exist" >&2
      exit 1
    fi
    echo "[remote] Skipped building $DESKTOPD_IMAGE"
    return 0
  fi
  case "$DESKTOPD_IMAGE_FROM" in
    build) build_desktop_image ;;
    pull)
      if ! pull_desktop_image; then
        echo "[remote] DESKTOPD_IMAGE_FROM=pull failed; $DESKTOPD_IMAGE left unchanged" >&2
        exit 1
      fi ;;
    auto)
      if ! pull_desktop_image; then
        echo "[remote] Falling back to building $DESKTOPD_IMAGE on this host"
        build_desktop_image
      fi ;;
    *) echo "[remote] DESKTOPD_IMAGE_FROM must be build, pull, or auto (got $DESKTOPD_IMAGE_FROM). Set DESKTOPD_IMAGE_FROM=auto and rerun." >&2; exit 1 ;;
  esac
}

# image_context_missing CONTEXT DOCKERFILE...: print the COPY sources the
# Dockerfiles expect under CONTEXT that are absent (--from=<stage> sources
# live in another build stage, not the context). Checking here fails in
# seconds when a staged image dir is short files, instead of inside a
# minutes-long docker build at the first COPY.
# Keep this function byte-identical to the one in
# desktopd/scripts/check_image_context.sh — this file is uploaded standalone
# so it cannot source the script, and a Go test diffs the two copies.
image_context_missing() {
  ctx="$1"; shift
  for df; do
    [ -f "$df" ] || continue
    # Comment-only and blank lines are removed before joining backslash
    # continuations: docker drops them inside a continuation too.
    grep -vE '^[[:space:]]*(#|$)' "$df" | sed -e :a -e '/\\$/{N;s/\\\n/ /;ba}' | sed -nE 's/^[[:space:]]*([Cc][Oo][Pp][Yy]|[Aa][Dd][Dd])[[:space:]]+//p' | while read -r args || [ -n "$args" ]; do
      set -f; set -- $args; set +f
      from=0
      while [ $# -gt 0 ]; do
        case "$1" in
          --from=*) from=1; shift ;;
          --*) shift ;;
          *) break ;;
        esac
      done
      if [ "$from" = 1 ]; then continue; fi
      # The last word is the destination; every word before it is a context
      # source (URLs fetched by ADD are not).
      while [ $# -gt 1 ]; do
        case "$1" in
          http://*|https://*|*\**|*\?*|*\[*) ;;
          *) [ -e "$ctx/$1" ] || echo "$1" ;;
        esac
        shift
      done
    done
  done
}

# build_desktop_image builds DESKTOPD_IMAGE from Dockerfile.v2. It builds
# under a temporary tag and checks the result first, so a failed or broken
# build never replaces the image running desktops use. Only Dockerfile.v2 is
# ever tagged as a v2 image; the legacy overlay Dockerfile is maclaw-gui:1 only.
build_desktop_image() {
  context="$DESKTOPD_DEPLOY_DIR/image"
  dockerfile="$context/Dockerfile.v2"
  if [ ! -f "$dockerfile" ]; then
    echo "[remote] $dockerfile is missing; refusing to tag another build as $DESKTOPD_IMAGE" >&2
    exit 1
  fi
  missing="$(image_context_missing "$context" "$context"/Dockerfile "$dockerfile" | sort -u)"
  if [ -n "$missing" ]; then
    echo "[remote] image build context $context is missing files the Dockerfiles COPY:" >&2
    printf '%s\n' "$missing" | sed 's/^/[remote]   /' >&2
    echo "[remote] The deploy did not ship the whole desktopd/image directory. Re-stage and upload it (rollout_desktop_gui2.sh build upload); do not tag a build from a partial context." >&2
    exit 1
  fi
  base="$DESKTOPD_BASE_IMAGE"
  mirror="$DESKTOPD_APT_MIRROR"
  if [ -z "$base" ] || [ -z "$mirror" ]; then
    if on_tencent_cloud; then
      [ -n "$base" ] || base="mirror.ccs.tencentyun.com/library/debian:bookworm"
      [ -n "$mirror" ] || mirror="mirrors.tencentyun.com"
    fi
  fi
  [ -n "$base" ] || base="debian:bookworm"
  [ "$mirror" != "none" ] || mirror=""
  candidate="maclaw-gui-build:$(date +%Y%m%d%H%M%S)"
  log="$DESKTOPD_DEPLOY_DIR/logs/image-build.log"
  proxyargs=""
  if [ -n "$DESKTOPD_UPSTREAM_PROXY" ]; then
    proxyargs="--build-arg HTTP_PROXY=$DESKTOPD_UPSTREAM_PROXY --build-arg HTTPS_PROXY=$DESKTOPD_UPSTREAM_PROXY --build-arg NO_PROXY=$upstream_no_proxy"
  fi
  echo "[remote] Building $DESKTOPD_IMAGE from Dockerfile.v2 (base $base, apt mirror ${mirror:-deb.debian.org}${proxyargs:+, proxied}); log: $log"
  attempt=1
  while :; do
    if docker build -f "$dockerfile" \
        --build-arg BASE_IMAGE="$base" \
        --build-arg APT_MIRROR="$mirror" \
        $proxyargs \
        -t "$candidate" "$context" > "$log" 2>&1; then
      break
    fi
    if [ "$attempt" -ge 2 ]; then
      tail -n 40 "$log" >&2 || true
      echo "[remote] Building $DESKTOPD_IMAGE failed; the existing image was left unchanged" >&2
      exit 1
    fi
    echo "[remote] Image build failed (attempt $attempt); retrying once for flaky mirrors"
    attempt=$((attempt + 1))
  done
  # The contract desktopd and desktop_supervisor.py depend on.
  if ! check_image_contract "$candidate"; then
    docker rmi "$candidate" >/dev/null 2>&1 || true
    echo "[remote] $candidate does not provide the desktop contract; $DESKTOPD_IMAGE left unchanged" >&2
    exit 1
  fi
  docker tag "$candidate" "$DESKTOPD_IMAGE"
  docker rmi "$candidate" >/dev/null 2>&1 || true
  echo "[remote] Built $DESKTOPD_IMAGE ($(docker image inspect --format '{{.Id}}' "$DESKTOPD_IMAGE"))"
}

# update_legacy_image keeps the old behaviour for DESKTOPD_IMAGE=maclaw-gui:1:
# overlay the supervisor onto the existing image.
update_legacy_image() {
  script="$DESKTOPD_DEPLOY_DIR/image/desktop_supervisor.py"
  dockerfile="$DESKTOPD_DEPLOY_DIR/image/Dockerfile"
  if [ -f "$dockerfile" ] && docker image inspect "$DESKTOPD_IMAGE" >/dev/null 2>&1; then
    missing="$(image_context_missing "$DESKTOPD_DEPLOY_DIR/image" "$dockerfile" | sort -u)"
    if [ -n "$missing" ]; then
      echo "[remote] image build context is missing files Dockerfile COPYs: $missing; re-stage the whole desktopd/image directory" >&2
      exit 1
    fi
    docker build -f "$dockerfile" -t "$DESKTOPD_IMAGE" "$DESKTOPD_DEPLOY_DIR/image"
    echo "[remote] Built $DESKTOPD_IMAGE with the desktop supervisor, noVNC, and /desktops"
  elif docker image inspect "$DESKTOPD_IMAGE" >/dev/null 2>&1; then
    cid="$(docker create "$DESKTOPD_IMAGE")"
    docker cp "$script" "$cid":/desktop_supervisor.py
    docker commit "$cid" "$DESKTOPD_IMAGE" >/dev/null
    docker rm "$cid" >/dev/null
    echo "[remote] Updated $DESKTOPD_IMAGE with desktop_supervisor.py"
  else
    echo "[remote] Image $DESKTOPD_IMAGE is not present yet."
  fi
}

# adb on the host drives the redroid Android containers. A working adb is
# left alone; otherwise the distribution package is preferred because it
# tracks the host's openssl and libc. Ubuntu 18.04 ships android-tools-adb
# 1:8.1.0+r23-5~18.04, whose binary lives at
# /usr/lib/android-sdk/platform-tools/adb with /usr/bin/adb as the link, so
# the package lands on PATH without extra symlinks.
# adb must be visible to the desktopd service, whose systemd unit pins
# PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin.
# If the working adb lives outside those directories (typical: a manual
# platform-tools install in $HOME or /opt), expose it through
# /usr/local/bin/adb without touching the unit's PATH: changing the unit
# would require a daemon-reload plus a restart of the already running
# desktopd, which this deploy must not trigger.
ensure_adb_on_systemd_path() {
  adb_bin="$1"
  case "$adb_bin" in
    /usr/local/sbin/*|/usr/local/bin/*|/usr/sbin/*|/usr/bin/*|/sbin/*|/bin/*)
      return 0 ;;
  esac
  if [ -d /usr/local/bin ] && [ -w /usr/local/bin ]; then
    ln -sf "$adb_bin" /usr/local/bin/adb \
      && echo "[remote] adb linked to /usr/local/bin/adb so desktopd can see it"
  else
    echo "[remote] /usr/local/bin is not writable; adb at $adb_bin may be invisible to desktopd" >&2
  fi
}

install_host_adb() {
  if command -v adb >/dev/null 2>&1 && adb version >/dev/null 2>&1; then
    adb_bin="$(command -v adb)"
    echo "[remote] adb is already available: $adb_bin"
    ensure_adb_on_systemd_path "$adb_bin"
    return 0
  fi
  if command -v apt-get >/dev/null 2>&1; then
    echo "[remote] Installing android-tools-adb with apt-get (noninteractive)"
    # apt-get update is best effort: a stale index still installs when the
    # package list is present, and a failing mirror must not abort the deploy.
    DEBIAN_FRONTEND=noninteractive apt-get update -y >/dev/null 2>&1 || true
    if DEBIAN_FRONTEND=noninteractive apt-get install -y android-tools-adb; then
      if command -v adb >/dev/null 2>&1 && adb version >/dev/null 2>&1; then
        adb_bin="$(command -v adb)"
        echo "[remote] adb installed from the distribution package: $adb_bin"
        ensure_adb_on_systemd_path "$adb_bin"
        return 0
      fi
      # Ubuntu 18.04 keeps the real binary under /usr/lib/android-sdk with
      # /usr/bin/adb as the link; a missing link is cheap to repair.
      if [ -x /usr/lib/android-sdk/platform-tools/adb ]; then
        ln -sf /usr/lib/android-sdk/platform-tools/adb /usr/local/bin/adb
        if adb version >/dev/null 2>&1; then
          echo "[remote] adb installed from the distribution package: /usr/local/bin/adb"
          return 0
        fi
      fi
    fi
    echo "[remote] android-tools-adb did not yield a working adb; trying the official platform-tools" >&2
  else
    echo "[remote] apt-get is not available; trying the official platform-tools" >&2
  fi
  install_platform_tools_adb
}

# install_platform_tools_adb is the fallback when the distribution package
# is unavailable or broken. It downloads Google's official Linux
# platform-tools zip, extracts the adb binary, and installs it where
# desktopd's systemd PATH can see it: /usr/local/bin/adb is preferred
# (the service unit sets PATH=/usr/local/bin:...), $DESKTOPD_DEPLOY_DIR/bin
# is the fallback root-writable install root, still linked into
# /usr/local/bin when possible. No credential of any kind is needed: the
# download is a public, unauthenticated Google artifact.
install_platform_tools_adb() {
  url="https://dl.google.com/android/repository/platform-tools-latest-linux.zip"
  zip="$REMOTE_TMP_DIR/platform-tools-linux.zip"
  out="$REMOTE_TMP_DIR/platform-tools-extract"
  rm -rf "$out" "$zip"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL -o "$zip" "$url" || {
      echo "[remote] platform-tools download failed with curl; adb stays missing" >&2
      return 1
    }
  elif command -v wget >/dev/null 2>&1; then
    wget -q -O "$zip" "$url" || {
      echo "[remote] platform-tools download failed with wget; adb stays missing" >&2
      return 1
    }
  else
    echo "[remote] neither curl nor wget is available; cannot download platform-tools" >&2
    return 1
  fi
  mkdir -p "$out"
  if command -v unzip >/dev/null 2>&1; then
    unzip -q -o "$zip" -d "$out" || {
      echo "[remote] unzip of platform-tools failed; adb stays missing" >&2
      return 1
    }
  elif command -v python3 >/dev/null 2>&1; then
    python3 - "$zip" "$out" <<'PYEOF' || {
import sys, zipfile
with zipfile.ZipFile(sys.argv[1]) as z:
    z.extractall(sys.argv[2])
PYEOF
      echo "[remote] python3 unzip of platform-tools failed; adb stays missing" >&2
      return 1
    }
  else
    echo "[remote] neither unzip nor python3 is available; cannot extract platform-tools" >&2
    return 1
  fi
  if [ ! -x "$out/platform-tools/adb" ]; then
    echo "[remote] the downloaded platform-tools has no executable adb; adb stays missing" >&2
    return 1
  fi
  dest=""
  if [ -d /usr/local/bin ] && [ -w /usr/local/bin ]; then
    cp "$out/platform-tools/adb" /usr/local/bin/adb
    chmod 755 /usr/local/bin/adb
    dest="/usr/local/bin/adb"
  else
    mkdir -p "$DESKTOPD_DEPLOY_DIR/bin"
    cp "$out/platform-tools/adb" "$DESKTOPD_DEPLOY_DIR/bin/adb"
    chmod 755 "$DESKTOPD_DEPLOY_DIR/bin/adb"
    # desktopd runs with /usr/local/bin on PATH; link there when the deploy
    # user can write it, otherwise the absolute path is still usable.
    ln -sf "$DESKTOPD_DEPLOY_DIR/bin/adb" /usr/local/bin/adb 2>/dev/null || true
    dest="$DESKTOPD_DEPLOY_DIR/bin/adb"
  fi
  rm -rf "$out" "$zip"
  if adb version >/dev/null 2>&1 || "$dest" version >/dev/null 2>&1; then
    echo "[remote] adb installed from the official platform-tools: $dest"
    return 0
  fi
  echo "[remote] the platform-tools adb does not run on this host; adb stays missing" >&2
  return 1
}

install_supervisor() {
  script="$DESKTOPD_DEPLOY_DIR/image/desktop_supervisor.py"
  if ! command -v docker >/dev/null 2>&1; then
    echo "[remote] docker is not installed; skipped supervisor image update."
    return 0
  fi
  case "$DESKTOPD_IMAGE" in
    maclaw-gui:1) update_legacy_image ;;
    *) provide_desktop_image ;;
  esac
  # Android image inventory is independent of the Linux image. A pull failure
  # is logged and does not roll back the desktop image just installed.
  if ! pull_redroid_image; then
    echo "[remote] redroid image was not updated; Linux image $DESKTOPD_IMAGE is unchanged by that failure" >&2
  fi
  # Running desktops (v1 or v2) pick up the new supervisor on their next
  # start; it falls back to fluxbox where XFCE is not installed. desktopd
  # moves each user onto DESKTOPD_IMAGE the next time that user's desktop is
  # opened with it (see recreateReason in desktopd/service.go).
  for cid in $(docker ps -aq --filter name=maclaw-desktop-); do
    docker cp "$script" "$cid":/desktop_supervisor.py || true
  done
  if docker ps -aq --filter name='^maclaw-gui$' | grep -q .; then
    docker cp "$script" maclaw-gui:/desktop_supervisor.py || true
  fi
}
configure_docker_proxy
install_supervisor
# adb provisioning must never abort the deploy: the desktop image is already
# in place at this point, and a missing adb only limits redroid control. The
# explicit log line records the failure instead of rolling anything back.
if ! install_host_adb; then
  echo "[remote] WARNING: host adb provisioning failed; redroid control will be unavailable but the desktop deployment is unaffected" >&2
fi

# desktopd appends to $DESKTOPD_DEPLOY_DIR/logs/desktopd.log itself.
# systemd 237 (Ubuntu 18.04) cannot parse StandardOutput=append: and would
# warn "Failed to parse output specifier" on every reload. file: truncates.
cat > /etc/systemd/system/maclaw-desktopd.service << SERVICEEOF
[Unit]
Description=MaClaw Docker desktop service
After=network.target docker.service
Wants=docker.service

[Service]
Type=simple
WorkingDirectory=$DESKTOPD_DEPLOY_DIR
Environment=PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
EnvironmentFile=$DESKTOPD_DEPLOY_DIR/.env
ExecStart=$DESKTOPD_DEPLOY_DIR/bin/desktopd
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
SERVICEEOF

if command -v systemctl >/dev/null 2>&1; then
  systemctl daemon-reload
  systemctl enable maclaw-desktopd.service >/dev/null 2>&1 || true
  systemctl restart maclaw-desktopd.service
  systemctl --no-pager --full status maclaw-desktopd.service | head -n 20 || true
else
  cd "$DESKTOPD_DEPLOY_DIR"
  set -a
  . ./.env
  set +a
  pkill -f "bin/desktopd" 2>/dev/null || true
  sleep 1
  # The process appends to logs/desktopd.log. This redirect only keeps panics
  # and lines printed before that file is open; DESKTOPD_LOG_STDERR=0 stops
  # the process from copying every line here as well.
  DESKTOPD_LOG_STDERR=0 nohup ./bin/desktopd >> ./logs/desktopd.stderr.log 2>&1 &
  echo "desktopd started (PID: $!)"
fi

set -a
. "$DESKTOPD_DEPLOY_DIR/.env"
set +a
# The service was just restarted: the listener can take a few seconds to
# come up (first-boot data-dir init, migrations). A single immediate probe
# raced that slow bind and failed a whole deploy round over a healthy but
# not-yet-listening service, so retry within a bounded window instead.
health_ok=0
if command -v curl >/dev/null 2>&1; then
  for attempt in $(seq 1 12); do
    if curl -fsS -m 3 -H "Authorization: Bearer $DESKTOPD_TOKEN" "http://127.0.0.1:${DESKTOPD_PORT}/v1/health"; then
      health_ok=1
      echo
      break
    fi
    [ "$attempt" -lt 12 ] && sleep 5
  done
  if [ "$health_ok" -eq 0 ]; then
    echo "[remote] desktopd health probe failed after 12 attempts (~60s); check 'systemctl status maclaw-desktopd' on this host" >&2
    exit 1
  fi
else
  echo "[remote] curl is missing, so the health check did not run. Run apt-get install curl, then curl -fsS -H \"Authorization: Bearer <token from .env>\" http://127.0.0.1:$DESKTOPD_PORT/v1/health."
fi

rm -rf "$SRC" "$ARCHIVE_PATH" "$REMOTE_TMP_DIR/remote_deploy.sh"
echo "desktopd deployed to $DESKTOPD_DEPLOY_DIR"
echo "advertise host: $DESKTOPD_ADVERTISE_HOST"
echo "token file: $DESKTOPD_DEPLOY_DIR/.env"
