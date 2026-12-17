#!/usr/bin/env bash
# Read-only phase-2 readiness report for desktopd user micro-isolation.
# Phase 1 (network isolation) still runs redroid privileged on a kernel
# without binderfs. This script only reports whether the later phases
# (kernel >= 5.4, binderfs, redroid de-privileging design, userns-remap)
# have their host prerequisites. It changes nothing.
set -u

fail=0
pass() { echo "[phase2] PASS  $*"; }
miss() { echo "[phase2] MISS  $*"; fail=1; }

release="$(uname -r 2>/dev/null || echo unknown)"
echo "[phase2] kernel: $release"
major="${release%%.*}"
rest="${release#*.}"
minor="${rest%%.*}"
if [[ "$major" =~ ^[0-9]+$ && "$minor" =~ ^[0-9]+$ ]]; then
  major=$((10#$major)); minor=$((10#$minor))
  if (( major > 5 || (major == 5 && minor >= 4) )); then
    pass "kernel >= 5.4"
  else
    miss "kernel $release < 5.4 (binderfs and redroid de-privileging are unavailable)"
  fi
else
  miss "cannot parse kernel release $release (need >= 5.4)"
fi

if command -v awk >/dev/null 2>&1 && awk '$3 == "binderfs" { found = 1 } END { exit !found }' /proc/mounts 2>/dev/null; then
  pass "host binderfs mounted"
else
  miss "host binderfs not mounted (/dev/binderfs missing; see desktopd capabilities repair)"
fi

if grep -Eq '^dockremap:' /etc/subuid 2>/dev/null && grep -Eq '^dockremap:' /etc/subgid 2>/dev/null; then
  pass "dockremap subuid/subgid entries present"
else
  miss "no dockremap entry in /etc/subuid and /etc/subgid (needed for userns-remap)"
fi

if grep -Eq '"userns-remap"' /etc/docker/daemon.json 2>/dev/null; then
  echo "[phase2] NOTE  /etc/docker/daemon.json mentions userns-remap; confirm every redroid has --userns=host before any dockerd restart"
else
  echo "[phase2] NOTE  userns-remap is not enabled (expected before phase 3 maintenance window)"
fi

if command -v docker >/dev/null 2>&1; then
  ids="$(docker ps -aq --filter name=^maclaw-redroid- 2>/dev/null || true)"
  if [[ -n "$ids" ]]; then
    privileged=0
    while IFS= read -r line; do
      case "$line" in
        *true*) privileged=$((privileged + 1)) ;;
      esac
    done <<<"$(docker inspect --format '{{.Name}} {{.HostConfig.Privileged}}' $ids 2>/dev/null || true)"
    if (( privileged > 0 )); then
      miss "$privileged redroid container(s) still run --privileged"
    else
      pass "no redroid container reports HostConfig.Privileged=true"
    fi
  else
    echo "[phase2] NOTE  no redroid containers found"
  fi
else
  echo "[phase2] NOTE  docker CLI not found; skipped redroid privilege check"
fi

echo "[phase2] report complete; phase 2 needs its own device-manifest design and maintenance window"
exit "$fail"
