#!/bin/sh
# Policy routing for LAN -> peer-advertised EasyTier proxy CIDRs.
#
# Why this exists: ZTE dual-WAN load balancing marks LAN-sourced packets
# (fwmark 0x301/0x302, rules 50/51) into tables 20/30 that hold WAN default
# routes. Those rules are consulted before the main table, so even though the
# router itself has routes for peers' proxy networks (e.g. 10.0.0.0/8 on
# easytier0), packets from LAN devices to those CIDRs leave via the WAN and the
# remote LAN is unreachable. We mirror the routes that currently live on the
# TUN device into a dedicated table and look it up for br0 traffic before the
# fwmark rules; everything else keeps stock dual-WAN behaviour because table
# misses fall through to the original rules.
#
# Usage: policy_sync.sh [sync|clean]
# The controller re-runs `sync` on every core start and every few seconds while
# the core is running; `clean` removes the rule and table (called on stop).
set -eu

LAN_BR="${RPKG_LAN_BRIDGE:-br0}"
DEV="${RPKG_EASYTIER_DEV:-easytier0}"
TABLE="${RPKG_EASYTIER_POLICY_TABLE:-91}"
PREF="${RPKG_EASYTIER_POLICY_PREF:-40}"

case "$LAN_BR" in
  .|..|all|default|-*|*[!a-zA-Z0-9_.-]*|????????????????*)
    echo "policy_sync: invalid RPKG_LAN_BRIDGE" >&2
    exit 1
    ;;
esac
case "$DEV" in
  .|..|all|default|-*|*[!a-zA-Z0-9_.-]*|????????????????*)
    echo "policy_sync: invalid RPKG_EASYTIER_DEV" >&2
    exit 1
    ;;
esac
case "$TABLE" in
  ''|*[!0-9]*) echo "policy_sync: invalid policy table" >&2; exit 1 ;;
esac
case "$PREF" in
  ''|*[!0-9]*) echo "policy_sync: invalid policy preference" >&2; exit 1 ;;
esac

ACTION="${1:-sync}"

if ! command -v ip >/dev/null 2>&1; then
  exit 0
fi

remove_rule() {
  while ip rule del pref "$PREF" 2>/dev/null; do :; done
}

clean_table() {
  ip route show table "$TABLE" 2>/dev/null | while read -r dst rest; do
    [ -n "$dst" ] || continue
    ip route del "$dst" table "$TABLE" 2>/dev/null || true
  done
}

if [ "$ACTION" = "clean" ]; then
  remove_rule
  clean_table
  exit 0
fi

if [ ! -e "/sys/class/net/${DEV}" ]; then
  # No TUN: drop anything we published earlier so LAN traffic cannot be
  # black-holed towards a non-existent device.
  remove_rule
  clean_table
  exit 0
fi

CUR="$(ip route show dev "$DEV" 2>/dev/null | while read -r dst rest; do
  case "$dst" in
    default) ;;
    */*) printf '%s\n' "$dst" ;;
  esac
done)"

# Add / refresh current TUN routes in our table.
printf '%s\n' "$CUR" | while read -r dst; do
  [ -n "$dst" ] || continue
  ip route replace "$dst" dev "$DEV" table "$TABLE" 2>/dev/null || true
done

# Remove routes that are no longer advertised by any peer.
ip route show table "$TABLE" 2>/dev/null | while read -r dst rest; do
  [ -n "$dst" ] || continue
  # busybox 1.17 grep has no -x; CUR lines are single CIDR tokens so a literal
  # whole-line match is equivalent here.
  if ! printf '%s\n' "$CUR" | grep -Fq -e "$dst"; then
    ip route del "$dst" table "$TABLE" 2>/dev/null || true
  fi
done

# Ensure exactly our rule exists (idempotent; also adopts a manually
# pre-existing pref-40 rule as long as nobody else owns that preference).
if ! ip rule show 2>/dev/null | grep -q "iif ${LAN_BR} lookup ${TABLE}"; then
  remove_rule
  ip rule add pref "$PREF" iif "$LAN_BR" lookup "$TABLE"
fi
exit 0