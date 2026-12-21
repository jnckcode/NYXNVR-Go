#!/usr/bin/env bash
# @file build-armbian.sh
# @description Builder & GLIBC verifier untuk target Armbian ARM64 (kompatibel Debian 11 Bullseye GLIBC 2.31 & Debian 12 Bookworm GLIBC 2.36).
# @functions build_static, build_cgo_bullseye, verify_glibc
# @dependencies go, docker (opsional untuk CGO), objdump/readelf (opsional)

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"

MODE="${1:-static}" # static | ai | check
BIN_DIR="$SCRIPT_DIR/bin"
mkdir -p "$BIN_DIR"

MAX_ALLOWED_GLIBC="2.31" # Debian 11 Bullseye baseline (forward-compatible to Bookworm 2.36)

verify_glibc() {
  local bin="$1"
  if [[ ! -f "$bin" ]]; then
    echo "[ERROR] Binary not found: $bin"
    exit 1
  fi
  if ! command -v objdump >/dev/null 2>&1; then
    echo "[WARN] objdump not found; skipping GLIBC symbol verification."
    return 0
  fi

  local max_glibc
  max_glibc="$(objdump -T "$bin" 2>/dev/null | grep -oE 'GLIBC_[0-9]+\.[0-9]+' | sed 's/GLIBC_//' | sort -V | tail -n 1 || true)"
  if [[ -z "$max_glibc" ]]; then
    echo "[OK] $bin is static / has NO GLIBC dependency (compatible with Bullseye & Bookworm)."
    return 0
  fi

  echo "[INFO] $bin highest required GLIBC: $max_glibc (max allowed: $MAX_ALLOWED_GLIBC)"
  if [[ "$(printf '%s\n%s\n' "$MAX_ALLOWED_GLIBC" "$max_glibc" | sort -V | tail -n 1)" != "$MAX_ALLOWED_GLIBC" ]]; then
    echo "[FAIL] GLIBC $max_glibc exceeds Bullseye baseline ($MAX_ALLOWED_GLIBC)!"
    echo "       Build inside Debian 11 Bullseye container so it works on both Bullseye & Bookworm."
    exit 1
  fi
  echo "[OK] GLIBC compatibility verified for Armbian Bullseye (2.31) & Bookworm (2.36)."
}

case "$MODE" in
  static)
    echo "[BUILD] Pure-NVR static ARM64 binary (CGO_ENABLED=0)..."
    GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$BIN_DIR/nyxnvr-linux-arm64" ./cmd/nyxnvr
    verify_glibc "$BIN_DIR/nyxnvr-linux-arm64"
    ;;
  ai)
    echo "[BUILD] Full-AI ARM64 binary (CGO_ENABLED=1 -tags onnx) targeting Bullseye GLIBC $MAX_ALLOWED_GLIBC..."
    if command -v docker >/dev/null 2>&1; then
      docker run --rm --platform linux/arm64 \
        -v "$SCRIPT_DIR:/src" -w /src \
        golang:1.24-bullseye \
        bash -c "CGO_ENABLED=1 go build -tags onnx -trimpath -ldflags='-s -w' -o bin/nyxnvr-linux-arm64-ai ./cmd/nyxnvr"
    else
      echo "[WARN] Docker not available; building on local host. Verify GLIBC <= $MAX_ALLOWED_GLIBC!"
      GOOS=linux GOARCH=arm64 CGO_ENABLED=1 go build -tags onnx -trimpath -ldflags="-s -w" -o "$BIN_DIR/nyxnvr-linux-arm64-ai" ./cmd/nyxnvr
    fi
    verify_glibc "$BIN_DIR/nyxnvr-linux-arm64-ai"
    ;;
  check)
    for f in "$BIN_DIR"/nyxnvr-linux-arm64*; do
      [[ -f "$f" ]] && verify_glibc "$f"
    done
    ;;
  *)
    echo "Usage: $0 [static|ai|check]"
    exit 1
    ;;
esac

