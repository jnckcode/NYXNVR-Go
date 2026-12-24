#!/usr/bin/env bash
# @file deploy.sh
# @description Unified Linux/Armbian installer script untuk NYX NVR v2.0 (Go): install, update (local/GitHub Releases + rollback), dan uninstall.
# @functions do_install, do_update, do_uninstall, ensure_ffmpeg, find_local_binary, write_service, write_cli
# @dependencies bash, systemd, apt-get (opsional), curl & tar (opsional untuk remote update)

set -euo pipefail

INSTALL_DIR="/opt/nyxnvr"
SERVICE_NAME="nyxnvr"
SERVICE_FILE="/etc/systemd/system/${SERVICE_NAME}.service"
CLI_BIN="/usr/local/bin/nyxnvr"
REPO="jnckcode/NYXNVR-Go"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

require_root() {
  if [[ "${EUID:-$(id -u)}" -ne 0 ]]; then
    echo "[ERROR] Jalankan dengan sudo: sudo $0 ${ACTION:-install}"
    exit 1
  fi
}

detect_src_root() {
  for dir in "$SCRIPT_DIR" "$(cd "$SCRIPT_DIR/.." && pwd)"; do
    if [[ -f "$dir/nyxnvr-linux-arm64" || -f "$dir/bin/nyxnvr-linux-arm64" || -f "$dir/nyxnvr" || -f "$dir/bin/nyxnvr" ]]; then
      echo "$dir"
      return 0
    fi
  done
  echo "$SCRIPT_DIR"
}

find_local_binary() {
  local root="$1"
  for candidate in \
    "$root/nyxnvr-linux-arm64" \
    "$root/bin/nyxnvr-linux-arm64" \
    "$root/nyxnvr" \
    "$root/bin/nyxnvr"; do
    if [[ -f "$candidate" ]]; then
      echo "$candidate"
      return 0
    fi
  done
  return 1
}

ensure_ffmpeg() {
  if command -v ffmpeg >/dev/null 2>&1; then
    echo "[OK] FFmpeg terpasang: $(ffmpeg -version | head -n 1)"
  else
    echo "[INFO] Menginstall FFmpeg via apt-get..."
    apt-get update -y
    apt-get install -y --no-install-recommends ffmpeg curl ca-certificates
  fi
}

sync_payload() {
  local src_root="$1"
  local bin_src="$2"

  mkdir -p "$INSTALL_DIR/data" "$INSTALL_DIR/models" "$INSTALL_DIR/storage/recordings" "$INSTALL_DIR/storage/snapshots" "$INSTALL_DIR/scripts" "$INSTALL_DIR/src/public"

  cp -f "$bin_src" "$INSTALL_DIR/nyxnvr-linux-arm64"
  chmod +x "$INSTALL_DIR/nyxnvr-linux-arm64"

  # Copy bundled libonnxruntime.so* if present beside the binary (Full-AI all-in-one package)
  for so in "$src_root"/libonnxruntime.so*; do
    if [[ -f "$so" ]]; then
      cp -f "$so" "$INSTALL_DIR/$(basename "$so")"
    fi
  done

  if [[ -d "$src_root/src/public" ]]; then
    cp -rf "$src_root/src/public/"* "$INSTALL_DIR/src/public/"
  fi
  if [[ -f "$src_root/scripts/quantize.py" ]]; then
    cp -f "$src_root/scripts/quantize.py" "$INSTALL_DIR/scripts/quantize.py"
  fi
  # Keep a copy of deploy.sh inside /opt/nyxnvr for future `nyxnvr update` / `uninstall`
  if [[ "$SCRIPT_DIR/deploy.sh" != "$INSTALL_DIR/deploy.sh" ]]; then
    cp -f "$SCRIPT_DIR/deploy.sh" "$INSTALL_DIR/deploy.sh"
    chmod +x "$INSTALL_DIR/deploy.sh"
  fi
}

write_service() {
  cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=NYX NVR v2.0 (Go Lightweight Network Video Recorder)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=$INSTALL_DIR
ExecStart=$INSTALL_DIR/nyxnvr-linux-arm64
Restart=always
RestartSec=3
KillSignal=SIGINT
TimeoutStopSec=10

MemoryHigh=380M
MemoryMax=512M

Environment=NYX_HOST=0.0.0.0
Environment=NYX_PORT=3000
Environment=NYX_DB_PATH=$INSTALL_DIR/data/nyx_nvr.db
Environment=NYX_RECORDING_PATH=$INSTALL_DIR/storage/recordings
Environment=NYX_SNAPSHOT_PATH=$INSTALL_DIR/storage/snapshots
Environment=NYX_MODELS_DIR=$INSTALL_DIR/models
Environment=NYX_STATIC_DIR=$INSTALL_DIR/src/public

StandardOutput=journal
StandardError=journal

[Install]
WantedBy=multi-user.target
EOF
}

