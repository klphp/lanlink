package settings

import (
	"path/filepath"
	"strings"
	"testing"
)

// 旧 settings.json 里带 jpeg / 42 时能正常加载，运行期一律按 png / 99 走，
// 文件原样不动、不报错。
func TestLegacyScreenshotFormatAndClipboardLimitNormalized(t *testing.T) {
	st, dir := newStore(t)
	path := filepath.Join(dir, fileName)
	const legacy = `{"screenshotFormat":"jpeg","clipboardLimit":42,"deviceName":"x"}`
	writeFile(t, path, legacy)

	got, err := st.Get()
	if err != nil {
		t.Fatalf("旧文件应能加载，得到 %v", err)
	}
	if got.ScreenshotFormat != FixedScreenshotFormat {
		t.Errorf("旧值 jpeg 运行期应按 %q 走，实际 %q", FixedScreenshotFormat, got.ScreenshotFormat)
	}
	if got.ClipboardLimit != FixedClipboardLimit {
		t.Errorf("旧值 42 运行期应按 %d 走，实际 %d", FixedClipboardLimit, got.ClipboardLimit)
	}
	if onDisk := readFile(t, path); onDisk != legacy {
		t.Errorf("归一化不该改写文件，实际 %q", onDisk)
	}
}

// 本机 Set / Patch 传 jpeg 或非 99 的条数要被拒（值固定，不给改）。
func TestSetRejectsNonFixedScreenshotFormatAndClipboardLimit(t *testing.T) {
	st, dir := newStore(t)
	if err := st.Set(Default()); err != nil {
		t.Fatalf("Set 默认值失败: %v", err)
	}
	prev, err := st.Get()
	if err != nil {
		t.Fatalf("Get 失败: %v", err)
	}

	if _, err := st.Patch(func(s *Settings) error { s.ScreenshotFormat = FormatJPEG; return nil }); err == nil {
		t.Fatalf("本机把 screenshotFormat 改成 jpeg 应被拒")
	} else if !strings.Contains(err.Error(), "screenshotFormat") {
		t.Errorf("错误应点名 screenshotFormat，实际: %v", err)
	}
	if _, err := st.Patch(func(s *Settings) error { s.ClipboardLimit = 42; return nil }); err == nil {
		t.Fatalf("本机把 clipboardLimit 改成 42 应被拒")
	} else if !strings.Contains(err.Error(), "clipboardLimit") {
		t.Errorf("错误应点名 clipboardLimit，实际: %v", err)
	}

	after, err := st.Get()
	if err != nil {
		t.Fatalf("Get 失败: %v", err)
	}
	if after.ScreenshotFormat != prev.ScreenshotFormat || after.ClipboardLimit != prev.ClipboardLimit {
		t.Errorf("被拒的改动不该生效：prev=%+v after=%+v", prev, after)
	}
	if _, err := filepath.Abs(dir); err != nil {
		t.Fatalf("unreachable: %v", err)
	}
}
