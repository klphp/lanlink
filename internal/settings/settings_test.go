package settings

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// newStore 在临时目录里建一个 Store。测试一律用 t.TempDir()，不碰真实用户目录。
func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := New(dir)
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	return st, dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), filePerm); err != nil {
		t.Fatalf("准备文件失败: %v", err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读文件失败: %v", err)
	}
	return string(b)
}

// 文件不存在 = 首次启动：给默认值、不报错、也不写盘。
func TestGetMissingFileReturnsDefaults(t *testing.T) {
	cases := []struct {
		name  string
		field func(Settings) any
		want  any
	}{
		{"configMode", func(s Settings) any { return s.ConfigMode }, ConfigModeLocal},
		{"opPermission", func(s Settings) any { return s.OpPermission }, OpPermissionAllow},
		{"clipboardLimit", func(s Settings) any { return s.ClipboardLimit }, 99},
		{"deviceName", func(s Settings) any { return s.DeviceName }, ""},
		{"receiveDir", func(s Settings) any { return s.ReceiveDir }, "~/Downloads/LanLink"},
		{"screenshotFormat", func(s Settings) any { return s.ScreenshotFormat }, FormatPNG},
		{"autoStart", func(s Settings) any { return s.AutoStart }, false},
	}
	st, dir := newStore(t)
	got, err := st.Get()
	if err != nil {
		t.Fatalf("文件不存在不该报错: %v", err)
	}
	for _, c := range cases {
		if c.field(got) != c.want {
			t.Errorf("%s 默认值应为 %v，实际 %v", c.name, c.want, c.field(got))
		}
	}
	if !strings.HasPrefix(got.ScreenshotDir, "~/") {
		t.Errorf("screenshotDir 应为 ~/ 相对写法，实际 %q", got.ScreenshotDir)
	}
	// 只读不写盘
	if _, err := os.Stat(filepath.Join(dir, fileName)); !os.IsNotExist(err) {
		t.Errorf("仅 Get 不该创建设置文件，stat err=%v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("仅 Get 不该在配置目录留文件，实际 %d 个", len(entries))
	}
}

// 写读往返；第二次写要留下 .bak；文件权限 0600、目录 0700。
func TestSetGetRoundTripAndBackup(t *testing.T) {
	st, dir := newStore(t)
	want := Default()
	want.DeviceName = "study-box"
	want.ConfigMode = ConfigModeFollow
	want.OpPermission = OpPermissionDeny
	want.ClipboardLimit = FixedClipboardLimit
	want.ScreenshotDir = "~/Pictures/shots"
	want.ScreenshotFormat = FixedScreenshotFormat
	want.AutoStart = true
	if err := st.Set(want); err != nil {
		t.Fatalf("第一次 Set 失败: %v", err)
	}
	got, err := st.Get()
	if err != nil {
		t.Fatalf("Get 失败: %v", err)
	}
	if got != want {
		t.Fatalf("往返不一致:\n got %+v\nwant %+v", got, want)
	}
	path := filepath.Join(dir, fileName)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("设置文件不存在: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("设置文件权限应为 0600，实际 %o", perm)
	}
	din, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("目录不存在: %v", err)
	}
	if perm := din.Mode().Perm(); perm != 0o700 {
		t.Errorf("配置目录权限应为 0700，实际 %o", perm)
	}
	// 第一次写没有旧文件，不该生成 .bak
	if _, err := os.Stat(path + bakSuffix); !os.IsNotExist(err) {
		t.Errorf("首次写入不该生成 .bak，stat err=%v", err)
	}

	// 第二次写给不同值：旧的第一次的内容进 .bak
	second := want
	second.DeviceName = "study-box-2"
	if err := st.Set(second); err != nil {
		t.Fatalf("第二次 Set 失败: %v", err)
	}
	bak, err := os.ReadFile(path + bakSuffix)
	if err != nil {
		t.Fatalf("第二次写入后该有 .bak: %v", err)
	}
	if !strings.Contains(string(bak), `"deviceName": "study-box"`) {
		t.Errorf(".bak 应为上一次写入的内容，实际:\n%s", bak)
	}
	if got, _ := st.Get(); got.DeviceName != "study-box-2" {
		t.Errorf("第二次写入后 deviceName 应为 study-box-2，实际 %q", got.DeviceName)
	}
	if _, err := os.Stat(path + tmpSuffix); !os.IsNotExist(err) {
		t.Errorf("成功写入后不该留 .tmp，stat err=%v", err)
	}
}

