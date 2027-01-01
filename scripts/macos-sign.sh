#!/bin/bash
# macos-sign.sh —— 用固定本地证书给 .app 签名（macOS 打包收尾）。
#
# 为什么不用 adhoc（codesign --sign -）：
#   adhoc 签名没有证书，macOS 的 TCC（辅助功能 / 屏幕录制）授权是按 CDHash 记的，
#   每次重新打包二进制哈希都变 → 授权失效，用户得把 LanLink 在辅助功能里删掉重勾。
#   固定证书签名的 designated requirement 是「identifier + 证书根哈希」，
#   换一份新二进制重新签，DR 仍是同一条 → 重新打包不掉授权。
#
# 证书：「LanLink Local Signer」（自签名，10 年，codeSigning 扩展密钥用法），
#   放在当前用户的登录钥匙串里（`security find-identity -p codesigning` 能看到）。
#   换机器 / 钥匙串被清时的导入方式见项目根 .hermes.md「macOS 签名（辅助功能授权不掉）」一节。
#   没找到证书时退回 adhoc，并提示重新打包后需重新授权辅助功能（不中断打包）。
#
# 用法：bash scripts/macos-sign.sh /path/to/LanLink.app
set -u

CERT_NAME="LanLink Local Signer"

APP="${1:-}"
if [ -z "$APP" ]; then
    echo "用法：$0 <path/to/App.app>" >&2
    exit 2
fi
if [ ! -d "$APP" ]; then
    echo "✗ 找不到 .app：$APP" >&2
    exit 2
fi

xattr -cr "$APP" || { echo "✗ xattr -cr 失败：$APP" >&2; exit 1; }

# 钥匙串里找得到这张证书才用；找不到退回 adhoc。
# 注意不能用 `-v`（valid identities only）：本证书未做系统级信任设置，
# 会被 -v 过滤掉（实测 `find-identity -v -p codesigning` 里看不到它，不加 -v 才列得出来）。
ID="-"
if security find-identity -p codesigning 2>/dev/null | grep -F "\"${CERT_NAME}\"" >/dev/null 2>&1; then
    ID="${CERT_NAME}"
else
    echo "⚠ 未找到签名证书「${CERT_NAME}」——退回 adhoc 签名；重新打包后需重新授权辅助功能。" >&2
fi

codesign --force --deep --sign "$ID" "$APP" || {
    echo "✗ codesign --sign 失败：$APP" >&2
    exit 1
}
codesign --verify --deep --strict "$APP" || {
    echo "✗ codesign --verify --deep --strict 失败：$APP" >&2
    exit 1
}

if [ "$ID" = "-" ]; then
    echo "⚠ 已签名（adhoc）: $APP"
else
    echo "✓ 已签名: $ID"
fi

DR="$(codesign -d -r- "$APP" 2>&1 | sed -n 's/^designated => //p')"
if [ -n "$DR" ]; then
    echo "designated => $DR"
fi
