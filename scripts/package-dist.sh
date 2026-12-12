#!/bin/bash
# Build the distributable macOS artifacts (zip + DMG) around the signed app bundle.
#
# Usage:
#   scripts/package-dist.sh            # artifacts into dist/go-<version>/
#   scripts/package-dist.sh --out DIR  # artifacts into DIR
#   scripts/package-dist.sh --check    # build and verify in a temp dir; gate mode
#
# Verification chain (any failure exits nonzero):
#   1. scripts/package-app.sh builds the version-stamped, ad-hoc signed .app;
#   2. ditto creates the zip preserving bundle attributes;
#   3. hdiutil creates the UDZO DMG with a drag-to-Applications layout;
#   4. unzip -t plus a codesign --verify --strict on the extracted copy;
#   5. hdiutil verify checksums and imageinfo confirm the DMG format;
#   6. the release manifest is written from the artifacts themselves and then
#      verified by re-reading them, so a rename can no longer make the update
#      endpoint answer 404 silently (see docs/spec/待决项对照.md section 5).
set -euo pipefail

usage() {
    echo "Usage: $0 [--check | --out DIRECTORY]" >&2
    exit 2
}

check_only=no
output_dir=
case "$#:$*" in
    0:) ;;
    1:--check) check_only=yes ;;
    2:--out*) output_dir="$2"; [ -n "$output_dir" ] || usage ;;
    *) usage ;;
esac

if [ "$(uname -s)" != Darwin ]; then
    echo "macOS is required to build the distribution artifacts." >&2
    exit 1
fi

repo="$(cd "$(dirname "$0")/.." && pwd -P)"
version="$(< "$repo/VERSION")"
if [[ ! "$version" =~ ^[0-9]+[.][0-9]+[.][0-9]+$ ]]; then
    echo "版本错误：VERSION 必须是三段式数字版本。" >&2
    exit 1
fi

app_script="${AGENTISLAND_PACKAGE_APP:-$repo/scripts/package-app.sh}"
arch="$(uname -m)"
bundle_name="AgentIsland.app"
zip_name="AgentIsland-$version-$arch.zip"
dmg_name="AgentIsland-$version-$arch.dmg"

if [ "$check_only" = yes ]; then
    staging="$(mktemp -d "${TMPDIR:-/tmp}/agentisland-dist.XXXXXX")"
else
    output_dir="${output_dir:-$repo/dist/go-$version}"
    mkdir -p -- "$output_dir"
    output_dir="$(cd -- "$output_dir" && pwd -P)"
    for artifact in "$output_dir/$bundle_name" "$output_dir/$zip_name" "$output_dir/$dmg_name"; do
        if [ -e "$artifact" ] || [ -L "$artifact" ]; then
            echo "产物已存在：${artifact}。请用 --out 指定新目录。" >&2
            exit 1
        fi
    done
    staging="$(mktemp -d "$output_dir/.agentisland-dist.XXXXXX")"
fi
cleanup() { rm -rf -- "$staging"; }
trap cleanup EXIT
trap "exit 130" INT
trap "exit 143" TERM

echo "==> [1/4] 生成已签名的应用包"
# The app build runs as a child with `set -e` in force, so a failure here would
# otherwise exit with no output at all -- the reason lives in the child's stderr
# and a bare nonzero exit is indistinguishable from the five later checks. Name
# the step and pass the child's output through before giving up.
if ! "$app_script" --out "$staging"; then
    echo "应用包构建失败：scripts/package-app.sh 返回非零（上方是其输出）。" >&2
    exit 1
fi
app="$staging/AgentIsland.app"
if [ ! -d "$app" ]; then
    echo "产物缺失：应用包未生成。" >&2
    exit 1
fi

echo "==> [2/4] 打包 zip（保留 bundle 属性）"
ditto -c -k --sequesterRsrc --keepParent "$app" "$staging/$zip_name"

echo "==> [3/4] 制作 DMG（拖入 Applications 布局）"
layout="$staging/dmg-root"
mkdir -p "$layout"
cp -R "$app" "$layout/"
ln -s /Applications "$layout/Applications"
hdiutil create -volname "AgentIsland $version" -srcfolder "$layout" -format UDZO -o "$staging/$dmg_name"

echo "==> [4/4] 校验分发包"
if ! unzip -t "$staging/$zip_name" >/dev/null; then
    echo "分发产物损坏：zip 完整性校验失败。" >&2
    exit 1
fi
extracted="$staging/zip-check"
mkdir -p "$extracted"
unzip -q "$staging/$zip_name" -d "$extracted"
if ! codesign --verify --strict "$extracted/AgentIsland.app" 2>/dev/null; then
    echo "签名损坏：zip 解包后 codesign --verify 未通过。" >&2
    exit 1
fi
if ! hdiutil verify "$staging/$dmg_name" >/dev/null; then
    echo "分发产物损坏：dmg 校验和未通过。" >&2
    exit 1
fi
dmg_format="$(hdiutil imageinfo -format "$staging/$dmg_name")"
if [ "$dmg_format" != UDZO ]; then
    echo "格式错误：dmg 实际格式 $dmg_format 不是 UDZO。" >&2
    exit 1
fi

echo "==> [5/5] 生成并核对更新清单"
manifest_endpoint="${AGENTISLAND_UPDATE_ENDPOINT:-https://github.com/bitterSmilezzz/AgentIsland/releases/latest/download/latest.json}"
go -C "$repo/go-core" run ./cmd/manifest-check write \
    -dir "$staging" -version "$version" -endpoint "$manifest_endpoint" \
    -platform "darwin/$arch=$zip_name" -platform "darwin/$arch-dmg=$dmg_name"
go -C "$repo/go-core" run ./cmd/manifest-check verify -dir "$staging"

if [ "$check_only" = yes ]; then
    echo "分发产物校验通过：AgentIsland $version ($arch)"
    exit 0
fi
mv -- "$staging/$bundle_name" "$staging/$zip_name" "$staging/$dmg_name" "$staging/latest.json" "$output_dir/"
echo "打包完成：$output_dir/$zip_name"
echo "打包完成：$output_dir/$dmg_name"
echo "打包完成：$output_dir/latest.json"
