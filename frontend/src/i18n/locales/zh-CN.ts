/**
 * 中文词条。
 *
 * 这里同时承担两个角色：
 *   1. 默认语言（i18n 关闭时就用它）
 *   2. 兜底语言（某个语言缺词条时回退到这里）
 *
 * 所以**新增文案必须先加在这里**，其它语言可以后补 —— 漏了只会显示中文，
 * 不会显示 key 名。
 */
export const zhCN: Record<string, string> = {
  // ── 通用 ──
  "app.name": "LanLink",

  // ── 侧边导航 ──
  "nav.home": "首页",
  "nav.docs": "文档",
  "nav.settings": "设置",
  "nav.about": "关于",

  // ── 标题栏 ──
  "titlebar.settings": "设置",
  "titlebar.minimize": "最小化",
  "titlebar.maximize": "最大化",
  "titlebar.restore": "还原",
  "titlebar.close": "关闭",

  // ── 设置 · 外观 ──
  "settings.appearance": "外观",
  "settings.appearanceHint": "跟随系统时，系统切换深浅色会实时生效。",
  "settings.theme.system": "跟随系统",
  "settings.theme.light": "亮色",
  "settings.theme.dark": "暗色",

  // ── 设置 · 本机 ──
  "settings.local.title": "本机设置",
  "settings.local.onlyHere": "只能在本机修改",
  "settings.local.configMode": "配置修改权限",
  "settings.local.configModeHint": "本机是否允许别的设备改这里的设置。",
  "settings.local.configMode.local": "自主",
  "settings.local.configMode.follow": "跟随",
  "settings.local.opPermission": "操作权限",
  "settings.local.opPermissionHint": "是否接受别的设备发来的操作。",
  "settings.local.opPermission.allow": "允许",
  "settings.local.opPermission.deny": "禁止",
  "settings.local.followBanner": "本机处于跟随：设置可由其它设备修改",
  "settings.local.denyBanner": "操作权限为禁止：其它设备的设置修改一律拒绝",
  "settings.general.title": "常规",
  "settings.local.autoStart": "开机自启动",
  "settings.local.autoStartHint": "登录系统后自动启动 LanLink（托盘常驻）。",
  "settings.local.deviceName": "本机名称",
  "settings.local.deviceNameEmpty": "未填写（用系统名称）",
  "settings.local.receiveDir": "接收文件的保存位置",
  "settings.local.receiveDirPlaceholder": "以 ~/ 开头，例如 ~/Downloads/LanLink",
  "settings.local.edit": "更改",
  "settings.local.change": "更改",

  // ── 设置 · 更新 ──
  "settings.update": "软件更新",
  "settings.updateIdle": "检查是否有新版本可用。",
  "settings.updateNotConfigured": "更新源尚未配置。",
  "settings.checkUpdate": "检查更新",
  "settings.checking": "检查中…",
  "settings.upToDate": "已是最新版本",
  "settings.updateAvailable": "发现新版本",
  "settings.downloadAndInstall": "下载并安装",
  "settings.goToDownload": "前往下载",
  "settings.processing": "处理中…",
  "settings.downloadHint": "当前平台不支持应用内替换，会在浏览器里打开下载页面。",
  "settings.updateNotConfiguredMsg":
    "未配置更新源。在 config/app.yaml 的 update 段填上 repository（或 manifestUrl），并把 enabled 设为 true。",
  "settings.checkFailed": "检查失败",

  // ── 设置 · 语言 ──
  "settings.language": "语言",
  "settings.languageHint": "切换后立即生效，重启后保持。",

  // ── 关于 ──
  // ── 后端文案 ──
  // 后端只发键（internal/i18n 返回 "err.xxx.yyy|<detail>"），文案在这里。
  "err.ai.notInitialized": "还没配置 AI。打开设置添加一个服务商。",
  "err.window.sizeTooSmall": "窗口不能小于 320x200（这次要求 {detail}）。",
  "err.update.notEnabled": "这个应用没有启用更新。",
  "err.update.downloadTimeout": "下载超时。网络慢可以稍后重试，或手动下载：{detail}",
  "err.update.restartFailed": "更新包已经就位，但重启失败。请手动关掉应用再打开。",
  "err.update.noDownloadUrl": "没有下载地址 —— 检查配置里的 update.repository（或 apiBaseURL）。",
  "err.code.network": "网络不通。检查网络后重试。",
  "err.code.rate_limited": "GitHub 对匿名检查更新限流（每小时 60 次）。稍后再试。",
  "err.code.no_release": "这个应用还没有发布任何版本。",
  "err.code.check_failed": "检查更新失败，原因见日志。",

  "about.title": "关于",
  "about.version": "版本",
  "about.platform": "平台",
  "about.localServer": "本地接口",
};
