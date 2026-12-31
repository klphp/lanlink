package settings

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// OpListDir 远程设置里的「列对方机器上的目录」操作。
//
// 只列子目录名：不返回文件名、大小、内容，也不提供下载 —— 这个操作只服务于
// 「远程设置页选一个目录」这一件事。
const OpListDir = "settings.listDir"

// 列目录错误码（对外即 err.remote.<名>）。
var (
	// ErrRemoteNoSuchDir 对方机器上没有这个目录。
	ErrRemoteNoSuchDir = errors.New("err.remote.noSuchDir")
	// ErrRemoteNotDir 对方机器上这个路径不是目录（是文件或别的东西）。
	ErrRemoteNotDir = errors.New("err.remote.notDir")
)

// DirListing 列一个目录的结果：当前路径、上层路径、子目录名。
type DirListing struct {
	// Path 当前目录（对方机器上的绝对路径）。
	Path string `json:"path"`
	// Parent 上层目录；空串 = 已在最上层（根）。
	Parent string `json:"parent,omitempty"`
	// Dirs 子目录名（已排序，不含文件）。
	Dirs []string `json:"dirs"`
	// Roots 根层入口（Windows 盘符列表）；非 Windows 为空。
	Roots []string `json:"roots,omitempty"`
	// Home 对方机器的家目录（~ 展开后的绝对路径），给界面「回到首页」用。
	Home string `json:"home"`
}

// DirLister 列目录的实现。Home / Roots 可注入（测试用），零值走本机实际环境。
type DirLister struct {
	// Home 返回家目录；nil 用 os.UserHomeDir。
	Home func() string
	// Roots 返回根层入口（Windows 盘符）；nil 用平台默认。
	Roots func() []string
}

func (l DirLister) home() string {
	if l.Home != nil {
		return l.Home()
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return h
}

func (l DirLister) roots() []string {
	if l.Roots != nil {
		return l.Roots()
	}
	return platformRoots()
}

// List 列出 path 下的子目录。
//
// path 空串或 "~" = 家目录；~/ 开头（或 ~\）按家目录展开；其余按对端系统的
// 绝对路径处理（Windows 盘符如 E:\ 原样交给 filepath）。
// 路径不存在回 ErrRemoteNoSuchDir，路径存在但不是目录回 ErrRemoteNotDir。
func (l DirLister) List(path string) (DirListing, error) {
	home := l.home()
	p := strings.TrimSpace(path)
	switch {
	case p == "" || p == "~":
		p = home
	case strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`):
		p = filepath.Join(home, p[2:])
	}
	if p == "" {
		return DirListing{}, fmt.Errorf("%w: 拿不到对方机器的家目录", ErrRemoteNoSuchDir)
	}
	p = filepath.Clean(p)
	st, err := os.Stat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DirListing{}, fmt.Errorf("%w: %s", ErrRemoteNoSuchDir, p)
		}
		return DirListing{}, fmt.Errorf("读目录 %s 失败：%w", p, err)
	}
	if !st.IsDir() {
		return DirListing{}, fmt.Errorf("%w: %s", ErrRemoteNotDir, p)
	}
	ents, err := os.ReadDir(p)
	if err != nil {
		return DirListing{}, fmt.Errorf("读目录 %s 失败：%w", p, err)
	}
	dirs := make([]string, 0, len(ents))
	for _, de := range ents {
		// 只收目录：文件名、大小、内容一律不回。
		if de.IsDir() {
			dirs = append(dirs, de.Name())
		}
	}
	sort.Strings(dirs)
	parent := filepath.Dir(p)
	if parent == p {
		parent = ""
	}
	return DirListing{Path: p, Parent: parent, Dirs: dirs, Roots: l.roots(), Home: home}, nil
}