// 并发 20 个 goroutine 同时改：加锁正确则总量不丢、不 panic。
func TestConcurrencyTwentyGoroutines(t *testing.T) {
	st, _ := newStore(t)
	if err := st.Set(Default()); err != nil {
		t.Fatalf("Set 失败: %v", err)
	}
	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			// 每个 goroutine 各改自己的那一份：增量靠 Patch 的读改写完成，
			// 锁没生效就会丢增量。（用 deviceName 做增量，clipboardLimit 已固定。）
			if _, err := st.Patch(func(s *Settings) error {
				s.DeviceName += "x"
				return nil
			}); err != nil {
				errs <- err
			}
			if i%2 == 0 {
				if _, err := st.Get(); err != nil {
					errs <- err
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("并发操作报错: %v", err)
	}
	got, err := st.Get()
	if err != nil {
		t.Fatalf("Get 失败: %v", err)
	}
	if want := strings.Repeat("x", n); got.DeviceName != want {
		t.Errorf("并发 Patch 后 deviceName 应为 %d 个 x，实际 %q（有更新丢失）", n, got.DeviceName)
	}
}

// 损坏的 JSON：Get 报错并给原因，原文件一个字节都不能变，也不留 .tmp。
func TestCorruptFileIsNotReset(t *testing.T) {
	cases := []struct {
		name    string
		content string
		wantMsg string
	}{
		{"截断", `{"configMode":"local","clipboardLimi`, "JSON 不完整"},
		{"非对象", `[1,2,3]`, "顶层应为 JSON 对象"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st, dir := newStore(t)
			path := filepath.Join(dir, fileName)
			writeFile(t, path, c.content)

			got, err := st.Get()
			if err == nil {
				t.Fatal("坏文件必须报错")
			}
			if !strings.Contains(err.Error(), c.wantMsg) {
				t.Errorf("错误信息应说明原因（含 %q），实际: %v", c.wantMsg, err)
			}
			if _, err := st.Patch(func(s *Settings) error { s.DeviceName = "x"; return nil }); err == nil {
				t.Error("文件损坏时 Patch 必须报错")
			}
			if onDisk := readFile(t, path); onDisk != c.content {
				t.Errorf("坏文件被改写:\n got %q\nwant %q", onDisk, c.content)
			}
			if _, err := os.Stat(path + tmpSuffix); !os.IsNotExist(err) {
				t.Errorf("不该留 .tmp 残留，stat err=%v", err)
			}
			// 首次读坏时用默认值跑
			if got.ConfigMode != ConfigModeLocal || got.ClipboardLimit != 99 {
				t.Errorf("首次读坏时应回落到默认值，实际 %+v", got)
			}
		})
	}
}

// 已知字段写进去以后再「损坏」：应保留上一次读到的可用值。
func TestCorruptAfterGoodReadKeepsLastGood(t *testing.T) {
	st, dir := newStore(t)
	if err := st.Set(Default()); err != nil {
		t.Fatalf("Set 失败: %v", err)
	}
	if _, err := st.Patch(func(s *Settings) error { s.DeviceName = "patch-1"; return nil }); err != nil {
		t.Fatalf("Patch 失败: %v", err)
	}
	last, err := st.Get()
	if err != nil {
		t.Fatalf("Get 失败: %v", err)
	}
	path := filepath.Join(dir, fileName)
	writeFile(t, path, "{ broken")
	// 保证 mtime 变了，触发重载
	bumpMtime(t, path)

	got, err := st.Get()
	if err == nil {
		t.Fatal("外部写坏后必须报错")
	}
	if got != last {
		t.Errorf("应保留上一次可用值 %+v，实际 %+v", last, got)
	}
	if onDisk := readFile(t, path); onDisk != "{ broken" {
		t.Errorf("坏文件不该被改写，实际 %q", onDisk)
	}
}

