//go:build !darwin && !windows

package uiapi

import "fmt"

type unsupportedBackend struct{}

func platformBackend() Backend { return &unsupportedBackend{} }

func (b *unsupportedBackend) Permission() (bool, error) {
	return false, fmt.Errorf("%w：当前平台没有界面树后端", ErrUnsupported)
}

func (b *unsupportedBackend) Windows() ([]Window, error) {
	return nil, fmt.Errorf("%w：当前平台没有界面树后端", ErrUnsupported)
}

func (b *unsupportedBackend) ResolveApp(string) (int, error) {
	return 0, fmt.Errorf("%w：当前平台没有界面树后端", ErrUnsupported)
}

func (b *unsupportedBackend) Tree(int, int) (*Node, error) {
	return nil, fmt.Errorf("%w：当前平台没有界面树后端", ErrUnsupported)
}
