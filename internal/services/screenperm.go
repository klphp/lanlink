package services

// GuideScreenPermission 本机「允许截取本机屏幕」刚被打开时调用：本机已有系统
// 「屏幕录制」授权返回 true；没有就弹系统授权对话框 + 把「系统设置 → 隐私与
// 安全性 → 屏幕录制」面板拉到前台（节流 10 秒），返回 false，界面据此提示
// 「授权后需重启应用才生效」。
//
// 这里只负责引导，不负责报错：真正的拒绝由截图服务回
// err.screenshot.permissionDenied，界面按那个错误码提示。
func (s *LanlinkService) GuideScreenPermission() bool {
	if s == nil || s.shot == nil {
		return true
	}
	return s.shot.GuidePermission()
}
