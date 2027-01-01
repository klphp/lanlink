package main

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/input"
)

// resetPermState 把节流状态与注入函数复原，测试之间不互相影响。
//
// 注入变量是包级全局，任何由 triggerAccessibilityGuidance / accessibilityRowAction
// 起的 goroutine 都必须在用例结束前等到完成信号（否则 -race 下会报
// cleanup 写、goroutine 读的数据竞争）。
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

// 已经授权（PromptPermission 返回 true）时不再去开设置面板；
// 而且不能白占 10 秒节流窗口（下一次真失败仍要能引导）。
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
	// 同一时刻（在 10 秒窗口内）改成「未授权」：仍应能弹并打开面板。
	promptPermission = func() bool { prompted++; return false }
	promptAccessibilityPermission()
	if prompted != 2 || opened != 1 {
		t.Fatalf("已授权那次不该占掉节流窗口：prompted=%d opened=%d", prompted, opened)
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
	opened := make(chan struct{}, 4)
	openAccessibility = func() error { opened <- struct{}{}; return nil }
	fn := accessibilityRowAction(true)
	if fn == nil {
		t.Fatalf("本机缺授权时应有可点回调")
	}
	fn()
	select {
	case <-opened:
	case <-time.After(2 * time.Second):
		t.Fatalf("点原因行应打开系统设置面板一次")
	}
	// 等 goroutine 干完再往下（避免 cleanup 改注入变量与 goroutine 读竞争）。
	time.Sleep(20 * time.Millisecond)
	select {
	case <-opened:
		t.Errorf("点一次原因行只该开一次设置面板")
	default:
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
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	promptPermission = func() bool {
		entered <- struct{}{}
		<-release // 模拟系统对话框阻塞
		return false
	}
	opened := make(chan struct{}, 2)
	openAccessibility = func() error { opened <- struct{}{}; return nil }

	start := time.Now()
	triggerAccessibilityGuidance()
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Errorf("triggerAccessibilityGuidance 阻塞了 %v", d)
	}
	// 等 goroutine 进到阻塞点再放行，然后等它彻底跑完（防 -race 竞争）。
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("引导 goroutine 没跑到 promptPermission")
	}
	close(release)
	select {
	case <-opened:
	case <-time.After(2 * time.Second):
		t.Fatal("引导 goroutine 没去开设置面板")
	}
	time.Sleep(20 * time.Millisecond)

	// 托盘回调（点了可点原因行）也一样：不阻塞主线程。
	fn := accessibilityRowAction(true)
	if fn == nil {
		t.Fatalf("应有可点回调")
	}
	start = time.Now()
	fn()
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Errorf("OnOpenAccessibility 回调阻塞了 %v", d)
	}
	select {
	case <-opened:
	case <-time.After(2 * time.Second):
		t.Fatal("OnOpenAccessibility 没去开设置面板")
	}
	time.Sleep(20 * time.Millisecond)
}
