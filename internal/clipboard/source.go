//go:build darwin || windows || (linux && cgo)

package clipboard

import (
	"context"
	"errors"
	"fmt"

	sysclip "golang.design/x/clipboard"
)

// SystemSource 真实系统剪贴板：走 golang.design/x/clipboard 的 Watch。
// 文本 / 图片（PNG）两种格式都监听；敏感标记（密码管理器写入的）透传给上层跳过。
type SystemSource struct{}

// Watch 实现 Source。Init 失败（无剪贴板环境）时返回错误，由调用方降级。
func (SystemSource) Watch(ctx context.Context) (<-chan Sample, error) {
	if err := sysclip.Init(); err != nil {
		return nil, fmt.Errorf("系统剪贴板初始化失败：%w", err)
	}
	in := sysclip.Watch(ctx, sysclip.FmtText, sysclip.FmtImage)
	out := make(chan Sample)
	go func() {
		defer close(out)
		for d := range in {
			var kind string
			switch d.Format {
			case sysclip.FmtText:
				kind = KindText
			case sysclip.FmtImage:
				kind = KindImage
			default:
				continue
			}
			smp := Sample{Kind: kind, Content: d.Bytes, Sensitive: d.Sensitive}
			select {
			case out <- smp:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// ReadOnce 读一次当前剪贴板（文本优先，其次图片）。没有内容时返回空 Sample。
func ReadOnce(ctx context.Context) (Sample, error) {
	if err := sysclip.Init(); err != nil {
		return Sample{}, fmt.Errorf("系统剪贴板初始化失败：%w", err)
	}
	if b, err := sysclip.Read(ctx, sysclip.FmtText); err == nil && len(b) > 0 {
		return Sample{Kind: KindText, Content: b}, nil
	} else if err != nil && !errors.Is(err, sysclip.ErrNoData) {
		return Sample{}, err
	}
	if b, err := sysclip.Read(ctx, sysclip.FmtImage); err == nil && len(b) > 0 {
		return Sample{Kind: KindImage, Content: b}, nil
	} else if err != nil && !errors.Is(err, sysclip.ErrNoData) {
		return Sample{}, err
	}
	return Sample{}, nil
}
