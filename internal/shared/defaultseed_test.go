package shared

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// 首次启动（shared.json 不存在）→ 自动建家目录下 LanLink 目录 + 写一条 access=modify。
func TestEnsureDefaultSeedsOnFirstRun(t *testing.T) {
	s, home := newStore(t)

	if _, err := os.Stat(s.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("前置条件：shared.json 不应存在，%v", err)
	}
	if err := s.EnsureDefault(); err != nil {
		t.Fatalf("EnsureDefault: %v", err)
	}

	got, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("应只写 1 条默认共享目录，得到 %d 条：%v", len(got), got)
	}
	if got[0].Path != DefaultSharePath {
		t.Fatalf("路径应为 %q，得到 %q", DefaultSharePath, got[0].Path)
	}
	if got[0].Access != AccessModify {
		t.Fatalf("权限应为 %q，得到 %q", AccessModify, got[0].Access)
	}
	info, err := os.Stat(filepath.Join(home, "LanLink"))
	if err != nil {
		t.Fatalf("家目录下 LanLink 应已建好：%v", err)
	}
	if !info.IsDir() {
		t.Fatalf("%s 应是目录", filepath.Join(home, "LanLink"))
	}
	if _, err := os.Stat(s.Path()); err != nil {
		t.Fatalf("shared.json 应已落盘：%v", err)
	}
}

// 文件已存在（用户把 dirs 删空成 []）→ 一律不动，绝不自动加回来。
func TestEnsureDefaultLeavesExistingEmptyFileAlone(t *testing.T) {
	s, home := newStore(t)
	dir := mkdir(t, home, "Docs")
	if err := s.Add(dir, AccessRO); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := s.Remove(dir); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	raw, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatalf("读 shared.json：%v", err)
	}

	if err := s.EnsureDefault(); err != nil {
		t.Fatalf("EnsureDefault: %v", err)
	}
	got, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("shared.json 已存在且 dirs 为空时不应加任何条目，得到 %v", got)
	}
	after, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatalf("读 shared.json：%v", err)
	}
	if string(after) != string(raw) {
		t.Fatalf("shared.json 内容不应被改动：\n前 %s\n后 %s", raw, after)
	}
	if _, err := os.Stat(filepath.Join(home, "LanLink")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("文件已存在时不应去建 LanLink 目录，%v", err)
	}
}

// 家目录下 LanLink 已存在 → 复用不报错。
func TestEnsureDefaultReusesExistingDir(t *testing.T) {
	s, home := newStore(t)
	existing := filepath.Join(home, "LanLink")
	if err := os.MkdirAll(existing, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	marker := filepath.Join(existing, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
		t.Fatalf("写标记文件：%v", err)
	}

	if err := s.EnsureDefault(); err != nil {
		t.Fatalf("EnsureDefault 复用已有目录不应报错：%v", err)
	}
	got, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 1 || got[0].Path != DefaultSharePath {
		t.Fatalf("应写 1 条默认目录，得到 %v", got)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("已有目录里的文件不应被动到：%v", err)
	}
}

// 幂等：连着调两次只有 1 条。
func TestEnsureDefaultIdempotent(t *testing.T) {
	s, _ := newStore(t)
	if err := s.EnsureDefault(); err != nil {
		t.Fatalf("第一次 EnsureDefault: %v", err)
	}
	if err := s.EnsureDefault(); err != nil {
		t.Fatalf("第二次 EnsureDefault: %v", err)
	}
	got, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("连调两次仍应只有 1 条，得到 %d：%v", len(got), got)
	}
}

// 家目录下的 LanLink 是个文件（不是目录）→ 返回错误不吞。
func TestEnsureDefaultFailsWhenDefaultPathIsFile(t *testing.T) {
	s, home := newStore(t)
	if err := os.WriteFile(filepath.Join(home, "LanLink"), []byte("x"), 0o600); err != nil {
		t.Fatalf("写同名文件：%v", err)
	}
	err := s.EnsureDefault()
	if err == nil {
		t.Fatalf("LanLink 同名文件存在时应返回错误")
	}
	if _, statErr := os.Stat(s.Path()); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("建目录失败时不应写 shared.json，%v", statErr)
	}
}

// 家目录下 LanLink 是个符号链接指向真实目录 → 照常复用（MkdirAll 跟着走）。
func TestEnsureDefaultFollowsSymlinkDir(t *testing.T) {
	s, home := newStore(t)
	real := filepath.Join(t.TempDir(), "realdir")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(real, filepath.Join(home, "LanLink")); err != nil {
		t.Skipf("本机不支持符号链接：%v", err)
	}
	if err := s.EnsureDefault(); err != nil {
		t.Fatalf("符号链接目录应复用不报错：%v", err)
	}
	got, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("应写 1 条默认目录，得到 %v", got)
	}
}
