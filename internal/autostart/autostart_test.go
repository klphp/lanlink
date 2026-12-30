package autostart

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeRunner 记录被调用过的系统命令，不真去动 launchctl / 注册表。
type fakeRunner struct {
	calls []string
	fail  map[string]error
}

func (f *fakeRunner) Run(name string, args ...string) error {
	key := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, key)
	if f.fail != nil {
		if err, ok := f.fail[name]; ok {
			return err
		}
	}
	return nil
}

func newDarwinManager(t *testing.T) (*Manager, string, *fakeRunner) {
	t.Helper()
	home := t.TempDir()
	run := &fakeRunner{}
	m := New(Options{GOOS: "darwin", Home: home, Exe: "/Applications/LanLink.app/Contents/MacOS/lanlink", Run: run})
	return m, home, run
}

func TestDarwinEnableWritesPlistAndBootstraps(t *testing.T) {
	m, home, run := newDarwinManager(t)

	if err := m.Enable(); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	p := filepath.Join(home, "Library", "LaunchAgents", "com.klphp.lanlink.plist")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读 plist: %v", err)
	}
	body := string(data)
	for _, want := range []string{"com.klphp.lanlink", "/Applications/LanLink.app/Contents/MacOS/lanlink", "<key>RunAtLoad</key>", "<true/>"} {
		if !strings.Contains(body, want) {
			t.Errorf("plist 里缺少 %q：\n%s", want, body)
		}
	}
	if got, err := m.Status(); err != nil || !got {
		t.Fatalf("Status = (%v, %v)，想要 (true, nil)", got, err)
	}
	// 应该有一次 bootstrap（前面那次 bootout 是清旧载入，属正常）。
	found := false
	for _, c := range run.calls {
		if strings.HasPrefix(c, "launchctl bootstrap gui/") {
			found = true
		}
	}
	if !found {
		t.Errorf("没有调用 launchctl bootstrap，实际调用：%v", run.calls)
	}
}

func TestDarwinDisableRemovesPlist(t *testing.T) {
	m, home, _ := newDarwinManager(t)
	if err := m.Enable(); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if err := m.Disable(); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	p := filepath.Join(home, "Library", "LaunchAgents", "com.klphp.lanlink.plist")
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("Disable 后 plist 还在：err=%v", err)
	}
	if got, err := m.Status(); err != nil || got {
		t.Errorf("Disable 后 Status = (%v, %v)，想要 (false, nil)", got, err)
	}
}

func TestDarwinStatusUnreadableReportsError(t *testing.T) {
	// 把 LaunchAgents 位置做成普通文件：Stat 会拿 ENOTDIR，不是「不存在」。
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "Library"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := New(Options{GOOS: "darwin", Home: home, Exe: "/tmp/x", Run: &fakeRunner{}})
	got, err := m.Status()
	if err == nil {
		t.Fatalf("Status 应报错，却返回 (%v, nil)", got)
	}
	if !errors.Is(err, ErrStatusFailed) {
		t.Errorf("Status 错误应带 ErrStatusFailed，得到：%v", err)
	}
}

func TestEnableFailureWrapsErrorCode(t *testing.T) {
	m, _, run := newDarwinManager(t)
	run.fail = map[string]error{"launchctl": errors.New("bootstrap failed: 5")}
	err := m.Enable()
	if err == nil {
		t.Fatal("Enable 应报错")
	}
	if !errors.Is(err, ErrEnableFailed) {
		t.Errorf("Enable 错误应带 ErrEnableFailed，得到：%v", err)
	}
}

func TestUnsupportedPlatform(t *testing.T) {
	m := New(Options{GOOS: "plan9", Home: t.TempDir(), Run: &fakeRunner{}})
	if err := m.Enable(); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Enable: %v", err)
	}
	if err := m.Disable(); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Disable: %v", err)
	}
	if _, err := m.Status(); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Status: %v", err)
	}
}

func TestPlistBodyEscapesPath(t *testing.T) {
	body, err := plistBody("/tmp/a&b/<x>.app")
	if err != nil {
		t.Fatalf("plistBody: %v", err)
	}
	if !strings.Contains(string(body), "a&amp;b/&lt;x&gt;.app") {
		t.Errorf("路径没转义：%s", body)
	}
}
