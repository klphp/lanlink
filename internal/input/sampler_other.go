//go:build !darwin && !windows

package input

import "fmt"

type unsupportedSampler struct{}

func platformSampler() Sampler { return unsupportedSampler{} }

func (unsupportedSampler) Permission() (bool, error) {
	return false, fmt.Errorf("%w：当前平台不支持键鼠采集", ErrUnsupported)
}

func (unsupportedSampler) Cursor() (int, int) { return 0, 0 }

func (unsupportedSampler) Button(int) bool { return false }

func (unsupportedSampler) KeyState(int) bool { return false }

func (unsupportedSampler) KeyName(int) (string, bool) { return "", false }
