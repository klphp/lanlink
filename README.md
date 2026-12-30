# LanLink

[中文说明](README.zh-CN.md)

LAN collaboration and remote-control tool for PC (macOS + Windows), built with
[Wails v3](https://wails.io) + Go + Vue 3. It lives in the tray and every
capability is also exposed as an MCP tool so that agents can drive other
machines on the same LAN.

## What it does

- **Device discovery** on the local network (mDNS), one-time pairing per device
- **File sending** — pick a device, pick files (multi-select), done; no confirm dialog
- **Shared folders** — each device shares its own directories (read / read-write / full)
- **Clipboard history** — all paired devices can view and delete entries, 99 entries by default,
  locked entries are never evicted
- **Screen capture** of a remote device's display (per-display selection)
- **Keyboard / mouse control** of a remote device
- **MCP interface** (stdio + local HTTP) — structured `exec`, `fs.*`, `ui.tree`,
  `screenshot_*`, `node.list`, `job.*` tools, all addressed by a `node` parameter

## Permissions: two switches per device

Each device has two switches of its own, and only that device can change them.

- **Operation permission**: Allow / Deny. The master switch.
  - Allow: paired devices may send it files, take screenshots, control its keyboard and mouse, and change its settings.
  - Deny: all of the above are refused.
- **Settings permission**: Own / Follow.
  - Own: only this device can change its settings.
  - Follow: paired devices may change its settings remotely, but only while its operation permission is Allow.

In practice that is three cases:

- Allow + Own: normal use. Others can operate this device; settings stay under local control.
- Allow + Follow: fully handed over. Others can both operate it and change its settings.
- Deny: nothing remote gets through, not even settings changes (Follow or not).

There is no host or master: any device can operate any other, nothing needs to be elected.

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
