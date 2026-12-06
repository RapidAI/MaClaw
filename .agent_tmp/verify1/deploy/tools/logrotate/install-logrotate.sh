#!/bin/sh
# Install the MaClaw logrotate configs (hub/hubcenter + maclawsrv) on a deploy
# node. Every MaClaw service keeps its log file open for the process lifetime,
# so all stanzas use copytruncate and never rename a live file.
# Usage: ssh root@<node> 'sh -s' < deploy/tools/logrotate/install-logrotate.sh
#    or: sh install-logrotate.sh   (run as root on the node)
set -eu

if [ "$(id -u)" != "0" ]; then
  echo "This script must run as root. Run sudo sh install-logrotate.sh." >&2
  exit 1
fi
if ! command -v logrotate >/dev/null 2>&1; then
  echo "ERROR: logrotate not installed (apt-get install logrotate)" >&2
  exit 1
fi

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)

install_conf() {
    name="$1"
    src="$SCRIPT_DIR/$name.conf"
    dest="/etc/logrotate.d/$name"
    cat > "$dest" <"$src"
    chmod 644 "$dest"
    if ! logrotate -d "$dest" >/dev/null 2>&1; then
        logrotate -d "$dest" >&2 || true
        echo "logrotate rejected $dest. Fix the paths in deploy/tools/logrotate/$name.conf and rerun this script. The dry-run output is above." >&2
        exit 1
    fi
    echo "Installed $dest"
    echo "Dry-run check ($name):"
    logrotate -d "$dest" 2>&1 | grep -E "considering|log needs|does not need" | sed 's/^/  /'
    echo
}

install_conf maclaw-hub
install_conf maclaw-srv

echo "Logrotate runs daily via /etc/cron.daily/logrotate (ensure cron is active)."
