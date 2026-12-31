package services

import "testing"

// 挂载失败提示走「写 pending + 发事件」两份：窗口没开时事件没人收，靠
// TakeMountError 取走，保证用户点得到那一下一定有可见反馈；取一次就清空，
// 不能重复弹。
func TestMountErrorPendingIsTakenOnce(t *testing.T) {
	s := &LanlinkService{}
	if got := s.TakeMountError(); got != "" {
		t.Fatalf("初始应为空，得到 %q", got)
	}
	s.EmitMountError("err.mount.failed|boom")
	if got := s.TakeMountError(); got != "err.mount.failed|boom" {
		t.Fatalf("应取到写入的键串，得到 %q", got)
	}
	if got := s.TakeMountError(); got != "" {
		t.Fatalf("取过之后应清空，得到 %q", got)
	}
}

func TestMountErrorEmptyIgnored(t *testing.T) {
	s := &LanlinkService{}
	s.EmitMountError("")
	if got := s.TakeMountError(); got != "" {
		t.Fatalf("空串不应写入，得到 %q", got)
	}
}
