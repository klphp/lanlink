package settings

import (
	"errors"
	"testing"
)

var errBoom = errors.New("boom")

// 写入成功后要回调一次（锁外），失败不回调。
func TestSetAndPatchFireOnChange(t *testing.T) {
	st, _ := newStore(t)
	n := 0
	st.SetOnChange(func() { n++ })

	v := st.cur
	v.DeviceName = "新名字"
	if err := st.Set(v); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if n != 1 {
		t.Fatalf("Set 成功后应回调 1 次，得 %d", n)
	}

	if _, err := st.Patch(func(cur *Settings) error {
		cur.DeviceName = "再改"
		return nil
	}); err != nil {
		t.Fatalf("Patch: %v", err)
	}
	if n != 2 {
		t.Fatalf("Patch 成功后应回调第 2 次，得 %d", n)
	}

	// 校验失败不写盘、也不回调。
	if _, err := st.Patch(func(cur *Settings) error {
		cur.DeviceName = "x"
		return errBoom
	}); err == nil {
		t.Fatal("mutate 返回错误时 Patch 应失败")
	}
	if n != 2 {
		t.Fatalf("写入失败不应回调，得 %d", n)
	}
}

// 回调里能再调 Get（说明回调是在锁外执行的，不在持锁状态下回调）。
func TestOnChangeRunsOutsideLock(t *testing.T) {
	st, _ := newStore(t)
	done := make(chan struct{})
	fired := false
	st.SetOnChange(func() {
		// 只验证回调里能再调 Get（要是在持锁状态下回调，这里会自锁）。
		if fired {
			return
		}
		fired = true
		if _, err := st.Get(); err != nil {
			t.Errorf("回调里 Get 失败：%v", err)
		}
		close(done)
	})
	v := st.cur
	v.DeviceName = "先写"
	if err := st.Set(v); err != nil {
		t.Fatalf("Set: %v", err)
	}
	select {
	case <-done:
	default:
		t.Fatal("回调未执行（可能在持锁状态下被吞了）")
	}
}

// 传 nil 取消回调。
func TestSetOnChangeNilStopsCallback(t *testing.T) {
	st, _ := newStore(t)
	n := 0
	st.SetOnChange(func() { n++ })
	st.SetOnChange(nil)
	v := st.cur
	v.DeviceName = "x"
	if err := st.Set(v); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if n != 0 {
		t.Fatalf("取消回调后不应再触发，得 %d", n)
	}
}
