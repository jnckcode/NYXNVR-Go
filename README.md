# NYX NVR v2.0 — Go Backend (Monorepo)

Backend **NYX NVR** versi **Go (Golang)** yang ringan, deterministik, dan dirancang untuk berjalan **24/7 di perangkat low-spec** seperti **STB HG680-P / B860H (ARM64, RAM 2 GB)** maupun **Windows 10/11 (x64)**.

---

## Ringkasan Arsitektur

- **Single Ingestion — Multi Consumer:** 1 proses FFmpeg per kamera (`-c:v copy`, zero re-encode) membagi stream ke:
  1. **Storage Segmenter** — segmen MP4 (default 60 detik), indexing *zero-sweep* dari log stderr FFmpeg.
  2. **WebSocket Fan-Out Hub** — `/ws/live/{cameraId}` (binary fMP4 ke HTML5 MSE Player) dengan cache header **`ftyp+moov` murni** dan *bounded queue* **non-blocking slow-client drop**.
  3. **Conditional Stage 1 Motion Pipe (`pipe:3`)** — hanya aktif di Unix/Linux ketika `ai_mode = "ai"` **dan** `camera.ai_enabled = true`. Saat OFF, murni *remux passthrough*.
- **1 Binary Rilis — Runtime Toggle `ai_mode` by Setting:**
  - Pengguna memilih mode **`pure_nvr`** vs **`ai`** langsung lewat **Web UI Settings** (bukan build terpisah).
  - Saat `pure_nvr`, runner ONNX tidak di-load (**0 MB ONNX RAM**).
  - Saat `ai` tetapi `libonnxruntime.so` atau file `.onnx` belum tersedia, sistem **graceful fallback** ke `pure_nvr` tanpa crash.
- **Dukungan Dual-Model AI (FP32 Original & INT8 Quantized):**
  - Decoder pure-Go (`internal/ai/decoder.go`) mendeteksi bentuk tensor output secara otomatis:
    | Model | Presisi | Output Tensor | Mode Post-Processing |
    |---|---|---|---|
    | `yolov8n.onnx` | FP32 Original (~12.85 MB) | `[1, 84, 8400]` | Confidence filter + NMS |
    | `yolov8n_int8.onnx` | INT8 Quantized (~3.50 MB) | `[1, 84, 8400]` | Confidence filter + NMS |
    | `yolo26n.onnx` | FP32 Original | `[1, 300, 6]` (default) / `[1, 84, 8400]` | **NMS-free** (fallback NMS) |
    | `yolo26n_int8.onnx` | INT8 Quantized | `[1, 300, 6]` (default) / `[1, 84, 8400]` | **NMS-free** (fallback NMS) |
- **Kompatibilitas Penuh Armbian (Bullseye & Bookworm):**
  - Build `CGO_ENABLED=0` bersifat *static* (zero GLIBC dependency) — jalan di Bullseye & Bookworm.
  - Build rilis Full-AI (`CGO_ENABLED=1 -tags onnx`) wajib memakai baseline **Debian 11 Bullseye (`GLIBC 2.31`)** lewat `deploy/Dockerfile.armbian-bullseye` agar forward-compatible di **Armbian Bullseye (2.31) & Bookworm (2.36)**.
- **Zero-Config UI & Database Kompatibel:**
  - Memakai ulang frontend shared `src/public/` dan skema SQLite WAL **`data/nyx_nvr.db`** (`modernc.org/sqlite` pure-Go, `busy_timeout=5000`, `synchronous=NORMAL`, `MaxOpenConns=1`).

---

## Struktur Direktori

```text
apps/go-nvr/
├── go.mod                          # Modul Go + modernc.org/sqlite + gorilla/websocket
├── Makefile                        # Target build, build-arm64, build-arm64-ai, verify-glibc, test, vet
├── build-armbian.sh                # Builder & verifier simbol GLIBC <= 2.31 (Bullseye/Bookworm)
├── build-win.ps1                   # Helper 1-perintah Windows (vet + test + build)
├── cmd/nyxnvr/main.go              # Entrypoint bootstrap & graceful shutdown
├── deploy/
│   ├── Dockerfile.armbian-bullseye # Build reproducible Debian 11 Bullseye (GLIBC 2.31)
│   ├── nyxnvr-go.service           # Unit systemd STB HG680-P (MemoryMax=512M)
│   └── README.md                   # Panduan deployment & cutover v1.2.0 -> v2.0
└── internal/
    ├── config/config.go            # Resolusi path bersama monorepo (data/, models/, storage/, src/public/)
    ├── types/types.go              # Domain DTO (Camera, Recording, Event, Detection, ModelProfile)
    ├── db/                         # SQLite WAL, schema, CRUD repos & repo_test.go
    ├── core/                       # SettingsService, StreamManager, RetentionWorker, Discovery
    ├── ai/                         # Decoder (YOLOv8n/YOLO26n), MotionFilter+ROI, Letterbox, LoadGovernor, Engine
    ├── ws/hub.go                   # WebSocket fan-out hub (/ws/live/{cameraId}, /ws/events)
    ├── api/server.go               # HTTP stdlib server (Go 1.22+ ServeMux) & REST parity
    └── util/portfinder.go          # Auto-shift port saat konflik (3000 -> 3001 -> ...)
```

