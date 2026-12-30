# lanlink

A Wails v3 desktop application skeleton: Go backend, Vue frontend, one config file
per concern, and a self-update path that is proven before release.

## What's in this release

- Windows: the app updates itself. One click downloads, verifies the checksum,
  replaces the running executable and relaunches.
- macOS: the app downloads the `.dmg` for you, verifies it, and opens it. Dragging
  the app into Applications is left to you - that step needs your confirmation.
- Linux: opens the download page.

## Install

Windows 10 or later: download `lanlink-<version>-windows-amd64.zip`, extract it
and run `lanlink.exe`. The zip holds a single file on purpose: the updater
requires exactly one top-level entry.

macOS: download the `.dmg` matching your Mac (`arm64` for Apple Silicon, `amd64` for
Intel), open it and drag the app into Applications.

## Verify

`SHA256SUMS` is attached. It protects against a corrupted download; it is not a
signature.

---

MIT licensed. Source and issues: https://github.com/klphp/lanlink
