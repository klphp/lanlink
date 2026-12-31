// Package uiapi 读本机界面结构（窗口列表、辅助功能树、按属性找节点），
// 给 MCP 的 window.list / ui.tree / ui.find 用——读结构，不靠截图猜。
//
// 选型（2026-12，两个候选都评估过）：
//
//	macOS：cgo 直连 ApplicationServices（AXUIElement）——选它。
//	  候选 A：robotgo v1.x——它主抓输入/截图，没有暴露 AX 树遍历
//	  （只能拿到当前前台窗口标题），要树还得自己写 cgo；依赖还带一整套
//	  CGEvent/屏幕抓取，这里只要读，不引。
//	  候选 B：cgo 直连 AXUIElement（AXUIElementCreateApplication、
//	  AXUIElementCopyAttributeValue 拿 AXWindows/AXChildren/AXRole/AXTitle/
//	  AXValue/AXPosition/AXSize，AXUIElementCopyMultipleAttributeValues 批量取）
//	  ——选它。代码量约 300 行，无第三方依赖，属性批量取把每次节点枚举的
//	  IPC 往返从 6 次降到 1 次。
//
//	Windows：go-ole（已在模块缓存里，go-ole v1.3.0）走 UI Automation COM——选它。
//	  候选 A：go-ole + IUIAutomation（CLSID_CUIAutomation）late-bound Invoke
//	  （IDispatch::Invoke 按 dispid 调 get_RootElement/FindAll/Condition）——
//	  选它，纯 Go、无需注册类型库。
//	  候选 B：手写 COM vtable syscall——工作量大且容易泄漏引用计数，没选。
//
// 已知限制（写清楚，不兜底）：
//   - macOS 读别的应用的 AX 树要「辅助功能」授权；未授权时
//     AXIsProcessTrusted() 为 false，这里返回 err.uiapi.permissionDenied + 指引，
//     绝不返回空列表当成功。
//   - Windows 上没有等价的系统级授权闸门，Permission() 恒为 true；被 UIPI
//     挡住的高权限窗口只能读到空/被拒的结果（调用方按 windows 列表为空看）。
//   - 跨机调用通道单行 32MB 上限（internal/pair 的 MaxLineBytes）：ui.tree 的文本按 maxNodes 截断后再发，
//     节点数超过 1000 只取前 1000（返回 truncated=true 与整棵树的 total）。
//   - 只读：本包不提供点击/输入（写操作留给后续 exec/键鼠工具）。
package uiapi
