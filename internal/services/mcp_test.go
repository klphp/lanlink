package services

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/klphp/lanlink/internal/autostart"
	"github.com/klphp/lanlink/internal/mcp"
	"github.com/klphp/lanlink/internal/settings"
)

// fakeMCP 假的回环入口：不占端口，只记开关次数与地址。
type fakeMCP struct {
	starts  atomic.Int32
	stops   atomic.Int32
	failOn  error
	addr    string
	clients int
}

func (f *fakeMCP) start() (string, error) {
	if f.failOn != nil {
		return "", f.failOn
	}
	f.starts.Add(1)
	return f.addr, nil
}

func (f *fakeMCP) stop() error {
	f.stops.Add(1)
	return nil
}

func (f *fakeMCP) clientsFn() int { return f.clients }

func TestMcpStatusDefaultsOff(t *testing.T) {
	svc, _, _, _ := newTestService(t)
	f := &fakeMCP{addr: "127.0.0.1:51234"}
	svc.AttachMCP(f.start, f.stop, f.clientsFn)

	st := svc.McpStatus()
	if st.Enabled || st.Addr != "" {
		t.Errorf("没打开时应是关且无地址：%+v", st)
	}
	if st.ToolCount != len(mcp.ToolNames) || st.ToolCount != 23 {
		t.Errorf("ToolCount = %d，应为 len(ToolNames)=%d（23）", st.ToolCount, len(mcp.ToolNames))
	}
	if f.starts.Load() != 0 {
		t.Errorf("Attach 不应自动启动，starts=%d", f.starts.Load())
	}
}

func TestSetMcpEnabledToggle(t *testing.T) {
	svc, _, _, _ := newTestService(t)
	f := &fakeMCP{addr: "127.0.0.1:51234", clients: 2}
	svc.AttachMCP(f.start, f.stop, f.clientsFn)

	if err := svc.SetMcpEnabled(true); err != nil {
		t.Fatalf("SetMcpEnabled(true): %v", err)
	}
	st := svc.McpStatus()
	if !st.Enabled || st.Addr != "127.0.0.1:51234" || st.Clients != 2 {
		t.Errorf("打开后状态不对：%+v", st)
	}
	if f.starts.Load() != 1 {
		t.Errorf("starts = %d，应为 1", f.starts.Load())
	}

	// 重复打开不重复启动。
	if err := svc.SetMcpEnabled(true); err != nil {
		t.Fatalf("重复打开：%v", err)
	}
	if f.starts.Load() != 1 {
		t.Errorf("重复打开又启动了一次：starts=%d", f.starts.Load())
	}

	if err := svc.SetMcpEnabled(false); err != nil {
		t.Fatalf("SetMcpEnabled(false): %v", err)
	}
	st = svc.McpStatus()
	if st.Enabled || st.Addr != "" || st.Clients != 0 {
		t.Errorf("关掉后状态不对：%+v", st)
	}
	if f.stops.Load() != 1 {
		t.Errorf("stops = %d，应为 1", f.stops.Load())
	}
}

func TestSetMcpEnabledFailureReportsCode(t *testing.T) {
	svc, _, _, _ := newTestService(t)
	f := &fakeMCP{failOn: errors.New("listen tcp 127.0.0.1:0: bind: address already in use")}
	svc.AttachMCP(f.start, f.stop, f.clientsFn)

	err := svc.SetMcpEnabled(true)
	if err == nil {
		t.Fatal("启动失败应报错")
	}
	if !errors.Is(err, ErrMcpStartFailed) {
		t.Errorf("应带 ErrMcpStartFailed，得到：%v", err)
	}
	if svc.McpStatus().Enabled {
		t.Error("启动失败后状态不该是已启用")
	}
}

func TestSetMcpEnabledWithoutAttach(t *testing.T) {
	svc, _, _, _ := newTestService(t)
	if err := svc.SetMcpEnabled(true); !errors.Is(err, ErrMcpStartFailed) {
		t.Errorf("没挂实现时打开应报 ErrMcpStartFailed，得到：%v", err)
	}
}

func TestUpdateSettingsTriggersAutoStart(t *testing.T) {
	svc, _, _, _ := newTestService(t)
	var calls []bool
	svc.AttachAutoStart(func(enabled bool) error {
		calls = append(calls, enabled)
		return nil
	})

	v := settings.Default()
	v.AutoStart = true
	if err := svc.UpdateSettings(v); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	if len(calls) != 1 || calls[0] != true {
		t.Fatalf("应调用一次 Enable，实际：%v", calls)
	}

	// 值没变就不该再动系统注册。
	if err := svc.UpdateSettings(v); err != nil {
		t.Fatalf("重复保存：%v", err)
	}
	if len(calls) != 1 {
		t.Errorf("值没变仍调用了回调：%v", calls)
	}

	v.AutoStart = false
	if err := svc.UpdateSettings(v); err != nil {
		t.Fatalf("关掉自启动：%v", err)
	}
	if len(calls) != 2 || calls[1] != false {
		t.Errorf("应调用一次 Disable，实际：%v", calls)
	}
}

func TestUpdateSettingsAutoStartFailureRollsBack(t *testing.T) {
	svc, st, _, _ := newTestService(t)
	svc.AttachAutoStart(func(bool) error {
		return autostart.ErrEnableFailed
	})

	v := settings.Default()
	v.AutoStart = true
	err := svc.UpdateSettings(v)
	if !errors.Is(err, autostart.ErrEnableFailed) {
		t.Fatalf("应原样带回 err.autostart.enableFailed，得到：%v", err)
	}
	got, gerr := st.Get()
	if gerr != nil {
		t.Fatalf("Get: %v", gerr)
	}
	if got.AutoStart {
		t.Error("注册失败后设置应回滚成 autoStart=false")
	}
	if !strings.Contains(err.Error(), "enableFailed") {
		t.Errorf("错误文案应含错误码：%v", err)
	}
}

func TestMcpToolsList(t *testing.T) {
	svc := &LanlinkService{}
	tools := svc.McpTools()
	if len(tools) != len(mcp.ToolNames) {
		t.Fatalf("McpTools %d 条，期望 %d", len(tools), len(mcp.ToolNames))
	}
	if len(tools) != 23 {
		t.Fatalf("期望 23 个工具，实际 %d", len(tools))
	}
	seen := map[string]bool{}
	for i, tl := range tools {
		if tl.Name != mcp.ToolNames[i] {
			t.Fatalf("第 %d 项顺序不对：%q 应为 %q", i, tl.Name, mcp.ToolNames[i])
		}
		if seen[tl.Name] {
			t.Fatalf("工具名重复：%q", tl.Name)
		}
		seen[tl.Name] = true
		if tl.Description == "" {
			t.Fatalf("工具 %q 缺描述", tl.Name)
		}
	}
}
