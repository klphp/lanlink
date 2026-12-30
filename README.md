# LanLink

[中文说明](README.zh-CN.md)

LAN collaboration and remote-control tool for PC (macOS + Windows), built with
[Wails v3](https://wails.io) + Go + Vue 3. It lives in the tray and every
capability is also exposed as an MCP tool so that agents can drive other
machines on the same LAN.

## What it does

- **Device discovery** on the local network (mDNS), one-time pairing per device
- **File transfer** — select a target device and one or more files; the transfer starts immediately without a confirmation dialog
- **Shared folders** — each device shares its own directories (read / read-write / full)
- **Clipboard history** — all paired devices can view and delete entries, 99 entries by default,
  locked entries are never evicted
- **Screen capture** of a remote device's display (per-display selection)
- **Keyboard / mouse control** of a remote device
- **MCP interface** (stdio + local HTTP) — structured `exec`, `fs.*`, `ui.tree`,
  `screenshot_*`, `node.list`, `job.*` tools, all addressed by a `node` parameter

## Permissions

Access control is configured per device and is local to that device: only the device itself can change its rules. Two settings define the model.

| Setting | Values | Default | Scope |
| --- | --- | --- | --- |
| Operation permission | Allow / Deny | Allow | Master switch for every inbound request: file transfer, shared-folder access, screen capture, keyboard and mouse control, and settings changes |
| Settings permission | Own / Follow | Own | Whether other devices may modify this device's settings |

The effective behaviour is determined by the combination of both:

| Operation | Settings | Behaviour |
| --- | --- | --- |
| Allow | Own | Remote operations are accepted; settings changes are accepted from this device only. |
| Allow | Follow | Remote operations are accepted, and other devices may modify this device's settings. |
| Deny | Own or Follow | All remote requests are rejected, including settings changes submitted under Follow. |

Devices are peers: no host, no coordinator, and no election. Any device can initiate an operation against any other device.

## Status

Early stage: the skeleton is in place. Design documents and
the clickable HTML prototype live in [`design/`](design/):

- [`design/prototype/DESIGN-BRIEF.md`](design/prototype/DESIGN-BRIEF.md) — behaviour rules (single source of truth)
- [`design/prototype/lanlink-prototype-v4.html`](design/prototype/lanlink-prototype-v4.html) — latest UI prototype
- [`design/TECH-SELECTION.md`](design/TECH-SELECTION.md) — library choices per feature

Business code has not landed yet.

## Build

Requires macOS 13+, Go 1.26+, Node 20+, and
`go install github.com/wailsapp/wails/v3/cmd/wails3@latest`.

```bash
cd frontend && npm install && cd ..
./scripts/gen-bindings.sh
wails3 task build          # or: wails3 task package
```

## Unsigned builds

This is a self-use app and has not been code-signed.

## License

[MIT](LICENSE).