// 未知字段原样保留：以后加字段不能把用户文件写残。
func TestUnknownFieldsPreserved(t *testing.T) {
	st, dir := newStore(t)
	path := filepath.Join(dir, fileName)
	writeFile(t, path, `{
  "configMode": "follow",
  "futureField": 1,
  "futureObject": {"a": [1, 2, 3]}
}
`)
	if _, err := st.Get(); err != nil {
		t.Fatalf("带未知字段的文件应能读: %v", err)
	}
	if _, err := st.Patch(func(s *Settings) error { s.DeviceName = "unknown-preserved"; return nil }); err != nil {
		t.Fatalf("Patch 失败: %v", err)
	}
	onDisk := readFile(t, path)
	if !strings.Contains(onDisk, `"futureField": 1`) {
		t.Errorf("未知字段 futureField 丢了:\n%s", onDisk)
	}
	if !strings.Contains(onDisk, `"futureObject"`) {
		t.Errorf("未知字段 futureObject 丢了:\n%s", onDisk)
	}
	got, err := st.Get()
	if err != nil {
		t.Fatalf("写回后应可读: %v", err)
	}
	if got.ConfigMode != ConfigModeFollow || got.DeviceName != "unknown-preserved" {
		t.Errorf("已知字段不对: %+v", got)
	}
}

// 非法值报错并点名字段，不静默回落默认值，也不写盘。
func TestInvalidValuesAreRejected(t *testing.T) {
	cases := []struct {
		name      string
		content   string
		wantField string
	}{
		{"opPermission", `{"opPermission":"maybe"}`, "opPermission"},
		{"configMode", `{"configMode":"auto"}`, "configMode"},
		{"screenshotFormat", `{"screenshotFormat":"webp"}`, "screenshotFormat"},
		{"clipboardLimit", `{"clipboardLimit":0}`, "clipboardLimit"},
		{"clipboardLimit负", `{"clipboardLimit":-3}`, "clipboardLimit"},
		{"receiveDir", `{"receiveDir":"relative/dir"}`, "receiveDir"},
		{"screenshotDir", `{"screenshotDir":"relative/shot"}`, "screenshotDir"},
		{"类型不对", `{"clipboardLimit":"many"}`, "clipboardLimit"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st, dir := newStore(t)
			path := filepath.Join(dir, fileName)
			writeFile(t, path, c.content)
			_, err := st.Get()
			if err == nil {
				t.Fatalf("%s 非法值必须报错", c.wantField)
			}
			if !strings.Contains(err.Error(), c.wantField) {
				t.Errorf("错误信息应点名 %s，实际: %v", c.wantField, err)
			}
			if onDisk := readFile(t, path); onDisk != c.content {
				t.Errorf("非法值的文件不该被改写，实际 %q", onDisk)
			}
		})
	}
}

