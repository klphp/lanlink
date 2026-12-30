package clipboard

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Sample 一次剪贴板变化：类型 + 内容 + 是否被标记为敏感（密码管理器等）。
type Sample struct {
	Kind      string
	Content   []byte
	Sensitive bool
}

// Source 系统剪贴板读取源。默认实现走 golang.design/x/clipboard；
// 测试注入假实现，不碰真实剪贴板。
type Source interface {
	// Watch 订阅剪贴板变化，直到 ctx 取消（返回的 channel 随后关闭）。
	// 返回错误表示系统剪贴板不可用（例如无显示环境）。
	Watch(ctx context.Context) (<-chan Sample, error)
}

// Watcher 把本机剪贴板变化写入历史并广播给已配对设备。
type Watcher struct {
	store  *Store
	syncer *Syncer
	source Source
	log    *slog.Logger
	// selfName 本机设备名，写进条目的 sourceDevice。
	selfName func() string

	mu sync.Mutex
}

// NewWatcher 构造剪贴板监听器。source 可为 nil（不监听，只做历史存储）。
func NewWatcher(store *Store, syncer *Syncer, source Source, log *slog.Logger) *Watcher {
	if log == nil {
		log = slog.Default()
	}
	return &Watcher{store: store, syncer: syncer, source: source, log: log, selfName: func() string { return "" }}
}

// SetSelfName 注入本机设备名读取函数（写入 sourceDevice）。
func (w *Watcher) SetSelfName(fn func() string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if fn == nil {
		fn = func() string { return "" }
	}
	w.selfName = fn
}

// Run 开始监听，阻塞直到 ctx 取消。source 为 nil 时直接返回。
func (w *Watcher) Run(ctx context.Context) {
	if w.source == nil {
		return
	}
	ch, err := w.source.Watch(ctx)
	if err != nil {
		w.log.Warn("系统剪贴板不可用，剪贴板同步未启动（其余功能不受影响）", "err", err)
		return
	}
	w.log.Info("剪贴板监听已启动")
	for {
		select {
		case <-ctx.Done():
			return
		case smp, ok := <-ch:
			if !ok {
				w.log.Warn("剪贴板监听通道已关闭")
				return
			}
			w.ingest(ctx, smp)
		}
	}
}

// ingest 处理一次本机剪贴板变化：入历史 → 去重则跳过 → 广播给已配对设备。
func (w *Watcher) ingest(ctx context.Context, smp Sample) {
	if smp.Sensitive {
		w.log.Info("跳过标记为敏感的剪贴板内容（不保存、不广播）")
		return
	}
	if smp.Kind != KindText && smp.Kind != KindImage {
		return
	}
	if len(smp.Content) == 0 {
		return
	}
	w.mu.Lock()
	name := w.selfName()
	w.mu.Unlock()

	e, added, err := w.store.Add(smp.Kind, smp.Content, name)
	if err != nil {
		w.log.Warn("写入剪贴板历史失败", "err", err)
		return
	}
	if !added {
		// 相同 hash 去重：不重复广播。
		return
	}
	if w.syncer != nil {
		w.syncer.Publish(ctx, e)
	}
}

// PollSource 轮询式读取源：按固定间隔读当前剪贴板内容，内容变化才产出。
// 用于没有变更通知的环境（以及作为 Watch 不可用时的退路）。
type PollSource struct {
	Read     func(ctx context.Context) (Sample, error)
	Interval time.Duration
	last     string
}

// Watch 实现 Source。
func (p *PollSource) Watch(ctx context.Context) (<-chan Sample, error) {
	if p.Read == nil {
		return nil, errNoReader
	}
	interval := p.Interval
	if interval <= 0 {
		interval = time.Second
	}
	out := make(chan Sample)
	go func() {
		defer close(out)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				smp, err := p.Read(ctx)
				if err != nil || len(smp.Content) == 0 {
					continue
				}
				h := HashContent(smp.Content)
				if h == p.last {
					continue
				}
				p.last = h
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

var errNoReader = errString("剪贴板读取函数未设置")

type errString string

func (e errString) Error() string { return string(e) }
