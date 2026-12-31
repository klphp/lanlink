package services

import (
	"fmt"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// sendFilesHost 是「发送文件」多选文件框要挂的宿主窗口。
//
// 绑定方法签名不能带 application.Window 参数（前端也要调 PickSendFiles），
// 所以宿主窗口走这条带外通道：托盘的 OnSendFiles 先 resolveHostWindow 拿到
// 窗口（Current → GetAll → Open+轮询三路兜底），SetSendFilesHost 写进来，再调
// PickSendFiles。不定时留 nil，PickSendFiles 会退回 app.Window.Current()。
var (
	sendFilesHostMu sync.Mutex
	sendFilesHost   application.Window
)

// SetSendFilesHost 设置「发送文件」对话框的宿主窗口（nil 表示清掉，退回
// 当前窗口）。只由托盘回调在每次选文件前写入。
func SetSendFilesHost(w application.Window) {
	sendFilesHostMu.Lock()
	sendFilesHost = w
	sendFilesHostMu.Unlock()
}

func currentSendFilesHost() application.Window {
	sendFilesHostMu.Lock()
	w := sendFilesHost
	sendFilesHostMu.Unlock()
	return w
}

// openSendFileDialog 打开多选文件对话框（包级函数变量，单测可替换以断言宿主
// 窗口确实传到了对话框）。宿主窗口为 nil 时退回 app.Window.Current()；
// 仍为 nil 就不挂（按原路径弹，只是不一定前置，调用方会记 warn）。
var openSendFileDialog = func(host application.Window) ([]string, error) {
	app := application.Get()
	if app == nil {
		return nil, ErrUnavailable
	}
	dlg := app.Dialog.OpenFileWithOptions(&application.OpenFileDialogOptions{
		CanChooseFiles:          true,
		AllowsMultipleSelection: true,
		Title:                   "选择要发送的文件",
	})
	if host == nil {
		host = app.Window.Current()
	}
	if host != nil {
		dlg.AttachToWindow(host)
	}
	paths, err := dlg.PromptForMultipleSelection()
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "cancel") {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: %w", ErrSharedPickFailed, err)
	}
	if len(paths) == 0 {
		return nil, nil
	}
	return paths, nil
}
