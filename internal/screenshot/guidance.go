package screenshot

import (
	"sync"
	"time"
)

// guideMu 保护上次引导时间；10 秒内只引导一次，避免反复骚扰用户。
var (
	guideMu   sync.Mutex
	guideLast time.Time
)

// guideInterval 两次系统授权引导之间的最短间隔。
const guideInterval = 10 * time.Second

// GuidePermission 权限不足时的系统授权引导：已授权返回 true；未授权就弹系统
// 原生授权对话框、并把「系统设置 → 隐私与安全性 → 屏幕录制」面板拉到前台
// （节流 10 秒），返回 false。
//
// 授权变更要重启应用才生效（macOS 对已运行进程不重新判定 TCC），界面拿这个
// 返回值提示用户重启。
func (s *Service) GuidePermission() bool {
	if s != nil && s.be != nil {
		if granted, err := s.be.Permission(); err == nil && granted {
			return true
		}
	}
	guideMu.Lock()
	now := time.Now()
	if !guideLast.IsZero() && now.Sub(guideLast) < guideInterval {
		guideMu.Unlock()
		return false
	}
	guideLast = now
	guideMu.Unlock()
	RequestPermissionPrompt()
	_ = OpenSystemSettings()
	return false
}
