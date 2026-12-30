#!/bin/sh
# pin-macos-min.sh —— 把「最低 macOS 版本」钉成 13.0，且可重复执行。
#
# 为什么需要它：`wails3 update build-assets` 生成的 Info.plist 里
# LSMinimumSystemVersion 是**硬编码 12.0.0**（CLI 没有对应 flag），
# 而 Go 1.27 的工具链 object 是按 13.0 编的 —— 两者不一致时链接器每次都警告：
#   ld: warning: object file ... built for newer 'macOS' version (13.0) than being linked (12.0)
#
# 与其天天看这条噪音、并在"声称支持 12.x"上自欺，不如统一到 13.0：
# 声明（plist）、编译目标（CGO flags / DEPLOYMENT_TARGET）三方对齐。
#
# 用法：由 `wails3 task common:update:build-assets` 自动调用，也可手动 `sh scripts/pin-macos-min.sh`
set -eu
cd "$(dirname "$0")/.."

MIN=13.0

# 1) 两个 plist 的 LSMinimumSystemVersion
for f in build/darwin/Info.plist build/darwin/Info.dev.plist; do
    [ -f "$f" ] || continue
    # 只替换紧跟 <key>LSMinimumSystemVersion</key> 的那个 <string>
    /usr/bin/perl -0pi -e "s{(<key>LSMinimumSystemVersion</key>\s*<string>)[^<]*(</string>)}{\${1}${MIN}.0\${2}}g" "$f"
done

# 2) Taskfile 里的编译目标（CGO flags 与部署目标必须同一版本）
T=build/darwin/Taskfile.yml
if [ -f "$T" ]; then
    /usr/bin/sed -i '' -E "s/-mmacosx-version-min=[0-9.]+/-mmacosx-version-min=${MIN}/g; s/(MACOSX_DEPLOYMENT_TARGET: \")[0-9.]+/\1${MIN}/g" "$T"
fi

echo "pinned macOS minimum to ${MIN}（plist ×2 + Taskfile）"
