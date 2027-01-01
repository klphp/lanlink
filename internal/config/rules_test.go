package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 这个测试守护 docs/rules.md 里"可以机器判定"的那几条。
//
// 为什么要盯发布形态而不是只测函数：这些配置项写错了不会报错，
// 只会让功能静默失效（比如 i18n 开着但没有 locales、更新开着但没有仓库），
// 人眼很难发现。这里直接读仓库里真实的 config/app.yaml。

func loadShipped(t *testing.T) *Config {
	t.Helper()
	root := filepath.Join("..", "..", "config")
	appYAML, err := os.ReadFile(filepath.Join(root, "app.yaml"))
	if err != nil {
		t.Fatalf("读不到 app.yaml: %v", err)
	}
	winYAML, err := os.ReadFile(filepath.Join(root, "windows.yaml"))
	if err != nil {
		t.Fatalf("读不到 windows.yaml: %v", err)
	}
	cfg, err := Parse(appYAML, winYAML)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	return cfg
}

// 规则 2 + 5：多语言由配置控制，且配置本身必须自洽。
func TestI18nConfigIsSane(t *testing.T) {
	cfg := loadShipped(t)

	if cfg.I18n.Enabled {
		if len(cfg.I18n.Locales) == 0 {
			t.Fatal("i18n.enabled=true 但 locales 为空：界面没有可切换的语言")
		}
		// defaultLocale 留空 = 跟随系统语言（运行时在 locales 里挑一个），不算错。
		if cfg.I18n.DefaultLocale != "" {
			found := false
			for _, l := range cfg.I18n.Locales {
				if l == cfg.I18n.DefaultLocale {
					found = true
				}
			}
			if !found {
				t.Fatalf("defaultLocale=%q 不在 locales %v 里：启动会加载不到词条",
					cfg.I18n.DefaultLocale, cfg.I18n.Locales)
			}
		}
		if cfg.I18n.FallbackLocale == "" {
			t.Error("fallbackLocale 为空：缺词条时会显示 key 原文")
		}
	}
}

// 规则 1：更新一旦开启，就必须配全，否则用户永远收不到更新（且没有报错）。
func TestUpdateConfigIsCompleteWhenEnabled(t *testing.T) {
	cfg := loadShipped(t)
	if !cfg.Update.Enabled {
		t.Skip("update.enabled=false：模板默认关闭，开启前无需检查")
	}
	if cfg.Update.Provider != "github" && cfg.Update.ManifestURL == "" {
		t.Fatalf("provider=%q 但没有 manifestUrl", cfg.Update.Provider)
	}
	if cfg.Update.Provider == "github" && cfg.Update.Repository == "" {
		t.Fatal("provider=github 但 repository 为空：检查更新会一直失败")
	}
	if cfg.Update.ChecksumAsset == "" {
		t.Error("checksumAsset 为空：下载包不做校验，损坏了也照装")
	}
}

// i18n 例外名单：模板不变量是「可选功能默认关、不自带副作用」，但已登记在
// 此的仓库（模块路径 → 理由）显式开了 i18n，属有意例外，不因此放宽断言。
var i18nEnabledExceptions = map[string]string{
	"github.com/klphp/lanlink": "开源应用，英文用户需要多语言（中英双语界面 + 托盘文案）",
}

// modulePath 读 go.mod 的 module 行（判断是不是登记过的例外仓库）。
func modulePath(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatalf("读不到 go.mod: %v", err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module "))
		}
	}
	t.Fatal("go.mod 里找不到 module 行")
	return ""
}

// 规则 5（耦合性指标）：每个可选功能都必须有自己的开关字段，且模板默认值
// 必须是「不产生副作用」—— 想用哪个功能由使用方显式打开。
// 这条测的是"能不能只靠配置关掉一个功能"——字段存在且默认值明确。
func TestOptionalFeaturesHaveSwitches(t *testing.T) {
	cfg := loadShipped(t)

	// i18n 的模板默认值必须是 false。本项目（开源、英文用户要用）显式开了
	// enabled: true —— 那是登记在 i18nEnabledExceptions 里的例外，不是把断言
	// 放宽；没登记的仓库开着就是错。
	if cfg.I18n.Enabled {
		mod := modulePath(t)
		if _, ok := i18nEnabledExceptions[mod]; !ok {
			t.Errorf("i18n 默认应为 false（模板不应自带副作用）：%s 未登记在例外名单", mod)
		}
		// 开着就必须配全，否则界面没有可切换的语言（TestI18nConfigIsSane 也守这条）。
		if len(cfg.I18n.Locales) == 0 {
			t.Error("i18n 开着但 locales 为空：界面没有可切换的语言")
		}
	}
	if cfg.Update.Enabled {
		t.Error("update 默认应为 false：没有仓库时开着只会报错")
	}
	// AI.Enabled 是指针（要区分"没写"和"显式 false"），显式 true 才算开启
	if cfg.AI.Enabled != nil && *cfg.AI.Enabled {
		t.Error("ai 默认应为 false/未写：没有配置接口时开着毫无意义")
	}
}

// 规则 2：对外文案一律英文，所以模板的默认语言必须是 en-US。
// 改回 zh-CN 会让每个新建应用一出生就是中文界面，而这是配置，改它不用改代码 ——
// 也就是说没有任何编译期提示。
//
// 本项目的口径：中文系统默认 zh-CN、其它系统默认 en-US（跟随系统），落法是
// app.yaml 的 defaultLocale 留空、由运行时按系统语言决定（见
// internal/services/locale.go 的 systemDefaultLocale）。所以这里校验的是
// 「没有写死 zh-CN」+ 缺词条回退必须是 en-US。
func TestTemplateDefaultsToEnglish(t *testing.T) {
	cfg := loadShipped(t)
	if cfg.I18n.DefaultLocale == "zh-CN" {
		t.Fatal("defaultLocale 不应写死 zh-CN：留空表示跟随系统语言")
	}
	if cfg.I18n.DefaultLocale != "" && cfg.I18n.DefaultLocale != "en-US" {
		t.Fatalf("defaultLocale 只能是空（跟随系统）或 en-US，实际是 %q", cfg.I18n.DefaultLocale)
	}
	if cfg.I18n.FallbackLocale != "en-US" {
		t.Errorf("fallbackLocale 应为 en-US，实际是 %q（缺词条时会回退到另一种语言）",
			cfg.I18n.FallbackLocale)
	}
}
