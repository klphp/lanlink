package uiapi

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// fakeBackend 假的平台后端（单测注入，不碰真机）。
type fakeBackend struct {
	permOK   bool
	permErr  error
	windows  []Window
	winErr   error
	tree     *Node
	treeErr  error
	pid      int
	resolveE error

	lastDepth int
}

func (f *fakeBackend) Permission() (bool, error) { return f.permOK, f.permErr }

func (f *fakeBackend) Windows() ([]Window, error) {
	if f.winErr != nil {
		return nil, f.winErr
	}
	return f.windows, nil
}

func (f *fakeBackend) ResolveApp(app string) (int, error) {
	if f.resolveE != nil {
		return 0, f.resolveE
	}
	if f.pid != 0 {
		return f.pid, nil
	}
	return 4242, nil
}

func (f *fakeBackend) Tree(pid, maxDepth int) (*Node, error) {
	f.lastDepth = maxDepth
	if f.treeErr != nil {
		return nil, f.treeErr
	}
	return f.tree, nil
}

// sampleTree 一棵 5 个节点的示例树：window → (button, group → (button, textfield))。
func sampleTree() *Node {
	btn := func(t string) *Node {
		return &Node{Role: "AXButton", Title: t, X: 10, Y: 20, Width: 80, Height: 24}
	}
	return &Node{
		Role: "AXWindow", Title: "Main", X: 0, Y: 0, Width: 1200, Height: 800,
		Children: []*Node{
			btn("Save"),
			{
				Role: "AXGroup", Title: "Form", X: 5, Y: 5, Width: 400, Height: 300,
				Children: []*Node{
					btn("Save"),
					{Role: "AXTextField", Title: "Name", Value: "alice", X: 1, Y: 2, Width: 3, Height: 4},
				},
			},
			{Role: "AXButton", Title: "Cancel", X: 100, Y: 20, Width: 80, Height: 24},
		},
	}
}

func TestRenderTreeOrderAndCounts(t *testing.T) {
	text, nodes, total, trunc := RenderTree(sampleTree(), 100)
	if nodes != 6 || total != 6 || trunc {
		t.Fatalf("6 个节点全部写出：nodes=%d total=%d trunc=%v", nodes, total, trunc)
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) != 6 {
		t.Fatalf("应写 6 行，实际 %d 行：\n%s", len(lines), text)
	}
	if !strings.HasPrefix(lines[0], "AXWindow \"Main\" ") || strings.Contains(lines[0], "  ") {
		t.Fatalf("根节点应在第 0 层且不带缩进：%q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "  AXButton \"Save\"") {
		t.Fatalf("第 1 层应缩进两个空格：%q", lines[1])
	}
	if !strings.HasPrefix(lines[3], "    AXButton \"Save\"") {
		t.Fatalf("第 2 层应缩进四个空格：%q", lines[3])
	}
	if !strings.Contains(lines[0], "[0]") || !strings.Contains(lines[3], "[0/1/0]") {
		t.Fatalf("路径不对：%q / %q", lines[0], lines[3])
	}
	if !strings.Contains(text, `value="alice"`) {
		t.Fatalf("Value 应写进文本：%q", text)
	}
}

func TestRenderTreeTruncatesAtMaxNodes(t *testing.T) {
	text, nodes, total, trunc := RenderTree(sampleTree(), 3)
	if !trunc || nodes != 3 || total != 6 {
		t.Fatalf("截断口径不对：nodes=%d total=%d trunc=%v", nodes, total, trunc)
	}
	if got := strings.Count(text, "\n"); got != 3 {
		t.Fatalf("文本应只写 3 行，实际 %d 行", got)
	}
	// 截断时不做部分写：第 4 个节点及其子节点都不写。
	if strings.Contains(text, "Cancel") {
		t.Fatalf("被截断的节点不应出现在文本里：\n%s", text)
	}
}

func TestRenderTreeEmpty(t *testing.T) {
	if text, n, total, trunc := RenderTree(nil, 10); text != "" || n != 0 || total != 0 || trunc {
		t.Fatalf("nil 树应返回空结果：%q %d %d %v", text, n, total, trunc)
	}
}

func TestRenderTreeHardCaps(t *testing.T) {
	// maxNodes 超过上限时按 MaxNodes 截断（不会无界写）。
	_, nodes, _, trunc := RenderTree(sampleTree(), 99999)
	if nodes != 6 || trunc {
		t.Fatalf("小树不受上限影响：nodes=%d trunc=%v", nodes, trunc)
	}
}

func TestMatchNode(t *testing.T) {
	n := &Node{Role: "AXButton", Title: "Save As", Value: "x"}
	cases := []struct {
		name                   string
		role, title, titleCont string
		want                   bool
	}{
		{"role 精确带前缀", "AXButton", "", "", true},
		{"role 不带前缀", "Button", "", "", true},
		{"role 大小写", "axbutton", "", "", true},
		{"role 不匹配", "AXTextField", "", "", false},
		{"title 精确忽略大小写", "", "save as", "", true},
		{"title 精确不等", "", "Save", "", false},
		{"titleContains 子串", "", "", "ave", true},
		{"titleContains 不等", "", "", "zzz", false},
		{"多条件同时满足", "Button", "Save As", "ve", true},
		{"一个条件不满足", "Button", "Save As", "zzz", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := MatchNode(n, tc.role, tc.title, tc.titleCont); got != tc.want {
				t.Fatalf("MatchNode(%q,%q,%q) = %v，期望 %v", tc.role, tc.title, tc.titleCont, got, tc.want)
			}
		})
	}
}

