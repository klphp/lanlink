package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/klphp/lanlink/internal/pair"
)

// peerCaller 生产用的跨机调用：把输入交给 pair.Call 的可信通道，拿回对端响应。
//
// pair.Call 的响应约定：Resp.OK=false 时 Resp.Error 是一段错误文本（对端
// HandlerFunc 返回的 error.Error()，形如 "err.mcp.permissionDenied：…"）。
// 这里保留原文直接向上返回（含错误码前缀），不做二次包装。
type peerCaller struct {
	ident *pair.Identity
	peer  pair.Peer
	log   *slog.Logger
}

func (c *peerCaller) Call(ctx context.Context, op string, in any, out any) error {
	if c.ident == nil {
		return fmt.Errorf("%s：本机身份不可用", ErrRemoteFailed)
	}
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("%s：请求序列化失败：%v", ErrInvalidArgument, err)
	}
	addr := strings.TrimSpace(c.peer.Addr)
	if addr == "" {
		return fmt.Errorf("%s：设备 %s 没有地址", ErrRemoteFailed, c.peer.ID)
	}
	// 出站优先按已通过身份校验的发现列表解析最新实际端口，找不到再回退记录地址。
	if resolved := pair.ResolveTrustAddr(c.peer); resolved != "" {
		addr = resolved
	}
	resp, cerr := pair.Call(ctx, addr, c.ident, c.peer, pair.Request{Op: op, Body: body})
	if strings.TrimSpace(resp.Error) != "" {
		return errors.New(strings.TrimSpace(resp.Error))
	}
	if cerr != nil {
		return fmt.Errorf("%s：%v", ErrRemoteFailed, cerr)
	}
	if !resp.OK {
		return fmt.Errorf("%s：对端拒绝了请求", ErrRemoteFailed)
	}
	if out != nil && len(resp.Body) > 0 {
		if jerr := json.Unmarshal(resp.Body, out); jerr != nil {
			return fmt.Errorf("%s：响应不是合法 JSON：%v", ErrRemoteFailed, jerr)
		}
	}
	return nil
}
