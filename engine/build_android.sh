#!/usr/bin/env bash
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OUT_SO="${SCRIPT_DIR}/../app/src/main/jniLibs/arm64-v8a/libbionicforge.so"
mkdir -p "$(dirname "${OUT_SO}")"
cd "${SCRIPT_DIR}"
export GOOS=android
export GOARCH=arm64
export GOARM64=v8.0
export CGO_ENABLED=1
export CC="${CC:-aarch64-linux-android-clang}"
go build -mod=vendor -trimpath -ldflags="-s -w" -o "${OUT_SO}" ./cmd/bionicforge
ls -lh "${OUT_SO}"
