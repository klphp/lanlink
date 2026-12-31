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
  "nav.clipboard": "剪贴板历史",

  // ── 标题栏 ──
  "titlebar.settings": "设置",
  "titlebar.minimize": "最小化",
  "titlebar.maximize": "最大化",
  "titlebar.restore": "还原",
  "titlebar.close": "关闭",

  // ── 设置 · 外观 ──
  "settings.appearance": "外观",
  "settings.theme.system": "跟随系统",
  "settings.theme.light": "亮色",
  "settings.theme.dark": "暗色",

  // ── 设置 · 本机 ──
  "settings.local.title": "本机设置",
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
  "settings.local.deviceName": "本机名称",
  "settings.local.deviceNameEmpty": "未填写（用系统名称）",
  "settings.local.receiveDir": "接收文件的保存位置",
  "settings.local.screenshotDir": "截图保存位置",
  "settings.local.edit": "更改",
  "settings.local.change": "更改",

  // ── 设置 · 设备与配对 ──
  "settings.pairing.title": "设备",
  "settings.pairing.refresh": "刷新",
  "settings.pairing.refreshing": "刷新中…",
  "settings.pairing.myDevice": "我的设备",
  "settings.pairing.fingerprint": "指纹",
  "settings.pairing.copy": "复制",
  "settings.pairing.copied": "已复制",
  "settings.pairing.copyFailed": "复制失败",
  "settings.pairing.working": "处理中…",
  "settings.pairing.devices": "设备",
  "settings.pairing.empty": "还没有发现设备。",
  "settings.pairing.online": "在线",
  "settings.pairing.offline": "离线",
  "settings.pairing.paired": "已配对",
  "settings.pairing.unpaired": "未配对",
  "settings.pairing.unpair": "解除配对",

  // ── 设置 · 共享目录 ──
  "settings.shared.title": "共享目录",
  "settings.shared.refresh": "刷新",
  "settings.shared.refreshing": "刷新中…",
  "settings.shared.empty": "还没有共享任何目录。",
  "settings.shared.remove": "移除",
  "settings.shared.add": "添加",
  "settings.shared.access.ro": "只读",
  "settings.shared.access.rw": "读写",
  "settings.shared.access.modify": "全部",

  // ── 设置 · MCP 接口 ──
  "settings.mcp.title": "MCP 接口",
  "settings.mcp.hint": "打开后本机的 MCP 工具会通过本地回环地址提供给外部调用。",
  "settings.mcp.on": "已启用",
  "settings.mcp.off": "未启用",
  "settings.mcp.toggle": "启用或停用 MCP 接口",
  "settings.mcp.disabled": "未启用",
  "settings.mcp.status": "监听 {addr} · 已连接客户端 {clients} · 工具 {tools} 个",
  "settings.mcp.refresh": "刷新",
  "settings.mcp.refreshing": "刷新中…",
  "settings.mcp.tools": "工具清单",
  "settings.mcp.toolsEmpty": "没有可用的工具。",
  "settings.mcp.opNote": "远程调用同样受本机「操作权限」约束：操作权限为禁止时一律拒绝。",

  // ── 剪贴板历史窗口 ──
  "clipboard.stats": "共 {n} 条（已锁定 {m} 条，上限 {limit}）",
  "clipboard.clear": "清空",
  "clipboard.clearConfirmHint": "只清未锁定的条目，锁定的会保留。",
  "clipboard.clearConfirm": "确认清空",
  "clipboard.clearing": "清空中…",
  "clipboard.cancel": "取消",
  "clipboard.keptNotice": "已保留 {n} 条已锁定",
  "clipboard.empty": "还没有剪贴板历史。",
  "clipboard.emptyText": "（空文本）",
  "clipboard.lock": "锁定",
  "clipboard.unlock": "解锁",
  "clipboard.lockedTag": "已锁定",
  "clipboard.remove": "删除",
  "clipboard.kindText": "文本",
  "clipboard.kindImage": "图片",
  "clipboard.imageAlt": "剪贴板图片",
  "clipboard.imageUnavailable": "图片内容不可用",
  "clipboard.retry": "重试",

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
  "err.pair.badCode": "配对码不对，请核对对方设备上显示的 6 位码。",
  "err.pair.codeExpired": "配对码已过期，请在对方设备上重新生成。",
  "err.pair.codeUsed": "这个配对码已经用过了，请重新生成。",
  "err.pair.notPaired": "这台设备还没有和本机配对。",
  "err.pair.dialFailed": "连不上对方设备，确认对方设备开着 LanLink 且在同一内网。",
  "err.pair.remoteError": "对方设备拒绝了这次配对。",
  "err.pair.peerKeyMismatch": "对方设备的指纹和记录不一致，配对已中止。",
  "err.pair.unavailable": "配对服务没启动，暂时不能配对。",
  "err.pair.unpairFailed": "解除配对失败，原因见日志。",
  "err.pair.permissionDenied": "本机操作权限为禁止，这次配对请求被拒绝了。",
  "err.lanlink.deviceNotFound": "找不到这台设备，可能已经离线，刷新一下再试。",
  "err.lanlink.unavailable": "服务还没准备好，稍后再试。",
  "err.device.offline": "这台设备当前不在线，连不上。确认对方开着 LanLink 且在同一内网。",
  "err.clipboard.notFound": "这条记录已经不在了，可能已被删除。",
  "err.clipboard.deleteFailed": "删除这条记录失败。",
  "err.clipboard.clearFailed": "清空剪贴板历史失败。",
  "err.clipboard.lockFailed": "锁定或解锁这条记录失败。",
  "err.clipboard.limitFailed": "剪贴板上限没有应用成功。",
  "err.clipboard.permissionDenied": "本机操作权限为禁止，这次剪贴板同步被拒绝。",
  "err.settings.unavailable": "本机设置暂时读不到，稍后再试。",
  "err.settings.readFailed": "读本机设置失败，设置文件可能损坏了。",
  "err.settings.updateFailed": "保存本机设置失败。",
  "err.autostart.unsupported": "当前平台不支持开机自启动。",
  "err.autostart.enableFailed": "开机自启动没能打开，系统那边拒绝了。",
  "err.autostart.disableFailed": "开机自启动没能关掉，系统那边拒绝了。",
  "err.autostart.statusFailed": "读不到开机自启动的状态。",

  "err.shared.unavailable": "共享目录服务还没准备好，稍后再试。",
  "err.shared.listFailed": "读共享目录列表失败，共享配置可能损坏了。",
  "err.shared.updateFailed": "共享目录没有保存成功。",
  "err.shared.corrupt": "共享目录的配置文件损坏了，这次改动没有写入。",
  "err.shared.badPath": "这个目录路径用不了：需要是已存在的目录（~/ 开头或绝对路径）。",
  "err.shared.badAccess": "权限取值不对，只能是只读、读写或全部。",
  "err.shared.duplicate": "这个目录已经在共享列表里了。",
  "err.shared.notShared": "这个目录不在共享列表里，可能已被移除，刷新一下再试。",
  "err.shared.pathEscape": "这个路径指向了共享目录之外，已被拒绝。",
  "err.shared.accessDenied": "这个共享目录的权限不允许这次操作。",
  "err.shared.permissionDenied": "本机操作权限为禁止，这次共享请求被拒绝了。",
  "err.shared.badRequest": "请求内容不完整，这次共享操作被拒绝了。",
  "err.shared.pickFailed": "打开目录选择框失败了，稍后再试。",

  "err.mcp.startFailed": "MCP 接口没能启动，端口可能被占用了。",
  "err.mcp.permissionDenied": "本机操作权限为禁止，这次 MCP 调用被拒绝了。",
  "err.mcp.unknownNode": "找不到这个节点名。",
  "err.mcp.invalidArgument": "参数不对，这次 MCP 调用被拒绝了。",
  "err.mcp.execFailed": "执行命令失败。",
  "err.mcp.fsFailed": "读写文件失败。",
  "err.mcp.remoteFailed": "远程调用失败，对方设备可能没开或者没配对。",
  "err.mcp.logUnavailable": "读不到日志。",
  "err.mcp.checksumMismatch": "校验和不一致，传输的文件可能损坏了。",
  "err.mcp.jobNotFound": "找不到这个任务，可能已经结束了。",
  "err.mcp.tooLarge": "内容太大，超出了上限。",

  "controlStop.beingControlled": "正在被远程控制",
  "controlStop.stopButton": "停止控制",
  "err.input.stopped": "对方已在本机停止接受远程控制。",

  "about.title": "关于",
  "about.version": "版本",
  "about.platform": "平台",
  "about.localServer": "本地接口",
};
