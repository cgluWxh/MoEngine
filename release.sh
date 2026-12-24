#!/bin/sh
# 发布 moe 和 moe-core：检查、跑测试、打标签并推送；GitHub Actions 看到 v* 标签后编译并发布 release。
#   ./release.sh patch|minor|major     按最新标签加一位（没有标签时从 v0.1.0 开始）
#   ./release.sh v1.2.3                指定版本
# 选项：--yes 不再确认；--skip-tests 跳过全部本地测试，包括 Windows（不建议）。
# 在 WSL 中会同时运行 Windows 测试（test-windows.sh），任何一项失败都不会打标签。
# 要先把改动提交好（这里不替你写提交信息），并且在 main 分支、和远端一致。
set -e
cd "$(dirname "$0")"

yes=""
skip=""
bump=""
for arg in "$@"; do
	case "$arg" in
		--yes) yes=1 ;;
		--skip-tests) skip=1 ;;
		patch | minor | major | v[0-9]*) bump="$arg" ;;
		*) echo "用法：./release.sh patch|minor|major|vX.Y.Z [--yes] [--skip-tests]" >&2; exit 2 ;;
	esac
done
[ -n "$bump" ] || { echo "用法：./release.sh patch|minor|major|vX.Y.Z [--yes] [--skip-tests]" >&2; exit 2; }

fail() { echo "$1" >&2; exit 1; }

[ "$(git branch --show-current)" = main ] || fail "要在 main 分支发布（现在在 $(git branch --show-current)）"
[ -z "$(git status --porcelain)" ] || { git status --short >&2; fail "还有没提交的改动，先提交（或 stash）"; }
git fetch --tags --quiet origin
[ "$(git rev-parse HEAD)" = "$(git rev-parse origin/main)" ] || {
	if git merge-base --is-ancestor origin/main HEAD; then
		fail "本地比 origin/main 多了提交，先 git push"
	fi
	fail "本地和 origin/main 不一致，先同步"
}

last="$(git tag --list 'v[0-9]*' --sort=-v:refname | head -n 1)"
case "$bump" in
	v*) next="$bump" ;;
	*)
		if [ -z "$last" ]; then
			next="v0.1.0"
		else
			ver="${last#v}"
			major="${ver%%.*}"; rest="${ver#*.}"
			minor="${rest%%.*}"; patch="${rest#*.}"; patch="${patch%%[!0-9]*}"
			case "$bump" in
				major) next="v$((major + 1)).0.0" ;;
				minor) next="v$major.$((minor + 1)).0" ;;
				patch) next="v$major.$minor.$((patch + 1))" ;;
			esac
		fi
		;;
esac
echo "$next" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$' || fail "版本号要像 v1.2.3：$next"
git rev-parse -q --verify "refs/tags/$next" >/dev/null && fail "标签 $next 已经存在"

echo "上一个版本：${last:-（没有）}"
echo "新版本：    $next"
echo "包含的提交："
if [ -n "$last" ]; then
	git log --oneline "$last"..HEAD
else
	git log --oneline -n 20
fi

if [ -z "$skip" ]; then
	echo "运行测试 ..."
	(cd core && go vet ./... && go test ./...)
	if [ -n "$WSL_DISTRO_NAME" ] && command -v cmd.exe >/dev/null; then
		./test-windows.sh
	else
		echo "不在 WSL 中，Windows 测试只由 GitHub Actions 运行"
	fi
fi

if [ -z "$yes" ]; then
	printf "打标签 %s 并推送到 origin？[y/N] " "$next"
	read -r answer
	case "$answer" in y | Y | yes) ;; *) echo "已取消"; exit 1 ;; esac
fi

git tag -a "$next" -m "$next"
git push origin "$next"
echo "已推送 $next。进度：https://github.com/cgluWxh/MoEngine/actions"
echo "发布完成后：moe update（或 install.sh）更新命令行，服务器上 moe-core update 后重启"
