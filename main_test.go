package main

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/klphp/lanlink/internal/services"
)

// fakeWindow 用嵌入接口的方式满足 application.Window 的大接口（只覆写 Name）。
type fakeWindow struct {
	application.Window
	name string
}

func (f *fakeWindow) Name() string { return f.name }

func TestResolveHostWindowUsesCurrent(t *testing.T) {
	cur := &fakeWindow{name: "settings"}
	w, ok := resolveHostWindow(hostWindowDeps{
		current: func() application.Window { return cur },
		all:     func() []application.Window { return []application.Window{&fakeWindow{name: "other"}} },
	})
	if !ok || w == nil || w.Name() != "settings" {
		t.Fatalf("want current window settings, got w=%v ok=%v", w, ok)
	}
}

func TestResolveHostWindowFallsBackToAnyExisting(t *testing.T) {
	existing := &fakeWindow{name: "clipboard"}
	w, ok := resolveHostWindow(hostWindowDeps{
		current: func() application.Window { return nil },
		all:     func() []application.Window { return []application.Window{nil, existing} },
	})
	if !ok || w == nil || w.Name() != "clipboard" {
		t.Fatalf("want existing window clipboard, got w=%v ok=%v", w, ok)
	}
}

func TestResolveHostWindowNoWindowIsNotAnError(t *testing.T) {
	// 没有窗口时返回 (nil,false)，调用方直接以无宿主方式弹对话框。
	w, ok := resolveHostWindow(hostWindowDeps{
		current: func() application.Window { return nil },
		all:     func() []application.Window { return nil },
	})
	if w != nil || ok {
		t.Fatalf("want (nil, false)，got w=%v ok=%v", w, ok)
	}
}

func TestResolveHostWindowNilDeps(t *testing.T) {
	w, ok := resolveHostWindow(hostWindowDeps{})
	if w != nil || ok {
		t.Fatalf("want (nil, false), got w=%v ok=%v", w, ok)
	}
}

// TestRunSendFilesNoWindowDoesNotOpenSettings：没有宿主窗口时仍弹选择器并发送，
// 且绝不调用 windowManager.Open（回归：以前第三路兜底会打开设置窗口再去轮询它）。
func TestRunSendFilesNoWindowDoesNotOpenSettings(t *testing.T) {
	var mu sync.Mutex
	hostSet := []application.Window{}
	picked := 0
	sent := 0
	runSendFiles("dev-1", sendFilesDeps{
		device: func(id string) (services.Device, bool) {
			return services.Device{ID: id, Name: "Windows"}, true
		},
		current: func() application.Window { return nil },
		all:     func() []application.Window { return nil },
		setHost: func(w application.Window) {
			mu.Lock()
			hostSet = append(hostSet, w)
			mu.Unlock()
		},
		pick: func() ([]string, error) {
			picked++
			return []string{"/tmp/a.bin", "/tmp/b.bin"}, nil
		},
		send: func(deviceID string, paths []string) (string, error) {
			if deviceID != "dev-1" {
				t.Fatalf("发送该按设备 ID dev-1，got %q", deviceID)
			}
			sent += len(paths)
			return "tid", nil
		},
	})
	if picked != 1 {
		t.Fatalf("无宿主窗口时仍应弹选择器，picked=%d", picked)
	}
	if sent != 2 {
		t.Fatalf("选中的 2 个文件都应发送，sent=%d", sent)
	}
	if len(hostSet) != 2 || hostSet[0] != nil || hostSet[1] != nil {
		t.Fatalf("宿主窗口应为 nil（无窗口），且进出各清一次，got %v", hostSet)
	}
}

// TestRunSendFilesPassesHostWindow：有窗口时把窗口交给 setHost，再清掉。
func TestRunSendFilesPassesHostWindow(t *testing.T) {
	w0 := &fakeWindow{name: "settings"}
	var hosts []application.Window
	runSendFiles("dev-1", sendFilesDeps{
		device:  func(id string) (services.Device, bool) { return services.Device{ID: id, Name: "Windows"}, true },
		current: func() application.Window { return w0 },
		all:     func() []application.Window { return nil },
		setHost: func(w application.Window) { hosts = append(hosts, w) },
		pick:    func() ([]string, error) { return nil, nil },
	})
	if len(hosts) != 2 || hosts[0] != w0 || hosts[1] != nil {
		t.Fatalf("应先写宿主窗口再清成 nil，got %v", hosts)
	}
}

// // TestStartSendFilesReturnsImmediately：托盘回调不能等对话框——选择器阻塞时
// startSendFiles 也必须立刻返回（回归：以前在主线程同步 sleep 轮询）。
func TestStartSendFilesReturnsImmediately(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{})
	start := time.Now()
	startSendFiles("dev-1", sendFilesDeps{
		device:  func(id string) (services.Device, bool) { return services.Device{ID: id, Name: "Windows"}, true },
		current: func() application.Window { return nil },
		all:     func() []application.Window { return nil },
		pick: func() ([]string, error) {
			close(entered)
			select {
			case <-release:
			case <-time.After(time.Second):
			}
			return nil, nil
		},
	})
	elapsed := time.Since(start)
	if elapsed > 500*time.Millisecond {
		t.Fatalf("startSendFiles 应立刻返回（显示对话框不能等），实际阻塞 %v", elapsed)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("runSendFiles 没被调度起来：选择器没有被调用")
	}
	close(release)
}

// TestSendFilesPathNeverOpensSettingsWindow：发送文件路径不得打开设置窗口，也不得
// 同步 sleep 轮询（用源码扫描固定住，防止有人把兜底加回来）。
func TestSendFilesPathNeverOpensSettingsWindow(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("读 main.go 失败：%v", err)
	}
	s := string(src)
	block := func(start, end string) string {
		i := strings.Index(s, start)
		if i < 0 {
			t.Fatalf("main.go 里找不到 %q", start)
		}
		rest := s[i+len(start):]
		if end == "" {
			return rest
		}
		j := strings.Index(rest, end)
		if j < 0 {
			t.Fatalf("main.go 里 %q 之后找不到 %q", start, end)
		}
		return rest[:j]
	}
	checks := []struct{ name, body string }{
		{"OnSendFiles 回调", block("OnSendFiles: func(device string) {", "\n\t\t\t},")},
		{"runSendFiles", block("func runSendFiles(", "")},
		{"resolveHostWindow", block("func resolveHostWindow(", "\n// sendFilesDeps")},
	}
	for _, c := range checks {
		// 注释里提到这些词不算（注释在解释「以前为什么错」），只看代码行。
		var code []string
		for _, ln := range strings.Split(c.body, "\n") {
			if t := strings.TrimSpace(ln); !strings.HasPrefix(t, "//") {
				code = append(code, ln)
			}
		}
		body := strings.Join(code, "\n")
		for _, bad := range []string{"windowManager.Open", `Open("settings")`, "time.Sleep", "hostWindowPoll"} {
			if strings.Contains(body, bad) {
				t.Fatalf("%s 里不该出现 %q（发送文件不得开设置窗口/不得同步轮询）", c.name, bad)
			}
		}
	}
}

// TestStartSendFilesUnknownDeviceNoPicker：设备查不到时不弹选择器。
func TestStartSendFilesUnknownDeviceNoPicker(t *testing.T) {
	picked := false
	runSendFiles("nope", sendFilesDeps{
		device: func(id string) (services.Device, bool) { return services.Device{}, false },
		pick:   func() ([]string, error) { picked = true; return nil, nil },
	})
	if picked {
		t.Fatal("设备不在列表里时不应弹选择器")
	}
}
