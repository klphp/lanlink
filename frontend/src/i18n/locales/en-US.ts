/**
 * English strings.
 *
 * 骨架示例：key 和 zh-CN.ts 一一对应。缺的会自动回退到中文，
 * 不会显示 key 名，所以可以分批翻译。
 */
export const enUS: Record<string, string> = {
  "app.name": "LanLink",

  "nav.home": "Home",
  "nav.docs": "Docs",
  "nav.settings": "Settings",
  "nav.about": "About",

  "titlebar.settings": "Settings",
  "titlebar.minimize": "Minimize",
  "titlebar.maximize": "Maximize",
  "titlebar.restore": "Restore",
  "titlebar.close": "Close",

  "settings.appearance": "Appearance",
  "settings.appearanceHint":
    "When following the system, dark/light switches apply immediately.",
  "settings.theme.system": "System",
  "settings.theme.light": "Light",
  "settings.theme.dark": "Dark",

  "settings.local.title": "This device",
  "settings.local.onlyHere": "Can only be changed on this device",
  "settings.local.configMode": "Who can change settings",
  "settings.local.configModeHint": "Whether other devices may change settings here.",
  "settings.local.configMode.local": "Local only",
  "settings.local.configMode.follow": "Follow",
  "settings.local.opPermission": "Allow operations",
  "settings.local.opPermissionHint": "Whether operations requested by other devices are accepted.",
  "settings.local.opPermission.allow": "Allow",
  "settings.local.opPermission.deny": "Deny",
  "settings.local.followBanner": "This device is following: its settings can be changed by other devices",
  "settings.local.denyBanner": "Operations are denied: all settings changes from other devices are rejected",
  "settings.general.title": "General",
  "settings.local.autoStart": "Start on login",
  "settings.local.autoStartHint": "Start LanLink automatically after you sign in (stays in the tray).",
  "settings.local.deviceName": "Device name",
  "settings.local.deviceNameEmpty": "Not set (uses the system name)",
  "settings.local.receiveDir": "Where received files are saved",
  "settings.local.receiveDirPlaceholder": "Starts with ~/, e.g. ~/Downloads/LanLink",
  "settings.local.edit": "Change",
  "settings.local.change": "Change",

  "settings.update": "Updates",
  "settings.updateIdle": "Check for a newer version.",
  "settings.updateNotConfigured": "Update source is not configured.",
  "settings.checkUpdate": "Check for updates",
  "settings.checking": "Checking…",
  "settings.upToDate": "You're up to date",
  "settings.updateAvailable": "New version available",
  "settings.downloadAndInstall": "Download and install",
  "settings.goToDownload": "Go to download",
  "settings.processing": "Working…",
  "settings.downloadHint":
    "In-app replacement isn't supported on this platform; the download page will open in your browser.",
  "settings.updateNotConfiguredMsg":
    "No update source configured. Set update.repository (or manifestUrl) and enabled: true in config/app.yaml.",
  "settings.checkFailed": "Check failed",

  "settings.language": "Language",
  "settings.languageHint": "Applies immediately and persists across restarts.",

  // ── Backend messages ──
  // The backend never ships sentences: internal/i18n returns keys like
  // "err.update.notEnabled|<detail>". These entries give them words.
  "err.ai.notInitialized": "AI isn't configured yet. Open Settings and add a provider.",
  "err.window.sizeTooSmall": "A window can't be smaller than 320x200 (asked for {detail}).",
  "err.update.notEnabled": "Updates are disabled for this app.",
  "err.update.downloadTimeout":
    "The download timed out. Retry on a slow network, or download it manually: {detail}",
  "err.update.restartFailed":
    "The update is in place but the restart failed. Close the app and open it again.",
  "err.update.noDownloadUrl":
    "No download URL — check update.repository (or apiBaseURL) in the config.",
  "err.code.network": "Network error. Check the connection and try again.",
  "err.code.rate_limited":
    "GitHub is rate-limiting anonymous update checks (60 per hour). Try again later.",
  "err.code.no_release": "This app has no published release yet.",
  "err.code.check_failed": "Couldn't check for updates. See the log for the reason.",

  "about.title": "About",
  "about.version": "Version",
  "about.platform": "Platform",
  "about.localServer": "Local server",
};
