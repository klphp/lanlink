package services

import (
	"testing"

	"github.com/klphp/lanlink/internal/settings"
)

// SetMcpEnabled 成功切换后要落盘：新开一份 Store 读回来一致。
func TestSetMcpEnabledPersistsToSettings(t *testing.T) {
	svc, st, _, _ := newTestService(t)
	f := &fakeMCP{addr: "127.0.0.1:51234"}
	svc.AttachMCP(f.start, f.stop, f.clientsFn)

	if err := svc.SetMcpEnabled(true); err != nil {
		t.Fatalf("SetMcpEnabled(true): %v", err)
	}
	dir := dirOf(t, st)
	reread, err := settings.New(dir)
	if err != nil {
		t.Fatalf("重读 settings.New: %v", err)
	}
	cur, err := reread.Get()
	if err != nil {
		t.Fatalf("重读 Get: %v", err)
	}
	if !cur.McpEnabled {
		t.Fatal("SetMcpEnabled(true) 后 settings 里 mcpEnabled 应为 true")
	}

	if err := svc.SetMcpEnabled(false); err != nil {
		t.Fatalf("SetMcpEnabled(false): %v", err)
	}
	reread2, err := settings.New(dir)
	if err != nil {
		t.Fatalf("重读 settings.New: %v", err)
	}
	cur2, err := reread2.Get()
	if err != nil {
		t.Fatalf("重读 Get: %v", err)
	}
	if cur2.McpEnabled {
		t.Fatal("SetMcpEnabled(false) 后 settings 里 mcpEnabled 应为 false")
	}
}

// dirOf 取 settings 存储所在目录（用它自己落盘的路径，不猜目录名）。
func dirOf(t *testing.T, st *settings.Store) string {
	t.Helper()
	p := st.Path()
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' || p[i] == '\\' {
			return p[:i]
		}
	}
	return "."
}
