package i18n

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 这个测试守护 docs/rules.md 规则 2 的后半句：
// 「任何用户可见文案都必须走 i18n key，包括后端返回给界面的错误提示」。
//
// 后端只发键，翻译在前端的 locales 里 —— 于是「加了键但没人翻」会表现为
// 界面上直接显示 err.xxx.yyy，用户看不出发生了什么。这种错编译不报、
// 单测不报、只有点到那个错误才看得见，所以做成机器判定。

var localeEntry = regexp.MustCompile(`"([a-zA-Z0-9_.\-]+)"\s*:\s*(["\x60])`)

func loadLocale(t *testing.T, name string) map[string]bool {
	t.Helper()
	path := filepath.Join("..", "..", "frontend", "src", "i18n", "locales", name)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读不到词条文件 %s: %v", name, err)
	}
	keys := make(map[string]bool)
	for _, m := range localeEntry.FindAllStringSubmatch(string(raw), -1) {
		keys[m[1]] = true
	}
	if len(keys) == 0 {
		t.Fatalf("%s 里一个词条都没解析出来：格式变了？", name)
	}
	return keys
}

// 每个后端键都必须在每种语言的词条文件里存在。
func TestEveryBackendKeyHasTranslations(t *testing.T) {
	locales := []string{"en-US.ts", "zh-CN.ts"}
	dicts := make(map[string]map[string]bool, len(locales))
	for _, l := range locales {
		dicts[l] = loadLocale(t, l)
	}

	var missing []string
	for _, key := range All() {
		for _, l := range locales {
			if !dicts[l][string(key)] {
				missing = append(missing, l+" 缺 "+string(key))
			}
		}
	}
	if len(missing) > 0 {
		t.Fatalf("后端会把这些键发给界面，但词条里没有，用户会看到键名：\n  %s",
			strings.Join(missing, "\n  "))
	}
}

// Error() 的形态是前端拆 `key|detail` 的依据，别改。
func TestErrorFormat(t *testing.T) {
	if got := Err(ErrUpdateNotEnabled, "").Error(); got != "err.update.notEnabled" {
		t.Fatalf("裸键应为键本身，得到 %q", got)
	}
	got := Err(ErrUpdateDownloadTimeout, "https://example.com/r").Error()
	if got != "err.update.downloadTimeout|https://example.com/r" {
		t.Fatalf("带 detail 的形态不对: %q", got)
	}

	key, detail := Split(got)
	if key != ErrUpdateDownloadTimeout || detail != "https://example.com/r" {
		t.Fatalf("Split 拆错: %q / %q", key, detail)
	}

	// detail 里本身带竖线时不能丢后半截（URL 里少见，但别假设）
	key2, detail2 := Split("err.a.b|x|y")
	if key2 != "err.a.b" || detail2 != "x|y" {
		t.Fatalf("Split 应只切第一个竖线: %q / %q", key2, detail2)
	}
}
