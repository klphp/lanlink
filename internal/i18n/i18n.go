// Package i18n 后端用户可见文案的稳定键。
//
// # 为什么后端不直接返回句子
//
// 文案要能跟着界面语言走。Go 侧如果内置一份翻译表，就有了两份真相
// （前端 locales + 后端词条），改一处忘一处，最终必然有一条文案是
// 另一种语言。约定改成：**后端只发 key，前端用 t() 翻**。
//
// # 错误值的形态
//
//	err.<域>.<名字>
//	err.<域>.<名字>|<detail>
//
// 需要带上具体信息（尺寸、链接）时在后面接竖线，前端按第一个竖线切开：
// 左边查词条，右边填进词条里的 {detail}。键里不带参数，参数只出现在
// detail 段，这样词条可以按各语言的语序自由摆放。
//
// # 例外
//
// 外部服务（模型供应商、GitHub）返回的原文不可能有词条，这类错误直接
// 当普通字符串向上抛；前端 t() 查不到就原样显示。这是设计上的例外，
// 不是漏翻 —— 别为了「统一」去翻译别人家的报错。
package i18n

import "strings"

// Key 一个消息键。它自己就是 error：取不到翻译时至少能显示出键名，
// 比空白好排查（这条和前端 t() 的回退策略一致）。
type Key string

// Error 实现 error 接口。
func (k Key) Error() string { return string(k) }

// Message 带 detail 的错误值。Error() 输出 `key|detail`，前端据此拆开。
type Message struct {
	Key    Key
	Detail string
}

func (m Message) Error() string {
	if m.Detail == "" {
		return string(m.Key)
	}
	return string(m.Key) + "|" + m.Detail
}

// Err 生成一个错误。detail 为空时就是裸键。
func Err(k Key, detail string) error {
	if detail == "" {
		return k
	}
	return Message{Key: k, Detail: detail}
}

// Split 拆 `key|detail`。给测试和需要判断键的地方用。
func Split(errText string) (Key, string) {
	if i := strings.IndexByte(errText, '|'); i >= 0 {
		return Key(errText[:i]), errText[i+1:]
	}
	return Key(errText), ""
}

// 后端自己的文案键。加一个键就要在 frontend/src/i18n/locales/ 下
// 每种语言各加一条 —— i18n_test.go 会把这条当闸门查。
const (
	// AI
	ErrAIUnavailable Key = "err.ai.notInitialized"

	// 窗口
	ErrWindowSizeTooSmall Key = "err.window.sizeTooSmall"

	// 更新
	ErrUpdateNotEnabled      Key = "err.update.notEnabled"
	ErrUpdateDownloadTimeout Key = "err.update.downloadTimeout"
	ErrUpdateRestartFailed   Key = "err.update.restartFailed"
	ErrUpdateNoDownloadURL   Key = "err.update.noDownloadUrl"

	// 更新 · 分类代码。这些键对应 update 包里的哨兵错误（network 等），
	// 界面拿到的是一两个单词的代码，靠词条翻成人话。
	ErrCodeNetwork     Key = "err.code.network"
	ErrCodeRateLimited Key = "err.code.rate_limited"
	ErrCodeNoRelease   Key = "err.code.no_release"
	ErrCodeCheckFailed Key = "err.code.check_failed"

	// 挂载（WebDAV）
	//
	// 本平台不支持把对方共享目录挂到系统文件管理器时用（第一版只做 macOS）。
	ErrMountUnsupported Key = "err.mount.unsupported"
	// ErrMountFailed 挂载对方共享目录失败（detail 是 Go 侧原始错误）。
	ErrMountFailed Key = "err.mount.failed"

	// 键鼠控制（internal/input 的哨兵错误）。这些键由后端发、前端翻。
	ErrInputPermissionDenied Key = "err.input.permissionDenied"
	ErrInputUnsupported      Key = "err.input.unsupported"
	ErrInputInvalidArgument  Key = "err.input.invalidArgument"
	ErrInputInjectFailed     Key = "err.input.injectFailed"
)

// All 全部键。测试与文档生成都从这里取，避免漏登记。
func All() []Key {
	return []Key{
		ErrAIUnavailable,
		ErrWindowSizeTooSmall,
		ErrUpdateNotEnabled,
		ErrUpdateDownloadTimeout,
		ErrUpdateRestartFailed,
		ErrUpdateNoDownloadURL,
		ErrCodeNetwork,
		ErrCodeRateLimited,
		ErrCodeNoRelease,
		ErrCodeCheckFailed,
		ErrMountUnsupported,
		ErrMountFailed,
		ErrInputPermissionDenied,
		ErrInputUnsupported,
		ErrInputInvalidArgument,
		ErrInputInjectFailed,
	}
}
