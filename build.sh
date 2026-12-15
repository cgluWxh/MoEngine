#!/bin/sh
# 构建前端（web/），再编译 moe-core 和 moe。
#   ./build.sh            本机
#   ./build.sh arm64      同时编译 linux/arm64（服务器用）
# 前端产物进 core/internal/platform/webdist，由 go:embed 打进 moe-core；前端和 CPU 架构无关，只构建一次。
set -e
cd "$(dirname "$0")"

(cd web && yarn install --frozen-lockfile && yarn build)

cd core
mkdir -p bin
go build -o bin/moe-core ./cmd/moe-core
go build -o bin/moe ./cmd/moe
if [ "$1" = "arm64" ]; then
	for p in moe-core moe; do
		CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o "bin/$p-linux-arm64" "./cmd/$p"
	done
fi
ls -la bin
