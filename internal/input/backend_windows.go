//go:build windows

package input

import (
	"fmt"

	rwin "github.com/go-vgo/robotgo/win"
)

// platformBackend 返回 Windows 实现：robotgo 的纯 Go 子包（SendInput / SetCursorPos），
// 无 cgo，可交叉编译；Windows 没有系统级授权概念，Permission 恒为 true。
func platformBackend() Backend { return &windowsBackend{} }

type windowsBackend struct{}

func (b *windowsBackend) Permission() (bool, error) { return true, nil }

func (b *windowsBackend) MoveTo(x, y int) error {
	if err := rwin.Move(x, y); err != nil {
		return fmt.Errorf("Move(%d,%d)：%w", x, y, err)
	}
	return nil
}

func (b *windowsBackend) MoveBy(dx, dy int) error {
	if err := rwin.MoveRelative(dx, dy); err != nil {
		return fmt.Errorf("MoveRelative(%d,%d)：%w", dx, dy, err)
	}
	return nil
}

func (b *windowsBackend) MouseDown() error {
	if err := rwin.Toggle("left", "down"); err != nil {
		return fmt.Errorf("Toggle(left,down)：%w", err)
	}
	return nil
}

func (b *windowsBackend) MouseUp() error {
	if err := rwin.Toggle("left", "up"); err != nil {
		return fmt.Errorf("Toggle(left,up)：%w", err)
	}
	return nil
}

func (b *windowsBackend) Click() error {
	if err := rwin.Click("left"); err != nil {
		return fmt.Errorf("Click(left)：%w", err)
	}
	return nil
}

func (b *windowsBackend) RightClick() error {
	if err := rwin.Click("right"); err != nil {
		return fmt.Errorf("Click(right)：%w", err)
	}
	return nil
}

func (b *windowsBackend) Scroll(dx, dy int) error {
	if err := rwin.Scroll(dx, dy); err != nil {
		return fmt.Errorf("Scroll(%d,%d)：%w", dx, dy, err)
	}
	return nil
}

func (b *windowsBackend) KeyDown(key string) error {
	if err := rwin.KeyToggle(key, "down"); err != nil {
		return fmt.Errorf("KeyToggle(%s,down)：%w", key, err)
	}
	return nil
}

func (b *windowsBackend) KeyUp(key string) error {
	if err := rwin.KeyToggle(key, "up"); err != nil {
		return fmt.Errorf("KeyToggle(%s,up)：%w", key, err)
	}
	return nil
}

func (b *windowsBackend) TypeText(text string) error {
	if err := rwin.TypeStr(text); err != nil {
		return fmt.Errorf("TypeStr：%w", err)
	}
	return nil
}