// Set 传非法值直接拒绝，不落盘。
func TestSetRejectsInvalid(t *testing.T) {
	st, dir := newStore(t)
	bad := Default()
	bad.OpPermission = "maybe"
	err := st.Set(bad)
	if err == nil {
		t.Fatal("Set 非法值必须报错")
	}
	if !strings.Contains(err.Error(), "opPermission") {
		t.Errorf("错误信息应点名 opPermission，实际: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, fileName)); !os.IsNotExist(err) {
		t.Errorf("非法 Set 不该创建文件，stat err=%v", err)
	}
}

// 外部改动重载：改文件 mtime 后 Get 拿到新值。
func TestExternalChangeReloads(t *testing.T) {
	st, dir := newStore(t)
	if err := st.Set(Default()); err != nil {
		t.Fatalf("Set 失败: %v", err)
	}
	if got, _ := st.Get(); got.ClipboardLimit != 99 {
		t.Fatalf("初始值应为 99，实际 %d", got.ClipboardLimit)
	}
	path := filepath.Join(dir, fileName)
	writeFile(t, path, `{"configMode":"follow","opPermission":"deny","clipboardLimit":11,"deviceName":"edited","receiveDir":"~/Downloads/LanLink","screenshotDir":"~/Pictures/s","screenshotFormat":"jpeg","autoStart":true}`)
	bumpMtime(t, path)

	got, err := st.Get()
	if err != nil {
		t.Fatalf("手工改完后应能读: %v", err)
	}
	if got.ClipboardLimit != FixedClipboardLimit || got.ConfigMode != ConfigModeFollow || got.OpPermission != OpPermissionDeny || !got.AutoStart || got.DeviceName != "edited" {
		t.Errorf("外部改动没有生效: %+v", got)
	}
	if got.ScreenshotFormat != FixedScreenshotFormat {
		t.Errorf("文件里的 jpeg 应按 %s 跑，实际 %q", FixedScreenshotFormat, got.ScreenshotFormat)
	}
}

// Get 返回拷贝：调用方改返回值不影响 Store 内部状态。
func TestGetReturnsCopy(t *testing.T) {
	st, _ := newStore(t)
	if err := st.Set(Default()); err != nil {
		t.Fatalf("Set 失败: %v", err)
	}
	got, _ := st.Get()
	got.ClipboardLimit = 1
	got.DeviceName = "mutated"
	again, _ := st.Get()
	if again.ClipboardLimit != 99 || again.DeviceName != "" {
		t.Errorf("调用方改返回值污染了内部状态: %+v", again)
	}
}

// bumpMtime 把文件 mtime 推到未来，避免文件系统时间粒度让「改了但 mtime 没变」
// 把重载测试测成假绿。
func bumpMtime(t *testing.T, path string) {
	t.Helper()
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatalf("改 mtime 失败: %v", err)
	}
}

// 目录字段接受家目录外的绝对路径（共享目录 / 接收目录允许家目录外）。
func TestAbsoluteDirAccepted(t *testing.T) {
	st, dir := newStore(t)
	path := filepath.Join(dir, fileName)
	writeFile(t, path, `{"receiveDir":"/Volumes/Data/inbox","screenshotDir":"/Volumes/Data/shots"}`)
	got, err := st.Get()
	if err != nil {
		t.Fatalf("绝对路径应被接受，得到 %v", err)
	}
	if got.ReceiveDir != "/Volumes/Data/inbox" || got.ScreenshotDir != "/Volumes/Data/shots" {
		t.Fatalf("绝对路径应原样保留，得到 %+v", got)
	}
	// 写回同样合法
	if err := st.Set(got); err != nil {
		t.Fatalf("Set 绝对路径应成功，得到 %v", err)
	}
}

// 截屏默认目录按平台给：Windows 用 ~/Pictures/lanlink/screenshots。
func TestScreenshotDirDefaultPerPlatform(t *testing.T) {
	if got := defaultScreenshotDir("windows"); got != "~/Pictures/lanlink/screenshots" {
		t.Fatalf("windows 默认截屏目录 = %q", got)
	}
	if got := defaultScreenshotDir("darwin"); got != "~/Library/Application Support/lanlink/screenshots" {
		t.Fatalf("darwin 默认截屏目录 = %q", got)
	}
	if got := defaultScreenshotDir("linux"); got != "~/Library/Application Support/lanlink/screenshots" {
		t.Fatalf("linux 默认截屏目录 = %q", got)
	}
}

