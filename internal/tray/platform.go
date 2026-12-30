// 平台判断单独放一处，避免 tray.go 里散落 runtime.GOOS 判断。
package tray

import "runtime"

func isMac() bool { return runtime.GOOS == "darwin" }
