package services

import (
	"errors"
	"testing"

	"github.com/klphp/lanlink/internal/settings"
)

// 远程 set 带 mcpEnabled：允许 → 落盘并回读一致；非法类型 → 整单拒。
func TestRemoteSettingsMcpEnabled(t *testing.T) {
	svc, node, nodeID := settingsTestPair(t, settings.ConfigModeFollow, func() string {
		return settings.OpPermissionAllow
	})
	base, err := node.store.Get()
	if err != nil {
		t.Fatalf("基线 Get: %v", err)
	}
	if !base.McpEnabled {
		t.Fatal("默认 mcpEnabled 应为 true")
	}
	if err := svc.RemoteSetSettings(nodeID, map[string]any{"mcpEnabled": false}); err != nil {
		t.Fatalf("RemoteSetSettings mcpEnabled: %v", err)
	}
	reread, err := settings.New(node.dir)
	if err != nil {
		t.Fatalf("重读 settings.New: %v", err)
	}
	cur, err := reread.Get()
	if err != nil {
		t.Fatalf("重读 Get: %v", err)
	}
	if cur.McpEnabled {
		t.Fatal("远程把 mcpEnabled 设成 false 后应落盘为 false")
	}
	// 回读：RemoteGetSettings 也应带 mcpEnabled。
	got, err := svc.RemoteGetSettings(nodeID)
	if err != nil {
		t.Fatalf("RemoteGetSettings: %v", err)
	}
	if got.McpEnabled {
		t.Fatal("RemoteGetSettings 读回应为 false")
	}
}

// 非法类型（字符串）应被拒，且不能落到设置里。
func TestRemoteSettingsMcpEnabledInvalidType(t *testing.T) {
	svc, node, nodeID := settingsTestPair(t, settings.ConfigModeFollow, func() string {
		return settings.OpPermissionAllow
	})
	err := svc.RemoteSetSettings(nodeID, map[string]any{"mcpEnabled": "yes"})
	if err == nil {
		t.Fatal("mcpEnabled 传字符串应报错")
	}
	cur, _ := node.store.Get()
	if !cur.McpEnabled {
		t.Fatal("非法值不应改动 mcpEnabled")
	}
}

// 混合单：mcpEnabled + 固定字段（screenshotFormat）→ 整单拒，mcpEnabled 也不落盘。
func TestRemoteSettingsMcpEnabledMixedWithFixedField(t *testing.T) {
	svc, node, nodeID := settingsTestPair(t, settings.ConfigModeFollow, func() string {
		return settings.OpPermissionAllow
	})
	err := svc.RemoteSetSettings(nodeID, map[string]any{
		"mcpEnabled":       false,
		"screenshotFormat": settings.FormatPNG,
	})
	if !errors.Is(err, settings.ErrFieldNotAllowed) {
		t.Fatalf("混固定字段应整单拒 err.settings.fieldNotAllowed，得到 %v", err)
	}
	cur, _ := node.store.Get()
	if !cur.McpEnabled {
		t.Fatal("整单被拒后 mcpEnabled 不该被改")
	}
}

// 白名单仍是整单校验：含未知键也整单拒。
func TestRemoteSettingsMcpEnabledMixedWithUnknownKey(t *testing.T) {
	svc, node, nodeID := settingsTestPair(t, settings.ConfigModeFollow, func() string {
		return settings.OpPermissionAllow
	})
	err := svc.RemoteSetSettings(nodeID, map[string]any{
		"mcpEnabled": false,
		"bogusKey":   "x",
	})
	if !errors.Is(err, settings.ErrFieldNotAllowed) {
		t.Fatalf("含未知键应整单拒 err.settings.fieldNotAllowed，得到 %v", err)
	}
	cur, _ := node.store.Get()
	if !cur.McpEnabled {
		t.Fatal("整单被拒后 mcpEnabled 不该被改")
	}
}
