//go:build !darwin && !windows

package input

// platformBackend 在其它平台返回不可用后端：注入返回 err.input.unsupported，
// Permission 返回 false。
func platformBackend() Backend { return unsupportedBackend{} }

type unsupportedBackend struct{}

func (unsupportedBackend) Permission() (bool, error) { return false, nil }

func (unsupportedBackend) MoveTo(int, int) error { return ErrUnsupported }
func (unsupportedBackend) MoveBy(int, int) error { return ErrUnsupported }
func (unsupportedBackend) MouseDown() error      { return ErrUnsupported }
func (unsupportedBackend) MouseUp() error        { return ErrUnsupported }
func (unsupportedBackend) Click() error          { return ErrUnsupported }
func (unsupportedBackend) RightClick() error     { return ErrUnsupported }
func (unsupportedBackend) Scroll(int, int) error { return ErrUnsupported }
func (unsupportedBackend) KeyDown(string) error  { return ErrUnsupported }
func (unsupportedBackend) KeyUp(string) error    { return ErrUnsupported }
func (unsupportedBackend) TypeText(string) error { return ErrUnsupported }
