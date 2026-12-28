#!/usr/bin/env bash
# Deterministically builds, packs and verifies the arm64 EasyTier .rpkg plugin.
#
# Variants (EASYTIER_VARIANT):
#   mini (default) - official compact client easytier-mini (~5.1 MiB raw, ~2 MiB xz),
#                    TOML config only: tcp/udp tunnels, TUN, subnet proxy, exit node,
#                    STUN/UDP hole punching. Recommended for routers.
#   full           - full easytier-core (UPX-packed ~6.0 MiB raw): adds WS/WSS/QUIC/WireGuard
#                    tunnels, Magic DNS, SOCKS5, port forwarding; costs more flash/RAM.
#
# Usage:
#   bash pack.sh [output.rpkg]
#   EASYTIER_VARIANT=full bash pack.sh easytier-arm64-full.rpkg
#   RPKG_SIGN_KEY=/path/dev.key RPKG_PUB_KEY=/path/dev.pub bash pack.sh out.rpkg
#
# Environment:
#   EASYTIER_VERSION  EasyTier release version to bundle (default 2.7.2)
#   EASYTIER_CORE     Path to a pre-downloaded aarch64 core/mini binary (skips download)
#   ZTEPLUS_ROOT      Path to a zteplus checkout (default: clone into scratch dir)
#   RPKG_BIN          Path to a prebuilt rpkg CLI (skips building from source)
set -euo pipefail
umask 077
export GOTOOLCHAIN=local GOTELEMETRY=off

PLUGIN_DIR="$(cd "$(dirname "$0")" && pwd)"
PYTHON="${PYTHON:-python3}"
EASYTIER_VERSION="${EASYTIER_VERSION:-2.7.2}"
EASYTIER_TAG="v${EASYTIER_VERSION}"
EASYTIER_VARIANT="${EASYTIER_VARIANT:-mini}"
SIGN_KEY="${RPKG_SIGN_KEY:-}"
PUB_KEY="${RPKG_PUB_KEY:-}"
SCRATCH="$(mktemp -d)"
trap 'rm -rf -- "${SCRATCH}"' EXIT

case "${EASYTIER_VARIANT}" in
  mini)
    EASYTIER_ZIP_URL="https://github.com/EasyTier/easytier-mini/releases/download/${EASYTIER_TAG}/easytier-mini-linux-aarch64-${EASYTIER_TAG}.zip"
    CORE_MEMBER="easytier-mini"
    DEFAULT_OUT="${PLUGIN_DIR}/easytier-arm64.rpkg"
    ;;
  full)
    EASYTIER_ZIP_URL="https://github.com/EasyTier/EasyTier/releases/download/${EASYTIER_TAG}/easytier-linux-aarch64-${EASYTIER_TAG}.zip"
    CORE_MEMBER="easytier-core"
    DEFAULT_OUT="${PLUGIN_DIR}/easytier-arm64-full.rpkg"
    ;;
  *)
    echo "pack.sh: unsupported EASYTIER_VARIANT '${EASYTIER_VARIANT}' (expected: mini or full)" >&2
    exit 1
    ;;
esac
OUT_PKG="${1:-${DEFAULT_OUT}}"

command -v go >/dev/null || { echo "pack.sh: go is required" >&2; exit 1; }
command -v xz >/dev/null || { echo "pack.sh: xz is required" >&2; exit 1; }
command -v "${PYTHON}" >/dev/null || { echo "pack.sh: ${PYTHON} is required" >&2; exit 1; }

echo "[1/6] Resolving rpkg CLI..."
if [ -n "${RPKG_BIN:-}" ] && [ -x "${RPKG_BIN}" ]; then
  RPKG="${RPKG_BIN}"
else
  ZTEPLUS_ROOT="${ZTEPLUS_ROOT:-${SCRATCH}/zteplus}"
  if [ ! -d "${ZTEPLUS_ROOT}/src/zteplus" ]; then
    command -v git >/dev/null || { echo "pack.sh: git is required to clone zteplus" >&2; exit 1; }
    git clone --depth 1 https://github.com/MiohalationM/zteplus.git "${ZTEPLUS_ROOT}" >/dev/null
  fi
  ( cd "${ZTEPLUS_ROOT}/src/zteplus" && go build -trimpath -buildvcs=false -o "${SCRATCH}/rpkg" ./cmd/rpkg )
  RPKG="${SCRATCH}/rpkg"
fi

echo "[2/6] Building easytier-ui controller (linux/arm64)..."
(
  cd "${PLUGIN_DIR}"
  CGO_ENABLED=0 GOOS=linux GOARCH=arm64 GOPROXY=off GOSUMDB=off \
    go build -trimpath -buildvcs=false -ldflags="-s -w" -o "${SCRATCH}/easytier-ui" ./cmd/easytier-ui
)
xz -T1 -9e --lzma2=dict=2MiB --check=crc32 -c "${SCRATCH}/easytier-ui" > "${SCRATCH}/easytier-ui.xz"

