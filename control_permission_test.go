package main

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/input"
)

// resetPermState 把节流状态与注入函数复原，测试之间不互相影响。
func resetPermState(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		permMu.Lock()
		permLastShown = time.Time{}
		permMu.Unlock()
		promptPermission = input.PromptPermission
		openAccessibility = input.OpenAccessibilitySettings
		accessibilitySupported = true
		permNow = time.Now
	})
}

// 权限拒绝时恰好触发一次系统对话框；10 秒内再次失败（用户连点）不再触发。
func TestPromptPermissionOnceThenThrottled(t *testing.T) {
	resetPermState(t)
	now := time.Unix(1000, 0)
	permNow = func() time.Time { return now }
	accessibilitySupported = true
	prompted := 0
	promptPermission = func() bool { prompted++; return false }
	opened := 0
	openAccessibility = func() error { opened++; return nil }

	promptAccessibilityPermission()
	if prompted != 1 || opened != 1 {
		t.Fatalf("首次应各触发一次：prompted=%d opened=%d", prompted, opened)
	}
	// 节流期内：不弹也不再打开面板。
	now = now.Add(5 * time.Second)
	promptAccessibilityPermission()
	if prompted != 1 || opened != 1 {
		t.Fatalf("节流期内不应再触发：prompted=%d opened=%d", prompted, opened)
	}
	// 过了窗口再失败：允许再弹一次。
	now = now.Add(6 * time.Second)
	promptAccessibilityPermission()
	if prompted != 2 || opened != 2 {
		t.Fatalf("过了节流窗口应再次触发：prompted=%d opened=%d", prompted, opened)
	}
}

// 已经授权（PromptPermission 返回 true）时不再去开设置面板。
func TestPromptPermissionAlreadyTrustedSkipsOpening(t *testing.T) {
	resetPermState(t)
	now := time.Unix(2000, 0)
	permNow = func() time.Time { return now }
	prompted, opened := 0, 0
	promptPermission = func() bool { prompted++; return true }
	openAccessibility = func() error { opened++; return nil }

	promptAccessibilityPermission()
	if prompted != 1 || opened != 0 {
		t.Fatalf("已授权时只弹不发：prompted=%d opened=%d", prompted, opened)
	}
}

// 非 macOS（Windows）：不调用平台权限引导，也不给可点回调。
func TestPromptPermissionSkippedOnNonDarwin(t *testing.T) {
	resetPermState(t)
	accessibilitySupported = false
	prompted, opened := 0, 0
	promptPermission = func() bool { prompted++; return false }
	openAccessibility = func() error { opened++; return nil }

	promptAccessibilityPermission()
	if prompted != 0 || opened != 0 {
		t.Fatalf("非 darwin 不应触发：prompted=%d opened=%d", prompted, opened)
	}
	if accessibilityRowAction(true) != nil {
		t.Errorf("非 darwin 不该给可点回调")
	}
}

// 只有「本机缺辅助功能授权」才让托盘原因行可点；「对方操作权限为禁止」
// 用的也是 err.input.permissionDenied，但那条不可点。
func TestAccessibilityRowActionOnlyForLocalPermission(t *testing.T) {
	resetPermState(t)
	accessibilitySupported = true

	// 本机缺授权 → 可点，且点了只开设置面板、不走 prompt。
	opened := 0
	openAccessibility = func() error { opened++; return nil }
	fn := accessibilityRowAction(true)
	if fn == nil {
		t.Fatalf("本机缺授权时应有可点回调")
	}
	fn()
	deadline := time.Now().Add(2 * time.Second)
	for opened == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if opened != 1 {
		t.Errorf("点原因行应打开系统设置面板一次，实际 %d", opened)
	}

	// 对方操作权限为禁止 → 不可点。
	if got := accessibilityRowAction(false); got != nil {
		t.Errorf("对方禁止不该可点")
	}
}

// 两种失败错误码都能被 errors.Is(…, ErrPermissionDenied) 认出（既有判定不变），
// 但只有本机那条满足 errors.Is(…, ErrLocalPermission)。
func TestLocalPermissionIsSubsetOfPermissionDenied(t *testing.T) {
	local := fmt.Errorf("%w：%s", input.ErrLocalPermission, "请到 系统设置")
	remote := fmt.Errorf("%w：%s", input.ErrPermissionDenied, "对方设备（X）的操作权限为禁止")

	for name, err := range map[string]error{"本机": local, "对方": remote} {
		if !errors.Is(err, input.ErrPermissionDenied) {
			t.Errorf("%s 错误应满足 ErrPermissionDenied：%v", name, err)
		}
	}
	if !errors.Is(local, input.ErrLocalPermission) {
		t.Errorf("本机错误应满足 ErrLocalPermission")
	}
	if errors.Is(remote, input.ErrLocalPermission) {
		t.Errorf("对方禁止不该被当成本机缺授权")
	}
}

// triggerAccessibilityGuidance 不阻塞调用方（弹框/起进程在 goroutine 里）。
func TestTriggerAccessibilityGuidanceDoesNotBlock(t *testing.T) {
	resetPermState(t)
	accessibilitySupported = true
	release := make(chan struct{})
	promptPermission = func() bool {
		<-release // 模拟系统对话框阻塞
		return false
	}
	openAccessibility = func() error { return nil }

	start := time.Now()
	triggerAccessibilityGuidance()
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Errorf("triggerAccessibilityGuidance 阻塞了 %v", d)
	}
	// 托盘回调（点了可点原因行）也一样：不阻塞主线程。
	fn := accessibilityRowAction(true)
	if fn == nil {
		t.Fatalf("应有可点回调")
	}
	close(release)
	start = time.Now()
	fn()
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Errorf("OnOpenAccessibility 回调阻塞了 %v", d)
	}
}
