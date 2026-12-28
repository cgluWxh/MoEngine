#!/bin/bash
# 在 WSL 中编译 Windows 版测试，并在本机 Windows 上真正运行。范围和 release.yml 的 windows-lite 一致。
#   ./test-windows.sh                              全部
#   ./test-windows.sh -test.run TestHostGrant      参数原样传给测试程序
# 临时目录用 8.3 短路径（如 MOE-TE~1），和 GitHub 的 RUNNER~1 一样，能暴露路径写法不一致的问题。
set -euo pipefail
cd "$(dirname "$0")/core"
packages=(./cmd/moe ./internal/cli ./internal/shell ./internal/lite/...)

command -v cmd.exe >/dev/null && command -v wslpath >/dev/null || {
	echo "需要在 WSL 中运行，并启用 Windows 互操作" >&2
	exit 1
}
export CGO_ENABLED=0
temp=$(cd /mnt/c && cmd.exe /d /c 'echo %TEMP%' 2>/dev/null | tr -d '\r')
work=$(mktemp -d "$(wslpath -u "$temp")/moe-tests-XXXXXX")
trap 'rm -rf "$work"' EXIT
mkdir "$work/bin" "$work/temporary files"

GOOS=windows go vet "${packages[@]}"
GOOS=windows go test -c -o "$work/bin/" "${packages[@]}"
# 测试以各自的包目录为当前目录，会读 testdata 和源文件。
rsync -a --exclude=webdist cmd internal "$work/"

short=$(cd "$work/temporary files" && cmd.exe /d /c 'for %I in (.) do @echo %~sI' 2>/dev/null | tr -d '\r')
case "$short" in
	*~*) ;;
	*) echo "注意：此磁盘没有启用 8.3 短文件名，短路径问题测不出来" ;;
esac

# TestWindowsLite 要用真实的 4533 端口，不和正在运行的 zergit 抢。
zergit=1
if ss -ltnH 'sport = :4533' | grep -q . || (cd /mnt/c && netstat.exe -an | grep -q ':4533 .*LISTENING'); then
	zergit=
	echo "注意：4533 端口正在使用（多半是 moe zergit），跳过 TestWindowsLite"
fi

names=() pids=()
for package in $(GOOS=windows go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' "${packages[@]}"); do
	path=${package#moengine/core/}
	name=${path//\//_}
	(
		cd "$work/$path"
		TEMP=$short TMP=$short MOE_TEST_ZERGIT=$zergit WSLENV=TEMP:TMP:MOE_TEST_ZERGIT \
			"$work/bin/${path##*/}.test.exe" -test.timeout=5m "$@"
	) </dev/null >"$work/$name.log" 2>&1 &
	names+=("$name") pids+=($!)
done
failed=0
for i in "${!pids[@]}"; do
	if wait "${pids[$i]}"; then
		echo "ok    windows  ${names[$i]//_//}"
	else
		failed=1
		echo "FAIL  windows  ${names[$i]//_//}"
		tr -d '\r' <"$work/${names[$i]}.log"
	fi
done
exit $failed