func TestCollectMatches(t *testing.T) {
	// 两处 Save 按钮：路径不同。
	ms, total, trunc := CollectMatches(sampleTree(), "AXButton", "Save", "", 10)
	if total != 2 || len(ms) != 2 || trunc {
		t.Fatalf("应命中 2 条 Save：total=%d len=%d trunc=%v", total, len(ms), trunc)
	}
	if ms[0].Path != "0/0" || ms[1].Path != "0/1/0" {
		t.Fatalf("路径不对：%q %q", ms[0].Path, ms[1].Path)
	}
	if ms[0].X != 10 || ms[0].Width != 80 {
		t.Fatalf("位置没带上：%+v", ms[0])
	}
}

func TestCollectMatchesTruncatesAt50(t *testing.T) {
	root := &Node{Role: "AXRow"}
	for i := 0; i < 80; i++ {
		root.Children = append(root.Children, &Node{Role: "AXButton", Title: fmt.Sprintf("b%02d", i)})
	}
	ms, total, trunc := CollectMatches(root, "AXButton", "", "", MaxMatches)
	if !trunc || len(ms) != MaxMatches || total != 80 {
		t.Fatalf("超过 50 条应截断：len=%d total=%d trunc=%v", len(ms), total, trunc)
	}
	if ms[0].Title != "b00" || ms[49].Title != "b49" {
		t.Fatalf("应保留前 50 条：%q .. %q", ms[0].Title, ms[49].Title)
	}
}

// ── Service 层（注入假后端）─────────────────────────────────────

func newSvc(be Backend) *Service { return New(Options{Backend: be}) }

func TestPermissionDeniedBlocksAll(t *testing.T) {
	be := &fakeBackend{permOK: false, windows: []Window{{Title: "W"}}, tree: sampleTree()}
	svc := newSvc(be)

	if _, err := svc.Windows(); !errors.Is(err, ErrPermissionDenied) || !strings.Contains(err.Error(), PermissionHint) {
		t.Fatalf("window.list 无权限应回 permissionDenied + 指引，实际: %v", err)
	}
	if _, err := svc.Tree("", 0, 0); !errors.Is(err, ErrPermissionDenied) || !strings.Contains(err.Error(), "辅助功能") {
		t.Fatalf("ui.tree 无权限应回 permissionDenied + 指引，实际: %v", err)
	}
	if _, err := svc.Find("", "AXButton", "", "", 0); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("ui.find 无权限应回 permissionDenied，实际: %v", err)
	}
	if be.lastDepth != 0 {
		t.Fatalf("无权限时不应去遍历树：%d", be.lastDepth)
	}
}

