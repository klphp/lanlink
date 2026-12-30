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
- **Clipboard history** — visible to all paired devices, 99 entries by default,
  locked entries are never evicted; only the owner device can delete
- **Screen capture** of a remote device's display (per-display selection)
- **Keyboard / mouse control** of a remote device
- **MCP interface** (stdio + local HTTP) — structured `exec`, `fs.*`, `ui.tree`,
  `screenshot_*`, `node.list`, `job.*` tools, all addressed by a `node` parameter

## Two switches, no leader

There is no host / master election and no failover. Every device carries its own
two settings, always editable only on the device itself:

| Setting | Values | Meaning |
|---|---|---|
| Config edit permission | `self` (default) / `follow` | `follow` lets other paired devices change this device's settings |
| Operation permission | `allow` (default) / `deny` | the master switch: `deny` rejects every remote operation, config edits included |

An edit sent from another device takes effect only when **operation permission is
`allow` and config edit permission is `follow`**. Otherwise it is refused with a
reason naming the sending device.

## Status

Early: the repository was just bootstrapped from
[`klphp/template`](https://github.com/klphp/template). Design documents and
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

**Releases are unsigned.** There is no Apple Developer ID signature or
notarization, and no Windows code-signing certificate.

- macOS: Gatekeeper will block the first launch. Right-click the app → *Open*,
  or `xattr -dr com.apple.quarantine /Applications/LanLink.app`.
- Windows: SmartScreen will show "Windows protected your PC". Click *More info* →
  *Run anyway*.

This is intentional — this is a self-use app and has not been code-signed — and is not a bug report. If your
environment forbids unsigned binaries, build from source.

## License

[MIT](LICENSE).
