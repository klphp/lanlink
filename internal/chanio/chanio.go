// Package chanio 收敛各处重复的「分块传输」公共件：Pusher 接口形状与分块驱动。
//
// 各调用点（file.send / screen.capture / share.read|write / mcp.fsget|fsput）
// 只把自己的 op 名、phase 字段、权限检查、落盘规则保留在本地，分块循环与
// 线协议信封形状从本包取，避免四份各写一遍后走样。
package chanio

import (
	"context"

	"github.com/klphp/lanlink/internal/pair"
)

// Pusher 发一条通道请求的最小接口；默认实现走 pair.Call，测试可注入假实现。
// 原 transfer / shared / clipboard 三处各定义了一份同形状的接口，这里收敛为一份。
type Pusher interface {
	Call(ctx context.Context, peer pair.Peer, req pair.Request) (pair.Response, error)
}

// ChunkSize 分块传输的默认每块原始字节数（base64 膨胀 4/3 后再加 JSON 外壳）。
// 通道单行上限见 internal/pair 的 MaxLineBytes（32MB），256KB 块 base64 后约
// 350KB，仍远低于上限。
// 实测（本机 loopback 走 pair 通道，单轮 4MB，internal/chanio 的
// BenchmarkChunkUpload32K/256K，bench_test.go）：约 14→49 MB/s，故取 256KB。
// 具体单次数字见 bench_test.go。
const ChunkSize = 256 * 1024

// Split 把 data 按 size 切块，返回每块的起止下标（[from, to)）。
// size <= 0 时用 ChunkSize；data 为空返回 nil。
func Split(n, size int) [][2]int {
	if size <= 0 {
		size = ChunkSize
	}
	if n <= 0 {
		return nil
	}
	out := make([][2]int, 0, (n+size-1)/size)
	for off := 0; off < n; off += size {
		end := off + size
		if end > n {
			end = n
		}
		out = append(out, [2]int{off, end})
	}
	return out
}
