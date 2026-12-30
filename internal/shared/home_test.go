package shared

import (
	"errors"
	"testing"
)

func TestToHomePath(t *testing.T) {
	home := "/Users/example"
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"子目录", "/Users/example/Documents/notes", "~/Documents/notes"},
		{"家目录本身", "/Users/example", "~/"},
		{"家目录带尾斜杠", "/Users/example/", "~/"},
		{"子目录带尾斜杠", "/Users/example/Pictures/", "~/Pictures"},
		{"带点点不越界", "/Users/example/a/../b", "~/b"},
		{"空串（取消）", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ToHomePathWithHome(c.in, home)
			if err != nil {
				t.Fatalf("ToHomePath(%q) 报错: %v", c.in, err)
			}
			if got != c.want {
				t.Fatalf("ToHomePath(%q) = %q, 期望 %q", c.in, got, c.want)
			}
		})
	}
}

// 家目录之外的目录不再报错：原样返回清理后的绝对路径（共享目录允许家目录外）。
func TestToHomePathOutsideHomeKeepsAbsolute(t *testing.T) {
	home := "/Users/example"
	cases := []struct {
		in   string
		want string
	}{
		{"/tmp/foo", "/tmp/foo"},
		{"/Volumes/Data/Projects", "/Volumes/Data/Projects"},
		{"/Users/example2/x", "/Users/example2/x"},
		{"/Users/example/../other", "/Users/other"},
		{"/tmp/foo/", "/tmp/foo"},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			got, err := ToHomePathWithHome(c.in, home)
			if err != nil {
				t.Fatalf("ToHomePath(%q) 报错: %v", c.in, err)
			}
			if got != c.want {
				t.Fatalf("ToHomePath(%q) = %q, 期望 %q", c.in, got, c.want)
			}
		})
	}
}

func TestToHomePathNotAbsolute(t *testing.T) {
	if _, err := ToHomePathWithHome("Documents", "/Users/example"); !errors.Is(err, ErrBadPath) {
		t.Fatalf("相对路径应返回 ErrBadPath，得到 %v", err)
	}
}
