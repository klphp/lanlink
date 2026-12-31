package services

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// testWindow 嵌入接口，只覆写 Name（宿主窗口断言用）。
type testWindow struct {
	application.Window
	name string
}

func (t *testWindow) Name() string { return t.name }

// 宿主窗口非 nil 时必须原样传到 openSendFileDialog（对话框 AttachToWindow 用）。
func TestPickSendFilesPassesHostWindow(t *testing.T) {
	want := &testWindow{name: "settings"}
	orig := openSendFileDialog
	defer func() { openSendFileDialog = orig }()
	var got application.Window
	openSendFileDialog = func(host application.Window) ([]string, error) {
		got = host
		return []string{"/tmp/a.txt"}, nil
	}
	SetSendFilesHost(want)
	defer SetSendFilesHost(nil)

	svc := &LanlinkService{}
	paths, err := svc.PickSendFiles()
	if err != nil {
		t.Fatalf("PickSendFiles err=%v", err)
	}
	if len(paths) != 1 || paths[0] != "/tmp/a.txt" {
		t.Fatalf("want [/tmp/a.txt], got %v", paths)
	}
	if got == nil || got.Name() != "settings" {
		t.Fatalf("宿主窗口没传到对话框：got=%v", got)
	}
}

// 没设置宿主窗口时传 nil（对话框实现会退回 Current()，这里只断言传下去的是 nil）。
func TestPickSendFilesNoHostWindow(t *testing.T) {
	orig := openSendFileDialog
	defer func() { openSendFileDialog = orig }()
	called := false
	openSendFileDialog = func(host application.Window) ([]string, error) {
		called = true
		if host != nil {
			t.Fatalf("期望传 nil 宿主窗口，got %v", host)
		}
		return nil, nil
	}
	SetSendFilesHost(nil)
	if _, err := (&LanlinkService{}).PickSendFiles(); err != nil {
		t.Fatalf("err=%v", err)
	}
	if !called {
		t.Fatal("openSendFileDialog 没被调用")
	}
}
