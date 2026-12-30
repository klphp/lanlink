//go:build darwin

package input

/*
#cgo LDFLAGS: -framework ApplicationServices
#include <ApplicationServices/ApplicationServices.h>

static int lnk_ax_trusted(void) { return AXIsProcessTrusted() ? 1 : 0; }
*/
import "C"

import (
	"errors"
	"fmt"

	"github.com/go-vgo/robotgo"
)

// platformBackend 返回 macOS 实现：robotgo（CGEvent）+ AXIsProcessTrusted。
func platformBackend() Backend { return &darwinBackend{} }

type darwinBackend struct{}

func (b *darwinBackend) Permission() (bool, error) {
	return C.lnk_ax_trusted() != 0, nil
}

func (b *darwinBackend) MoveTo(x, y int) error {
	if err := robotgo.Move(x, y); err != nil {
		return fmt.Errorf("Move(%d,%d)：%w", x, y, err)
	}
	return nil
}

func (b *darwinBackend) MoveBy(dx, dy int) error {
	if err := robotgo.MoveRelative(dx, dy); err != nil {
		return fmt.Errorf("MoveRelative(%d,%d)：%w", dx, dy, err)
	}
	return nil
}

func (b *darwinBackend) MouseDown() error {
	if err := robotgo.Toggle("left"); err != nil {
		return fmt.Errorf("Toggle(left,down)：%w", err)
	}
	return nil
}

func (b *darwinBackend) MouseUp() error {
	if err := robotgo.Toggle("left", "up"); err != nil {
		return fmt.Errorf("Toggle(left,up)：%w", err)
	}
	return nil
}

func (b *darwinBackend) Click() error {
	if err := robotgo.Click("left"); err != nil {
		return fmt.Errorf("Click(left)：%w", err)
	}
	return nil
}

func (b *darwinBackend) RightClick() error {
	if err := robotgo.Click("right"); err != nil {
		return fmt.Errorf("Click(right)：%w", err)
	}
	return nil
}

func (b *darwinBackend) Scroll(dx, dy int) error {
	if err := robotgo.Scroll(dx, dy); err != nil {
		return fmt.Errorf("Scroll(%d,%d)：%w", dx, dy, err)
	}
	return nil
}

func (b *darwinBackend) KeyDown(key string) error {
	if err := robotgo.KeyToggle(key, "down"); err != nil {
		return fmt.Errorf("KeyToggle(%s,down)：%w", key, err)
	}
	return nil
}

func (b *darwinBackend) KeyUp(key string) error {
	if err := robotgo.KeyToggle(key, "up"); err != nil {
		return fmt.Errorf("KeyToggle(%s,up)：%w", key, err)
	}
	return nil
}

func (b *darwinBackend) TypeText(text string) error {
	if err := robotgo.TypeStr(text); err != nil {
		return fmt.Errorf("TypeStr：%w", err)
	}
	return nil
}

var _ = errors.Is
