package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/klphp/lanlink/internal/tray"
)

// 本文件是「界面语言」的唯一落盘处。
//
// 为什么需要它：界面语言在前端（localStorage），托盘文案却在 Go 侧渲染。
// 前端切换语言时调 AppService.SetLocale 把当前语言 + 该语言下的托盘译文
// （tray.* 那组）交给后端，后端原子写到数据目录的 locale.json；下次启动
// 在窗口挂载之前就能按上次的语言把托盘画对（托盘常驻、没开过窗口也不退回中文）。
//
// 文件名固定 locale.json，与 settings.json / shared.json 同目录（os.UserConfigDir()/lanlink）。

// LocaleState 语言状态。Locale 是当前语言；Labels 是该语言下 tray.* 的译文。
type LocaleState struct {
	Locale string            `json:"locale"`
	Labels map[string]string `json:"labels,omitempty"`
}

var localeMu sync.Mutex

// localeStatePath 返回 locale.json 的路径。dir 为空时用 os.UserConfigDir()/lanlink。
func localeStatePath(dir string) (string, error) {
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(base, "lanlink")
	}
	return filepath.Join(dir, "locale.json"), nil
}

// LoadLocaleState 读语言状态。文件不存在或损坏时返回零值（不报错）：语言是
// 可有可无的状态，读不到就按默认语言走，不能让它挡住启动。
func LoadLocaleState(dir string) LocaleState {
	p, err := localeStatePath(dir)
	if err != nil {
		return LocaleState{}
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return LocaleState{}
	}
	var st LocaleState
	if err := json.Unmarshal(raw, &st); err != nil {
		return LocaleState{}
	}
	return st
}

// SaveLocaleState 原子写语言状态（tmp → fsync → rename）。
func SaveLocaleState(dir string, st LocaleState) error {
	p, err := localeStatePath(dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, p)
}

// systemDefaultLocale 系统界面语言。中文系统 → zh-CN，其它 → en-US（对外文案英文）。
// 具体探测在各平台的 locale_<os>.go 里。
func systemDefaultLocale() string {
	if l := detectSystemLocale(); isChineseLocale(l) {
		return "zh-CN"
	}
	return "en-US"
}

func isChineseLocale(l string) bool {
	l = strings.ToLower(strings.TrimSpace(l))
	return strings.HasPrefix(l, "zh")
}

// resolveLocale 生效语言：内存里的当前值 → locale.json → config 的 defaultLocale
// （非空时以配置为准）→ 系统语言。
func (s *AppService) resolveLocale() string {
	localeMu.Lock()
	defer localeMu.Unlock()
	if s.curLocale == "" {
		st := LoadLocaleState(s.LocaleDir)
		s.curLocale = st.Locale
		if s.curLocale == "" && s.Config != nil {
			s.curLocale = strings.TrimSpace(s.Config.I18n.DefaultLocale)
		}
		if s.curLocale == "" {
			s.curLocale = systemDefaultLocale()
		}
	}
	return s.curLocale
}

// CurrentLocale 当前生效语言（托盘等 Go 侧渲染用）。
func (s *AppService) CurrentLocale() string { return s.resolveLocale() }

// SetLocale 前端切换语言时调用：记下当前语言与托盘译文，落盘并通知托盘重建。
// 未知语言（不在 config 的 locales 列表里）直接报错，不静默改状态。
func (s *AppService) SetLocale(locale string, labels map[string]string) error {
	locale = strings.TrimSpace(locale)
	if locale == "" {
		return errors.New("locale 为空")
	}
	if s.Config != nil && len(s.Config.I18n.Locales) > 0 {
		ok := false
		for _, l := range s.Config.I18n.Locales {
			if l == locale {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf("未知语言 %q（可用：%s）", locale, strings.Join(s.Config.I18n.Locales, ", "))
		}
	}
	// 只留托盘文案键，别把界面词条整表落盘。
	keep := make(map[string]string, len(labels))
	for k, v := range labels {
		if strings.HasPrefix(k, tray.KeyPrefix) && strings.TrimSpace(v) != "" {
			keep[k] = v
		}
	}
	if err := SaveLocaleState(s.LocaleDir, LocaleState{Locale: locale, Labels: keep}); err != nil {
		return err
	}
	localeMu.Lock()
	s.curLocale = locale
	localeMu.Unlock()
	if s.OnLocaleChange != nil {
		s.OnLocaleChange(locale, keep)
	}
	return nil
}