// Windows 上旧文件里的 mac 截屏路径回落本平台默认并写回；其它值不动。
func TestLegacyMacScreenshotDirFallsBackOnWindows(t *testing.T) {
	st, dir := newStore(t)
	st.goos = "windows"
	path := filepath.Join(dir, fileName)
	writeFile(t, path, `{"screenshotDir":"~/Library/Application Support/lanlink/screenshots","receiveDir":"/Volumes/Data/inbox"}`)
	got, err := st.Get()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ScreenshotDir != "~/Pictures/lanlink/screenshots" {
		t.Fatalf("旧 mac 路径应回落为 %q，得到 %q", "~/Pictures/lanlink/screenshots", got.ScreenshotDir)
	}
	if got.ReceiveDir != "/Volumes/Data/inbox" {
		t.Fatalf("用户自己设的值不该动，得到 %q", got.ReceiveDir)
	}
	raw := readFile(t, path)
	if !strings.Contains(raw, "~/Pictures/lanlink/screenshots") {
		t.Fatalf("回落后的值应写回文件，实际：%s", raw)
	}
	if strings.Contains(raw, "Library/Application Support") {
		t.Fatalf("文件里不该再有 mac 路径，实际：%s", raw)
	}
}

// 非 Windows 平台（或用户自设的其它值）不回落。
func TestLegacyMacScreenshotDirKeptOutsideWindows(t *testing.T) {
	st, dir := newStore(t)
	st.goos = "darwin"
	path := filepath.Join(dir, fileName)
	writeFile(t, path, `{"screenshotDir":"~/Library/Application Support/lanlink/screenshots"}`)
	got, err := st.Get()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ScreenshotDir != "~/Library/Application Support/lanlink/screenshots" {
		t.Fatalf("darwin 上应保持原值，得到 %q", got.ScreenshotDir)
	}
}

// 接收目录默认值按平台：Windows 用系统「下载」Known Folder 下的 LanLink，
// 其它平台固定 ~/Downloads/LanLink；取不到 Known Folder 时回落家目录写法。
func TestReceiveDirDefaultPerPlatform(t *testing.T) {
	win := func() string { return `C:\Users\alice\Downloads` }
	if got := defaultReceiveDir("windows", win); got != `C:\Users\alice\Downloads\LanLink` {
		t.Fatalf("windows 默认接收目录 = %q", got)
	}
	if got := defaultReceiveDir("windows", func() string { return "" }); got != "~/Downloads/LanLink" {
		t.Fatalf("Known Folder 取不到时应回落 ~/Downloads/LanLink，得到 %q", got)
	}
	if got := defaultReceiveDir("darwin", win); got != "~/Downloads/LanLink" {
		t.Fatalf("darwin 默认接收目录 = %q", got)
	}
}

// Windows 上旧值恰好是 ~/Downloads/LanLink 时迁移成平台默认并写回；
// 用户自己改过的值不动。
func TestLegacyReceiveDirMigratesOnWindows(t *testing.T) {
	cases := []struct {
		name    string
		written string
		want    string
	}{
		{"旧默认迁移", `~/Downloads/LanLink`, `D:\Downloads\LanLink`},
		{"自定义值不动", `/Volumes/Data/inbox`, `/Volumes/Data/inbox`},
		{"家目录内自定义不动", `~/Desktop/inbox`, `~/Desktop/inbox`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st, dir := newStore(t)
			st.goos = "windows"
			st.knownDownloads = func() string { return `D:\Downloads` }
			path := filepath.Join(dir, fileName)
			// written 里含反斜杠，按 JSON 字符串转义后再写文件。
			writeFile(t, path, `{"receiveDir":`+strconv.Quote(c.written)+`}`)
			got, err := st.Get()
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			if got.ReceiveDir != c.want {
				t.Fatalf("receiveDir = %q，期望 %q", got.ReceiveDir, c.want)
			}
			if !strings.Contains(readFile(t, path), strconv.Quote(c.want)) {
				t.Fatalf("期望写回文件的值 %q 不在文件里：%s", c.want, readFile(t, path))
			}
		})
	}
}

// 非 Windows 平台不迁移 receiveDir。
func TestLegacyReceiveDirKeptOutsideWindows(t *testing.T) {
	st, dir := newStore(t)
	st.goos = "darwin"
	path := filepath.Join(dir, fileName)
	writeFile(t, path, `{"receiveDir":"~/Downloads/LanLink"}`)
	got, err := st.Get()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ReceiveDir != "~/Downloads/LanLink" {
		t.Fatalf("darwin 上应保持原值，得到 %q", got.ReceiveDir)
	}
}
