# LanLink 技术落地选型（每功能一个方案）

选型原则：优先成熟 Go 库（star 数与最近提交为准，2026-12-30 查），没有再自己写；跨 macOS + Windows 是硬条件。★ = 推荐。

## 总表

| 功能 | 方案 | 依据 | 备注 / 风险 |
|---|---|---|---|
| 桌面壳 · 托盘 · 窗口 | ★ template（已定）+ Wails v3.1.0 自带 `application.SystemTray` | v3.1.0 的 `pkg/application/systemtray*.go` 有完整托盘实现（darwin/windows/linux） | base 没封装托盘，要自己接；`windows.yaml` 的 `main:true` 退出语义要改（托盘常在） |
| 设备发现 | ★ `hashicorp/mdns`（1.4k★，2026-12-27 仍有提交） | 活跃；`grandcat/zeroconf`（907★）最后提交 2023-12-07，停更 | macOS 15+ 会弹「本地网络」TCC，首次要人点一次 |
| 配对与通道 | 自写：配对码 → 交换自签证书 → mTLS + 长连接（TCP） | 没有找到内网开箱即用的 Go 配对层；协议本身不复杂 | 参考 LocalSend 的配对握手思路，但不照搬它的 HTTP 明文 REST |
| 文件发送 | 自写：流式 `io.Copy` + 进度回调 + sha256 校验 + tmp 文件 rename | 无现成 Go 库覆盖「托盘发起 + 多选 + 进度条」 | 断点续传不做；同名改名 `xxx (1).pdf` 自写 |
| 剪贴板（文本/图片） | ★ `golang.design/x/clipboard`（868★，2026-09-26） | 纯 Go 无 cgo，macOS/Windows 都支持文本 + PNG 图片；有 Watch 变更通知 | 剪贴板历史 99 条 + 锁定自己存 JSON |
| 截屏 | ★ `kbinani/screenshot`（1.57k★，2025-06-24） | 多显示器一次拿全，返回每个屏的 bounds，恰好对上「选对方哪台显示器」 | macOS 需屏幕录制权限；备选 Wails v3 自带 `application.Screen`（省一个依赖） |
| 键鼠注入（控制对方） | ★ `robotgo`（10.9k★，2026-12-14 仍更新） | Go 里唯一全平台成熟的输入注入库（mouse/keyboard），Windows + macOS 都可用 | 要 cgo；macOS 需辅助功能权限 |
| 键鼠捕获（本机事件转发） | 自写：macOS `CGEventTap`（cgo）、Windows `SetWindowsHookEx` 低级钩子 | robotgo 只管注入，不管全局捕获 | 本机事件捕获是最大不确定项，先做 spike 验证再排期 |
| 无障碍树 / 窗口列表（agent 看界面） | 自写：macOS `AXUIElement`、Windows `UIAutomation` | 没找到同时支持两平台的 Go 库；`robotgo` 只有有限的窗口信息 | 参考 `deploymenttheory/windows-mcp-server` 的返回结构；第二批做 |
| MCP server | ★ 官方 `modelcontextprotocol/go-sdk`（5.5k★，2026-12-30） | 规格跟随最紧，stdio + streamable HTTP 都有；`mark3labs/mcp-go`（9.3k★）作为备选 | 只监听 127.0.0.1 + stdio |
| 配置 | 标准库 `encoding/json` + 原子写（tmp + fsync + rename + `.bak`） | 配置只有几百字节，不值得上库；也不要 SQLite | 单进程独占写（守护进程），UI/MCP 走 IPC 提交 |
| 开机自启动 | 自写：macOS `~/Library/LaunchAgents/*.plist`、Windows `HKCU\...\Run` 键 | 20 行代码的事，引库反而多依赖 | 本机设置，跟随模式下不能被远端改 |
| 单实例 | template 自带 | 已跑通 | — |

## lan-mouse 移植：不做，只做参考

`go-anything analyze` 的结论（`/tmp/lm-analyze.md`）：lan-mouse 是 9 包 / 67 文件 / 16,499 行 Rust，切成 66 个单元，47 ready、**19 caution、0 blocked**；桥接层全部是 **C shared library**；最难的一块 `input-capture/src/macos.rs`（734 行）readiness 只有 **44**，`windows/` 826 行 69，`config.rs` 599 行 43（大量全局状态）。16k 行里真正对 LanLink 有用的只有「协议 + 键鼠」两块，其余是 GTK 界面、Wayland、XDG portal，跨平台上一半用不上。结论：**不移植；只借它的协议设计和键鼠分层（input-event / input-capture / input-emulation 三层）**，Go 侧用 robotgo 替代。

## 两个必须实测的风险点（不能靠库替代）

1. **本机键鼠事件捕获**：macOS `CGEventTap` 在「辅助功能」未授权时静默不工作，Windows 低级钩子在跨 UAC 提权窗口时不生效。第一次实现前要单独做一次 spike（各跑一次，确认能收能注入）。
2. **系统权限**：macOS 屏幕录制 / 辅助功能 / 本地网络三项 TCC，Windows UAC 弹窗；都只能由人点，程序只能查状态并提示。

## 落地顺序（代价最少→收益最大）

1. template 起骨架 + 托盘（Wails 自带）+ JSON 配置 → 能起来、能看到托盘。
2. mDNS 发现 + 配对 + mTLS 通道 → 两台机器能互相看见。
3. 剪贴板同步 + 文件发送（两者都只需通道 + 系统剪贴板/文件）→ 用户最常用的两个功能先能用。
4. 截屏（screenshot + 权限状态）→ 然后是 MCP 第一批工具包一层。
5. 键鼠捕获/注入（先 spike，再排期）。
