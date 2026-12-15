#!/usr/bin/env bash
# Builds vgw for the X96 Mini (Amlogic S905W, aarch64) and other targets.
# Pure-Go build: no NDK required, no glibc dependency (static, Bionic-safe).
set -euo pipefail
cd "$(dirname "$0")/.."

LDFLAGS="-s -w"
mkdir -p build

echo "== android/arm64 (X96 Mini, 64-bit) =="
CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -trimpath -ldflags "$LDFLAGS" -o build/vgw-android-arm64 ./cmd/vgw

echo "== android/arm (32-bit, armeabi-v7a; built as static linux/arm7 — runs on Bionic) =="
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags "$LDFLAGS" -o build/vgw-android-arm ./cmd/vgw

echo "== linux/arm64 (Termux/proot) =="
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$LDFLAGS" -o build/vgw-linux-arm64 ./cmd/vgw

echo "== host =="
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$LDFLAGS" -o build/vgw-linux-amd64 ./cmd/vgw

ls -la build/