write_cli() {
  cat > "$CLI_BIN" <<EOF
#!/usr/bin/env bash
set -euo pipefail
SVC="$SERVICE_NAME"
case "\${1:-status}" in
  start)     systemctl start "\$SVC" && systemctl status "\$SVC" --no-pager ;;
  stop)      systemctl stop "\$SVC" && echo "NYX NVR stopped." ;;
  restart)   systemctl restart "\$SVC" && systemctl status "\$SVC" --no-pager ;;
  status)    systemctl status "\$SVC" --no-pager ;;
  logs)      journalctl -u "\$SVC" -f -n 100 ;;
  enable)    systemctl enable "\$SVC" ;;
  disable)   systemctl disable "\$SVC" ;;
  update)    shift; exec "$INSTALL_DIR/deploy.sh" update "\$@" ;;
  uninstall) exec "$INSTALL_DIR/deploy.sh" uninstall ;;
  *)
    echo "Usage: nyxnvr {start|stop|restart|status|logs|enable|disable|update|uninstall}"
    exit 1
    ;;
esac
EOF
  chmod +x "$CLI_BIN"
}

do_install() {
  require_root
  local src_root
  src_root="$(detect_src_root)"
  local bin_src
  bin_src="$(find_local_binary "$src_root")" || {
    echo "[ERROR] Binary NYX NVR tidak ditemukan di $src_root."
    echo "        Ekstrak tarball rilis lengkap lalu jalankan: sudo ./deploy.sh install"
    exit 1
  }

  echo "===================================================="
  echo "  NYX NVR v2.0 (Go) — INSTALL"
  echo "===================================================="
  ensure_ffmpeg

  if systemctl is-active --quiet "$SERVICE_NAME" 2>/dev/null; then
    systemctl stop "$SERVICE_NAME"
  fi

  sync_payload "$src_root" "$bin_src"
  write_service
  write_cli

  systemctl daemon-reload
  systemctl enable --now "$SERVICE_NAME"

  local lan_ip
  lan_ip="$(hostname -I 2>/dev/null | awk '{print $1}' || echo "IP_STB")"
  echo ""
  echo "===================================================="
  echo "  INSTALASI SELESAI & SERVICE SUDAH BERJALAN!"
  echo "===================================================="
  echo "  Dashboard : http://${lan_ip}:3000"
  echo "  Lokasi    : $INSTALL_DIR"
  echo "  CLI       : nyxnvr {status|logs|restart|stop|update|uninstall}"
  echo "===================================================="
}

