package shared

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ToHomePath 把系统目录选择框返回的绝对路径转成入库写法：
//   - 空串原样返回空串（调用方把空串当用户取消）；
//   - 家目录本身 → "~/"；
//   - 家目录下的子目录 → "~/rel"（相对部分用 / 分隔，去掉尾部斜杠）；
//   - 家目录之外（Windows 的 E:\shared、macOS 的 /Volumes/...）→ 清理后的
//     绝对路径：共享目录允许家目录外的路径，全平台同一口径。
//
// home 传空时取 os.UserHomeDir()。
func ToHomePath(abs string) (string, error) {
	return toHomePath(abs, "")
}

// ToHomePathWithHome 同 ToHomePath，但显式指定家目录（测试用）。
func ToHomePathWithHome(abs, home string) (string, error) {
	return toHomePath(abs, home)
}

func toHomePath(abs, home string) (string, error) {
	abs = strings.TrimSpace(abs)
	if abs == "" {
		return "", nil
	}
	if !filepath.IsAbs(abs) {
		return "", fmt.Errorf("%w：%q 不是绝对路径", ErrBadPath, abs)
	}
	abs = filepath.Clean(abs)
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("拿不到用户主目录：%w", err)
		}
		home = h
	}
	home = filepath.Clean(home)
	rel, err := filepath.Rel(home, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		// 家目录之外（含跨盘符，filepath.Rel 会报错）：保留绝对路径。
		return abs, nil
	}
	if rel == "." {
		return "~/", nil
	}
	// 存储写法统一用正斜杠，前端与设置页显示一致
	out := "~/" + filepath.ToSlash(rel)
	// 再过一次 normalizePath，确保与 Store 的入库口径完全一致
	return normalizePath(out)
}
