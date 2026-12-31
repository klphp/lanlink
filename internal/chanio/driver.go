package chanio

import (
	"encoding/base64"
	"errors"
	"io"
	"time"
)

// Sessions 按会话 id 存的分块收包会话表：只收「id → 值」、顺序与过期枚举这段
// 四处重复的逻辑。表本身不加锁——各调用点与自己的其它状态共用一把互斥锁。
type Sessions[T any] struct {
	m     map[string]T
	order []string
}

// NewSessions 建一张空会话表。
func NewSessions[T any]() *Sessions[T] {
	return &Sessions[T]{m: map[string]T{}}
}

// Len 当前会话数。
func (s *Sessions[T]) Len() int { return len(s.m) }

// Get 取一条会话。
func (s *Sessions[T]) Get(id string) (T, bool) {
	v, ok := s.m[id]
	return v, ok
}

// Put 写入一条会话；同一 id 已存在时返回被替换的旧值（replaced=true）。
func (s *Sessions[T]) Put(id string, v T) (old T, replaced bool) {
	if o, ok := s.m[id]; ok {
		s.m[id] = v
		return o, true
	}
	s.m[id] = v
	s.order = append(s.order, id)
	return old, false
}

// Delete 删掉一条会话，返回被删的值。
func (s *Sessions[T]) Delete(id string) (T, bool) {
	v, ok := s.m[id]
	if !ok {
		var zero T
		return zero, false
	}
	delete(s.m, id)
	s.dropOrder(id)
	return v, true
}

// SweepIDs 删掉 lastSeen(v) 早于 now-idle 的会话，返回被删掉的 id（按到达顺序）。
// idle<=0 或 lastSeen==nil 时什么都不做。调用方拿 id 去做各自的清理。
func (s *Sessions[T]) SweepIDs(now time.Time, idle time.Duration, lastSeen func(T) time.Time) []string {
	if idle <= 0 || lastSeen == nil || len(s.m) == 0 {
		return nil
	}
	cutoff := now.Add(-idle)
	var ids []string
	for _, id := range s.order {
		if v, ok := s.m[id]; ok && lastSeen(v).Before(cutoff) {
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		delete(s.m, id)
		s.dropOrder(id)
	}
	return ids
}

func (s *Sessions[T]) dropOrder(id string) {
	for i, oid := range s.order {
		if oid == id {
			s.order = append(s.order[:i], s.order[i+1:]...)
			return
		}
	}
}

// TooLarge 字节数是否超过上限（max<=0 表示不设上限）。
func TooLarge(n, max int64) bool { return max > 0 && n > max }

// ErrBadChunk 块内容不是合法 base64。
var ErrBadChunk = errors.New("chanio: chunk data is not valid base64")

// EncodeChunk 把一块原始字节编成通道 JSON 的 data 字段（base64）。
func EncodeChunk(data []byte) string { return base64.StdEncoding.EncodeToString(data) }

// DecodeChunk 把通道 JSON 的 data 字段解回原始字节。
func DecodeChunk(s string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, ErrBadChunk
	}
	return b, nil
}

// Send 发端分块驱动：从 r 读、每块 size 字节（<=0 用 ChunkSize）、seq 从 0 递增，
// 逐块交给 send(seq, data)。读本地失败或任一块 send 失败时调一次 abort（可空），
// 返回已发字节数与错误；读尽返回 (sent, nil)。
//
// 线协议不动：每块的 op / phase / 字段名仍由调用方的 send 回调自己决定。
func Send(r io.Reader, size int, send func(seq int, data []byte) error, abort func()) (int64, error) {
	if size <= 0 {
		size = ChunkSize
	}
	buf := make([]byte, size)
	var sent int64
	for seq := 0; ; seq++ {
		n, rerr := io.ReadFull(r, buf)
		if rerr != nil && !errors.Is(rerr, io.ErrUnexpectedEOF) && !errors.Is(rerr, io.EOF) {
			if abort != nil {
				abort()
			}
			return sent, rerr
		}
		if n == 0 {
			return sent, nil
		}
		if err := send(seq, buf[:n]); err != nil {
			if abort != nil {
				abort()
			}
			return sent, err
		}
		sent += int64(n)
		if rerr == io.ErrUnexpectedEOF || rerr == io.EOF {
			return sent, nil
		}
	}
}
