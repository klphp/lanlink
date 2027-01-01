package services

import (
	"testing"

	"github.com/klphp/lanlink/internal/settings"
)

// TestRemoteSetCannotTouchAllowScreenCapture 远程设置通道改不到
// allowScreenCapture：整单回 err.settings.fieldNotAllowed，本机值不变。
func TestRemoteSetCannotTouchAllowScreenCapture(t *testing.T) {
	svc, peer, _ := settingsTestPair(t, "follow", func() string { return "allow" })

	if err := svc.RemoteSetSettings(peer.ident.ID, map[string]any{"allowScreenCapture": false}); err == nil {
		t.Fatal("远程改 allowScreenCapture 应被拒")
	} else if !containsKey(err.Error(), settings.ErrFieldNotAllowed.Error()) {
		t.Fatalf("应回 err.settings.fieldNotAllowed，得到 %v", err)
	}

	got, err := peer.store.Get()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !got.AllowScreenCapture {
		t.Fatal("被拒后本机 allowScreenCapture 不应被改动")
	}
}

func containsKey(msg, key string) bool {
	return len(msg) >= len(key) && (msg == key || indexOf(msg, key) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
