package services

import "testing"

// SetRemoteSharedTargetDir 记下目标设备与目录路径后，RemoteSharedTarget 取 ID、
// RemoteSharedTargetDir 取目录，两者读后清空；RemoteSharedTargetWithDir 一次取全。
func TestRemoteSharedTargetDirSetAndConsume(t *testing.T) {
	var s LanlinkService

	s.SetRemoteSharedTargetDir("dev-1", `D:\Files`)
	if got := s.RemoteSharedTarget(); got != "dev-1" {
		t.Errorf("RemoteSharedTarget 应为 dev-1，得到 %q", got)
	}
	if got := s.RemoteSharedTargetDir(); got != "" {
		t.Errorf("先取 ID 已把目录一并清掉，第二次取目录应为空，得到 %q", got)
	}

	s.SetRemoteSharedTargetDir("dev-2", `D:\Share\ro`)
	id, dir := s.RemoteSharedTargetWithDir()
	if id != "dev-2" || dir != `D:\Share\ro` {
		t.Errorf("应一次取到 (dev-2, D:\\Share\\ro)，得到 (%q, %q)", id, dir)
	}
	id2, dir2 := s.RemoteSharedTargetWithDir()
	if id2 != "" || dir2 != "" {
		t.Errorf("取后应清空，第二次得到 (%q, %q)", id2, dir2)
	}

	// SetRemoteSharedTarget 会把目录清成空串（不带上一次残留的目录）。
	s.SetRemoteSharedTargetDir("dev-3", `D:\Old`)
	s.SetRemoteSharedTarget("dev-4")
	id3, dir3 := s.RemoteSharedTargetWithDir()
	if id3 != "dev-4" || dir3 != "" {
		t.Errorf("只设设备应把目录清空，得到 (%q, %q)", id3, dir3)
	}
}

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
