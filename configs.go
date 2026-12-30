package main

import (
	"embed"
	"log/slog"
	"os"
	"strings"

	"github.com/klphp/lanlink/internal/config"
)

// 配置文件嵌入二进制。
//
// 桌面应用不能要求用户旁边放一堆 yaml —— 双击就该能跑。开发时改配置
// 重新构建即可（wails3 dev 会自动重建）。
//
// embed 必须写在根包：Go 的 //go:embed 不允许引用父目录，
// 放在 internal/config 里会连 ../../config 都写不出来。
//
//go:embed config/app.yaml config/windows.yaml
var configFS embed.FS

// loadConfig 读内嵌配置并解析。
// configPathEnv 允许用环境变量指向外部 app.yaml。
// 用途：联调更新时把 update 指向模拟源，不必为每次改动重新构建。
const configPathEnv = "APP_CONFIG"

func loadConfig() (*config.Config, error) {
	appYAML, err := configFS.ReadFile("config/app.yaml")
	if err != nil {
		return nil, err
	}
	// APP_CONFIG 指向外部 app.yaml 时优先用它（联调更新、切换更新源时不必重新构建）
	if p := strings.TrimSpace(os.Getenv(configPathEnv)); p != "" {
		if raw, readErr := os.ReadFile(p); readErr == nil {
			appYAML = raw
			slog.Info("使用外部配置", "path", p)
		} else {
			slog.Warn("外部配置读不到，回退内嵌配置", "path", p, "err", readErr)
		}
	}
	windowsYAML, err := configFS.ReadFile("config/windows.yaml")
	if err != nil {
		return nil, err
	}
	return config.Parse(appYAML, windowsYAML)
}
