# LanLink

[English](README.md)

PC（macOS + Windows）上的内网协同与远程操作工具，技术栈 Wails v3 + Go + Vue 3。
托盘常驻，所有能力同时暴露为 MCP 工具，方便 agent 直接操作同网段的另一台机器。

## 做什么

- **设备发现**：同网段 mDNS 自动发现，每台设备配对一次
- **发送文件**：选设备 → 选文件（可多选）→ 直接发，不弹确认框
- **共享目录**：每台设备只共享自己的目录（只读 / 读写 / 可改）
- **剪贴板历史**：所有已配对设备都能看、能删，默认 99 条，锁定条目永不被淘汰
- **跨机截屏**：可指定对方设备的某台显示器
- **键盘鼠标控制**：控制对方设备
- **MCP 接口**（stdio + 本机 HTTP）：`exec`、`fs.*`、`ui.tree`、`screenshot_*`、`node.list`、`job.*` 等结构化工具，统一用 `node` 参数寻址

## 权限：每台设备两个开关

每台设备有两个开关，只有本机能改，别的设备改不了。

- **操作权限**：允许 / 禁止。这是总开关。
  - 允许：配对过的设备可以给它发文件、截屏、控制键鼠、改设置。
  - 禁止：上面这些一律拒绝。
- **配置修改权限**：自主 / 跟随。
  - 自主：这台设备的设置只有本机能改。
  - 跟随：配对过的设备可以远程改它的设置，但前提是它的操作权限是「允许」。

实际就三种情况：

- 允许 + 自主：常规用法。别人能操作这台设备，设置仍由本机说了算。
- 允许 + 跟随：全交给别人管。别人既能操作，也能改设置。
- 禁止：谁也动不了，改设置也不行（跟随也一样）。

设备之间没有主从：任何一台都能操作任何一台，不用选出一台当主机。

## 现状

早期阶段：骨架已搭好。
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

自用产品，没做签名。

## 开源协议

[MIT](LICENSE)。