---

## Endpoint REST & WebSocket

- **Health & Telemetry:** `GET /api/v1/health`, `GET /api/v1/system/metrics`, `GET /api/v1/system/governor`
- **Kamera:** `GET/POST /api/v1/cameras`, `GET/PUT/DELETE /api/v1/cameras/{id}`, `PATCH /api/v1/cameras/{id}/toggle`, `PATCH /api/v1/cameras/{id}/toggle-ai`, `PUT /api/v1/cameras/{id}/roi`, `GET /api/v1/cameras/discover`
- **Settings:** `GET/PUT /api/v1/settings` (termasuk `ai_mode`: `pure_nvr` | `ai`, `ai_model_family`: `auto` | `yolov8n` | `yolo26n`)
- **Model AI:** `GET /api/v1/models`, `GET /api/v1/system/models`, `POST /api/v1/models/select`, `POST /api/v1/models/upload`
- **Rekaman & Event:** `GET /api/v1/recordings`, `GET /api/v1/recordings/{id}/stream` (HTTP Range), `GET /api/v1/events`, `GET /api/v1/events/{id}/snapshot`
- **Retensi:** `GET /api/v1/storage/retention-status`, `POST /api/v1/storage/purge`
- **WebSocket:** `ws://<host>:<port>/ws/live/{cameraId}`, `ws://<host>:<port>/ws/events`

---

## Build, Test & Deploy

### Windows
```powershell
powershell -ExecutionPolicy Bypass -File apps/go-nvr/build-win.ps1
```

### Linux / Armbian (1 Script: Install, Update & Uninstall)
```bash
tar -xzf nyxnvr-v2.0.x-linux-arm64.tar.gz
chmod +x deploy.sh nyxnvr-linux-arm64
sudo ./deploy.sh install    # atau jalankan tanpa argumen untuk menu interaktif
```
Setelah terpasang, kelola service dengan `nyxnvr status | logs | restart | stop | update | uninstall`.

### Linux / Armbian (Build ARM64 dari Source)
```bash
./apps/go-nvr/build-armbian.sh static   # Pure-NVR static ARM64 (zero GLIBC)
./apps/go-nvr/build-armbian.sh ai       # Bullseye CGO container (GLIBC <= 2.31)
./apps/go-nvr/build-armbian.sh check    # Verifikasi simbol GLIBC
```

### Status Pengujian & Phase
- **Phase 0–4:** Selesai (`go vet ./...` PASS, `go test -v ./...` **13/13 PASS**, cross-build Windows & ARM64 PASS).
- **Phase 5:** Aset packaging (`Dockerfile.armbian-bullseye`, `nyxnvr-go.service`, `build-win.ps1`, `deploy/README.md`) selesai.
- **Sisa Validasi Hardware:** Attachment `libonnxruntime.so` ARM64 (GLIBC 2.31 Bullseye) pada `internal/ai/runner_onnx.go`, uji 24/7 di STB HG680-P fisik, dan opsional menambahkan file `yolo26n.onnx` / `yolo26n_int8.onnx` ke `models/`.

---

## Target Resource Budget (STB HG680-P, RAM 2 GB)

| Kondisi | Node.js v1.2.0 (Ref) | Go v2.0 (Target) |
|---|---|---|
| Base HTTP + SQLite WAL | ~45–65 MB RSS | **~10–20 MB RSS** |
| Recording 1 Kamera (AI OFF) | ~75–95 MB RSS | **~25–45 MB RSS** |
| AI Stage 2 (INT8, single-thread) | ~210–290 MB RSS | **~160–240 MB RSS** |
| Peak System | ~260–320 MB RSS | **~200–270 MB RSS** |

---

## Lisensi
MIT License © 2026 NYX NVR & jnckcode.
