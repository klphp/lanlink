//go:build !darwin && !windows

package screenshot

import "image"

// otherBackend 其它平台：本轮只做 macOS（Windows 已按同一接口声明实现），
// 其余平台一律返回明确的 ErrUnsupported，不做假截图。
type otherBackend struct{}

func platformBackend() Backend { return otherBackend{} }

func (otherBackend) Displays() ([]Display, error) {
	return nil, ErrUnsupported
}

func (otherBackend) Grab(string) (*image.RGBA, error) {
	return nil, ErrUnsupported
}

func (otherBackend) Permission() (bool, error) {
	return false, ErrUnsupported
}
