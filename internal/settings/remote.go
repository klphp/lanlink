package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/klphp/lanlink/internal/pair"
)

// 通道操作名（走 internal/pair 的可信通道，一行 JSON 请求 / 一行响应）。
const (
	OpGet = "settings.get"
	OpSet = "settings.set"
	// OpChanged 对端通知「我的设置变了」：请求只带对方设备 ID，收到后本地重拉，
	// 不照搬任何传来的字段。
	OpChanged = "settings.changed"
)

// 远程设置错误码（对外即 err.settings.<名>）。
var (
	// ErrRemoteDenied 本机操作权限为禁止：远程读写设置一律回绝。
	ErrRemoteDenied = errors.New("err.settings.remoteDenied")
	// ErrNotFollow 本机配置修改权限不是「跟随」：不接受远程读写设置。
	ErrNotFollow = errors.New("err.settings.notFollow")
	// ErrFieldNotAllowed 不在远程白名单里的字段（含 configMode / opPermission）。
	ErrFieldNotAllowed = errors.New("err.settings.fieldNotAllowed")
)

// remoteWhitelist 远程可改字段白名单。
//
// configMode / opPermission 只能在本机改（放出去等于让对方给自己提权）；
// autoStart 要动系统的开机注册，只在本地生效，同样不进白名单。
// allowScreenCapture 是「允许截取本机屏幕」总开关，同样只能本机改：
// 不进白名单，handleGet 的快照里也不含它（对方面板既看不到也改不了）。
// screenshotFormat（固定 png）、clipboardLimit（固定 99）两项已经固定，
// 不再允许远程改，同其他白名单外的键一样整单回 err.settings.fieldNotAllowed。
var remoteWhitelist = map[string]bool{
	"receiveDir":    true,
	"screenshotDir": true,
	"deviceName":    true,
	"mcpEnabled":    true,
}

// RemoteService 远程设置的被请求方：把 settings.get / settings.set 挂到可信通道上。
//
// 两道门都在服务端判（以被改的那台机器为准）：
//  1. 本机操作权限 != 禁止；
//  2. 本机配置修改权限 == 跟随（follow）。
//
// 任一不满足即回可判定的错误码并记 warn，不读也不写 settings.json。
type RemoteService struct {
	store     *Store
	opPerm    func() string
	log       *slog.Logger
	onSet     func(Settings)
	onPeerChg func(string)
	knownPeer func(string) bool
	lister    DirLister
}

// RemoteServiceOptions 构造参数。
type RemoteServiceOptions struct {
	// OpPerm 读本机操作权限（allow / deny）；nil 视为 allow。
	OpPerm func() string
	// OnApplied 远程改成功后的回调（主程序拿它把剪贴板条数等即时生效）；可为 nil。
	OnApplied func(Settings)
	// OnPeerChanged 收到 settings.changed 时回调（参数是发来通知的对方设备 ID）。
	OnPeerChanged func(deviceID string)
	// KnownPeer 判断上报的设备 ID 是否已配对（nil = 不额外校验，仅靠 TLS 层）。
	KnownPeer func(id string) bool
	// Lister 列目录实现（settings.listDir 用）；零值走本机实际环境。
	Lister DirLister
	Logger *slog.Logger
}

// NewRemoteService 构造远程设置服务端。
func NewRemoteService(store *Store, opts RemoteServiceOptions) *RemoteService {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	return &RemoteService{
		store:     store,
		opPerm:    opts.OpPerm,
		log:       log,
		onSet:     opts.OnApplied,
		onPeerChg: opts.OnPeerChanged,
		knownPeer: opts.KnownPeer,
		lister:    opts.Lister,
	}
}

// changedRequest settings.changed 的请求负载：只带发来通知的设备 ID。
// 不带任何设置值 —— 收方只拿它当「变了，去重拉一遍」的提示。
type changedRequest struct {
	ID string `json:"id"`
}

// handleChanged 对端改完自己的设置后发来的通知。
//
// 来源可信度由传输层保证：可信通道的 TLS 握手已经用 peers.json 里的公钥拒绝
// 未配对客户端（见 pair.serverTLSConfig）。这里再按惯例核一遍上报的设备 ID
// 必须是已配对设备（KnownPeer），未知 ID 只记 warn 不触发通知。
func (s *RemoteService) handleChanged(_ context.Context, body json.RawMessage) (any, error) {
	var req changedRequest
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, errors.New("请求不是合法 JSON")
		}
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return nil, errors.New("缺少设备 ID")
	}
	if s.knownPeer != nil && !s.knownPeer(id) {
		s.log.Warn("收到未知设备的设置变更通知，已忽略", "device", id)
		return nil, errors.New("未知设备")
	}
	if s.onPeerChg != nil {
		s.onPeerChg(id)
	}
	return map[string]bool{"ok": true}, nil
}

// Register 把 settings.get / settings.set / settings.listDir 挂到可信通道服务端上。
func (s *RemoteService) Register(srv *pair.Server) {
	if srv == nil || s == nil {
		return
	}
	srv.Handle(OpGet, s.handleGet)
	srv.Handle(OpSet, s.handleSet)
	srv.Handle(OpChanged, s.handleChanged)
	srv.Handle(OpListDir, s.handleListDir)
}

