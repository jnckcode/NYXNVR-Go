# NYX NVR v2.0 (Go) — Deployment & Cutover Guide

## 1. Kompatibilitas Armbian (Bullseye & Bookworm)
| Target OS | GLIBC | Status |
|---|---|---|
| Armbian **Bullseye** (Debian 11) | `2.31` | Didukung (baseline build) |
| Armbian **Bookworm** (Debian 12) | `2.36` | Didukung (forward-compatible) |

- **1 Binary Rilis per Platform:** Mode **Pure-NVR vs AI** dipilih pengguna melalui **Web UI Settings (`ai_mode`: `pure_nvr` | `ai`)**, bukan build terpisah.
- Build rilis `CGO_ENABLED=1` **wajib** dilakukan pada baseline **Debian 11 Bullseye (`deploy/Dockerfile.armbian-bullseye`)** dan memverifikasi simbol GLIBC ≤ `2.31` menggunakan `build-armbian.sh check` atau `make verify-glibc`.
- Saat `ai_mode = "pure_nvr"`, `libonnxruntime.so` tidak di-load (0 MB ONNX RAM). Saat `ai_mode = "ai"` tetapi file `.so` atau `.onnx` belum ada, sistem *graceful fallback* ke `pure_nvr` tanpa crash.

## 2. Build Cepat
- **Windows:** `powershell -ExecutionPolicy Bypass -File apps/go-nvr/build-win.ps1`
- **Linux / Armbian (static dev):** `./apps/go-nvr/build-armbian.sh static`
- **Linux / Armbian (Bullseye CGO container):** `./apps/go-nvr/build-armbian.sh ai`
- **Verifikasi simbol GLIBC:** `./apps/go-nvr/build-armbian.sh check`

## 3. Cutover Checklist (Node.js v1.2.0 → Go v2.0)
1. Stop service Node.js lama (`npm run service:stop` atau `systemctl stop nyxnvr`).
2. Pastikan `data/nyx_nvr.db`, `models/`, `storage/`, dan `src/public/` ada di `/opt/NYXNVR/`.
3. Jalankan `systemctl enable --now nyxnvr-go` menggunakan `deploy/nyxnvr-go.service`.
4. Cek health: `curl http://localhost:3000/api/v1/health`.
5. Cek katalog model: `curl http://localhost:3000/api/v1/system/models`.
6. Verifikasi live stream MSE, rekaman segmen 60s, dan switch `ai_mode` di Web UI Settings.
7. Catat angka RAM RSS & CPU riil STB 24 jam ke `footprint.md` sebelum menghapus/mengarsipkan `src/` legacy.

