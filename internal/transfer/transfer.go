// Package transfer 已配对设备之间的「发送文件」后端层。
//
// 沿用 internal/pair 的可信通道（同一套 TLS + 配对公钥校验），在它已有的
// handler 机制上注册一个 file.send 操作，一次传输按 phase 组成：
//
//	offer  → 发送方报文件名与大小；接收方校验后收下
//	chunk  → 分块（base64）传内容，每块一条通道请求
//	finish → 收齐后 fsync + rename 原子落盘，回最终落盘名
//	abort  → 发送方中途放弃，接收方删掉临时文件
//
// 口径：
//   - 写入目录由接收方自己决定（取 internal/settings 的 receiveDir），
//     只接受发送方的文件名，不接受任何路径参数；
//   - 本机「操作权限 = 禁止」时一律拒收，并回带原因的错误（不是静默超时）；
//   - 落盘原子：同目录临时文件 → fsync → rename，中途失败删掉临时文件；
//   - 同名文件不覆盖：name.ext → name (1).ext → name (2).ext ……
//     （扩展名按最后一段算，多点文件名同理）；
//   - 每次传输有唯一 id 与状态（进行中 / 完成 / 失败 + 原因），并带已传字节数；
//   - 不做断点续传、不做文件夹打包、不限速。
package transfer

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/klphp/lanlink/internal/chanio"
)

// OpSend 这条通道上的操作名（internal/pair 的 handler 机制注册）。
const OpSend = "file.send"

// phase：一次传输的四个阶段。
const (
	PhaseOffer  = "offer"
	PhaseChunk  = "chunk"
	PhaseFinish = "finish"
	PhaseAbort  = "abort"
)

// 传输状态。
const (
	StatusInProgress = "in_progress"
	StatusDone       = "done"
	StatusFailed     = "failed"
)

// ChunkSize 每块原始字节数（= chanio.ChunkSize）。通道单条请求上限见
// internal/pair 的 MaxLineBytes（32MB），256KB 块 base64 后约 350KB 仍远低于上限。
const ChunkSize = chanio.ChunkSize

// maxFileBytes 单个文件上限，超出直接拒收（防止被灌满磁盘）。
const maxFileBytes = 4 << 30 // 4 GiB

// 错误。ErrDenied 会作为响应里的 error 回给发送方，文本里带错误码与
// 可读原因（"operation permission denied"）。
var (
	// ErrDenied 本机操作权限为禁止：回绝并带明确原因，不静默失败。
	ErrDenied = errors.New("err.transfer.permissionDenied: operation permission denied")
	// ErrBadPayload 通道请求载荷不合法。
	ErrBadPayload = errors.New("err.transfer.badPayload")
	// ErrTooLarge 文件超过上限。
	ErrTooLarge = errors.New("err.transfer.tooLarge")
	// ErrNoSession 没有对应的接收会话（id 不认识，或该次传输已结束）。
	ErrNoSession = errors.New("err.transfer.noSession")
	// ErrBadName 文件名不合法（空、带路径分隔符、是 . 或 .. 等）。
	ErrBadName = errors.New("err.transfer.badName")
)

// Transfer 一次传输的记录。JSON 字段一律小写驼峰（界面直接用）。
type Transfer struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Size       int64      `json:"size"`
	Bytes      int64      `json:"bytes"`
	Status     string     `json:"status"`
	Error      string     `json:"error,omitempty"`
	PeerID     string     `json:"peerId,omitempty"`
	PeerName   string     `json:"peerName,omitempty"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

// payload 一次 file.send 请求的 body。按 phase 只填对应的字段。
type payload struct {
	Phase string `json:"phase"`
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Size  int64  `json:"size,omitempty"`
	Seq   int    `json:"seq,omitempty"`
	Data  string `json:"data,omitempty"`
	Bytes int64  `json:"bytes,omitempty"`
}

// reply 一次 file.send 响应的 body。
type reply struct {
	ID    string `json:"id"`
	Phase string `json:"phase"`
	// Name 接收方最终落盘的文件名（同名时会改名为 name (1).ext）。
	Name  string `json:"name,omitempty"`
	Bytes int64  `json:"bytes"`
	// Duplicate 接收目录里已有同样内容的文件，这次没有落盘（Name 是已有文件名）。
	// 旧版本对端读到未知字段会忽略，不影响原有字段语义。
	Duplicate bool `json:"duplicate,omitempty"`
}

// cleanName 清洗发送方报上来的文件名：只接受纯文件名，不接受任何路径。
//
// 接收路径由接收方自己决定，发送方拿到手的只是一个名字 —— 带分隔符、
// 是 . 或 ..、含控制字符、过长的一律拒绝并点名原因，不做「悄悄改成
// 另一个名字」这种兜底。
func cleanName(name string) (string, error) {
	n := strings.TrimSpace(name)
	if n == "" {
		return "", fmt.Errorf("%w：文件名为空", ErrBadName)
	}
	if strings.ContainsAny(n, `/\`) {
		return "", fmt.Errorf("%w：文件名不能带路径分隔符", ErrBadName)
	}
	if n == "." || n == ".." {
		return "", fmt.Errorf("%w：文件名不能是 %q", ErrBadName, n)
	}
	if len(n) > 255 {
		return "", fmt.Errorf("%w：文件名过长（%d 字节，上限 255）", ErrBadName, len(n))
	}
	for _, r := range n {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%w：文件名含控制字符", ErrBadName)
		}
	}
	return n, nil
}

// uniquePath 在 dir 下为 name 找一个不冲突的落盘路径：
// name.ext → name (1).ext → name (2).ext ……（扩展名取最后一段，
// archive.tar.gz 会变成 archive.tar (1).gz）。
//
// 调用方须保证同一目录的调用串行（Receiver 的锁内）。
func uniquePath(dir, name string) string {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	if base == "" {
		// 隐藏文件（.bashrc）filepath.Ext 会把整个名字当扩展名。
		base, ext = name, ""
	}
	candidate := filepath.Join(dir, name)
	for i := 1; i < 100000; i++ {
		if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate
		}
		candidate = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, i, ext))
	}
	// 极端情况：一万个同名文件都排满了，退到带时间戳的名字，绝不覆盖。
	return filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, time.Now().UnixNano(), ext))
}

// ExpandHome 把 settings 里约定的 ~/ 相对写法展开成绝对路径：
// "~/Downloads/LanLink" → <用户主目录>/Downloads/LanLink。
// 其它写法原样返回（不猜、不改）。
func ExpandHome(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("路径为空")
	}
	if p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, `~\`) {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("拿不到用户主目录：%w", err)
	}
	if p == "~" {
		return home, nil
	}
	return filepath.Join(home, p[2:]), nil
}

// newUUID 生成 UUID v4 字符串（每次传输的唯一 id）。
func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// 拿不到随机数属于系统级故障：退化成时间戳，至少不空。
		return fmt.Sprintf("t-%d", time.Now().UnixNano())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// syncDir 把目录项（刚 rename 出来的文件名）落盘。个别文件系统不支持目录
// fsync，失败不影响已经成功的 rename，忽略即可。
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// removeQuiet 删临时文件（失败也不报错：调用方已经在报错了，别盖掉原因）。
func removeQuiet(path string) { _ = os.Remove(path) }