// inbound 两道门。不通过时返回可判定的错误码（调用方直接把它带回去）。
func (s *RemoteService) inbound(op string) error {
	if s.opPerm != nil && s.opPerm() == OpPermissionDeny {
		s.log.Warn("远程设置被拒：本机操作权限为禁止", "op", op, "err", ErrRemoteDenied.Error())
		return ErrRemoteDenied
	}
	cur, err := s.store.Get()
	if err != nil {
		s.log.Warn("远程设置被拒：本机设置文件读不出来", "op", op, "err", err)
		return errors.New("本机设置文件无法读取")
	}
	if cur.ConfigMode != ConfigModeFollow {
		s.log.Warn("远程设置被拒：本机配置修改权限为自主", "op", op, "err", ErrNotFollow.Error())
		return ErrNotFollow
	}
	return nil
}

// handleGet 回本机当前设置。
func (s *RemoteService) handleGet(_ context.Context, _ json.RawMessage) (any, error) {
	if err := s.inbound(OpGet); err != nil {
		return nil, err
	}
	cur, err := s.store.Get()
	if err != nil {
		return nil, errors.New("本机设置文件无法读取")
	}
	return snapshotForRemote(cur), nil
}

// remoteSnapshot 远程 settings.get 回给对方的快照：字段名与 Settings 一致，
// 但只含远程能读的那些项 —— 本机专属的 allowScreenCapture 不在里面。
type remoteSnapshot struct {
	ConfigMode       string `json:"configMode"`
	OpPermission     string `json:"opPermission"`
	ClipboardLimit   int    `json:"clipboardLimit"`
	DeviceName       string `json:"deviceName"`
	ReceiveDir       string `json:"receiveDir"`
	ScreenshotDir    string `json:"screenshotDir"`
	ScreenshotFormat string `json:"screenshotFormat"`
	AutoStart        bool   `json:"autoStart"`
	McpEnabled       bool   `json:"mcpEnabled"`
}

// snapshotForRemote 取远程可见的那份设置快照。
func snapshotForRemote(s Settings) remoteSnapshot {
	return remoteSnapshot{
		ConfigMode:       s.ConfigMode,
		OpPermission:     s.OpPermission,
		ClipboardLimit:   s.ClipboardLimit,
		DeviceName:       s.DeviceName,
		ReceiveDir:       s.ReceiveDir,
		ScreenshotDir:    s.ScreenshotDir,
		ScreenshotFormat: s.ScreenshotFormat,
		AutoStart:        s.AutoStart,
		McpEnabled:       s.McpEnabled,
	}
}

// setRequest settings.set 的请求负载：要改的字段（键为 settings 的 JSON 字段名）。
type setRequest struct {
	Patch map[string]json.RawMessage `json:"patch"`
}

// handleSet 按白名单局部改设置。先整份检查白名单：有一个不允许的键就整单拒绝，
// 一个字段都不落盘。取值校验复用 Store.Patch（与本机 UpdateSettings 同一套）。
func (s *RemoteService) handleSet(_ context.Context, body json.RawMessage) (any, error) {
	if err := s.inbound(OpSet); err != nil {
		return nil, err
	}
	var req setRequest
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, errors.New("请求不是合法 JSON")
		}
	}
	if len(req.Patch) == 0 {
		return nil, fmt.Errorf("%w：缺少要改的字段", ErrFieldNotAllowed)
	}
	keys := make([]string, 0, len(req.Patch))
	for k := range req.Patch {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !remoteWhitelist[k] {
			s.log.Warn("远程设置被拒：字段不允许远程修改", "field", k, "err", ErrFieldNotAllowed.Error())
			return nil, fmt.Errorf("%w：%s", ErrFieldNotAllowed, k)
		}
	}
	next, err := s.store.Patch(func(cur *Settings) error {
		for _, k := range keys {
			if derr := decodeField(cur, k, req.Patch[k]); derr != nil {
				return derr
			}
		}
		return nil
	})
	if err != nil {
		s.log.Warn("远程设置写入失败", "fields", strings.Join(keys, ","), "err", err)
		return nil, err
	}
	s.log.Info("远程设置已修改", "fields", strings.Join(keys, ","))
	if s.onSet != nil {
		s.onSet(next)
	}
	return next, nil
}

// listDirRequest settings.listDir 的请求负载：要列哪个目录（空 = 对方家目录）。
type listDirRequest struct {
	Path string `json:"path"`
}

// handleListDir 列对方机器上的一个目录（只回子目录名，不回文件名与内容）。
// 与 get/set 同一道门：操作权限禁止或配置修改权限不是跟随，一律回绝。
func (s *RemoteService) handleListDir(_ context.Context, body json.RawMessage) (any, error) {
	if err := s.inbound(OpListDir); err != nil {
		return nil, err
	}
	var req listDirRequest
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, errors.New("请求不是合法 JSON")
		}
	}
	out, err := s.lister.List(req.Path)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// decodeField 把补丁里一个字段的值解进 cur。取值合法性由 Patch 的 validate 兜底。
func decodeField(cur *Settings, key string, raw json.RawMessage) error {
	var err error
	switch key {
	case "receiveDir":
		err = json.Unmarshal(raw, &cur.ReceiveDir)
	case "screenshotDir":
		err = json.Unmarshal(raw, &cur.ScreenshotDir)
	case "deviceName":
		err = json.Unmarshal(raw, &cur.DeviceName)
	case "mcpEnabled":
		err = json.Unmarshal(raw, &cur.McpEnabled)
	default:
		return fmt.Errorf("%w：%s", ErrFieldNotAllowed, key)
	}
	if err != nil {
		return fmt.Errorf("字段 %s 的值不合法：%v", key, err)
	}
	return nil
}
