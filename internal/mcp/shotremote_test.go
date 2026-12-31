package mcp

import (
	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/remote"
)

// newTestShotRemote 发起方截屏客户端，保存目录固定到临时目录。
//
// remote.NewClient 传 nil settings 时，Capture 的落盘目录会回落成默认
// screenshotDir（真实用户的 ~/Library/Application Support/lanlink/screenshots）。
// 回环测试里假后端返回的 4x3 假图（PNG 121 字节）就会被写进用户的真实截图目录，
// 一跑测试就多出若干张 4x3 的屏幕截图。测试一律注入临时目录。
func newTestShotRemote(ident *pair.Identity, dir string) *remote.Client {
	c := remote.NewClient(ident, nil, quietLog())
	c.Dir = func() string { return dir }
	return c
}
