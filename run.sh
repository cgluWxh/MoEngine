#!/bin/sh
# 在本机构建并运行（本地测试用）。
#   ./run.sh                构建前端和 moe-core、moe，然后在本机运行 moe-core（根目录是仓库根）
#   ./run.sh zergit           构建并运行 moe zergit
#   ./run.sh fmt            格式化 Go 和前端源码
#   ./run.sh test           运行 Go 和前端的检查与测试；在 WSL 中同时运行 Windows 测试
#   ./run.sh test-windows   只运行 Windows 测试（在 WSL 中，不需要在 Windows 装 Go），见 test-windows.sh
#   ./run.sh build          只构建（bin/moe-core、bin/moe）
#   ./run.sh build arm64    同时交叉编译 linux/arm64（服务器用）；./run.sh arm64 是同样的意思（旧 build.sh 的写法）
# 运行时多余的参数原样传给 moe-core，例如 ./run.sh --listen 127.0.0.1:4600。
# 本地默认 --channel-polling=false，避免用线上数据的副本测试时抢走线上机器人的消息；要开就自己传 --channel-polling=true。
set -e
cd "$(dirname "$0")"
root="$(pwd)"

# 前端和 CPU 架构无关，只构建一次；产物进 core/internal/console/webdist，由 go:embed 打进 moe 和 moe-core。
web() {
	(cd web && yarn install --frozen-lockfile && yarn build)
}

# 版本号：git describe（没有标签就是 dev）。正式发布走 release.sh 和 GitHub Actions。
build() {
	version="$(git describe --tags --always --dirty 2>/dev/null || echo dev)"
	ldflags="-X moengine/core/internal/version.Version=$version"
	web
	cd core
	mkdir -p bin
	go build -ldflags="$ldflags" -o bin/moe-core ./cmd/moe-core
	go build -ldflags="$ldflags" -o bin/moe ./cmd/moe
	if [ "$1" = "arm64" ]; then
		for p in moe-core moe; do
			CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w $ldflags" -o "bin/$p-linux-arm64" "./cmd/$p"
		done
	fi
	ls -la bin
	cd "$root"
}

case "${1:-run}" in
	fmt)
		(cd core && go fmt ./...)
		(cd web && yarn install --frozen-lockfile && yarn format)
		;;
	test)
		(cd core && go vet ./... && go test ./...)
		(cd web && yarn install --frozen-lockfile && yarn format:check && yarn lint && yarn typecheck && yarn test)
		if [ -n "$WSL_DISTRO_NAME" ] && command -v cmd.exe >/dev/null; then
			./test-windows.sh
		fi
		;;
	test-windows)
		shift
		./test-windows.sh "$@"
		;;
	build)
		build "$2"
		;;
	zergit)
		build >/dev/null
		shift
		exec core/bin/moe zergit "$@"
		;;
	arm64)
		build arm64
		;;
	run | -*)
		[ "${1:-}" = run ] && shift
		build >/dev/null
		extra="--channel-polling=false"
		for arg in "$@"; do
			case "$arg" in --channel-polling*) extra="" ;; esac
		done
		echo "运行 moe-core（根目录 $root），Ctrl+C 退出"
		exec core/bin/moe-core --root "$root" $extra "$@"
		;;
	*)
		echo "用法：./run.sh [run|zergit|fmt|test|build [arm64]|arm64] [moe-core 的参数]" >&2
		exit 2
		;;
esac
