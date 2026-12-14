#!/bin/bash
# Build and verify a local macOS application bundle.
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
    2:--out\ *) output_dir="$2"; [ -n "$output_dir" ] || usage ;;
    *) usage ;;
esac

if [ "$(uname -s)" != Darwin ]; then
    echo "macOS is required to build the AgentIsland application bundle." >&2
    exit 1
fi

repo="$(cd "$(dirname "$0")/.." && pwd -P)"
version="$(< "$repo/VERSION")"
if [[ ! "$version" =~ ^[0-9]+[.][0-9]+[.][0-9]+$ ]]; then
    echo "版本错误：VERSION 必须是三段式数字版本。" >&2
    exit 1
fi
icon="${AGENTISLAND_PACKAGE_ICON:-$repo/go-desktop/build/icon.icns}"
if [ ! -f "$icon" ]; then
    echo "图标缺失：$icon" >&2
    exit 1
fi

# Match the Go toolchain baseline and the native linker deployment target.
minimum_macos=13.0
bundle_name=AgentIsland.app
if [ "$check_only" = yes ]; then
    staging="$(mktemp -d "${TMPDIR:-/tmp}/agentisland-package.XXXXXX")"
else
    output_dir="${output_dir:-$repo/dist/go-$version}"
    mkdir -p -- "$output_dir"
    output_dir="$(cd -- "$output_dir" && pwd -P)"
    target="$output_dir/$bundle_name"
    if [ -e "$target" ] || [ -L "$target" ]; then
        echo "产物已存在：${target}。请用 --out 指定新目录。" >&2
        exit 1
    fi
    staging="$(mktemp -d "$output_dir/.agentisland-package.XXXXXX")"
fi
cleanup() { rm -rf -- "$staging"; }
trap cleanup EXIT
trap "exit 130" INT
trap "exit 143" TERM

# Build from a private copy so UI staging cannot reuse or alter the checkout cache.
build="$staging/source"
mkdir -p "$build/scripts" "$build/app" "$build/go-desktop"
cp -R "$repo/go-core" "$build/go-core"
cp -R "$repo/go-desktop/cmd" "$repo/go-desktop/internal" "$build/go-desktop/"
cp "$repo/go-desktop/go.mod" "$repo/go-desktop/go.sum" "$build/go-desktop/"
cp -R "$repo/app/ui" "$build/app/ui"
cp "$repo/scripts/stage-go-ui.sh" "$build/scripts/"
sh "$build/scripts/stage-go-ui.sh"

bundle="$staging/$bundle_name"
contents="$bundle/Contents"
binary="$contents/MacOS/agentisland"
mkdir -p "$contents/MacOS" "$contents/Resources"
arch="$(go env GOHOSTARCH)"
deployment_flag="-mmacosx-version-min=$minimum_macos"
GOWORK=off GOOS=darwin GOARCH="$arch" CGO_ENABLED=1 MACOSX_DEPLOYMENT_TARGET="$minimum_macos" \
    CGO_CFLAGS="-O2 -g $deployment_flag" CGO_CPPFLAGS="$deployment_flag" \
    CGO_LDFLAGS="-O2 -g $deployment_flag" \
    go -C "$build/go-desktop" build -mod=readonly -trimpath -buildvcs=false -tags production \
    -ldflags "-s -w -X main.packageVersion=$version -extldflags=-mmacosx-version-min=$minimum_macos" \
    -o "$binary" ./cmd/agentisland

cp "$icon" "$contents/Resources/icon.icns"
printf "APPL????" > "$contents/PkgInfo"
plist="$contents/Info.plist"
cat > "$plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleDevelopmentRegion</key><string>zh_CN</string>
    <key>CFBundleDisplayName</key><string>AgentIsland</string>
    <key>CFBundleExecutable</key><string>agentisland</string>
    <key>CFBundleIconFile</key><string>icon.icns</string>
    <key>CFBundleIdentifier</key><string>dev.agentisland.go</string>
    <key>CFBundleInfoDictionaryVersion</key><string>6.0</string>
    <key>CFBundleName</key><string>AgentIsland</string>
    <key>CFBundlePackageType</key><string>APPL</string>
    <key>CFBundleShortVersionString</key><string>$version</string>
    <key>CFBundleVersion</key><string>$version</string>
    <key>LSMinimumSystemVersion</key><string>$minimum_macos</string>
    <key>NSHighResolutionCapable</key><true/>
    <key>NSPrincipalClass</key><string>NSApplication</string>
</dict>
</plist>
PLIST
plutil -lint "$plist"
for key in CFBundleShortVersionString CFBundleVersion; do
    if [ "$(plutil -extract "$key" raw -o - "$plist")" != "$version" ]; then
        echo "版本错误：$key 与 VERSION 不一致。" >&2
        exit 1
    fi
done
if ! codesign --force --sign - "$bundle"; then
    echo "签名失败：codesign --sign。" >&2
    exit 1
fi
if ! codesign --verify --strict "$bundle"; then
    echo "签名校验失败：codesign --verify。" >&2
    exit 1
fi
# --verify --strict only proves the signature is *valid*; it says nothing about
# WHICH identity signed it. This build has no Developer ID, and README states
# plainly that the artifact is ad-hoc signed and not notarized -- but nothing
# checked either claim. Signing with a real identity would change what the user
# sees on first launch (Gatekeeper) and would still pass --verify above, so the
# difference has to be asserted rather than described.
signature_info="$(codesign -dv "$bundle" 2>&1 || true)"
case "$signature_info" in
    *Signature=adhoc*) ;;
    *) echo "签名类型错误：本构建只做 ad-hoc 签名（Developer ID 与公证未接入）。" >&2; exit 1 ;;
esac
# Notarization leaves a stapled ticket; this build must not claim to have one.
# `stapler validate` exits nonzero when nothing is stapled, which is the
# expected state here -- so a SUCCESS means somebody notarized this artifact
# without updating the documented limitation.
if xcrun stapler validate "$bundle" >/dev/null 2>&1; then
    echo "公证状态错误：本构建的产物不应已公证（Developer ID 与公证未接入）。" >&2
    exit 1
fi
if [ "$("$binary" --version)" != "agentisland $version (packaged)" ]; then
    echo "版本错误：打包二进制缺少版本戳或版本与 VERSION 不一致。" >&2
    exit 1
fi

if [ "$check_only" = yes ]; then
    echo "打包校验通过：AgentIsland $version, $arch"
    exit 0
fi
# The move stays on one filesystem. -n preserves any target that appeared during the build.
mv -n -- "$bundle" "$output_dir/"
if [ -d "$bundle" ]; then
    echo "产物已存在：${target}。请用 --out 指定新目录。" >&2
    exit 1
fi
echo "打包完成：$target"
