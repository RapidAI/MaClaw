#!/usr/bin/env bash
# Real-kernel privileged integration check for desktopd user micro-isolation.
#
# Run ONLY on a disposable Linux host/VM as root:
#   MACLAW_ISOLATION_IT=1 sudo -E desktopd/scripts/isolation_kernel_it.sh
#
# It loads the same kernel modules desktopd requires, verifies the raw /
# ip6tables filter / ebtables nat tables are usable, and inserts, checks and
# deletes production-shaped source-pin and ARP-lock rules on a temporary dummy
# interface. It does not touch Docker networks or existing containers.
set -euo pipefail

if [[ "${MACLAW_ISOLATION_IT:-}" != "1" ]]; then
  echo "refusing: set MACLAW_ISOLATION_IT=1 on a disposable Linux host" >&2
  exit 2
fi
if [[ "$(uname -s)" != "Linux" ]]; then
  echo "refusing: this check needs a Linux kernel" >&2
  exit 2
fi
if [[ "$(id -u)" != "0" ]]; then
  echo "refusing: run as root" >&2
  exit 2
fi

MODULES=(iptable_raw ip6table_filter ebtable_filter ebtable_nat br_netfilter)
for mod in "${MODULES[@]}"; do
  echo "[it] modprobe $mod"
  modprobe "$mod"
done

echo "[it] kernel: $(uname -r)"
read -r kmajor kminor _ <<<"$(uname -r | tr '.-' '  ')"
if (( kmajor < 5 || (kmajor == 5 && kminor < 4) )); then
  echo "[it] WARN: kernel < 5.4: binderfs and redroid de-privileging are unavailable"
fi

echo "[it] verify netfilter tables"
iptables -t raw -S PREROUTING >/dev/null
iptables -t filter -S >/dev/null
ip6tables -t filter -S >/dev/null
ebtables -t nat -L PREROUTING --Lx >/dev/null

IFACE="itmaclaw$$"
PEER="${IFACE}p"
CHAIN="IT_MACLAW_$$"
NFT_TABLE="itmaclaw$$"
cleanup() {
  set +e
  nft delete table bridge "$NFT_TABLE" 2>/dev/null
  iptables -t raw -D PREROUTING -m physdev --physdev-in "$IFACE" ! -s 192.0.2.2 -j DROP 2>/dev/null
  ebtables -t nat -D PREROUTING -i "$IFACE" ! --arp-ip-src 192.0.2.2 -j DROP 2>/dev/null
  ip6tables -t filter -D "$CHAIN" -i "$IFACE" -j DROP 2>/dev/null
  ip6tables -t filter -F "$CHAIN" 2>/dev/null
  ip6tables -t filter -X "$CHAIN" 2>/dev/null
  ip link del "$IFACE" 2>/dev/null
  ip link del "$PEER" 2>/dev/null
}
trap cleanup EXIT

if ! ip link add "$IFACE" type dummy 2>/dev/null; then
  modprobe dummy 2>/dev/null || true
  if ! ip link add "$IFACE" type dummy 2>/dev/null; then
    ip link add "$IFACE" type veth peer name "$PEER"
  fi
fi
ip link set "$IFACE" up

echo "[it] raw PREROUTING physdev source pin"
iptables -t raw -A PREROUTING -m physdev --physdev-in "$IFACE" ! -s 192.0.2.2 -j DROP
iptables -t raw -C PREROUTING -m physdev --physdev-in "$IFACE" ! -s 192.0.2.2 -j DROP
iptables -t raw -D PREROUTING -m physdev --physdev-in "$IFACE" ! -s 192.0.2.2 -j DROP

echo "[it] ebtables nat PREROUTING ARP lock"
ebtables -t nat -A PREROUTING -i "$IFACE" ! --arp-ip-src 192.0.2.2 -j DROP
ebtables -t nat -L PREROUTING --Lx | grep -F -- "--arp-ip-src 192.0.2.2" >/dev/null
ebtables -t nat -D PREROUTING -i "$IFACE" ! --arp-ip-src 192.0.2.2 -j DROP

echo "[it] ip6tables filter chain"
ip6tables -t filter -N "$CHAIN"
ip6tables -t filter -A "$CHAIN" -i "$IFACE" -j DROP
ip6tables -t filter -C "$CHAIN" -i "$IFACE" -j DROP
ip6tables -t filter -F "$CHAIN"
ip6tables -t filter -X "$CHAIN"

echo "[it] bridge ip6tables sysctl"
sysctl -w net.bridge.bridge-nf-call-ip6tables=1 >/dev/null
test "$(sysctl -n net.bridge.bridge-nf-call-ip6tables)" = "1"

if command -v nft >/dev/null 2>&1; then
  echo "[it] nft bridge table/chain auto-create shape"
  nft add table bridge "$NFT_TABLE"
  nft "add chain bridge $NFT_TABLE prerouting { type filter hook prerouting priority 0; policy accept; }"
  nft list chain bridge "$NFT_TABLE" prerouting >/dev/null
  nft add rule bridge "$NFT_TABLE" prerouting iifname "$IFACE" arp saddr ip != 192.0.2.2 drop
  nft list chain bridge "$NFT_TABLE" prerouting | grep -F "192.0.2.2" >/dev/null
  nft delete table bridge "$NFT_TABLE"
else
  echo "[it] NOTE: nft not installed; skipped the nft bridge backend shape check"
fi

echo "[it] PASS: kernel prerequisites and rule shapes work on $(uname -r)"
