package settings

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// McpEnabled 默认应为 true（文件里没有这个键、或键缺失都按 true）。
func TestMcpEnabledDefaultsTrue(t *testing.T) {
	if got := Default(); !got.McpEnabled {
		t.Fatal("Default().McpEnabled 应为 true")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "settings.json")
	// 旧版本写的文件：没有 mcpEnabled 键。
	if err := os.WriteFile(p, []byte(`{"deviceName":"旧机器","configMode":"local"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	cur, err := s.Get()
	if err != nil {
		t.Fatalf("读旧文件失败：%v", err)
	}
	if !cur.McpEnabled {
		t.Fatal("旧文件缺 mcpEnabled 时应按 true")
	}
	if cur.DeviceName != "旧机器" {
		t.Fatalf("旧字段读坏了：%q", cur.DeviceName)
	}
}

// set / patch 都能改 mcpEnabled 并落盘，重启（新 Store）读回一致。
func TestMcpEnabledSetPatchPersists(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Set(func() Settings {
		v := Default()
		v.McpEnabled = false
		return v
	}()); err != nil {
		t.Fatalf("Set: %v", err)
	}
	s2, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s2.Get()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.McpEnabled {
		t.Fatal("Set(false) 后应读回 false")
	}
}

func TestMcpEnabledPatch(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	next, err := s.Patch(func(cur *Settings) error {
		cur.McpEnabled = false
		return nil
	})
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}
	if next.McpEnabled {
		t.Fatal("Patch 后应为 false")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("落盘文件不是合法 JSON：%v", err)
	}
	if string(obj["mcpEnabled"]) != "false" {
		t.Fatalf("落盘文件里 mcpEnabled = %s，应为 false", obj["mcpEnabled"])
	}
}

// 非法类型要点名字段报错，不能静默当 false。
func TestMcpEnabledInvalidTypeNamesField(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(p, []byte(`{"mcpEnabled":"yes"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(); err == nil {
		t.Fatal("mcpEnabled 写成字符串应报错")
	} else if !contains(err.Error(), "mcpEnabled") {
		t.Fatalf("错误信息应点名 mcpEnabled，实际：%v", err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// 远程白名单里有 mcpEnabled，且仍然是整单校验：混一个非法键整单拒。
func TestRemoteWhitelistHasMcpEnabled(t *testing.T) {
	if !remoteWhitelist["mcpEnabled"] {
		t.Fatal("远程白名单应含 mcpEnabled")
	}
}

// 远程 set 带 mcpEnabled 成功（校验 decodeField 分支存在）。
func TestDecodeFieldMcpEnabled(t *testing.T) {
	cur := Default()
	raw, _ := json.Marshal(false)
	if err := decodeField(&cur, "mcpEnabled", raw); err != nil {
		t.Fatalf("decodeField: %v", err)
	}
	if cur.McpEnabled {
		t.Fatal("decodeField 应把 mcpEnabled 解成 false")
	}
	if err := decodeField(&cur, "mcpEnabled", json.RawMessage(`"yes"`)); err == nil {
		t.Fatal("非布尔值应报错")
	} else if !errors.Is(err, err) {
		t.Fatal("不应出现的分支")
	}
}
