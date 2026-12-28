#!/bin/sh
set -eu

SCRIPT_DIR="${0%/*}"
if [ "${SCRIPT_DIR}" = "$0" ]; then SCRIPT_DIR="."; fi
PKG_DIR="${RPKG_PKG_DIR:-$(CDPATH= cd -- "${SCRIPT_DIR}/.." && pwd)}"
RUNTIME_DIR="${RPKG_RUNTIME_DIR:-/tmp/zteplus-easytier}"
DATA_DIR="${RPKG_DATA_DIR:-$PKG_DIR/data}"
LAN_IP="${RPKG_LAN_IP:-192.168.5.1}"
LAN_BRIDGE="${RPKG_LAN_BRIDGE:-br0}"
PORT="${RPKG_ADMIN_PORT:-9118}"
LISTEN="127.0.0.1:${PORT}"

mkdir -p "${RUNTIME_DIR}" "${DATA_DIR}"
export GOMEMLIMIT="${GOMEMLIMIT:-18MiB}"
export GOMAXPROCS="${GOMAXPROCS:-1}"

calc_stamp() {
  for sum in sha256sum cksum md5sum; do
    if line="$("$sum" < "$1" 2>/dev/null)" && [ -n "$line" ]; then
      printf '%s\n' "${line%% *}"
      return 0
    fi
  done
  return 1
}

decompress_xz() {
  src="$1"
  dst="$2"
  if command -v xzcat >/dev/null 2>&1; then xzcat "$src" > "$dst" 2>/dev/null && return 0; fi
  if command -v xz >/dev/null 2>&1; then xz -dc "$src" > "$dst" 2>/dev/null && return 0; fi
  if command -v busybox >/dev/null 2>&1; then busybox xzcat "$src" > "$dst" 2>/dev/null && return 0; fi
  if [ -x /lxc/lxclower/bin/busybox ]; then /lxc/lxclower/bin/busybox xzcat "$src" > "$dst" 2>/dev/null && return 0; fi
  if [ -x /bin/busybox ]; then /bin/busybox xzcat "$src" > "$dst" 2>/dev/null && return 0; fi
  return 1
}

extract_xz_once() {
  src="$1"
  dst="$2"
  stamp="${dst}.stamp"

  if [ ! -f "$src" ]; then
    echo "easytier: missing compressed binary ${src}" >&2
    exit 1
  fi
  want="$(calc_stamp "$src" || true)"
  cur=""
  if [ -f "$stamp" ]; then
    IFS= read -r cur < "$stamp" || cur=""
  fi
  if [ -n "$want" ] && [ -x "$dst" ] && [ "$cur" = "$want" ]; then
    return 0
  fi
  tmp="${dst}.tmp.$$"
  rm -f "$tmp"
  if ! decompress_xz "$src" "$tmp" || [ ! -s "$tmp" ]; then
    rm -f "$tmp"
    echo "easytier: unable to decompress ${src}" >&2
    exit 1
  fi
  chmod 0755 "$tmp"
  mv -f "$tmp" "$dst"
  if [ -n "$want" ]; then
    printf '%s\n' "$want" > "${stamp}.tmp.$$"
    mv -f "${stamp}.tmp.$$" "$stamp"
  fi
  return 0
}

# 1) Controller: pre-unpacked ELF (dev) or xz payload in bin/ (release).
UI_BIN=""
if [ -x "${PKG_DIR}/bin/easytier-ui" ]; then
  UI_BIN="${PKG_DIR}/bin/easytier-ui"
elif [ -f "${PKG_DIR}/bin/easytier-ui.xz" ]; then
  extract_xz_once "${PKG_DIR}/bin/easytier-ui.xz" "${RUNTIME_DIR}/easytier-ui"
  UI_BIN="${RUNTIME_DIR}/easytier-ui"
else
  echo "easytier: missing controller (bin/easytier-ui or bin/easytier-ui.xz)" >&2
  exit 1
fi

# 2) Core: raw UPX-packed ELF normally lives in bin/easytier-core.
#    If /Plugin is mounted noexec, copy it to tmpfs once and run from there.
CORE_BIN="${RUNTIME_DIR}/easytier-core"
if [ -s "${PKG_DIR}/bin/easytier-core" ]; then
  CORE_BIN="${PKG_DIR}/bin/easytier-core"
  [ -x "$CORE_BIN" ] || chmod 0755 "$CORE_BIN" 2>/dev/null || true
  if [ ! -x "$CORE_BIN" ]; then
    cp "$CORE_BIN" "${RUNTIME_DIR}/easytier-core"
    chmod 0755 "${RUNTIME_DIR}/easytier-core"
    CORE_BIN="${RUNTIME_DIR}/easytier-core"
  fi
elif [ -f "${PKG_DIR}/bin/easytier-core.xz" ]; then
  extract_xz_once "${PKG_DIR}/bin/easytier-core.xz" "${RUNTIME_DIR}/easytier-core"
  CORE_BIN="${RUNTIME_DIR}/easytier-core"
fi

exec "${UI_BIN}" \
  --listen "${LISTEN}" \
  --data-dir "${DATA_DIR}" \
  --runtime-dir "${RUNTIME_DIR}" \
  --lan-ip "${LAN_IP}" \
  --lan-bridge "${LAN_BRIDGE}" \
  --core-bin "${CORE_BIN}"