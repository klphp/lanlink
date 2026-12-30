# LanLink

[English](README.md)

PC（macOS + Windows）上的内网协同与远程操作工具，技术栈 Wails v3 + Go + Vue 3。
托盘常驻，所有能力同时暴露为 MCP 工具，方便 agent 直接操作同网段的另一台机器。

## 做什么

- **设备发现**：同网段 mDNS 自动发现，每台设备配对一次
- **文件传输**：选择目标设备与一个或多个文件，随后立即开始传输，不弹出确认对话框
- **共享目录**：每台设备只共享自己的目录（只读 / 读写 / 可改）
- **剪贴板历史**：所有已配对设备都能看、能删，默认 99 条，锁定条目永不被淘汰
- **跨机截屏**：可指定对方设备的某台显示器
- **键盘鼠标控制**：控制对方设备
- **MCP 接口**（stdio + 本机 HTTP）：`exec`、`fs.*`、`ui.tree`、`screenshot_*`、`node.list`、`job.*` 等结构化工具，统一用 `node` 参数寻址

## 权限

访问控制按设备配置，且只在该设备本地生效：规则只有本机可以修改。模型由两个设置项构成。

| 设置项 | 取值 | 默认 | 作用范围 |
| --- | --- | --- | --- |
| 操作权限 | 允许 / 禁止 | 允许 | 所有入站请求的总开关：文件传输、共享目录访问、屏幕截取、键盘与鼠标控制、设置修改 |
| 配置修改权限 | 自主 / 跟随 | 自主 | 是否允许其他设备修改本机设置 |

最终行为由两项的组合决定：

| 操作权限 | 配置修改权限 | 行为 |
| --- | --- | --- |
| 允许 | 自主 | 接受远程操作；设置仅本机可改。 |
| 允许 | 跟随 | 接受远程操作，并允许其他设备修改本机设置。 |
| 禁止 | 自主或跟随 | 拒绝全部远程请求，跟随状态下提交的设置修改同样被拒绝。 |

设备之间为对等关系：不设中心节点，不设协调者，也不进行选举。任意设备都可以向其他设备发起操作。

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
