#!/bin/sh
# 在独立最小 Go 模块中可重现地编译 cmd/browser-install，隔离主仓库 go.mod/go.sum
# 无关依赖变动，避免 Dockerfile.debian13 的 Playwright/Chromium 大层缓存失效。
set -eu

if [ "$#" -ne 2 ]; then
  echo "用法: $0 <repo_src_dir> <output_bin_path>" >&2
  exit 2
fi

src_dir=$1
output_bin=$2

if [ ! -f "$src_dir/go.mod" ] || [ ! -f "$src_dir/go.sum" ] || [ ! -d "$src_dir/cmd/browser-install" ]; then
  echo "源码目录缺少 go.mod、go.sum 或 cmd/browser-install: $src_dir" >&2
  exit 1
fi

case "$output_bin" in
  /*) abs_output=$output_bin ;;
  *) abs_output="$(pwd)/$output_bin" ;;
esac

iso_dir="$(mktemp -d)"
trap 'rm -rf "$iso_dir"' EXIT

mkdir -p "$iso_dir/cmd/browser-install" "$(dirname "$abs_output")"

copied=0
for go_file in "$src_dir"/cmd/browser-install/*.go; do
  if [ ! -f "$go_file" ]; then
    continue
  fi
  case "$go_file" in
    *_test.go) continue ;;
  esac
  cp "$go_file" "$iso_dir/cmd/browser-install/"
  copied=$((copied + 1))
done

if [ "$copied" -eq 0 ]; then
  echo "cmd/browser-install 目录下未找到非测试 Go 源文件" >&2
  exit 1
fi

deps_file="$iso_dir/deps.txt"
(
  cd "$src_dir"
  CGO_ENABLED=0 GOTOOLCHAIN=local go list -deps -f '{{if and .Module (not .Module.Main)}}{{.Module.Path}} {{.Module.Version}}{{end}}' ./cmd/browser-install
) | LC_ALL=C sort -u > "$deps_file"

if [ ! -s "$deps_file" ]; then
  echo "未能从 cmd/browser-install 解析出外部模块依赖" >&2
  exit 1
fi

go_major_minor="$(GOTOOLCHAIN=local go env GOVERSION | sed -E 's/^go([0-9]+\.[0-9]+).*/\1/')"
if [ -z "$go_major_minor" ]; then
  echo "未能解析当前 Go 工具链主次版本" >&2
  exit 1
fi

{
  printf 'module browser-install-isolated\n\ngo %s\n\nrequire (\n' "$go_major_minor"
  awk '{printf "\t%s %s\n", $1, $2}' "$deps_file"
  printf ')\n'
} > "$iso_dir/go.mod"

awk '
  NR == FNR {
    ver[$1] = $2
    next
  }
  ($1 in ver) && ($2 == ver[$1] || $2 == ver[$1] "/go.mod") {
    print
  }
' "$deps_file" "$src_dir/go.sum" > "$iso_dir/go.sum"

(
  cd "$iso_dir"
  CGO_ENABLED=0 GOTOOLCHAIN=local go build -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w -buildid=" -o "$abs_output" ./cmd/browser-install
)

chmod 0755 "$abs_output"
TZ=UTC touch -t 200001010000 "$abs_output"
