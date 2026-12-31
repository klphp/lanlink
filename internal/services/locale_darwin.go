//go:build darwin

package services

import (
	"os/exec"
	"strings"
)

// detectSystemLocale 读 macOS 当前界面语言的 LCID 形式（如 zh_CN / en_US）。
// `defaults read -g AppleLocale` 是系统自带的读法，不依赖外部工具。
func detectSystemLocale() string {
	out, err := exec.Command("/usr/bin/defaults", "read", "-g", "AppleLocale").Output()
	if err != nil {
		// 读不到就看环境变量兜底（LANG=zh_CN.UTF-8），再不行返回空 → en-US
		return ""
	}
	l := strings.TrimSpace(string(out))
	l = strings.ReplaceAll(l, "-", "_")
	if i := strings.IndexAny(l, ".@"); i >= 0 {
		l = l[:i]
	}
	return l
}
