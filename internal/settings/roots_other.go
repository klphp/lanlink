//go:build !windows

package settings

// platformRoots 非 Windows 没有盘符概念，根层就是 `/`，返回空（界面用 Parent 往上走）。
func platformRoots() []string { return nil }
