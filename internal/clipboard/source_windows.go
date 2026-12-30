//go:build windows

package clipboard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"syscall"
	"time"

	sysclip "golang.design/x/clipboard"
)

var (
	user32ProcGetClipboardSeq = syscall.NewLazyDLL("user32.dll").NewProc("GetClipboardSequenceNumber")
)

// clipboardSeq 当前剪贴板序列号：每次剪贴板内容变化都会递增。
// 只读一个计数器，不打开剪贴板，开销可忽略。
func clipboardSeq() uint32 {
	r, _, _ := user32ProcGetClipboardSeq.Call()
	return uint32(r)
}

// SystemSource 真实系统剪贴板（Windows）。
//
// 不用 golang.design/x/clipboard 的 Watch：实测 v0.11.0 在本机交互会话里
// Init 返回 nil、Read 能读到内容，但 Watch 的 channel 一个事件都不产出
// （其 Windows 事件路径依赖消息窗口 + AddClipboardFormatListener），
// 上层因此永远拿不到样本、clipboard.json 一直不生成。改为轮询序列号：
// 计数器变了再读一次，内容变化才产出样本。
type SystemSource struct{}

// Watch 实现 Source。
func (SystemSource) Watch(ctx context.Context) (<-chan Sample, error) {
	if err := sysclip.Init(); err != nil {
		return nil, fmt.Errorf("系统剪贴板初始化失败：%w", err)
	}
	out := make(chan Sample)
	go func() {
		defer close(out)
		const interval = 500 * time.Millisecond
		t := time.NewTicker(interval)
		defer t.Stop()
		last := clipboardSeq()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				cur := clipboardSeq()
				if cur == last {
					continue
				}
				last = cur
				smp, err := ReadOnce(ctx)
				if err != nil {
					slog.Warn("读取系统剪贴板失败", "err", err)
					continue
				}
				if len(smp.Content) == 0 {
					continue
				}
				select {
				case out <- smp:
				case <-ctx.Done():
					return
				}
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
