#!/bin/sh
set -eu

LAN_BR="${RPKG_LAN_BRIDGE:-br0}"
DEV="${RPKG_EASYTIER_DEV:-easytier0}"

# Reject special sysctl directories as well as invalid interface names.
case "$LAN_BR" in
  .|..|all|default|-*|*[!a-zA-Z0-9_.-]*|????????????????*)
    echo "invalid RPKG_LAN_BRIDGE" >&2
    exit 1
    ;;
esac
case "$DEV" in
  .|..|all|default|-*|*[!a-zA-Z0-9_.-]*|????????????????*)
    echo "invalid RPKG_EASYTIER_DEV" >&2
    exit 1
    ;;
esac

# Wait up to 6s for the EasyTier TUN device created from flags.dev_name.
i=0
while [ ! -e "/sys/class/net/${DEV}" ] && [ "$i" -lt 6 ]; do
  sleep 1
  i=$((i + 1))
done

if [ ! -e "/sys/class/net/${DEV}" ]; then
  # First run has no settings yet, and the TUN only appears after the user
  # configures a network. Do not fail plugin startup here: the controller
  # re-runs this hook whenever easytier-core starts and ${DEV} exists.
  echo "easytier net_up: TUN ${DEV} not present yet; forwarding rules deferred" >&2
  exit 0
fi

# Never mutate global /proc/sys/net/ipv4/ip_forward — ZTE firmware keeps it 0
# for FFE hardware offload. Only per-interface forwarding and rp_filter.
if [ -w "/proc/sys/net/ipv4/conf/${DEV}/forwarding" ]; then
  echo 1 > "/proc/sys/net/ipv4/conf/${DEV}/forwarding"
fi
if [ -w "/proc/sys/net/ipv4/conf/${DEV}/rp_filter" ]; then
  echo 0 > "/proc/sys/net/ipv4/conf/${DEV}/rp_filter"
fi

SCRIPT_DIR="${0%/*}"
if [ "${SCRIPT_DIR}" = "$0" ]; then SCRIPT_DIR="."; fi
sh "${SCRIPT_DIR}/br0_fwd.sh" easytier up

if ! command -v iptables >/dev/null 2>&1; then
  echo "easytier net_up: iptables not found, skipping firewall rules" >&2
  exit 0
fi

# Legacy iptables 1.4.13 compatible syntax: NO -w, NO -m conntrack (use -m state).
IN_CHAIN="ZTEPLUS_PLUG_EASYTIER_IN"
FWD_CHAIN="ZTEPLUS_PLUG_EASYTIER_FWD"
NAT_CHAIN="ZTEPLUS_PLUG_EASYTIER_NAT"

# INPUT: allow authenticated EasyTier peers to reach router services (e.g. :1054 DNS).
iptables -t filter -N "${IN_CHAIN}" 2>/dev/null || true
iptables -t filter -F "${IN_CHAIN}"
iptables -t filter -A "${IN_CHAIN}" -i "${DEV}" -j ACCEPT
while iptables -t filter -D INPUT -i "${DEV}" -j "${IN_CHAIN}" 2>/dev/null; do :; done
iptables -t filter -I INPUT 1 -i "${DEV}" -j "${IN_CHAIN}"

# FORWARD: subnet-proxy traffic between the TUN device and the LAN bridge.
iptables -t filter -N "${FWD_CHAIN}" 2>/dev/null || true
iptables -t filter -F "${FWD_CHAIN}"
iptables -t filter -A "${FWD_CHAIN}" -i "${DEV}" -o "${LAN_BR}" -j ACCEPT
# LAN devices may also initiate connections to peer proxy CIDRs (remote LANs).
iptables -t filter -A "${FWD_CHAIN}" -i "${LAN_BR}" -o "${DEV}" -j ACCEPT
iptables -t filter -A "${FWD_CHAIN}" -i "${DEV}" -j ACCEPT
iptables -t filter -A "${FWD_CHAIN}" -o "${DEV}" -m state --state RELATED,ESTABLISHED -j ACCEPT
while iptables -t filter -D FORWARD -j "${FWD_CHAIN}" 2>/dev/null; do :; done
iptables -t filter -I FORWARD 1 -j "${FWD_CHAIN}"

# NAT: optional masquerade for virtual peers leaving via WAN (exit-node use).
# Only uses the data-only VIRTUAL_CIDR published by the controller in net.env.
NAT_CIDR=""
NET_ENV="${RPKG_RUNTIME_DIR:-/tmp/zteplus-easytier}/net.env"
if [ -f "$NET_ENV" ] && [ ! -L "$NET_ENV" ]; then
  while IFS='=' read -r k v; do
    if [ "$k" = "VIRTUAL_CIDR" ]; then NAT_CIDR="$v"; fi
  done < "$NET_ENV"
fi
case "$NAT_CIDR" in
  ""|*[!0-9./]*) NAT_CIDR="" ;;
esac

iptables -t nat -N "${NAT_CHAIN}" 2>/dev/null || true
iptables -t nat -F "${NAT_CHAIN}"
if [ -n "$NAT_CIDR" ]; then
  iptables -t nat -A "${NAT_CHAIN}" -s "${NAT_CIDR}" ! -o "${LAN_BR}" -j MASQUERADE 2>/dev/null || true
fi
while iptables -t nat -D POSTROUTING -j "${NAT_CHAIN}" 2>/dev/null; do :; done
iptables -t nat -I POSTROUTING 1 -j "${NAT_CHAIN}"

# Policy routing so LAN devices can reach peer-advertised proxy CIDRs despite
# stock dual-WAN fwmark routing (see policy_sync.sh). Best effort only.
if [ -f "${SCRIPT_DIR}/policy_sync.sh" ]; then
  sh "${SCRIPT_DIR}/policy_sync.sh" || echo "easytier net_up: policy_sync failed" >&2
fi