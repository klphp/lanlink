package settings

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestAllowScreenCaptureDefaultsTrue 「允许截取本机屏幕」默认开着（行为不变）。
func TestAllowScreenCaptureDefaultsTrue(t *testing.T) {
	d := Default()
	if !d.AllowScreenCapture {
		t.Fatal("默认应允许截取本机屏幕")
	}
	if !d.McpEnabled {
		t.Fatal("其余默认值不应被带坏")
	}
}

// TestAllowScreenCapturePersists 关掉后落盘、重开能读回。
func TestAllowScreenCapturePersists(t *testing.T) {
	dir := t.TempDir()
	st, err := New(dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := st.Patch(func(cur *Settings) error {
		cur.AllowScreenCapture = false
		return nil
	}); err != nil {
		t.Fatalf("Patch: %v", err)
	}
	st2, err := New(dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	got, err := st2.Get()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.AllowScreenCapture {
		t.Fatal("关掉的开关重开后又变回 true")
	}
}

// TestRemoteSnapshotOmitsAllowScreenCapture 远程 settings.get 的快照里
// 不能出现 allowScreenCapture（本机专属，不暴露给对方面板）。
func TestRemoteSnapshotOmitsAllowScreenCapture(t *testing.T) {
	s := Default()
	s.AllowScreenCapture = false
	b, err := json.Marshal(snapshotForRemote(s))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(b), "allowScreenCapture") {
		t.Fatalf("远程快照不应含 allowScreenCapture：%s", b)
	}
}

// TestRemoteWhitelistRejectsAllowScreenCapture 远程 settings.set 改不到这一项。
func TestRemoteWhitelistRejectsAllowScreenCapture(t *testing.T) {
	if remoteWhitelist["allowScreenCapture"] {
		t.Fatal("allowScreenCapture 不能进远程白名单")
	}
}
