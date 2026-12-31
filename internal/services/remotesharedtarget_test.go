package services

import "testing"

// Set 后 RemoteSharedTarget 能取到目标 ID，并读后清空（第二次返回空串）。
func TestRemoteSharedTargetSetAndConsume(t *testing.T) {
	var s LanlinkService
	s.SetRemoteSharedTarget("dev-1")
	if got := s.RemoteSharedTarget(); got != "dev-1" {
		t.Errorf("第一次取应为 dev-1，得到 %q", got)
	}
	if got := s.RemoteSharedTarget(); got != "" {
		t.Errorf("取走后应清空，第二次得到 %q", got)
	}
	// 空白输入按空串处理
	s.SetRemoteSharedTarget("   ")
	if got := s.RemoteSharedTarget(); got != "" {
		t.Errorf("空白输入应记成空串，得到 %q", got)
	}
}
