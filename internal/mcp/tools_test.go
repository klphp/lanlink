package mcp

import "testing"

func TestToolInfosCountAndOrder(t *testing.T) {
	infos := ToolInfos()
	if len(infos) != len(ToolNames) {
		t.Fatalf("ToolInfos %d 条，与 ToolNames %d 条不一致", len(infos), len(ToolNames))
	}
	if len(infos) != 23 {
		t.Fatalf("期望 23 个工具，实际 %d", len(infos))
	}
	seen := make(map[string]bool, len(infos))
	for i, it := range infos {
		if it.Name != ToolNames[i] {
			t.Fatalf("第 %d 项顺序不对：%q 应为 %q", i, it.Name, ToolNames[i])
		}
		if seen[it.Name] {
			t.Fatalf("工具名重复：%q", it.Name)
		}
		seen[it.Name] = true
		if it.Description == "" {
			t.Fatalf("工具 %q 缺描述（toolDescriptions 漏了这一项，AddTool 会注册成空描述）", it.Name)
		}
	}
	for name := range toolDescriptions {
		if !seen[name] {
			t.Fatalf("toolDescriptions 里有未在 ToolNames 中的键 %q", name)
		}
	}
}
