# LanLink

[English](README.md)

PC（macOS + Windows）上的内网协同与远程操作工具，技术栈 Wails v3 + Go + Vue 3。
托盘常驻，所有能力同时暴露为 MCP 工具，方便 agent 直接操作同网段的另一台机器。

## 做什么

- **设备发现**：同网段 mDNS 自动发现，每台设备配对一次
- **发送文件**：选设备 → 选文件（可多选）→ 直接发，不弹确认框
- **共享目录**：每台设备只共享自己的目录（只读 / 读写 / 可改）
- **剪贴板历史**：所有已配对设备可见，默认 99 条，锁定条目永不被淘汰；只有本机能把条目删掉
- **跨机截屏**：可指定对方设备的某台显示器
- **键盘鼠标控制**：控制对方设备
- **MCP 接口**（stdio + 本机 HTTP）：`exec`、`fs.*`、`ui.tree`、`screenshot_*`、`node.list`、`job.*` 等结构化工具，统一用 `node` 参数寻址

## 两个开关，没有主机

不设主机、不做选举、不做主机转移。每台设备只有两个开关，且**始终只能在本机修改**：

| 开关 | 取值 | 含义 |
|---|---|---|
| 配置修改权限 | 自主（默认）/ 跟随 | 跟随 = 允许其它已配对设备远程改本机设置 |
| 操作权限 | 允许（默认）/ 禁止 | 总闸：禁止时拒绝一切远程操作，配置修改也拒 |

远程发来的设置修改，只有**操作权限 = 允许 且 配置修改权限 = 跟随**时才生效；
否则一律拒绝，并给出指明来源设备的原因。

## 现状

早期阶段：仓库刚从 [`klphp/template`](https://github.com/klphp/template) 起了个骨架。
设计文档与可点的 HTML 原型在 [`design/`](design/)：

- [`design/prototype/DESIGN-BRIEF.md`](design/prototype/DESIGN-BRIEF.md)：行为规则（唯一真源）
- [`design/prototype/lanlink-prototype-v4.html`](design/prototype/lanlink-prototype-v4.html)：最新 UI 原型
- [`design/TECH-SELECTION.md`](design/TECH-SELECTION.md)：各功能的选型

业务代码尚未开始。

## 构建

需要 macOS 13+、Go 1.26+、Node 20+，以及
`go install github.com/wailsapp/wails/v3/cmd/wails3@latest`。

```bash
cd frontend && npm install && cd ..
./scripts/gen-bindings.sh
wails3 task build          # 或 wails3 task package
```

## 未签名说明

**发布包没有签名。** 没有 Apple Developer ID 签名与公证，也没有 Windows 代码签名证书。

- macOS：首次打开会被 Gatekeeper 拦住。右键点应用 → 打开，或执行
  `xattr -dr com.apple.quarantine /Applications/LanLink.app`。
- Windows：SmartScreen 会提示「Windows 已保护你的电脑」，点「更多信息」→「仍要运行」。

这是有意为之（自用应用，没做签名），不是 bug。环境不允许运行未签名程序的话，请自行编译。

## 开源协议

[MIT](LICENSE)。
