package window

import (
	"runtime"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/klphp/lanlink/internal/config"
)

// 这两个用例守「窗口能压在别的全屏应用之上」这条：
//
//	overFullScreen 打开  → macOS: CollectionBehavior=CanJoinAllSpaces|FullScreenAuxiliary,
//	                       WindowLevel=floating；Windows: AlwaysOnTop=true
//	没打开（其它所有窗口）→ 保持默认：CollectionBehavior=0、WindowLevel=""、不置顶
//
// 删掉 buildOptions 里 OverFullScreen 那段，TestBuildOptionsOverFullScreen 必红；
// 把那段挪到条件外面（对每个窗口都生效），TestBuildOptionsWithoutOverFullScreenKeepsDefault 必红。
func TestBuildOptionsOverFullScreen(t *testing.T) {
	opts := buildOptions("clipboard", config.Window{
		Title:          "剪贴板历史",
		URL:            "/?view=clipboard",
		Frameless:      true,
		OverFullScreen: true,
	})

	if runtime.GOOS == "darwin" {
		want := application.MacWindowCollectionBehaviorCanJoinAllSpaces |
			application.MacWindowCollectionBehaviorFullScreenAuxiliary
		if opts.Mac.CollectionBehavior != want {
			t.Fatalf("CollectionBehavior 应为 %d（CanJoinAllSpaces|FullScreenAuxiliary），实际 %d", want, opts.Mac.CollectionBehavior)
		}
		if opts.Mac.WindowLevel != application.MacWindowLevelFloating {
			t.Fatalf("WindowLevel 应为 floating，实际 %q", opts.Mac.WindowLevel)
		}
		return
	}
	if !opts.AlwaysOnTop {
		t.Fatal("非 darwin 平台 overFullScreen 应落到 AlwaysOnTop=true")
	}
}

func TestBuildOptionsWithoutOverFullScreenKeepsDefault(t *testing.T) {
	opts := buildOptions("about", config.Window{
		Title:     "关于",
		URL:       "/?view=about",
		Modal:     false,
		Frameless: true,
		// OverFullScreen 留 false
	})

	if runtime.GOOS == "darwin" {
		if opts.Mac.CollectionBehavior != 0 {
			t.Fatalf("未配 overFullScreen 的窗口 CollectionBehavior 应保持 0，实际 %d", opts.Mac.CollectionBehavior)
		}
		if opts.Mac.WindowLevel != "" {
			t.Fatalf("未配 overFullScreen 的窗口 WindowLevel 应保持空，实际 %q", opts.Mac.WindowLevel)
		}
	}
	if opts.AlwaysOnTop {
		t.Fatal("未配 overFullScreen 的窗口不应被置顶")
	}
}