func TestWindowsFrontFlag(t *testing.T) {
	be := &fakeBackend{permOK: true, windows: []Window{
		{Title: "A", App: "Finder", PID: 1, WindowID: "11"},
		{Title: "B", App: "Safari", PID: 2, WindowID: "22"},
	}}
	ws, err := newSvc(be).Windows()
	if err != nil {
		t.Fatalf("Windows: %v", err)
	}
	if len(ws) != 2 || !ws[0].Front || ws[1].Front {
		t.Fatalf("第 0 个窗口应为 front：%+v", ws)
	}
}

func TestTreeDefaultsAndCaps(t *testing.T) {
	be := &fakeBackend{permOK: true, tree: sampleTree(), pid: 77}
	svc := newSvc(be)

	res, err := svc.Tree("", 0, 0)
	if err != nil {
		t.Fatalf("Tree: %v", err)
	}
	if be.lastDepth != DefaultMaxDepth {
		t.Fatalf("maxDepth 留空应为默认 %d，实际 %d", DefaultMaxDepth, be.lastDepth)
	}
	if res.PID != 77 || res.Total != 6 || res.Nodes != 6 || res.Truncated {
		t.Fatalf("结果不对：%+v", res)
	}

	if _, err := svc.Tree("", 99, 99); err != nil {
		t.Fatalf("Tree: %v", err)
	}
	if be.lastDepth != MaxDepth {
		t.Fatalf("maxDepth 超过上限应按 %d，实际 %d", MaxDepth, be.lastDepth)
	}
}

func TestTreeTruncatedByMaxNodes(t *testing.T) {
	be := &fakeBackend{permOK: true, tree: sampleTree()}
	res, err := newSvc(be).Tree("", 6, 2)
	if err != nil {
		t.Fatalf("Tree: %v", err)
	}
	if !res.Truncated || res.Nodes != 2 || res.Total != 6 {
		t.Fatalf("应截断在 2 个节点、total 仍为 6：%+v", res)
	}
}

func TestFindRequiresCondition(t *testing.T) {
	be := &fakeBackend{permOK: true, tree: sampleTree()}
	_, err := newSvc(be).Find("", "  ", "", "", 0)
	if !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("一个条件都不给应报 invalidArgument，实际: %v", err)
	}
}

func TestFindMatches(t *testing.T) {
	be := &fakeBackend{permOK: true, tree: sampleTree(), pid: 88}
	res, err := newSvc(be).Find("Safari", "", "", "sav", 0)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if res.PID != 88 || res.Total != 2 || len(res.Matches) != 2 || res.Truncated {
		t.Fatalf("应命中 2 条：%+v", res)
	}
	if res.Matches[1].Path != "0/1/0" || res.Matches[1].Role != "AXButton" {
		t.Fatalf("第 2 条匹配不对：%+v", res.Matches[1])
	}
}

func TestFindTruncatesOver50(t *testing.T) {
	root := &Node{Role: "AXRow"}
	for i := 0; i < 60; i++ {
		root.Children = append(root.Children, &Node{Role: "AXButton", Title: "x"})
	}
	res, err := newSvc(&fakeBackend{permOK: true, tree: root}).Find("", "AXButton", "", "", 0)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if !res.Truncated || len(res.Matches) != MaxMatches || res.Total != 60 {
		t.Fatalf("超过 50 条应截断：len=%d total=%d trunc=%v", len(res.Matches), res.Total, res.Truncated)
	}
}

func TestAppNotFoundPropagates(t *testing.T) {
	be := &fakeBackend{permOK: true, resolveE: fmt.Errorf("%w：没有找到应用 %q 的窗口", ErrAppNotFound, "nope")}
	_, err := newSvc(be).Tree("nope", 0, 0)
	if !errors.Is(err, ErrAppNotFound) {
		t.Fatalf("应回 appNotFound，实际: %v", err)
	}
}

func TestNilBackendUnsupported(t *testing.T) {
	svc := &Service{}
	if _, err := svc.Windows(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("没有后端应回 unsupported，实际: %v", err)
	}
}
