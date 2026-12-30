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

func TestToHomePathOutsideHome(t *testing.T) {
	home := "/Users/example"
	for _, in := range []string{"/tmp/foo", "/Volumes/Data/Projects", "/Users/example2/x", "/Users/example/../other"} {
		t.Run(in, func(t *testing.T) {
			if _, err := ToHomePathWithHome(in, home); !errors.Is(err, ErrOutsideHome) {
				t.Fatalf("ToHomePath(%q) 应返回 ErrOutsideHome，得到 %v", in, err)
			}
		})
	}
}

func TestToHomePathNotAbsolute(t *testing.T) {
	if _, err := ToHomePathWithHome("Documents", "/Users/example"); !errors.Is(err, ErrOutsideHome) {
		t.Fatalf("相对路径应返回 ErrOutsideHome，得到 %v", err)
	}
}
