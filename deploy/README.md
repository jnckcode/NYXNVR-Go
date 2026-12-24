# NYX NVR v2.0 (Go) — Deployment & Cutover Guide

## 1. Install / Update / Uninstall Otomatis di Linux & Armbian (1 Script)
Setelah mengekstrak `nyxnvr-v2.0.x-linux-arm64.tar.gz`:
```bash
chmod +x deploy.sh nyxnvr-linux-arm64
sudo ./deploy.sh install    # Install + cek FFmpeg + aktifkan systemd service
sudo ./deploy.sh update     # Update binary (lokal atau auto-download GitHub Releases) + rollback otomatis
sudo ./deploy.sh uninstall  # Hapus service (opsi simpan/hapus data)
```
Atau jalankan `sudo ./deploy.sh` tanpa argumen untuk membuka menu interaktif.

Setelah terpasang, kelola langsung via CLI shortcut **`nyxnvr`**:
```bash
nyxnvr status      # Cek status service
nyxnvr logs        # Lihat log live
nyxnvr restart     # Restart service
nyxnvr stop        # Hentikan service
sudo nyxnvr update     # Update dari rilis terbaru GitHub
sudo nyxnvr uninstall
```

## 2. Kompatibilitas Armbian (Bullseye & Bookworm)
| Target OS | GLIBC | Status |
|---|---|---|
| Armbian **Bullseye** (Debian 11) | `2.31` | Didukung |
| Armbian **Bookworm** (Debian 12) | `2.36` | Didukung |

- **1 Binary Rilis per Platform:** Mode **Pure-NVR vs AI** dipilih pengguna melalui **Web UI Settings (`ai_mode`: `pure_nvr` | `ai`)**, bukan build terpisah.
- Build `CGO_ENABLED=0` bersifat *static* (zero GLIBC dependency) — jalan langsung di Bullseye & Bookworm.
- Build rilis `CGO_ENABLED=1 -tags onnx` wajib dilakukan pada baseline **Debian 11 Bullseye (`deploy/Dockerfile.armbian-bullseye`)** agar simbol GLIBC ≤ `2.31`.

## 3. Build Cepat
- **Windows:** `powershell -ExecutionPolicy Bypass -File apps/go-nvr/build-win.ps1`
- **Linux / Armbian (static):** `./apps/go-nvr/build-armbian.sh static`
- **Linux / Armbian (Bullseye CGO container):** `./apps/go-nvr/build-armbian.sh ai`
- **Verifikasi simbol GLIBC:** `./apps/go-nvr/build-armbian.sh check`

## 4. Cutover dari Node.js v1.2.0
1. Stop service Node.js lama (`npm run service:stop` atau `systemctl stop nyxnvr`).
2. Jalankan `sudo ./deploy.sh install` dari tarball Go v2.0.
3. Opsional salin database & rekaman lama ke `/opt/nyxnvr/data/nyx_nvr.db` dan `/opt/nyxnvr/storage/`.
4. Cek health: `curl http://localhost:3000/api/v1/health`.
5. Cek katalog model: `curl http://localhost:3000/api/v1/system/models`.