do_update() {
  require_root
  local mode="${1:-auto}" # auto | --remote
  local src_root=""
  local bin_src=""
  local tmp_dir=""

  echo "===================================================="
  echo "  NYX NVR v2.0 (Go) — UPDATE"
  echo "===================================================="

  if [[ "$mode" != "--remote" ]]; then
    src_root="$(detect_src_root)"
    if [[ "$src_root" != "$INSTALL_DIR" ]] && bin_src="$(find_local_binary "$src_root")"; then
      echo "[INFO] Menggunakan binary lokal: $bin_src"
    else
      bin_src=""
    fi
  fi

  # Fallback: download latest arm64 release tarball from GitHub Releases
  if [[ -z "$bin_src" ]]; then
    command -v curl >/dev/null 2>&1 || { echo "[ERROR] curl dibutuhkan untuk remote update."; exit 1; }
    command -v tar  >/dev/null 2>&1 || { echo "[ERROR] tar dibutuhkan untuk remote update."; exit 1; }

    echo "[INFO] Mengambil rilis terbaru dari github.com/$REPO..."
    local dl_url
    dl_url="$(curl -fsSL "https://api.github.com/repos/${REPO}/releases" \
      | grep -oE '"browser_download_url":\s*"[^"]+linux-arm64\.tar\.gz"' \
      | head -n 1 | sed -E 's/.*"([^"]+)"$/\1/')"
    if [[ -z "$dl_url" ]]; then
      echo "[ERROR] Gagal menemukan asset linux-arm64.tar.gz di GitHub Releases."
      exit 1
    fi

    tmp_dir="$(mktemp -d)"
    trap '[[ -n "${tmp_dir:-}" ]] && rm -rf "$tmp_dir"' EXIT
    echo "[INFO] Download: $dl_url"
    curl -fL "$dl_url" -o "$tmp_dir/release.tar.gz"
    tar -xzf "$tmp_dir/release.tar.gz" -C "$tmp_dir"

    src_root="$tmp_dir"
    bin_src="$(find_local_binary "$src_root")" || {
      echo "[ERROR] Binary tidak ditemukan di dalam tarball rilis."
      exit 1
    }
  fi

  # Backup current binary for safe rollback
  if [[ -f "$INSTALL_DIR/nyxnvr-linux-arm64" ]]; then
    cp -f "$INSTALL_DIR/nyxnvr-linux-arm64" "$INSTALL_DIR/nyxnvr-linux-arm64.bak"
  fi

  if systemctl is-active --quiet "$SERVICE_NAME" 2>/dev/null; then
    systemctl stop "$SERVICE_NAME"
  fi

  sync_payload "$src_root" "$bin_src"
  write_service
  write_cli
  systemctl daemon-reload
  systemctl start "$SERVICE_NAME"
  sleep 2

  if systemctl is-active --quiet "$SERVICE_NAME"; then
    rm -f "$INSTALL_DIR/nyxnvr-linux-arm64.bak"
    echo "[OK] Update selesai! Service $SERVICE_NAME berjalan normal (data/models/storage aman)."
  else
    echo "[ERROR] Service gagal start setelah update! Melakukan rollback..."
    if [[ -f "$INSTALL_DIR/nyxnvr-linux-arm64.bak" ]]; then
      mv -f "$INSTALL_DIR/nyxnvr-linux-arm64.bak" "$INSTALL_DIR/nyxnvr-linux-arm64"
      systemctl start "$SERVICE_NAME" || true
    fi
    systemctl status "$SERVICE_NAME" --no-pager || true
    exit 1
  fi
}

do_uninstall() {
  require_root
  echo "===================================================="
  echo "  NYX NVR v2.0 (Go) — UNINSTALL"
  echo "===================================================="

  if systemctl list-unit-files | grep -q "^${SERVICE_NAME}.service"; then
    systemctl stop "$SERVICE_NAME" || true
    systemctl disable "$SERVICE_NAME" || true
    rm -f "$SERVICE_FILE"
    systemctl daemon-reload
  fi

  rm -f "$CLI_BIN"
  rm -f "$INSTALL_DIR/nyxnvr-linux-arm64" "$INSTALL_DIR/nyxnvr-linux-arm64.bak" "$INSTALL_DIR/deploy.sh"
  rm -rf "$INSTALL_DIR/src" "$INSTALL_DIR/scripts"

  read -r -p "Hapus juga database, model ONNX, dan seluruh rekaman di $INSTALL_DIR? [y/N]: " ans || ans="N"
  if [[ "$ans" =~ ^[Yy]$ ]]; then
    rm -rf "$INSTALL_DIR"
    echo "[OK] Seluruh file termasuk rekaman & database telah dihapus."
  else
    echo "[OK] Uninstalled. Data/model/rekaman tetap tersimpan di $INSTALL_DIR."
  fi
}

usage() {
  echo "Usage: sudo $0 {install|update [--remote]|uninstall}"
}

ACTION="${1:-}"
if [[ -z "$ACTION" && -t 0 ]]; then
  echo "===================================================="
  echo "  NYX NVR v2.0 (Go) — Deploy Manager"
  echo "===================================================="
  echo "  1) Install   (pasang service & CLI nyxnvr)"
  echo "  2) Update    (upgrade binary, data tetap aman)"
  echo "  3) Uninstall (hapus service & binary)"
  read -r -p "Pilih [1-3]: " choice
  case "$choice" in
    1) ACTION="install" ;;
    2) ACTION="update" ;;
    3) ACTION="uninstall" ;;
    *) echo "Dibatalkan."; exit 0 ;;
  esac
fi

case "$ACTION" in
  install)   do_install ;;
  update)    do_update "${2:-auto}" ;;
  uninstall) do_uninstall ;;
  *)         usage; exit 1 ;;
esac

