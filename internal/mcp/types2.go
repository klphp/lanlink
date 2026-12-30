package mcp

// 第二批工具（7 个）：fs.tail / fs.put / fs.get / exec.bg / job.status / job.log / job.kill。
//
// 与第一批一致：每个工具的参数都带 node（留空 = 本机），返回结构体带 host + UTC
// 时间戳 at；跨机走 internal/pair 可信通道（操作名见下），被请求方按本机
// 「操作权限」自动应答，禁止时回 err.mcp.permissionDenied。

// 远程操作名（RemoteServer 注册、Service 发起）。
const (
	OpFSTail    = "mcp.fstail"
	OpFSGet     = "mcp.fsget"
	OpFSPut     = "mcp.fsput"
	OpExecBG    = "mcp.execbg"
	OpJobStatus = "mcp.jobstatus"
	OpJobLog    = "mcp.joblog"
	OpJobKill   = "mcp.jobkill"
)

// 第二批的错误码（前缀沿用 err.mcp.<名>）。
const (
	// ErrChecksumMismatch 提供的 sha256 与实际内容不符：不覆盖目标文件。
	ErrChecksumMismatch = "err.mcp.checksumMismatch"
	// ErrJobNotFound job_id 不存在（内存表重启即丢，旧 id 会命中这个错误）。
	ErrJobNotFound = "err.mcp.jobNotFound"
	// ErrTooLarge 内容超过单次上限（fs.put / fs.get）。
	ErrTooLarge = "err.mcp.tooLarge"
)

// ── fs.tail ─────────────────────────────────────────────────────

// FSTailIn fs.tail 的入参：读文件末尾 N 行。
type FSTailIn struct {
	Node  string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
	Path  string `json:"path" jsonschema:"文件路径"`
	Lines int    `json:"lines,omitempty" jsonschema:"读末尾多少行；0 用默认 200，上限 500"`
}

// FSTailOut fs.tail 的返回。truncated=true 表示文件过大只扫了末尾窗口，
// 返回的行可能不是完整的最后 N 行。
type FSTailOut struct {
	Host      string   `json:"host"`
	At        string   `json:"at"`
	Path      string   `json:"path"`
	Lines     []string `json:"lines"`
	Truncated bool     `json:"truncated"`
	Size      int64    `json:"size"`
}

// ── fs.get ──────────────────────────────────────────────────────

// FSGetIn fs.get 的入参：按字节区间读文件（拿大文件中段或续读）。
type FSGetIn struct {
	Node   string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
	Path   string `json:"path" jsonschema:"文件路径"`
	Offset int64  `json:"offset,omitempty" jsonschema:"起始字节偏移；0 表示从头读"`
	Limit  int    `json:"limit,omitempty" jsonschema:"最多读多少字节；0 用默认 256KB，上限 1MB"`
}

// FSGetOut fs.get 的返回。data 是 base64；sha256 是本次返回数据的 SHA-256（小写 hex）；
// remaining 是本次区间之后还剩多少字节（>0 时用 offset+bytes 续读）。
type FSGetOut struct {
	Host      string `json:"host"`
	At        string `json:"at"`
	Path      string `json:"path"`
	Offset    int64  `json:"offset"`
	Size      int64  `json:"size"`
	Bytes     int    `json:"bytes"`
	Data      string `json:"data"`
	SHA256    string `json:"sha256"`
	Remaining int64  `json:"remaining"`
	EOF       bool   `json:"eof"`
}

// ── fs.put ──────────────────────────────────────────────────────

// FSPutIn fs.put 的入参：把内容写到目标路径（原子替换，权限 0600）。
// content 与 content_base64 二选一；sha256 给了就先校验，不符不覆盖并报错。
type FSPutIn struct {
	Node          string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
	Path          string `json:"path" jsonschema:"目标文件路径"`
	Content       string `json:"content,omitempty" jsonschema:"文本内容（与 content_base64 二选一）"`
	ContentBase64 string `json:"content_base64,omitempty" jsonschema:"二进制内容（base64，与 content 二选一）"`
	SHA256        string `json:"sha256,omitempty" jsonschema:"期望内容的 SHA-256（小写 hex）；不符则不覆盖并返回 err.mcp.checksumMismatch"`
}

// FSPutOut fs.put 的返回。
type FSPutOut struct {
	Host   string `json:"host"`
	At     string `json:"at"`
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// ── exec.bg / job.* ─────────────────────────────────────────────

// ExecBGIn exec.bg 的入参：后台起一条命令（argv，不经 shell），立刻返回 job_id。
type ExecBGIn struct {
	Node     string   `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
	Argv     []string `json:"argv" jsonschema:"命令与参数，例如 [sleep 30]；不经 shell 拼接"`
	Cwd      string   `json:"cwd,omitempty" jsonschema:"工作目录；留空用进程当前目录"`
	TimeoutS int      `json:"timeout_s,omitempty" jsonschema:"超时秒数；0 = 不限时（用 job.kill 终止）"`
}

// ExecBGOut exec.bg 的返回：立刻返回，不等命令结束。
type ExecBGOut struct {
	Host      string `json:"host"`
	At        string `json:"at"`
	JobID     string `json:"job_id"`
	Status    string `json:"status"`
	StartedAt string `json:"started_at"`
}

// JobStatusIn job.status / job.log / job.kill 的公共入参。
type JobStatusIn struct {
	Node  string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
	JobID string `json:"job_id" jsonschema:"exec.bg 返回的 job_id"`
}

// JobStatusOut job.status 的返回。status 取值 running / done / failed。
type JobStatusOut struct {
	Host       string `json:"host"`
	At         string `json:"at"`
	JobID      string `json:"job_id"`
	Status     string `json:"status"`
	RC         int    `json:"rc"`
	Error      string `json:"error,omitempty"`
	StartedAt  string `json:"started_at"`
	EndedAt    string `json:"ended_at,omitempty"`
	TotalBytes int    `json:"total_bytes"`
	Truncated  bool   `json:"truncated"`
}

// JobLogIn job.log 的入参：按 offset/limit 取输出中段（stdout+stderr 合并）。
type JobLogIn struct {
	Node   string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
	JobID  string `json:"job_id" jsonschema:"exec.bg 返回的 job_id"`
	Offset int    `json:"offset,omitempty" jsonschema:"起始字节偏移；0 表示从头读"`
	Limit  int    `json:"limit,omitempty" jsonschema:"最多读多少字节；0 用默认 64KB"`
}

// JobLogOut job.log 的返回。size 是已捕获的总字节数（可能大于返回的 content）。
type JobLogOut struct {
	Host      string `json:"host"`
	At        string `json:"at"`
	JobID     string `json:"job_id"`
	Content   string `json:"content"`
	Offset    int    `json:"offset"`
	Size      int    `json:"size"`
	EOF       bool   `json:"eof"`
	Truncated bool   `json:"truncated"`
}

// JobKillIn job.kill 的入参。
type JobKillIn struct {
	Node  string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
	JobID string `json:"job_id" jsonschema:"exec.bg 返回的 job_id"`
}

// JobKillOut job.kill 的返回。killed=true 表示已发出终止信号（进程可能还在收尾）。
type JobKillOut struct {
	Host   string `json:"host"`
	At     string `json:"at"`
	JobID  string `json:"job_id"`
	Killed bool   `json:"killed"`
	Status string `json:"status"`
}

// job 状态取值。
const (
	StatusRunning = "running"
	StatusDone    = "done"
	StatusFailed  = "failed"
)
