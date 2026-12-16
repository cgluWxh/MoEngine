#!/bin/sh
# 安装 moe 命令行：
#   curl -fsSL https://raw.githubusercontent.com/cgluWxh/MoEngine/main/install.sh | sh
# 装最新的 GitHub release 到 ~/.local/bin（MOE_INSTALL_DIR 可改）；MOE_VERSION=v0.1.0 装指定版本。
# 之后用 moe update 更新。
set -eu

repo="cgluWxh/MoEngine"
dir="${MOE_INSTALL_DIR:-$HOME/.local/bin}"

case "$(uname -s)" in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) echo "不支持的系统：$(uname -s)（Windows 请在 WSL 里安装）" >&2; exit 1 ;;
esac
case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) echo "不支持的架构：$(uname -m)" >&2; exit 1 ;;
esac
if [ -n "${MOE_DOWNLOAD_BASE:-}" ]; then
	base="$MOE_DOWNLOAD_BASE" # 镜像或测试用
elif [ -n "${MOE_VERSION:-}" ]; then
	base="https://github.com/$repo/releases/download/$MOE_VERSION"
else
	base="https://github.com/$repo/releases/latest/download"
fi
if [ "$os" = darwin ] && [ "$arch" = amd64 ]; then
	echo "不再发布 Intel Mac 的版本" >&2
	exit 1
fi
file="moe_${os}_${arch}.tar.gz"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

echo "下载 $file ..."
curl -fsSL "$base/$file" -o "$tmp/$file"
curl -fsSL "$base/checksums.txt" -o "$tmp/checksums.txt"

want="$(grep " $file\$" "$tmp/checksums.txt" | cut -d' ' -f1)"
if [ -z "$want" ]; then
	echo "checksums.txt 里没有 $file" >&2
	exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
	got="$(sha256sum "$tmp/$file" | cut -d' ' -f1)"
else
	got="$(shasum -a 256 "$tmp/$file" | cut -d' ' -f1)"
fi
if [ "$got" != "$want" ]; then
	echo "校验失败，没有安装" >&2
	exit 1
fi

tar -xzf "$tmp/$file" -C "$tmp" moe
mkdir -p "$dir"
mv "$tmp/moe" "$dir/moe.new"
chmod 755 "$dir/moe.new"
mv "$dir/moe.new" "$dir/moe"

echo "已安装 $("$dir/moe" version | head -n 1) 到 $dir/moe"
case ":$PATH:" in
	*":$dir:"*) ;;
	*) echo "注意：$dir 不在 PATH 里，加一行到 shell 配置：export PATH=\"$dir:\$PATH\"" ;;
esac
echo "下一步：moe login <平台地址>；AI 助手先运行 moe guide"
