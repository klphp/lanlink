package shared

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrOutsideHome 选中的目录不在本机家目录之内，不能表示成 ~/ 写法。
var ErrOutsideHome = errors.New("err.shared.outsideHome")

// ToHomePath 把系统目录选择框返回的绝对路径转成 ~/ 开头的存储写法。
//
// 规则（与 Store 的 normalizePath 保持一致，不放宽 ~/ 前缀契约）：
//   - 空串原样返回空串（调用方把空串当用户取消）；
//   - 家目录本身 → "~/"；
//   - 家目录下的子目录 → "~/rel"（相对部分用 / 分隔，去掉尾部斜杠）；
//   - 家目录之外（含 /tmp/...、/Volumes/...）→ ErrOutsideHome，绝不把绝对
//     路径返回给上层或写进 shared.json。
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
		return "", fmt.Errorf("%w：%q 不是绝对路径", ErrOutsideHome, abs)
	}
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("拿不到用户主目录：%w", err)
		}
		home = h
	}
	home = filepath.Clean(home)
	abs = filepath.Clean(abs)

	rel, err := filepath.Rel(home, abs)
	if err != nil {
		return "", fmt.Errorf("%w：%q 不在家目录下", ErrOutsideHome, abs)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w：%q 不在家目录下", ErrOutsideHome, abs)
	}
	if rel == "." {
		return "~/", nil
	}
	// 存储写法统一用正斜杠，前端与设置页显示一致
	rel = filepath.ToSlash(rel)
	out := "~/" + rel
	// 再过一次 normalizePath，确保与 Store 的入库口径完全一致
	return normalizePath(out)
}
