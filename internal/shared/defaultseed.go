package shared

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// 首次启动自动开的那一份默认共享目录：家目录下的 LanLink（Windows 是
// %USERPROFILE%\LanLink，macOS 是 ~/LanLink）。入库写法固定 "~/LanLink"，
// 权限给到最高一档（可改），用户可在设置页改档或删掉它。
const (
	// DefaultSharePath 首次启动自动开的那条共享目录（家目录下 LanLink）。
	DefaultSharePath = "~/LanLink"
	defaultShareName = "LanLink"
	defaultSharePerm = 0o755
)

// EnsureDefault 首次启动（shared.json 文件不存在）时自动开一份默认共享目录：
// 建好家目录下的 LanLink 目录（已存在就复用），再往表里写一条
// {path: "~/LanLink", access: "modify"} 并走 Store 的原子写盘路径落盘。
//
// 只认「文件不存在」这一种情形：shared.json 已经在（哪怕用户把 dirs 删空成
// []）一律不动，绝不把用户删掉的目录自动加回来；文件损坏也不碰（那是
// refreshLocked 的事，留给调用方处理）。
//
// 幂等：连着调用两次只有一条（第二次看到文件已存在直接返回）。
// 建目录或写盘失败返回带原因的错误，由调用方打日志，不在这里吞。
func (s *Store) EnsureDefault() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := os.Stat(s.path); err == nil {
		// 文件已在：无论里面是空列表还是别的，都不动。
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("检查共享目录表 %s 失败：%w", s.path, err)
	}

	home, err := s.homeDir()
	if err != nil {
		return fmt.Errorf("拿不到用户主目录，无法创建默认共享目录：%w", err)
	}
	abs := filepath.Join(home, defaultShareName)
	if err := os.MkdirAll(abs, defaultSharePerm); err != nil {
		return fmt.Errorf("创建默认共享目录 %s 失败：%w", abs, err)
	}
	if info, err := os.Stat(abs); err != nil {
		return fmt.Errorf("默认共享目录 %s 不可访问：%w", abs, err)
	} else if !info.IsDir() {
		return fmt.Errorf("默认共享目录 %s 已存在但不是目录", abs)
	}

	// 文件不存在 → 内存里是空表（refreshLocked 的口径），直接加一条走 writeLocked。
	if err := s.refreshLocked(); err != nil {
		return err
	}
	next := append(cloneEntries(s.entries), Entry{Path: DefaultSharePath, Access: AccessModify})
	return s.writeLocked(next, cloneExtras(s.extras))
}
