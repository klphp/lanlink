package services

import (
	"path/filepath"
	"testing"

	"github.com/klphp/lanlink/internal/config"
	"github.com/klphp/lanlink/internal/tray"
)

func TestSaveAndLoadLocaleStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	labels := map[string]string{tray.KeyQuit: "Quit LanLink", tray.KeyCapture: "Screenshot"}
	if err := SaveLocaleState(dir, LocaleState{Locale: "en-US", Labels: labels}); err != nil {
		t.Fatalf("写语言状态失败：%v", err)
	}
	st := LoadLocaleState(dir)
	if st.Locale != "en-US" {
		t.Errorf("Locale 应为 en-US，实际 %q", st.Locale)
	}
	if st.Labels[tray.KeyQuit] != "Quit LanLink" {
		t.Errorf("Labels 未保存：%+v", st.Labels)
	}
	// 文件不存在时返回零值、不报错（不能挡住启动）。
	if got := LoadLocaleState(filepath.Join(dir, "nope")); got.Locale != "" || len(got.Labels) != 0 {
		t.Errorf("缺文件应返回零值，实际 %+v", got)
	}
}

func TestSetLocalePersistsAndNotifies(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{}
	cfg.I18n.Locales = []string{"zh-CN", "en-US"}

	var gotLocale string
	var gotLabels map[string]string
	calls := 0
	svc := &AppService{Config: cfg, LocaleDir: dir}
	svc.OnLocaleChange = func(locale string, labels map[string]string) {
		calls++
		gotLocale, gotLabels = locale, labels
	}

	// 混进非 tray. 的键（界面词条）不能落盘。
	err := svc.SetLocale("en-US", map[string]string{
		tray.KeyQuit:     "Quit LanLink",
		"settings.title": "Settings",
	})
	if err != nil {
		t.Fatalf("SetLocale 失败：%v", err)
	}
	if calls != 1 || gotLocale != "en-US" {
		t.Errorf("应通知一次 en-US，实际 calls=%d locale=%q", calls, gotLocale)
	}
	if _, ok := gotLabels["settings.title"]; ok {
		t.Error("非 tray. 前缀的键不该传给托盘")
	}
	st := LoadLocaleState(dir)
	if st.Locale != "en-US" || st.Labels[tray.KeyQuit] != "Quit LanLink" {
		t.Errorf("落盘内容不符：%+v", st)
	}
	if svc.CurrentLocale() != "en-US" {
		t.Errorf("CurrentLocale 应为 en-US，实际 %q", svc.CurrentLocale())
	}

	// 不在可用语言列表里 → 报错且不改状态。
	if err := svc.SetLocale("ja-JP", nil); err == nil {
		t.Error("未知语言应报错")
	}
	if svc.CurrentLocale() != "en-US" {
		t.Errorf("失败后不该改状态，实际 %q", svc.CurrentLocale())
	}
}

// 生效语言优先级：已存 locale.json > config 的 defaultLocale（显式写了） > 系统语言。
func TestResolveLocalePrecedence(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{}
	cfg.I18n.Locales = []string{"zh-CN", "en-US"}

	// 什么都没写 → 跟随系统（只会是 zh-CN 或 en-US 之一）。
	svc := &AppService{Config: cfg, LocaleDir: dir}
	if got := svc.resolveLocale(); got != "zh-CN" && got != "en-US" {
		t.Errorf("跟随系统时也应落到 zh-CN/en-US，实际 %q", got)
	}

	// config 显式写了 → 以配置为准。
	cfg2 := &config.Config{}
	cfg2.I18n.Locales = []string{"zh-CN", "en-US"}
	cfg2.I18n.DefaultLocale = "en-US"
	if got := (&AppService{Config: cfg2, LocaleDir: dir}).resolveLocale(); got != "en-US" {
		t.Errorf("config 显式 defaultLocale 应生效，实际 %q", got)
	}

	// locale.json 里有 → 优先于 config。
	if err := SaveLocaleState(dir, LocaleState{Locale: "zh-CN"}); err != nil {
		t.Fatal(err)
	}
	if got := (&AppService{Config: cfg2, LocaleDir: dir}).resolveLocale(); got != "zh-CN" {
		t.Errorf("已存的语言应优先于 config，实际 %q", got)
	}
}

// 新装默认语言：中文系统 zh-CN，其它 en-US。
func TestSystemDefaultLocale(t *testing.T) {
	if !isChineseLocale("zh_CN") || !isChineseLocale("zh-Hans-CN") || !isChineseLocale("ZH") {
		t.Error("中文系统 locale 应被认成中文")
	}
	if isChineseLocale("en_US") || isChineseLocale("ja_JP") || isChineseLocale("") {
		t.Error("非中文系统不该被认成中文")
	}
	if got := systemDefaultLocale(); got != "zh-CN" && got != "en-US" {
		t.Errorf("系统默认语言只能落在 zh-CN / en-US，实际 %q", got)
	}
}
