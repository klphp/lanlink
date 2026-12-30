//go:build !(darwin || windows || (linux && cgo))

package clipboard

import (
	"context"
	"errors"
)

// SystemSource 该平台没有可用的系统剪贴板实现：Watch 返回错误，上层降级为只做历史存储。
type SystemSource struct{}

// Watch 实现 Source。
func (SystemSource) Watch(ctx context.Context) (<-chan Sample, error) {
	return nil, errors.New("当前平台不支持读取系统剪贴板")
}

// ReadOnce 读一次当前剪贴板；当前平台不支持。
func ReadOnce(ctx context.Context) (Sample, error) {
	return Sample{}, errors.New("当前平台不支持读取系统剪贴板")
}
