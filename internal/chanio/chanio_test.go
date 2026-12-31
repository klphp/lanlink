package chanio

import "testing"

func TestSplit(t *testing.T) {
	if got := Split(0, 0); got != nil {
		t.Fatalf("空数据应返回 nil，得到 %v", got)
	}
	if got := Split(100, 0); len(got) != 1 || got[0] != [2]int{0, 100} {
		t.Fatalf("size 为 0 应用 ChunkSize，得到 %v", got)
	}
	got := Split(100, 32)
	if len(got) != 4 {
		t.Fatalf("100 按 32 切应得 4 块，得到 %d：%v", len(got), got)
	}
	want := [][2]int{{0, 32}, {32, 64}, {64, 96}, {96, 100}}
	for i, w := range want {
		if got[i] != w {
			t.Fatalf("第 %d 块应为 %v，得到 %v", i, w, got[i])
		}
	}
}
