package shared

import "testing"

// Add / SetAccess / Remove 三个写操作成功后各回调一次，失败不回调。
func TestSharedWritesFireOnChange(t *testing.T) {
	s, home := newStore(t)
	n := 0
	s.SetOnChange(func() { n++ })

	dir := mkdir(t, home, "docs")
	if err := s.Add(dir, AccessRW); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if n != 1 {
		t.Fatalf("Add 成功后应回调 1 次，得 %d", n)
	}

	if err := s.SetAccess(dir, AccessRO); err != nil {
		t.Fatalf("SetAccess: %v", err)
	}
	if n != 2 {
		t.Fatalf("SetAccess 成功后应回调第 2 次，得 %d", n)
	}

	if err := s.Remove(dir); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if n != 3 {
		t.Fatalf("Remove 成功后应回调第 3 次，得 %d", n)
	}

	// 失败路径（重复路径 / 未登记路径）不回调。
	if err := s.Remove(dir); err == nil {
		t.Fatal("删不在表里的目录应报错")
	}
	if n != 3 {
		t.Fatalf("写入失败不应回调，得 %d", n)
	}
}

// 回调里能再调 List（回调在锁外执行，不会自锁）。
func TestSharedOnChangeRunsOutsideLock(t *testing.T) {
	s, home := newStore(t)
	done := make(chan struct{})
	s.SetOnChange(func() {
		if _, err := s.List(); err != nil {
			t.Errorf("回调里 List 失败：%v", err)
		}
		close(done)
	})
	if err := s.Add(mkdir(t, home, "work"), AccessModify); err != nil {
		t.Fatalf("Add: %v", err)
	}
	select {
	case <-done:
	default:
		t.Fatal("回调未执行（可能在持锁状态下被吞了）")
	}
}

// 传 nil 取消回调。
func TestSharedOnChangeNilStopsCallback(t *testing.T) {
	s, home := newStore(t)
	n := 0
	s.SetOnChange(func() { n++ })
	s.SetOnChange(nil)
	if err := s.Add(mkdir(t, home, "x"), AccessRO); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if n != 0 {
		t.Fatalf("取消回调后不应再触发，得 %d", n)
	}
}