echo "[3/6] Preparing EasyTier ${EASYTIER_VARIANT} ${EASYTIER_TAG} (linux/arm64, static musl)..."
CORE_RAW="${SCRATCH}/${CORE_MEMBER}"
if [ -n "${EASYTIER_CORE:-}" ]; then
  if [ ! -f "${EASYTIER_CORE}" ]; then
    echo "pack.sh: EASYTIER_CORE not found: ${EASYTIER_CORE}" >&2
    exit 1
  fi
  cp "${EASYTIER_CORE}" "${CORE_RAW}"
else
  echo "Downloading ${EASYTIER_ZIP_URL}"
  curl -fsSL --retry 3 "${EASYTIER_ZIP_URL}" -o "${SCRATCH}/core.zip"
  "${PYTHON}" -I -B -S - "${SCRATCH}/core.zip" "${CORE_RAW}" "${CORE_MEMBER}" <<'PY'
import sys, zipfile
zip_path, out_path, want = sys.argv[1], sys.argv[2], sys.argv[3]
with zipfile.ZipFile(zip_path) as zf:
    member = next((n for n in zf.namelist() if n.rsplit("/", 1)[-1] == want), None)
    if member is None:
        raise SystemExit(f"{want} not found in upstream archive")
    with zf.open(member) as src, open(out_path, "wb") as dst:
        dst.write(src.read())
PY
fi

"${PYTHON}" -I -B -S - "${CORE_RAW}" "${CORE_MEMBER}" <<'PY'
import struct, sys
from pathlib import Path
raw = Path(sys.argv[1]).read_bytes()
if len(raw) < 20 or raw[:4] != b"\x7fELF":
    raise SystemExit(f"{sys.argv[2]}: not an ELF binary")
if raw[4] != 2 or struct.unpack_from("<H", raw, 18)[0] != 183:
    raise SystemExit(f"{sys.argv[2]}: not linux/arm64 (aarch64)")
print(f"{sys.argv[2]}: {len(raw)} bytes, ELF linux/arm64")
PY

CORE_ASSET=""
if [ "${EASYTIER_VARIANT}" = "mini" ]; then
  echo "[4/6] Compressing easytier-mini to xz (dict=2MiB, extracted to tmpfs at startup)..."
  xz -T1 -9e --lzma2=dict=2MiB --check=crc32 -c "${CORE_RAW}" > "${SCRATCH}/easytier-core.xz"
  CORE_ASSET="bin/easytier-core.xz=${SCRATCH}/easytier-core.xz"
else
  echo "[4/6] Keeping UPX-packed full easytier-core as a raw asset..."
  CORE_ASSET="bin/easytier-core=${CORE_RAW}"
fi

echo "[5/6] Linting and packing..."
"${RPKG}" lint -dir "${PLUGIN_DIR}" -main "${SCRATCH}/easytier-ui"

PACK_ARGS=(
  pack
  -format tar
  -manifest "${PLUGIN_DIR}/manifest.json"
  -asset "bin/run.sh=${PLUGIN_DIR}/bin/run.sh"
  -asset "bin/easytier-ui.xz=${SCRATCH}/easytier-ui.xz"
  -asset "${CORE_ASSET}"
  -asset "scripts/net_up.sh=${PLUGIN_DIR}/scripts/net_up.sh"
  -asset "scripts/net_down.sh=${PLUGIN_DIR}/scripts/net_down.sh"
  -asset "scripts/br0_fwd.sh=${PLUGIN_DIR}/scripts/br0_fwd.sh"
  -asset "scripts/status.sh=${PLUGIN_DIR}/scripts/status.sh"
  -asset "LICENSE=${PLUGIN_DIR}/LICENSE"
  -asset "THIRD_PARTY_LICENSES.txt=${PLUGIN_DIR}/THIRD_PARTY_LICENSES.txt"
  -asset "README.md=${PLUGIN_DIR}/README.md"
  -out "${OUT_PKG}"
)
if [ -n "${SIGN_KEY}" ]; then
  PACK_ARGS+=(-key "${SIGN_KEY}")
fi
"${RPKG}" "${PACK_ARGS[@]}"

echo "[6/6] Verifying package..."
VERIFY_ARGS=(verify -in "${OUT_PKG}")
if [ -n "${PUB_KEY}" ]; then
  VERIFY_ARGS+=(-pub "${PUB_KEY}")
fi
"${RPKG}" "${VERIFY_ARGS[@]}"
if [ -f "${PLUGIN_DIR}/tools/verify_rpkg.py" ]; then
  PY_VERIFY=(--in "${OUT_PKG}")
  if [ -n "${PUB_KEY}" ]; then
    PY_VERIFY+=(--pub "${PUB_KEY}")
  fi
  "${PYTHON}" -I -B -S "${PLUGIN_DIR}/tools/verify_rpkg.py" "${PY_VERIFY[@]}"
fi
echo "Packed [${EASYTIER_VARIANT}] ${OUT_PKG} ($(wc -c < "${OUT_PKG}" | tr -d ' ') bytes)"