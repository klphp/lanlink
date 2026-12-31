package tray

import (
	"fmt"
	"strings"
	"sync"
)

// 本文件把托盘菜单里的用户可见文案抽成稳定的「文案键」。
//
// 为什么要这样：托盘文案在 Go 侧渲染，界面语言却由前端决定。按项目规则
// 后端不内置翻译表（只认键，译文在前端 locales 里），所以由前端把当前语言
// 下 tray.* 这一组译文整段推给后端（AppService.SetLocale），后端把它落到
// 数据目录的状态文件里 —— 下次启动在窗口挂载之前就能按上次的语言画托盘，
// 托盘常驻、从没开过窗口时也不会退回中文。
//
// 默认值就是历史写死的中文原文（逐字一致），只在还没推送过 / 词条缺失时兜底。

// 文案键。前端 frontend/src/i18n/locales/{zh-CN,en-US}.ts 里必须有同名条目。
const (
	KeyStatusFormat      = "tray.statusFormat"       // %d 在线台数
	KeyControlErrorFmt   = "tray.controlErrorFormat" // %s 失败原因
	KeyControl           = "tray.control"
	KeyCapture           = "tray.capture"
	KeySendFiles         = "tray.sendFiles"
	KeySharedDirs        = "tray.sharedDirs"
	KeyRemoteSettings    = "tray.remoteSettings"
	KeyMySharedDirs      = "tray.mySharedDirs"
	KeyOpenScreenshotDir = "tray.openScreenshotDir"
	KeyViewClipboard     = "tray.viewClipboard"
	KeySettings          = "tray.settings"
	KeyQuit              = "tray.quit"
	KeyOfflineSuffix     = "tray.offlineSuffix"
	KeyNoSharedDirs      = "tray.noSharedDirs"
	KeyLoadingShared     = "tray.loadingShared"
	KeyDirFormat         = "tray.dirFormat" // %s 路径、%s 权限档
	KeyAccessRO          = "tray.access.ro"
	KeyAccessRW          = "tray.access.rw"
	KeyAccessModify      = "tray.access.modify"
	KeyModeKeyboard      = "tray.controlMode.keyboard"
	KeyModeMouse         = "tray.controlMode.mouse"
	KeyModeBoth          = "tray.controlMode.both"
	KeyModeOff           = "tray.controlMode.off"
)

// KeyPrefix 托盘文案键的统一前缀：前端按它筛出要推给后端的条目。
const KeyPrefix = "tray."

// defaultLabels 中文原文（历史写死文案，逐字照抄）。
var defaultLabels = map[string]string{
	KeyStatusFormat:      "LanLink · 在线 · %d 台设备",
	KeyControlErrorFmt:   "键盘鼠标控制未开始：%s",
	KeyControl:           "键盘鼠标控制",
	KeyCapture:           "屏幕截图",
	KeySendFiles:         "发送文件…",
	KeySharedDirs:        "共享目录",
	KeyRemoteSettings:    "远程设置",
	KeyMySharedDirs:      "我的共享目录",
	KeyOpenScreenshotDir: "打开截图保存目录",
	KeyViewClipboard:     "查看剪贴板内容",
	KeySettings:          "设置选项",
	KeyQuit:              "退出 LanLink",
	KeyOfflineSuffix:     "（离线）",
	KeyNoSharedDirs:      "（未共享目录）",
	KeyLoadingShared:     "（正在读取…）",
	KeyDirFormat:         "%s（%s）",
	KeyAccessRO:          "只读",
	KeyAccessRW:          "读写",
	KeyAccessModify:      "全部",
	KeyModeKeyboard:      "键盘控制",
	KeyModeMouse:         "鼠标控制",
	KeyModeBoth:          "键鼠控制",
	KeyModeOff:           "关闭",
}

var (
	labelsMu  sync.RWMutex
	curLabels = cloneLabels(defaultLabels)
)

func cloneLabels(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// SetLabels 用前端推来的译文替换托盘文案。只认已登记的 tray.* 键；缺的键
// 保留默认（中文）。传空 map 等价于回到默认中文。菜单可能被并发渲染，这里加锁。
func SetLabels(m map[string]string) {
	next := cloneLabels(defaultLabels)
	for k, v := range m {
		if !strings.HasPrefix(k, KeyPrefix) || strings.TrimSpace(v) == "" {
			continue
		}
		if _, ok := next[k]; !ok {
			continue
		}
		next[k] = v
	}
	labelsMu.Lock()
	curLabels = next
	labelsMu.Unlock()
}

// Label 取当前语言的托盘文案；键没登记时返回键本身（便于发现漏登记）。
func Label(key string) string {
	labelsMu.RLock()
	defer labelsMu.RUnlock()
	if v, ok := curLabels[key]; ok {
		return v
	}
	return key
}

// SprintfLabel 取文案后格式化（%d / %s）。
func SprintfLabel(key string, args ...any) string {
	return fmt.Sprintf(Label(key), args...)
}

// AllLabelKeys 全部托盘文案键（测试与文档用）。
func AllLabelKeys() []string {
	keys := make([]string, 0, len(defaultLabels))
	for k := range defaultLabels {
		keys = append(keys, k)
	}
	return keys
}

// 菜单渲染用到的拼装函数（都走 Label，语言切换后立即生效）。

func statusLine(online int) string { return SprintfLabel(KeyStatusFormat, online) }

func controlErrorLine(reason string) string { return SprintfLabel(KeyControlErrorFmt, reason) }

func offlineSuffix() string { return Label(KeyOfflineSuffix) }

// remoteSharedAccessLabel 权限档位括注（与界面 settings.shared.access.* 同口径）。
func remoteSharedAccessLabel(access string) string {
	switch access {
	case "ro":
		return Label(KeyAccessRO)
	case "rw":
		return Label(KeyAccessRW)
	case "modify":
		return Label(KeyAccessModify)
	default:
		return access
	}
}

// remoteSharedDirLabel 目录项标签：目录路径 + 权限档位括注。
func remoteSharedDirLabel(e RemoteSharedEntry) string {
	if a := remoteSharedAccessLabel(e.Access); a != "" {
		return SprintfLabel(KeyDirFormat, e.Path, a)
	}
	return e.Path
}

// deviceLabel 设备在菜单里的显示名；离线时括注「（离线）」。回调传设备 ID，不传显示名。
func deviceLabel(d Device) string {
	if d.Online {
		return d.Name
	}
	return d.Name + offlineSuffix()
}

// modeLabel 把键鼠控制的模式取值（线协议取值，不翻译）翻成菜单显示标签。
func modeLabel(mode string) string {
	switch mode {
	case ControlModeKeyboard:
		return Label(KeyModeKeyboard)
	case ControlModeMouse:
		return Label(KeyModeMouse)
	case ControlModeBoth:
		return Label(KeyModeBoth)
	case ControlModeOff:
		return Label(KeyModeOff)
	}
	return mode
}
