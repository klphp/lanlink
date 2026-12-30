package mcp

// ToolInfo 一个已注册 MCP 工具的名字与一句说明。
type ToolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// toolDescriptions 是全部工具一句话说明的唯一真源：
// AddTool 注册时从这里取，界面的工具清单也读 ToolInfos。
var toolDescriptions = map[string]string{
	ToolNodeList:          "列出已配对设备与本机（ID、名称、在线状态、地址、可用工具）。",
	ToolExec:              "在目标设备上执行一条命令（argv 数组，不经 shell 拼接）。返回 rc、stdout、stderr；输出超 64KB 截断并给出原始字节数。",
	ToolFSStat:            "查看目标设备上一个路径的大小、是否目录、修改时间与权限位。",
	ToolFSRead:            "按字节分页读取目标设备上的文本文件（offset/limit），返回内容与文件大小；非 UTF-8 内容按字节读并标 lossy。",
	ToolFSGrep:            "在目标设备的文件或目录里按正则（RE2）逐行搜索，返回 file:line 与命中行；可用 glob 过滤文件名、max_results 限制条数。",
	ToolLogRead:           "读取目标设备的日志文件（path 留空用该设备的日志路径），按 offset/limit 分页。",
	ToolFSTail:            "读目标设备上文件末尾 N 行（默认 200，上限 500），返回 lines、truncated、size；文件不存在/不可读报出路径。",
	ToolFSPut:             "把内容原子写到目标设备上的指定路径（同目录临时文件 → fsync → rename，权限 0600）；可给 sha256 校验，不符则不覆盖并报错。",
	ToolFSGet:             "按字节区间读目标设备上的文件（offset/limit，默认 256KB，单次上限 1MB；跨机单次最多 32KB），返回 base64 数据、sha256、剩余字节数与 eof，可按 offset 续读。",
	ToolExecBG:            "在目标设备上后台启动一条命令（argv 数组，不经 shell），立刻返回 job_id；用 job.status / job.log / job.kill 跟踪。",
	ToolJobStatus:         "查后台任务状态（running / done / failed）、退出码、起止时间、输出总字节数与是否截断。",
	ToolJobLog:            "按 offset/limit 取后台任务的输出中段（stdout+stderr 合并），返回 content、size 与 eof。",
	ToolJobKill:           "终止一个后台任务（job.kill）。",
	ToolScreenshotList:    "列出某台设备的显示器（id、像素宽高、是否主屏、缩放）；node 留空表示本机。对方设备操作权限为禁止时返回明确拒绝原因。",
	ToolScreenshotCapture: "截取某台设备一块显示器的画面并保存到本机，返回保存路径、字节数与宽高；display 留空表示主屏。缺屏幕录制授权回 err.screenshot.permissionDenied，全黑帧回 err.screenshot.blackFrame。",
	ToolFileSend:          "把本机一个文件发给已配对的目标设备（node 必填），返回传输 id、字节数、对方设备落盘后的文件名；对方设备操作权限为禁止时回 err.transfer.permissionDenied。",
	ToolPermissionStatus:  "查本机（只查本机，node 必须留空）的屏幕录制 / 辅助功能授权状态；没有现成接口的项返回 unknown 并写明原因。",
	ToolDisplayList:       "列出某台设备的显示器（id、像素宽高、是否主屏、缩放）；与 screenshot.list 同一份数据，node 留空表示本机。",
	ToolWindowList:        "列出某台设备的顶层窗口（title、app、pid、x/y/宽高、front、windowId），按前后台顺序；缺辅助功能授权回 err.uiapi.permissionDenied。",
	ToolUITree:            "读某台设备上某个应用的辅助功能树，返回缩进文本与 nodes/total/truncated；app 留空表示前台应用，maxDepth 默认 6（上限 12），maxNodes 默认 300（上限 1000）。",
	ToolUIFind:            "在辅助功能树里找节点：role / title / titleContains 至少给一个，返回 path、role、title、value 与位置；多于 50 条截断并置 truncated。",
	ToolInputEvent:        "向目标设备注入一条键鼠事件（type：move/moveTo/mouseDown/mouseUp/click/rightClick/scroll/keyDown/keyUp/type）。未获辅助功能授权回 err.input.permissionDenied 加指引，对方设备操作权限为禁止回带设备名的拒绝。",
	ToolInputPermission:   "查询目标设备键鼠注入所需的辅助功能授权状态（granted / hint）。未授权时 hint 给出「系统设置 → 隐私与安全性 → 辅助功能」指引。",
}

// ToolInfos 按 ToolNames 的顺序返回全部工具的名字与说明。
// 顺序以 ToolNames 为准；缺描述的条目 Description 为空（单测会拦住）。
func ToolInfos() []ToolInfo {
	out := make([]ToolInfo, 0, len(ToolNames))
	for _, name := range ToolNames {
		out = append(out, ToolInfo{Name: name, Description: toolDescriptions[name]})
	}
	return out
}
