# NYX NVR Go Rewrite — Build & Verification Targets
# Armbian Compatibility Policy:
# - Pure-NVR (CGO_ENABLED=0): static binary, zero GLIBC dependency (Bullseye & Bookworm)
# - Full-AI  (CGO_ENABLED=1 -tags onnx): MUST be built on Debian 11 Bullseye (GLIBC 2.31)
#   so it runs natively on BOTH Bullseye (GLIBC 2.31) and Bookworm (GLIBC 2.36+).

APP_NAME := nyxnvr
BIN_DIR  := bin

.PHONY: build run test vet clean build-arm64 build-arm64-ai build-win verify-glibc

build:
	go build -trimpath -ldflags="-s -w" -o $(BIN_DIR)/$(APP_NAME) ./cmd/nyxnvr

# Static ARM64 binary (zero GLIBC dependency) — works on Armbian Bullseye & Bookworm
build-arm64:
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o $(BIN_DIR)/$(APP_NAME)-linux-arm64 ./cmd/nyxnvr

# CGO ARM64 AI binary — run inside Debian 11 (Bullseye, GLIBC 2.31) container/host
# Ensures compatibility with BOTH Armbian Bullseye (2.31) and Bookworm (2.36).
build-arm64-ai:
	GOOS=linux GOARCH=arm64 CGO_ENABLED=1 go build -tags onnx -trimpath -ldflags="-s -w" -o $(BIN_DIR)/$(APP_NAME)-linux-arm64-ai ./cmd/nyxnvr

build-win:
	GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o $(BIN_DIR)/$(APP_NAME).exe ./cmd/nyxnvr

# Check highest required GLIBC symbol version on Linux ARM64 binaries
verify-glibc:
	@if command -v objdump >/dev/null 2>&1; then \
		echo "Checking max GLIBC symbol required in $(BIN_DIR)/..."; \
		for f in $(BIN_DIR)/$(APP_NAME)-linux-arm64*; do \
			[ -f "$$f" ] || continue; \
			echo "==> $$f"; \
			objdump -T "$$f" 2>/dev/null | grep -oE 'GLIBC_[0-9]+\.[0-9]+' | sort -Vu | tail -n 5 || echo "    (static binary / no GLIBC dependency)"; \
		done; \
	else \
		echo "objdump not found; run on Linux or install binutils."; \
	fi

run:
	go run ./cmd/nyxnvr

test:
	go test -v ./...

vet:
	go vet ./...

clean:
	rm -rf $(BIN_DIR)
